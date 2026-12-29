package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/mail"
)

type Options struct {
	From     mail.Address
	ReplyTo  *mail.Address
	BaseURL  string
	Enabled  bool
	Instance string
}

type Service struct {
	database *db.DB
	queue    *jobs.Queue
	sender   mail.Sender
	opts     Options
	logger   *slog.Logger
}

func NewService(database *db.DB, queue *jobs.Queue, sender mail.Sender, opts Options, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	if sender == nil {
		sender = mail.Disabled("nenhum remetente configurado")
	}
	return &Service{database: database, queue: queue, sender: sender, opts: opts, logger: logger}
}

func (s *Service) Enabled() bool { return s != nil && s.opts.Enabled }

func (s *Service) EnqueueTx(ctx context.Context, tx pgx.Tx, req Request) error {
	if s == nil {
		return nil
	}
	req, err := s.withClientName(ctx, tx, req)
	if err != nil {
		return err
	}
	if err := req.validate(); err != nil {
		return err
	}
	if !s.opts.Enabled {
		_, err := s.record(ctx, tx, req, "suppressed", "", "mail_disabled",
			"envio de e-mail desligado na configuração da instância")
		return err
	}
	allowed, reason, err := s.allowed(ctx, tx, req)
	if err != nil {
		return err
	}
	if !allowed {
		_, err := s.record(ctx, tx, req, "suppressed", "", "recipient_opted_out", reason)
		return err
	}
	id, err := s.record(ctx, tx, req, "queued", "", "", "")
	if err != nil || id == uuid.Nil {
		return err
	}
	payload := jobPayload{MessageID: id, Request: req}
	if _, err := s.queue.EnqueueTx(ctx, tx, QueueName, TaskType, req.ClientID, payload, "mail:"+id.String()); err != nil {
		return fmt.Errorf("enfileiramento do e-mail falhou: %w", err)
	}
	return nil
}

func (s *Service) Enqueue(ctx context.Context, scope db.Scope, req Request) error {
	if s == nil {
		return nil
	}
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		return s.EnqueueTx(ctx, tx, req)
	})
	if err != nil {
		return err
	}
	s.queue.Notify(ctx, QueueName)
	return nil
}

func (s *Service) allowed(ctx context.Context, tx pgx.Tx, req Request) (bool, string, error) {
	tpl := catalog[req.Template]
	if tpl.Security || req.UserID == nil {
		return true, "", nil
	}
	var optOut bool
	err := tx.QueryRow(ctx, `SELECT email_opt_out FROM users WHERE id = $1`, *req.UserID).Scan(&optOut)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "destinatário não é usuário desta instância", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("leitura da preferência de e-mail falhou: %w", err)
	}
	if optOut {
		return false, "usuário dispensou e-mails operacionais", nil
	}
	return true, "", nil
}

func (s *Service) record(ctx context.Context, tx pgx.Tx, req Request, status, providerID, failureType, failureDetail string) (uuid.UUID, error) {
	tpl := catalog[req.Template]
	subject := tpl.Subject
	if rendered, err := Render(req, s.opts.BaseURL); err == nil {
		subject = rendered.Subject
	}
	var sentAt *time.Time
	if status == "sent" {
		now := time.Now().UTC()
		sentAt = &now
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx,
		`INSERT INTO email_messages (client_id, user_id, template, recipient, recipient_name, subject,
		                             status, provider, provider_id, failure_type, failure_detail,
		                             entity_type, entity_id, idempotency_key, sent_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		 ON CONFLICT (idempotency_key) DO NOTHING
		 RETURNING id`,
		req.ClientID, req.UserID, req.Template, strings.ToLower(strings.TrimSpace(req.To.Email)),
		strings.TrimSpace(req.To.Name), subject, status, s.sender.Name(),
		nullable(providerID), nullable(failureType), nullable(truncate(failureDetail, 500)),
		nullable(req.EntityType), nullable(req.EntityID), req.idempotency(), sentAt).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("registro do e-mail falhou: %w", err)
	}
	return id, nil
}

type jobPayload struct {
	MessageID uuid.UUID `json:"message_id"`
	Request   Request   `json:"request"`
}

func (s *Service) HandleJob(ctx context.Context, payload json.RawMessage, attempt, maxAttempts int) error {
	var body jobPayload
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil
	}
	return s.deliver(ctx, body, attempt >= maxAttempts)
}

func (s *Service) deliver(ctx context.Context, body jobPayload, lastAttempt bool) error {
	claimed, err := s.claim(ctx, body.MessageID)
	if err != nil {
		return err
	}
	if !claimed {
		return nil
	}

	rendered, err := Render(body.Request, s.opts.BaseURL)
	if err != nil {
		return s.finish(ctx, body.MessageID, "failed", "", "unrenderable", err.Error())
	}

	msg := mail.Message{
		From:    s.opts.From,
		ReplyTo: s.opts.ReplyTo,
		To:      []mail.Address{{Name: body.Request.To.Name, Email: body.Request.To.Email}},
		Subject: rendered.Subject,
		HTML:    rendered.HTML,
		Text:    rendered.Text,
		Tags:    []string{body.Request.Template},
		Headers: map[string]string{"X-Hermes-Template": body.Request.Template},
	}

	result, err := s.sender.Send(ctx, msg)
	if err == nil {
		return s.finish(ctx, body.MessageID, "sent", result.MessageID, "", "")
	}

	var mailErr *mail.Error
	failureType := "send_failed"
	if errors.As(err, &mailErr) {
		failureType = mailErr.Type
	}
	if mail.Retryable(err) && !lastAttempt {
		s.logger.Warn("envio de e-mail falhou e será repetido",
			slog.String("modelo", body.Request.Template), slog.String("motivo", failureType))
		return err
	}
	return s.finish(ctx, body.MessageID, "failed", "", failureType, err.Error())
}

func (s *Service) claim(ctx context.Context, id uuid.UUID) (bool, error) {
	scope := db.UnrestrictedScope(nil)
	var claimed bool
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE email_messages SET attempts = attempts + 1
			  WHERE id = $1 AND status = 'queued'`, id)
		if err != nil {
			return fmt.Errorf("reserva do e-mail falhou: %w", err)
		}
		claimed = tag.RowsAffected() == 1
		return nil
	})
	return claimed, err
}

func (s *Service) finish(ctx context.Context, id uuid.UUID, status, providerID, failureType, failureDetail string) error {
	scope := db.UnrestrictedScope(nil)
	return s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`UPDATE email_messages
			    SET status = $2,
			        provider_id = $3,
			        failure_type = $4,
			        failure_detail = $5,
			        sent_at = CASE WHEN $2 = 'sent' THEN now() ELSE NULL END
			  WHERE id = $1`,
			id, status, nullable(providerID), nullable(failureType), nullable(truncate(failureDetail, 500)))
		if err != nil {
			return fmt.Errorf("conclusão do e-mail falhou: %w", err)
		}
		return nil
	})
}

func (s *Service) RegisterJobs(runner *jobs.Runner) {
	runner.Handle(TaskType, func(ctx context.Context, job jobs.Job) error {
		return s.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
	})
}

func nullable(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit]
}

func (s *Service) EnqueueToUserTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, req Request) error {
	if s == nil {
		return nil
	}
	var email, fullName string
	err := tx.QueryRow(ctx, `SELECT email, full_name FROM users WHERE id = $1 AND status = 'active'`,
		userID).Scan(&email, &fullName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("leitura do destinatário falhou: %w", err)
	}
	req.UserID = &userID
	req.To = Recipient{Name: fullName, Email: email}
	return s.EnqueueTx(ctx, tx, req)
}

// Audience é quem recebe um e-mail dirigido a um cliente: todo usuário ativo que enxerga aquele
// cliente e tem a permissão exigida pelo assunto. Carteira restrita filtra por scope_client_id;
// escopo irrestrito (scope_client_id nulo) alcança qualquer cliente.
const audienceQuery = `
SELECT DISTINCT u.id, u.email, u.full_name
  FROM users u
  JOIN user_roles ur ON ur.user_id = u.id
  JOIN role_permissions rp ON rp.role_id = ur.role_id
  JOIN permissions p ON p.id = rp.permission_id
 WHERE u.status = 'active'
   AND u.email_opt_out = false
   AND p.key = $2
   AND (ur.scope_client_id IS NULL OR ur.scope_client_id = $1)
 ORDER BY u.full_name
 LIMIT 200`

func (s *Service) EnqueueToClientTx(ctx context.Context, tx pgx.Tx, clientID uuid.UUID,
	permission string, req Request) error {
	if s == nil {
		return nil
	}
	rows, err := tx.Query(ctx, audienceQuery, clientID, permission)
	if err != nil {
		return fmt.Errorf("leitura da audiência falhou: %w", err)
	}
	type target struct {
		id    uuid.UUID
		email string
		name  string
	}
	var targets []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.email, &t.name); err != nil {
			rows.Close()
			return fmt.Errorf("leitura da audiência falhou: %w", err)
		}
		targets = append(targets, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("leitura da audiência falhou: %w", err)
	}

	base := req
	base.ClientID = &clientID
	for _, t := range targets {
		one := base
		one.UserID = &t.id
		one.To = Recipient{Name: t.name, Email: t.email}
		one.IdempotencyKey = strings.Join([]string{base.Template, base.EntityType, base.EntityID, t.id.String()}, ":")
		if err := s.EnqueueTx(ctx, tx, one); err != nil {
			return err
		}
	}
	return nil
}

var _ Dispatcher = (*Service)(nil)

// withClientName preenche a variável "client" quando o modelo a exige e o chamador não a informou.
// Fica aqui, e não em cada módulo, para que todo caminho de envio resolva o nome do mesmo jeito.
func (s *Service) withClientName(ctx context.Context, tx pgx.Tx, req Request) (Request, error) {
	tpl, known := catalog[req.Template]
	if !known || req.ClientID == nil {
		return req, nil
	}
	precisa := false
	for _, name := range tpl.Vars {
		if name == "client" {
			precisa = true
			break
		}
	}
	if !precisa || strings.TrimSpace(req.Vars["client"]) != "" {
		return req, nil
	}
	name, err := clientName(ctx, tx, *req.ClientID)
	if err != nil {
		return req, err
	}
	if name == "" {
		return req, nil
	}
	vars := make(map[string]string, len(req.Vars)+1)
	for k, v := range req.Vars {
		vars[k] = v
	}
	vars["client"] = name
	req.Vars = vars
	return req, nil
}

// clientName evita que cada módulo repita a mesma consulta para preencher o nome do cliente no corpo.
func clientName(ctx context.Context, tx pgx.Tx, clientID uuid.UUID) (string, error) {
	var name string
	err := tx.QueryRow(ctx, `SELECT legal_name FROM clients WHERE id = $1`, clientID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("leitura do nome do cliente falhou: %w", err)
	}
	return name, nil
}
