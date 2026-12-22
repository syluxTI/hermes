package ops

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

type taskSeed struct {
	Client    *uuid.UUID
	Status    string
	LastError *string
	Attempts  int
	Assignee  *uuid.UUID
	Scheduled time.Duration // deslocamento em relação a agora
	Type      string
}

// testQueue devolve uma fila de nome único e agenda a remoção das tarefas dela.
func testQueue(t *testing.T, admin *pgxpool.Pool) string {
	t.Helper()
	queue := uniqueName("ops-test")
	t.Cleanup(func() {
		adminExec(t, admin, `DELETE FROM activity_logs WHERE entity_type = 'task'
			AND entity_id IN (SELECT id::text FROM tasks WHERE queue = $1)`, queue)
		adminExec(t, admin, `DELETE FROM tasks WHERE queue = $1`, queue)
	})
	return queue
}

func seedTask(t *testing.T, admin *pgxpool.Pool, queue string, seed taskSeed) uuid.UUID {
	t.Helper()
	if seed.Type == "" {
		seed.Type = "ops_test.job"
	}
	var id uuid.UUID
	err := admin.QueryRow(context.Background(),
		`INSERT INTO tasks (client_id, queue, task_type, payload, status, attempts, last_error, lock_token,
		                    assigned_to_user_id, scheduled_for, started_at, finished_at)
		 VALUES ($1, $2, $3, '{"storage_key":"interno/abc","row":7}'::jsonb, $4, $5, $6,
		         CASE WHEN $4 = 'running' THEN 'trava' END, $7, now() + make_interval(secs => $8),
		         CASE WHEN $4 <> 'queued' THEN now() END,
		         CASE WHEN $4 IN ('failed', 'dead_letter', 'succeeded') THEN now() END)
		 RETURNING id`,
		seed.Client, queue, seed.Type, seed.Status, seed.Attempts, seed.LastError, seed.Assignee,
		seed.Scheduled.Seconds()).Scan(&id)
	if err != nil {
		t.Fatalf("criação de tarefa de teste falhou: %v", err)
	}
	return id
}

type taskRow struct {
	Status    string
	Attempts  int
	LastError *string
	LockToken *string
	Started   *time.Time
	Finished  *time.Time
	Scheduled time.Time
}

func readTask(t *testing.T, admin *pgxpool.Pool, id uuid.UUID) taskRow {
	t.Helper()
	var row taskRow
	err := admin.QueryRow(context.Background(),
		`SELECT status, attempts, last_error, lock_token, started_at, finished_at, scheduled_for FROM tasks WHERE id = $1`, id).
		Scan(&row.Status, &row.Attempts, &row.LastError, &row.LockToken, &row.Started, &row.Finished, &row.Scheduled)
	if err != nil {
		t.Fatalf("leitura de tarefa falhou: %v", err)
	}
	return row
}

func taskLogs(t *testing.T, admin *pgxpool.Pool, id uuid.UUID) []struct{ Action, Before, After string } {
	t.Helper()
	rows, err := admin.Query(context.Background(),
		`SELECT action, coalesce(before::text, ''), coalesce(after::text, '') FROM activity_logs
		 WHERE entity_type = 'task' AND entity_id = $1 ORDER BY occurred_at, id`, id.String())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []struct{ Action, Before, After string }
	for rows.Next() {
		var l struct{ Action, Before, After string }
		if err := rows.Scan(&l.Action, &l.Before, &l.After); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	return out
}

func ptr[T any](v T) *T { return &v }

func TestTasksAreIsolatedByRLS(t *testing.T) {
	e := setup(t)
	mine := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)
	queue := testQueue(t, e.admin)
	ctx := context.Background()

	myTask := seedTask(t, e.admin, queue, taskSeed{Client: &mine.ClientID, Status: "failed", LastError: ptr("erro meu")})
	otherTask := seedTask(t, e.admin, queue, taskSeed{Client: &other.ClientID, Status: "failed", LastError: ptr("erro alheio")})
	otherQueued := seedTask(t, e.admin, queue, taskSeed{Client: &other.ClientID, Status: "queued"})
	global := seedTask(t, e.admin, queue, taskSeed{Status: "dead_letter", LastError: ptr("erro global")})

	visible, _, err := e.repo.ListTasks(ctx, mine.Scope(), TaskFilter{Queue: queue}, 50, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 1 || visible[0].ID != myTask {
		t.Fatalf("carteira restrita deveria ver só a própria tarefa; viu %d", len(visible))
	}
	if visible[0].ClientName == nil {
		t.Error("nome do cliente ausente")
	}
	all, _, err := e.repo.ListTasks(ctx, mine.Unrestricted(), TaskFilter{Queue: queue}, 50, nil)
	if err != nil || len(all) != 4 {
		t.Fatalf("escopo irrestrito deveria ver 4 tarefas; viu %d (%v)", len(all), err)
	}
	forced, _, err := e.repo.ListTasks(ctx, mine.Scope(), TaskFilter{Queue: queue, ClientID: &other.ClientID}, 50, nil)
	if err != nil || len(forced) != 0 {
		t.Fatalf("filtro client_id alheio devolveu %d tarefas (%v)", len(forced), err)
	}

	for name, id := range map[string]uuid.UUID{"de outro cliente": otherTask, "sem cliente": global} {
		if _, err := e.repo.GetTask(ctx, mine.Scope(), id); !errors.Is(err, ErrNotFound) {
			t.Errorf("tarefa %s lida por carteira restrita: %v", name, err)
		}
		if _, err := e.repo.RetryTask(ctx, mine.Scope(), id, Entry{ActorUserID: &mine.UserID}); !errors.Is(err, ErrNotFound) {
			t.Errorf("retry de tarefa %s deveria dar ErrNotFound: %v", name, err)
		}
	}
	if _, err := e.repo.CancelTask(ctx, mine.Scope(), otherQueued, "Intruso", Entry{ActorUserID: &mine.UserID}); !errors.Is(err, ErrNotFound) {
		t.Errorf("cancelamento de tarefa de outro cliente deveria dar ErrNotFound: %v", err)
	}
	if readTask(t, e.admin, otherTask).Status != "failed" || readTask(t, e.admin, global).Status != "dead_letter" ||
		readTask(t, e.admin, otherQueued).Status != "queued" {
		t.Fatal("tarefa fora do escopo foi alterada")
	}

	queues, _, err := e.repo.QueuesStatus(ctx, mine.Scope())
	if err != nil {
		t.Fatal(err)
	}
	if len(queues) != 1 || queues[0].Queue != queue || queues[0].Total != 1 || queues[0].Counts["failed"] != 1 || queues[0].DeadLetter != 0 {
		t.Fatalf("resumo de filas da carteira restrita inesperado: %+v", queues)
	}
}

func TestTaskRetryTransitions(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	queue := testQueue(t, e.admin)
	ctx := context.Background()
	entry := Entry{ActorUserID: &f.UserID, RequestID: "req-retry"}

	for _, status := range []string{"failed", "dead_letter"} {
		id := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: status, Attempts: 5,
			LastError: ptr("falha original " + status), Scheduled: -2 * time.Hour})
		adminExec(t, e.admin, `UPDATE tasks SET lock_token = 'preso' WHERE id = $1`, id)

		task, err := e.repo.RetryTask(ctx, f.Scope(), id, entry)
		if err != nil {
			t.Fatalf("retry de %s falhou: %v", status, err)
		}
		if task.Status != "queued" || task.Attempts != 0 || task.LastError != nil {
			t.Errorf("retorno do retry inesperado: %+v", task)
		}
		row := readTask(t, e.admin, id)
		if row.Status != "queued" || row.Attempts != 0 || row.LockToken != nil || row.LastError != nil ||
			row.Started != nil || row.Finished != nil {
			t.Errorf("linha após retry de %s inesperada: %+v", status, row)
		}
		if age := time.Since(row.Scheduled); age < -time.Minute || age > time.Minute {
			t.Errorf("scheduled_for deveria ser agora; está a %s", age)
		}
		logs := taskLogs(t, e.admin, id)
		if len(logs) != 1 || logs[0].Action != "tasks.retried" {
			t.Fatalf("trilha do retry inesperada: %+v", logs)
		}
		if !strings.Contains(logs[0].Before, "falha original "+status) || !strings.Contains(logs[0].Before, `"attempts": 5`) ||
			!strings.Contains(logs[0].Before, `"status": "`+status+`"`) || !strings.Contains(logs[0].After, `"status": "queued"`) {
			t.Errorf("before/after do retry incompletos: %+v", logs[0])
		}
		// Repetir o retry já não é possível: a tarefa voltou para a fila.
		if _, err := e.repo.RetryTask(ctx, f.Scope(), id, entry); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("segundo retry deveria dar ErrInvalidTransition: %v", err)
		}
	}

	for _, status := range []string{"queued", "running", "succeeded"} {
		id := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: status, Attempts: 2})
		if _, err := e.repo.RetryTask(ctx, f.Scope(), id, entry); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("retry de %s deveria dar ErrInvalidTransition: %v", status, err)
		}
		if row := readTask(t, e.admin, id); row.Status != status || row.Attempts != 2 {
			t.Errorf("tarefa %s foi alterada por retry inválido: %+v", status, row)
		}
		if logs := taskLogs(t, e.admin, id); len(logs) != 0 {
			t.Errorf("retry inválido gravou trilha: %+v", logs)
		}
	}
	if _, err := e.repo.RetryTask(ctx, f.Scope(), uuid.New(), entry); !errors.Is(err, ErrNotFound) {
		t.Errorf("retry de tarefa inexistente deveria dar ErrNotFound: %v", err)
	}
}

func TestTaskCancelTransitions(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	queue := testQueue(t, e.admin)
	ctx := context.Background()
	entry := Entry{ActorUserID: &f.UserID}

	id := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "queued", Attempts: 1})
	task, err := e.repo.CancelTask(ctx, f.Scope(), id, "Maria Operadora", entry)
	if err != nil {
		t.Fatalf("cancelamento falhou: %v", err)
	}
	if task.Status != "failed" || task.LastError == nil || *task.LastError != "cancelada por Maria Operadora" || task.FinishedAt == nil {
		t.Errorf("retorno do cancelamento inesperado: %+v", task)
	}
	row := readTask(t, e.admin, id)
	if row.Status != "failed" || row.Attempts != 1 || row.LastError == nil || *row.LastError != "cancelada por Maria Operadora" {
		t.Errorf("linha após cancelamento inesperada: %+v", row)
	}
	logs := taskLogs(t, e.admin, id)
	if len(logs) != 1 || logs[0].Action != "tasks.cancelled" || !strings.Contains(logs[0].Before, `"status": "queued"`) ||
		!strings.Contains(logs[0].After, "cancelada por Maria Operadora") {
		t.Errorf("trilha do cancelamento inesperada: %+v", logs)
	}

	for _, status := range []string{"running", "succeeded", "failed", "dead_letter"} {
		other := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: status, LastError: ptr("anterior")})
		if _, err := e.repo.CancelTask(ctx, f.Scope(), other, "Maria", entry); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("cancelamento de %s deveria dar ErrInvalidTransition: %v", status, err)
		}
		if row := readTask(t, e.admin, other); row.Status != status || *row.LastError != "anterior" {
			t.Errorf("tarefa %s foi alterada por cancelamento inválido: %+v", status, row)
		}
	}
}

func TestTaskRetryUnderConcurrencyHappensOnce(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	queue := testQueue(t, e.admin)
	ctx := context.Background()
	id := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "dead_letter", Attempts: 5, LastError: ptr("estourou")})

	const workers = 12
	results := make([]error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, results[i] = e.repo.RetryTask(ctx, f.Scope(), id, Entry{ActorUserID: &f.UserID})
		}()
	}
	close(start)
	wg.Wait()

	won := 0
	for _, err := range results {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, ErrInvalidTransition):
			t.Errorf("erro inesperado na disputa: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("exatamente um retry deveria vencer; venceram %d", won)
	}
	if logs := taskLogs(t, e.admin, id); len(logs) != 1 {
		t.Fatalf("a disputa deveria gravar uma única trilha; gravou %d", len(logs))
	}
	if row := readTask(t, e.admin, id); row.Status != "queued" || row.Attempts != 0 {
		t.Fatalf("estado final inesperado: %+v", row)
	}
}

// O worker reivindica com UPDATE ... WHERE status = 'queued'. Cancelamento e reivindicação
// simultâneos têm de produzir exatamente um vencedor, e o estado final tem de ser o dele.
func TestTaskCancelRacesWithWorkerClaim(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	queue := testQueue(t, e.admin)
	ctx := context.Background()

	cancelWins, claimWins := 0, 0
	for round := range 40 {
		id := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "queued"})
		var cancelErr, claimErr error
		var claimed int64
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, cancelErr = e.repo.CancelTask(ctx, f.Scope(), id, "Operador", Entry{ActorUserID: &f.UserID})
		}()
		go func() {
			defer wg.Done()
			<-start
			// O cancelamento abre transação e define o escopo antes do UPDATE; o atraso variável
			// faz as duas ordens de chegada acontecerem.
			time.Sleep(time.Duration(round%5) * 300 * time.Microsecond)
			tag, err := e.admin.Exec(ctx,
				`UPDATE tasks SET status = 'running', lock_token = 'worker', started_at = now(), attempts = attempts + 1
				 WHERE id = $1 AND status = 'queued'`, id)
			claimErr = err
			claimed = tag.RowsAffected()
		}()
		close(start)
		wg.Wait()
		if claimErr != nil {
			t.Fatalf("reivindicação falhou: %v", claimErr)
		}
		row := readTask(t, e.admin, id)
		switch {
		case cancelErr == nil && claimed == 0:
			cancelWins++
			if row.Status != "failed" || row.LockToken != nil {
				t.Fatalf("cancelamento venceu mas o estado é %+v", row)
			}
		case errors.Is(cancelErr, ErrInvalidTransition) && claimed == 1:
			claimWins++
			if row.Status != "running" || row.LockToken == nil || row.LastError != nil {
				t.Fatalf("worker venceu mas o estado é %+v", row)
			}
			if logs := taskLogs(t, e.admin, id); len(logs) != 0 {
				t.Fatalf("cancelamento derrotado gravou trilha: %+v", logs)
			}
		default:
			t.Fatalf("disputa sem vencedor único: cancelErr=%v, claimed=%d, estado=%+v", cancelErr, claimed, row)
		}
	}
	t.Logf("cancelamento venceu %d vezes; worker venceu %d vezes", cancelWins, claimWins)
}

// Intercalação determinística: o worker já atualizou a linha, mas ainda não confirmou. O cancelamento
// espera a trava e reavalia o estado depois que ela é solta.
func TestTaskCancelWaitsForUncommittedClaim(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	queue := testQueue(t, e.admin)
	ctx := context.Background()

	for _, workerCommits := range []bool{true, false} {
		id := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "queued"})
		worker, err := e.admin.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := worker.Exec(ctx,
			`UPDATE tasks SET status = 'running', lock_token = 'worker' WHERE id = $1 AND status = 'queued'`, id); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := e.repo.CancelTask(ctx, f.Scope(), id, "Operador", Entry{ActorUserID: &f.UserID})
			done <- err
		}()
		select {
		case err := <-done:
			_ = worker.Rollback(ctx)
			t.Fatalf("cancelamento não esperou a transação do worker: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		if workerCommits {
			err = worker.Commit(ctx)
		} else {
			err = worker.Rollback(ctx)
		}
		if err != nil {
			t.Fatal(err)
		}
		cancelErr := <-done
		row := readTask(t, e.admin, id)
		if workerCommits {
			if !errors.Is(cancelErr, ErrInvalidTransition) || row.Status != "running" || len(taskLogs(t, e.admin, id)) != 0 {
				t.Fatalf("worker confirmou: cancelamento deveria ser recusado sem efeito; err=%v, estado=%+v", cancelErr, row)
			}
		} else {
			if cancelErr != nil || row.Status != "failed" || len(taskLogs(t, e.admin, id)) != 1 {
				t.Fatalf("worker desistiu: cancelamento deveria valer; err=%v, estado=%+v", cancelErr, row)
			}
		}
	}
}

func TestQueuesStatusReportsRealCounts(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	queue := testQueue(t, e.admin)
	empty := testQueue(t, e.admin)
	ctx := context.Background()

	seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "queued", Scheduled: -time.Hour})
	seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "queued", Scheduled: -time.Minute})
	seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "running"})
	seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "dead_letter"})
	seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "dead_letter"})
	seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "failed"})
	// Fila só com tarefa agendada para o futuro: idade zero, não negativa.
	seedTask(t, e.admin, empty, taskSeed{Client: &f.ClientID, Status: "queued", Scheduled: time.Hour})

	queues, readAt, err := e.repo.QueuesStatus(ctx, f.Scope())
	if err != nil {
		t.Fatal(err)
	}
	if readAt.IsZero() || len(queues) != 2 {
		t.Fatalf("esperava as 2 filas do teste; veio %+v", queues)
	}
	byName := map[string]QueueStatus{}
	for _, q := range queues {
		byName[q.Queue] = q
	}
	q := byName[queue]
	if q.Total != 6 || q.Counts["queued"] != 2 || q.Counts["running"] != 1 || q.Counts["dead_letter"] != 2 ||
		q.Counts["failed"] != 1 || q.Counts["succeeded"] != 0 || q.DeadLetter != 2 {
		t.Errorf("contagens inesperadas: %+v", q)
	}
	if q.OldestQueuedAgeSeconds == nil || *q.OldestQueuedAgeSeconds < 3590 || *q.OldestQueuedAgeSeconds > 3700 || q.OldestQueuedAt == nil {
		t.Errorf("idade do enfileirado mais antigo deveria ser ~3600s: %+v", q.OldestQueuedAgeSeconds)
	}
	future := byName[empty]
	if future.OldestQueuedAgeSeconds == nil || *future.OldestQueuedAgeSeconds != 0 {
		t.Errorf("tarefa agendada para o futuro deveria ter idade 0: %+v", future.OldestQueuedAgeSeconds)
	}

	// Fila sem nenhuma tarefa enfileirada não tem idade: é null, não zero.
	adminExec(t, e.admin, `UPDATE tasks SET status = 'succeeded' WHERE queue = $1`, empty)
	queues, _, err = e.repo.QueuesStatus(ctx, f.Scope())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range queues {
		if q.Queue == empty && (q.OldestQueuedAgeSeconds != nil || q.OldestQueuedAt != nil) {
			t.Errorf("fila sem enfileirados deveria ter idade nula: %+v", q)
		}
	}
}

func TestTasksHTTP(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	queue := testQueue(t, e.admin)

	failed := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "failed", LastError: ptr("x"), Assignee: &f.UserID, Type: "ops_test.a"})
	queued := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "queued", Type: "ops_test.b"})
	running := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "running", Type: "ops_test.b"})
	_ = seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "succeeded", Type: "ops_test.b"})

	type listResponse struct {
		Data []map[string]any `json:"data"`
		Page httpx.Page       `json:"page"`
	}
	reader := router(e.handler, principalFor(e, t, f, false, "tasks.read"))
	manager := router(e.handler, principalFor(e, t, f, false, "tasks.read", "tasks.manage"))
	nobody := router(e.handler, principalFor(e, t, f, false))

	if status, _ := call(t, nobody, http.MethodGet, "/tasks", nil); status != http.StatusForbidden {
		t.Fatalf("sem tasks.read deveria dar 403; deu %d", status)
	}
	if status, _ := call(t, reader, http.MethodPost, "/tasks/"+failed.String()+"/retry", nil); status != http.StatusForbidden {
		t.Fatalf("retry sem tasks.manage deveria dar 403; deu %d", status)
	}
	if status, _ := call(t, reader, http.MethodPost, "/tasks/"+queued.String()+"/cancel", nil); status != http.StatusForbidden {
		t.Fatalf("cancel sem tasks.manage deveria dar 403; deu %d", status)
	}

	// Payload: omitido para quem só lê, presente para quem gerencia.
	status, body := call(t, reader, http.MethodGet, "/tasks?queue="+queue, nil)
	if status != http.StatusOK {
		t.Fatalf("listagem deu %d: %s", status, body)
	}
	list := decode[listResponse](t, body)
	if len(list.Data) != 4 {
		t.Fatalf("esperava 4 tarefas: %s", body)
	}
	for _, item := range list.Data {
		if _, present := item["payload"]; present {
			t.Fatalf("payload exposto a quem só tem tasks.read: %s", body)
		}
		if _, present := item["lock_token"]; present {
			t.Fatalf("lock_token exposto: %s", body)
		}
	}
	if strings.Contains(string(body), "interno/abc") {
		t.Fatalf("referência interna do payload vazou: %s", body)
	}
	status, body = call(t, reader, http.MethodGet, "/tasks/"+failed.String(), nil)
	if status != http.StatusOK || strings.Contains(string(body), "payload") {
		t.Fatalf("detalhe para leitor deu %d ou expôs payload: %s", status, body)
	}
	status, body = call(t, manager, http.MethodGet, "/tasks/"+failed.String(), nil)
	detail := decode[map[string]any](t, body)
	payload, _ := detail["payload"].(map[string]any)
	if status != http.StatusOK || payload["storage_key"] != "interno/abc" {
		t.Fatalf("gestor deveria receber o payload: %d %s", status, body)
	}
	assignee, _ := detail["assigned_to"].(map[string]any)
	if assignee["id"] != f.UserID.String() || assignee["full_name"] != userName(t, e.admin, f.UserID) {
		t.Errorf("responsável ausente: %s", body)
	}

	// Filtros.
	counts := map[string]int{
		"&status=failed,queued":                   2,
		"&status=running":                         1,
		"&task_type=ops_test.b":                   3,
		"&assigned_to_me=true":                    1,
		"&client_id=" + f.ClientID.String():       4,
		"&client_id=" + uuid.NewString():          0,
		"&date_from=2020-01-01":                   4,
		"&date_to=2020-01-01":                     0,
		"&date_from=2020-01-01T00:00:00Z&limit=3": 3,
	}
	for query, want := range counts {
		status, body := call(t, reader, http.MethodGet, "/tasks?queue="+queue+query, nil)
		if status != http.StatusOK {
			t.Errorf("%s deu %d: %s", query, status, body)
			continue
		}
		if got := len(decode[listResponse](t, body).Data); got != want {
			t.Errorf("%s devolveu %d tarefas, esperava %d", query, got, want)
		}
	}
	for _, query := range []string{"?status=inventado", "?assigned_to_me=talvez", "?client_id=x", "?limit=abc"} {
		if status, _ := call(t, reader, http.MethodGet, "/tasks"+query, nil); status != http.StatusUnprocessableEntity {
			t.Errorf("%s deveria dar 422; deu %d", query, status)
		}
	}

	// Cursor: páginas de 3 e 1, sem repetição.
	status, body = call(t, reader, http.MethodGet, "/tasks?queue="+queue+"&limit=3", nil)
	first := decode[listResponse](t, body)
	if status != http.StatusOK || len(first.Data) != 3 || !first.Page.HasMore || first.Page.NextCursor == "" {
		t.Fatalf("primeira página inesperada: %s", body)
	}
	_, body = call(t, reader, http.MethodGet, "/tasks?queue="+queue+"&limit=3&cursor="+first.Page.NextCursor, nil)
	second := decode[listResponse](t, body)
	if len(second.Data) != 1 || second.Page.HasMore || second.Page.NextCursor != "" {
		t.Fatalf("segunda página inesperada: %s", body)
	}
	for _, item := range first.Data {
		if item["id"] == second.Data[0]["id"] {
			t.Fatal("tarefa repetida entre páginas")
		}
	}

	// /tasks/queues/status não pode ser capturada por /tasks/:id.
	status, body = call(t, reader, http.MethodGet, "/tasks/queues/status", nil)
	if status != http.StatusOK {
		t.Fatalf("resumo de filas deu %d: %s", status, body)
	}
	summary := decode[struct {
		Data []QueueStatus `json:"data"`
		Meta struct {
			GeneratedAt time.Time `json:"generated_at"`
		} `json:"meta"`
	}](t, body)
	if len(summary.Data) != 1 || summary.Data[0].Queue != queue || summary.Data[0].Total != 4 || summary.Meta.GeneratedAt.IsZero() {
		t.Fatalf("resumo de filas inesperado: %s", body)
	}

	// Transições.
	if status, body := call(t, manager, http.MethodPost, "/tasks/"+running.String()+"/retry", nil); status != http.StatusConflict {
		t.Errorf("retry de running deveria dar 409; deu %d: %s", status, body)
	}
	if status, _ := call(t, manager, http.MethodPost, "/tasks/"+running.String()+"/cancel", nil); status != http.StatusConflict {
		t.Errorf("cancel de running deveria dar 409; deu %d", status)
	}
	if status, _ := call(t, manager, http.MethodPost, "/tasks/"+uuid.NewString()+"/retry", nil); status != http.StatusNotFound {
		t.Errorf("retry de inexistente deveria dar 404; deu %d", status)
	}
	if status, _ := call(t, manager, http.MethodGet, "/tasks/"+uuid.NewString(), nil); status != http.StatusNotFound {
		t.Errorf("detalhe de inexistente deveria dar 404; deu %d", status)
	}
	// Com responsável humano o retry é recusado (o worker nunca a reivindicaria); sem ele, volta à fila.
	if status, body := call(t, manager, http.MethodPost, "/tasks/"+failed.String()+"/retry", nil); status != http.StatusConflict {
		t.Errorf("retry de tarefa humana deveria dar 409; deu %d: %s", status, body)
	}
	adminExec(t, e.admin, `UPDATE tasks SET assigned_to_user_id = NULL WHERE id = $1`, failed)
	status, body = call(t, manager, http.MethodPost, "/tasks/"+failed.String()+"/retry", nil)
	if retried := decode[map[string]any](t, body); status != http.StatusOK || retried["status"] != "queued" || retried["last_error"] != nil {
		t.Fatalf("retry deu %d: %s", status, body)
	}
	status, body = call(t, manager, http.MethodPost, "/tasks/"+queued.String()+"/cancel", nil)
	cancelled := decode[map[string]any](t, body)
	wantReason := "cancelada por " + userName(t, e.admin, f.UserID)
	if status != http.StatusOK || cancelled["status"] != "failed" || cancelled["last_error"] != wantReason {
		t.Fatalf("cancel deu %d: %s", status, body)
	}
	// A trilha carrega os metadados da requisição.
	var agent, requestID *string
	if err := e.admin.QueryRow(context.Background(),
		`SELECT user_agent, request_id FROM activity_logs WHERE entity_type = 'task' AND entity_id = $1 AND actor_user_id = $2`,
		queued.String(), f.UserID).Scan(&agent, &requestID); err != nil {
		t.Fatalf("trilha do cancelamento via HTTP ausente: %v", err)
	}
	if agent == nil || *agent != "hermes-teste" || requestID == nil || *requestID == "" {
		t.Errorf("metadados da requisição ausentes na trilha")
	}
}

type fakeWaker struct {
	mu     sync.Mutex
	queues []string
}

func (w *fakeWaker) Notify(_ context.Context, queue string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.queues = append(w.queues, queue)
}

func TestRetryWakesTheQueueOnlyOnSuccess(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	queue := testQueue(t, e.admin)
	waker := &fakeWaker{}
	handler := NewHandler(e.repo, e.settings)
	handler.SetWaker(waker)
	engine := router(handler, principalFor(e, t, f, false, "tasks.manage"))

	failed := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "failed"})
	running := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "running"})
	if status, _ := call(t, engine, http.MethodPost, "/tasks/"+running.String()+"/retry", nil); status != http.StatusConflict {
		t.Fatalf("retry de running deveria dar 409; deu %d", status)
	}
	if len(waker.queues) != 0 {
		t.Fatal("retry recusado despertou a fila")
	}
	if status, _ := call(t, engine, http.MethodPost, "/tasks/"+failed.String()+"/retry", nil); status != http.StatusOK {
		t.Fatalf("retry deveria dar 200; deu %d", status)
	}
	if len(waker.queues) != 1 || waker.queues[0] != queue {
		t.Fatalf("retry deveria despertar a fila %s: %v", queue, waker.queues)
	}
}
