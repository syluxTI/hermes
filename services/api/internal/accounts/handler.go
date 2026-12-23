package accounts

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/text/currency"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const maskRune = "*"

var (
	// NUMERIC(20,6): até 14 dígitos inteiros e 6 decimais. Notação científica não é aceita.
	balancePattern       = regexp.MustCompile(`^-?\d{1,14}(\.\d{1,6})?$`)
	accountNumberPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z .\-/]{0,33}$`)
	shortCodePattern     = regexp.MustCompile(`^[0-9A-Za-z .\-/]{1,20}$`)
)

type Handler struct {
	repo   *Repository
	cipher *crypto.Cipher
}

func NewHandler(repo *Repository, cipher *crypto.Cipher) *Handler {
	return &Handler{repo: repo, cipher: cipher}
}

func (h *Handler) Register(r gin.IRouter) {
	group := r.Group("/financial-accounts")
	group.GET("", identity.RequirePermission("accounts.read"), h.list)
	group.POST("", identity.RequirePermission("accounts.write"), h.create)
	group.GET("/:id", identity.RequirePermission("accounts.read"), h.get)
	group.PATCH("/:id", identity.RequirePermission("accounts.write"), h.update)
	group.DELETE("/:id", identity.RequirePermission("accounts.write"), h.remove)
}

// MaskAccountNumber deixa visíveis no máximo os 4 últimos caracteres e nunca mais que metade dos
// dígitos (letras de dígito verificador contam como dígito). Com 4 dígitos ou menos, nada fica
// visível: em número curto, os últimos caracteres já seriam quase o número inteiro.
func MaskAccountNumber(number string) string {
	runes := []rune(number)
	digits := 0
	for _, r := range runes {
		if unicode.IsDigit(r) || unicode.IsLetter(r) {
			digits++
		}
	}
	if digits <= 4 {
		return strings.Repeat(maskRune, len(runes))
	}
	allowed := min(4, digits/2)
	visible, shown := 0, 0
	for i := len(runes) - 1; i >= 0 && visible < 4; i-- {
		if unicode.IsDigit(runes[i]) || unicode.IsLetter(runes[i]) {
			if shown == allowed {
				break
			}
			shown++
		}
		visible++
	}
	return strings.Repeat(maskRune, len(runes)-visible) + string(runes[len(runes)-visible:])
}

func (h *Handler) seal(number string) (SealedNumber, error) {
	encrypted, err := h.cipher.Seal([]byte(number))
	if err != nil {
		return SealedNumber{}, err
	}
	return SealedNumber{Encrypted: encrypted, Masked: MaskAccountNumber(number)}, nil
}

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

// bindJSON nunca devolve o erro de decodificação: ele pode citar trechos do corpo, que carrega o número da conta.
func bindJSON(c *gin.Context, target any) bool {
	if err := c.ShouldBindJSON(target); err != nil {
		httpx.BadRequest(c, "Corpo JSON inválido: confira os tipos dos campos (valores monetários trafegam como string decimal)")
		return false
	}
	return true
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
		httpx.NotFound(c, "Conta financeira inexistente")
	default:
		_ = c.Error(err)
		httpx.Internal(c)
	}
}

func queryUUID(c *gin.Context, name string) (*uuid.UUID, bool) {
	raw := c.Query(name)
	if raw == "" {
		return nil, true
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		httpx.Unprocessable(c, name+" inválido", httpx.FieldError{Field: name, Code: "invalid_format"})
		return nil, false
	}
	return &id, true
}

func queryEnum(c *gin.Context, name string, allowed []string) (string, bool) {
	value := c.Query(name)
	if value != "" && !oneOf(value, allowed) {
		httpx.Unprocessable(c, name+" deve ser um de: "+strings.Join(allowed, ", "),
			httpx.FieldError{Field: name, Code: "invalid_value"})
		return "", false
	}
	return value, true
}

func (h *Handler) list(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	filter := Filter{Query: c.Query("q"), Page: PageRequest{Limit: DefaultPageSize}}
	if raw := c.Query("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 {
			httpx.Unprocessable(c, "limit deve ser um inteiro entre 1 e 200",
				httpx.FieldError{Field: "limit", Code: "invalid_value"})
			return
		}
		filter.Page.Limit = limit
	}
	cursor, err := DecodeCursor(c.Query("cursor"))
	if err != nil {
		httpx.BadRequest(c, "Cursor de paginação inválido")
		return
	}
	filter.Page.After = cursor
	if filter.ClientID, ok = queryUUID(c, "client_id"); !ok {
		return
	}
	if filter.CompanyID, ok = queryUUID(c, "company_id"); !ok {
		return
	}
	if filter.Kind, ok = queryEnum(c, "kind", Kinds); !ok {
		return
	}
	if filter.Status, ok = queryEnum(c, "status", Statuses); !ok {
		return
	}
	accounts, next, err := h.repo.List(c.Request.Context(), rc.scope, filter)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: accounts, Page: &httpx.Page{NextCursor: next, HasMore: next != ""}})
}

func (h *Handler) get(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	account, err := h.repo.Get(c.Request.Context(), rc.scope, id)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, account)
}

func validateText(field, value string, max int, v *ValidationError) {
	switch {
	case value == "":
		v.add(field, "required", field+" é obrigatório")
	case utf8.RuneCountInString(value) > max:
		v.add(field, "too_long", field+" excede "+strconv.Itoa(max)+" caracteres")
	}
}

func validateShortCode(field string, value *string, v *ValidationError) {
	if value != nil && !shortCodePattern.MatchString(*value) {
		v.add(field, "invalid_format", field+" aceita até 20 caracteres entre letras, dígitos, espaço, ponto, hífen e barra")
	}
}

func validateKind(value string, v *ValidationError) {
	if !oneOf(value, Kinds) {
		v.add("kind", "invalid_value", "kind deve ser um de: "+strings.Join(Kinds, ", "))
	}
}

func validateStatus(value string, v *ValidationError) {
	if !oneOf(value, Statuses) {
		v.add("status", "invalid_value", "status deve ser um de: "+strings.Join(Statuses, ", "))
	}
}

func normalizeCurrency(value string, v *ValidationError) string {
	code := strings.ToUpper(strings.TrimSpace(value))
	if _, err := currency.ParseISO(code); err != nil || len(code) != 3 {
		v.add("currency", "invalid_value", "currency deve ser um código ISO 4217 de três letras")
	}
	return code
}

// validateBalance exige saldo inicial e data juntos: um saldo sem data não tem ponto de partida,
// e uma data sem saldo não informa nada.
func validateBalance(balance, date *string, v *ValidationError) {
	if balance != nil && !balancePattern.MatchString(*balance) {
		v.add("opening_balance", "invalid_format",
			"opening_balance deve ser string decimal com ponto, até 14 dígitos inteiros e 6 decimais")
	}
	if date != nil {
		if _, err := time.Parse("2006-01-02", *date); err != nil {
			v.add("opening_balance_date", "invalid_format", "opening_balance_date deve estar no formato AAAA-MM-DD")
		}
	}
	switch {
	case balance != nil && date == nil:
		v.add("opening_balance_date", "required", "opening_balance exige opening_balance_date")
	case balance == nil && date != nil:
		v.add("opening_balance", "required", "opening_balance_date exige opening_balance")
	}
}

// validNumber não inclui o valor recebido na mensagem de erro.
func validNumber(number string, v *ValidationError) bool {
	if !accountNumberPattern.MatchString(number) {
		v.add("account_number", "invalid_format",
			"account_number aceita até 34 caracteres entre letras, dígitos, espaço, ponto, hífen e barra")
		return false
	}
	return true
}

func (h *Handler) create(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	var req struct {
		CompanyID          string  `json:"company_id"`
		Kind               string  `json:"kind"`
		DisplayName        string  `json:"display_name"`
		InstitutionName    string  `json:"institution_name"`
		InstitutionCode    *string `json:"institution_code"`
		Branch             *string `json:"branch"`
		AccountNumber      *string `json:"account_number"`
		Currency           *string `json:"currency"`
		OpeningBalance     *string `json:"opening_balance"`
		OpeningBalanceDate *string `json:"opening_balance_date"`
		Status             *string `json:"status"`
	}
	if !bindJSON(c, &req) {
		return
	}
	v := &ValidationError{}
	input := Account{
		Kind:               req.Kind,
		DisplayName:        strings.TrimSpace(req.DisplayName),
		InstitutionName:    strings.TrimSpace(req.InstitutionName),
		InstitutionCode:    trimmedPtr(req.InstitutionCode),
		Branch:             trimmedPtr(req.Branch),
		Currency:           "BRL",
		OpeningBalance:     trimmedPtr(req.OpeningBalance),
		OpeningBalanceDate: trimmedPtr(req.OpeningBalanceDate),
		Status:             "active",
	}
	companyID, err := uuid.Parse(req.CompanyID)
	switch {
	case req.CompanyID == "":
		v.add("company_id", "required", "company_id é obrigatório")
	case err != nil:
		v.add("company_id", "invalid_format", "company_id inválido")
	}
	input.CompanyID = companyID
	validateKind(input.Kind, v)
	validateText("display_name", input.DisplayName, 200, v)
	validateText("institution_name", input.InstitutionName, 200, v)
	validateShortCode("institution_code", input.InstitutionCode, v)
	validateShortCode("branch", input.Branch, v)
	if req.Currency != nil {
		input.Currency = normalizeCurrency(*req.Currency, v)
	}
	if req.Status != nil {
		input.Status = *req.Status
		validateStatus(input.Status, v)
	}
	validateBalance(input.OpeningBalance, input.OpeningBalanceDate, v)
	var number *SealedNumber
	if plain := trimmedPtr(req.AccountNumber); plain != nil && validNumber(*plain, v) {
		sealed, err := h.seal(*plain)
		if err != nil {
			_ = c.Error(err)
			httpx.Internal(c)
			return
		}
		number = &sealed
	}
	if err := v.orNil(); err != nil {
		fail(c, err)
		return
	}
	account, err := h.repo.Create(c.Request.Context(), rc.scope, input, number, rc.actor)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, account)
}

func (h *Handler) update(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		CompanyID          Opt[string] `json:"company_id"`
		Kind               Opt[string] `json:"kind"`
		DisplayName        Opt[string] `json:"display_name"`
		InstitutionName    Opt[string] `json:"institution_name"`
		InstitutionCode    Opt[string] `json:"institution_code"`
		Branch             Opt[string] `json:"branch"`
		AccountNumber      Opt[string] `json:"account_number"`
		Currency           Opt[string] `json:"currency"`
		OpeningBalance     Opt[string] `json:"opening_balance"`
		OpeningBalanceDate Opt[string] `json:"opening_balance_date"`
		Status             Opt[string] `json:"status"`
	}
	if !bindJSON(c, &req) {
		return
	}
	v := &ValidationError{}
	var number *NumberChange
	if req.AccountNumber.Set {
		plain := strings.TrimSpace(req.AccountNumber.Value)
		switch {
		case plain == "":
			number = &NumberChange{Clear: true}
		case validNumber(plain, v):
			sealed, err := h.seal(plain)
			if err != nil {
				_ = c.Error(err)
				httpx.Internal(c)
				return
			}
			number = &NumberChange{Sealed: sealed}
		}
	}
	account, err := h.repo.Update(c.Request.Context(), rc.scope, id, rc.actor, number, func(current *Account) error {
		if req.CompanyID.Set {
			companyID, err := uuid.Parse(req.CompanyID.Value)
			if err != nil {
				v.add("company_id", "invalid_format", "company_id inválido")
			} else {
				current.CompanyID = companyID
			}
		}
		if req.Kind.Set {
			current.Kind = req.Kind.Value
			validateKind(current.Kind, v)
		}
		if req.DisplayName.Set {
			current.DisplayName = strings.TrimSpace(req.DisplayName.Value)
			validateText("display_name", current.DisplayName, 200, v)
		}
		if req.InstitutionName.Set {
			current.InstitutionName = strings.TrimSpace(req.InstitutionName.Value)
			validateText("institution_name", current.InstitutionName, 200, v)
		}
		if req.InstitutionCode.Set {
			current.InstitutionCode = trimmedPtr(&req.InstitutionCode.Value)
			validateShortCode("institution_code", current.InstitutionCode, v)
		}
		if req.Branch.Set {
			current.Branch = trimmedPtr(&req.Branch.Value)
			validateShortCode("branch", current.Branch, v)
		}
		if req.Currency.Set {
			current.Currency = normalizeCurrency(req.Currency.Value, v)
		}
		if req.Status.Set {
			current.Status = req.Status.Value
			validateStatus(current.Status, v)
		}
		if req.OpeningBalance.Set {
			current.OpeningBalance = trimmedPtr(&req.OpeningBalance.Value)
		}
		if req.OpeningBalanceDate.Set {
			current.OpeningBalanceDate = trimmedPtr(&req.OpeningBalanceDate.Value)
		}
		validateBalance(current.OpeningBalance, current.OpeningBalanceDate, v)
		return v.orNil()
	})
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, account)
}

func (h *Handler) remove(c *gin.Context) {
	rc, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.repo.Delete(c.Request.Context(), rc.scope, id, rc.actor); err != nil {
		fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
