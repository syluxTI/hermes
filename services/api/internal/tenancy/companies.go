package tenancy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// ErrReasonRequired é devolvido quando o regime tributário muda sem justificativa.
var ErrReasonRequired = errors.New("alterar tax_regime exige o campo reason")

type Company struct {
	ID               uuid.UUID `json:"id"`
	ClientID         uuid.UUID `json:"client_id"`
	ClientName       *string   `json:"client_name"`
	LegalName        string    `json:"legal_name"`
	TradeName        *string   `json:"trade_name"`
	TaxID            string    `json:"tax_id"`
	TaxRegime        string    `json:"tax_regime"`
	MainActivityCNAE *string   `json:"main_activity_cnae"`
	Address          Address   `json:"address"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// CompanyInput são os dados já validados para criar uma empresa.
type CompanyInput struct {
	LegalName        string
	TradeName        *string
	TaxID            string
	TaxRegime        string
	MainActivityCNAE *string
	Address          Address
	Status           string
}

type CompanyFilter struct {
	ClientID *uuid.UUID
	Query    string
	Status   string
	Page     PageRequest
}

const companyColumns = `id, client_id, legal_name, trade_name, tax_id, tax_regime, main_activity_cnae, address, status, created_at, updated_at,
	(SELECT cl.legal_name FROM clients cl WHERE cl.id = companies.client_id) AS client_name`

func scanCompany(row pgx.Row) (Company, error) {
	var c Company
	err := row.Scan(&c.ID, &c.ClientID, &c.LegalName, &c.TradeName, &c.TaxID, &c.TaxRegime,
		&c.MainActivityCNAE, &c.Address, &c.Status, &c.CreatedAt, &c.UpdatedAt, &c.ClientName)
	return c, err
}

func (r *Repository) ListCompanies(ctx context.Context, scope db.Scope, filter CompanyFilter) ([]Company, string, error) {
	out := []Company{}
	next := ""
	limit := filter.Page.limit()
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		where := []string{"deleted_at IS NULL"}
		args := []any{}
		arg := func(value any) string {
			args = append(args, value)
			return fmt.Sprintf("$%d", len(args))
		}
		if filter.ClientID != nil {
			where = append(where, "client_id = "+arg(*filter.ClientID))
		}
		if term := strings.TrimSpace(filter.Query); term != "" {
			pattern := arg(likePattern(term))
			clause := "legal_name ILIKE " + pattern + " OR trade_name ILIKE " + pattern
			if taxTerm := NormalizeTaxID(term); taxTerm != "" {
				clause += " OR tax_id LIKE " + arg(likePattern(taxTerm))
			}
			where = append(where, "("+clause+")")
		}
		if filter.Status != "" {
			where = append(where, "status = "+arg(filter.Status))
		}
		if after := filter.Page.After; after != nil {
			where = append(where, "(legal_name, id) > ("+arg(after.Key)+", "+arg(after.ID)+")")
		}
		rows, err := tx.Query(ctx,
			`SELECT `+companyColumns+` FROM companies WHERE `+strings.Join(where, " AND ")+
				` ORDER BY legal_name, id LIMIT `+arg(limit+1), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCompany(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next = EncodeCursor(last.LegalName, last.ID)
	}
	return out, next, nil
}

func (r *Repository) GetCompany(ctx context.Context, scope db.Scope, id uuid.UUID) (*Company, error) {
	var company *Company
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := getCompany(ctx, tx, id, false)
		company = c
		return err
	})
	return company, err
}

func getCompany(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*Company, error) {
	query := `SELECT ` + companyColumns + ` FROM companies WHERE id = $1 AND deleted_at IS NULL`
	if lock {
		query += ` FOR UPDATE`
	}
	c, err := scanCompany(tx.QueryRow(ctx, query, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCompanyNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// CreateCompany devolve ErrNotFound quando o cliente não existe ou está fora do escopo.
func (r *Repository) CreateCompany(ctx context.Context, scope db.Scope, clientID uuid.UUID,
	input CompanyInput, actor Actor) (*Company, error) {
	var company *Company
	addressJSON, err := json.Marshal(input.Address)
	if err != nil {
		return nil, err
	}
	err = r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := getClientShared(ctx, tx, clientID); err != nil {
			return err
		}
		c, err := scanCompany(tx.QueryRow(ctx,
			`INSERT INTO companies (client_id, legal_name, trade_name, tax_id, tax_regime, main_activity_cnae,
			                        address, status, created_by)
			 VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9) RETURNING `+companyColumns,
			clientID, input.LegalName, input.TradeName, input.TaxID, input.TaxRegime, input.MainActivityCNAE,
			string(addressJSON), input.Status, actor.UserID))
		if err != nil {
			return err
		}
		company = &c
		return writeLog(ctx, tx, c.ClientID, actor, "companies.created", "company", c.ID, nil, c)
	})
	if err != nil {
		return nil, translateWrite(err)
	}
	return company, nil
}

// UpdateCompany aplica mutate sobre a empresa bloqueada. Mudança de regime tributário sem reason
// é recusada, e quando aceita gera um registro próprio na trilha com a justificativa.
func (r *Repository) UpdateCompany(ctx context.Context, scope db.Scope, id uuid.UUID, actor Actor,
	reason string, mutate func(c *Company) error) (*Company, error) {
	var company *Company
	reason = strings.TrimSpace(reason)
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getCompany(ctx, tx, id, true)
		if err != nil {
			return err
		}
		before := *current
		if err := mutate(current); err != nil {
			return err
		}
		regimeChanged := before.TaxRegime != current.TaxRegime
		if regimeChanged && reason == "" {
			return ErrReasonRequired
		}
		if sameJSON(before, *current) {
			company = current
			return nil
		}
		addressJSON, err := json.Marshal(current.Address)
		if err != nil {
			return err
		}
		updated, err := scanCompany(tx.QueryRow(ctx,
			`UPDATE companies SET legal_name = $2, trade_name = $3, tax_id = $4, tax_regime = $5,
			        main_activity_cnae = $6, address = $7::jsonb, status = $8
			 WHERE id = $1 RETURNING `+companyColumns,
			id, current.LegalName, current.TradeName, current.TaxID, current.TaxRegime,
			current.MainActivityCNAE, string(addressJSON), current.Status))
		if err != nil {
			return err
		}
		company = &updated
		if err := writeLog(ctx, tx, updated.ClientID, actor, "companies.updated", "company", id, before, updated); err != nil {
			return err
		}
		if !regimeChanged {
			return nil
		}
		return writeLog(ctx, tx, updated.ClientID, actor, "companies.tax_regime_changed", "company", id,
			map[string]string{"tax_regime": before.TaxRegime},
			map[string]string{"tax_regime": updated.TaxRegime, "reason": reason})
	})
	if err != nil {
		return nil, translateWrite(err)
	}
	return company, nil
}

// DeleteCompany faz a exclusão lógica; recusa enquanto houver conta não excluída ou dado financeiro.
func (r *Repository) DeleteCompany(ctx context.Context, scope db.Scope, id uuid.UUID, actor Actor) error {
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getCompany(ctx, tx, id, true)
		if err != nil {
			return err
		}
		var accounts int
		var ingestions, transactions, movements, statements bool
		err = tx.QueryRow(ctx,
			`SELECT (SELECT count(*) FROM financial_accounts WHERE company_id = $1 AND deleted_at IS NULL),
			        EXISTS (SELECT 1 FROM ingestions WHERE company_id = $1),
			        EXISTS (SELECT 1 FROM transactions WHERE company_id = $1),
			        EXISTS (SELECT 1 FROM financial_movements WHERE company_id = $1),
			        EXISTS (SELECT 1 FROM bank_statements WHERE company_id = $1)`, id).
			Scan(&accounts, &ingestions, &transactions, &movements, &statements)
		if err != nil {
			return err
		}
		blocked := &BlockedError{Subject: "Empresa",
			Hint: "Para desativá-la preservando o histórico, altere o status para inactive ou archived."}
		if accounts > 0 {
			blocked.Reasons = append(blocked.Reasons, fmt.Sprintf("há %d conta(s) financeira(s) ativa(s)", accounts))
		}
		blocked.Reasons = append(blocked.Reasons, financialReasons(ingestions, transactions, movements, statements)...)
		if len(blocked.Reasons) > 0 {
			return blocked
		}
		if _, err := tx.Exec(ctx, `UPDATE companies SET deleted_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return writeLog(ctx, tx, current.ClientID, actor, "companies.deleted", "company", id, current, nil)
	})
	return translateWrite(err)
}
