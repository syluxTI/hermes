package parsers

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Conversões de célula comuns a XLSX e XLS. As planilhas guardam número como double e data
// como número de série; aqui eles viram o texto que o contrato de parsed.Table pede, sem
// passar por float formatado.

// excelDigits é a precisão que o Excel garante: 15 dígitos significativos. O que passa disso
// em um double é ruído de representação binária.
const excelDigits = 15

// maxSerial é o número de série de 31/12/9999 no sistema de 1900.
const maxSerial = 2958465

// roundSignificant arredonda para 15 dígitos significativos.
func roundSignificant(d decimal.Decimal) decimal.Decimal {
	if extra := d.NumDigits() - excelDigits; extra > 0 {
		return d.Round(-d.Exponent() - int32(extra))
	}
	return d
}

// plainDecimal devolve o decimal sem notação científica e sem zeros à direita.
func plainDecimal(d decimal.Decimal) string {
	return d.String()
}

// numberFromFloat converte o double de uma célula em decimal exato de 15 dígitos.
func numberFromFloat(f float64) (decimal.Decimal, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return decimal.Decimal{}, false
	}
	return roundSignificant(decimal.NewFromFloat(f)), true
}

// numberFromText converte o texto numérico de uma célula XLSX ("1234.5600000000001", "1E-05").
// Literal inteiro é preservado dígito a dígito: nele não há ruído de ponto flutuante.
func numberFromText(raw string) (decimal.Decimal, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 64 {
		return decimal.Decimal{}, false
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Decimal{}, false
	}
	// Expoente fora da faixa de um double viraria um texto gigantesco ao ser expandido.
	if exp := d.Exponent(); exp > 310 || exp < -340 {
		return decimal.Decimal{}, false
	}
	if !strings.ContainsAny(s, ".eE") {
		return d, true
	}
	return roundSignificant(d), true
}

// serialToISO converte um número de série de data do Excel em ISO 8601.
// Data sem hora sai "2026-12-31"; com hora, "2026-12-31T14:30:00"; valor entre 0 e 1 é só
// hora e sai "14:30:00". Devolve ok falso para série que não corresponde a data válida.
func serialToISO(serial decimal.Decimal, date1904 bool) (string, bool) {
	if serial.IsNegative() || serial.GreaterThan(decimal.NewFromInt(maxSerial+1)) {
		return "", false
	}
	days := serial.IntPart()
	// A fração do dia é arredondada ao milissegundo: abaixo disso é ruído do double.
	millis := serial.Sub(decimal.NewFromInt(days)).Mul(decimal.NewFromInt(86_400_000)).Round(0).IntPart()
	if millis >= 86_400_000 {
		days++
		millis -= 86_400_000
	}

	clock := ""
	if millis > 0 {
		h, rest := millis/3_600_000, millis%3_600_000
		clock = fmt.Sprintf("%02d:%02d:%02d", h, rest/60_000, rest%60_000/1000)
		if ms := rest % 1000; ms > 0 {
			clock += fmt.Sprintf(".%03d", ms)
		}
	}

	// Série abaixo de 1 com fração guarda só a hora, nos dois sistemas de data.
	if days == 0 && clock != "" {
		return clock, true
	}
	var base time.Time
	switch {
	case date1904:
		base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	case days == 0, days == 60:
		// No sistema de 1900 a série zero não é dia nenhum, e a série 60 é 29/02/1900,
		// dia que o Excel conta mas que não existiu.
		return "", false
	case days < 60:
		base = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	default:
		base = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	}
	date := base.AddDate(0, 0, int(days))
	if date.Year() > 9999 {
		return "", false
	}
	if clock == "" {
		return date.Format("2006-01-02"), true
	}
	return date.Format("2006-01-02") + "T" + clock, true
}

// builtinDateFormat diz se um formato numérico embutido (pelo id) é de data ou hora.
// O id 46 ("[h]:mm:ss") é duração e fica de fora.
func builtinDateFormat(id int) bool {
	switch {
	case id >= 14 && id <= 22, id >= 27 && id <= 36, id == 45, id == 47, id >= 50 && id <= 58:
		return true
	}
	return false
}

// dateFormatCode diz se um código de formato personalizado é de data ou hora.
//
// Olha só os códigos da primeira seção, fora de texto entre aspas, de caractere escapado e de
// colchetes (cor, idioma, condição). Duração ("[h]:mm") não é data: o valor é uma quantidade.
func dateFormatCode(code string) bool {
	if code == "" || strings.EqualFold(code, "general") {
		return false
	}
	found := false
	for i := 0; i < len(code); i++ {
		switch c := code[i]; c {
		case ';':
			return found
		case '"':
			end := strings.IndexByte(code[i+1:], '"')
			if end < 0 {
				return found
			}
			i += end + 1
		case '\\', '_', '*':
			i++
		case '[':
			end := strings.IndexByte(code[i:], ']')
			if end < 0 {
				return found
			}
			inner := strings.ToLower(code[i+1 : i+end])
			if inner != "" && strings.Trim(inner, "hms") == "" {
				return false
			}
			i += end
		case 'd', 'D', 'm', 'M', 'y', 'Y', 'h', 'H', 's', 'S':
			found = true
		case 'g', 'G':
			// "General" dentro de uma seção ("General;-General").
			if len(code)-i >= 7 && strings.EqualFold(code[i:i+7], "general") {
				i += 6
			}
		case '0', '#', '?':
			// Dígito antes de qualquer código de data: formato numérico ("0.00", "#,##0").
			if !found {
				return false
			}
		}
	}
	return found
}

// excelErrors são os códigos de erro de célula do BIFF.
var excelErrors = map[byte]string{
	0x00: "#NULL!",
	0x07: "#DIV/0!",
	0x0F: "#VALUE!",
	0x17: "#REF!",
	0x1D: "#NAME?",
	0x24: "#NUM!",
	0x2A: "#N/A",
	0x2B: "#GETTING_DATA",
}

// sheetStats acumula o que a leitura de uma planilha precisa avisar.
type sheetStats struct {
	errorCells      int
	uncachedFormula int
	badNumbers      int
	badDates        int
	badStrings      int
	droppedMerges   int
	// formulas e emptyFormulas contam fórmulas de XLS e, entre elas, as de resultado vazio.
	formulas      int
	emptyFormulas int
}

func (s sheetStats) warnings(sheet string) []string {
	var out []string
	add := func(n int, format string) {
		if n > 0 {
			out = append(out, fmt.Sprintf(format, sheet, n))
		}
	}
	add(s.errorCells, "Planilha %q: %d célula(s) com erro de fórmula (por exemplo #N/A); o texto do erro foi mantido.")
	add(s.uncachedFormula, "Planilha %q: %d fórmula(s) sem valor calculado guardado no arquivo; as células ficaram vazias.")
	add(s.badNumbers, "Planilha %q: %d célula(s) numérica(s) com conteúdo que não é número; o conteúdo foi mantido como texto.")
	add(s.badDates, "Planilha %q: %d célula(s) formatada(s) como data com valor fora da faixa de datas; o número original foi mantido.")
	add(s.badStrings, "Planilha %q: %d célula(s) apontam para texto inexistente no arquivo; ficaram vazias.")
	if s.formulas > 0 && s.emptyFormulas == s.formulas {
		// Toda fórmula com resultado vazio é a marca de arquivo gerado por programa que não
		// calcula: o XLS guarda o último valor calculado, e aqui ele nunca existiu.
		add(s.formulas, "Planilha %q: as %d fórmula(s) estão sem valor calculado no arquivo (gerado sem recálculo); as células ficaram vazias.")
	}
	add(s.droppedMerges, "Planilha %q: %d intervalo(s) de células mescladas além do teto não foram considerados.")
	return out
}

// numericCell devolve o texto de uma célula numérica: ISO 8601 quando o formato é de data,
// decimal com ponto nos demais casos.
func numericCell(value decimal.Decimal, isDate, date1904 bool, stats *sheetStats) string {
	if isDate {
		if iso, ok := serialToISO(value, date1904); ok {
			return iso
		}
		stats.badDates++
	}
	return plainDecimal(value)
}

// trimRow corta as células vazias do fim da linha.
func trimRow(row []string) []string {
	return row[:rowWidth(row)]
}

// Tetos de intervalos mesclados considerados por planilha.
const (
	maxMerges     = 50_000
	maxTallMerges = 512
	tallMergeRows = 32
)

// mergeIndex guarda os intervalos de células mescladas de uma planilha e responde se uma
// célula está coberta por algum deles sem ser a primeira (a única que mantém valor).
type mergeIndex struct {
	byRow   map[int][][4]int
	tall    [][4]int
	count   int
	dropped int
}

// add registra o intervalo [r1..r2] x [c1..c2].
func (m *mergeIndex) add(r1, r2, c1, c2 int) {
	if r1 > r2 {
		r1, r2 = r2, r1
	}
	if c1 > c2 {
		c1, c2 = c2, c1
	}
	if r1 == r2 && c1 == c2 {
		return
	}
	span := [4]int{r1, r2, c1, c2}
	switch {
	case m.count >= maxMerges:
		m.dropped++
		return
	case r2-r1 >= tallMergeRows:
		if len(m.tall) >= maxTallMerges {
			m.dropped++
			return
		}
		m.tall = append(m.tall, span)
	default:
		if m.byRow == nil {
			m.byRow = map[int][][4]int{}
		}
		for r := r1; r <= r2; r++ {
			m.byRow[r] = append(m.byRow[r], span)
		}
	}
	m.count++
}

// covered diz se a célula está dentro de um intervalo mesclado sem ser a primeira dele.
func (m *mergeIndex) covered(row, col int) bool {
	inside := func(span [4]int) bool {
		return row >= span[0] && row <= span[1] && col >= span[2] && col <= span[3] &&
			(row != span[0] || col != span[2])
	}
	for _, span := range m.byRow[row] {
		if inside(span) {
			return true
		}
	}
	for _, span := range m.tall {
		if inside(span) {
			return true
		}
	}
	return false
}
