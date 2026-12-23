package tenancy

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

type Handler struct {
	repo *Repository
}

func NewHandler(repo *Repository) *Handler {
	return &Handler{repo: repo}
}

func (h *Handler) Register(r gin.IRouter) {
	clients := r.Group("/clients")
	clients.GET("", identity.RequirePermission("clients.read"), h.listClients)
	clients.POST("", identity.RequirePermission("clients.write"), h.createClient)
	clients.GET("/:id", identity.RequirePermission("clients.read"), h.getClient)
	clients.PATCH("/:id", identity.RequirePermission("clients.write"), h.updateClient)
	clients.DELETE("/:id", identity.RequirePermission("clients.delete"), h.deleteClient)
	clients.GET("/:id/overview", identity.RequirePermission("clients.read"), h.overview)
	clients.GET("/:id/companies", identity.RequirePermission("companies.read"), h.listClientCompanies)
	clients.POST("/:id/companies", identity.RequirePermission("companies.write"), h.createCompany)

	companies := r.Group("/companies")
	companies.GET("", identity.RequirePermission("companies.read"), h.listCompanies)
	companies.GET("/:id", identity.RequirePermission("companies.read"), h.getCompany)
	companies.PATCH("/:id", identity.RequirePermission("companies.write"), h.updateCompany)
	companies.DELETE("/:id", identity.RequirePermission("companies.write"), h.deleteCompany)
}

// requestContext reúne o que todo handler precisa: escopo da carteira, autor e id do caminho.
type requestContext struct {
	scope db.Scope
	actor Actor
}

func begin(c *gin.Context) (requestContext, bool) {
	principal, ok := identity.CurrentPrincipal(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return requestContext{}, false
	}
	userID := principal.UserID
	return requestContext{
		scope: identity.ScopeOf(principal),
		actor: Actor{
			UserID:    &userID,
			RequestID: httpx.RequestID(c),
			IP:        c.ClientIP(),
			UserAgent: c.Request.UserAgent(),
		},
	}, true
}

func pathID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return uuid.Nil, false
	}
	return id, true
}

func bindJSON(c *gin.Context, target any) bool {
	if err := c.ShouldBindJSON(target); err != nil {
		httpx.BadRequest(c, "Corpo JSON inválido")
		return false
	}
	return true
}

func pageRequest(c *gin.Context) (PageRequest, bool) {
	page := PageRequest{Limit: DefaultPageSize}
	if raw := c.Query("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 {
			httpx.Unprocessable(c, "limit deve ser um inteiro entre 1 e 200",
				httpx.FieldError{Field: "limit", Code: "invalid_value"})
			return page, false
		}
		page.Limit = limit
	}
	cursor, err := DecodeCursor(c.Query("cursor"))
	if err != nil {
		httpx.BadRequest(c, "Cursor de paginação inválido")
		return page, false
	}
	page.After = cursor
	return page, true
}

func statusFilter(c *gin.Context, allowed []string) (string, bool) {
	status := c.Query("status")
	if status != "" && !oneOf(status, allowed) {
		httpx.Unprocessable(c, "status deve ser um de: "+strings.Join(allowed, ", "),
			httpx.FieldError{Field: "status", Code: "invalid_value"})
		return "", false
	}
	return status, true
}

func collection(c *gin.Context, data any, next string) {
	c.JSON(http.StatusOK, httpx.Collection{Data: data, Page: &httpx.Page{NextCursor: next, HasMore: next != ""}})
}

func fail(c *gin.Context, err error) {
	var validation *ValidationError
	var blocked *BlockedError
	switch {
	case errors.As(err, &validation):
		httpx.Unprocessable(c, validation.Error(), validation.Fields...)
	case errors.As(err, &blocked):
		httpx.Conflict(c, blocked.Error())
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, "Cliente inexistente")
	case errors.Is(err, ErrCompanyNotFound):
		httpx.NotFound(c, "Empresa inexistente")
	case errors.Is(err, ErrTaxIDTaken):
		httpx.Conflict(c, "Já existe cadastro ativo com este CNPJ")
	case errors.Is(err, ErrReasonRequired):
		httpx.Unprocessable(c, "Alterar tax_regime exige o campo reason com a justificativa",
			httpx.FieldError{Field: "reason", Code: "required"})
	case errors.Is(err, ErrScopeForbidden):
		httpx.Forbidden(c, "Criar, alterar ou excluir cliente exige acesso irrestrito à carteira de clientes")
	default:
		_ = c.Error(err)
		httpx.Internal(c)
	}
}

func (h *Handler) listClients(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	page, ok := pageRequest(c)
	if !ok {
		return
	}
	status, ok := statusFilter(c, clientStatuses)
	if !ok {
		return
	}
	clients, next, err := h.repo.ListPage(c.Request.Context(), rc.scope,
		ClientFilter{Query: c.Query("q"), Status: status, Page: page})
	if err != nil {
		fail(c, err)
		return
	}
	collection(c, clients, next)
}

func (h *Handler) getClient(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	client, err := h.repo.Get(c.Request.Context(), rc.scope, id)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, client)
}

func (h *Handler) createClient(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	var req struct {
		LegalName string    `json:"legal_name"`
		TradeName *string   `json:"trade_name"`
		TaxID     string    `json:"tax_id"`
		Contacts  []Contact `json:"contacts"`
		Notes     *string   `json:"notes"`
	}
	if !bindJSON(c, &req) {
		return
	}
	v := &ValidationError{}
	input := ClientInput{
		LegalName: strings.TrimSpace(req.LegalName),
		TradeName: trimmedPtr(req.TradeName),
		TaxID:     NormalizeTaxID(req.TaxID),
		Notes:     trimmedPtr(req.Notes),
	}
	validateName("legal_name", input.LegalName, v)
	validateTaxID(input.TaxID, v)
	input.Contacts = normalizeContacts(req.Contacts, v)
	if err := v.orNil(); err != nil {
		fail(c, err)
		return
	}
	client, err := h.repo.CreateClient(c.Request.Context(), rc.scope, input, rc.actor)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, client)
}

func (h *Handler) updateClient(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		LegalName Opt[string]    `json:"legal_name"`
		TradeName Opt[string]    `json:"trade_name"`
		TaxID     Opt[string]    `json:"tax_id"`
		Status    Opt[string]    `json:"status"`
		Contacts  Opt[[]Contact] `json:"contacts"`
		Notes     Opt[string]    `json:"notes"`
	}
	if !bindJSON(c, &req) {
		return
	}
	client, err := h.repo.UpdateClient(c.Request.Context(), rc.scope, id, rc.actor, func(current *Client) error {
		v := &ValidationError{}
		if req.TaxID.Set && (req.TaxID.Null || NormalizeTaxID(req.TaxID.Value) != current.TaxID) {
			v.add("tax_id", "immutable", "tax_id do cliente não pode ser alterado")
		}
		if req.LegalName.Set {
			current.LegalName = strings.TrimSpace(req.LegalName.Value)
			validateName("legal_name", current.LegalName, v)
		}
		if req.TradeName.Set {
			current.TradeName = trimmedPtr(&req.TradeName.Value)
		}
		if req.Status.Set {
			if !oneOf(req.Status.Value, clientStatuses) {
				v.add("status", "invalid_value", "status deve ser um de: "+strings.Join(clientStatuses, ", "))
			}
			current.Status = req.Status.Value
		}
		if req.Contacts.Set {
			current.Contacts = normalizeContacts(req.Contacts.Value, v)
		}
		if req.Notes.Set {
			current.Notes = trimmedPtr(&req.Notes.Value)
		}
		return v.orNil()
	})
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, client)
}

func (h *Handler) deleteClient(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.repo.DeleteClient(c.Request.Context(), rc.scope, id, rc.actor); err != nil {
		fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) overview(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	overview, err := h.repo.Overview(c.Request.Context(), rc.scope, id)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, overview)
}

func (h *Handler) listClientCompanies(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	// Cliente fora do escopo responde 404, em vez de uma lista vazia que confirmaria a existência por omissão.
	if _, err := h.repo.Get(c.Request.Context(), rc.scope, id); err != nil {
		fail(c, err)
		return
	}
	h.respondCompanies(c, rc, &id)
}

func (h *Handler) listCompanies(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	var clientID *uuid.UUID
	if raw := c.Query("client_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			httpx.Unprocessable(c, "client_id inválido", httpx.FieldError{Field: "client_id", Code: "invalid_format"})
			return
		}
		clientID = &id
	}
	h.respondCompanies(c, rc, clientID)
}

func (h *Handler) respondCompanies(c *gin.Context, rc requestContext, clientID *uuid.UUID) {
	page, ok := pageRequest(c)
	if !ok {
		return
	}
	status, ok := statusFilter(c, companyStatuses)
	if !ok {
		return
	}
	companies, next, err := h.repo.ListCompanies(c.Request.Context(), rc.scope,
		CompanyFilter{ClientID: clientID, Query: c.Query("q"), Status: status, Page: page})
	if err != nil {
		fail(c, err)
		return
	}
	collection(c, companies, next)
}

func (h *Handler) getCompany(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	company, err := h.repo.GetCompany(c.Request.Context(), rc.scope, id)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, company)
}

func (h *Handler) createCompany(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	clientID, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		LegalName        string  `json:"legal_name"`
		TradeName        *string `json:"trade_name"`
		TaxID            string  `json:"tax_id"`
		TaxRegime        *string `json:"tax_regime"`
		MainActivityCNAE *string `json:"main_activity_cnae"`
		Address          Address `json:"address"`
		Status           *string `json:"status"`
	}
	if !bindJSON(c, &req) {
		return
	}
	v := &ValidationError{}
	input := CompanyInput{
		LegalName: strings.TrimSpace(req.LegalName),
		TradeName: trimmedPtr(req.TradeName),
		TaxID:     NormalizeTaxID(req.TaxID),
		// O regime nunca é presumido: sem informação explícita, a empresa nasce "undefined".
		TaxRegime: "undefined",
		Status:    "active",
	}
	validateName("legal_name", input.LegalName, v)
	validateTaxID(input.TaxID, v)
	if req.TaxRegime != nil {
		input.TaxRegime = *req.TaxRegime
		if !oneOf(input.TaxRegime, taxRegimes) {
			v.add("tax_regime", "invalid_value", "tax_regime deve ser um de: "+strings.Join(taxRegimes, ", "))
		}
	}
	if req.Status != nil {
		input.Status = *req.Status
		if !oneOf(input.Status, companyStatuses) {
			v.add("status", "invalid_value", "status deve ser um de: "+strings.Join(companyStatuses, ", "))
		}
	}
	if cnae := trimmedPtr(req.MainActivityCNAE); cnae != nil {
		code := normalizeCNAE(*cnae, v)
		input.MainActivityCNAE = &code
	}
	input.Address = normalizeAddress(req.Address, v)
	if err := v.orNil(); err != nil {
		fail(c, err)
		return
	}
	company, err := h.repo.CreateCompany(c.Request.Context(), rc.scope, clientID, input, rc.actor)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, company)
}

func (h *Handler) updateCompany(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		LegalName        Opt[string]  `json:"legal_name"`
		TradeName        Opt[string]  `json:"trade_name"`
		TaxID            Opt[string]  `json:"tax_id"`
		TaxRegime        Opt[string]  `json:"tax_regime"`
		MainActivityCNAE Opt[string]  `json:"main_activity_cnae"`
		Address          Opt[Address] `json:"address"`
		Status           Opt[string]  `json:"status"`
		Reason           string       `json:"reason"`
	}
	if !bindJSON(c, &req) {
		return
	}
	company, err := h.repo.UpdateCompany(c.Request.Context(), rc.scope, id, rc.actor, req.Reason,
		func(current *Company) error {
			v := &ValidationError{}
			if req.LegalName.Set {
				current.LegalName = strings.TrimSpace(req.LegalName.Value)
				validateName("legal_name", current.LegalName, v)
			}
			if req.TradeName.Set {
				current.TradeName = trimmedPtr(&req.TradeName.Value)
			}
			if req.TaxID.Set {
				current.TaxID = NormalizeTaxID(req.TaxID.Value)
				validateTaxID(current.TaxID, v)
			}
			if req.TaxRegime.Set {
				if !oneOf(req.TaxRegime.Value, taxRegimes) {
					v.add("tax_regime", "invalid_value", "tax_regime deve ser um de: "+strings.Join(taxRegimes, ", "))
				}
				current.TaxRegime = req.TaxRegime.Value
			}
			if req.MainActivityCNAE.Set {
				current.MainActivityCNAE = nil
				if cnae := trimmedPtr(&req.MainActivityCNAE.Value); cnae != nil {
					code := normalizeCNAE(*cnae, v)
					current.MainActivityCNAE = &code
				}
			}
			if req.Address.Set {
				current.Address = normalizeAddress(req.Address.Value, v)
			}
			if req.Status.Set {
				if !oneOf(req.Status.Value, companyStatuses) {
					v.add("status", "invalid_value", "status deve ser um de: "+strings.Join(companyStatuses, ", "))
				}
				current.Status = req.Status.Value
			}
			return v.orNil()
		})
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, company)
}

func (h *Handler) deleteCompany(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.repo.DeleteCompany(c.Request.Context(), rc.scope, id, rc.actor); err != nil {
		fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
