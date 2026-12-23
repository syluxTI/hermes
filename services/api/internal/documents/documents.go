// Package documents é a biblioteca documental: guarda o original imutável no armazenamento endereçado
// por conteúdo, versiona os envios, extrai o texto por página em tarefa assíncrona e mantém as
// extrações referenciadas (documento, versão, página e trecho literal) que só valem como fato depois
// da validação humana.
//
// Regras que o pacote garante (BUSINESS_RULES §6): o original nunca é alterado (BR-070); toda extração
// aponta documento e, quando tecnicamente possível, página e trecho (BR-071); o método de extração e a
// confiança ficam registrados (BR-072); valor vindo de OCR só é confirmado com conferência explícita
// (BR-014). Não há IA neste pacote: o extrator é determinístico (subpacote extract).
package documents

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/documents/extract"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const (
	// QueueName é a fila das tarefas de documentos; o runner precisa atendê-la.
	QueueName = "documents"
	// TaskExtract é a tarefa que lê o texto de uma versão e sugere extrações.
	TaskExtract = "documents.extract_text"
)

// Estados de document_versions.text_status.
const (
	TextPending     = "pending"
	TextProcessing  = "processing"
	TextReady       = "ready"
	TextFailed      = "failed"
	TextUnsupported = "unsupported"
	TextPurged      = "purged"
)

// Estados de document_extractions.status.
const (
	ExtractionSuggested = "suggested"
	ExtractionConfirmed = "confirmed"
	ExtractionRejected  = "rejected"
)

// Métodos de extração (BR-072).
const (
	MethodManual = "manual"
	MethodParser = "parser"
	MethodAI     = "ai_assisted"
)

const (
	retentionFiscal      = "fiscal"
	retentionContractual = "contractual"
)

// DocTypes são os tipos de documento aceitos, na ordem de exibição.
var DocTypes = []string{"contract", "amendment", "termination", "invoice", "receipt", "bank_doc",
	"fee_table", "tax_doc", "other"}

var contractualTypes = map[string]bool{"contract": true, "amendment": true, "termination": true}

// Kinds e Units espelham as restrições de document_extractions.
var (
	Kinds = []string{extract.KindMonetaryValue, extract.KindPercentage, extract.KindPenalty, extract.KindInterest,
		extract.KindDeadline, extract.KindDate, extract.KindCancellation, extract.KindAdjustment,
		extract.KindTermination, extract.KindObligation}
	Units = []string{extract.UnitCurrency, extract.UnitPercent, extract.UnitPercentPerDay, extract.UnitPercentPerMonth,
		extract.UnitPercentPerYear, extract.UnitDays, extract.UnitBusinessDays, extract.UnitMonths,
		extract.UnitYears, extract.UnitDate, extract.UnitText}
)

var (
	// ErrNotFound cobre o recurso inexistente e o que a RLS não mostra ao escopo.
	ErrNotFound = errors.New("documento não encontrado")
	// ErrPurged indica documento cujo conteúdo foi expurgado ao fim do prazo de retenção.
	ErrPurged = errors.New("conteúdo expurgado por fim do prazo de retenção")
	// ErrFileGone indica original ausente do armazenamento.
	ErrFileGone = errors.New("original indisponível no armazenamento")
	// ErrTooLarge indica arquivo acima do limite de upload.
	ErrTooLarge = errors.New("arquivo acima do tamanho máximo")
)

// DuplicateError indica que o mesmo conteúdo já está na biblioteca do cliente.
type DuplicateError struct {
	DocumentID uuid.UUID
	Title      string
	Version    int
	// SameDocument é verdadeiro quando o conteúdo repete uma versão do próprio documento.
	SameDocument bool
}

func (e *DuplicateError) Error() string {
	return fmt.Sprintf("conteúdo já enviado no documento %s (versão %d)", e.DocumentID, e.Version)
}

// ConflictError é um conflito de estado com código próprio para a tela.
type ConflictError struct {
	Code   string
	Detail string
}

func (e *ConflictError) Error() string { return e.Detail }

func conflict(code, detail string) error { return &ConflictError{Code: code, Detail: detail} }

// ValidationError carrega os campos inválidos de uma requisição.
type ValidationError struct {
	Detail string
	Fields []httpx.FieldError
}

func (e *ValidationError) Error() string { return e.Detail }

func invalid(detail, field, code string) error {
	return &ValidationError{Detail: detail, Fields: []httpx.FieldError{{Field: field, Code: code}}}
}

// UserRef identifica quem fez algo, sem expor mais do que o nome.
type UserRef struct {
	ID       uuid.UUID `json:"id"`
	FullName string    `json:"full_name"`
}

// Version é um envio do documento. O conteúdo de uma versão nunca muda.
type Version struct {
	ID               uuid.UUID  `json:"id"`
	DocumentID       uuid.UUID  `json:"document_id"`
	Version          int        `json:"version"`
	FileName         string     `json:"file_name"`
	MimeType         string     `json:"mime_type"`
	FileSize         int64      `json:"file_size"`
	ChecksumSHA256   string     `json:"checksum_sha256"`
	Note             *string    `json:"note"`
	UploadedBy       *UserRef   `json:"uploaded_by"`
	CreatedAt        time.Time  `json:"created_at"`
	DetectedFormat   string     `json:"detected_format"`
	TextStatus       string     `json:"text_status"`
	TextFailure      *string    `json:"text_failure"`
	PageCount        *int       `json:"page_count"`
	OCRApplied       bool       `json:"ocr_applied"`
	OCREngine        *string    `json:"ocr_engine"`
	OCRConfidence    *string    `json:"ocr_confidence"`
	ExtractorVersion *string    `json:"extractor_version"`
	ProcessedAt      *time.Time `json:"processed_at"`
	Warnings         []string   `json:"warnings"`
	ContentPurgedAt  *time.Time `json:"content_purged_at"`

	clientID    uuid.UUID
	storageKey  string
	textAttempt int
}

// Retention explica o prazo de guarda do documento: a data (quando calculável), a base e o porquê.
type Retention struct {
	Basis string `json:"basis"`
	// Until é o último dia de guarda obrigatória; null quando o prazo ainda não é calculável.
	Until *string `json:"until"`
	// Expired é verdadeiro quando o prazo já venceu.
	Expired bool `json:"expired"`
	// ActiveLink é verdadeiro quando há vínculo ativo que impede o expurgo mesmo com o prazo vencido.
	ActiveLink  bool   `json:"active_link"`
	LegalBasis  string `json:"legal_basis"`
	Explanation string `json:"explanation"`
}

// ExtractionCounts conta as extrações do documento por estado. Não é valor monetário.
type ExtractionCounts struct {
	Suggested int `json:"suggested"`
	Confirmed int `json:"confirmed"`
	Rejected  int `json:"rejected"`
}

// ContractRef é um contrato que aponta para o documento.
type ContractRef struct {
	ID               uuid.UUID `json:"id"`
	Title            string    `json:"title"`
	CounterpartyName string    `json:"counterparty_name"`
	Status           string    `json:"status"`
	// Role diz como o contrato usa o documento: source, termination ou amendment.
	Role string `json:"role"`
}

// Document é o documento com a versão corrente. Versions e Contracts só vêm no detalhe.
type Document struct {
	ID                   uuid.UUID        `json:"id"`
	ClientID             uuid.UUID        `json:"client_id"`
	ClientName           *string          `json:"client_name"`
	CompanyID            *uuid.UUID       `json:"company_id"`
	CompanyName          *string          `json:"company_name"`
	DocType              string           `json:"doc_type"`
	Title                string           `json:"title"`
	Notes                *string          `json:"notes"`
	IssuedAt             *string          `json:"issued_at"`
	ReferenceDate        *string          `json:"reference_date"`
	FinancialAccountID   *uuid.UUID       `json:"financial_account_id"`
	FinancialAccountName *string          `json:"financial_account_name"`
	TransactionID        *uuid.UUID       `json:"transaction_id"`
	CurrentVersion       int              `json:"current_version"`
	Retention            Retention        `json:"retention"`
	PurgedAt             *time.Time       `json:"purged_at"`
	PurgeReason          *string          `json:"purge_reason"`
	UploadedBy           *UserRef         `json:"uploaded_by"`
	CreatedAt            time.Time        `json:"created_at"`
	UpdatedAt            time.Time        `json:"updated_at"`
	Current              *Version         `json:"current"`
	ExtractionCounts     ExtractionCounts `json:"extraction_counts"`
	Versions             []Version        `json:"versions,omitempty"`
	Contracts            []ContractRef    `json:"contracts,omitempty"`
}

// Page é o texto de uma página de uma versão.
type Page struct {
	PageNumber    int     `json:"page_number"`
	Text          *string `json:"text"`
	FromOCR       bool    `json:"from_ocr"`
	OCRConfidence *string `json:"ocr_confidence"`
}

// Extraction é uma informação extraída, com a referência de onde veio.
// char_start e char_end contam caracteres Unicode (pontos de código) no texto da página.
type Extraction struct {
	ID                uuid.UUID  `json:"id"`
	DocumentID        uuid.UUID  `json:"document_id"`
	DocumentVersionID uuid.UUID  `json:"document_version_id"`
	Version           int        `json:"version"`
	PageNumber        *int       `json:"page_number"`
	CharStart         *int       `json:"char_start"`
	CharEnd           *int       `json:"char_end"`
	Excerpt           string     `json:"excerpt"`
	MatchedText       string     `json:"matched_text"`
	ExcerptLocated    bool       `json:"excerpt_located"`
	Kind              string     `json:"kind"`
	ValueAmount       *string    `json:"value_amount"`
	ValueCurrency     *string    `json:"value_currency"`
	ValueRate         *string    `json:"value_rate"`
	ValueQuantity     *int       `json:"value_quantity"`
	ValueDate         *string    `json:"value_date"`
	Unit              string     `json:"unit"`
	ExtractionMethod  string     `json:"extraction_method"`
	ExtractorVersion  *string    `json:"extractor_version"`
	Confidence        string     `json:"confidence"`
	FromOCR           bool       `json:"from_ocr"`
	Status            string     `json:"status"`
	ReviewedBy        *UserRef   `json:"reviewed_by"`
	ReviewedAt        *time.Time `json:"reviewed_at"`
	ReviewNote        *string    `json:"review_note"`
	OCRConfirmed      bool       `json:"ocr_confirmed"`
	CreatedBy         *UserRef   `json:"created_by"`
	CreatedAt         time.Time  `json:"created_at"`
	// InUse é verdadeiro quando alguma cláusula contratual já se apoia nesta extração.
	InUse bool `json:"in_use"`

	clientID uuid.UUID
}

// Metadata são os dados descritivos de um documento, já decodificados da requisição.
type Metadata struct {
	ClientID           *uuid.UUID
	CompanyID          *uuid.UUID
	DocType            string
	Title              string
	Notes              *string
	IssuedAt           *time.Time
	ReferenceDate      *time.Time
	FinancialAccountID *uuid.UUID
	TransactionID      *uuid.UUID
}

// ListFilter são os filtros da biblioteca.
type ListFilter struct {
	ClientID           *uuid.UUID
	CompanyID          *uuid.UUID
	ContractID         *uuid.UUID
	FinancialAccountID *uuid.UUID
	TransactionID      *uuid.UUID
	DocType            string
	TextStatus         string
	Query              string
	// InText estende a busca ao texto extraído das páginas.
	InText bool
	// PendingExtractions restringe a documentos com extração aguardando validação.
	PendingExtractions bool
	// Retention: "expired" (prazo vencido, ainda não expurgado), "purged" ou vazio.
	Retention string
	Limit     int
	Cursor    string
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func retentionBasisOf(docType string) string {
	if contractualTypes[docType] {
		return retentionContractual
	}
	return retentionFiscal
}

func formatDate(value *time.Time) *string {
	if value == nil {
		return nil
	}
	text := value.Format(time.DateOnly)
	return &text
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
