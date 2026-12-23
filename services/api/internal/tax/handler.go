package tax

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const maxRequestBody = 256 << 10

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// Register registra as rotas no grupo privado já autenticado.
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("tax.read")
	write := identity.RequirePermission("tax.write")

	tax := r.Group("/tax")
	tax.GET("/profiles", read, h.listProfiles)
	tax.GET("/profiles/current", read, h.currentProfile)
	tax.POST("/profiles", write, h.saveProfile)

	tax.GET("/rules", read, h.listRules)
	tax.POST("/rules", write, h.createRule)
	tax.GET("/rules/:id", read, h.getRule)
	tax.GET("/rules/:id/history", read, h.ruleHistory)
	tax.POST("/rules/:id/versions", write, h.addRuleVersion)
	tax.POST("/rules/:id/verify", write, h.verifyRule)

	tax.GET("/updates", read, h.listUpdates)
	tax.POST("/updates/:id/assess", write, h.assessUpdate)

	tax.GET("/analysis", read, h.listAnalyses)
	tax.POST("/analysis", read, h.runAnalysis)
	tax.GET("/analysis/:id", read, h.getAnalysis)
}

func requestOf(c *gin.Context) (db.Scope, Actor, bool) {
	principal, ok := identity.CurrentPrincipal(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return db.Scope{}, Actor{}, false
	}
	userID := principal.UserID
	return identity.ScopeOf(principal), Actor{UserID: &userID, IP: c.ClientIP(),
		UserAgent: c.Request.UserAgent(), RequestID: httpx.RequestID(c)}, true
}

func pathID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return uuid.Nil, false
	}
	return id, true
}

func decode(c *gin.Context, target any) bool {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBody+1))
	if err != nil || len(raw) > maxRequestBody {
		httpx.BadRequest(c, "Corpo da requisição ilegível ou grande demais")
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		httpx.BadRequest(c, "JSON inválido")
		return false
	}
	return true
}

// fail traduz os erros do domínio; devolve true se respondeu.
func fail(c *gin.Context, err error, notFound string) bool {
	var validation *ValidationError
	switch {
	case err == nil:
		return false
	case errors.As(err, &validation):
		httpx.Unprocessable(c, strings.Join(validation.Messages, "; "), validation.Fields...)
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, notFound)
	case errors.Is(err, ErrInvalidCursor):
		httpx.Unprocessable(c, "Cursor inválido", httpx.FieldError{Field: "cursor", Code: "invalid_cursor"})
	case errors.Is(err, ErrOverlap):
		httpx.Fail(c, http.StatusConflict, "validity_overlap", "Vigência sobreposta",
			"A vigência informada se sobrepõe à de outra versão em vigor. Use a sucessão para encerrar a anterior ou a correção para substituí-la.")
	case errors.Is(err, ErrRuleKeyTaken):
		httpx.Fail(c, http.StatusConflict, "rule_key_taken", "Identificador já cadastrado",
			"Já existe regra com este identificador. Para alterá-la, crie uma nova versão.")
	case errors.Is(err, ErrReplaced):
		httpx.Fail(c, http.StatusConflict, "version_replaced", "Versão substituída",
			"Esta versão já foi substituída por uma correção e não pode mais ser alterada.")
	case errors.Is(err, ErrNotLatest):
		httpx.Fail(c, http.StatusConflict, "not_latest_version", "Versão não é a mais recente",
			"Só a versão mais recente em vigor pode ser sucedida. Para alterar uma versão antiga, use a correção.")
	case errors.Is(err, ErrNoPrevious):
		httpx.Fail(c, http.StatusConflict, "no_previous_version", "Sem versão anterior",
			"Não há versão anterior para suceder. Registre o primeiro perfil com mode create.")
	case errors.Is(err, ErrProfileExists):
		httpx.Fail(c, http.StatusConflict, "profile_exists", "Perfil já existe",
			"A empresa já tem perfil tributário. Use supersede para uma nova vigência ou correct para corrigir uma versão.")
	case errors.Is(err, ErrAlreadyAssessed):
		httpx.Fail(c, http.StatusConflict, "already_assessed", "Avaliação já registrada",
			"Esta alteração já tem avaliação de impacto registrada.")
	default:
		_ = c.Error(err)
		httpx.Internal(c)
	}
	return true
}

func paging(c *gin.Context, fields *[]httpx.FieldError) PageRequest {
	page := PageRequest{Cursor: strings.TrimSpace(c.Query("cursor"))}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			*fields = append(*fields, httpx.FieldError{Field: "limit", Code: "invalid_value"})
		} else {
			page.Limit = n
		}
	}
	return page
}

func queryUUID(c *gin.Context, name string, fields *[]httpx.FieldError) *uuid.UUID {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		*fields = append(*fields, httpx.FieldError{Field: name, Code: "invalid_uuid"})
		return nil
	}
	return &id
}

func queryDate(c *gin.Context, name string, fields *[]httpx.FieldError) string {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return ""
	}
	t, ok := parseDate(raw)
	if !ok {
		*fields = append(*fields, httpx.FieldError{Field: name, Code: "invalid_date"})
		return ""
	}
	return t.Format(time.DateOnly)
}

func queryBool(c *gin.Context, name string, fields *[]httpx.FieldError) *bool {
	switch strings.TrimSpace(c.Query(name)) {
	case "":
		return nil
	case "true":
		value := true
		return &value
	case "false":
		value := false
		return &value
	}
	*fields = append(*fields, httpx.FieldError{Field: name, Code: "invalid_value"})
	return nil
}

func queryEnum(c *gin.Context, name string, accepted []string, fields *[]httpx.FieldError) string {
	value := strings.TrimSpace(c.Query(name))
	if value != "" && !contains(accepted, value) {
		*fields = append(*fields, httpx.FieldError{Field: name, Code: "invalid_value"})
		return ""
	}
	return value
}

func rejectQuery(c *gin.Context, fields []httpx.FieldError) bool {
	if len(fields) == 0 {
		return false
	}
	httpx.Unprocessable(c, "Parâmetros de consulta inválidos", fields...)
	return true
}

func requiredCompany(c *gin.Context, fields *[]httpx.FieldError) uuid.UUID {
	id := queryUUID(c, "company_id", fields)
	if id == nil {
		if strings.TrimSpace(c.Query("company_id")) == "" {
			*fields = append(*fields, httpx.FieldError{Field: "company_id", Code: "required"})
		}
		return uuid.Nil
	}
	return *id
}

func (h *Handler) listProfiles(c *gin.Context) {
	scope, _, ok := requestOf(c)
	if !ok {
		return
	}
	var fields []httpx.FieldError
	companyID := requiredCompany(c, &fields)
	if rejectQuery(c, fields) {
		return
	}
	profiles, err := h.service.ListProfiles(c.Request.Context(), scope, companyID)
	if fail(c, err, "Empresa inexistente") {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: profiles})
}

func (h *Handler) currentProfile(c *gin.Context) {
	scope, _, ok := requestOf(c)
	if !ok {
		return
	}
	var fields []httpx.FieldError
	companyID := requiredCompany(c, &fields)
	on := queryDate(c, "on", &fields)
	if rejectQuery(c, fields) {
		return
	}
	current, err := h.service.CurrentProfile(c.Request.Context(), scope, companyID, on)
	if fail(c, err, "Empresa inexistente") {
		return
	}
	c.JSON(http.StatusOK, current)
}

type profileBody struct {
	Mode                  string   `json:"mode"`
	CompanyID             string   `json:"company_id"`
	TargetID              *string  `json:"target_id"`
	Regime                string   `json:"regime"`
	EffectiveFrom         string   `json:"effective_from"`
	EffectiveTo           *string  `json:"effective_to"`
	MainCNAE              *string  `json:"main_cnae"`
	SecondaryCNAEs        []string `json:"secondary_cnaes"`
	StateRegistration     *string  `json:"state_registration"`
	MunicipalRegistration *string  `json:"municipal_registration"`
	ICMSState             *string  `json:"icms_state"`
	ISSMunicipality       *string  `json:"iss_municipality"`
	Classifications       []string `json:"classifications"`
	WithholdingNotes      *string  `json:"withholding_notes"`
	DeclaredByName        *string  `json:"declared_by_name"`
	Reason                string   `json:"reason"`
	SourceDocumentID      *string  `json:"source_document_id"`
}

// optionalUUID lê um UUID opcional do corpo; vazio conta como ausente.
func optionalUUID(raw *string, field string, fields *[]httpx.FieldError) *uuid.UUID {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	id, err := uuid.Parse(strings.TrimSpace(*raw))
	if err != nil {
		*fields = append(*fields, httpx.FieldError{Field: field, Code: "invalid_uuid"})
		return nil
	}
	return &id
}

func (h *Handler) saveProfile(c *gin.Context) {
	scope, actor, ok := requestOf(c)
	if !ok {
		return
	}
	var body profileBody
	if !decode(c, &body) {
		return
	}
	var fields []httpx.FieldError
	in := ProfileInput{Mode: body.Mode, Regime: body.Regime, EffectiveFrom: body.EffectiveFrom, EffectiveTo: body.EffectiveTo,
		MainCNAE: body.MainCNAE, SecondaryCNAEs: body.SecondaryCNAEs, StateRegistration: body.StateRegistration,
		MunicipalRegistration: body.MunicipalRegistration, ICMSState: body.ICMSState, ISSMunicipality: body.ISSMunicipality,
		Classifications: body.Classifications, WithholdingNotes: body.WithholdingNotes, DeclaredByName: body.DeclaredByName,
		Reason: body.Reason}
	if id := optionalUUID(&body.CompanyID, "company_id", &fields); id != nil {
		in.CompanyID = *id
	}
	in.TargetID = optionalUUID(body.TargetID, "target_id", &fields)
	in.SourceDocumentID = optionalUUID(body.SourceDocumentID, "source_document_id", &fields)
	if len(fields) > 0 {
		httpx.Unprocessable(c, "Identificadores inválidos", fields...)
		return
	}
	profile, err := h.service.SaveProfile(c.Request.Context(), scope, in, actor)
	if fail(c, err, "Empresa ou versão de perfil inexistente") {
		return
	}
	c.JSON(http.StatusCreated, profile)
}

func (h *Handler) listRules(c *gin.Context) {
	scope, _, ok := requestOf(c)
	if !ok {
		return
	}
	var fields []httpx.FieldError
	filter := RuleFilter{
		TaxType:   queryEnum(c, "tax_type", TaxTypes, &fields),
		Scope:     queryEnum(c, "scope", Scopes, &fields),
		ScopeCode: strings.ToUpper(strings.TrimSpace(c.Query("scope_code"))),
		ValidOn:   queryDate(c, "valid_on", &fields),
		Query:     c.Query("q"),
		Status:    queryEnum(c, "status", []string{"unverified", "verified", "superseded", "disputed"}, &fields),
		Page:      paging(c, &fields),
	}
	if include := queryBool(c, "include_replaced", &fields); include != nil {
		filter.IncludeReplaced = *include
	}
	if rejectQuery(c, fields) {
		return
	}
	rules, next, err := h.service.ListRules(c.Request.Context(), scope, filter)
	if fail(c, err, "") {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: rules, Page: pageOf(next)})
}

type ruleBody struct {
	RuleKey          string          `json:"rule_key"`
	Title            string          `json:"title"`
	LegalCitation    string          `json:"legal_citation"`
	Summary          string          `json:"summary"`
	Scope            string          `json:"scope"`
	ScopeCode        *string         `json:"scope_code"`
	TaxType          string          `json:"tax_type"`
	Source           string          `json:"source"`
	OfficialURL      string          `json:"official_url"`
	PublishedAt      string          `json:"published_at"`
	ValidFrom        string          `json:"valid_from"`
	ValidTo          *string         `json:"valid_to"`
	Rate             *string         `json:"rate"`
	CalculationBase  string          `json:"calculation_base"`
	AppliesToRegimes []string        `json:"applies_to_regimes"`
	Retroactive      bool            `json:"retroactive"`
	RetroactiveBasis *string         `json:"retroactive_basis"`
	RulePayload      json.RawMessage `json:"rule_payload"`
	Mode             string          `json:"mode"`
	ChangeReason     string          `json:"change_reason"`
}

func (b ruleBody) input() RuleInput {
	return RuleInput{RuleKey: b.RuleKey, Title: b.Title, LegalCitation: b.LegalCitation, Summary: b.Summary,
		Scope: strings.TrimSpace(b.Scope), ScopeCode: b.ScopeCode, TaxType: strings.TrimSpace(b.TaxType),
		Source: strings.TrimSpace(b.Source), OfficialURL: b.OfficialURL, PublishedAt: b.PublishedAt,
		ValidFrom: b.ValidFrom, ValidTo: b.ValidTo, Rate: b.Rate, CalculationBase: strings.TrimSpace(b.CalculationBase),
		AppliesToRegimes: b.AppliesToRegimes, Retroactive: b.Retroactive, RetroactiveBasis: b.RetroactiveBasis,
		RulePayload: b.RulePayload, Mode: b.Mode, ChangeReason: b.ChangeReason}
}

func (h *Handler) createRule(c *gin.Context) {
	_, actor, ok := requestOf(c)
	if !ok {
		return
	}
	var body ruleBody
	if !decode(c, &body) {
		return
	}
	rule, err := h.service.CreateRule(c.Request.Context(), body.input(), actor)
	if fail(c, err, "") {
		return
	}
	c.JSON(http.StatusCreated, rule)
}

func (h *Handler) getRule(c *gin.Context) {
	scope, _, ok := requestOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	rule, err := h.service.GetRule(c.Request.Context(), scope, id)
	if fail(c, err, "Regra tributária inexistente") {
		return
	}
	c.JSON(http.StatusOK, rule)
}

func (h *Handler) ruleHistory(c *gin.Context) {
	scope, _, ok := requestOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	history, err := h.service.RuleHistory(c.Request.Context(), scope, id)
	if fail(c, err, "Regra tributária inexistente") {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: history})
}

func (h *Handler) addRuleVersion(c *gin.Context) {
	_, actor, ok := requestOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var body ruleBody
	if !decode(c, &body) {
		return
	}
	rule, err := h.service.AddRuleVersion(c.Request.Context(), id, body.input(), actor)
	if fail(c, err, "Regra tributária inexistente") {
		return
	}
	c.JSON(http.StatusCreated, rule)
}

func (h *Handler) verifyRule(c *gin.Context) {
	_, actor, ok := requestOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var body struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if !decode(c, &body) {
		return
	}
	rule, err := h.service.VerifyRule(c.Request.Context(), id, body.Status, body.Note, actor)
	if fail(c, err, "Regra tributária inexistente") {
		return
	}
	c.JSON(http.StatusOK, rule)
}

func (h *Handler) listUpdates(c *gin.Context) {
	scope, _, ok := requestOf(c)
	if !ok {
		return
	}
	var fields []httpx.FieldError
	filter := UpdateFilter{RuleID: queryUUID(c, "rule_id", &fields), Page: paging(c, &fields)}
	if pending := queryBool(c, "pending", &fields); pending != nil {
		filter.Pending = *pending
	}
	if rejectQuery(c, fields) {
		return
	}
	updates, next, err := h.service.ListUpdates(c.Request.Context(), scope, filter)
	if fail(c, err, "") {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: updates, Page: pageOf(next)})
}

func (h *Handler) assessUpdate(c *gin.Context) {
	scope, actor, ok := requestOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var body struct {
		ImpactAssessment string `json:"impact_assessment"`
	}
	if !decode(c, &body) {
		return
	}
	update, err := h.service.AssessUpdate(c.Request.Context(), scope, id, body.ImpactAssessment, actor)
	if fail(c, err, "Alteração legislativa inexistente") {
		return
	}
	c.JSON(http.StatusOK, update)
}

// analysisList acrescenta a ressalva à coleção: nenhuma resposta de análise sai sem ela.
type analysisList struct {
	Data       []Analysis  `json:"data"`
	Page       *httpx.Page `json:"page"`
	Disclaimer string      `json:"disclaimer"`
}

func (h *Handler) listAnalyses(c *gin.Context) {
	scope, _, ok := requestOf(c)
	if !ok {
		return
	}
	var fields []httpx.FieldError
	filter := AnalysisFilter{CompanyID: queryUUID(c, "company_id", &fields), ClientID: queryUUID(c, "client_id", &fields),
		Stale: queryBool(c, "stale", &fields), Page: paging(c, &fields)}
	if rejectQuery(c, fields) {
		return
	}
	analyses, next, err := h.service.ListAnalyses(c.Request.Context(), scope, filter)
	if fail(c, err, "") {
		return
	}
	c.JSON(http.StatusOK, analysisList{Data: analyses, Page: pageOf(next), Disclaimer: Disclaimer})
}

func (h *Handler) runAnalysis(c *gin.Context) {
	scope, actor, ok := requestOf(c)
	if !ok {
		return
	}
	var body struct {
		CompanyID   string `json:"company_id"`
		PeriodStart string `json:"period_start"`
		PeriodEnd   string `json:"period_end"`
	}
	if !decode(c, &body) {
		return
	}
	in := AnalysisInput{PeriodStart: body.PeriodStart, PeriodEnd: body.PeriodEnd}
	if strings.TrimSpace(body.CompanyID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(body.CompanyID))
		if err != nil {
			httpx.Unprocessable(c, "company_id deve ser um UUID", httpx.FieldError{Field: "company_id", Code: "invalid_uuid"})
			return
		}
		in.CompanyID = id
	}
	analysis, err := h.service.RunAnalysis(c.Request.Context(), scope, in, actor)
	if fail(c, err, "Empresa inexistente") {
		return
	}
	c.JSON(http.StatusCreated, analysis)
}

func (h *Handler) getAnalysis(c *gin.Context) {
	scope, _, ok := requestOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	analysis, err := h.service.GetAnalysis(c.Request.Context(), scope, id)
	if fail(c, err, "Análise tributária inexistente") {
		return
	}
	c.JSON(http.StatusOK, analysis)
}
