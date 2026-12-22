// Package contracts guarda contratos, aditivos e cláusulas versionadas, e responde de forma
// determinística qual cláusula valia em uma data — a fonte do "valor esperado" da auditoria (BR-040, BR-073).
//
// Cada linha de contract_clauses é uma versão imutável. Sucessão no tempo (aditivo) encerra a vigência
// da versão anterior e cria outra; correção marca a anterior como substituída e cria outra. Quem usa uma
// versão como fundamento registra o uso (RegisterClauseUseTx) e é sinalizado quando ela muda (BR-075).
package contracts

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"golang.org/x/text/unicode/norm"

	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

var (
	ErrNotFound       = errors.New("contrato não encontrado")
	ErrClauseNotFound = errors.New("cláusula não encontrada")
	ErrUsageNotFound  = errors.New("uso de cláusula não encontrado")
	ErrInvalidCursor  = errors.New("cursor de paginação inválido")
	// ErrOverlap indica que já existe versão em vigor para o mesmo contrato, tipo e critério no período.
	ErrOverlap = errors.New("já existe cláusula em vigor para o mesmo critério no período")
	// ErrNotApplicable indica que a unidade da cláusula não permite calcular um valor a partir de uma base.
	ErrNotApplicable = errors.New("a unidade da cláusula não permite cálculo direto sobre uma base")
	// ErrInvalidQuery indica consulta de cláusula sem contraparte, tipo ou data.
	ErrInvalidQuery = errors.New("consulta de cláusula incompleta")
)

// ConflictError é o conflito de estado devolvido como 409, com a explicação para o operador.
type ConflictError struct{ Message string }

func (e *ConflictError) Error() string { return e.Message }

func conflict(message string) error { return &ConflictError{Message: message} }

// ValidationError carrega o que o handler devolve como 422.
type ValidationError struct {
	Messages []string
	Fields   []httpx.FieldError
}

func (e *ValidationError) Error() string { return strings.Join(e.Messages, "; ") }

func (e *ValidationError) add(field, code, message string) {
	e.Messages = append(e.Messages, message)
	e.Fields = append(e.Fields, httpx.FieldError{Field: field, Code: code})
}

func (e *ValidationError) orNil() error {
	if len(e.Fields) == 0 {
		return nil
	}
	return e
}

func invalid(field, code, message string) error {
	e := &ValidationError{}
	e.add(field, code, message)
	return e
}

var (
	CounterpartyKinds = []string{"bank", "acquirer", "gateway", "supplier", "other"}
	ContractStatuses  = []string{"active", "suspended", "terminated", "expired"}
	// editableStatuses: o encerramento tem rota própria, com data e motivo.
	editableStatuses = []string{"active", "suspended", "expired"}
	ClauseTypes      = []string{"fee_rate", "fixed_fee", "penalty", "interest", "settlement_deadline",
		"adjustment", "cancellation", "termination", "anticipation_rate", "minimum_charge", "obligation", "other"}
	Units = []string{"percent", "percent_per_day", "percent_per_month", "percent_per_year",
		"currency", "currency_per_month", "days", "business_days", "months", "text"}
)

// Resultados possíveis de ClauseAt.
const (
	OutcomeFound              = "found"
	OutcomeNoContract         = "no_contract"
	OutcomeContractNotInForce = "contract_not_in_force"
	OutcomeNoClause           = "no_clause"
	OutcomeAmbiguous          = "ambiguous"
	// OutcomeNotValidated: há cláusula vigente, mas sem validação humana, e a consulta exigia validação (BR-046).
	OutcomeNotValidated = "clause_not_validated"
)

func oneOf(value string, allowed []string) bool {
	for _, item := range allowed {
		if item == value {
			return true
		}
	}
	return false
}

// Actor identifica quem originou a escrita, para a trilha de auditoria.
type Actor struct {
	UserID    *uuid.UUID
	RequestID string
	IP        string
	UserAgent string
}

type UserRef struct {
	ID       uuid.UUID `json:"id"`
	FullName string    `json:"full_name"`
}

type DocumentRef struct {
	ID             uuid.UUID  `json:"id"`
	Title          string     `json:"title"`
	DocType        string     `json:"doc_type"`
	CurrentVersion int        `json:"current_version"`
	PurgedAt       *time.Time `json:"purged_at"`
}

type AccountRef struct {
	ID          uuid.UUID `json:"id"`
	DisplayName string    `json:"display_name"`
}

// Contract é o contrato devolvido pela API. Datas civis trafegam como AAAA-MM-DD.
type Contract struct {
	ID                    uuid.UUID    `json:"id"`
	ClientID              uuid.UUID    `json:"client_id"`
	ClientName            *string      `json:"client_name"`
	CompanyID             uuid.UUID    `json:"company_id"`
	CompanyName           *string      `json:"company_name"`
	Title                 string       `json:"title"`
	CounterpartyName      string       `json:"counterparty_name"`
	CounterpartyTaxID     *string      `json:"counterparty_tax_id"`
	CounterpartyKind      string       `json:"counterparty_kind"`
	ContractType          *string      `json:"contract_type"`
	FinancialAccountID    *uuid.UUID   `json:"financial_account_id"`
	FinancialAccount      *AccountRef  `json:"financial_account"`
	DocumentID            *uuid.UUID   `json:"document_id"`
	Document              *DocumentRef `json:"document"`
	SignedAt              *string      `json:"signed_at"`
	EffectiveFrom         string       `json:"effective_from"`
	EffectiveTo           *string      `json:"effective_to"`
	RenewalRule           *string      `json:"renewal_rule"`
	TerminationRule       *string      `json:"termination_rule"`
	Status                string       `json:"status"`
	TerminatedAt          *string      `json:"terminated_at"`
	TerminationReason     *string      `json:"termination_reason"`
	TerminationDocumentID *uuid.UUID   `json:"termination_document_id"`
	TerminationDocument   *DocumentRef `json:"termination_document"`
	Notes                 *string      `json:"notes"`
	ClauseCount           int          `json:"clause_count"`
	PendingClauseCount    int          `json:"pending_clause_count"`
	StaleDependentCount   int          `json:"stale_dependent_count"`
	CreatedBy             *UserRef     `json:"created_by"`
	CreatedAt             time.Time    `json:"created_at"`
	UpdatedAt             time.Time    `json:"updated_at"`
	// Amendments só é preenchido no detalhe.
	Amendments []Amendment `json:"amendments,omitempty"`
}

type Amendment struct {
	ID            uuid.UUID    `json:"id"`
	ClientID      uuid.UUID    `json:"client_id"`
	ContractID    uuid.UUID    `json:"contract_id"`
	Number        int          `json:"number"`
	Title         string       `json:"title"`
	Summary       *string      `json:"summary"`
	DocumentID    *uuid.UUID   `json:"document_id"`
	Document      *DocumentRef `json:"document"`
	SignedAt      *string      `json:"signed_at"`
	EffectiveFrom string       `json:"effective_from"`
	CreatedBy     *UserRef     `json:"created_by"`
	CreatedAt     time.Time    `json:"created_at"`
}

// Clause é uma versão de cláusula. Percentuais trafegam em pontos percentuais como string decimal
// com 8 casas ("2.49000000" = 2,49%); dinheiro como string decimal com 6 casas + moeda. Valor que a
// unidade não comporta é nulo, nunca zero.
type Clause struct {
	ID                uuid.UUID  `json:"id"`
	ClientID          uuid.UUID  `json:"client_id"`
	ContractID        uuid.UUID  `json:"contract_id"`
	LineageID         uuid.UUID  `json:"lineage_id"`
	Version           int        `json:"version"`
	PreviousVersionID *uuid.UUID `json:"previous_version_id"`
	ChangeKind        string     `json:"change_kind"`
	ChangeReason      *string    `json:"change_reason"`
	AmendmentID       *uuid.UUID `json:"amendment_id"`
	AmendmentNumber   *int       `json:"amendment_number"`
	ClauseType        string     `json:"clause_type"`
	Label             string     `json:"label"`
	// Modality e Brand vazios significam "qualquer".
	Modality         string     `json:"modality"`
	Brand            string     `json:"brand"`
	InstallmentsMin  *int       `json:"installments_min"`
	InstallmentsMax  *int       `json:"installments_max"`
	ValueAmount      *string    `json:"value_amount"`
	ValueCurrency    *string    `json:"value_currency"`
	ValueRate        *string    `json:"value_rate"`
	ValueQuantity    *int       `json:"value_quantity"`
	Unit             string     `json:"unit"`
	Terms            *string    `json:"terms"`
	ValidFrom        string     `json:"valid_from"`
	ValidTo          *string    `json:"valid_to"`
	ExtractionID     *uuid.UUID `json:"extraction_id"`
	DocumentID       *uuid.UUID `json:"document_id"`
	DocumentTitle    *string    `json:"document_title"`
	PageNumber       *int       `json:"page_number"`
	TextExcerpt      *string    `json:"text_excerpt"`
	ExtractionMethod string     `json:"extraction_method"`
	Confidence       *string    `json:"confidence"`
	ValidationStatus string     `json:"validation_status"`
	// Validated só é verdadeiro com validação humana registrada (BR-046).
	Validated      bool       `json:"validated"`
	ValidatedBy    *UserRef   `json:"validated_by"`
	ValidatedAt    *time.Time `json:"validated_at"`
	ValidationNote *string    `json:"validation_note"`
	ReplacedAt     *time.Time `json:"replaced_at"`
	ReplacedByID   *uuid.UUID `json:"replaced_by_id"`
	// State situa a versão hoje (fuso da instância): current, future, ended, replaced ou rejected.
	State               string    `json:"state"`
	StaleDependentCount int       `json:"stale_dependent_count"`
	CreatedBy           *UserRef  `json:"created_by"`
	CreatedAt           time.Time `json:"created_at"`
}

// Apply calcula o valor que a cláusula determina sobre uma base. Percentual simples: base × taxa / 100,
// exato e sem arredondamento (BR-003); valor fixo em moeda: o próprio valor. Unidades que dependem de
// tempo (ao dia, ao mês, ao ano), prazos e cláusulas textuais devolvem ErrNotApplicable — quem chama
// decide o cálculo e o registra.
func (c Clause) Apply(base decimal.Decimal) (decimal.Decimal, error) {
	switch c.Unit {
	case "percent":
		if c.ValueRate == nil {
			return decimal.Decimal{}, ErrNotApplicable
		}
		rate, err := decimal.NewFromString(*c.ValueRate)
		if err != nil {
			return decimal.Decimal{}, err
		}
		return base.Mul(rate).Shift(-2), nil
	case "currency":
		if c.ValueAmount == nil {
			return decimal.Decimal{}, ErrNotApplicable
		}
		return decimal.NewFromString(*c.ValueAmount)
	}
	return decimal.Decimal{}, ErrNotApplicable
}

// ClauseUsage é o registro de que uma entidade usou uma versão de cláusula como fundamento.
type ClauseUsage struct {
	ID                 uuid.UUID  `json:"id"`
	ClientID           uuid.UUID  `json:"client_id"`
	ClauseID           uuid.UUID  `json:"clause_id"`
	ContractID         uuid.UUID  `json:"contract_id"`
	ClauseLabel        string     `json:"clause_label"`
	ClauseType         string     `json:"clause_type"`
	ClauseVersion      int        `json:"clause_version"`
	EntityType         string     `json:"entity_type"`
	EntityID           string     `json:"entity_id"`
	UsedForDate        *string    `json:"used_for_date"`
	Note               *string    `json:"note"`
	RegisteredAt       time.Time  `json:"registered_at"`
	Stale              bool       `json:"stale"`
	StaleAt            *time.Time `json:"stale_at"`
	StaleReason        *string    `json:"stale_reason"`
	StaleCauseClauseID *uuid.UUID `json:"stale_cause_clause_id"`
	ResolvedAt         *time.Time `json:"resolved_at"`
	ResolutionNote     *string    `json:"resolution_note"`
}

// ClauseUse é o que a Fase 7 informa ao registrar o uso de uma cláusula.
type ClauseUse struct {
	ClauseID   uuid.UUID
	EntityType string
	EntityID   string
	// UsedForDate é a data do fato gerador avaliado; nula quando o uso não se prende a uma data.
	UsedForDate  *time.Time
	Note         string
	RegisteredBy *uuid.UUID
}

// CounterpartyRef identifica a contraparte na consulta de cláusula. ContractID, quando informado, é
// exclusivo; senão casa o contrato que atender a qualquer um dos identificadores informados.
type CounterpartyRef struct {
	ContractID         *uuid.UUID
	TaxID              string
	Name               string
	FinancialAccountID *uuid.UUID
}

// Criteria são os critérios do fato avaliado. Vazio/nulo = não informado: só casa cláusula curinga.
type Criteria struct {
	Modality     string
	Brand        string
	Installments *int
}

// ClauseQuery é a pergunta "qual cláusula valia nesta data?".
type ClauseQuery struct {
	CompanyID    uuid.UUID
	Counterparty CounterpartyRef
	ClauseType   string
	Criteria     Criteria
	// Date é a data civil do fato gerador (só ano, mês e dia são considerados).
	Date time.Time
	// OnlyValidated exige validação humana: cláusula vigente não validada resulta em clause_not_validated.
	OnlyValidated bool
}

// ContractRef resume o contrato envolvido em uma resolução.
type ContractRef struct {
	ID               uuid.UUID `json:"id"`
	Title            string    `json:"title"`
	CounterpartyName string    `json:"counterparty_name"`
	Status           string    `json:"status"`
	EffectiveFrom    string    `json:"effective_from"`
	EffectiveTo      *string   `json:"effective_to"`
	TerminatedAt     *string   `json:"terminated_at"`
}

// Resolution é a resposta de ClauseAt. Clause só é preenchida em found; Candidates traz as versões
// em disputa (ambiguous) ou a versão vigente não validada (clause_not_validated).
type Resolution struct {
	Outcome    string       `json:"outcome"`
	Clause     *Clause      `json:"clause"`
	Contract   *ContractRef `json:"contract"`
	Candidates []Clause     `json:"candidates"`
	Reason     string       `json:"reason"`
	Date       string       `json:"date"`
}

// CounterpartyKey normaliza o nome da contraparte: minúsculas, sem acento, só letras e dígitos.
func CounterpartyKey(name string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(name)) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func digitsOnly(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// normalizeCriterion padroniza modalidade e bandeira: minúsculas, sem espaços nas pontas.
func normalizeCriterion(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func trimmedPtr(value *string) *string {
	if value == nil {
		return nil
	}
	text := strings.TrimSpace(*value)
	if text == "" {
		return nil
	}
	return &text
}

func parseDate(value string) (time.Time, bool) {
	at, err := time.Parse(time.DateOnly, strings.TrimSpace(value))
	return at, err == nil
}

// Opt distingue campo ausente, campo nulo e campo com valor em corpos de PATCH e de nova versão.
type Opt[T any] struct {
	Set   bool
	Null  bool
	Value T
}

func (o *Opt[T]) UnmarshalJSON(raw []byte) error {
	o.Set = true
	if string(raw) == "null" {
		o.Null = true
		return nil
	}
	return json.Unmarshal(raw, &o.Value)
}

// Decimal recebe um número decimal do JSON como texto, aceitando string ("2.49") ou literal numérico
// (2.49), sem nunca passar por float.
type Decimal string

func (d *Decimal) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) >= 2 && raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return err
		}
		*d = Decimal(strings.TrimSpace(text))
		return nil
	}
	*d = Decimal(raw)
	return nil
}

// parseDecimal valida um decimal não negativo com no máximo intDigits dígitos inteiros e scale casas.
func parseDecimal(value string, intDigits, scale int32) (decimal.Decimal, bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "eE") {
		return decimal.Decimal{}, false
	}
	d, err := decimal.NewFromString(value)
	if err != nil || d.IsNegative() {
		return decimal.Decimal{}, false
	}
	if -d.Exponent() > scale {
		return decimal.Decimal{}, false
	}
	if d.Truncate(0).NumDigits() > int(intDigits) {
		return decimal.Decimal{}, false
	}
	return d, true
}
