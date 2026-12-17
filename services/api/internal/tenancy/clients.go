package tenancy

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

var ErrNotFound = errors.New("cliente não encontrado")

type Client struct {
	ID          uuid.UUID  `json:"id"`
	LegalName   string     `json:"legal_name"`
	TradeName   *string    `json:"trade_name"`
	TaxID       string     `json:"tax_id"`
	Status      string     `json:"status"`
	OnboardedAt *time.Time `json:"onboarded_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type Repository struct {
	database *db.DB
}

func NewRepository(database *db.DB) *Repository {
	return &Repository{database: database}
}

const clientColumns = `id, legal_name, trade_name, tax_id, status, onboarded_at, created_at, updated_at`

func (r *Repository) List(ctx context.Context, scope db.Scope, limit int) ([]Client, error) {
	var out []Client
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT `+clientColumns+` FROM clients WHERE deleted_at IS NULL ORDER BY legal_name LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Client
			if err := rows.Scan(&c.ID, &c.LegalName, &c.TradeName, &c.TaxID, &c.Status,
				&c.OnboardedAt, &c.CreatedAt, &c.UpdatedAt); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

func (r *Repository) Get(ctx context.Context, scope db.Scope, id uuid.UUID) (*Client, error) {
	var client *Client
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var c Client
		err := tx.QueryRow(ctx,
			`SELECT `+clientColumns+` FROM clients WHERE id = $1 AND deleted_at IS NULL`, id).
			Scan(&c.ID, &c.LegalName, &c.TradeName, &c.TaxID, &c.Status, &c.OnboardedAt, &c.CreatedAt, &c.UpdatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		client = &c
		return nil
	})
	return client, err
}

func (r *Repository) Create(ctx context.Context, scope db.Scope, legalName, tradeName, taxID string, createdBy uuid.UUID) (*Client, error) {
	var client *Client
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var c Client
		var trade *string
		if strings.TrimSpace(tradeName) != "" {
			trade = &tradeName
		}
		var creator *uuid.UUID
		if createdBy != uuid.Nil {
			creator = &createdBy
		}
		err := tx.QueryRow(ctx,
			`INSERT INTO clients (legal_name, trade_name, tax_id, status, created_by)
			 VALUES ($1, $2, $3, 'onboarding', $4) RETURNING `+clientColumns,
			legalName, trade, taxID, creator).
			Scan(&c.ID, &c.LegalName, &c.TradeName, &c.TaxID, &c.Status, &c.OnboardedAt, &c.CreatedAt, &c.UpdatedAt)
		if err != nil {
			return err
		}
		client = &c
		actorType := "user"
		if creator == nil {
			actorType = "system"
		}
		_, err = tx.Exec(ctx,
			`INSERT INTO activity_logs (client_id, actor_user_id, actor_type, action, entity_type, entity_id)
			 VALUES ($1, $2, $3, 'clients.created', 'client', $4)`,
			c.ID, creator, actorType, c.ID.String())
		return err
	})
	return client, err
}

type Handler struct {
	repo *Repository
}

func NewHandler(repo *Repository) *Handler {
	return &Handler{repo: repo}
}

func (h *Handler) Register(r gin.IRouter) {
	clients := r.Group("/clients")
	clients.GET("", identity.RequirePermission("clients.read"), h.list)
	clients.POST("", identity.RequirePermission("clients.write"), h.create)
	clients.GET("/:id", identity.RequirePermission("clients.read"), h.get)
}

func (h *Handler) list(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	clients, err := h.repo.List(c.Request.Context(), scope, 200)
	if err != nil {
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: clients})
}

func (h *Handler) get(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return
	}
	client, err := h.repo.Get(c.Request.Context(), scope, id)
	if err != nil {
		httpx.NotFound(c, "Cliente inexistente")
		return
	}
	c.JSON(http.StatusOK, client)
}

func (h *Handler) create(c *gin.Context) {
	principal, ok := identity.CurrentPrincipal(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	var req struct {
		LegalName string `json:"legal_name" binding:"required"`
		TradeName string `json:"trade_name"`
		TaxID     string `json:"tax_id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Unprocessable(c, "legal_name e tax_id são obrigatórios")
		return
	}
	taxID := normalizeTaxID(req.TaxID)
	if len(taxID) != 14 {
		httpx.Unprocessable(c, "CNPJ deve conter 14 dígitos",
			httpx.FieldError{Field: "tax_id", Code: "invalid_length"})
		return
	}
	client, err := h.repo.Create(c.Request.Context(), identity.ScopeOf(principal),
		req.LegalName, req.TradeName, taxID, principal.UserID)
	if err != nil {
		httpx.Conflict(c, "Cliente já cadastrado ou escopo insuficiente")
		return
	}
	c.JSON(http.StatusCreated, client)
}

func normalizeTaxID(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
