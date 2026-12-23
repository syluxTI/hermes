package integritytest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/accounts"
	"github.com/sylux/hermes/services/api/internal/audits"
	"github.com/sylux/hermes/services/api/internal/contracts"
	"github.com/sylux/hermes/services/api/internal/dashboard"
	"github.com/sylux/hermes/services/api/internal/disputes"
	"github.com/sylux/hermes/services/api/internal/documents"
	"github.com/sylux/hermes/services/api/internal/ingestion"
	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsers"
	"github.com/sylux/hermes/services/api/internal/leakage"
	"github.com/sylux/hermes/services/api/internal/ledger"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
	"github.com/sylux/hermes/services/api/internal/reconciliation"
	"github.com/sylux/hermes/services/api/internal/reports"
)

// fixedSettings devolve os padrões das regras de negócio sem depender de instance_settings, que
// outros testes alteram no mesmo banco: a história precisa ser determinística.
type fixedSettings map[string]string

var defaultSettings = fixedSettings{
	"reconciliation.amount_tolerance_absolute": "0.01", "reconciliation.amount_tolerance_relative": "0.0001",
	"reconciliation.date_window_days": "3", "reconciliation.settlement_window_days": "7",
	"reconciliation.auto_match_confidence": "0.90", "reconciliation.review_confidence_floor": "0.70",
	"reconciliation.material_difference": "100.00",
	"audits.amount_tolerance":            "0.01", "leakage.receipt_grace_days": "30",
	"leakage.recurrence_min_months": "3", "leakage.amount_tolerance": "0.01",
}

func (f fixedSettings) Decimal(_ context.Context, key string) (decimal.Decimal, error) {
	value, ok := f[key]
	if !ok {
		return decimal.Decimal{}, fmt.Errorf("configuração %s ausente no teste", key)
	}
	return decimal.NewFromString(value)
}

func (f fixedSettings) Int(_ context.Context, key string) (int, error) {
	value, ok := f[key]
	if !ok {
		return 0, fmt.Errorf("configuração %s ausente no teste", key)
	}
	var n int
	_, err := fmt.Sscanf(value, "%d", &n)
	return n, err
}

// world monta todos os serviços reais sobre o mesmo banco, o mesmo armazenamento temporário e a
// mesma fila durável (sem Redis: a fila é drenada à mão, tarefa por tarefa).
type world struct {
	t     *testing.T
	app   *db.DB
	admin *pgxpool.Pool
	fx    dbtest.Fixture

	ing       *ingestion.Service
	docs      *documents.Service
	contracts *contracts.Service
	accounts  *accounts.Repository
	recon     *reconciliation.Service
	audits    *audits.Service
	leak      *leakage.Service
	disputes  *disputes.Service
	reports   *reports.Service
	ledger    *ledger.Repository
	dash      *dashboard.Repository
}

func newWorld(t *testing.T) *world {
	t.Helper()
	app, admin := dbtest.App(t), dbtest.Admin(t)
	store, err := storage.New(t.TempDir(), 16<<20)
	if err != nil {
		t.Fatal(err)
	}
	docStore, err := storage.New(t.TempDir(), 16<<20)
	if err != nil {
		t.Fatal(err)
	}
	queue := jobs.NewQueue(app, nil, nil)
	parser := parsers.New(nil)
	w := &world{t: t, app: app, admin: admin, fx: dbtest.NewFixture(t, admin)}
	w.ing = ingestion.NewService(ingestion.NewRepository(app), store, queue, parser, ops.NewSettings(app))
	w.docs = documents.NewService(documents.NewRepository(app, documents.RetentionPolicy{FiscalYears: 5, ContractYears: 10}),
		docStore, queue, parser)
	w.contracts = contracts.NewService(app)
	w.accounts = accounts.NewRepository(app)
	w.recon = reconciliation.NewService(reconciliation.NewRepository(app), defaultSettings, queue)
	w.audits = audits.NewService(app, defaultSettings, queue)
	w.leak = leakage.NewService(app, defaultSettings, queue)
	w.disputes = disputes.NewService(app)
	w.reports = reports.NewService(reports.NewRepository(app), store, queue)
	w.ledger = ledger.NewRepository(app)
	w.dash = dashboard.NewRepository(app)
	return w
}

func (w *world) ctx() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	w.t.Cleanup(cancel)
	return ctx
}

func (w *world) scope() db.Scope { return w.fx.Scope() }

func (w *world) entry() ops.Entry {
	user := w.fx.UserID
	return ops.Entry{ActorUserID: &user, ActorType: "user", RequestID: "integridade-" + uuid.NewString()[:8]}
}

// otherUser cria outro usuário ativo (separação de responsabilidades) e agenda a remoção.
func (w *world) otherUser() db.Scope {
	w.t.Helper()
	var id uuid.UUID
	suffix := uuid.NewString()[:8]
	if err := w.admin.QueryRow(context.Background(), `INSERT INTO users (email, full_name, password_hash, status)
		VALUES ($1, $2, 'x', 'active') RETURNING id`, "integridade-"+suffix+"@hermes.test", "Integridade "+suffix).Scan(&id); err != nil {
		w.t.Fatalf("usuário de apoio: %v", err)
	}
	w.t.Cleanup(func() { dbtest.PurgeUser(w.t, w.admin, id) })
	return db.Scope{UserID: &id, ClientIDs: []uuid.UUID{w.fx.ClientID}}
}

// drain executa, chamando os handlers reais, as tarefas enfileiradas para o cliente da história em
// qualquer fila, até não restar nenhuma. Falha de handler derruba o teste.
func (w *world) drain() int {
	w.t.Helper()
	ctx := w.ctx()
	done := 0
	for round := 0; round < 30; round++ {
		rows, err := w.admin.Query(ctx, `SELECT id, queue, task_type, client_id, payload::text, max_attempts FROM tasks
			WHERE client_id = $1 AND status = 'queued' ORDER BY created_at, id`, w.fx.ClientID)
		if err != nil {
			w.t.Fatal(err)
		}
		var pending []jobs.Job
		for rows.Next() {
			job := jobs.Job{Attempt: 1}
			var payload string
			if err := rows.Scan(&job.ID, &job.Queue, &job.Type, &job.ClientID, &payload, &job.MaxAttempts); err != nil {
				w.t.Fatal(err)
			}
			job.Payload = json.RawMessage(payload)
			pending = append(pending, job)
		}
		rows.Close()
		if len(pending) == 0 {
			return done
		}
		for _, job := range pending {
			var err error
			switch job.Type {
			case ingestion.TaskParse:
				err = w.ing.HandleParse(ctx, job)
			case ingestion.TaskValidate:
				err = w.ing.HandleValidate(ctx, job)
			case documents.TaskExtract:
				err = w.docs.HandleExtract(ctx, job)
			case reconciliation.TaskType:
				err = w.recon.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
			case audits.TaskType:
				err = w.audits.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
			case leakage.TaskType:
				err = w.leak.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
			case reports.TaskType:
				err = w.reports.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
			default:
				w.t.Fatalf("tarefa inesperada na fila %s: %s", job.Queue, job.Type)
			}
			if err != nil {
				w.t.Fatalf("tarefa %s falhou: %v", job.Type, err)
			}
			if _, err := w.admin.Exec(ctx, `UPDATE tasks SET status = 'succeeded', finished_at = now() WHERE id = $1`, job.ID); err != nil {
				w.t.Fatal(err)
			}
			done++
		}
	}
	w.t.Fatal("a fila não esvaziou")
	return done
}

// importFile envia um arquivo, executa leitura e validação pela fila e promove para o núcleo.
func (w *world) importFile(target model.Target, account *uuid.UUID, name string, data []byte, mapping *model.Mapping) *ingestion.CommitResult {
	w.t.Helper()
	file := ingestion.UploadFile{Name: name, Size: int64(len(data)), MimeType: "application/octet-stream",
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }}
	results, err := w.ing.Upload(w.ctx(), w.scope(), w.entry(), ingestion.UploadInput{CompanyID: w.fx.CompanyID,
		Target: target, FinancialAccountID: account, Files: []ingestion.UploadFile{file}})
	if err != nil || len(results) != 1 || results[0].Outcome != ingestion.OutcomeAccepted {
		w.t.Fatalf("upload de %s: %v %+v", name, err, results)
	}
	id := results[0].Ingestion.ID
	w.drain()
	if mapping != nil {
		if _, err := w.ing.SaveMapping(w.ctx(), w.scope(), w.entry(), id, *mapping); err != nil {
			w.t.Fatalf("mapeamento de %s: %v", name, err)
		}
		if _, err := w.ing.RequestValidation(w.ctx(), w.scope(), w.entry(), id); err != nil {
			w.t.Fatalf("validação de %s: %v", name, err)
		}
		w.drain()
	}
	item, err := w.ing.Get(w.ctx(), w.scope(), id)
	if err != nil || item.Status != ingestion.StatusStaged {
		w.t.Fatalf("ingestão de %s deveria estar pronta para promoção: %v %+v", name, err, item)
	}
	result, err := w.ing.Commit(w.ctx(), w.scope(), w.entry(), id, ingestion.CommitInput{IncludeWarnings: true, IdempotencyKey: uuid.NewString()})
	if err != nil {
		w.t.Fatalf("promoção de %s: %v", name, err)
	}
	return result
}

func ingestionUpload(company uuid.UUID, name string, data []byte) ingestion.UploadInput {
	return ingestion.UploadInput{CompanyID: company, Target: model.TargetTransactions, Files: []ingestion.UploadFile{{
		Name: name, Size: int64(len(data)), MimeType: "application/octet-stream",
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }}}}
}

// --- decimais ---

func dec(value string) decimal.Decimal { return decimal.RequireFromString(value) }

// money é um conjunto de totais, um por moeda. Não existe operação que some moedas diferentes.
type money map[string]decimal.Decimal

func (m money) add(currency, amount string) {
	m[currency] = m[currency].Add(dec(amount))
}

func (m money) addPtr(currency string, amount *string) {
	if amount != nil {
		m.add(currency, *amount)
	}
}

func (m money) String() string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+" "+m[k].String())
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// same exige as mesmas moedas e, em cada uma, exatamente o mesmo valor decimal.
func same(t *testing.T, what string, got, want money) {
	t.Helper()
	ok := len(got) == len(want)
	for currency, value := range want {
		other, present := got[currency]
		ok = ok && present && other.Equal(value)
	}
	if !ok {
		t.Fatalf("%s: obtido %s, esperado %s", what, got, want)
	}
}

func eq(t *testing.T, what, got, want string) {
	t.Helper()
	if !dec(got).Equal(dec(want)) {
		t.Fatalf("%s: obtido %s, esperado %s", what, got, want)
	}
}

// sqlMoney soma em NUMERIC no banco, pela conexão administrativa, agrupando por moeda.
func (w *world) sqlMoney(query string, args ...any) money {
	w.t.Helper()
	rows, err := w.admin.Query(context.Background(), query, args...)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	out := money{}
	for rows.Next() {
		var currency string
		var amount *string
		if err := rows.Scan(&currency, &amount); err != nil {
			w.t.Fatal(err)
		}
		if amount != nil {
			out.add(currency, *amount)
		}
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *world) count(query string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.admin.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// appExec roda SQL direto com o papel da aplicação, no escopo do cliente.
func (w *world) appExec(query string, args ...any) error {
	return w.app.InScope(w.ctx(), w.scope(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, query, args...)
		return err
	})
}

// --- drilldown: do filtro exibido à listagem que o reproduz ---

// queryOf converte os filtros de um drilldown na query string que a tela enviaria à listagem.
func queryOf(filters map[string]any) url.Values {
	q := url.Values{}
	for key, value := range filters {
		switch v := value.(type) {
		case string:
			q.Set(key, v)
		case bool:
			q.Set(key, fmt.Sprint(v))
		case []string:
			q.Set(key, strings.Join(v, ","))
		case []any:
			parts := make([]string, len(v))
			for i, item := range v {
				parts[i] = fmt.Sprint(item)
			}
			q.Set(key, strings.Join(parts, ","))
		default:
			q.Set(key, fmt.Sprint(v))
		}
	}
	return q
}

func list(q url.Values, key string) []string {
	if q.Get(key) == "" {
		return nil
	}
	return strings.Split(q.Get(key), ",")
}

func day(q url.Values, key string) *string {
	if q.Get(key) == "" {
		return nil
	}
	v := q.Get(key)
	return &v
}

func id(t *testing.T, q url.Values, key string) *uuid.UUID {
	t.Helper()
	if q.Get(key) == "" {
		return nil
	}
	v, err := uuid.Parse(q.Get(key))
	if err != nil {
		t.Fatalf("filtro %s: %v", key, err)
	}
	return &v
}
