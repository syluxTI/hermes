package notify

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/mail"
)

type senderFalso struct {
	enviadas []mail.Message
	erro     error
}

func (s *senderFalso) Name() string                    { return "falso" }
func (s *senderFalso) Configured(context.Context) bool { return s.erro == nil }
func (s *senderFalso) Send(_ context.Context, m mail.Message) (mail.Result, error) {
	if s.erro != nil {
		return mail.Result{}, s.erro
	}
	s.enviadas = append(s.enviadas, m)
	return mail.Result{MessageID: "<id-" + m.Subject + ">", Provider: "falso"}, nil
}

func servico(t *testing.T, sender mail.Sender, habilitado bool) (*Service, *db.DB) {
	t.Helper()
	database := dbtest.App(t)
	queue := jobs.NewQueue(database, nil, nil)
	svc := NewService(database, queue, sender, Options{
		From:    mail.Address{Name: "Hermes", Email: "no-reply@sylux.com.br"},
		BaseURL: "https://hermes.sylux.com.br",
		Enabled: habilitado,
	}, nil)
	return svc, database
}

// contar filtra pela entidade de origem, e não só pelo modelo: o registro de e-mail sobrevive de
// propósito à remoção do cliente e do usuário (ON DELETE SET NULL), então contar por modelo somaria
// execuções anteriores da suíte.
func contar(t *testing.T, database *db.DB, scope db.Scope, template, entityID string) (int, string) {
	t.Helper()
	var total int
	var status string
	err := database.InScope(context.Background(), scope, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT count(*), coalesce(max(status), '') FROM email_messages
			  WHERE template = $1 AND entity_id = $2`,
			template, entityID).Scan(&total, &status)
	})
	if err != nil {
		t.Fatalf("leitura do registro falhou: %v", err)
	}
	return total, status
}

func TestEnfileirarGravaNaMesmaTransacaoENaoDuplica(t *testing.T) {
	admin := dbtest.Admin(t)
	fx := dbtest.NewFixture(t, admin)
	sender := &senderFalso{}
	svc, database := servico(t, sender, true)
	ctx := context.Background()

	req := Request{
		Template:   "report.ready",
		ClientID:   &fx.ClientID,
		EntityType: "report",
		EntityID:   uuid.NewString(),
		ActionPath: "/relatorios",
	}

	for i := 0; i < 2; i++ {
		if err := svc.Enqueue(ctx, fx.Unrestricted(), mesmoDestinatario(req, fx.UserID)); err != nil {
			t.Fatalf("enfileiramento %d falhou: %v", i+1, err)
		}
	}

	total, status := contar(t, database, fx.Unrestricted(), "report.ready", req.EntityID)
	if total != 1 {
		t.Fatalf("o mesmo fato gerou %d registros; a chave de idempotência deveria permitir um só", total)
	}
	if status != "queued" {
		t.Fatalf("estado inesperado logo após enfileirar: %q", status)
	}
}

func mesmoDestinatario(req Request, userID uuid.UUID) Request {
	req.UserID = &userID
	req.To = Recipient{Name: "Analista", Email: "analista@example.com"}
	return req
}

func TestEnvioMarcaEnviadoEGuardaOIdentificadorDoProvedor(t *testing.T) {
	admin := dbtest.Admin(t)
	fx := dbtest.NewFixture(t, admin)
	sender := &senderFalso{}
	svc, database := servico(t, sender, true)
	ctx := context.Background()

	req := mesmoDestinatario(Request{
		Template:   "report.ready",
		ClientID:   &fx.ClientID,
		EntityType: "report",
		EntityID:   uuid.NewString(),
		ActionPath: "/relatorios",
	}, fx.UserID)

	if err := svc.Enqueue(ctx, fx.Unrestricted(), req); err != nil {
		t.Fatalf("enfileiramento falhou: %v", err)
	}

	var id uuid.UUID
	err := database.InScope(ctx, fx.Unrestricted(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT id FROM email_messages WHERE template = 'report.ready' AND entity_id = $1`,
			req.EntityID).Scan(&id)
	})
	if err != nil {
		t.Fatalf("leitura do registro falhou: %v", err)
	}

	if err := svc.deliver(ctx, jobPayload{MessageID: id, Request: req}, false); err != nil {
		t.Fatalf("entrega falhou: %v", err)
	}
	if len(sender.enviadas) != 1 {
		t.Fatalf("esperava uma mensagem no provedor, foram %d", len(sender.enviadas))
	}
	if sender.enviadas[0].HTML == "" || sender.enviadas[0].Text == "" {
		t.Fatal("a mensagem precisa viajar com HTML e com a alternativa em texto")
	}

	var status, providerID string
	var sentAt *time.Time
	err = database.InScope(ctx, fx.Unrestricted(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT status, coalesce(provider_id, ''), sent_at FROM email_messages WHERE id = $1`,
			id).Scan(&status, &providerID, &sentAt)
	})
	if err != nil {
		t.Fatalf("leitura do resultado falhou: %v", err)
	}
	if status != "sent" || providerID == "" || sentAt == nil {
		t.Fatalf("o envio não foi registrado como concluído: status=%q provedor=%q enviado_em=%v",
			status, providerID, sentAt)
	}

	if err := svc.deliver(ctx, jobPayload{MessageID: id, Request: req}, false); err != nil {
		t.Fatalf("segunda entrega falhou: %v", err)
	}
	if len(sender.enviadas) != 1 {
		t.Fatal("repetir o job mandou o e-mail de novo; a reserva do registro deveria impedir")
	}
}

func TestEnvioDesligadoRegistraComoSuprimido(t *testing.T) {
	admin := dbtest.Admin(t)
	fx := dbtest.NewFixture(t, admin)
	sender := &senderFalso{}
	svc, database := servico(t, sender, false)

	req := mesmoDestinatario(Request{
		Template: "report.ready", ClientID: &fx.ClientID,
		EntityType: "report", EntityID: uuid.NewString(),
	}, fx.UserID)

	if err := svc.Enqueue(context.Background(), fx.Unrestricted(), req); err != nil {
		t.Fatalf("enfileiramento falhou: %v", err)
	}
	total, status := contar(t, database, fx.Unrestricted(), "report.ready", req.EntityID)
	if total != 1 || status != "suppressed" {
		t.Fatalf("com envio desligado esperava um registro suprimido, veio %d em %q", total, status)
	}
	if len(sender.enviadas) != 0 {
		t.Fatal("nada pode chegar ao provedor com o envio desligado")
	}
}

func TestOptOutValeParaOperacionalENaoParaSeguranca(t *testing.T) {
	admin := dbtest.Admin(t)
	fx := dbtest.NewFixture(t, admin)
	sender := &senderFalso{}
	svc, database := servico(t, sender, true)
	ctx := context.Background()

	if _, err := admin.Exec(ctx, `UPDATE users SET email_opt_out = true WHERE id = $1`, fx.UserID); err != nil {
		t.Fatalf("não consegui marcar o opt-out: %v", err)
	}

	operacional := mesmoDestinatario(Request{
		Template: "report.ready", ClientID: &fx.ClientID,
		EntityType: "report", EntityID: uuid.NewString(),
	}, fx.UserID)
	if err := svc.Enqueue(ctx, fx.Unrestricted(), operacional); err != nil {
		t.Fatalf("enfileiramento operacional falhou: %v", err)
	}
	total, status := contar(t, database, fx.Unrestricted(), "report.ready", operacional.EntityID)
	if total != 1 || status != "suppressed" {
		t.Fatalf("quem dispensou e-mail operacional não deveria receber: %d em %q", total, status)
	}

	seguranca := mesmoDestinatario(Request{
		Template: "account.password_changed", EntityType: "user", EntityID: fx.UserID.String(),
	}, fx.UserID)
	if err := svc.Enqueue(ctx, fx.Unrestricted(), seguranca); err != nil {
		t.Fatalf("enfileiramento de segurança falhou: %v", err)
	}
	total, status = contar(t, database, fx.Unrestricted(), "account.password_changed", seguranca.EntityID)
	if total != 1 || status != "queued" {
		t.Fatalf("aviso de segurança precisa sair mesmo com opt-out: %d em %q", total, status)
	}
}
