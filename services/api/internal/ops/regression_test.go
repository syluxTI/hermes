package ops

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

// B7: tarefa humana (com responsável) não é trabalho do worker: reenfileirá-la a deixaria em
// "queued" para sempre, porque o runner nunca reivindica tarefa com assigned_to_user_id.
func TestRetryRefusesHumanTask(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	queue := testQueue(t, e.admin)
	id := seedTask(t, e.admin, queue, taskSeed{Client: &f.ClientID, Status: "failed", Attempts: 1,
		LastError: ptr("não resolvida"), Assignee: &f.UserID})

	if _, err := e.repo.RetryTask(context.Background(), f.Scope(), id, Entry{ActorUserID: &f.UserID}); !errors.Is(err, ErrHumanTask) {
		t.Fatalf("retry de tarefa humana deveria dar ErrHumanTask: %v", err)
	}
	var status string
	if err := e.admin.QueryRow(context.Background(), `SELECT status FROM tasks WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("a tarefa humana foi alterada: %s", status)
	}

	engine := router(e.handler, principalFor(e, t, f, false, "tasks.manage", "tasks.read"))
	code, body := call(t, engine, http.MethodPost, "/tasks/"+id.String()+"/retry", nil)
	if code != http.StatusConflict || !strings.Contains(string(body), "responsável") {
		t.Fatalf("resposta do retry de tarefa humana: %d %s", code, body)
	}
}

// B12: resposta 500 registra a causa em c.Errors (o middleware de log a imprime) sem vazá-la no corpo.
func TestInternalErrorRecordsTheCause(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(httpx.RequestIDMiddleware())
	var recorded []string
	private := engine.Group("/api/v1")
	private.Use(func(c *gin.Context) {
		c.Set("principal", principalFor(e, t, f, false, "tasks.read", "notifications.read", "audit.read"))
		c.Next()
		for _, item := range c.Errors {
			recorded = append(recorded, item.Error())
		}
	})
	e.handler.Register(private)

	for _, path := range []string{"/tasks", "/notifications", "/tasks/queues/status"} {
		recorded = nil
		// Contexto já cancelado: a consulta ao banco falha e o handler responde 500.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		request := httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil).WithContext(ctx)
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("%s: esperava 500, veio %d %s", path, recorder.Code, recorder.Body.String())
		}
		if len(recorded) == 0 {
			t.Fatalf("%s: o 500 não registrou a causa em c.Errors", path)
		}
		if strings.Contains(recorder.Body.String(), recorded[0]) || strings.Contains(recorder.Body.String(), "context canceled") {
			t.Fatalf("%s: a causa vazou na resposta: %s", path, recorder.Body.String())
		}
	}
}
