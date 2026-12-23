package ingestion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsers"
	"github.com/sylux/hermes/services/api/internal/ledger"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

// env monta o pipeline real: PostgreSQL com RLS, armazenamento em diretório temporário e fila durável.
type env struct {
	t      *testing.T
	app    *db.DB
	admin  *pgxpool.Pool
	fx     dbtest.Fixture
	store  *storage.Store
	svc    *Service
	ledger *ledger.Repository
	// clients são os clientes cujas tarefas o teste executa.
	clients []uuid.UUID
}

func newEnv(t *testing.T, parser parsed.Parser) *env {
	t.Helper()
	app := dbtest.App(t)
	admin := dbtest.Admin(t)
	store, err := storage.New(t.TempDir(), 16<<20)
	if err != nil {
		t.Fatal(err)
	}
	if parser == nil {
		parser = parsers.New(nil)
	}
	e := &env{t: t, app: app, admin: admin, store: store, ledger: ledger.NewRepository(app)}
	e.fx = e.fixture()
	e.svc = NewService(NewRepository(app), store, jobs.NewQueue(app, nil, nil), parser, ops.NewSettings(app)).
		UseSealer(testCipher(t))
	return e
}

func (e *env) fixture() dbtest.Fixture {
	fx := dbtest.NewFixture(e.t, e.admin)
	e.clients = append(e.clients, fx.ClientID)
	return fx
}

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func audit(fx dbtest.Fixture) ops.Entry {
	user := fx.UserID
	return ops.Entry{ActorUserID: &user, ActorType: "user", RequestID: "teste-" + uuid.NewString()[:8]}
}

func memFile(name string, data []byte) UploadFile {
	return UploadFile{Name: name, Size: int64(len(data)), MimeType: "application/octet-stream",
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }}
}

// upload envia um arquivo com o escopo restrito da fixture.
func (e *env) upload(fx dbtest.Fixture, target model.Target, name string, data []byte) UploadResult {
	e.t.Helper()
	in := UploadInput{CompanyID: fx.CompanyID, Target: target, Files: []UploadFile{memFile(name, data)}}
	if target == model.TargetBankStatement {
		in.FinancialAccountID = &fx.AccountID
	}
	results, err := e.svc.Upload(ctxT(e.t), fx.Scope(), audit(fx), in)
	if err != nil {
		e.t.Fatalf("upload de %s: %v", name, err)
	}
	if len(results) != 1 {
		e.t.Fatalf("upload de %s: %d resultados", name, len(results))
	}
	return results[0]
}

func (e *env) accepted(fx dbtest.Fixture, target model.Target, name string, data []byte) *Ingestion {
	e.t.Helper()
	result := e.upload(fx, target, name, data)
	if result.Outcome != OutcomeAccepted || result.Ingestion == nil {
		reason := ""
		if result.Reason != nil {
			reason = *result.Reason
		}
		e.t.Fatalf("upload de %s: esperava accepted, veio %s (%s)", name, result.Outcome, reason)
	}
	return result.Ingestion
}

// drain executa, chamando os handlers diretamente, as tarefas de ingestão enfileiradas para os
// clientes do teste, até a fila esvaziar. Devolve os erros que os handlers retornaram.
func (e *env) drain() []error {
	e.t.Helper()
	ctx := ctxT(e.t)
	var failures []error
	for round := 0; round < 20; round++ {
		rows, err := e.admin.Query(ctx,
			`SELECT id, task_type, client_id, payload::text, max_attempts FROM tasks
			 WHERE client_id = ANY($1) AND queue = $2 AND status = 'queued' ORDER BY created_at, id`, e.clients, QueueName)
		if err != nil {
			e.t.Fatal(err)
		}
		var pending []jobs.Job
		for rows.Next() {
			job := jobs.Job{Queue: QueueName, Attempt: 1}
			var payload string
			if err := rows.Scan(&job.ID, &job.Type, &job.ClientID, &payload, &job.MaxAttempts); err != nil {
				e.t.Fatal(err)
			}
			job.Payload = json.RawMessage(payload)
			pending = append(pending, job)
		}
		rows.Close()
		if len(pending) == 0 {
			return failures
		}
		for _, job := range pending {
			var err error
			switch job.Type {
			case TaskParse:
				err = e.svc.HandleParse(ctx, job)
			case TaskValidate:
				err = e.svc.HandleValidate(ctx, job)
			default:
				e.t.Fatalf("tarefa inesperada na fila de ingestão: %s", job.Type)
			}
			status := "succeeded"
			if err != nil {
				status = "dead_letter"
				failures = append(failures, err)
			}
			if _, err := e.admin.Exec(ctx, `UPDATE tasks SET status = $2, finished_at = now() WHERE id = $1`, job.ID, status); err != nil {
				e.t.Fatal(err)
			}
		}
	}
	e.t.Fatal("a fila de ingestão não esvaziou")
	return nil
}

func (e *env) mustDrain() {
	e.t.Helper()
	if failures := e.drain(); len(failures) > 0 {
		e.t.Fatalf("tarefas falharam: %v", failures)
	}
}

func (e *env) get(fx dbtest.Fixture, id uuid.UUID) *Ingestion {
	e.t.Helper()
	item, err := e.svc.Get(ctxT(e.t), fx.Scope(), id)
	if err != nil {
		e.t.Fatalf("leitura da ingestão: %v", err)
	}
	return item
}

func (e *env) expectStatus(fx dbtest.Fixture, id uuid.UUID, status string) *Ingestion {
	e.t.Helper()
	item := e.get(fx, id)
	if item.Status != status {
		reason := ""
		if item.FailureReason != nil {
			reason = *item.FailureReason
		}
		e.t.Fatalf("estado da ingestão: esperava %s, veio %s (%s)", status, item.Status, reason)
	}
	return item
}

// count conta, pela conexão administrativa, as linhas do cliente em uma tabela.
func (e *env) count(table string, clientID uuid.UUID) int {
	e.t.Helper()
	var n int
	if err := e.admin.QueryRow(ctxT(e.t), `SELECT count(*) FROM `+table+` WHERE client_id = $1`, clientID).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) expectCoreEmpty(clientID uuid.UUID) {
	e.t.Helper()
	for _, table := range []string{"raw_records", "transactions", "financial_movements", "bank_statements", "payment_fees"} {
		if n := e.count(table, clientID); n != 0 {
			e.t.Fatalf("%s deveria estar vazia para o cliente, tem %d linha(s)", table, n)
		}
	}
}

func (e *env) staging(fx dbtest.Fixture, id uuid.UUID, status string) ([]StagingRecord, *StagingSummary) {
	e.t.Helper()
	var all []StagingRecord
	cursor := ""
	for {
		items, page, summary, err := e.svc.Staging(ctxT(e.t), fx.Scope(), id, status, 200, cursor)
		if err != nil {
			e.t.Fatalf("staging: %v", err)
		}
		all = append(all, items...)
		if !page.HasMore {
			return all, summary
		}
		cursor = page.NextCursor
	}
}

func (e *env) commit(fx dbtest.Fixture, id uuid.UUID, in CommitInput) (*CommitResult, error) {
	if in.IdempotencyKey == "" {
		in.IdempotencyKey = uuid.NewString()
	}
	return e.svc.Commit(ctxT(e.t), fx.Scope(), audit(fx), id, in)
}

func (e *env) mustCommit(fx dbtest.Fixture, id uuid.UUID) *CommitResult {
	e.t.Helper()
	result, err := e.commit(fx, id, CommitInput{IncludeWarnings: true})
	if err != nil {
		e.t.Fatalf("commit: %v", err)
	}
	return result
}

// mapAndValidate salva o mapeamento, pede a validação e executa a tarefa.
func (e *env) mapAndValidate(fx dbtest.Fixture, id uuid.UUID, m model.Mapping) {
	e.t.Helper()
	if _, err := e.svc.SaveMapping(ctxT(e.t), fx.Scope(), audit(fx), id, m); err != nil {
		e.t.Fatalf("mapeamento: %v", describe(err))
	}
	item, err := e.svc.RequestValidation(ctxT(e.t), fx.Scope(), audit(fx), id)
	if err != nil {
		e.t.Fatalf("pedido de validação: %v", err)
	}
	if item.Status != StatusValidating {
		e.t.Fatalf("pedido de validação deveria deixar a ingestão em validating, veio %s", item.Status)
	}
	e.mustDrain()
}

func describe(err error) string {
	var validation *ValidationError
	if errors.As(err, &validation) {
		parts := []string{validation.Detail}
		for _, issue := range validation.Issues {
			parts = append(parts, fmt.Sprintf("%s/%s: %s", issue.Field, issue.Code, issue.Message))
		}
		return strings.Join(parts, " | ")
	}
	return err.Error()
}

func isState(err error) bool {
	var state *StateError
	return errors.As(err, &state)
}

func validationCode(err error) string {
	var validation *ValidationError
	if errors.As(err, &validation) {
		return validation.Code
	}
	return ""
}

// expectVerified confere, pelo repositório do ledger, que o registro promovido aponta para um
// raw_record cujo hash fecha com o conteúdo armazenado.
func (e *env) expectVerified(fx dbtest.Fixture, kind string, id uuid.UUID) *ledger.Source {
	e.t.Helper()
	var source *ledger.Source
	var err error
	if kind == "movement" {
		source, err = e.ledger.MovementSource(ctxT(e.t), fx.Scope(), id)
	} else {
		source, err = e.ledger.TransactionSource(ctxT(e.t), fx.Scope(), id)
	}
	if err != nil {
		e.t.Fatalf("origem de %s %s: %v", kind, id, err)
	}
	if source.Integrity != ledger.IntegrityVerified {
		e.t.Fatalf("integridade de %s %s: %s (gravado %s, calculado %s)", kind, id, source.Integrity,
			source.RawRecord.PayloadHash, source.ComputedHash)
	}
	if source.Ingestion == nil || source.Ingestion.RowNumber == nil {
		e.t.Fatalf("origem de %s %s sem ingestão ou sem linha do arquivo", kind, id)
	}
	return source
}

// expectAllVerified confere a integridade de todo registro promovido pela ingestão.
func (e *env) expectAllVerified(fx dbtest.Fixture, id uuid.UUID) int {
	e.t.Helper()
	records, _ := e.staging(fx, id, "")
	n := 0
	for _, record := range records {
		if record.Promoted == nil {
			continue
		}
		e.expectVerified(fx, record.Promoted.Kind, record.Promoted.ID)
		n++
	}
	return n
}

func ofxEntry(kind, date, amount, fitid, memo string) string {
	fit := ""
	if fitid != "" {
		fit = "<FITID>" + fitid
	}
	return "<STMTTRN><TRNTYPE>" + kind + "<DTPOSTED>" + date + "100000[-3:BRT]<TRNAMT>" + amount + fit + "<MEMO>" + memo + "</STMTTRN>\n"
}

// ofxFile monta um extrato OFX 1.x mínimo. balance vazio omite o LEDGERBAL.
func ofxFile(account, balance string, entries ...string) []byte {
	var b strings.Builder
	b.WriteString("OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\n" +
		"COMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n<OFX>\n" +
		"<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20261205120000[-3:BRT]<LANGUAGE>POR</SONRS></SIGNONMSGSRSV1>\n" +
		"<BANKMSGSRSV1><STMTTRNRS><TRNUID>1<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n<STMTRS><CURDEF>BRL\n" +
		"<BANKACCTFROM><BANKID>0341<BRANCHID>1234<ACCTID>" + account + "<ACCTTYPE>CHECKING</BANKACCTFROM>\n" +
		"<BANKTRANLIST><DTSTART>20261201000000[-3:BRT]<DTEND>20261204000000[-3:BRT]\n")
	for _, entry := range entries {
		b.WriteString(entry)
	}
	b.WriteString("</BANKTRANLIST>\n")
	if balance != "" {
		b.WriteString("<LEDGERBAL><BALAMT>" + balance + "<DTASOF>20261204000000[-3:BRT]</LEDGERBAL>\n")
	}
	b.WriteString("</STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\n")
	return []byte(b.String())
}

func columns(pairs ...any) map[model.Field]int {
	out := map[model.Field]int{}
	for i := 0; i+1 < len(pairs); i += 2 {
		out[pairs[i].(model.Field)] = pairs[i+1].(int)
	}
	return out
}
