// Package ops reúne os quatro módulos operacionais do menu: Tarefas, Notificações, Logs e Configurações.
//
// Também exporta o que os demais pacotes usam dentro das próprias transações: LogTx (trilha de
// auditoria), NotifyTx (emissão de notificação) e Settings (leitor tipado de instance_settings).
package ops

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

var (
	// ErrNotFound cobre tanto o recurso inexistente quanto o que a RLS não mostra ao escopo.
	ErrNotFound = errors.New("recurso não encontrado")
	// ErrInvalidTransition indica que o estado atual da tarefa não admite a ação pedida.
	ErrInvalidTransition = errors.New("transição de estado inválida")
	// ErrHumanTask indica que a tarefa tem responsável humano e não pode ser devolvida à fila do worker.
	ErrHumanTask = errors.New("tarefa atribuída a uma pessoa não é reprocessável pelo worker")
)

const (
	defaultLimit = 50
	maxLimit     = 200
)

// Repository concentra o acesso a tasks, notifications e activity_logs, sempre sob o escopo do chamador.
type Repository struct {
	database *db.DB
}

func NewRepository(database *db.DB) *Repository {
	return &Repository{database: database}
}

// Waker desperta o worker de uma fila depois que uma tarefa volta a ficar disponível.
// É satisfeito por (*jobs.Queue).Notify; opcional.
type Waker interface {
	Notify(ctx context.Context, queue string)
}

type Handler struct {
	repo     *Repository
	settings *Settings
	vault    *Vault
	waker    Waker
}

func NewHandler(repo *Repository, settings *Settings) *Handler {
	return &Handler{repo: repo, settings: settings}
}

func (h *Handler) SetVault(v *Vault) {
	h.vault = v
}

// SetWaker liga o despertar da fila usado depois de um retry. Sem ele, o worker pega a tarefa na próxima varredura.
func (h *Handler) SetWaker(w Waker) {
	h.waker = w
}

// Register liga as rotas dos quatro módulos no grupo privado já autenticado.
func (h *Handler) Register(r gin.IRouter) {
	h.RegisterTasks(r)
	h.RegisterNotifications(r)
	h.RegisterActivityLogs(r)
	h.RegisterSettings(r)
	h.RegisterCredentials(r)
}

// cursor é a posição (instante, id) do último item entregue; a ordenação é sempre decrescente.
type cursor struct {
	At time.Time `json:"t"`
	ID uuid.UUID `json:"id"`
}

func encodeCursor(at time.Time, id uuid.UUID) string {
	raw, _ := json.Marshal(cursor{At: at.UTC(), ID: id})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(value string) (*cursor, error) {
	if value == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, err
	}
	var cur cursor
	if err := json.Unmarshal(raw, &cur); err != nil {
		return nil, err
	}
	if cur.At.IsZero() || cur.ID == uuid.Nil {
		return nil, errors.New("cursor incompleto")
	}
	return &cur, nil
}

// paging lê limit e cursor; devolve false depois de já ter respondido o erro.
func paging(c *gin.Context) (int, *cursor, bool) {
	limit := defaultLimit
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			httpx.Unprocessable(c, "limit deve ser um inteiro entre 1 e 200",
				httpx.FieldError{Field: "limit", Code: "invalid_value"})
			return 0, nil, false
		}
		limit = min(n, maxLimit)
	}
	cur, err := decodeCursor(strings.TrimSpace(c.Query("cursor")))
	if err != nil {
		httpx.Unprocessable(c, "cursor inválido", httpx.FieldError{Field: "cursor", Code: "invalid_value"})
		return 0, nil, false
	}
	return limit, cur, true
}

// dateRange lê date_from e date_to. AAAA-MM-DD é data civil no fuso da instância, com date_to
// inclusivo; RFC 3339 é instante exato, com date_to exclusivo. O limite superior devolvido é sempre exclusivo.
func dateRange(c *gin.Context) (from, to *time.Time, ok bool) {
	parse := func(field string, endOfDay bool) (*time.Time, bool) {
		raw := strings.TrimSpace(c.Query(field))
		if raw == "" {
			return nil, true
		}
		if at, err := time.ParseInLocation(time.DateOnly, raw, txfilter.Location()); err == nil {
			if endOfDay {
				at = at.AddDate(0, 0, 1)
			}
			at = at.UTC()
			return &at, true
		}
		at, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			httpx.Unprocessable(c, field+" deve estar em AAAA-MM-DD ou RFC 3339",
				httpx.FieldError{Field: field, Code: "invalid_date"})
			return nil, false
		}
		at = at.UTC()
		return &at, true
	}
	if from, ok = parse("date_from", false); !ok {
		return nil, nil, false
	}
	if to, ok = parse("date_to", true); !ok {
		return nil, nil, false
	}
	if from != nil && to != nil && !from.Before(*to) {
		httpx.Unprocessable(c, "date_to deve ser posterior a date_from",
			httpx.FieldError{Field: "date_to", Code: "before_date_from"})
		return nil, nil, false
	}
	return from, to, true
}

// queryUUID lê um parâmetro UUID opcional; devolve false depois de já ter respondido o erro.
func queryUUID(c *gin.Context, field string) (*uuid.UUID, bool) {
	raw := strings.TrimSpace(c.Query(field))
	if raw == "" {
		return nil, true
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		httpx.Unprocessable(c, field+" deve ser um UUID", httpx.FieldError{Field: field, Code: "invalid_value"})
		return nil, false
	}
	return &id, true
}

func pathID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return uuid.Nil, false
	}
	return id, true
}

func principalOf(c *gin.Context) (*identity.Principal, db.Scope, bool) {
	principal, ok := identity.CurrentPrincipal(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return nil, db.Scope{}, false
	}
	return principal, identity.ScopeOf(principal), true
}

// args acumula os parâmetros posicionais de uma consulta montada por partes.
type args struct {
	values []any
}

func (a *args) add(value any) string {
	a.values = append(a.values, value)
	return "$" + strconv.Itoa(len(a.values))
}

func where(conds []string) string {
	if len(conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(conds, " AND ")
}

func page(hasMore bool, next string) *httpx.Page {
	if !hasMore {
		return &httpx.Page{}
	}
	return &httpx.Page{NextCursor: next, HasMore: true}
}
