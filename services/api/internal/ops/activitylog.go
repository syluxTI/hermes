package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

// Entry é um registro da trilha de auditoria. Before e After aceitam qualquer valor serializável em JSON.
type Entry struct {
	ClientID    *uuid.UUID
	ActorUserID *uuid.UUID
	ActorType   string // user, system, worker, integration ou ai; vazio = user se há ator, senão system
	Action      string
	EntityType  string
	EntityID    string
	Before      any
	After       any
	IP          string
	UserAgent   string
	RequestID   string
}

var actorTypes = map[string]bool{"user": true, "system": true, "worker": true, "integration": true, "ai": true}

// sensitiveFragments: qualquer chave que contenha um destes trechos é removida de before/after.
var sensitiveFragments = []string{"password", "secret", "token", "key", "authorization", "account_number", "mfa",
	"senha", "segredo", "chave", "credencial"}

// LogTx grava um registro em activity_logs dentro da transação do chamador, de modo que a trilha
// só exista se a escrita que ela descreve também existir.
func LogTx(ctx context.Context, tx pgx.Tx, e Entry) error {
	action := strings.TrimSpace(e.Action)
	entityType := strings.TrimSpace(e.EntityType)
	if action == "" {
		return errors.New("trilha de auditoria: action é obrigatória")
	}
	if entityType == "" {
		return errors.New("trilha de auditoria: entity_type é obrigatório")
	}
	actorType := strings.TrimSpace(e.ActorType)
	if actorType == "" {
		actorType = "system"
		if e.ActorUserID != nil {
			actorType = "user"
		}
	}
	if !actorTypes[actorType] {
		return fmt.Errorf("trilha de auditoria: actor_type %q inválido", actorType)
	}
	before, err := sanitizedJSON(e.Before)
	if err != nil {
		return fmt.Errorf("trilha de auditoria: before não serializável: %w", err)
	}
	after, err := sanitizedJSON(e.After)
	if err != nil {
		return fmt.Errorf("trilha de auditoria: after não serializável: %w", err)
	}
	// IP malformado (cabeçalho forjado, por exemplo) não pode impedir a gravação da trilha.
	var ip *string
	if addr, err := netip.ParseAddr(strings.TrimSpace(e.IP)); err == nil {
		value := addr.String()
		ip = &value
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO activity_logs (client_id, actor_user_id, actor_type, action, entity_type, entity_id,
		                            before, after, ip, user_agent, request_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9::inet, $10, $11)`,
		e.ClientID, e.ActorUserID, actorType, action, entityType, nullable(e.EntityID),
		before, after, ip, nullable(e.UserAgent), nullable(e.RequestID))
	if err != nil {
		return fmt.Errorf("gravação da trilha de auditoria falhou: %w", err)
	}
	return nil
}

// RequestEntry devolve um Entry já preenchido com ator, IP, agente e identificador da requisição.
func RequestEntry(c *gin.Context) Entry {
	e := Entry{
		IP:        c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		RequestID: httpx.RequestID(c),
	}
	if principal, ok := identity.CurrentPrincipal(c); ok {
		id := principal.UserID
		e.ActorUserID = &id
		e.ActorType = "user"
	}
	return e
}

func nullable(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}

// sanitizedJSON serializa o valor e remove, em qualquer profundidade, as chaves sensíveis.
// Devolve nil para valor ausente, o que grava NULL.
func sanitizedJSON(value any) (*string, error) {
	if value == nil {
		return nil, nil
	}
	var raw []byte
	switch v := value.(type) {
	case json.RawMessage:
		raw = v
	case []byte:
		raw = v
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		raw = encoded
	}
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	// UseNumber preserva a grafia exata de números; valores financeiros não passam por float.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var tree any
	if err := decoder.Decode(&tree); err != nil {
		return nil, err
	}
	clean, err := json.Marshal(scrub(tree))
	if err != nil {
		return nil, err
	}
	out := string(clean)
	return &out, nil
}

func scrub(node any) any {
	switch v := node.(type) {
	case map[string]any:
		for key, child := range v {
			if isSensitiveKey(key) {
				delete(v, key)
				continue
			}
			v[key] = scrub(child)
		}
		return v
	case []any:
		for i, child := range v {
			v[i] = scrub(child)
		}
		return v
	default:
		return node
	}
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	for _, fragment := range sensitiveFragments {
		if strings.Contains(lower, fragment) {
			return true
		}
	}
	return false
}

// ActivityLog é o registro devolvido pela API. Before e After só vêm no detalhe.
type ActivityLog struct {
	ID          uuid.UUID  `json:"id"`
	ClientID    *uuid.UUID `json:"client_id"`
	ClientName  *string    `json:"client_name"`
	ActorUserID *uuid.UUID `json:"actor_user_id"`
	ActorName   *string    `json:"actor_name"`
	ActorType   string     `json:"actor_type"`
	Action      string     `json:"action"`
	EntityType  string     `json:"entity_type"`
	EntityID    *string    `json:"entity_id"`
	IP          *string    `json:"ip"`
	UserAgent   *string    `json:"user_agent"`
	RequestID   *string    `json:"request_id"`
	OccurredAt  time.Time  `json:"occurred_at"`
	HasDetails  bool       `json:"has_details"`
}

// ActivityLogDetail acrescenta before e after (null quando não há); a listagem não os carrega.
type ActivityLogDetail struct {
	ActivityLog
	Before json.RawMessage `json:"before"`
	After  json.RawMessage `json:"after"`
}

type LogFilter struct {
	EntityType   string
	EntityID     string
	ActorUserID  *uuid.UUID
	ActionPrefix string
	ClientID     *uuid.UUID
	From         *time.Time
	To           *time.Time // exclusivo
}

const logColumns = `l.id, l.client_id, c.legal_name, l.actor_user_id, u.full_name, l.actor_type, l.action,
	l.entity_type, l.entity_id, host(l.ip), l.user_agent, l.request_id, l.occurred_at,
	(l.before IS NOT NULL OR l.after IS NOT NULL)`

const logFrom = ` FROM activity_logs l
	LEFT JOIN users u ON u.id = l.actor_user_id
	LEFT JOIN clients c ON c.id = l.client_id`

// ListLogs devolve a página pedida, em ordem decrescente de (occurred_at, id), e o cursor da seguinte.
func (r *Repository) ListLogs(ctx context.Context, scope db.Scope, f LogFilter, limit int, cur *cursor) ([]ActivityLog, string, error) {
	var a args
	var conds []string
	if f.EntityType != "" {
		conds = append(conds, "l.entity_type = "+a.add(f.EntityType))
	}
	if f.EntityID != "" {
		conds = append(conds, "l.entity_id = "+a.add(f.EntityID))
	}
	if f.ActorUserID != nil {
		conds = append(conds, "l.actor_user_id = "+a.add(*f.ActorUserID))
	}
	if f.ActionPrefix != "" {
		conds = append(conds, "starts_with(l.action, "+a.add(f.ActionPrefix)+")")
	}
	if f.ClientID != nil {
		conds = append(conds, "l.client_id = "+a.add(*f.ClientID))
	}
	if f.From != nil {
		conds = append(conds, "l.occurred_at >= "+a.add(*f.From))
	}
	if f.To != nil {
		conds = append(conds, "l.occurred_at < "+a.add(*f.To))
	}
	if cur != nil {
		conds = append(conds, "(l.occurred_at, l.id) < ("+a.add(cur.At)+", "+a.add(cur.ID)+")")
	}
	query := `SELECT ` + logColumns + logFrom + where(conds) +
		` ORDER BY l.occurred_at DESC, l.id DESC LIMIT ` + a.add(limit+1)

	out := make([]ActivityLog, 0, limit)
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, a.values...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l ActivityLog
			if err := rows.Scan(&l.ID, &l.ClientID, &l.ClientName, &l.ActorUserID, &l.ActorName, &l.ActorType,
				&l.Action, &l.EntityType, &l.EntityID, &l.IP, &l.UserAgent, &l.RequestID, &l.OccurredAt,
				&l.HasDetails); err != nil {
				return err
			}
			out = append(out, l)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next = encodeCursor(last.OccurredAt, last.ID)
	}
	return out, next, nil
}

func (r *Repository) GetLog(ctx context.Context, scope db.Scope, id uuid.UUID) (*ActivityLogDetail, error) {
	var out *ActivityLogDetail
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var l ActivityLogDetail
		var before, after *string
		err := tx.QueryRow(ctx,
			`SELECT `+logColumns+`, l.before::text, l.after::text`+logFrom+` WHERE l.id = $1`, id).
			Scan(&l.ID, &l.ClientID, &l.ClientName, &l.ActorUserID, &l.ActorName, &l.ActorType,
				&l.Action, &l.EntityType, &l.EntityID, &l.IP, &l.UserAgent, &l.RequestID, &l.OccurredAt,
				&l.HasDetails, &before, &after)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		l.Before = rawOrNull(before)
		l.After = rawOrNull(after)
		out = &l
		return nil
	})
	return out, err
}

func rawOrNull(value *string) json.RawMessage {
	if value == nil {
		return json.RawMessage("null")
	}
	return json.RawMessage(*value)
}

func (h *Handler) RegisterActivityLogs(r gin.IRouter) {
	logs := r.Group("/activity-logs", identity.RequirePermission("logs.read"))
	logs.GET("", h.listLogs)
	logs.GET("/:id", h.getLog)
}

func (h *Handler) listLogs(c *gin.Context) {
	_, scope, ok := principalOf(c)
	if !ok {
		return
	}
	limit, cur, ok := paging(c)
	if !ok {
		return
	}
	f := LogFilter{
		EntityType:   strings.TrimSpace(c.Query("entity_type")),
		EntityID:     strings.TrimSpace(c.Query("entity_id")),
		ActionPrefix: strings.TrimSpace(c.Query("action")),
	}
	if f.ActorUserID, ok = queryUUID(c, "actor_user_id"); !ok {
		return
	}
	if f.ClientID, ok = queryUUID(c, "client_id"); !ok {
		return
	}
	if f.From, f.To, ok = dateRange(c); !ok {
		return
	}
	logs, next, err := h.repo.ListLogs(c.Request.Context(), scope, f, limit, cur)
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: logs, Page: page(next != "", next)})
}

func (h *Handler) getLog(c *gin.Context) {
	_, scope, ok := principalOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	entry, err := h.repo.GetLog(c.Request.Context(), scope, id)
	if errors.Is(err, ErrNotFound) {
		httpx.NotFound(c, "Registro de auditoria inexistente")
		return
	}
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, entry)
}
