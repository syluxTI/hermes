// Package parsed define o contrato de saída dos leitores de arquivo.
//
// É um pacote só de tipos, sem dependência dos leitores nem do pipeline: os leitores produzem
// estes valores, a normalização os consome. Nenhum valor monetário trafega como float.
package parsed

import (
	"context"
	"errors"
	"time"
)

// Format é o formato detectado do arquivo, com os mesmos valores de ingestions.detected_format.
type Format string

const (
	FormatOFX     Format = "ofx"
	FormatCSV     Format = "csv"
	FormatXLSX    Format = "xlsx"
	FormatXLS     Format = "xls"
	FormatPDF     Format = "pdf"
	FormatUnknown Format = "unknown"
)

var (
	// ErrUnsupportedFormat indica arquivo cujo formato não é reconhecido ou não é suportado.
	ErrUnsupportedFormat = errors.New("formato de arquivo não suportado")
	// ErrCorrupted indica arquivo reconhecido, mas ilegível ou truncado.
	ErrCorrupted = errors.New("arquivo corrompido ou ilegível")
	// ErrEncrypted indica arquivo protegido por senha.
	ErrEncrypted = errors.New("arquivo protegido por senha")
	// ErrEmpty indica arquivo sem conteúdo aproveitável.
	ErrEmpty = errors.New("arquivo sem conteúdo")
	// ErrOCRUnavailable indica documento digitalizado sem motor de OCR disponível no ambiente.
	ErrOCRUnavailable = errors.New("motor de OCR indisponível neste ambiente")
)

// Input é o arquivo a ler. Os arquivos são limitados por HERMES_STORAGE_MAX_UPLOAD_MB e cabem em memória.
type Input struct {
	Name string
	Data []byte
}

// Parser lê um formato e devolve o conteúdo estruturado, sem interpretar o significado financeiro.
type Parser interface {
	Parse(ctx context.Context, in Input) (*File, error)
}

// File é o resultado da leitura de um arquivo.
type File struct {
	Format Format `json:"format"`
	// Tables traz o conteúdo tabular: uma tabela para CSV, uma por planilha para XLSX/XLS,
	// uma por tabela reconstruída para PDF. Vazio para OFX.
	Tables []Table `json:"tables,omitempty"`
	// Statements traz os extratos estruturados de um OFX. Vazio para os demais formatos.
	Statements []Statement `json:"statements,omitempty"`
	// Pages traz o texto por página de um PDF, para referência a página e trecho.
	Pages []Page `json:"pages,omitempty"`
	// OCR é preenchido somente quando o texto veio de reconhecimento óptico.
	OCR *OCRInfo `json:"ocr,omitempty"`
	// Meta registra o que o leitor decidiu: encoding, delimitador, versão do OFX e afins.
	Meta map[string]string `json:"meta,omitempty"`
	// Warnings registra perdas e suposições do leitor, em português, para exibição ao operador.
	Warnings []string `json:"warnings,omitempty"`
}

// Table é uma grade de células em texto, exatamente como estavam no arquivo.
// Em CSV e PDF a célula preserva o texto de origem, sem conversão de número ou data.
// Em XLSX/XLS, onde a célula tem tipo: célula numérica emite o valor bruto com ponto decimal
// e sem separador de milhar ("1234.56", nunca o valor formatado para exibição nem ruído de
// ponto flutuante como "1234.5600000000001"); célula de data emite ISO 8601
// ("2026-12-31" ou "2026-12-31T14:30:00"); célula de texto emite o texto.
type Table struct {
	Name string `json:"name"`
	// Page é a página de origem (PDF), começando em 1; zero quando não se aplica.
	Page int `json:"page,omitempty"`
	// HeaderRow é o índice, em Rows, da linha de cabeçalho detectada; -1 quando não há cabeçalho.
	HeaderRow int `json:"header_row"`
	// Rows inclui todas as linhas, inclusive as anteriores ao cabeçalho. Linhas totalmente vazias são omitidas.
	Rows [][]string `json:"rows"`
	// SourceRows traz, para cada linha de Rows, o número da linha no arquivo de origem (começando em 1).
	SourceRows []int `json:"source_rows"`
}

// Statement é um extrato de conta lido de um OFX (STMTRS ou CCSTMTRS).
type Statement struct {
	BankID      string `json:"bank_id,omitempty"`
	BranchID    string `json:"branch_id,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	AccountType string `json:"account_type,omitempty"`
	Currency    string `json:"currency,omitempty"`
	// CreditCard é verdadeiro para CCSTMTRS.
	CreditCard  bool       `json:"credit_card,omitempty"`
	PeriodStart *time.Time `json:"period_start,omitempty"`
	PeriodEnd   *time.Time `json:"period_end,omitempty"`
	// LedgerBalance é o saldo contábil informado, como decimal com ponto e sinal; vazio se ausente.
	LedgerBalance string           `json:"ledger_balance,omitempty"`
	BalanceAt     *time.Time       `json:"balance_at,omitempty"`
	Entries       []StatementEntry `json:"entries"`
}

// StatementEntry é um lançamento (STMTTRN) de um extrato OFX.
type StatementEntry struct {
	FITID string `json:"fitid,omitempty"`
	// Type é o TRNTYPE original (CREDIT, DEBIT, XFER, FEE, ...).
	Type     string    `json:"type,omitempty"`
	PostedAt time.Time `json:"posted_at"`
	// Amount é o TRNAMT como decimal com ponto e sinal ("-1234.56"), sem perda de casas.
	Amount   string `json:"amount"`
	Name     string `json:"name,omitempty"`
	Memo     string `json:"memo,omitempty"`
	CheckNum string `json:"check_num,omitempty"`
	RefNum   string `json:"ref_num,omitempty"`
	// Raw preserva todas as tags do lançamento como vieram, já decodificadas para UTF-8.
	Raw map[string]string `json:"raw"`
}

// Page é o texto de uma página de PDF.
type Page struct {
	Number int      `json:"number"`
	Text   string   `json:"text"`
	Lines  []string `json:"lines,omitempty"`
}

// OCRInfo descreve o reconhecimento óptico aplicado.
type OCRInfo struct {
	Engine   string `json:"engine"`
	Language string `json:"language"`
	// Confidence é a confiança média de 0 a 1. Não é valor monetário.
	Confidence     float64   `json:"confidence"`
	PageConfidence []float64 `json:"page_confidence,omitempty"`
}

// OCRPage é o resultado do reconhecimento de uma página.
type OCRPage struct {
	Number     int      `json:"number"`
	Text       string   `json:"text"`
	Lines      []string `json:"lines"`
	Confidence float64  `json:"confidence"`
}

// OCREngine reconhece texto em documento digitalizado. Implementações ficam atrás desta interface (ADR-009).
type OCREngine interface {
	Name() string
	Language() string
	// Available informa se o motor pode ser executado neste ambiente.
	Available() bool
	// RecognizePDF renderiza e reconhece cada página do PDF.
	RecognizePDF(ctx context.Context, pdf []byte) ([]OCRPage, error)
}
