package normalize

import (
	"errors"
	"math/rand"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

func dec(t *testing.T, text string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(text)
	if err != nil {
		t.Fatalf("decimal de teste inválido %q: %v", text, err)
	}
	return d
}

func TestParseDecimalAceita(t *testing.T) {
	cases := []struct {
		raw   string
		style string
		want  string
	}{
		// Estilo brasileiro e americano, com e sem estilo informado.
		{"1.234,56", StyleBR, "1234.56"},
		{"1.234,56", "", "1234.56"},
		{"1.234,56", StyleUS, "1234.56"},
		{"1,234.56", StyleUS, "1234.56"},
		{"1,234.56", "", "1234.56"},
		{"1,234.56", StyleBR, "1234.56"},
		{"1234,56", "", "1234.56"},
		{"1234,56", StyleBR, "1234.56"},
		{"1234.56", "", "1234.56"},
		{"1234.56", StyleUS, "1234.56"},
		{"1234.56", StyleBR, "1234.56"},
		{"1.234.567,89", "", "1234567.89"},
		{"1,234,567.89", "", "1234567.89"},
		{"1.234.567", "", "1234567"},
		{"1,234,567", "", "1234567"},
		{"12,5", "", "12.5"},
		{"1.23", "", "1.23"},
		{"1.2345", "", "1.2345"},
		{"0.123", "", "0.123"},
		{"0,123", "", "0.123"},
		{"1234.567", "", "1234.567"},
		{",5", "", "0.5"},
		{".5", "", "0.5"},
		{"007,50", "", "7.5"},

		// Espaço e espaço inseparável como milhar.
		{"1 234,56", "", "1234.56"},
		{"1\u00a0234,56", "", "1234.56"},
		{"1\u202f234,56", "", "1234.56"},
		{"1 234 567.89", "", "1234567.89"},
		{"1 234", "", "1234"},
		{"  1.234,56  ", "", "1234.56"},

		// Moeda.
		{"R$ 1.234,56", "", "1234.56"},
		{"R$1.234,56", "", "1234.56"},
		{"r$ 1.234,56", "", "1234.56"},
		{"BRL 1.234,56", "", "1234.56"},
		{"1.234,56 BRL", "", "1234.56"},
		{"US$ 1,234.56", "", "1234.56"},
		{"USD 10.50", "", "10.5"},
		{"10.50 USD", "", "10.5"},
		{"€ 10,50", "", "10.5"},
		{"$ 10.50", "", "10.5"},

		// Negativos em todas as grafias.
		{"-1.234,56", "", "-1234.56"},
		{"1.234,56-", "", "-1234.56"},
		{"(1.234,56)", "", "-1234.56"},
		{"\u22121.234,56", "", "-1234.56"},
		{"\u20131.234,56", "", "-1234.56"},
		{"\u20141.234,56", "", "-1234.56"},
		{"- 1.234,56", "", "-1234.56"},
		{"R$ -1.234,56", "", "-1234.56"},
		{"-R$ 1.234,56", "", "-1234.56"},
		{"(R$ 1.234,56)", "", "-1234.56"},
		{"R$ (1.234,56)", "", "-1234.56"},
		{"R$ 1.234,56-", "", "-1234.56"},
		{"-1234.56", StyleUS, "-1234.56"},

		// Sufixos de débito e crédito.
		{"1.234,56 D", "", "-1234.56"},
		{"1.234,56D", "", "-1234.56"},
		{"1.234,56 d", "", "-1234.56"},
		{"1.234,56 C", "", "1234.56"},
		{"1.234,56C", "", "1234.56"},
		{"100 DB", "", "-100"},
		{"100DB", "", "-100"},
		{"100 CR", "", "100"},
		{"100CR", "", "100"},
		{"-100 D", "", "-100"},
		{"+100 C", "", "100"},
		{"R$ 100,00 D", "", "-100"},
		{"+1.234,56", "", "1234.56"},
		{"+ 10", "", "10"},

		// Ambiguidade resolvida pelo estilo.
		{"1.234", StyleBR, "1234"},
		{"1.234", StyleUS, "1.234"},
		{"1,234", StyleBR, "1.234"},
		{"1,234", StyleUS, "1234"},
		{"12,345", StyleBR, "12.345"},
		{"12,345", StyleUS, "12345"},
		{"123.456", StyleBR, "123456"},
		{"123.456", StyleUS, "123.456"},
		{"-1.234", StyleBR, "-1234"},

		// Números brutos de XLSX.
		{"1234", StyleUS, "1234"},
		{"0.1", StyleUS, "0.1"},
		{"1234.5", StyleUS, "1234.5"},
		{"1234", "", "1234"},

		// Bordas de NUMERIC(20,6).
		{"0,000001", "", "0.000001"},
		{"0.000001", StyleUS, "0.000001"},
		{"99999999999999,999999", "", "99999999999999.999999"},
		{"99999999999999.999999", StyleUS, "99999999999999.999999"},
		{"99.999.999.999.999,999999", "", "99999999999999.999999"},
		{"-99999999999999,999999", "", "-99999999999999.999999"},
		{"00099999999999999,5", "", "99999999999999.5"},

		// Zeros à direita não são casas excedentes.
		{"1,2300000", "", "1.23"},
		{"1.2300000", StyleUS, "1.23"},
		{"1,1234560000", "", "1.123456"},
		{"0", "", "0"},
		{"0,00", "", "0"},
		{"-0,00", "", "0"},
		{"0,0000000", "", "0"},
	}
	for _, c := range cases {
		got, err := ParseDecimal(c.raw, c.style)
		if err != nil {
			t.Errorf("ParseDecimal(%q, %q): erro inesperado: %v", c.raw, c.style, err)
			continue
		}
		if want := dec(t, c.want); !got.Equal(want) {
			t.Errorf("ParseDecimal(%q, %q) = %s, esperado %s", c.raw, c.style, got, want)
		}
		if got.IsZero() && got.IsNegative() {
			t.Errorf("ParseDecimal(%q, %q) devolveu zero negativo", c.raw, c.style)
		}
	}
}

func TestParseDecimalRecusa(t *testing.T) {
	cases := []struct {
		raw   string
		style string
		want  error
	}{
		// Ausência nunca é zero.
		{"", "", ErrEmptyValue},
		{"   ", "", ErrEmptyValue},
		{"\u00a0", "", ErrEmptyValue},
		{"-", "", ErrEmptyValue},
		{"--", "", ErrEmptyValue},
		{"\u2014", "", ErrEmptyValue},
		{"n/a", "", ErrEmptyValue},
		{"N/A", "", ErrEmptyValue},
		{"R$ -", "", ErrEmptyValue},
		{"R$", "", ErrEmptyValue},

		// Ambiguidade real sem estilo.
		{"1.234", "", ErrAmbiguousAmount},
		{"1,234", "", ErrAmbiguousAmount},
		{"12.345", "", ErrAmbiguousAmount},
		{"123,456", "", ErrAmbiguousAmount},
		{"R$ 1.234", "", ErrAmbiguousAmount},
		{"-1.234", "", ErrAmbiguousAmount},
		{"(1,234)", "", ErrAmbiguousAmount},

		// Precisão: nunca arredonda.
		{"0,0000001", "", ErrTooManyDecimals},
		{"1.2345678", "", ErrTooManyDecimals},
		{"1.2345678", StyleUS, ErrTooManyDecimals},
		{"1,2345671", StyleBR, ErrTooManyDecimals},
		{"1.234,5678901", "", ErrTooManyDecimals},
		{"0.00000010", StyleUS, ErrTooManyDecimals},

		// Faixa.
		{"100000000000000", "", ErrOutOfRange},
		{"100.000.000.000.000,00", "", ErrOutOfRange},
		{"999999999999999.9", "", ErrOutOfRange},
		{"-100000000000000", "", ErrOutOfRange},

		// Notação científica, porcentagem, texto e formatos mistos.
		{"1e5", "", ErrInvalidAmount},
		{"1E5", "", ErrInvalidAmount},
		{"1,5e3", "", ErrInvalidAmount},
		{"1.5E-3", StyleUS, ErrInvalidAmount},
		{"12%", "", ErrInvalidAmount},
		{"12,5 %", "", ErrInvalidAmount},
		{"abc", "", ErrInvalidAmount},
		{"NaN", "", ErrInvalidAmount},
		{"Infinity", "", ErrInvalidAmount},
		{"0x10", "", ErrInvalidAmount},
		{"1.2.3,4,5", "", ErrInvalidAmount},
		{"1,23,456.78", "", ErrInvalidAmount},
		{"1.234,56.78", "", ErrInvalidAmount},
		{"1.234,5.6", "", ErrInvalidAmount},
		{"12..5", "", ErrInvalidAmount},
		{"1.23.456", "", ErrInvalidAmount},
		{"01.234.567", "", ErrInvalidAmount},
		{"5,", "", ErrInvalidAmount},
		{"5.", "", ErrInvalidAmount},
		{"1 23,45", "", ErrInvalidAmount},
		{"1  234,56", "", ErrInvalidAmount},
		{"1 2345", "", ErrInvalidAmount},
		{"1'234.56", "", ErrInvalidAmount},
		{"--5", "", ErrInvalidAmount},
		{"-5-", "", ErrInvalidAmount},
		{"(-5)", "", ErrInvalidAmount},
		{"(5", "", ErrInvalidAmount},
		{"5)", "", ErrInvalidAmount},
		{"()", "", ErrInvalidAmount},
		{"-100 C", "", ErrInvalidAmount},
		{"+100 D", "", ErrInvalidAmount},
		{"(100) C", "", ErrInvalidAmount},
		{"R$ US$ 5", "", ErrInvalidAmount},
		{"C", "", ErrInvalidAmount},
		{"+", "", ErrInvalidAmount},
		{"10/12/2026", "", ErrInvalidAmount},
		{"2026-12-31", "", ErrInvalidAmount},
		{strings.Repeat("1", 300), "", ErrInvalidAmount},
		{"1,5", "pt", ErrInvalidAmount},
	}
	for _, c := range cases {
		got, err := ParseDecimal(c.raw, c.style)
		if !errors.Is(err, c.want) {
			t.Errorf("ParseDecimal(%q, %q) = (%s, %v), esperado erro %v", c.raw, c.style, got, err, c.want)
		}
	}
}

func TestDetectDecimalStyle(t *testing.T) {
	cases := []struct {
		samples   []string
		style     string
		ambiguous bool
	}{
		{[]string{"1.234,56", "10,00"}, StyleBR, false},
		{[]string{"1.234", "2.500", "12,5"}, StyleBR, false},
		{[]string{"1.234", "1.234.567"}, StyleBR, false},
		{[]string{"1,234.56"}, StyleUS, false},
		{[]string{"1234.56", "1234", "0.1"}, StyleUS, false},
		{[]string{"1,234", "0.5"}, StyleUS, false},
		{[]string{"1.234", "2.500"}, "", true},
		{[]string{"1.234", "100"}, "", true},
		{[]string{"1.234,56", "1,234.56"}, "", true},
		{[]string{"100", "200", "-3"}, "", false},
		{[]string{"abc", "", "-", "1 234,56"}, StyleBR, false},
		{[]string{"R$ 1.234,56", "R$ 10,00 D"}, StyleBR, false},
		{nil, "", false},
		{[]string{"", "abc"}, "", false},
	}
	for _, c := range cases {
		style, ambiguous := DetectDecimalStyle(c.samples)
		if style != c.style || ambiguous != c.ambiguous {
			t.Errorf("DetectDecimalStyle(%q) = (%q, %v), esperado (%q, %v)", c.samples, style, ambiguous, c.style, c.ambiguous)
		}
	}
}

func TestFormatAmount(t *testing.T) {
	cases := []struct {
		value decimal.Decimal
		want  string
	}{
		{decimal.Zero, "0.000000"},
		{dec(t, "0.000001"), "0.000001"},
		{decimal.New(1, -6), "0.000001"},
		{dec(t, "1234.56"), "1234.560000"},
		{dec(t, "-1234.56"), "-1234.560000"},
		{dec(t, "99999999999999.999999"), "99999999999999.999999"},
		{decimal.New(1, 13), "10000000000000.000000"},
		{decimal.New(5, 0), "5.000000"},
		{dec(t, "1E+3"), "1000.000000"},
		{dec(t, "1E-6"), "0.000001"},
	}
	for _, c := range cases {
		got := FormatAmount(c.value)
		if got != c.want {
			t.Errorf("FormatAmount(%s) = %q, esperado %q", c.value, got, c.want)
		}
		if strings.ContainsAny(got, "eE") {
			t.Errorf("FormatAmount(%s) = %q usa notação científica", c.value, got)
		}
	}
}

// Dez parcelas de 0,10 somam exatamente 1: a prova de que não há ponto flutuante no caminho.
func TestSomaDecimalExata(t *testing.T) {
	sum := decimal.Zero
	for i := 0; i < 10; i++ {
		part, err := ParseDecimal("0,10", StyleBR)
		if err != nil {
			t.Fatal(err)
		}
		sum = sum.Add(part)
	}
	if !sum.Equal(decimal.New(1, 0)) {
		t.Fatalf("soma de dez vezes 0,10 = %s, esperado exatamente 1", sum)
	}
	if got := FormatAmount(sum); got != "1.000000" {
		t.Fatalf("FormatAmount(soma) = %q, esperado \"1.000000\"", got)
	}

	// Mil lançamentos de um centavo de milionésimo e a volta a zero.
	smallest := dec(t, "0.000001")
	total := decimal.Zero
	for i := 0; i < 1000; i++ {
		total = total.Add(smallest)
	}
	if got := FormatAmount(total); got != "0.001000" {
		t.Fatalf("mil vezes 0.000001 = %q, esperado \"0.001000\"", got)
	}
	largest, err := ParseDecimal("99.999.999.999.999,999999", StyleBR)
	if err != nil {
		t.Fatal(err)
	}
	if got := FormatAmount(largest.Sub(smallest)); got != "99999999999999.999998" {
		t.Fatalf("maior valor menos 0.000001 = %q", got)
	}
}

func groupThousands(digits string, sep string) string {
	var parts []string
	for len(digits) > 3 {
		parts = append([]string{digits[len(digits)-3:]}, parts...)
		digits = digits[:len(digits)-3]
	}
	return strings.Join(append([]string{digits}, parts...), sep)
}

// formatStyled escreve o valor com separador de milhar, no estilo pedido.
func formatStyled(negative bool, intDigits, fracDigits, style string) string {
	thousands, decimalSep := ".", ","
	if style == StyleUS {
		thousands, decimalSep = ",", "."
	}
	text := groupThousands(intDigits, thousands)
	if fracDigits != "" {
		text += decimalSep + fracDigits
	}
	if negative {
		text = "-" + text
	}
	return text
}

// Propriedade: para qualquer valor dentro da faixa, ler a escrita brasileira ou a americana
// devolve exatamente o valor original.
func TestPropriedadeIdaEVolta(t *testing.T) {
	random := rand.New(rand.NewSource(20261222))
	digit := func(first bool) byte {
		if first {
			return byte('1' + random.Intn(9))
		}
		return byte('0' + random.Intn(10))
	}
	for i := 0; i < 5000; i++ {
		intLen := 1 + random.Intn(MaxIntegerDigits)
		fracLen := random.Intn(MaxDecimalPlaces + 1)
		intDigits := make([]byte, intLen)
		for j := range intDigits {
			intDigits[j] = digit(j == 0 && intLen > 1)
		}
		fracDigits := make([]byte, fracLen)
		for j := range fracDigits {
			fracDigits[j] = digit(false)
		}
		negative := random.Intn(2) == 1

		canonical := string(intDigits)
		if fracLen > 0 {
			canonical += "." + string(fracDigits)
		}
		if negative {
			canonical = "-" + canonical
		}
		want := dec(t, canonical)

		for _, style := range []string{StyleBR, StyleUS} {
			written := formatStyled(negative, string(intDigits), string(fracDigits), style)
			got, err := ParseDecimal(written, style)
			if err != nil {
				t.Fatalf("ParseDecimal(%q, %q): %v (valor %s)", written, style, err, canonical)
			}
			if !got.Equal(want) {
				t.Fatalf("ParseDecimal(%q, %q) = %s, esperado %s", written, style, got, want)
			}
			again, err := ParseDecimal(FormatAmount(got), StyleUS)
			if err != nil || !again.Equal(want) {
				t.Fatalf("FormatAmount não é reversível para %s: %q → (%s, %v)", canonical, FormatAmount(got), again, err)
			}
		}
	}
}
