package parsers

import (
	"context"
	"fmt"
	"strings"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// CSV lê texto delimitado (CSV, TSV, TXT) e, por ser o destino dos enganos de extensão,
// também a tabela de um HTML salvo como ".xls".
type CSV struct{}

// csvDelimiters são os candidatos, na ordem de preferência em caso de empate. A vírgula fica
// por último porque também é separador decimal em arquivos brasileiros.
var csvDelimiters = []byte{'\t', ';', '|', ','}

// delimiterNames são os valores de Meta["delimiter"].
var delimiterNames = map[byte]string{'\t': "tab", ';': ";", '|': "|", ',': ",", 0: "none"}

// csvSampleBytes é quanto do início do arquivo alimenta a detecção de delimitador.
const csvSampleBytes = 256 << 10

// csvSampleRows é quantas linhas da amostra entram na detecção de delimitador.
const csvSampleRows = 300

// Parse implementa parsed.Parser.
func (CSV) Parse(ctx context.Context, in parsed.Input) (*parsed.File, error) {
	return guard("CSV", func() (*parsed.File, error) { return parseCSV(ctx, in) })
}

func parseCSV(ctx context.Context, in parsed.Input) (*parsed.File, error) {
	if len(in.Data) == 0 {
		return nil, fmt.Errorf("arquivo de zero byte: %w", parsed.ErrEmpty)
	}
	dec := decodeText(in.Data)
	if strings.TrimSpace(strings.ReplaceAll(dec.text, "\uFEFF", "")) == "" {
		return nil, fmt.Errorf("arquivo de texto sem nenhum caractere visível: %w", parsed.ErrEmpty)
	}
	if looksBinary(dec.text) {
		return nil, fmt.Errorf("o conteúdo não é texto: %w", parsed.ErrUnsupportedFormat)
	}

	file := &parsed.File{
		Format: parsed.FormatCSV,
		Meta:   map[string]string{"encoding": dec.encoding},
	}
	if dec.bom {
		file.Meta["bom"] = "true"
	}
	file.Warnings = append(file.Warnings, dec.warnings...)
	if dec.encoding == encWin1252 {
		file.Warnings = append(file.Warnings,
			"O arquivo não é UTF-8 e não declara codificação; foi lido como Windows-1252.")
	}

	if looksLikeHTML(dec.text) {
		return parseHTMLTables(ctx, dec.text, file)
	}

	text := strings.TrimPrefix(dec.text, "\uFEFF")
	delim, source := detectDelimiter(text)
	file.Meta["delimiter"] = delimiterNames[delim]
	file.Meta["delimiter_source"] = source
	if delim == 0 {
		file.Warnings = append(file.Warnings,
			"Nenhum delimitador de colunas consistente foi encontrado; cada linha foi mantida como uma única célula.")
	}

	var spent budget
	scan, err := scanDelimited(ctx, text, delim, 0, &spent)
	if err != nil {
		return nil, err
	}
	if len(scan.rows) == 0 {
		return nil, fmt.Errorf("arquivo de texto sem nenhuma linha preenchida: %w", parsed.ErrEmpty)
	}
	if source == "sep" {
		// A linha da dica "sep=" não é dado: fica inteira em uma célula, sem ser partida
		// pelo próprio delimitador que anuncia.
		scan.rows[0] = []string{"sep=" + string(delim)}
	}
	if n := len(scan.badQuoteLines); n > 0 {
		file.Warnings = append(file.Warnings, fmt.Sprintf(
			"Aspas malformadas em %d linha(s) (%s); o texto foi mantido literalmente.",
			n, joinInts(scan.badQuoteLines, 10)))
		file.Meta["malformed_quotes"] = fmt.Sprint(n)
	}

	table := parsed.Table{
		Name:       "",
		Rows:       scan.rows,
		SourceRows: scan.lines,
	}
	table.HeaderRow = detectHeaderRow(table.Rows)
	noteIrregularRows(file, table)
	file.Tables = []parsed.Table{table}
	return file, nil
}

// noteIrregularRows avisa quando as linhas de dados não têm todas a largura do cabeçalho.
// As linhas são mantidas como vieram, sem preencher nem truncar.
func noteIrregularRows(file *parsed.File, table parsed.Table) {
	if table.HeaderRow < 0 {
		return
	}
	want := len(table.Rows[table.HeaderRow])
	var odd []int
	for i := table.HeaderRow + 1; i < len(table.Rows); i++ {
		if len(table.Rows[i]) != want {
			odd = append(odd, table.SourceRows[i])
		}
	}
	if len(odd) == 0 {
		return
	}
	file.Meta["irregular_rows"] = fmt.Sprint(len(odd))
	file.Warnings = append(file.Warnings, fmt.Sprintf(
		"%d linha(s) têm número de colunas diferente do cabeçalho (%d): %s. Foram mantidas como estão.",
		len(odd), want, joinInts(odd, 10)))
}

// joinInts lista os primeiros valores e indica quantos ficaram de fora.
func joinInts(values []int, max int) string {
	var sb strings.Builder
	sb.WriteString("linhas ")
	for i, v := range values {
		if i == max {
			fmt.Fprintf(&sb, " e mais %d", len(values)-max)
			break
		}
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprint(&sb, v)
	}
	return sb.String()
}

// delimitedScan é o resultado da leitura das linhas de um texto delimitado.
type delimitedScan struct {
	rows  [][]string
	lines []int
	// badQuoteLines traz as linhas físicas em que havia aspas malformadas.
	badQuoteLines []int
}

// scanDelimited separa o texto em linhas e campos.
//
// As aspas seguem a RFC 4180 (aspa duplicada, quebra de linha dentro do campo). Aspas
// malformadas não derrubam a leitura: aspa solta no meio de um campo é texto, e aspa de
// abertura sem fechamento faz o campo ser relido literalmente até o fim da linha.
// Com delim zero, cada linha física é uma célula. maxRows zero lê tudo.
func scanDelimited(ctx context.Context, text string, delim byte, maxRows int, spent *budget) (delimitedScan, error) {
	p := &delimitedParser{s: text, delim: delim, line: 1}
	var out delimitedScan
	for p.i < len(p.s) {
		if maxRows > 0 && len(out.rows) >= maxRows {
			break
		}
		if len(out.rows)%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return out, err
			}
		}
		startLine := p.line
		var fields []string
		empty := true
		for {
			value, endOfRow := p.field()
			value = cleanCell(value)
			if value != "" {
				empty = false
			}
			fields = append(fields, value)
			if len(fields) > limits.maxCols {
				return out, fmt.Errorf("%w: linha %d com mais de %d colunas", ErrLimitExceeded, startLine, limits.maxCols)
			}
			if endOfRow {
				break
			}
		}
		if p.badQuote {
			out.badQuoteLines = append(out.badQuoteLines, startLine)
			p.badQuote = false
		}
		if empty {
			continue
		}
		if spent != nil {
			if err := spent.row(len(out.rows), len(fields)); err != nil {
				return out, err
			}
		}
		out.rows = append(out.rows, fields)
		out.lines = append(out.lines, startLine)
	}
	return out, nil
}

type delimitedParser struct {
	s     string
	delim byte
	i     int
	line  int
	// badQuote sinaliza aspas malformadas na linha em leitura.
	badQuote bool
}

// field lê um campo a partir de p.i e consome o separador ou a quebra de linha que o encerra.
func (p *delimitedParser) field() (value string, endOfRow bool) {
	if p.i >= len(p.s) {
		return "", true
	}
	if p.delim != 0 {
		open := p.i
		for open < len(p.s) && p.s[open] == ' ' {
			open++
		}
		if open < len(p.s) && p.s[open] == '"' {
			if value, ok := p.quoted(open + 1); ok {
				return value, p.endField()
			}
			p.badQuote = true
		}
	}
	start := p.i
	for p.i < len(p.s) {
		c := p.s[p.i]
		if c == '\n' || c == '\r' || (p.delim != 0 && c == p.delim) {
			break
		}
		p.i++
	}
	return p.s[start:p.i], p.endField()
}

// quoted lê um campo entre aspas a partir do caractere seguinte à aspa de abertura.
// Devolve ok falso, sem avançar, quando a aspa não fecha.
func (p *delimitedParser) quoted(from int) (string, bool) {
	var sb strings.Builder
	lines := 0
	for k := from; k < len(p.s); {
		c := p.s[k]
		switch {
		case c == '"' && k+1 < len(p.s) && p.s[k+1] == '"':
			sb.WriteByte('"')
			k += 2
		case c == '"':
			end := k + 1
			for end < len(p.s) && p.s[end] == ' ' {
				end++
			}
			if end >= len(p.s) || p.s[end] == p.delim || p.s[end] == '\n' || p.s[end] == '\r' {
				p.i = end
				p.line += lines
				return sb.String(), true
			}
			// Aspa solta dentro do campo: é texto, e o campo continua.
			p.badQuote = true
			sb.WriteByte('"')
			k++
		default:
			if c == '\n' || (c == '\r' && (k+1 >= len(p.s) || p.s[k+1] != '\n')) {
				lines++
				if lines > limits.maxQuotedLines {
					return "", false
				}
			}
			sb.WriteByte(c)
			k++
		}
	}
	return "", false
}

// endField consome o que vem depois de um campo e diz se a linha acabou.
func (p *delimitedParser) endField() bool {
	if p.i >= len(p.s) {
		return true
	}
	switch c := p.s[p.i]; {
	case p.delim != 0 && c == p.delim:
		p.i++
		return false
	case c == '\r':
		p.i++
		if p.i < len(p.s) && p.s[p.i] == '\n' {
			p.i++
		}
	default: // '\n'
		p.i++
	}
	p.line++
	return true
}

// delimiterScore mede o quanto um delimitador produz colunas consistentes na amostra.
type delimiterScore struct {
	delim byte
	// agree é quantas linhas têm a contagem de campos mais frequente (de duas colunas para cima).
	agree int
	// multi é quantas linhas têm mais de um campo.
	multi int
	// total é quantas linhas preenchidas a amostra tem.
	total int
}

func (s delimiterScore) value() float64 {
	if s.multi == 0 {
		return 0
	}
	return float64(s.agree) * float64(s.agree) / float64(s.multi)
}

// csvSample devolve o começo do texto, cortado em fim de linha.
func csvSample(text string) string {
	if len(text) <= csvSampleBytes {
		return text
	}
	sample := text[:csvSampleBytes]
	if cut := strings.LastIndexAny(sample, "\r\n"); cut > 0 {
		sample = sample[:cut+1]
	}
	return sample
}

func scoreDelimiter(sample string, delim byte) delimiterScore {
	scan, _ := scanDelimited(context.Background(), sample, delim, csvSampleRows, nil)
	score := delimiterScore{delim: delim, total: len(scan.rows)}
	counts := map[int]int{}
	for _, row := range scan.rows {
		if len(row) >= 2 {
			score.multi++
			counts[len(row)]++
		}
	}
	bestWidth := 0
	for width, n := range counts {
		if n > score.agree || (n == score.agree && width > bestWidth) {
			score.agree, bestWidth = n, width
		}
	}
	return score
}

// detectDelimiter escolhe o delimitador pela consistência da contagem de colunas ao longo das
// linhas, respeitando aspas. Devolve zero quando nenhum candidato separa colunas.
func detectDelimiter(text string) (delim byte, source string) {
	sample := csvSample(text)

	// Dica do Excel na primeira linha: "sep=;".
	first := sample
	if nl := strings.IndexAny(first, "\r\n"); nl >= 0 {
		first = first[:nl]
	}
	if hint := strings.TrimSpace(first); len(hint) == 5 && strings.EqualFold(hint[:4], "sep=") {
		for _, candidate := range csvDelimiters {
			if hint[4] == candidate {
				return candidate, "sep"
			}
		}
	}

	scores := make([]delimiterScore, 0, len(csvDelimiters))
	for _, candidate := range csvDelimiters {
		scores = append(scores, scoreDelimiter(sample, candidate))
	}
	// Vírgula que só aparece entre dígitos é separador decimal, não de coluna, desde que
	// outro candidato separe colunas em pelo menos metade das linhas.
	if commaIsDecimal(sample) {
		for _, other := range scores {
			if other.delim != ',' && other.agree > 0 && other.agree*2 >= other.total {
				for i := range scores {
					if scores[i].delim == ',' {
						scores[i] = delimiterScore{delim: ','}
					}
				}
				break
			}
		}
	}
	best := delimiterScore{}
	for _, score := range scores {
		if score.value() > best.value() {
			best = score
		}
	}
	if best.value() == 0 {
		return 0, "none"
	}
	return best.delim, "detected"
}

// commaIsDecimal diz se quase todas as vírgulas da amostra estão entre dois dígitos.
func commaIsDecimal(sample string) bool {
	var commas, betweenDigits int
	for i := 0; i < len(sample); i++ {
		if sample[i] != ',' {
			continue
		}
		commas++
		if i > 0 && i+1 < len(sample) && isDigitByte(sample[i-1]) && isDigitByte(sample[i+1]) {
			betweenDigits++
		}
	}
	return commas > 0 && betweenDigits*10 >= commas*9
}

// delimitedConfidence diz se o texto tem colunas delimitadas de forma consistente,
// para a detecção de formato.
func delimitedConfidence(text string) bool {
	sample := csvSample(strings.TrimPrefix(text, "\uFEFF"))
	for _, candidate := range csvDelimiters {
		score := scoreDelimiter(sample, candidate)
		// Metade das linhas com mais de um campo precisa concordar na largura, e as linhas
		// com colunas não podem ser exceção no arquivo.
		if score.agree > 0 && score.agree*2 >= score.multi && score.multi*3 >= score.total {
			return true
		}
	}
	return false
}
