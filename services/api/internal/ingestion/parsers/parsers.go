// Package parsers reúne os leitores de arquivo da ingestão: OFX, texto delimitado (CSV),
// XLSX e XLS, além da detecção de formato e do despacho para o leitor certo.
//
// Um leitor lê, não interpreta: devolve o que está no arquivo (BR-011) e registra em
// File.Warnings e File.Meta tudo o que supôs ou não conseguiu aproveitar. Nenhum leitor
// converte texto em número ou data; quem decide o significado é a normalização.
package parsers

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// ErrLimitExceeded indica arquivo que ultrapassa os tetos de leitura (linhas, colunas,
// células ou bytes descompactados). O arquivo pode até ser válido, mas não é lido.
var ErrLimitExceeded = errors.New("arquivo excede os limites de leitura")

// limitSet são os tetos que protegem a leitura contra arquivos patológicos.
type limitSet struct {
	// maxRows é o teto de linhas mantidas por tabela.
	maxRows int
	// maxCols é o teto de colunas de uma linha.
	maxCols int
	// maxCells é o teto de células (inclusive vazias) somadas de todas as tabelas do arquivo.
	maxCells int
	// maxUnzipped é o teto de bytes descompactados lidos de um XLSX.
	maxUnzipped int64
	// maxSharedStrings é o teto de bytes de texto da tabela de textos compartilhados.
	maxSharedStrings int64
	// maxXMLRun é o teto de bytes de XML sem nenhuma tag (um único nó de texto ou atributo).
	maxXMLRun int
	// maxZipEntries é o teto de entradas do ZIP de um XLSX.
	maxZipEntries int
	// maxSheets é o teto de planilhas de uma pasta de trabalho.
	maxSheets int
	// maxEntries é o teto de lançamentos somados de um OFX.
	maxEntries int
	// maxQuotedLines é o teto de quebras de linha dentro de um campo entre aspas de CSV;
	// acima dele a aspa de abertura é tratada como malformada.
	maxQuotedLines int
}

// limits vale para todos os leitores. Fica em variável para os testes poderem reduzi-los.
var limits = limitSet{
	maxRows:          1_048_576,
	maxCols:          16_384,
	maxCells:         6_000_000,
	maxUnzipped:      1 << 30,
	maxSharedStrings: 256 << 20,
	maxXMLRun:        16 << 20,
	maxZipEntries:    20_000,
	maxSheets:        2048,
	maxEntries:       1_000_000,
	maxQuotedLines:   200,
}

// budget contabiliza linhas e células de um arquivo contra os tetos.
type budget struct {
	cells int
}

// row registra uma linha de n células na tabela que já tem rowsSoFar linhas.
func (b *budget) row(rowsSoFar, n int) error {
	if n > limits.maxCols {
		return fmt.Errorf("%w: linha com %d colunas (teto de %d)", ErrLimitExceeded, n, limits.maxCols)
	}
	if rowsSoFar+1 > limits.maxRows {
		return fmt.Errorf("%w: mais de %d linhas em uma tabela", ErrLimitExceeded, limits.maxRows)
	}
	b.cells += n
	if b.cells > limits.maxCells {
		return fmt.Errorf("%w: mais de %d células no arquivo", ErrLimitExceeded, limits.maxCells)
	}
	return nil
}

// guard executa um leitor convertendo qualquer panic (inclusive de biblioteca de terceiros)
// em parsed.ErrCorrupted.
func guard(label string, fn func() (*parsed.File, error)) (file *parsed.File, err error) {
	defer func() {
		if r := recover(); r != nil {
			file = nil
			err = fmt.Errorf("leitura de %s interrompida por falha interna (%v): %w", label, r, parsed.ErrCorrupted)
		}
	}()
	return fn()
}

// Dispatcher detecta o formato de um arquivo e o entrega ao leitor correspondente.
type Dispatcher struct {
	pdf parsed.Parser
}

// New cria o despachante. O leitor de PDF é injetado porque vive em outro pacote;
// com pdf nulo, arquivos PDF devolvem parsed.ErrUnsupportedFormat.
func New(pdf parsed.Parser) *Dispatcher {
	return &Dispatcher{pdf: pdf}
}

// Parse detecta o formato pelo conteúdo (a extensão só desempata) e despacha.
func (d *Dispatcher) Parse(ctx context.Context, in parsed.Input) (*parsed.File, error) {
	if len(in.Data) == 0 {
		return nil, fmt.Errorf("arquivo de zero byte: %w", parsed.ErrEmpty)
	}
	if len(trimBOMSpace(in.Data)) == 0 {
		return nil, fmt.Errorf("arquivo só com espaços em branco: %w", parsed.ErrEmpty)
	}
	format := Detect(in.Name, in.Data)

	var parser parsed.Parser
	switch format {
	case parsed.FormatOFX:
		parser = OFX{}
	case parsed.FormatCSV:
		parser = CSV{}
	case parsed.FormatXLSX:
		parser = XLSX{}
	case parsed.FormatXLS:
		parser = XLS{}
	case parsed.FormatPDF:
		if d == nil || d.pdf == nil {
			return nil, fmt.Errorf("leitor de PDF não configurado: %w", parsed.ErrUnsupportedFormat)
		}
		parser = d.pdf
	default:
		return nil, fmt.Errorf("%s: %w", unknownReason(in), parsed.ErrUnsupportedFormat)
	}

	file, err := guard(string(format), func() (*parsed.File, error) { return parser.Parse(ctx, in) })
	if err != nil {
		return nil, err
	}
	if file == nil {
		return nil, fmt.Errorf("o leitor de %s não devolveu conteúdo: %w", format, parsed.ErrCorrupted)
	}
	noteExtensionMismatch(file, in.Name, format)
	return file, nil
}

// extensionFormat devolve o formato que a extensão do nome sugere.
func extensionFormat(name string) parsed.Format {
	switch fileExt(name) {
	case ".ofx", ".qfx":
		return parsed.FormatOFX
	case ".csv", ".txt", ".tsv", ".tab":
		return parsed.FormatCSV
	case ".xlsx", ".xlsm":
		return parsed.FormatXLSX
	case ".xls":
		return parsed.FormatXLS
	case ".pdf":
		return parsed.FormatPDF
	}
	return parsed.FormatUnknown
}

func fileExt(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	return strings.ToLower(path.Ext(strings.TrimSpace(name)))
}

// noteExtensionMismatch avisa quando o conteúdo contradiz a extensão, caso comum em
// exportação de banco (".xls" que é HTML ou CSV).
func noteExtensionMismatch(file *parsed.File, name string, detected parsed.Format) {
	declared := extensionFormat(name)
	if declared == parsed.FormatUnknown || declared == detected {
		return
	}
	if file.Meta == nil {
		file.Meta = map[string]string{}
	}
	file.Meta["declared_extension"] = fileExt(name)
	file.Warnings = append(file.Warnings, fmt.Sprintf(
		"A extensão do arquivo (%s) não corresponde ao conteúdo, que foi lido como %s.",
		fileExt(name), strings.ToUpper(string(detected))))
}

// unknownReason explica, em português, por que o arquivo não foi reconhecido.
func unknownReason(in parsed.Input) string {
	data := in.Data
	switch {
	case hasOLE2Magic(data):
		return "contêiner OLE2 sem planilha (documento do Word, mensagem do Outlook ou planilha anterior ao Excel 5)"
	case hasZipMagic(data):
		return "arquivo ZIP que não é uma planilha XLSX"
	}
	if text, ok := sniffText(data); ok {
		lower := strings.ToLower(text[:min(len(text), 4096)])
		switch {
		case strings.Contains(lower, "urn:schemas-microsoft-com:office:spreadsheet"):
			return "planilha XML do Excel 2003 (SpreadsheetML) não é suportada; salve como XLSX ou CSV"
		case looksLikeHTML(text):
			return "página HTML sem tabela"
		}
		return "texto sem delimitador de colunas reconhecível"
	}
	return "conteúdo binário não reconhecido"
}
