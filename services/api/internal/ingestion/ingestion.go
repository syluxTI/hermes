// Package ingestion é o pipeline de importação de arquivos: recebe o original, grava no
// armazenamento, lê, normaliza em staging e promove ao núcleo financeiro em uma única transação.
//
// Máquina de estados de ingestions.status:
//
//	uploaded → parsing → awaiting_mapping → validating → staged → imported
//	                   ↘ (OFX) validating ↗
//
// Falha de leitura leva a failed; arquivo sem linha promovível, a rejected; descarte, a discarded.
// Nada chega a raw_records, transactions ou financial_movements antes do commit, e o commit é
// tudo ou nada.
package ingestion

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/ingestion/entity"
	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/normalize"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// Fila e tipos de tarefa do pipeline.
const (
	QueueName    = "ingestion"
	TaskParse    = "ingestion.parse"
	TaskValidate = "ingestion.validate"
)

// Estados de ingestions.status.
const (
	StatusUploaded        = "uploaded"
	StatusParsing         = "parsing"
	StatusAwaitingMapping = "awaiting_mapping"
	StatusValidating      = "validating"
	StatusStaged          = "staged"
	StatusImported        = "imported"
	StatusRejected        = "rejected"
	StatusFailed          = "failed"
	StatusDiscarded       = "discarded"
)

// Situações de staging_records.validation_status.
const (
	RowPending   = "pending"
	RowValid     = "valid"
	RowWarning   = "warning"
	RowInvalid   = "invalid"
	RowDuplicate = "duplicate"
)

// Resultados de um arquivo no upload.
const (
	OutcomeAccepted      = "accepted"
	OutcomeDuplicateFile = "duplicate_file"
	OutcomeRejected      = "rejected"
)

// MaxUploadFiles é o teto de arquivos por requisição de upload.
const MaxUploadFiles = 20

var (
	// ErrNotFound indica ingestão, empresa ou conta inexistente ou fora do escopo do usuário.
	ErrNotFound       = errors.New("recurso inexistente ou fora do escopo")
	ErrForbiddenScope = errors.New("a importação deste cadastro exige escopo irrestrito de clientes")
)

type PermissionError struct {
	Permission string
	Detail     string
}

func (e *PermissionError) Error() string { return e.Detail }

// StateError é uma transição que o estado atual da ingestão não permite (HTTP 409).
type StateError struct {
	Detail string
}

func (e *StateError) Error() string { return e.Detail }

func stateError(detail string) error { return &StateError{Detail: detail} }

// ValidationError é uma entrada recusada (HTTP 422). Code identifica o problema na URI do erro.
type ValidationError struct {
	Code   string
	Detail string
	Issues []model.Issue
}

func (e *ValidationError) Error() string { return e.Detail }

func invalid(detail string, field model.Field, code string) error {
	return &ValidationError{Code: "validation_failed", Detail: detail,
		Issues: []model.Issue{{Field: field, Code: code, Message: detail, Severity: model.SeverityError}}}
}

// UserRef identifica um usuário em respostas.
type UserRef struct {
	ID       uuid.UUID `json:"id"`
	FullName string    `json:"full_name"`
}

// Ingestion é a ingestão como a API a devolve.
type Ingestion struct {
	ID                 uuid.UUID    `json:"id"`
	ClientID           uuid.UUID    `json:"client_id"`
	CompanyID          uuid.UUID    `json:"company_id"`
	FinancialAccountID *uuid.UUID   `json:"financial_account_id"`
	Target             model.Target `json:"target"`
	FileName           string       `json:"file_name"`
	FileSize           int64        `json:"file_size"`
	MimeType           string       `json:"mime_type"`
	ChecksumSHA256     string       `json:"checksum_sha256"`
	DetectedFormat     string       `json:"detected_format"`
	Status             string       `json:"status"`
	RowCount           int          `json:"row_count"`
	ValidCount         int          `json:"valid_count"`
	WarningCount       int          `json:"warning_count"`
	ErrorCount         int          `json:"error_count"`
	DuplicateCount     int          `json:"duplicate_count"`
	PromotedCount      int          `json:"promoted_count"`
	OCRApplied         bool         `json:"ocr_applied"`
	// OCRConfidence é a confiança média de 0 a 1 com quatro casas ("0.9312"); null sem OCR.
	OCRConfidence     *string    `json:"ocr_confidence"`
	OCRConfirmedAt    *time.Time `json:"ocr_confirmed_at"`
	FailureReason     *string    `json:"failure_reason"`
	Attempt           int        `json:"attempt"`
	ReprocessedFromID *uuid.UUID `json:"reprocessed_from_id"`
	UploadedBy        *UserRef   `json:"uploaded_by"`
	ImportedAt        *time.Time `json:"imported_at"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	// Warnings são os avisos do leitor, em português.
	Warnings []string `json:"warnings"`
	// Meta registra o que o leitor decidiu (encoding, delimitador, extensão declarada...).
	Meta map[string]string `json:"meta"`
}

// record é a ingestão com os campos internos que a API não expõe.
type record struct {
	Ingestion
	storageKey string
	mapping    *model.Mapping
	meta       parseMeta
}

// parseMeta é o conteúdo de ingestions.parse_meta. A chave "parsed" (resultado completo da
// leitura de PDF) nunca é carregada junto: fica em coluna à parte nas consultas.
type parseMeta struct {
	Warnings   []string          `json:"warnings,omitempty"`
	Meta       map[string]string `json:"meta,omitempty"`
	Suggestion *model.Suggestion `json:"suggestion,omitempty"`
	Statements []StatementInfo   `json:"statements,omitempty"`
	OCR        *parsed.OCRInfo   `json:"ocr,omitempty"`
	// ValidationRun conta os pedidos de validação e compõe a chave de idempotência da tarefa.
	ValidationRun int `json:"validation_run,omitempty"`
	// UploadRequest é o SHA-256 do Idempotency-Key do upload que criou a ingestão.
	UploadRequest string      `json:"upload_request,omitempty"`
	Commit        *commitMemo `json:"commit,omitempty"`
}

// commitMemo guarda o resultado do commit para a repetição com o mesmo Idempotency-Key.
type commitMemo struct {
	// Request é o SHA-256 do Idempotency-Key; a chave em si não é gravada.
	Request string       `json:"request"`
	Result  CommitResult `json:"result"`
}

// StatementInfo resume um extrato OFX. O número da conta só trafega mascarado.
type StatementInfo struct {
	BankID        string  `json:"bank_id"`
	BranchID      string  `json:"branch_id"`
	AccountID     string  `json:"account_id"`
	AccountType   string  `json:"account_type"`
	Currency      string  `json:"currency"`
	PeriodStart   *string `json:"period_start"`
	PeriodEnd     *string `json:"period_end"`
	LedgerBalance *string `json:"ledger_balance"`
	BalanceAt     *string `json:"balance_at"`
	EntryCount    int     `json:"entry_count"`
}

// UploadResult é o resultado de um arquivo do upload.
type UploadResult struct {
	FileName    string     `json:"file_name"`
	Outcome     string     `json:"outcome"`
	Ingestion   *Ingestion `json:"ingestion"`
	DuplicateOf *Ingestion `json:"duplicate_of"`
	Reason      *string    `json:"reason"`
	// Code classifica a recusa: empty, too_large, unsupported_format, invalid_target ou storage_error.
	Code string `json:"code,omitempty"`
}

// PreviewRow é uma linha da prévia. Index é a posição em Table.Rows, a mesma usada por
// Mapping.HeaderRow e Mapping.SkipRows; RowNumber é a linha no arquivo de origem.
type PreviewRow struct {
	Index     int      `json:"index"`
	RowNumber int      `json:"row_number"`
	Cells     []string `json:"cells"`
}

// PreviewTable é a prévia de uma tabela do arquivo.
type PreviewTable struct {
	Index       int          `json:"index"`
	Name        string       `json:"name"`
	Page        int          `json:"page"`
	HeaderRow   int          `json:"header_row"`
	ColumnCount int          `json:"column_count"`
	TotalRows   int          `json:"total_rows"`
	Headers     []string     `json:"headers"`
	Rows        []PreviewRow `json:"rows"`
}

// Option é um par chave e rótulo para a tela de mapeamento.
type Option struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// Preview é a prévia do arquivo lido, com a sugestão e o mapeamento salvo.
type Preview struct {
	Ingestion   Ingestion             `json:"ingestion"`
	Tables      []PreviewTable        `json:"tables"`
	Statements  []StatementInfo       `json:"statements"`
	Suggestion  *model.Suggestion     `json:"suggestion"`
	Mapping     *model.Mapping        `json:"mapping"`
	Fields      []normalize.FieldInfo `json:"fields"`
	AmountModes []Option              `json:"amount_modes"`
}

// DuplicateRef aponta o registro de que a linha é duplicata.
type DuplicateRef struct {
	Kind      string     `json:"kind"`
	ID        *uuid.UUID `json:"id"`
	RowNumber *int       `json:"row_number,omitempty"`
}

// PromotedRef aponta o registro do núcleo criado a partir da linha.
type PromotedRef struct {
	Kind string    `json:"kind"`
	ID   uuid.UUID `json:"id"`
}

// StagingRecord é uma linha em staging.
type StagingRecord struct {
	ID               uuid.UUID       `json:"id"`
	RowNumber        int             `json:"row_number"`
	TableIndex       int             `json:"table_index"`
	Raw              json.RawMessage `json:"raw"`
	Normalized       json.RawMessage `json:"normalized"`
	ValidationStatus string          `json:"validation_status"`
	Issues           json.RawMessage `json:"issues"`
	DuplicateOf      *DuplicateRef   `json:"duplicate_of"`
	Promoted         *PromotedRef    `json:"promoted"`
}

// StagingSummary conta as linhas da tentativa atual por situação.
type StagingSummary struct {
	Valid     int `json:"valid"`
	Warning   int `json:"warning"`
	Invalid   int `json:"invalid"`
	Duplicate int `json:"duplicate"`
	Pending   int `json:"pending"`
	Total     int `json:"total"`
}

// CommitInput é o corpo do commit.
type CommitInput struct {
	ConfirmOCR      bool
	IncludeWarnings bool
	IdempotencyKey  string
}

// CommitResult é o resultado da promoção.
type CommitResult struct {
	Ingestion         Ingestion   `json:"ingestion"`
	Promoted          int         `json:"promoted"`
	SkippedDuplicates int         `json:"skipped_duplicates"`
	SkippedInvalid    int         `json:"skipped_invalid"`
	SkippedWarnings   int         `json:"skipped_warnings"`
	BankStatementID   *uuid.UUID  `json:"bank_statement_id"`
	EntityIDs         []uuid.UUID `json:"entity_ids,omitempty"`
}

// ListFilter reúne os filtros da listagem de ingestões.
type ListFilter struct {
	ClientID  *uuid.UUID
	CompanyID *uuid.UUID
	Status    string
	Target    string
	Query     string
	Limit     int
	Cursor    string
}

var validStatuses = map[string]bool{
	StatusUploaded: true, StatusParsing: true, StatusAwaitingMapping: true, StatusValidating: true,
	StatusStaged: true, StatusImported: true, StatusRejected: true, StatusFailed: true, StatusDiscarded: true,
}

var validRowStatuses = map[string]bool{
	RowPending: true, RowValid: true, RowWarning: true, RowInvalid: true, RowDuplicate: true,
}

func validTarget(t model.Target) bool {
	return t == model.TargetBankStatement || t == model.TargetTransactions || entity.Known(t)
}
