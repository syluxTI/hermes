package reconciliation

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/reconciliation/engine"
)

// fixedSettings devolve os padrões de BR-027 sem depender de instance_settings, que outros testes
// alteram no mesmo banco. Cada teste pode trocar um valor para exercitar o congelamento do ruleset.
type fixedSettings struct {
	mu     sync.Mutex
	values map[string]string
}

func defaultSettings() *fixedSettings {
	return &fixedSettings{values: map[string]string{
		settingToleranceAbsolute: "0.01", settingToleranceRelative: "0.0001", settingDateWindow: "3",
		settingSettlementWindow: "7", settingAutoConfidence: "0.90", settingReviewFloor: "0.70",
		settingMaterialDifference: "100.00",
	}}
}

func (f *fixedSettings) set(key, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values[key] = value
}

func (f *fixedSettings) Decimal(_ context.Context, key string) (decimal.Decimal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return decimal.NewFromString(f.values[key])
}

func (f *fixedSettings) Int(_ context.Context, key string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int
	_, err := fmt.Sscanf(f.values[key], "%d", &n)
	return n, err
}

// fakeQueue registra o que foi enfileirado. A transação recebida precisa estar viva: o dublê a usa.
type fakeQueue struct {
	mu       sync.Mutex
	enqueued []enqueuedTask
	notified []string
}

type enqueuedTask struct {
	Queue, Type, Key string
	ClientID         *uuid.UUID
	Payload          any
}

func (q *fakeQueue) EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, clientID *uuid.UUID,
	payload any, idempotencyKey string) (uuid.UUID, error) {
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
		return uuid.Nil, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.enqueued = append(q.enqueued, enqueuedTask{Queue: queue, Type: taskType, Key: idempotencyKey,
		ClientID: clientID, Payload: payload})
	return uuid.New(), nil
}

func (q *fakeQueue) Notify(_ context.Context, queue string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.notified = append(q.notified, queue)
}

type env struct {
	t        *testing.T
	app      *db.DB
	admin    *pgxpool.Pool
	settings *fixedSettings
	queue    *fakeQueue
	service  *Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	app := dbtest.App(t)
	admin := dbtest.Admin(t)
	settings := defaultSettings()
	queue := &fakeQueue{}
	return &env{t: t, app: app, admin: admin, settings: settings, queue: queue,
		service: NewService(NewRepository(app), settings, queue)}
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func str(v string) *string { return &v }
func num(v int) *int       { return &v }

// day devolve o meio-dia (horário de Brasília) do dia de março de 2026 informado.
func day(d int) time.Time {
	return time.Date(2026, 3, d, 15, 0, 0, 0, time.UTC)
}

func dayPtr(d int) *time.Time {
	v := day(d)
	return &v
}

type txSeed struct {
	ExternalID  string // vazio: linha de arquivo sem identificador (source_record_id "h:...")
	Gross       string
	Net         *string
	Fee         *string
	Tax         *string
	Discount    *string
	Currency    string
	Direction   string
	Status      string
	OccurredAt  time.Time
	SettledAt   *time.Time
	Description string
	Name        *string
	TaxID       *string
	Reference   *string
	Installment *int
	InstTotal   *int
	NoAccount   bool
	AccountID   *uuid.UUID
	ChargeID    string
	Sequence    *int64
	Deleted     bool
}

func (e *env) seedRaw(clientID uuid.UUID, recordType string) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO raw_records (client_id, source_kind, provider_key, record_type, payload, payload_hash)
		VALUES ($1, 'manual', 'teste', $2, '{"origem":"teste"}'::jsonb, repeat('a', 64)) RETURNING id`,
		clientID, recordType).Scan(&id)
	if err != nil {
		e.t.Fatalf("raw_record: %v", err)
	}
	return id
}

func (e *env) seedTx(f dbtest.Fixture, s txSeed) uuid.UUID {
	e.t.Helper()
	if s.Currency == "" {
		s.Currency = "BRL"
	}
	if s.Direction == "" {
		s.Direction = "inflow"
	}
	if s.Status == "" {
		s.Status = "settled"
	}
	if s.OccurredAt.IsZero() {
		s.OccurredAt = day(10)
	}
	account := &f.AccountID
	if s.AccountID != nil {
		account = s.AccountID
	}
	if s.NoAccount {
		account = nil
	}
	sourceID := "h:" + uuid.NewString() + "#1"
	if s.ExternalID != "" {
		sourceID = "id:" + s.ExternalID
	}
	metadata := "{}"
	if s.ChargeID != "" {
		raw, _ := json.Marshal(map[string]string{"charge_id": s.ChargeID})
		metadata = string(raw)
	}
	var deleted *time.Time
	if s.Deleted {
		now := time.Now()
		deleted = &now
	}
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO transactions (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, raw_record_id, direction, kind, gross_amount, net_amount, fee_amount, tax_amount,
		        discount_amount, currency, occurred_at, settled_at, competence_date, counterparty_name,
		        counterparty_tax_id, description, installment_number, installment_total, external_reference, status,
		        metadata, idempotency_key, source_sequence, deleted_at)
		VALUES ($1, $2, $3, 'file', 'file:vendas', $4, $5, $6, 'sale', $7::numeric, $8::numeric, $9::numeric,
		        $10::numeric, $11::numeric, $12, $13, $14, ($13::timestamptz AT TIME ZONE 'America/Sao_Paulo')::date,
		        $15, $16, $17, $18, $19, $20, $21, $22::jsonb, $23, $24, $25)
		RETURNING id`,
		f.ClientID, f.CompanyID, account, sourceID, e.seedRaw(f.ClientID, "transaction"), s.Direction, s.Gross,
		s.Net, s.Fee, s.Tax, s.Discount, s.Currency, s.OccurredAt, s.SettledAt, s.Name, s.TaxID, s.Description,
		s.Installment, s.InstTotal, s.Reference, s.Status, metadata, uuid.NewString(), s.Sequence, deleted).Scan(&id)
	if err != nil {
		e.t.Fatalf("transação: %v", err)
	}
	return id
}

type movSeed struct {
	ExternalID  string
	Amount      string
	Currency    string
	Direction   string
	OccurredAt  time.Time
	Description string
	Document    *string
	Name        *string
	TaxID       *string
	AccountID   *uuid.UUID
	Sequence    *int64
}

func (e *env) seedMov(f dbtest.Fixture, s movSeed) uuid.UUID {
	e.t.Helper()
	if s.Currency == "" {
		s.Currency = "BRL"
	}
	if s.Direction == "" {
		s.Direction = "inflow"
	}
	if s.OccurredAt.IsZero() {
		s.OccurredAt = day(10)
	}
	account := f.AccountID
	if s.AccountID != nil {
		account = *s.AccountID
	}
	sourceID := "h:" + uuid.NewString() + "#1"
	if s.ExternalID != "" {
		sourceID = "id:" + s.ExternalID
	}
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO financial_movements (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, direction, amount, currency, occurred_at, description, document_number,
		        counterparty_name, counterparty_tax_id, raw_record_id, idempotency_key, source_sequence)
		VALUES ($1, $2, $3, 'file', 'file:extrato', $4, $5, $6::numeric, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		RETURNING id`,
		f.ClientID, f.CompanyID, account, sourceID, s.Direction, s.Amount, s.Currency, s.OccurredAt, s.Description,
		s.Document, s.Name, s.TaxID, e.seedRaw(f.ClientID, "bank_movement"), uuid.NewString(), s.Sequence).Scan(&id)
	if err != nil {
		e.t.Fatalf("movimentação: %v", err)
	}
	return id
}

// secondAccount cria outra conta financeira para o mesmo cliente.
func (e *env) secondAccount(f dbtest.Fixture) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO financial_accounts (client_id, company_id, kind, display_name, institution_name)
		VALUES ($1, $2, 'bank_account', $3, 'Outro Banco') RETURNING id`,
		f.ClientID, f.CompanyID, "Segunda conta "+uuid.NewString()[:6]).Scan(&id)
	if err != nil {
		e.t.Fatalf("conta: %v", err)
	}
	return id
}

// run cria e executa uma conciliação de março de 2026 para o cliente, devolvendo a execução concluída.
func (e *env) run(f dbtest.Fixture) *Run {
	e.t.Helper()
	return e.runScoped(f, CreateRunRequest{ClientID: f.ClientID.String(), PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"})
}

func (e *env) runScoped(f dbtest.Fixture, req CreateRunRequest) *Run {
	e.t.Helper()
	ctx := ctxT(e.t)
	run, fields, err := e.service.CreateRun(ctx, f.Scope(), req, RequestInfo{RequestID: "teste"})
	if err != nil {
		e.t.Fatalf("criação da execução falhou: %v", err)
	}
	if len(fields) > 0 {
		e.t.Fatalf("criação da execução recusada: %+v", fields)
	}
	if run.Status != RunQueued || run.Counts != nil {
		e.t.Fatalf("execução recém-criada deveria estar na fila e sem contagens: %+v", run)
	}
	if err := e.service.Execute(ctx, run.ID); err != nil {
		e.t.Fatalf("execução falhou: %v", err)
	}
	done, err := e.service.GetRun(ctx, f.Scope(), run.ID)
	if err != nil {
		e.t.Fatalf("releitura da execução falhou: %v", err)
	}
	if done.Status != RunCompleted || done.Counts == nil {
		e.t.Fatalf("execução não concluiu: status=%s motivo=%v", done.Status, done.FailureReason)
	}
	return done
}

// items devolve todos os resultados de uma execução, na ordem do motor.
func (e *env) items(f dbtest.Fixture, runID uuid.UUID) []Item {
	e.t.Helper()
	var out []Item
	cursor := ""
	for {
		page, next, err := e.service.ListItems(ctxT(e.t), f.Scope(), ItemFilter{RunID: &runID, Limit: 200, Cursor: cursor})
		if err != nil {
			e.t.Fatalf("listagem dos resultados falhou: %v", err)
		}
		out = append(out, page...)
		if !next.HasMore {
			return out
		}
		cursor = next.NextCursor
	}
}

// itemOf devolve o resultado vigente do registro.
func (e *env) itemOf(f dbtest.Fixture, kind string, id uuid.UUID) *ItemDetail {
	e.t.Helper()
	active := true
	filter := ItemFilter{Active: &active, Limit: 5}
	if kind == KindTransaction {
		filter.TransactionID = &id
	} else {
		filter.MovementID = &id
	}
	list, _, err := e.service.ListItems(ctxT(e.t), f.Scope(), filter)
	if err != nil {
		e.t.Fatalf("busca do resultado vigente falhou: %v", err)
	}
	if len(list) != 1 {
		e.t.Fatalf("esperava exatamente um resultado vigente para %s %s, vieram %d", kind, id, len(list))
	}
	detail, err := e.service.GetItem(ctxT(e.t), f.Scope(), list[0].ID)
	if err != nil {
		e.t.Fatalf("detalhe do resultado falhou: %v", err)
	}
	return detail
}

func (e *env) noActiveItem(f dbtest.Fixture, kind string, id uuid.UUID) {
	e.t.Helper()
	active := true
	filter := ItemFilter{Active: &active}
	if kind == KindTransaction {
		filter.TransactionID = &id
	} else {
		filter.MovementID = &id
	}
	list, _, err := e.service.ListItems(ctxT(e.t), f.Scope(), filter)
	if err != nil {
		e.t.Fatal(err)
	}
	if len(list) != 0 {
		e.t.Fatalf("%s %s não deveria ter resultado vigente, tem %d (%s)", kind, id, len(list), list[0].Status)
	}
}

func (e *env) txStatus(id uuid.UUID) string {
	e.t.Helper()
	var status string
	if err := e.admin.QueryRow(context.Background(),
		`SELECT reconciliation_status FROM transactions WHERE id = $1`, id).Scan(&status); err != nil {
		e.t.Fatal(err)
	}
	return status
}

func (e *env) movLink(id uuid.UUID) *uuid.UUID {
	e.t.Helper()
	var link *uuid.UUID
	if err := e.admin.QueryRow(context.Background(),
		`SELECT transaction_id FROM financial_movements WHERE id = $1`, id).Scan(&link); err != nil {
		e.t.Fatal(err)
	}
	return link
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.admin.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func criteria(t *testing.T, raw json.RawMessage) map[string]engine.Criterion {
	t.Helper()
	var list []engine.Criterion
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("critérios ilegíveis: %v", err)
	}
	out := map[string]engine.Criterion{}
	for _, c := range list {
		out[c.Key] = c
	}
	return out
}

func deref(v *string) string {
	if v == nil {
		return "<nil>"
	}
	return *v
}

func expectItem(t *testing.T, item *ItemDetail, status, matchType, reason string) {
	t.Helper()
	if item.Status != status || item.MatchType != matchType || item.ReasonCode != reason {
		t.Fatalf("resultado %s/%s/%s, esperado %s/%s/%s — %s", item.Status, item.MatchType, item.ReasonCode,
			status, matchType, reason, item.Justification)
	}
}
