// Package audittest monta a massa de teste da Fase 7 (auditoria, contestação e vazamento) sobre o
// PostgreSQL real: transações, taxas, extrato, contratos com cláusulas e resultados de conciliação.
// Só é usado por testes; tudo o que cria pertence ao cliente da fixture e some com ela.
package audittest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/audits"
	"github.com/sylux/hermes/services/api/internal/contracts"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// Settings devolve valores fixos, sem depender de instance_settings, que outros testes alteram.
type Settings struct {
	mu     sync.Mutex
	values map[string]string
}

func DefaultSettings() *Settings {
	return &Settings{values: map[string]string{
		"audits.amount_tolerance": "0.01", "leakage.receipt_grace_days": "30", "leakage.recurrence_min_months": "3",
		"leakage.amount_tolerance": "0.01",
	}}
}

func (s *Settings) Set(key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = value
}

func (s *Settings) Decimal(_ context.Context, key string) (decimal.Decimal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return decimal.NewFromString(s.values[key])
}

func (s *Settings) Int(_ context.Context, key string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int
	_, err := fmt.Sscanf(s.values[key], "%d", &n)
	return n, err
}

type Task struct {
	Queue, Type, Key string
	ClientID         *uuid.UUID
	Payload          json.RawMessage
}

// Queue registra o que foi enfileirado; a transação recebida precisa estar viva.
type Queue struct {
	mu       sync.Mutex
	Enqueued []Task
	Notified []string
}

func (q *Queue) EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, clientID *uuid.UUID, payload any, key string) (uuid.UUID, error) {
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
		return uuid.Nil, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return uuid.Nil, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.Enqueued = append(q.Enqueued, Task{Queue: queue, Type: taskType, Key: key, ClientID: clientID, Payload: raw})
	return uuid.New(), nil
}

func (q *Queue) Notify(_ context.Context, queue string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.Notified = append(q.Notified, queue)
}

func (q *Queue) Count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.Enqueued)
}

type Env struct {
	T         *testing.T
	App       *db.DB
	Admin     *pgxpool.Pool
	Settings  *Settings
	Queue     *Queue
	Audits    *audits.Service
	Contracts *contracts.Service
}

func New(t *testing.T) *Env {
	t.Helper()
	app, admin := dbtest.App(t), dbtest.Admin(t)
	settings, queue := DefaultSettings(), &Queue{}
	return &Env{T: t, App: app, Admin: admin, Settings: settings, Queue: queue,
		Audits: audits.NewService(app, settings, queue), Contracts: contracts.NewService(app)}
}

func Ctx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func Ptr[T any](v T) *T { return &v }

// At devolve o meio-dia (horário de Brasília) do dia informado em AAAA-MM-DD.
func At(day string) time.Time {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		panic(err)
	}
	return t.Add(15 * time.Hour)
}

// User cria outro usuário ativo (para separação de responsabilidades) e agenda a remoção.
func (e *Env) User() uuid.UUID {
	e.T.Helper()
	var id uuid.UUID
	suffix := uuid.NewString()[:8]
	if err := e.Admin.QueryRow(context.Background(), `INSERT INTO users (email, full_name, password_hash, status)
		VALUES ($1, $2, 'x', 'active') RETURNING id`, "fase7-"+suffix+"@hermes.test", "Fase7 "+suffix).Scan(&id); err != nil {
		e.T.Fatalf("usuário de apoio: %v", err)
	}
	e.T.Cleanup(func() { dbtest.PurgeUser(e.T, e.Admin, id) })
	return id
}

// ScopeOf devolve o escopo da carteira do cliente da fixture para outro usuário.
func ScopeOf(f dbtest.Fixture, user uuid.UUID) db.Scope {
	return db.Scope{UserID: &user, ClientIDs: []uuid.UUID{f.ClientID}}
}

func (e *Env) Raw(clientID uuid.UUID, recordType string) uuid.UUID {
	e.T.Helper()
	var id uuid.UUID
	if err := e.Admin.QueryRow(context.Background(), `
		INSERT INTO raw_records (client_id, source_kind, provider_key, record_type, payload, payload_hash)
		VALUES ($1, 'manual', 'teste', $2, '{"origem":"teste"}'::jsonb, repeat('a', 64)) RETURNING id`,
		clientID, recordType).Scan(&id); err != nil {
		e.T.Fatalf("raw_record: %v", err)
	}
	return id
}

type Tx struct {
	Day string // AAAA-MM-DD
	// OccurredAt, se informado, substitui Day (para testar a virada do dia no fuso da instância).
	OccurredAt  *time.Time
	Kind        string
	Direction   string
	Status      string
	Recon       string
	Gross       string
	Net         *string
	Fee         *string
	Tax         *string
	Discount    *string
	Currency    string
	Description string
	Name        *string
	TaxID       *string
	Reference   *string
	Metadata    map[string]string
	InstTotal   *int
	CompanyID   *uuid.UUID
	NoAccount   bool
}

func (e *Env) Tx(f dbtest.Fixture, s Tx) uuid.UUID {
	e.T.Helper()
	def := func(v *string, d string) {
		if *v == "" {
			*v = d
		}
	}
	def(&s.Kind, "sale")
	def(&s.Direction, "inflow")
	def(&s.Status, "settled")
	def(&s.Recon, "unreconciled")
	def(&s.Currency, "BRL")
	def(&s.Day, "2026-03-10")
	company := f.CompanyID
	if s.CompanyID != nil {
		company = *s.CompanyID
	}
	account := &f.AccountID
	if s.NoAccount {
		account = nil
	}
	metadata := "{}"
	if s.Metadata != nil {
		raw, _ := json.Marshal(s.Metadata)
		metadata = string(raw)
	}
	occurredAt := At(s.Day)
	if s.OccurredAt != nil {
		occurredAt = *s.OccurredAt
	}
	var instNumber *int
	if s.InstTotal != nil {
		instNumber = Ptr(1)
	}
	var id uuid.UUID
	err := e.Admin.QueryRow(context.Background(), `
		INSERT INTO transactions (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, raw_record_id, direction, kind, gross_amount, net_amount, fee_amount, tax_amount,
		        discount_amount, currency, occurred_at, competence_date, counterparty_name, counterparty_tax_id,
		        description, installment_number, installment_total, external_reference, status, reconciliation_status,
		        metadata, idempotency_key)
		VALUES ($1, $2, $3, 'file', 'file:teste', $4, $5, $6, $7, $8::numeric, $9::numeric, $10::numeric, $11::numeric,
		        $12::numeric, $13, $14, ($14::timestamptz AT TIME ZONE 'America/Sao_Paulo')::date, $15, $16, $17, $18, $19,
		        $20, $21, $22, $23::jsonb, $24)
		RETURNING id`,
		f.ClientID, company, account, "h:"+uuid.NewString()+"#1", e.Raw(f.ClientID, "transaction"), s.Direction, s.Kind,
		s.Gross, s.Net, s.Fee, s.Tax, s.Discount, s.Currency, occurredAt, s.Name, s.TaxID, s.Description, instNumber,
		s.InstTotal, s.Reference, s.Status, s.Recon, metadata, uuid.NewString()).Scan(&id)
	if err != nil {
		e.T.Fatalf("transação: %v", err)
	}
	return id
}

type Fee struct {
	TxID           uuid.UUID
	FeeType        string
	Charged        string
	ChargedRate    *string
	ExpectedAmount *string
	ExpectedRate   *string
	ExpectedSource string
	Currency       string
	Provider       string
}

func (e *Env) Fee(f dbtest.Fixture, s Fee) uuid.UUID {
	e.T.Helper()
	if s.FeeType == "" {
		s.FeeType = "mdr"
	}
	if s.ExpectedSource == "" {
		s.ExpectedSource = "none"
	}
	if s.Currency == "" {
		s.Currency = "BRL"
	}
	if s.Provider == "" {
		s.Provider = "adquirente-teste"
	}
	var id uuid.UUID
	err := e.Admin.QueryRow(context.Background(), `
		INSERT INTO payment_fees (client_id, transaction_id, fee_type, charged_amount, charged_rate, expected_amount,
		        expected_rate, expected_source, currency, provider_key, raw_record_id)
		VALUES ($1, $2, $3, $4::numeric, $5::numeric, $6::numeric, $7::numeric, $8, $9, $10, $11) RETURNING id`,
		f.ClientID, s.TxID, s.FeeType, s.Charged, s.ChargedRate, s.ExpectedAmount, s.ExpectedRate, s.ExpectedSource,
		s.Currency, s.Provider, e.Raw(f.ClientID, "payment_fee")).Scan(&id)
	if err != nil {
		e.T.Fatalf("taxa: %v", err)
	}
	return id
}

// Sale cria uma venda com uma taxa cobrada pelo provedor informado.
func (e *Env) Sale(f dbtest.Fixture, day, gross, provider, charged string) (txID, feeID uuid.UUID) {
	e.T.Helper()
	txID = e.Tx(f, Tx{Day: day, Gross: gross})
	return txID, e.Fee(f, Fee{TxID: txID, Charged: charged, Provider: provider})
}

type Mov struct {
	Day         string
	Direction   string
	Amount      string
	Currency    string
	Description string
	Name        *string
	TxID        *uuid.UUID
}

func (e *Env) Mov(f dbtest.Fixture, s Mov) uuid.UUID {
	e.T.Helper()
	if s.Direction == "" {
		s.Direction = "inflow"
	}
	if s.Currency == "" {
		s.Currency = "BRL"
	}
	if s.Day == "" {
		s.Day = "2026-03-10"
	}
	var id uuid.UUID
	err := e.Admin.QueryRow(context.Background(), `
		INSERT INTO financial_movements (client_id, company_id, financial_account_id, transaction_id, source_kind,
		        source_system, source_record_id, direction, amount, currency, occurred_at, description,
		        counterparty_name, raw_record_id, idempotency_key)
		VALUES ($1, $2, $3, $4, 'file', 'file:extrato', $5, $6, $7::numeric, $8, $9, $10, $11, $12, $13) RETURNING id`,
		f.ClientID, f.CompanyID, f.AccountID, s.TxID, "h:"+uuid.NewString()+"#1", s.Direction, s.Amount, s.Currency,
		At(s.Day), s.Description, s.Name, e.Raw(f.ClientID, "movement"), uuid.NewString()).Scan(&id)
	if err != nil {
		e.T.Fatalf("movimentação: %v", err)
	}
	return id
}

// ReconRun grava uma execução de conciliação concluída cobrindo o período.
func (e *Env) ReconRun(f dbtest.Fixture, start, end string) uuid.UUID {
	e.T.Helper()
	var id uuid.UUID
	err := e.Admin.QueryRow(context.Background(), `
		INSERT INTO reconciliation_runs (client_id, period_start, period_end, engine_version, ruleset_version, ruleset,
		        input_hash, result_hash, status, item_count, requested_by, finished_at)
		VALUES ($1, $2::date, $3::date, 'teste', 'teste', '{}'::jsonb, repeat('a', 64), repeat('b', 64), 'completed', 0, $4, now())
		RETURNING id`, f.ClientID, start, end, f.UserID).Scan(&id)
	if err != nil {
		e.T.Fatalf("execução de conciliação: %v", err)
	}
	return id
}

type ReconItem struct {
	Status      string
	Currency    string
	TxAmount    *string
	MovAmount   *string
	Basis       *string
	TxIDs       []uuid.UUID
	MovIDs      []uuid.UUID
	DuplicateTx *uuid.UUID
}

// ReconItem grava um resultado de conciliação vigente com seus membros.
func (e *Env) ReconItem(f dbtest.Fixture, runID uuid.UUID, s ReconItem) uuid.UUID {
	e.T.Helper()
	if s.Currency == "" {
		s.Currency = "BRL"
	}
	matchType, confidence := "none", (*string)(nil)
	if s.Status == "divergent" || s.Status == "critical_inconsistency" {
		matchType, confidence = "approximate", Ptr("0.8")
	}
	ctx := context.Background()
	var id uuid.UUID
	err := e.Admin.QueryRow(ctx, `
		INSERT INTO reconciliation_items (client_id, run_id, origin, status, match_type, reason_code, confidence, currency,
		        transaction_amount, movement_amount, amount_basis, amount_difference, justification,
		        duplicate_of_transaction_id)
		VALUES ($1, $2, 'engine', $3, $4, 'teste', $5::numeric, $6, $7::numeric, $8::numeric, $9,
		        $7::numeric - $8::numeric, 'resultado de teste', $10) RETURNING id`,
		f.ClientID, runID, s.Status, matchType, confidence, s.Currency, s.TxAmount, s.MovAmount, s.Basis, s.DuplicateTx).Scan(&id)
	if err != nil {
		e.T.Fatalf("resultado de conciliação: %v", err)
	}
	for _, txID := range s.TxIDs {
		if _, err := e.Admin.Exec(ctx, `INSERT INTO reconciliation_item_members (client_id, item_id, side, transaction_id, amount)
			SELECT $1, $2, 'transaction', id, gross_amount FROM transactions WHERE id = $3`, f.ClientID, id, txID); err != nil {
			e.T.Fatalf("membro de conciliação: %v", err)
		}
	}
	for _, movID := range s.MovIDs {
		if _, err := e.Admin.Exec(ctx, `INSERT INTO reconciliation_item_members (client_id, item_id, side, movement_id, amount)
			SELECT $1, $2, 'movement', id, amount FROM financial_movements WHERE id = $3`, f.ClientID, id, movID); err != nil {
			e.T.Fatalf("membro de conciliação: %v", err)
		}
	}
	return id
}

// Document insere um documento com uma versão.
func (e *Env) Document(f dbtest.Fixture, docType string) uuid.UUID {
	e.T.Helper()
	ctx := context.Background()
	sum := strings.Repeat("ab", 32)
	var id uuid.UUID
	if err := e.Admin.QueryRow(ctx, `INSERT INTO documents (client_id, company_id, doc_type, title, retention_basis, uploaded_by)
		VALUES ($1, $2, $3, 'Documento de teste', 'contractual', $4) RETURNING id`,
		f.ClientID, f.CompanyID, docType, f.UserID).Scan(&id); err != nil {
		e.T.Fatalf("documento: %v", err)
	}
	if _, err := e.Admin.Exec(ctx, `INSERT INTO document_versions (client_id, document_id, version, file_name, file_size,
		storage_key, checksum_sha256, page_count) VALUES ($1, $2, 1, 'doc.pdf', 10, $3, $4, 5)`,
		f.ClientID, id, "sha256/ab/ab/"+sum+"/"+id.String(), sum); err != nil {
		e.T.Fatalf("versão do documento: %v", err)
	}
	return id
}

func actor(f dbtest.Fixture) contracts.Actor {
	user := f.UserID
	return contracts.Actor{UserID: &user, RequestID: "teste"}
}

// Contract cria um contrato com a contraparte (nome = provider_key das taxas).
func (e *Env) Contract(f dbtest.Fixture, counterparty, from string, to *string) *contracts.Contract {
	e.T.Helper()
	c, err := e.Contracts.Create(Ctx(e.T), f.Scope(), contracts.ContractInput{
		CompanyID: f.CompanyID, Title: "Credenciamento " + counterparty, CounterpartyName: counterparty,
		CounterpartyKind: "acquirer", EffectiveFrom: from, EffectiveTo: to,
	}, actor(f))
	if err != nil {
		e.T.Fatalf("contrato: %v", err)
	}
	return c
}

func set[T any](v T) contracts.Opt[T] { return contracts.Opt[T]{Set: true, Value: v} }

type Clause struct {
	Type      string // padrão fee_rate
	Rate      string // percentual
	Amount    string // valor fixo (unit currency)
	From      string
	To        *string
	Validated bool
	Document  *uuid.UUID
	Label     string
}

// Clause cria uma cláusula no contrato e, se pedido, a valida.
func (e *Env) Clause(f dbtest.Fixture, contractID uuid.UUID, s Clause) *contracts.Clause {
	e.T.Helper()
	if s.Type == "" {
		s.Type = "fee_rate"
	}
	if s.Label == "" {
		s.Label = "MDR"
	}
	in := contracts.ClauseInput{ClauseType: set(s.Type), Label: set(s.Label), ValidFrom: set(s.From)}
	if s.Amount != "" {
		in.Unit, in.ValueAmount, in.ValueCurrency = set("currency"), set(contracts.Decimal(s.Amount)), set("BRL")
	} else {
		in.Unit, in.ValueRate = set("percent"), set(contracts.Decimal(s.Rate))
	}
	if s.To != nil {
		in.ValidTo = set(*s.To)
	}
	if s.Document != nil {
		in.DocumentID, in.PageNumber, in.TextExcerpt = set(*s.Document), set(2), set("A taxa de desconto será a pactuada nesta cláusula.")
	}
	k, err := e.Contracts.CreateClause(Ctx(e.T), f.Scope(), contractID, in, actor(f))
	if err != nil {
		e.T.Fatalf("cláusula: %v", err)
	}
	if !s.Validated {
		return k
	}
	k, err = e.Contracts.ValidateClause(Ctx(e.T), f.Scope(), k.ID, "validate", "conferido com o contrato", actor(f))
	if err != nil {
		e.T.Fatalf("validação da cláusula: %v", err)
	}
	return k
}

// Audit cria uma auditoria do período e a executa. Devolve a auditoria já executada.
func (e *Env) Audit(f dbtest.Fixture, start, end string) *audits.Audit {
	e.T.Helper()
	a, fields, err := e.Audits.CreateAudit(Ctx(e.T), f.Scope(), audits.CreateAuditRequest{
		ClientID: f.ClientID.String(), PeriodStart: start, PeriodEnd: end, Run: true}, audits.RequestInfo{RequestID: "teste"})
	if err != nil || len(fields) > 0 {
		e.T.Fatalf("criação da auditoria falhou: %v %+v", err, fields)
	}
	return e.Run(f, a.ID)
}

// Run executa a auditoria (já enfileirada) e a devolve.
func (e *Env) Run(f dbtest.Fixture, auditID uuid.UUID) *audits.Audit {
	e.T.Helper()
	if err := e.Audits.Execute(Ctx(e.T), auditID); err != nil {
		e.T.Fatalf("execução da auditoria falhou: %v", err)
	}
	a, err := e.Audits.GetAudit(Ctx(e.T), f.Scope(), auditID)
	if err != nil {
		e.T.Fatalf("leitura da auditoria falhou: %v", err)
	}
	return a
}

// Findings lista os achados vigentes da auditoria, em ordem de data do fato.
func (e *Env) Findings(f dbtest.Fixture, auditID uuid.UUID) []audits.Finding {
	e.T.Helper()
	list, _, err := e.Audits.ListFindings(Ctx(e.T), f.Scope(), audits.FindingFilter{AuditID: &auditID, Limit: 200})
	if err != nil {
		e.T.Fatalf("listagem de achados falhou: %v", err)
	}
	return list
}

// FindingOf devolve o achado vigente da taxa informada.
func (e *Env) FindingOf(f dbtest.Fixture, feeID uuid.UUID) audits.FindingDetail {
	e.T.Helper()
	var id uuid.UUID
	if err := e.Admin.QueryRow(context.Background(), `SELECT id FROM audit_findings WHERE payment_fee_id = $1 AND active`,
		feeID).Scan(&id); err != nil {
		e.T.Fatalf("achado da taxa %s não encontrado: %v", feeID, err)
	}
	d, err := e.Audits.GetFinding(Ctx(e.T), f.Scope(), id)
	if err != nil {
		e.T.Fatalf("leitura do achado falhou: %v", err)
	}
	return *d
}

// Count conta linhas pela conexão administrativa.
func (e *Env) Count(query string, args ...any) int {
	e.T.Helper()
	var n int
	if err := e.Admin.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		e.T.Fatal(err)
	}
	return n
}

// ApprovedFinding leva o achado da taxa até "aprovado" com a classificação pedida: revisado pelo
// usuário da fixture e aprovado por outro usuário, que é devolvido.
func (e *Env) ApprovedFinding(f dbtest.Fixture, feeID uuid.UUID, classification string) (findingID, approver uuid.UUID) {
	e.T.Helper()
	d := e.FindingOf(f, feeID)
	info := audits.RequestInfo{RequestID: "teste"}
	if _, err := e.Audits.Classify(Ctx(e.T), f.Scope(), d.ID, audits.ClassifyRequest{Classification: classification,
		Rationale: "Conferido com o contrato vigente na data do fato."}, false, info); err != nil {
		e.T.Fatalf("classificação falhou: %v", err)
	}
	approver = e.User()
	if _, err := e.Audits.ApproveFinding(Ctx(e.T), ScopeOf(f, approver), d.ID, "Aprovado após conferência.", info); err != nil {
		e.T.Fatalf("aprovação do achado falhou: %v", err)
	}
	return d.ID, approver
}

// ApproveAudit aprova a auditoria com o usuário informado.
func (e *Env) ApproveAudit(f dbtest.Fixture, auditID, approver uuid.UUID) {
	e.T.Helper()
	if _, err := e.Audits.ApproveAudit(Ctx(e.T), ScopeOf(f, approver), auditID, "Auditoria conferida.", audits.RequestInfo{RequestID: "teste"}); err != nil {
		e.T.Fatalf("aprovação da auditoria falhou: %v", err)
	}
}
