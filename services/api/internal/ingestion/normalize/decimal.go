// Package normalize transforma células de arquivo em registros canônicos (model.Normalized).
//
// É lógica pura: não acessa banco, rede nem disco. Todo valor monetário trafega como
// shopspring/decimal ou string; não há float em nenhum ponto do caminho de um valor (BR-001).
// O pacote nunca arredonda (BR-003), nunca troca ausência por zero (BR-005), nunca converte
// moeda (BR-002) e nunca ajusta um valor para fechar a identidade de BR-004.
package normalize

import (
	"errors"
	"fmt"
	"strings"

	"github.com/shopspring/decimal"
)

// Estilos de separador decimal aceitos em ParseDecimal e em model.Mapping.DecimalStyle.
const (
	// StyleBR lê ponto como milhar e vírgula como decimal (1.234,56).
	StyleBR = "br"
	// StyleUS lê vírgula como milhar e ponto como decimal (1,234.56). É o estilo dos números brutos de XLSX.
	StyleUS = "us"
)

// Limites de NUMERIC(20,6).
const (
	MaxIntegerDigits = 14
	MaxDecimalPlaces = 6
)

var (
	// ErrEmptyValue indica ausência de valor (célula vazia, "-", "--", "n/a"). Ausência nunca é zero.
	ErrEmptyValue = errors.New("valor ausente")
	// ErrInvalidAmount indica texto que não é um valor monetário reconhecível.
	ErrInvalidAmount = errors.New("valor monetário inválido")
	// ErrAmbiguousAmount indica valor como "1.234", que pode ser milhar ou decimal, lido sem estilo definido.
	ErrAmbiguousAmount = errors.New("valor monetário ambíguo")
	// ErrTooManyDecimals indica mais de seis casas decimais significativas. O valor não é arredondado.
	ErrTooManyDecimals = errors.New("valor com mais de 6 casas decimais")
	// ErrOutOfRange indica mais de quatorze dígitos inteiros.
	ErrOutOfRange = errors.New("valor fora da faixa suportada")
)

const maxAmountLength = 64

type amountShape int

const (
	shapeInteger   amountShape = iota // só dígitos (com ou sem agrupamento por espaço)
	shapeDecided                      // os separadores só admitem uma leitura
	shapeAmbiguous                    // um único separador seguido de três dígitos: milhar ou decimal
)

// scannedAmount é a leitura estrutural de uma célula de valor, antes de aplicar o estilo.
type scannedAmount struct {
	negative bool
	// currency é o código ISO indicado por símbolo ou sigla na própria célula ("R$" → BRL); vazio se não há.
	currency string
	shape    amountShape
	// implied é o estilo que a célula comprova ("br" ou "us"); vazio quando ela nada comprova.
	implied string
	// hasFraction informa se a célula traz separador decimal inequívoco.
	hasFraction bool
	intDigits   string
	fracDigits  string
	// Para shapeAmbiguous: o separador e os dígitos antes e depois dele.
	sep    byte
	before string
	after  string
}

var amountRuneReplacer = strings.NewReplacer(
	"\u00a0", " ", "\u202f", " ", "\u2009", " ", "\u2007", " ", "\u2002", " ", "\u2003", " ", "\t", " ",
	"\u2212", "-", "\u2012", "-", "\u2013", "-", "\u2014", "-", "\ufe63", "-", "\uff0d", "-",
	"\uff0b", "+",
)

var emptyMarkers = map[string]bool{
	"": true, "-": true, "--": true, "---": true,
	"N/A": true, "N/D": true, "NA": true, "ND": true, "NULL": true, "NULO": true,
}

var currencySymbols = []struct {
	symbol string
	code   string
}{
	{"US$", "USD"}, {"U$", "USD"}, {"R$", "BRL"}, {"€", "EUR"}, {"£", "GBP"}, {"$", ""},
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func isUpper(b byte) bool { return b >= 'A' && b <= 'Z' }

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isDigit(s[i]) {
			return false
		}
	}
	return true
}

// scanAmount separa sinal, moeda e corpo numérico e classifica os separadores do corpo.
func scanAmount(raw string) (scannedAmount, error) {
	var out scannedAmount
	if len(raw) > maxAmountLength*4 {
		return out, fmt.Errorf("%w: texto longo demais", ErrInvalidAmount)
	}
	s := strings.ToUpper(strings.TrimSpace(amountRuneReplacer.Replace(raw)))
	if emptyMarkers[s] {
		return out, ErrEmptyValue
	}
	if len(s) > maxAmountLength {
		return out, fmt.Errorf("%w: texto longo demais", ErrInvalidAmount)
	}

	var (
		paren       bool
		lead, trail byte
		dc          byte // 'D' ou 'C'
		hasCurrency bool
	)
	setCurrency := func(code string) error {
		if hasCurrency {
			return fmt.Errorf("%w: mais de um indicador de moeda", ErrInvalidAmount)
		}
		hasCurrency = true
		out.currency = code
		return nil
	}
	for {
		s = strings.TrimSpace(s)
		if s == "" {
			break
		}
		if s[0] == '(' && s[len(s)-1] == ')' && len(s) >= 2 {
			if paren {
				return out, fmt.Errorf("%w: parênteses repetidos", ErrInvalidAmount)
			}
			paren = true
			s = s[1 : len(s)-1]
			continue
		}
		if s[0] == '-' || s[0] == '+' {
			if lead != 0 {
				return out, fmt.Errorf("%w: sinal repetido", ErrInvalidAmount)
			}
			lead = s[0]
			s = s[1:]
			continue
		}
		if last := s[len(s)-1]; last == '-' || last == '+' {
			if trail != 0 {
				return out, fmt.Errorf("%w: sinal repetido", ErrInvalidAmount)
			}
			trail = last
			s = s[:len(s)-1]
			continue
		}
		if code, rest, ok := cutCurrencyPrefix(s); ok {
			if err := setCurrency(code); err != nil {
				return out, err
			}
			s = rest
			continue
		}
		if code, rest, ok := cutCurrencySuffix(s); ok {
			if err := setCurrency(code); err != nil {
				return out, err
			}
			s = rest
			continue
		}
		if mark, rest, ok := cutDebitCreditSuffix(s); ok {
			if dc != 0 {
				return out, fmt.Errorf("%w: indicador de débito/crédito repetido", ErrInvalidAmount)
			}
			dc = mark
			s = rest
			continue
		}
		break
	}

	signs := 0
	explicitNegative, explicitPositive := false, false
	if paren {
		signs++
		explicitNegative = true
	}
	for _, c := range []byte{lead, trail} {
		if c == 0 {
			continue
		}
		signs++
		if c == '-' {
			explicitNegative = true
		} else {
			explicitPositive = true
		}
	}
	if signs > 1 {
		return out, fmt.Errorf("%w: mais de um indicador de sinal", ErrInvalidAmount)
	}
	if (dc == 'D' && explicitPositive) || (dc == 'C' && explicitNegative) {
		return out, fmt.Errorf("%w: sinal contraditório com o indicador de débito/crédito", ErrInvalidAmount)
	}
	out.negative = explicitNegative || dc == 'D'

	if s == "" {
		// "R$ -" é como planilhas exibem célula sem valor no formato contábil.
		if !paren && dc == 0 && !explicitPositive {
			return out, ErrEmptyValue
		}
		return out, fmt.Errorf("%w: sem dígitos", ErrInvalidAmount)
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !isDigit(c) && c != '.' && c != ',' && c != ' ' {
			return out, fmt.Errorf("%w: caractere inesperado", ErrInvalidAmount)
		}
	}
	if err := classifyBody(s, &out); err != nil {
		return out, err
	}
	return out, nil
}

func cutCurrencyPrefix(s string) (code, rest string, ok bool) {
	for _, sym := range currencySymbols {
		if strings.HasPrefix(s, sym.symbol) {
			return sym.code, s[len(sym.symbol):], true
		}
	}
	if len(s) >= 3 && isUpper(s[0]) && isUpper(s[1]) && isUpper(s[2]) && isoCurrencies[s[:3]] &&
		(len(s) == 3 || !isUpper(s[3])) {
		return s[:3], s[3:], true
	}
	return "", s, false
}

func cutCurrencySuffix(s string) (code, rest string, ok bool) {
	for _, sym := range currencySymbols {
		if strings.HasSuffix(s, sym.symbol) {
			return sym.code, s[:len(s)-len(sym.symbol)], true
		}
	}
	n := len(s)
	if n >= 3 && isUpper(s[n-1]) && isUpper(s[n-2]) && isUpper(s[n-3]) && isoCurrencies[s[n-3:]] &&
		(n == 3 || !isUpper(s[n-4])) {
		return s[n-3:], s[:n-3], true
	}
	return "", s, false
}

// cutDebitCreditSuffix reconhece "D", "C", "DB" e "CR" depois do número ("1.234,56 D", "100CR").
func cutDebitCreditSuffix(s string) (mark byte, rest string, ok bool) {
	for _, suffix := range []struct {
		text string
		mark byte
	}{{"DB", 'D'}, {"CR", 'C'}, {"D", 'D'}, {"C", 'C'}} {
		if !strings.HasSuffix(s, suffix.text) || len(s) == len(suffix.text) {
			continue
		}
		prev := s[len(s)-len(suffix.text)-1]
		if isDigit(prev) || prev == ' ' || prev == ')' {
			return suffix.mark, s[:len(s)-len(suffix.text)], true
		}
	}
	return 0, s, false
}

// validGroups confere um agrupamento de milhar: primeiro grupo de 1 a 3 dígitos sem zero à
// esquerda, demais grupos com exatamente 3 dígitos.
func validGroups(groups []string) bool {
	if len(groups) < 2 {
		return false
	}
	first := groups[0]
	if len(first) < 1 || len(first) > 3 || !allDigits(first) || first[0] == '0' {
		return false
	}
	for _, g := range groups[1:] {
		if len(g) != 3 || !allDigits(g) {
			return false
		}
	}
	return true
}

func impliedByDecimal(sep byte) string {
	if sep == ',' {
		return StyleBR
	}
	return StyleUS
}

func impliedByThousands(sep byte) string {
	if sep == '.' {
		return StyleBR
	}
	return StyleUS
}

func classifyBody(s string, out *scannedAmount) error {
	if strings.Contains(s, " ") {
		return classifySpaced(s, out)
	}
	dots, commas := strings.Count(s, "."), strings.Count(s, ",")
	switch {
	case dots == 0 && commas == 0:
		out.shape = shapeInteger
		out.intDigits = s
		return nil

	case dots > 0 && commas > 0:
		decSep, thouSep := byte(','), "."
		if strings.LastIndexByte(s, '.') > strings.LastIndexByte(s, ',') {
			decSep, thouSep = '.', ","
		}
		if strings.Count(s, string(decSep)) != 1 {
			return fmt.Errorf("%w: separadores misturados", ErrInvalidAmount)
		}
		pos := strings.LastIndexByte(s, decSep)
		intPart, frac := s[:pos], s[pos+1:]
		if !allDigits(frac) || !validGroups(strings.Split(intPart, thouSep)) {
			return fmt.Errorf("%w: separadores misturados", ErrInvalidAmount)
		}
		out.shape = shapeDecided
		out.implied = impliedByDecimal(decSep)
		out.hasFraction = true
		out.intDigits = strings.ReplaceAll(intPart, thouSep, "")
		out.fracDigits = frac
		return nil
	}

	sep := byte('.')
	if commas > 0 {
		sep = ','
	}
	if dots+commas > 1 {
		groups := strings.Split(s, string(sep))
		if !validGroups(groups) {
			return fmt.Errorf("%w: agrupamento de milhar inválido", ErrInvalidAmount)
		}
		out.shape = shapeDecided
		out.implied = impliedByThousands(sep)
		out.intDigits = strings.Join(groups, "")
		return nil
	}

	pos := strings.IndexByte(s, sep)
	before, after := s[:pos], s[pos+1:]
	if !allDigits(after) || (before != "" && !allDigits(before)) {
		return fmt.Errorf("%w: separador sem dígitos", ErrInvalidAmount)
	}
	if len(after) == 3 && len(before) >= 1 && len(before) <= 3 && before[0] != '0' {
		out.shape = shapeAmbiguous
		out.sep, out.before, out.after = sep, before, after
		return nil
	}
	out.shape = shapeDecided
	out.implied = impliedByDecimal(sep)
	out.hasFraction = true
	out.intDigits = before
	out.fracDigits = after
	return nil
}

// classifySpaced lê valores com espaço como separador de milhar ("1 234,56"). Com espaço no papel
// de milhar, ponto ou vírgula só pode ser o separador decimal.
func classifySpaced(s string, out *scannedAmount) error {
	groups := strings.Split(s, " ")
	last := groups[len(groups)-1]
	frac := ""
	sep := byte(0)
	if pos := strings.IndexAny(last, ".,"); pos >= 0 {
		sep = last[pos]
		frac = last[pos+1:]
		last = last[:pos]
		if !allDigits(frac) {
			return fmt.Errorf("%w: separadores misturados", ErrInvalidAmount)
		}
	}
	groups[len(groups)-1] = last
	if !validGroups(groups) {
		return fmt.Errorf("%w: agrupamento de milhar inválido", ErrInvalidAmount)
	}
	out.intDigits = strings.Join(groups, "")
	if sep == 0 {
		out.shape = shapeInteger
		return nil
	}
	out.shape = shapeDecided
	out.implied = impliedByDecimal(sep)
	out.hasFraction = true
	out.fracDigits = frac
	return nil
}

func validStyle(style string) bool {
	return style == "" || style == StyleBR || style == StyleUS
}

// resolve aplica o estilo a uma leitura estrutural e confere os limites de NUMERIC(20,6).
func (a scannedAmount) resolve(style string) (decimal.Decimal, error) {
	if !validStyle(style) {
		return decimal.Decimal{}, fmt.Errorf("%w: estilo decimal desconhecido %q", ErrInvalidAmount, style)
	}
	intDigits, fracDigits := a.intDigits, a.fracDigits
	if a.shape == shapeAmbiguous {
		if style == "" {
			return decimal.Decimal{}, fmt.Errorf("%w: \"%s%c%s\" pode ser milhar ou decimal",
				ErrAmbiguousAmount, a.before, a.sep, a.after)
		}
		decimalSep := byte('.')
		if style == StyleBR {
			decimalSep = ','
		}
		if a.sep == decimalSep {
			intDigits, fracDigits = a.before, a.after
		} else {
			intDigits, fracDigits = a.before+a.after, ""
		}
	}
	fracDigits = strings.TrimRight(fracDigits, "0")
	if len(fracDigits) > MaxDecimalPlaces {
		return decimal.Decimal{}, fmt.Errorf("%w: %d casas", ErrTooManyDecimals, len(fracDigits))
	}
	intDigits = strings.TrimLeft(intDigits, "0")
	if len(intDigits) > MaxIntegerDigits {
		return decimal.Decimal{}, fmt.Errorf("%w: %d dígitos inteiros, máximo %d",
			ErrOutOfRange, len(intDigits), MaxIntegerDigits)
	}
	if intDigits == "" {
		intDigits = "0"
	}
	text := intDigits
	if fracDigits != "" {
		text += "." + fracDigits
	}
	d, err := decimal.NewFromString(text)
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("%w: %v", ErrInvalidAmount, err)
	}
	if a.negative && !d.IsZero() {
		d = d.Neg()
	}
	return d, nil
}

// ParseDecimal lê um valor monetário em texto, sem arredondar e sem adivinhar.
//
// Aceita milhar com ponto, vírgula, espaço ou espaço inseparável; símbolo ou sigla de moeda antes
// ou depois do número; negativo com menos à esquerda ou à direita (inclusive os sinais Unicode),
// entre parênteses ou com sufixo D/DB (débito); positivo com "+" ou sufixo C/CR (crédito).
//
// style é "br", "us" ou vazio. O estilo só decide o caso realmente ambíguo: um único separador
// seguido de exatamente três dígitos ("1.234", "12,345"). Nesse caso, com estilo vazio o
// resultado é ErrAmbiguousAmount. Valores cujos separadores admitem uma única leitura
// ("1.234,56", "1234.56", "0,5") são lidos por ela qualquer que seja o estilo — é o que permite
// uma coluna de XLSX misturar número bruto ("1234.56") e texto ("1.234,56").
//
// Célula vazia, "-", "--", "n/a" e "R$ -" devolvem ErrEmptyValue: ausência nunca vira zero.
// Mais de 6 casas decimais significativas devolvem ErrTooManyDecimals (zeros à direita não contam);
// mais de 14 dígitos inteiros devolvem ErrOutOfRange. Notação científica, porcentagem e texto
// devolvem ErrInvalidAmount.
func ParseDecimal(raw string, style string) (decimal.Decimal, error) {
	scanned, err := scanAmount(raw)
	if err != nil {
		return decimal.Decimal{}, err
	}
	return scanned.resolve(style)
}

// DetectDecimalStyle decide o estilo decimal de uma coluna inteira.
//
// Basta um valor inequívoco para fixar o estilo ("1.234,56" e "12,5" fixam "br"; "1,234.56" e
// "1234.56" fixam "us"). ambiguous é verdadeiro quando há valores inequívocos dos dois estilos
// ou quando existe valor ambíguo ("1.234") e nenhum valor da coluna o resolve. Coluna só de
// inteiros sem separador devolve estilo vazio e ambiguous falso: qualquer estilo a lê igual.
func DetectDecimalStyle(samples []string) (style string, ambiguous bool) {
	var br, us, undecided bool
	for _, sample := range samples {
		scanned, err := scanAmount(sample)
		if err != nil {
			continue
		}
		switch {
		case scanned.shape == shapeAmbiguous:
			undecided = true
		case scanned.implied == StyleBR:
			br = true
		case scanned.implied == StyleUS:
			us = true
		}
	}
	switch {
	case br && us:
		return "", true
	case br:
		return StyleBR, false
	case us:
		return StyleUS, false
	default:
		return "", undecided
	}
}

// FormatAmount escreve o valor com exatamente seis casas, ponto decimal e sem notação científica,
// no formato de NUMERIC(20,6). Os valores produzidos por este pacote nunca têm mais de seis casas,
// de modo que a escrita não arredonda.
func FormatAmount(d decimal.Decimal) string {
	return d.StringFixed(MaxDecimalPlaces)
}
