package notify

import (
	"context"
	"os"
	"strings"
	"testing"

	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/mail"
)

// TestFluxoCompletoContraOBrevo percorre o caminho real: o fato grava o registro na transação, o job
// entrega pelo provedor e o registro fecha com o identificador que o Brevo devolveu. Envia e-mail de
// verdade, por isso só roda com HERMES_MAIL_E2E_TO definido; sem isso é ignorado.
func TestFluxoCompletoContraOBrevo(t *testing.T) {
	destino := strings.TrimSpace(os.Getenv("HERMES_MAIL_E2E_TO"))
	chave := strings.TrimSpace(os.Getenv("HERMES_BREVO_API_KEY"))
	if destino == "" || chave == "" {
		t.Skip("defina HERMES_MAIL_E2E_TO e HERMES_BREVO_API_KEY para exercitar o envio real")
	}

	admin := dbtest.Admin(t)
	fx := dbtest.NewFixture(t, admin)
	database := dbtest.App(t)
	queue := jobs.NewQueue(database, nil, nil)

	sender := mail.NewBrevo(mail.BrevoOptions{APIKey: chave})
	if sender == nil {
		t.Fatal("cliente do Brevo não foi criado")
	}
	svc := NewService(database, queue, sender, Options{
		From:    mail.Address{Name: envOr("HERMES_MAIL_FROM_NAME", "Hermes"), Email: envOr("HERMES_MAIL_FROM", "no-reply@sylux.com.br")},
		BaseURL: envOr("HERMES_APP_BASE_URL", "https://hermes.sylux.com.br"),
		Enabled: true,
	}, nil)

	ctx := context.Background()
	req := Request{
		Template:   "reconciliation.critical",
		To:         Recipient{Name: "Verificação de ponta a ponta", Email: destino},
		UserID:     &fx.UserID,
		ClientID:   &fx.ClientID,
		EntityType: "reconciliation_run",
		EntityID:   uuid.NewString(),
		Facts: []Fact{
			{Label: "Diferença", Value: "R$ 2.740,18", Mono: true},
			{Label: "Origem", Value: "teste automatizado do Hermes"},
		},
		ActionPath: "/conciliacao",
	}

	if err := svc.Enqueue(ctx, fx.Unrestricted(), req); err != nil {
		t.Fatalf("enfileiramento falhou: %v", err)
	}

	var id uuid.UUID
	var status string
	err := database.InScope(ctx, fx.Unrestricted(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT id, status FROM email_messages WHERE entity_id = $1`, req.EntityID).Scan(&id, &status)
	})
	if err != nil {
		t.Fatalf("o registro não foi criado na transação do fato: %v", err)
	}
	if status != "queued" {
		t.Fatalf("logo após o fato o registro deveria estar na fila, está em %q", status)
	}

	// O worker entrega a partir do payload que foi para a fila, não de um objeto refeito aqui:
	// é esse payload que precisa estar completo.
	var payload []byte
	err = database.InScope(ctx, fx.Unrestricted(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT payload FROM tasks WHERE task_type = $1 AND idempotency_key = $2`,
			TaskType, "mail:"+id.String()).Scan(&payload)
	})
	if err != nil {
		t.Fatalf("a tarefa de envio não foi enfileirada: %v", err)
	}
	if err := svc.HandleJob(ctx, json.RawMessage(payload), 1, 5); err != nil {
		t.Fatalf("entrega falhou: %v", err)
	}

	var providerID string
	var failure *string
	err = database.InScope(ctx, fx.Unrestricted(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT status, coalesce(provider_id, ''), failure_detail FROM email_messages WHERE id = $1`,
			id).Scan(&status, &providerID, &failure)
	})
	if err != nil {
		t.Fatalf("leitura do resultado falhou: %v", err)
	}
	if status != "sent" {
		detalhe := ""
		if failure != nil {
			detalhe = *failure
		}
		t.Fatalf("o provedor não aceitou: status=%q detalhe=%q", status, detalhe)
	}
	if providerID == "" {
		t.Fatal("sem identificador do provedor não há como rastrear a entrega depois")
	}
	t.Logf("entregue ao Brevo para %s com identificador %s", destino, providerID)
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
