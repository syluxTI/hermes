package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
)

// MaxWebhookBody é o maior corpo aceito na rota pública de webhooks.
const MaxWebhookBody = 1 << 20

// Resultados do recebimento de um webhook.
const (
	WebhookAccepted    = "accepted"
	WebhookDuplicate   = "duplicate"
	WebhookRejected    = "rejected"
	WebhookUnknown     = "unknown"
	WebhookThrottled   = "throttled"
	WebhookUnsupported = "unsupported"
	WebhookUnreadable  = "unreadable"
)

type webhookPayload struct {
	EventID uuid.UUID `json:"event_id"`
}

// ReceiveWebhook trata uma entrega na rota pública. A ordem é a defesa: primeiro o limite por conexão,
// depois a autenticação do remetente, e só então o conteúdo é interpretado. Entrega não autenticada
// fica registrada como rejeição, sem o corpo; entrega autenticada é gravada como veio e processada
// depois, pela fila; o mesmo evento do provedor entra uma única vez.
func (s *Service) ReceiveWebhook(ctx context.Context, id uuid.UUID, r *http.Request, body []byte, remoteIP string) (string, error) {
	// A rota não tem usuário: o trabalho é do sistema, restrito depois ao cliente dono da conexão.
	system := db.UnrestrictedScope(nil)
	var (
		conn    *Connection
		adapter provider.Adapter
		secret  []byte
	)
	err := s.database.InScope(ctx, system, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if conn, err = s.getConnection(ctx, tx, id, false); err != nil {
			return err
		}
		entry, ok := s.registry.Lookup(conn.ProviderKey)
		if !ok || entry.Adapter == nil || !entry.Descriptor.Webhook.Supported {
			return nil
		}
		adapter = entry.Adapter
		secrets, err := s.loadSecrets(ctx, tx, id, provider.CredWebhookSecret)
		if err != nil {
			return err
		}
		secret = []byte(secrets[provider.SecretWebhook])
		return nil
	})
	if errors.Is(err, ErrNotFound) {
		return WebhookUnknown, nil
	}
	if err != nil {
		return "", err
	}
	if adapter == nil {
		return WebhookUnsupported, nil
	}
	limiter, _ := s.inbound.LoadOrStore(id, newBucket(20, 40))
	if limiter.(*bucket).take(time.Now()) > 0 {
		return WebhookThrottled, nil
	}
	scope := db.Scope{ClientIDs: []uuid.UUID{conn.ClientID}}
	var ip *string
	if remoteIP != "" {
		ip = &remoteIP
	}
	hash := hashHex(body)

	reject := func(reason string) (string, error) {
		err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx,
				`INSERT INTO webhook_events (client_id, integration_id, signature_valid, payload_hash, payload_size, status, reason, remote_ip)
				 VALUES ($1, $2, false, $3, $4, 'rejected', $5, $6::inet)`,
				conn.ClientID, id, hash, len(body), reason, ip)
			return err
		})
		return WebhookRejected, err
	}
	if len(secret) == 0 {
		return reject("O segredo do webhook não está configurado nesta conexão.")
	}
	switch err := adapter.VerifyWebhook(r, body, secret, s.now()); {
	case errors.Is(err, provider.ErrReplay):
		return reject("Carimbo de tempo fora da tolerância: entrega antiga ou reapresentada.")
	case err != nil:
		return reject("Assinatura ausente ou inválida.")
	}

	events, parseErr := adapter.ParseWebhook(body)
	if parseErr != nil || len(events) == 0 {
		// Remetente autenticado, conteúdo que o adaptador não reconhece: fica guardado como veio, com falha.
		stored := body
		if !json.Valid(body) {
			text := strings.ToValidUTF8(string(body), "\uFFFD")
			if !utf8.ValidString(text) {
				text = ""
			}
			stored, _ = json.Marshal(text)
		}
		err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx,
				`INSERT INTO webhook_events (client_id, integration_id, provider_event_id, signature_valid, payload, payload_hash,
					payload_size, status, reason, remote_ip, processed_at)
				 VALUES ($1, $2, $3, true, $4::jsonb, $5, $6, 'failed', $7, $8::inet, now())
				 ON CONFLICT (integration_id, provider_event_id) WHERE provider_event_id IS NOT NULL DO NOTHING`,
				conn.ClientID, id, "sha256:"+hash, string(stored), hash, len(body),
				"Evento autenticado, mas em formato que o adaptador não reconhece.", ip)
			return err
		})
		return WebhookUnreadable, err
	}

	result := WebhookDuplicate
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		for _, event := range events {
			var eventID uuid.UUID
			err := tx.QueryRow(ctx,
				`INSERT INTO webhook_events (client_id, integration_id, provider_event_id, event_type, signature_valid, payload,
					payload_hash, payload_size, status, remote_ip)
				 VALUES ($1, $2, $3, $4, true, $5::jsonb, $6, $7, 'received', $8::inet)
				 ON CONFLICT (integration_id, provider_event_id) WHERE provider_event_id IS NOT NULL DO NOTHING
				 RETURNING id`,
				conn.ClientID, id, event.EventID, nullable(event.EventType), string(body), hash, len(body), ip).Scan(&eventID)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			result = WebhookAccepted
			if _, err := s.queue.EnqueueTx(ctx, tx, QueueName, TaskWebhook, &conn.ClientID, webhookPayload{EventID: eventID},
				TaskWebhook+":"+eventID.String()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if result == WebhookAccepted {
		s.queue.Notify(ctx, QueueName)
	}
	return result, nil
}

// HandleWebhook processa um evento aceito. Reexecutar é inofensivo: o evento só sai de "received" uma
// vez, e os registros que ele carrega passam pela mesma identidade idempotente da sincronização.
func (s *Service) HandleWebhook(ctx context.Context, job jobs.Job) error {
	var p webhookPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil || p.EventID == uuid.Nil {
		return jobs.Permanent(errors.New("payload da tarefa de webhook ilegível"))
	}
	if job.ClientID == nil {
		return jobs.Permanent(errors.New("tarefa de webhook sem cliente"))
	}
	scope := db.Scope{ClientIDs: []uuid.UUID{*job.ClientID}}
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		return s.processEvent(ctx, tx, p.EventID)
	})
	if err == nil || job.Attempt < job.MaxAttempts {
		return err
	}
	// Última tentativa: o evento fica marcado como falho, com o corpo preservado para reprocessamento manual.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	saveErr := s.database.InScope(saveCtx, scope, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`UPDATE webhook_events SET status = 'failed', reason = $2, processed_at = now() WHERE id = $1 AND status = 'received'`,
			p.EventID, "O processamento falhou depois de todas as tentativas. O evento permanece guardado.")
		return err
	})
	if saveErr != nil {
		return saveErr
	}
	return jobs.Permanent(err)
}

func (s *Service) processEvent(ctx context.Context, tx pgx.Tx, eventID uuid.UUID) error {
	var integrationID uuid.UUID
	var providerEventID, status, payload string
	err := tx.QueryRow(ctx,
		`SELECT integration_id, provider_event_id, status, payload::text FROM webhook_events WHERE id = $1 FOR UPDATE`,
		eventID).Scan(&integrationID, &providerEventID, &status, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if status != EventReceived {
		return nil
	}
	finish := func(status, reason string) error {
		_, err := tx.Exec(ctx,
			`UPDATE webhook_events SET status = $2, reason = $3, processed_at = now() WHERE id = $1`,
			eventID, status, nullable(reason))
		return err
	}
	conn, err := s.getConnection(ctx, tx, integrationID, true)
	if errors.Is(err, ErrNotFound) {
		return finish(EventIgnored, "A conexão foi excluída antes de o evento ser processado.")
	}
	if err != nil {
		return err
	}
	// Só conexão que já passou por um teste real recebe dados: o webhook não substitui a verificação.
	if !oneOf(conn.Status, StatusConnected, StatusSyncing, StatusConnectionError, StatusAuthExpired) {
		return finish(EventIgnored, "Conexão "+statusLabels[conn.Status]+": o evento foi guardado, mas não processado.")
	}
	entry, ok := s.registry.Lookup(conn.ProviderKey)
	if !ok || entry.Adapter == nil {
		return finish(EventIgnored, "O provedor desta conexão não tem mais adaptador.")
	}
	events, err := entry.Adapter.ParseWebhook([]byte(payload))
	if err != nil {
		return finish(EventFailed, "O evento guardado não pôde ser interpretado pelo adaptador.")
	}
	var records []provider.RawRecord
	for _, event := range events {
		if event.EventID == providerEventID {
			records = event.Records
		}
	}
	if len(records) == 0 {
		return finish(EventIgnored, "Tipo de evento sem efeito sobre os lançamentos do Hermes.")
	}
	// raw_records exige uma execução de sincronização como origem; o evento ganha a sua, já encerrada,
	// para não disputar com a execução viva da conexão.
	var syncID uuid.UUID
	if err := tx.QueryRow(ctx,
		`INSERT INTO integration_syncs (client_id, integration_id, sync_type, trigger_kind, status, started_at, finished_at)
		 VALUES ($1, $2, 'webhook', 'webhook', 'succeeded', now(), now()) RETURNING id`,
		conn.ClientID, conn.ID).Scan(&syncID); err != nil {
		return err
	}
	total, err := s.persistRecords(ctx, tx, conn, syncID, &eventID, entry.Adapter, records)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE integration_syncs SET records_fetched = $2, records_promoted = $3, records_duplicate = $4,
		        records_updated = $5, records_conflict = $6, records_rejected = $7
		  WHERE id = $1`, syncID, total.fetched, total.promoted, total.duplicate, total.updated, total.conflict,
		total.rejected); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE integrations SET record_count = record_count + $2 WHERE id = $1`,
		conn.ID, total.promoted); err != nil {
		return err
	}
	reason := ""
	if total.conflict+total.rejected > 0 {
		reason = fmt.Sprintf("%d registro(s) em conflito e %d rejeitado(s); nada foi alterado para eles.", total.conflict, total.rejected)
	}
	if err := finish(EventProcessed, reason); err != nil {
		return err
	}
	after := map[string]any{
		"webhook_event_id": eventID, "integration_sync_id": syncID, "promoted": total.promoted, "updated": total.updated,
		"duplicate": total.duplicate, "conflict": total.conflict, "rejected": total.rejected,
	}
	return ops.LogTx(ctx, tx, s.entry(ops.Entry{ActorType: "integration"}, conn, "integrations.webhook_processed", nil, after))
}

const eventSelect = `SELECT id, integration_id, provider_event_id, event_type, signature_valid, status, reason,
       payload_hash::text, payload_size, received_at, processed_at FROM webhook_events`

func scanEvent(row pgx.Row) (*WebhookEvent, error) {
	var e WebhookEvent
	err := row.Scan(&e.ID, &e.IntegrationID, &e.ProviderEventID, &e.EventType, &e.SignatureValid, &e.Status, &e.Reason,
		&e.PayloadHash, &e.PayloadSize, &e.ReceivedAt, &e.ProcessedAt)
	return &e, err
}

// ListWebhookEvents devolve os eventos recebidos pela conexão, inclusive os rejeitados.
func (s *Service) ListWebhookEvents(ctx context.Context, scope db.Scope, id uuid.UUID, status string, limit int,
	cursor string) ([]WebhookEvent, string, error) {
	cur, err := decodeCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	limit = pageLimit(limit)
	out := []WebhookEvent{}
	next := ""
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := s.getConnection(ctx, tx, id, false); err != nil {
			return err
		}
		query := eventSelect + ` WHERE integration_id = $1`
		args := []any{id}
		if status != "" {
			args = append(args, status)
			query += fmt.Sprintf(` AND status = $%d`, len(args))
		}
		if cur != nil {
			args = append(args, cur.At, cur.ID)
			query += fmt.Sprintf(` AND (received_at, id) < ($%d, $%d)`, len(args)-1, len(args))
		}
		rows, err := tx.Query(ctx, query+fmt.Sprintf(` ORDER BY received_at DESC, id DESC LIMIT %d`, limit+1), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			event, err := scanEvent(rows)
			if err != nil {
				return err
			}
			out = append(out, *event)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	if len(out) > limit {
		out = out[:limit]
		next = encodeCursor(out[limit-1].ReceivedAt, out[limit-1].ID)
	}
	return out, next, nil
}

// WebhookEventDetail é o evento com o corpo guardado (ausente em evento rejeitado).
type WebhookEventDetail struct {
	WebhookEvent
	Payload json.RawMessage `json:"payload"`
}

// GetWebhookEvent devolve um evento com o corpo como foi recebido.
func (s *Service) GetWebhookEvent(ctx context.Context, scope db.Scope, id, eventID uuid.UUID) (*WebhookEventDetail, error) {
	var out WebhookEventDetail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		event, err := scanEvent(tx.QueryRow(ctx, eventSelect+` WHERE id = $1 AND integration_id = $2`, eventID, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out.WebhookEvent = *event
		var payload *string
		if err := tx.QueryRow(ctx, `SELECT payload::text FROM webhook_events WHERE id = $1`, eventID).Scan(&payload); err != nil {
			return err
		}
		if payload != nil {
			out.Payload = json.RawMessage(*payload)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
