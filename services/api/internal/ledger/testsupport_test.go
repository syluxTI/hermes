package ledger

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// env reúne o que os testes de banco precisam: o repositório sob teste (papel da aplicação, com RLS)
// e a conexão administrativa, usada só para montar a massa.
type env struct {
	t     *testing.T
	admin *pgxpool.Pool
	repo  *Repository
	fx    dbtest.Fixture
}

func newEnv(t *testing.T) *env {
	t.Helper()
	app := dbtest.App(t)
	admin := dbtest.Admin(t)
	return &env{t: t, admin: admin, repo: NewRepository(app), fx: dbtest.NewFixture(t, admin)}
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func randomHex(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(buf)
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.admin.Exec(ctxT(e.t), sql, args...); err != nil {
		e.t.Fatalf("massa de teste: %v", err)
	}
}

func (e *env) insert(sql string, args ...any) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	if err := e.admin.QueryRow(ctxT(e.t), sql, args...).Scan(&id); err != nil {
		e.t.Fatalf("massa de teste: %v", err)
	}
	return id
}

func (e *env) seedIngestion(fx dbtest.Fixture, fileName string) uuid.UUID {
	e.t.Helper()
	return e.insert(
		`INSERT INTO ingestions (client_id, company_id, financial_account_id, target, uploaded_by, file_name, file_size,
			storage_key, checksum_sha256, detected_format, status, imported_at, imported_by)
		 VALUES ($1, $2, $3, 'transactions', $4, $5, 123, $6, $7, 'csv', 'imported', now(), $4) RETURNING id`,
		fx.ClientID, fx.CompanyID, fx.AccountID, fx.UserID, fileName, "teste/"+uuid.NewString(), randomHex(e.t))
}

// seedRaw grava um raw_record com o hash do JSON canônico do payload.
// ingestionID nulo cria um registro de origem manual.
func (e *env) seedRaw(fx dbtest.Fixture, ingestionID *uuid.UUID, payload map[string]any) uuid.UUID {
	e.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		e.t.Fatal(err)
	}
	kind, provider := "file", "csv"
	if ingestionID == nil {
		kind, provider = "manual", "manual"
	}
	return e.insert(
		`INSERT INTO raw_records (client_id, source_kind, ingestion_id, provider_key, record_type, payload, payload_hash)
		 VALUES ($1, $2, $3, $4, 'transaction', $5::jsonb, $6) RETURNING id`,
		fx.ClientID, kind, ingestionID, provider, string(raw), sha256Hex(raw))
}

type txSeed struct {
	Company        uuid.UUID
	Account        *uuid.UUID
	Ingestion      *uuid.UUID
	Manual         bool
	Direction      string
	Kind           string
	Status         string
	Reconciliation string
	Gross          string
	Net            *string
	Fee            *string
	Tax            *string
	Discount       *string
	Currency       string
	OccurredAt     time.Time
	Competence     string
	Description    string
	Deleted        bool
}

func strp(s string) *string { return &s }

var baseTime = time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)

// seedTx insere uma transação com raw_record próprio. Sem ingestão e sem Manual, cria uma ingestão.
func (e *env) seedTx(fx dbtest.Fixture, s txSeed) uuid.UUID {
	e.t.Helper()
	if s.Company == uuid.Nil {
		s.Company = fx.CompanyID
	}
	if s.Direction == "" {
		s.Direction = "inflow"
	}
	if s.Kind == "" {
		s.Kind = "sale"
	}
	if s.Status == "" {
		s.Status = "pending"
	}
	if s.Reconciliation == "" {
		s.Reconciliation = "unreconciled"
	}
	if s.Gross == "" {
		s.Gross = "100"
	}
	if s.Currency == "" {
		s.Currency = "BRL"
	}
	if s.OccurredAt.IsZero() {
		s.OccurredAt = baseTime
	}
	if s.Competence == "" {
		s.Competence = s.OccurredAt.In(txfilter.Location()).Format(time.DateOnly)
	}
	sourceKind, sourceSystem := "file", "csv"
	var justification *string
	if s.Manual {
		sourceKind, sourceSystem = "manual", "manual"
		justification = strp("lançamento de teste")
		s.Ingestion = nil
	} else if s.Ingestion == nil {
		id := e.seedIngestion(fx, "arquivo.csv")
		s.Ingestion = &id
	}
	rawID := e.seedRaw(fx, s.Ingestion, map[string]any{"valor": s.Gross, "descricao": s.Description})
	key := uuid.NewString()
	var deletedAt *time.Time
	if s.Deleted {
		now := time.Now()
		deletedAt = &now
	}
	return e.insert(
		`INSERT INTO transactions (client_id, company_id, financial_account_id, source_kind, source_system,
			source_record_id, raw_record_id, ingestion_id, direction, kind, gross_amount, net_amount, fee_amount,
			tax_amount, discount_amount, currency, occurred_at, competence_date, description, status,
			reconciliation_status, idempotency_key, justification, deleted_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::numeric, $12::numeric, $13::numeric, $14::numeric,
			$15::numeric, $16, $17, $18::date, $19, $20, $21, $6, $22, $23) RETURNING id`,
		fx.ClientID, s.Company, s.Account, sourceKind, sourceSystem, key, rawID, s.Ingestion, s.Direction, s.Kind,
		s.Gross, s.Net, s.Fee, s.Tax, s.Discount, s.Currency, s.OccurredAt, s.Competence, s.Description, s.Status,
		s.Reconciliation, justification, deletedAt)
}

type movementSeed struct {
	Statement    *uuid.UUID
	Transaction  *uuid.UUID
	Ingestion    *uuid.UUID
	Account      uuid.UUID
	Direction    string
	Amount       string
	Currency     string
	BalanceAfter *string
	OccurredAt   time.Time
	Description  string
	Document     *string
	Counterparty *string
}

func (e *env) seedMovement(fx dbtest.Fixture, s movementSeed) uuid.UUID {
	e.t.Helper()
	if s.Direction == "" {
		s.Direction = "inflow"
	}
	if s.Amount == "" {
		s.Amount = "10"
	}
	if s.Currency == "" {
		s.Currency = "BRL"
	}
	if s.OccurredAt.IsZero() {
		s.OccurredAt = baseTime
	}
	if s.Account == uuid.Nil {
		s.Account = fx.AccountID
	}
	if s.Ingestion == nil {
		id := e.seedIngestion(fx, "extrato.ofx")
		s.Ingestion = &id
	}
	rawID := e.seedRaw(fx, s.Ingestion, map[string]any{"valor": s.Amount, "historico": s.Description})
	key := uuid.NewString()
	return e.insert(
		`INSERT INTO financial_movements (client_id, company_id, bank_statement_id, financial_account_id, transaction_id,
			source_kind, source_system, source_record_id, ingestion_id, direction, amount, currency, balance_after,
			occurred_at, description, document_number, counterparty_name, raw_record_id, idempotency_key)
		 VALUES ($1, $2, $3, $4, $5, 'file', 'ofx', $6, $7, $8, $9::numeric, $10, $11::numeric, $12, $13, $14, $15, $16, $6)
		 RETURNING id`,
		fx.ClientID, fx.CompanyID, s.Statement, s.Account, s.Transaction, key, s.Ingestion, s.Direction, s.Amount,
		s.Currency, s.BalanceAfter, s.OccurredAt, s.Description, s.Document, s.Counterparty, rawID)
}

func (e *env) seedStatement(fx dbtest.Fixture, periodStart, periodEnd, opening, closing *string, declared int) uuid.UUID {
	e.t.Helper()
	return e.insert(
		`INSERT INTO bank_statements (client_id, company_id, financial_account_id, period_start, period_end,
			opening_balance, closing_balance, source_kind, checksum, movement_count)
		 VALUES ($1, $2, $3, $4::date, $5::date, $6::numeric, $7::numeric, 'file', $8, $9) RETURNING id`,
		fx.ClientID, fx.CompanyID, fx.AccountID, periodStart, periodEnd, opening, closing, randomHex(e.t), declared)
}

func (e *env) seedFee(fx dbtest.Fixture, transactionID uuid.UUID, feeType, charged, currency string,
	expected *string, expectedSource string) uuid.UUID {
	e.t.Helper()
	var rawID uuid.UUID
	if err := e.admin.QueryRow(ctxT(e.t),
		`SELECT raw_record_id FROM transactions WHERE id = $1`, transactionID).Scan(&rawID); err != nil {
		e.t.Fatal(err)
	}
	return e.insert(
		`INSERT INTO payment_fees (client_id, transaction_id, fee_type, charged_amount, expected_amount,
			expected_source, currency, provider_key, raw_record_id)
		 VALUES ($1, $2, $3, $4::numeric, $5::numeric, $6, $7, 'csv', $8) RETURNING id`,
		fx.ClientID, transactionID, feeType, charged, expected, expectedSource, currency, rawID)
}

func mustFilter(t *testing.T, query string) txfilter.Filter {
	t.Helper()
	values, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	f, errs := txfilter.FromQuery(values)
	if len(errs) > 0 {
		t.Fatalf("filtro %q inválido: %v", query, errs)
	}
	return f
}

func mustQuery(t *testing.T, query string) url.Values {
	t.Helper()
	values, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	return values
}

// allTransactions percorre todas as páginas e falha se algum registro se repetir.
func (e *env) allTransactions(filter txfilter.Filter, sort string, limit int, between func(page int)) []Transaction {
	e.t.Helper()
	var out []Transaction
	seen := map[uuid.UUID]bool{}
	cursor := ""
	for page := 1; page < 1000; page++ {
		items, info, err := e.repo.ListTransactions(ctxT(e.t), e.fx.Scope(), filter, sort, limit, cursor)
		if err != nil {
			e.t.Fatalf("listagem (página %d): %v", page, err)
		}
		if len(items) > limit {
			e.t.Fatalf("página %d com %d itens, limite %d", page, len(items), limit)
		}
		for _, item := range items {
			if seen[item.ID] {
				e.t.Fatalf("registro %s repetido na página %d (ordenação %s)", item.ID, page, sort)
			}
			seen[item.ID] = true
			out = append(out, item)
		}
		if !info.HasMore {
			if info.NextCursor != "" {
				e.t.Fatalf("next_cursor presente sem has_more")
			}
			return out
		}
		if info.NextCursor == "" {
			e.t.Fatalf("has_more sem next_cursor")
		}
		cursor = info.NextCursor
		if between != nil {
			between(page)
		}
	}
	e.t.Fatal("paginação não terminou")
	return nil
}

func idSet(items []Transaction) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	for _, item := range items {
		out[item.ID] = true
	}
	return out
}
