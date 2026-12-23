package ingestion

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
)

type failingSettings struct{ err error }

func (f failingSettings) Decimal(context.Context, string) (decimal.Decimal, error) {
	return decimal.Zero, f.err
}

func (f failingSettings) Int(context.Context, string) (int, error) { return 0, f.err }

// takeJob devolve a tarefa enfileirada de um tipo para uma ingestão, como o runner a entregaria.
func (e *env) takeJob(taskType string, ingestionID uuid.UUID) jobs.Job {
	e.t.Helper()
	job := jobs.Job{Queue: QueueName, Type: taskType, Attempt: 1}
	var payload string
	err := e.admin.QueryRow(ctxT(e.t),
		`SELECT id, client_id, payload::text, max_attempts FROM tasks
		 WHERE queue = $1 AND task_type = $2 AND status = 'queued' AND payload->>'ingestion_id' = $3`,
		QueueName, taskType, ingestionID.String()).Scan(&job.ID, &job.ClientID, &payload, &job.MaxAttempts)
	if err != nil {
		e.t.Fatalf("tarefa %s da ingestão %s: %v", taskType, ingestionID, err)
	}
	job.Payload = json.RawMessage(payload)
	return job
}

func (e *env) setTask(id uuid.UUID, status string, lastError *string) {
	e.t.Helper()
	if _, err := e.admin.Exec(ctxT(e.t),
		`UPDATE tasks SET status = $2, last_error = $3, finished_at = now() WHERE id = $1`, id, status, lastError); err != nil {
		e.t.Fatal(err)
	}
}

// M2: erro interno (não é erro de leitura do arquivo) repetido até a última tentativa. A tarefa
// vai para a fila morta; a ingestão não pode ficar em validating para sempre.
func TestInternalErrorOnLastAttemptFailsIngestion(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	ing := e.accepted(fx, model.TargetBankStatement, "extrato.ofx", ofxFile("123456789", "", baseEntries...))
	parse := e.takeJob(TaskParse, ing.ID)
	if err := e.svc.HandleParse(ctxT(t), parse); err != nil {
		t.Fatalf("leitura: %v", err)
	}
	e.setTask(parse.ID, "succeeded", nil)
	e.expectStatus(fx, ing.ID, StatusValidating)

	e.svc.settings = failingSettings{err: errors.New("banco indisponível em 10.0.0.7")}
	validate := e.takeJob(TaskValidate, ing.ID)
	validate.MaxAttempts = 3
	if err := e.svc.HandleValidate(ctxT(t), validate); err == nil {
		t.Fatal("o erro interno deveria voltar para a fila repetir")
	}
	// Ainda há tentativas: a ingestão segue em validação.
	e.expectStatus(fx, ing.ID, StatusValidating)

	validate.Attempt = 3
	if err := e.svc.HandleValidate(ctxT(t), validate); err == nil {
		t.Fatal("a última tentativa também deve devolver o erro, para a tarefa ir à fila morta")
	}
	failed := e.expectStatus(fx, ing.ID, StatusFailed)
	if failed.FailureReason == nil || !strings.Contains(*failed.FailureReason, "Reprocesse") ||
		strings.Contains(*failed.FailureReason, "10.0.0.7") {
		t.Fatalf("motivo da falha ausente ou com detalhe interno: %v", failed.FailureReason)
	}
	e.expectCoreEmpty(fx.ClientID)
}

// M2: tarefa morta, falha ou cancelada deixa de existir como trabalho pendente; a reconciliação
// encerra a ingestão correspondente com motivo, sem tocar nas que ainda têm tarefa viva.
func TestReconcileStuckIngestions(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	file := func(memo string) []byte {
		return ofxFile("123456789", "", ofxEntry("CREDIT", "20261201", "10.00", "", memo))
	}
	dead := e.accepted(fx, model.TargetBankStatement, "morta.ofx", file("A"))
	alive := e.accepted(fx, model.TargetBankStatement, "viva.ofx", file("B"))
	cancelled := e.accepted(fx, model.TargetBankStatement, "cancelada.ofx", file("C"))
	validating := e.accepted(fx, model.TargetBankStatement, "validando.ofx", file("D"))

	e.setTask(e.takeJob(TaskParse, dead.ID).ID, "dead_letter", nil)
	reason := "cancelada por Fulana"
	e.setTask(e.takeJob(TaskParse, cancelled.ID).ID, "failed", &reason)
	parse := e.takeJob(TaskParse, validating.ID)
	if err := e.svc.HandleParse(ctxT(t), parse); err != nil {
		t.Fatal(err)
	}
	e.setTask(parse.ID, "succeeded", nil)
	e.expectStatus(fx, validating.ID, StatusValidating)
	e.setTask(e.takeJob(TaskValidate, validating.ID).ID, "dead_letter", nil)

	n, err := e.svc.reconcileStuck(ctxT(t), e.clients)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("ingestões encerradas: %d", n)
	}
	for _, id := range []uuid.UUID{dead.ID, validating.ID} {
		item := e.expectStatus(fx, id, StatusFailed)
		if item.FailureReason == nil || !strings.Contains(*item.FailureReason, "Reprocesse") {
			t.Fatalf("motivo: %v", item.FailureReason)
		}
	}
	if item := e.expectStatus(fx, cancelled.ID, StatusFailed); item.FailureReason == nil ||
		!strings.Contains(*item.FailureReason, "cancelada") {
		t.Fatalf("motivo do cancelamento: %v", item.FailureReason)
	}
	e.expectStatus(fx, alive.ID, StatusUploaded)
	if n, err := e.svc.reconcileStuck(ctxT(t), e.clients); err != nil || n != 0 {
		t.Fatalf("segunda passada: %d %v", n, err)
	}

	// A ingestão encerrada não fica perdida: reprocessar retoma o caminho normal.
	if _, err := e.svc.Reprocess(ctxT(t), fx.Scope(), audit(fx), dead.ID); err != nil {
		t.Fatalf("reprocessamento: %v", err)
	}
	e.mustDrain()
	e.expectStatus(fx, dead.ID, StatusStaged)
	e.expectStatus(fx, alive.ID, StatusStaged)
}
