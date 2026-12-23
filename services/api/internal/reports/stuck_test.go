package reports

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

func (e *env) create(fx dbtest.Fixture) *Report {
	e.t.Helper()
	// O filtro por cliente amarra o relatório (e a trilha dele) ao cliente da fixture, que a limpeza remove.
	report, fields, err := e.service.Create(ctxT(e.t), fx.Scope(), CreateRequest{Type: TypeTransactions, Format: FormatCSV,
		Filters: map[string]any{"client_id": fx.ClientID.String()}}, RequestInfo{})
	if err != nil || len(fields) > 0 {
		e.t.Fatalf("criação do relatório: %v %+v", err, fields)
	}
	return report
}

// seedTask grava a tarefa de geração do relatório, que o dublê da fila não grava.
func (e *env) seedTask(fx dbtest.Fixture, reportID uuid.UUID, status string) {
	e.t.Helper()
	payload, _ := json.Marshal(map[string]string{"report_id": reportID.String()})
	var id uuid.UUID
	if err := e.admin.QueryRow(context.Background(),
		`INSERT INTO tasks (client_id, queue, task_type, payload, status) VALUES ($1, $2, $3, $4::jsonb, $5) RETURNING id`,
		fx.ClientID, QueueName, TaskType, string(payload), status).Scan(&id); err != nil {
		e.t.Fatalf("tarefa: %v", err)
	}
	e.t.Cleanup(func() { _, _ = e.admin.Exec(context.Background(), `DELETE FROM tasks WHERE id = $1`, id) })
}

// M2(c): falha temporária na última tentativa é definitiva para o usuário: a mensagem não pode
// prometer uma repetição automática que não vai acontecer.
func TestFinalAttemptFailureDoesNotPromiseRetry(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	e.seedTx(fx, txSeed{Gross: "10.000000"})
	created := e.create(fx)
	payload, _ := json.Marshal(map[string]string{"report_id": created.ID.String()})
	e.storage.failPut = errors.New("disco cheio em /segredo/interno")

	if err := e.service.HandleJob(ctxT(t), payload, 1, 3); err == nil {
		t.Fatal("falha temporária deveria devolver erro para a fila repetir")
	}
	if retrying := e.reload(created.ID); retrying.Status != StatusFailed ||
		!strings.Contains(deref(retrying.FailureReason), "repetida automaticamente") {
		t.Fatalf("entre tentativas o motivo avisa da repetição: %+v", retrying.FailureReason)
	}
	if err := e.service.HandleJob(ctxT(t), payload, 3, 3); err == nil {
		t.Fatal("a última tentativa também deve devolver o erro, para a tarefa ir à fila morta")
	}
	final := e.reload(created.ID)
	reason := deref(final.FailureReason)
	if final.Status != StatusFailed || strings.Contains(reason, "repetida automaticamente") ||
		!strings.Contains(reason, "Solicite a exportação novamente") || strings.Contains(reason, "segredo") {
		t.Fatalf("motivo da falha definitiva: %q", reason)
	}
}

// M2(b): relatório cuja tarefa morreu, falhou ou foi cancelada é encerrado com motivo; o que ainda
// tem tarefa viva não é tocado.
func TestReconcileStuckReports(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	orphan := e.create(fx)
	alive := e.create(fx)
	e.seedTask(fx, alive.ID, "queued")
	running := e.create(fx)
	e.exec(`UPDATE reports SET status = 'running' WHERE id = $1`, running.ID)
	e.seedTask(fx, running.ID, "dead_letter")
	stale := e.create(fx)
	e.exec(`UPDATE reports SET status = 'failed', failure_reason = $2 WHERE id = $1`, stale.ID, reasonRetrying)
	e.seedTask(fx, stale.ID, "dead_letter")

	ids := []uuid.UUID{orphan.ID, alive.ID, running.ID, stale.ID}
	n, err := e.service.reconcileStuck(ctxT(t), ids)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("relatórios encerrados: %d", n)
	}
	for _, id := range []uuid.UUID{orphan.ID, running.ID, stale.ID} {
		report := e.reload(id)
		reason := deref(report.FailureReason)
		if report.Status != StatusFailed || reason == "" || strings.Contains(reason, "repetida automaticamente") {
			t.Fatalf("relatório %s: %s %q", id, report.Status, reason)
		}
	}
	if report := e.reload(alive.ID); report.Status != StatusQueued {
		t.Fatalf("relatório com tarefa viva foi alterado: %s", report.Status)
	}
	if n, err := e.service.reconcileStuck(ctxT(t), ids); err != nil || n != 0 {
		t.Fatalf("segunda passada: %d %v", n, err)
	}
}

// B3: a remoção do objeto de um relatório espera a trava por chave que a ingestão segura enquanto
// cria uma referência ao mesmo conteúdo; só depois confere o uso e apaga.
func TestReleaseWaitsForTheStorageKeyLock(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	key, _, _, err := e.storage.Put(ctx, strings.NewReader("conteúdo compartilhado "+uuid.NewString()))
	if err != nil {
		t.Fatal(err)
	}
	holder, err := e.admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(context.Background()) }()
	if _, err := holder.Exec(ctx, keyLock, key); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		e.service.release(ctx, key, uuid.New())
	}()
	select {
	case <-done:
		t.Fatalf("a remoção não esperou a trava da chave (objeto ainda existe: %v)", e.storage.exists(key))
	case <-time.After(500 * time.Millisecond):
	}
	if !e.storage.exists(key) {
		t.Fatal("o objeto foi apagado com a trava da chave em poder de outra transação")
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a remoção não terminou depois de a trava ser liberada")
	}
	if e.storage.exists(key) {
		t.Fatal("objeto sem referência deveria ter sido apagado")
	}
}

// Extra: no XLSX, texto que começa com =, +, - ou @ é gravado como string explícita, nunca como
// fórmula — nas células de dados e na aba de metadados (observações digitadas pelo usuário).
func TestXLSXTextCellsAreNeverFormulas(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	texts := []string{`=1+1`, `+SUM(A1:A2)`, `-2+3`, `@SUM(1)`, "\t=cmd|' /C calc'!A0"}
	for i, text := range texts {
		e.seedTx(fx, txSeed{Gross: "10.000000", Description: text, Counterparty: str(text),
			OccurredAt: time.Date(2026, 3, 10, 15, i, 0, 0, time.UTC)})
	}
	ctx := ctxT(t)
	created, fields, err := e.service.Create(ctx, fx.Scope(), CreateRequest{Type: TypeTransactions, Format: FormatXLSX,
		Notes: "=HYPERLINK(\"http://x\")"}, RequestInfo{})
	if err != nil || len(fields) > 0 {
		t.Fatalf("criação: %v %+v", err, fields)
	}
	if err := e.service.Generate(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	file := openXLSX(t, e.content(e.reload(created.ID)))

	found := map[string]int{}
	notes := false
	for _, sheet := range []string{sheetData, sheetMetadata} {
		rows, err := file.GetRows(sheet)
		if err != nil {
			t.Fatal(err)
		}
		for r, row := range rows {
			for c, value := range row {
				name, _ := excelize.CoordinatesToCellName(c+1, r+1)
				if formula, _ := file.GetCellFormula(sheet, name); formula != "" {
					t.Fatalf("%s!%s virou fórmula: %q", sheet, name, formula)
				}
				kind, _ := file.GetCellType(sheet, name)
				isText := kind == excelize.CellTypeInlineString || kind == excelize.CellTypeSharedString
				for _, text := range texts {
					if value == text {
						if !isText {
							t.Fatalf("%s!%s com texto %q não é célula de texto (tipo %v)", sheet, name, text, kind)
						}
						found[text]++
					}
				}
				if value == `=HYPERLINK("http://x")` {
					if !isText {
						t.Fatalf("observação na aba de metadados não é célula de texto (tipo %v)", kind)
					}
					notes = true
				}
			}
		}
	}
	for _, text := range texts {
		// Descrição e contraparte de cada linha.
		if found[text] != 2 {
			t.Fatalf("texto %q preservado em %d célula(s); esperado 2", text, found[text])
		}
	}
	if !notes {
		t.Fatal("observação do pedido não encontrada na aba de metadados")
	}
}
