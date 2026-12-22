package ops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

// Notification é o que os outros pacotes emitem. UserID nulo endereça a notificação a todos que
// enxergam o cliente; ClientID nulo, com UserID nulo, só alcança quem tem escopo irrestrito.
type Notification struct {
	ClientID   *uuid.UUID
	UserID     *uuid.UUID
	Kind       string
	Severity   string // info, warning ou critical; vazio = info
	Title      string
	Body       string
	Link       string
	EntityType string
	EntityID   string
}

var severities = map[string]bool{"info": true, "warning": true, "critical": true}

// NotifyTx grava a notificação na transação do chamador: ela só existe se o fato que a motivou existir.
func NotifyTx(ctx context.Context, tx pgx.Tx, n Notification) error {
	kind := strings.TrimSpace(n.Kind)
	title := strings.TrimSpace(n.Title)
	if kind == "" {
		return errors.New("notificação: kind é obrigatório")
	}
	if title == "" {
		return errors.New("notificação: title é obrigatório")
	}
	severity := strings.TrimSpace(n.Severity)
	if severity == "" {
		severity = "info"
	}
	if !severities[severity] {
		return fmt.Errorf("notificação: severidade %q inválida (use info, warning ou critical)", severity)
	}
	_, err := tx.Exec(ctx,
		`INSERT INTO notifications (client_id, user_id, kind, severity, title, body, link, entity_type, entity_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		n.ClientID, n.UserID, kind, severity, title, strings.TrimSpace(n.Body),
		nullable(n.Link), nullable(n.EntityType), nullable(n.EntityID))
	if err != nil {
		return fmt.Errorf("gravação da notificação falhou: %w", err)
	}
	return nil
}

// NotificationItem é a notificação devolvida pela API.
type NotificationItem struct {
	ID         uuid.UUID  `json:"id"`
	ClientID   *uuid.UUID `json:"client_id"`
	ClientName *string    `json:"client_name"`
	UserID     *uuid.UUID `json:"user_id"`
	Kind       string     `json:"kind"`
	Severity   string     `json:"severity"`
	Title      string     `json:"title"`
	Body       string     `json:"body"`
	Link       *string    `json:"link"`
	EntityType *string    `json:"entity_type"`
	EntityID   *string    `json:"entity_id"`
	ReadAt     *time.Time `json:"read_at"`
	CreatedAt  time.Time  `json:"created_at"`
}

type NotificationFilter struct {
	UnreadOnly bool
	Severity   string
}

// A RLS decide o que o escopo pode enxergar; este predicado reduz isso ao que é do próprio usuário:
// notificações endereçadas a ele e as coletivas (sem destinatário). Notificação pessoal de outro
// usuário do mesmo cliente não aparece nem pode ser marcada como lida por terceiros.
//
// A segunda condição repete o WITH CHECK da política: a RLS deixa ler a notificação pessoal de um
// cliente fora da carteira, mas recusa o UPDATE que a marcaria como lida — e uma única linha assim
// faria o read-all inteiro falhar. Sem ela, o usuário ficaria com uma não lida que nunca some.
const ownNotification = `(n.user_id = app_current_user() OR n.user_id IS NULL)
	AND (n.client_id IS NULL OR app_client_scope_allows(n.client_id))`

const notificationColumns = `n.id, n.client_id, c.legal_name, n.user_id, n.kind, n.severity, n.title, n.body,
	n.link, n.entity_type, n.entity_id, n.read_at, n.created_at`

func scanNotification(row pgx.Row, n *NotificationItem) error {
	return row.Scan(&n.ID, &n.ClientID, &n.ClientName, &n.UserID, &n.Kind, &n.Severity, &n.Title, &n.Body,
		&n.Link, &n.EntityType, &n.EntityID, &n.ReadAt, &n.CreatedAt)
}

// ListNotifications devolve a página, o cursor da seguinte e o total de não lidas do usuário
// (o total ignora filtros e paginação: é o número do sino).
func (r *Repository) ListNotifications(ctx context.Context, scope db.Scope, f NotificationFilter, limit int, cur *cursor) ([]NotificationItem, string, int, error) {
	var a args
	conds := []string{ownNotification}
	if f.UnreadOnly {
		conds = append(conds, "n.read_at IS NULL")
	}
	if f.Severity != "" {
		conds = append(conds, "n.severity = "+a.add(f.Severity))
	}
	if cur != nil {
		conds = append(conds, "(n.created_at, n.id) < ("+a.add(cur.At)+", "+a.add(cur.ID)+")")
	}
	query := `SELECT ` + notificationColumns + ` FROM notifications n LEFT JOIN clients c ON c.id = n.client_id` +
		where(conds) + ` ORDER BY n.created_at DESC, n.id DESC LIMIT ` + a.add(limit+1)

	out := make([]NotificationItem, 0, limit)
	unread := 0
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, a.values...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var n NotificationItem
			if err := scanNotification(rows, &n); err != nil {
				rows.Close()
				return err
			}
			out = append(out, n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		return tx.QueryRow(ctx,
			`SELECT count(*) FROM notifications n WHERE `+ownNotification+` AND n.read_at IS NULL`).Scan(&unread)
	})
	if err != nil {
		return nil, "", 0, err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next = encodeCursor(last.CreatedAt, last.ID)
	}
	return out, next, unread, nil
}

// MarkNotificationRead é idempotente: marcar de novo preserva o instante da primeira leitura.
func (r *Repository) MarkNotificationRead(ctx context.Context, scope db.Scope, id uuid.UUID) (*NotificationItem, error) {
	var out *NotificationItem
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var n NotificationItem
		err := scanNotification(tx.QueryRow(ctx,
			`WITH marked AS (
			     UPDATE notifications n SET read_at = COALESCE(n.read_at, now())
			     WHERE n.id = $1 AND `+ownNotification+`
			     RETURNING n.*
			 )
			 SELECT `+notificationColumns+` FROM marked n LEFT JOIN clients c ON c.id = n.client_id`, id), &n)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = &n
		return nil
	})
	return out, err
}

// MarkAllNotificationsRead marca todas as não lidas do usuário e devolve quantas foram.
func (r *Repository) MarkAllNotificationsRead(ctx context.Context, scope db.Scope) (int64, error) {
	var updated int64
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE notifications n SET read_at = now() WHERE `+ownNotification+` AND n.read_at IS NULL`)
		if err != nil {
			return err
		}
		updated = tag.RowsAffected()
		return nil
	})
	return updated, err
}

// RegisterNotifications não exige permissão RBAC: todo usuário autenticado lê as próprias notificações.
func (h *Handler) RegisterNotifications(r gin.IRouter) {
	notifications := r.Group("/notifications")
	notifications.GET("", h.listNotifications)
	notifications.POST("/read-all", h.readAllNotifications)
	notifications.POST("/:id/read", h.readNotification)
}

type notificationMeta struct {
	UnreadCount int `json:"unread_count"`
}

type notificationList struct {
	Data []NotificationItem `json:"data"`
	Page *httpx.Page        `json:"page"`
	Meta notificationMeta   `json:"meta"`
}

func (h *Handler) listNotifications(c *gin.Context) {
	_, scope, ok := principalOf(c)
	if !ok {
		return
	}
	limit, cur, ok := paging(c)
	if !ok {
		return
	}
	f := NotificationFilter{Severity: strings.TrimSpace(c.Query("severity"))}
	switch strings.TrimSpace(c.Query("unread")) {
	case "", "false":
	case "true":
		f.UnreadOnly = true
	default:
		httpx.Unprocessable(c, "unread deve ser true ou false", httpx.FieldError{Field: "unread", Code: "invalid_value"})
		return
	}
	if f.Severity != "" && !severities[f.Severity] {
		httpx.Unprocessable(c, "severity deve ser info, warning ou critical",
			httpx.FieldError{Field: "severity", Code: "invalid_value"})
		return
	}
	items, next, unread, err := h.repo.ListNotifications(c.Request.Context(), scope, f, limit, cur)
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, notificationList{
		Data: items,
		Page: page(next != "", next),
		Meta: notificationMeta{UnreadCount: unread},
	})
}

func (h *Handler) readNotification(c *gin.Context) {
	_, scope, ok := principalOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	item, err := h.repo.MarkNotificationRead(c.Request.Context(), scope, id)
	if errors.Is(err, ErrNotFound) {
		httpx.NotFound(c, "Notificação inexistente")
		return
	}
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, item)
}

func (h *Handler) readAllNotifications(c *gin.Context) {
	_, scope, ok := principalOf(c)
	if !ok {
		return
	}
	updated, err := h.repo.MarkAllNotificationsRead(c.Request.Context(), scope)
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"updated": updated})
}
