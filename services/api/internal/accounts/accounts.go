// Package accounts cuida das contas financeiras (banco, gateway, adquirente, carteira, interna).
//
// O número da conta entra em claro apenas no corpo da requisição: é cifrado antes de chegar ao
// repositório e nenhuma estrutura deste pacote que vá para resposta, log ou trilha o carrega.
package accounts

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

var (
	Kinds    = []string{"bank_account", "payment_gateway", "acquirer", "wallet", "internal"}
	Statuses = []string{"active", "inactive", "closed"}
)

type Account struct {
	ID                  uuid.UUID  `json:"id"`
	ClientID            uuid.UUID  `json:"client_id"`
	CompanyID           uuid.UUID  `json:"company_id"`
	CompanyName         string     `json:"company_name"`
	Kind                string     `json:"kind"`
	DisplayName         string     `json:"display_name"`
	InstitutionName     string     `json:"institution_name"`
	InstitutionCode     *string    `json:"institution_code"`
	Branch              *string    `json:"branch"`
	AccountNumberMasked *string    `json:"account_number_masked"`
	Currency            string     `json:"currency"`
	OpeningBalance      *string    `json:"opening_balance"`
	OpeningBalanceDate  *string    `json:"opening_balance_date"`
	Status              string     `json:"status"`
	IntegrationID       *uuid.UUID `json:"integration_id"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// SealedNumber é o número de conta já protegido: o texto cifrado e a máscara de exibição.
type SealedNumber struct {
	Encrypted []byte
	Masked    string
}

// NumberChange descreve o que um PATCH faz com o número: nada (nil), remove (Clear) ou substitui.
type NumberChange struct {
	Clear  bool
	Sealed SealedNumber
}

type Filter struct {
	ClientID  *uuid.UUID
	CompanyID *uuid.UUID
	Kind      string
	Status    string
	Query     string
	Page      PageRequest
}

type Repository struct {
	database *db.DB
}

func NewRepository(database *db.DB) *Repository {
	return &Repository{database: database}
}

const accountSelect = `SELECT a.id, a.client_id, a.company_id, c.legal_name, a.kind, a.display_name, a.institution_name,
       a.institution_code, a.branch, a.account_number_masked, a.currency::text, a.opening_balance::text,
       to_char(a.opening_balance_date, 'YYYY-MM-DD'), a.status, a.integration_id, a.created_at, a.updated_at
  FROM financial_accounts a JOIN companies c ON c.id = a.company_id`

func scanAccount(row pgx.Row) (Account, error) {
	var a Account
	err := row.Scan(&a.ID, &a.ClientID, &a.CompanyID, &a.CompanyName, &a.Kind, &a.DisplayName, &a.InstitutionName,
		&a.InstitutionCode, &a.Branch, &a.AccountNumberMasked, &a.Currency, &a.OpeningBalance,
		&a.OpeningBalanceDate, &a.Status, &a.IntegrationID, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

func getAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*Account, error) {
	query := accountSelect + ` WHERE a.id = $1 AND a.deleted_at IS NULL`
	if lock {
		query += ` FOR UPDATE OF a`
	}
	a, err := scanAccount(tx.QueryRow(ctx, query, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// List pagina por (display_name, id): posição por chave, estável sob inserção.
func (r *Repository) List(ctx context.Context, scope db.Scope, filter Filter) ([]Account, string, error) {
	out := []Account{}
	next := ""
	limit := filter.Page.limit()
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		where := []string{"a.deleted_at IS NULL"}
		args := []any{}
		arg := func(value any) string {
			args = append(args, value)
			return fmt.Sprintf("$%d", len(args))
		}
		if filter.ClientID != nil {
			where = append(where, "a.client_id = "+arg(*filter.ClientID))
		}
		if filter.CompanyID != nil {
			where = append(where, "a.company_id = "+arg(*filter.CompanyID))
		}
		if filter.Kind != "" {
			where = append(where, "a.kind = "+arg(filter.Kind))
		}
		if filter.Status != "" {
			where = append(where, "a.status = "+arg(filter.Status))
		}
		if term := strings.TrimSpace(filter.Query); term != "" {
			pattern := arg(likePattern(term))
			where = append(where, "(a.display_name ILIKE "+pattern+" OR a.institution_name ILIKE "+pattern+
				" OR a.institution_code ILIKE "+pattern+")")
		}
		if after := filter.Page.After; after != nil {
			where = append(where, "(a.display_name, a.id) > ("+arg(after.Key)+", "+arg(after.ID)+")")
		}
		rows, err := tx.Query(ctx, accountSelect+` WHERE `+strings.Join(where, " AND ")+
			` ORDER BY a.display_name, a.id LIMIT `+arg(limit+1), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanAccount(rows)
			if err != nil {
				return err
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next = EncodeCursor(last.DisplayName, last.ID)
	}
	return out, next, nil
}

func (r *Repository) Get(ctx context.Context, scope db.Scope, id uuid.UUID) (*Account, error) {
	var account *Account
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		a, err := getAccount(ctx, tx, id, false)
		account = a
		return err
	})
	return account, err
}

// companyClient devolve o cliente dono da empresa, ou erro de validação quando ela não existe
// ou está fora do escopo (as duas situações são indistinguíveis de propósito). A linha da empresa
// fica travada em modo compartilhado até o fim da transação: a criação da conta espera uma
// exclusão lógica em andamento e impede que outra comece no meio.
func companyClient(ctx context.Context, tx pgx.Tx, companyID uuid.UUID) (uuid.UUID, error) {
	var clientID uuid.UUID
	err := tx.QueryRow(ctx,
		`SELECT client_id FROM companies WHERE id = $1 AND deleted_at IS NULL FOR SHARE`, companyID).Scan(&clientID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, invalid("company_id", "not_found", "company_id não corresponde a uma empresa existente")
	}
	return clientID, err
}

// Create grava a conta. input traz os campos já validados (ID, ClientID e datas de sistema são ignorados);
// o cliente é sempre o da empresa informada.
func (r *Repository) Create(ctx context.Context, scope db.Scope, input Account, number *SealedNumber, actor Actor) (*Account, error) {
	var account *Account
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		clientID, err := companyClient(ctx, tx, input.CompanyID)
		if err != nil {
			return err
		}
		var masked *string
		var encrypted []byte
		if number != nil {
			masked, encrypted = &number.Masked, number.Encrypted
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx,
			`INSERT INTO financial_accounts
			   (client_id, company_id, kind, display_name, institution_name, institution_code, branch,
			    account_number_masked, account_number_encrypted, currency, opening_balance, opening_balance_date,
			    status, created_by)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::numeric, $12::date, $13, $14)
			 RETURNING id`,
			clientID, input.CompanyID, input.Kind, input.DisplayName, input.InstitutionName, input.InstitutionCode,
			input.Branch, masked, encrypted, input.Currency, input.OpeningBalance, input.OpeningBalanceDate,
			input.Status, actor.UserID).Scan(&id)
		if err != nil {
			return err
		}
		if account, err = getAccount(ctx, tx, id, false); err != nil {
			return err
		}
		return writeLog(ctx, tx, actor, "financial_accounts.created", nil, account)
	})
	if err != nil {
		return nil, translateWrite(err)
	}
	return account, nil
}

// Update aplica mutate sobre a conta bloqueada. Trocar empresa ou moeda de uma conta que já tem
// histórico é recusado: os lançamentos existentes carregam a empresa e a moeda originais.
func (r *Repository) Update(ctx context.Context, scope db.Scope, id uuid.UUID, actor Actor,
	number *NumberChange, mutate func(a *Account) error) (*Account, error) {
	var account *Account
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getAccount(ctx, tx, id, true)
		if err != nil {
			return err
		}
		before := *current
		if err := mutate(current); err != nil {
			return err
		}
		if number == nil && sameAccount(before, *current) {
			account = current
			return nil
		}
		if current.CompanyID != before.CompanyID {
			clientID, err := companyClient(ctx, tx, current.CompanyID)
			if err != nil {
				return err
			}
			if clientID != before.ClientID {
				return invalid("company_id", "invalid_reference", "company_id deve ser uma empresa do mesmo cliente da conta")
			}
		}
		if current.CompanyID != before.CompanyID || current.Currency != before.Currency {
			reasons, err := dependents(ctx, tx, id)
			if err != nil {
				return err
			}
			if len(reasons) > 0 {
				return &BlockedError{Detail: "Empresa e moeda da conta não podem ser alteradas: " +
					strings.Join(reasons, "; ") + "."}
			}
		}
		_, err = tx.Exec(ctx,
			`UPDATE financial_accounts SET company_id = $2, kind = $3, display_name = $4, institution_name = $5,
			        institution_code = $6, branch = $7, currency = $8, opening_balance = $9::numeric,
			        opening_balance_date = $10::date, status = $11
			 WHERE id = $1`,
			id, current.CompanyID, current.Kind, current.DisplayName, current.InstitutionName,
			current.InstitutionCode, current.Branch, current.Currency, current.OpeningBalance,
			current.OpeningBalanceDate, current.Status)
		if err != nil {
			return err
		}
		if number != nil {
			var masked *string
			var encrypted []byte
			if !number.Clear {
				masked, encrypted = &number.Sealed.Masked, number.Sealed.Encrypted
			}
			if _, err := tx.Exec(ctx,
				`UPDATE financial_accounts SET account_number_masked = $2, account_number_encrypted = $3 WHERE id = $1`,
				id, masked, encrypted); err != nil {
				return err
			}
		}
		if account, err = getAccount(ctx, tx, id, false); err != nil {
			return err
		}
		return writeLog(ctx, tx, actor, "financial_accounts.updated", &before, account)
	})
	if err != nil {
		return nil, translateWrite(err)
	}
	return account, nil
}

// Delete faz a exclusão lógica. Conta com histórico não é excluída: deve ser encerrada (status closed).
func (r *Repository) Delete(ctx context.Context, scope db.Scope, id uuid.UUID, actor Actor) error {
	return r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getAccount(ctx, tx, id, true)
		if err != nil {
			return err
		}
		reasons, err := dependents(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(reasons) > 0 {
			return &BlockedError{Detail: "Conta financeira não pode ser excluída: " + strings.Join(reasons, "; ") +
				". Para encerrá-la preservando o histórico, altere o status para closed."}
		}
		if _, err := tx.Exec(ctx, `UPDATE financial_accounts SET deleted_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return writeLog(ctx, tx, actor, "financial_accounts.deleted", current, nil)
	})
}

func dependents(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]string, error) {
	var movements, transactions, statements, ingestions bool
	err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM financial_movements WHERE financial_account_id = $1),
		        EXISTS (SELECT 1 FROM transactions WHERE financial_account_id = $1),
		        EXISTS (SELECT 1 FROM bank_statements WHERE financial_account_id = $1),
		        EXISTS (SELECT 1 FROM ingestions WHERE financial_account_id = $1)`, id).
		Scan(&movements, &transactions, &statements, &ingestions)
	if err != nil {
		return nil, err
	}
	var reasons []string
	if movements {
		reasons = append(reasons, "há movimentações financeiras vinculadas")
	}
	if transactions {
		reasons = append(reasons, "há transações vinculadas")
	}
	if statements {
		reasons = append(reasons, "há extratos bancários vinculados")
	}
	if ingestions {
		reasons = append(reasons, "há importações de arquivo vinculadas")
	}
	return reasons, nil
}

func sameAccount(a, b Account) bool {
	left, errLeft := json.Marshal(a)
	right, errRight := json.Marshal(b)
	return errLeft == nil && errRight == nil && string(left) == string(right)
}
