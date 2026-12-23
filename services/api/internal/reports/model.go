// Package reports gera as exportações do núcleo financeiro em CSV, XLSX e PDF.
//
// A exportação de transações usa o mesmo filtro da listagem (internal/ledger/txfilter): o que foi
// gravado em reports.filters é reconstruído na geração, e o arquivo reflete exatamente o recorte da tela.
// A consulta roda no escopo de clientes de quem pediu, guardado como instantâneo na linha do relatório.
//
// Decisão registrada: o download é transmitido pelo próprio backend autenticado, e não por URL
// assinada. Assim todo acesso passa por RBAC, RLS e trilha de auditoria, e não existe endereço que
// continue válido fora da sessão de quem baixou.
package reports

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	TypeTransactions       = "transactions"
	TypeFinancialMovements = "financial_movements"
	TypePaymentFees        = "payment_fees"
	TypeStagingRecords     = "staging_records"

	FormatCSV  = "csv"
	FormatXLSX = "xlsx"
	FormatPDF  = "pdf"

	StatusQueued  = "queued"
	StatusRunning = "running"
	StatusReady   = "ready"
	StatusFailed  = "failed"
	StatusExpired = "expired"

	// QueueName e TaskType identificam o job de geração na fila durável.
	QueueName = "reports"
	TaskType  = "reports.generate"

	// PDFMaxRows é o teto de linhas de um PDF. Acima disso o arquivo deixa de ser legível e
	// custa memória demais; o pedido falha orientando a usar CSV ou XLSX.
	PDFMaxRows = 5000

	defaultExpirationDays = 30
	maxNotesLength        = 2000
)

var (
	Types    = []string{TypeTransactions, TypeFinancialMovements, TypePaymentFees, TypeStagingRecords}
	Formats  = []string{FormatCSV, FormatXLSX, FormatPDF}
	Statuses = []string{StatusQueued, StatusRunning, StatusReady, StatusFailed, StatusExpired}
)

var (
	ErrNotFound  = errors.New("relatório não encontrado")
	ErrNotReady  = errors.New("relatório ainda não está pronto")
	ErrExpired   = errors.New("relatório expirado")
	ErrForbidden = errors.New("somente o autor ou um usuário de escopo irrestrito pode excluir o relatório")
	ErrFileGone  = errors.New("arquivo do relatório indisponível no armazenamento")
)

// Storage é o que este pacote consome do armazenamento de objetos (internal/platform/storage).
type Storage interface {
	Put(ctx context.Context, r io.Reader) (key string, sha256Hex string, size int64, err error)
	Open(ctx context.Context, key string) (io.ReadSeekCloser, error)
	Stat(ctx context.Context, key string) (size int64, err error)
	Delete(ctx context.Context, key string) error
}

// Queue é o que este pacote consome da fila durável (internal/platform/jobs).
type Queue interface {
	EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, clientID *uuid.UUID,
		payload any, idempotencyKey string) (taskID uuid.UUID, err error)
	Notify(ctx context.Context, queue string)
}

// UserRef identifica quem pediu o relatório.
type UserRef struct {
	ID       uuid.UUID `json:"id"`
	FullName string    `json:"full_name"`
}

// Source descreve uma origem dos dados do relatório. As contagens são apuradas durante a geração,
// sobre as mesmas linhas gravadas no arquivo; antes disso ficam nulas.
type Source struct {
	Table              string `json:"table"`
	Description        string `json:"description"`
	Records            *int64 `json:"records"`
	FileRecords        *int64 `json:"file_records"`
	ManualRecords      *int64 `json:"manual_records"`
	IntegrationRecords *int64 `json:"integration_records"`
	IngestionCount     *int64 `json:"ingestion_count"`
}

// Report é o recurso devolvido pela API. A chave de armazenamento e o instantâneo de escopo não saem.
type Report struct {
	ID                uuid.UUID      `json:"id"`
	ReportType        string         `json:"report_type"`
	Format            string         `json:"format"`
	Status            string         `json:"status"`
	ClientID          *uuid.UUID     `json:"client_id"`
	CompanyID         *uuid.UUID     `json:"company_id"`
	Filters           map[string]any `json:"filters"`
	Sources           []Source       `json:"sources"`
	Methodology       string         `json:"methodology"`
	Limitations       string         `json:"limitations"`
	Notes             *string        `json:"notes"`
	PeriodStart       *string        `json:"period_start"`
	PeriodEnd         *string        `json:"period_end"`
	RowCount          *int           `json:"row_count"`
	FileName          *string        `json:"file_name"`
	FileSize          *int64         `json:"file_size"`
	ChecksumSHA256    *string        `json:"checksum_sha256"`
	FailureReason     *string        `json:"failure_reason"`
	RequestedBy       UserRef        `json:"requested_by"`
	RequestedAt       time.Time      `json:"requested_at"`
	GeneratedAt       *time.Time     `json:"generated_at"`
	ExpiresAt         *time.Time     `json:"expires_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
	DownloadAvailable bool           `json:"download_available"`

	storageKey     *string
	scopeAll       bool
	scopeClientIDs []uuid.UUID
}

func (r *Report) expired(now time.Time) bool {
	return r.Status == StatusExpired || (r.ExpiresAt != nil && !r.ExpiresAt.After(now))
}

// CreateRequest é o corpo de POST /exports.
type CreateRequest struct {
	Type    string
	Format  string
	Filters map[string]any
	Notes   string
}

// ListFilter são os filtros do histórico de relatórios.
type ListFilter struct {
	Status     string
	ReportType string
	Format     string
	ClientID   *uuid.UUID
	Mine       bool
	Limit      int
	Cursor     string
}

// Download é um arquivo pronto para transmissão.
type Download struct {
	Report      *Report
	Content     io.ReadSeekCloser
	Size        int64
	ContentType string
}

func contentType(format string) string {
	switch format {
	case FormatCSV:
		return "text/csv; charset=utf-8"
	case FormatXLSX:
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case FormatPDF:
		return "application/pdf"
	}
	return "application/octet-stream"
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
