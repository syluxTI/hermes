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

type Client struct {
	ID          uuid.UUID  `json:"id"`
	LegalName   string     `json:"legal_name"`
	TradeName   *string    `json:"trade_name"`
	TaxID       string     `json:"tax_id"`
	Status      string     `json:"status"`
	OnboardedAt *time.Time `json:"onboarded_at"`
	Contacts    []Contact  `json:"contacts"`
	Notes       *string    `json:"notes"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// ClientInput são os dados já validados para criar um cliente.
type ClientInput struct {
	LegalName string
	TradeName *string
	TaxID     string
	Contacts  []Contact
	Notes     *string
}

type ClientFilter struct {
	Query  string
	Status string
	Page   PageRequest
}

type Repository struct {
	database *db.DB
}

func NewRepository(database *db.DB) *Repository {
	return &Repository{database: database}
}

const clientColumns = `id, legal_name, trade_name, tax_id, status, onboarded_at, contacts, notes, created_at, updated_at`

func scanClient(row pgx.Row) (Client, error) {
	var c Client
	err := row.Scan(&c.ID, &c.LegalName, &c.TradeName, &c.TaxID, &c.Status, &c.OnboardedAt,
		&c.Contacts, &c.Notes, &c.CreatedAt, &c.UpdatedAt)
	if c.Contacts == nil {
		c.Contacts = []Contact{}
	}
	return c, err
}

// List devolve até limit clientes do escopo, em ordem de razão social.
func (r *Repository) List(ctx context.Context, scope db.Scope, limit int) ([]Client, error) {
	clients, _, err := r.ListPage(ctx, scope, ClientFilter{Page: PageRequest{Limit: limit}})
	return clients, err
}

// ListPage pagina por (legal_name, id): a posição é uma chave, não um deslocamento,
// então inserções entre duas chamadas não repetem nem pulam itens.
func (r *Repository) ListPage(ctx context.Context, scope db.Scope, filter ClientFilter) ([]Client, string, error) {
	out := []Client{}
	next := ""
	limit := filter.Page.limit()
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		where := []string{"deleted_at IS NULL"}
		args := []any{}
		arg := func(value any) string {
			args = append(args, value)
			return fmt.Sprintf("$%d", len(args))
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
			`SELECT `+clientColumns+` FROM clients WHERE `+strings.Join(where, " AND ")+
				` ORDER BY legal_name, id LIMIT `+arg(limit+1), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanClient(rows)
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

func (r *Repository) Get(ctx context.Context, scope db.Scope, id uuid.UUID) (*Client, error) {
	var client *Client
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := getClient(ctx, tx, id, false)
		client = c
		return err
	})
	return client, err
}

func getClient(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*Client, error) {
	suffix := ""
	if lock {
		suffix = ` FOR UPDATE`
	}
	return getClientWith(ctx, tx, id, suffix)
}

// getClientShared lê o cliente travando a linha em modo compartilhado: quem cria um filho (empresa)
// espera uma exclusão lógica em andamento e impede que outra comece até o fim da transação, sem
// bloquear outras criações simultâneas.
func getClientShared(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Client, error) {
	return getClientWith(ctx, tx, id, ` FOR SHARE`)
}

func getClientWith(ctx context.Context, tx pgx.Tx, id uuid.UUID, lockClause string) (*Client, error) {
	query := `SELECT ` + clientColumns + ` FROM clients WHERE id = $1 AND deleted_at IS NULL` + lockClause
	c, err := scanClient(tx.QueryRow(ctx, query, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// Create mantém a assinatura original do pacote; não valida dígitos verificadores
// (a validação de CNPJ fica na camada HTTP).
func (r *Repository) Create(ctx context.Context, scope db.Scope, legalName, tradeName, taxID string, createdBy uuid.UUID) (*Client, error) {
	actor := Actor{}
	if createdBy != uuid.Nil {
		actor.UserID = &createdBy
	}
	return r.CreateClient(ctx, scope, ClientInput{
		LegalName: legalName,
		TradeName: trimmedPtr(&tradeName),
		TaxID:     taxID,
	}, actor)
}

func (r *Repository) CreateClient(ctx context.Context, scope db.Scope, input ClientInput, actor Actor) (*Client, error) {
	var client *Client
	contacts := input.Contacts
	if contacts == nil {
		contacts = []Contact{}
	}
	contactsJSON, err := json.Marshal(contacts)
	if err != nil {
		return nil, err
	}
	err = r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := scanClient(tx.QueryRow(ctx,
			`INSERT INTO clients (legal_name, trade_name, tax_id, status, contacts, notes, created_by)
			 VALUES ($1, $2, $3, 'onboarding', $4::jsonb, $5, $6) RETURNING `+clientColumns,
			input.LegalName, input.TradeName, input.TaxID, string(contactsJSON), input.Notes, actor.UserID))
		if err != nil {
			return err
		}
		client = &c
		return writeLog(ctx, tx, c.ID, actor, "clients.created", "client", c.ID, nil, c)
	})
	if err != nil {
		return nil, translateWrite(err)
	}
	return client, nil
}

// UpdateClient carrega o cliente com bloqueio, aplica mutate e grava o resultado com before/after.
// mutate só deve tocar legal_name, trade_name, status, contacts e notes.
func (r *Repository) UpdateClient(ctx context.Context, scope db.Scope, id uuid.UUID, actor Actor,
	mutate func(c *Client) error) (*Client, error) {
	var client *Client
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getClient(ctx, tx, id, true)
		if err != nil {
			return err
		}
		before := *current
		before.Contacts = append([]Contact{}, current.Contacts...)
		if err := mutate(current); err != nil {
			return err
		}
		if current.Contacts == nil {
			current.Contacts = []Contact{}
		}
		if sameJSON(before, *current) {
			client = current
			return nil
		}
		contactsJSON, err := json.Marshal(current.Contacts)
		if err != nil {
			return err
		}
		// onboarded_at registra a primeira vez que o cliente ficou ativo, qualquer que seja o caminho
		// (direto da implantação ou passando por suspenso ou arquivado); depois disso não muda.
		updated, err := scanClient(tx.QueryRow(ctx,
			`UPDATE clients SET legal_name = $2, trade_name = $3, status = $4, contacts = $5::jsonb, notes = $6,
			        onboarded_at = CASE WHEN onboarded_at IS NULL AND $4 = 'active' THEN now() ELSE onboarded_at END
			 WHERE id = $1 RETURNING `+clientColumns,
			id, current.LegalName, current.TradeName, current.Status, string(contactsJSON), current.Notes))
		if err != nil {
			return err
		}
		client = &updated
		return writeLog(ctx, tx, id, actor, "clients.updated", "client", id, before, updated)
	})
	if err != nil {
		return nil, translateWrite(err)
	}
	return client, nil
}

// DeleteClient faz a exclusão lógica. É recusada enquanto houver empresa ou conta não excluída,
// ou qualquer dado financeiro, porque o histórico financeiro não pode ficar sem titular.
func (r *Repository) DeleteClient(ctx context.Context, scope db.Scope, id uuid.UUID, actor Actor) error {
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getClient(ctx, tx, id, true)
		if err != nil {
			return err
		}
		var companies, accounts int
		var ingestions, transactions, movements, statements bool
		err = tx.QueryRow(ctx,
			`SELECT (SELECT count(*) FROM companies WHERE client_id = $1 AND deleted_at IS NULL),
			        (SELECT count(*) FROM financial_accounts WHERE client_id = $1 AND deleted_at IS NULL),
			        EXISTS (SELECT 1 FROM ingestions WHERE client_id = $1),
			        EXISTS (SELECT 1 FROM transactions WHERE client_id = $1),
			        EXISTS (SELECT 1 FROM financial_movements WHERE client_id = $1),
			        EXISTS (SELECT 1 FROM bank_statements WHERE client_id = $1)`, id).
			Scan(&companies, &accounts, &ingestions, &transactions, &movements, &statements)
		if err != nil {
			return err
		}
		blocked := &BlockedError{Subject: "Cliente",
			Hint: "Para encerrar o relacionamento preservando o histórico, altere o status para archived."}
		if companies > 0 {
			blocked.Reasons = append(blocked.Reasons, fmt.Sprintf("há %d empresa(s) ativa(s) vinculada(s)", companies))
		}
		if accounts > 0 {
			blocked.Reasons = append(blocked.Reasons, fmt.Sprintf("há %d conta(s) financeira(s) ativa(s)", accounts))
		}
		blocked.Reasons = append(blocked.Reasons, financialReasons(ingestions, transactions, movements, statements)...)
		if len(blocked.Reasons) > 0 {
			return blocked
		}
		if _, err := tx.Exec(ctx, `UPDATE clients SET deleted_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return writeLog(ctx, tx, id, actor, "clients.deleted", "client", id, current, nil)
	})
	return translateWrite(err)
}

func financialReasons(ingestions, transactions, movements, statements bool) []string {
	var reasons []string
	if ingestions {
		reasons = append(reasons, "há importações de arquivo registradas")
	}
	if transactions {
		reasons = append(reasons, "há transações registradas")
	}
	if movements {
		reasons = append(reasons, "há movimentações financeiras registradas")
	}
	if statements {
		reasons = append(reasons, "há extratos bancários registrados")
	}
	return reasons
}

func sameJSON(a, b any) bool {
	left, errLeft := json.Marshal(a)
	right, errRight := json.Marshal(b)
	return errLeft == nil && errRight == nil && string(left) == string(right)
}
