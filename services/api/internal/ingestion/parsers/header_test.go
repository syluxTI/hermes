package parsers

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestCellClassifiers(t *testing.T) {
	for _, s := range []string{"1", "-1", "1.234,56", "1,234.56", "R$ 1.234,56", "-R$ 5,00", "(12,30)", "100,00 D", "250,00C", "15%", "0001", "12345-6", "1 234,56", "+3", "US$ 10.00"} {
		if !numberLike(s) {
			t.Errorf("numberLike(%q) deveria ser verdadeiro", s)
		}
	}
	for _, s := range []string{"", "abc", "A-1", "Valor", "12a", "D", "CR", "01/12/2026", "R$", "-"} {
		if numberLike(s) {
			t.Errorf("numberLike(%q) deveria ser falso", s)
		}
	}
	for _, s := range []string{"01/12/2026", "1/2/26", "2026-12-31", "31.12.2026", "31-12-2026", "01/12", "2026-12-31T14:30:00", "31/12/2026 14:30", "2026-12-31T14:30:00.123Z", "2026-12-31 14:30:00-03:00"} {
		if !dateLike(s) {
			t.Errorf("dateLike(%q) deveria ser verdadeiro", s)
		}
	}
	for _, s := range []string{"", "abc", "2026", "12345-6", "01/12/2026 a 31/12/2026", "Período: 01/12/2026"} {
		if dateLike(s) {
			t.Errorf("dateLike(%q) deveria ser falso", s)
		}
	}
	for _, s := range []string{"Data", "Crédito (R$)", "Saldo em 31/12", "A-1", "Docto."} {
		if !textLike(s) {
			t.Errorf("textLike(%q) deveria ser verdadeiro", s)
		}
	}
}

func TestDetectHeaderRow(t *testing.T) {
	cases := []struct {
		name string
		rows [][]string
		want int
	}{
		{"cabeçalho na primeira linha", [][]string{
			{"Data", "Histórico", "Valor"}, {"01/12/2026", "PIX", "10,00"}, {"02/12/2026", "TED", "20,00"},
		}, 0},
		{"sem cabeçalho", [][]string{
			{"01/12/2026", "PIX", "10,00"}, {"02/12/2026", "TED", "20,00"},
		}, -1},
		{"só texto, sem dados", [][]string{
			{"Nome", "Cidade"}, {"Ana", "Recife"}, {"Bia", "Natal"},
		}, -1},
		{"preâmbulo de uma célula", [][]string{
			{"Banco X"}, {"Extrato"}, {"Data", "Histórico", "Valor"}, {"01/12/2026", "PIX", "10,00"},
		}, 2},
		{"par do preâmbulo perde para o cabeçalho real", [][]string{
			{"Agência", "Conta"}, {"0001", "12345-6"},
			{"Data", "Histórico", "Valor"}, {"01/12/2026", "PIX", "10,00"}, {"02/12/2026", "TED", "20,00"},
		}, 2},
		{"preâmbulo largo perde para o cabeçalho real", [][]string{
			{"Banco", "Agência", "Conta", "Titular", "Período"}, {"001", "1234", "5678-9", "FULANO", "01/12 a 31/12"},
			{"Data", "Histórico", "Docto", "Crédito", "Débito", "Saldo"},
			{"01/12/2026", "PIX", "1", "10,00", "", "10,00"}, {"02/12/2026", "TED", "2", "", "5,00", "5,00"}, {"03/12/2026", "DOC", "3", "", "1,00", "4,00"},
		}, 2},
		{"linha de dados com muito texto não desbanca o cabeçalho", [][]string{
			{"Data", "Tipo", "Origem", "Destino", "Canal", "Status", "Valor"},
			{"01/12", "PIX", "JOAO", "LOJA", "APP", "OK", "10,00"},
			{"02/12", "PIX", "ANA", "LOJA", "APP", "OK", "20,00"},
			{"03/12", "PIX", "BIA", "LOJA", "APP", "OK", "30,00"},
		}, 0},
		{"cabeçalho com colunas finais vazias nos dados", [][]string{
			{"Data", "Histórico", "Valor", "Observação"}, {"01/12/2026", "PIX", "10,00"}, {"02/12/2026", "TED", "20,00"},
		}, 0},
		{"só cabeçalho", [][]string{{"Data", "Histórico", "Valor"}}, 0},
		{"preâmbulo e só cabeçalho", [][]string{{"Banco X"}, {"Data", "Histórico", "Valor"}}, 1},
		{"uma coluna", [][]string{{"Valor"}, {"10"}, {"20"}}, -1},
		{"vazio", nil, -1},
	}
	for _, tc := range cases {
		if got := detectHeaderRow(tc.rows); got != tc.want {
			t.Errorf("%s: veio %d, esperado %d", tc.name, got, tc.want)
		}
	}
}

func TestNumberConversion(t *testing.T) {
	floats := []struct {
		in   float64
		want string
	}{
		{1234.56, "1234.56"},
		{1234.5600000000001, "1234.56"},
		{0.1 + 0.2, "0.3"},
		{0.01, "0.01"},
		{-0.01, "-0.01"},
		{123456789012.345, "123456789012.345"}, // 15 dígitos significativos
		{1234567890123.45, "1234567890123.45"},
		{12.345678, "12.345678"},
		{1e21, "1000000000000000000000"},
		{1.5e-7, "0.00000015"},
		{100, "100"},
		{0, "0"},
		{-2500000, "-2500000"},
		{4.35 * 100, "435"}, // 434.99999999999994 no double
	}
	for _, tc := range floats {
		d, ok := numberFromFloat(tc.in)
		if !ok || plainDecimal(d) != tc.want {
			t.Errorf("numberFromFloat(%v) = %q, esperado %q", tc.in, plainDecimal(d), tc.want)
		}
	}
	texts := []struct{ in, want string }{
		{"1234.5600000000001", "1234.56"},
		{"0.30000000000000004", "0.3"},
		{"1.2E-05", "0.000012"},
		{"1.5E+3", "1500"},
		{"-99999999999999.98", "-100000000000000"},       // 16 dígitos: além do que o Excel garante
		{"12345678901234567890", "12345678901234567890"}, // literal inteiro é preservado
		{"00042", "42"},
		{" 7 ", "7"},
	}
	for _, tc := range texts {
		d, ok := numberFromText(tc.in)
		if !ok || plainDecimal(d) != tc.want {
			t.Errorf("numberFromText(%q) = %q (ok=%v), esperado %q", tc.in, plainDecimal(d), ok, tc.want)
		}
	}
	for _, bad := range []string{"", "abc", "1,5", "1E999999999", "1E-999999", "0x10", "--1"} {
		if _, ok := numberFromText(bad); ok {
			t.Errorf("numberFromText(%q) deveria falhar", bad)
		}
	}
}

func TestSerialToISO(t *testing.T) {
	cases := []struct {
		serial   string
		date1904 bool
		want     string
	}{
		{"46387", false, "2026-12-31"},
		{"46387.604166666664", false, "2026-12-31T14:30:00"},
		{"46387.5", false, "2026-12-31T12:00:00"},
		{"46387.999999999", false, "2027-01-01"}, // ruído que arredonda para a meia-noite seguinte
		{"46387.000011574", false, "2026-12-31T00:00:01"},
		{"46387.0000125", false, "2026-12-31T00:00:01.080"},
		{"1", false, "1900-01-01"},
		{"59", false, "1900-02-28"},
		{"61", false, "1900-03-01"},
		{"36526", false, "2000-01-01"},
		{"0.5", false, "12:00:00"},
		{"0.385416666666667", false, "09:15:00"},
		{"44925", true, "2026-12-31"},
		{"0", true, "1904-01-01"},
		{"0.75", true, "18:00:00"},
		{"2958465", false, "9999-12-31"},
	}
	for _, tc := range cases {
		got, ok := serialToISO(decimal.RequireFromString(tc.serial), tc.date1904)
		if !ok || got != tc.want {
			t.Errorf("serialToISO(%s, 1904=%v) = %q (ok=%v), esperado %q", tc.serial, tc.date1904, got, ok, tc.want)
		}
	}
	for _, bad := range []string{"-1", "0", "60", "60.5", "2958467", "1e9"} {
		if got, ok := serialToISO(decimal.RequireFromString(bad), false); ok {
			t.Errorf("serialToISO(%s) deveria falhar, veio %q", bad, got)
		}
	}
}

func TestDateFormatCode(t *testing.T) {
	for _, code := range []string{"dd/mm/yyyy", "DD/MM/YYYY HH:MM:SS", "m/d/yy", "yyyy-mm-dd", "h:mm AM/PM", "[$-416]d \"de\" mmmm \"de\" yyyy", "mm:ss.0", "[$-F800]dddd, mmmm dd, yyyy", "d-mmm-yy;@", "yyyy\\-mm\\-dd"} {
		if !dateFormatCode(code) {
			t.Errorf("dateFormatCode(%q) deveria ser verdadeiro", code)
		}
	}
	for _, code := range []string{"", "General", "GENERAL", "0", "0.00", "#,##0.00", "#,##0.00_);[Red](#,##0.00)", "0%", "0.00E+00", "@", "\"R$\" #,##0.00", "#,##0.00 \"dias\"", "[h]:mm:ss", "[mm]:ss", "# ?/?", "[Red]0.00", "_-* #,##0.00_-;-* #,##0.00_-", "General;-General", "0 \"meses\""} {
		if dateFormatCode(code) {
			t.Errorf("dateFormatCode(%q) deveria ser falso", code)
		}
	}
	for _, id := range []int{14, 15, 22, 27, 36, 45, 47, 50, 58} {
		if !builtinDateFormat(id) {
			t.Errorf("builtinDateFormat(%d) deveria ser verdadeiro", id)
		}
	}
	for _, id := range []int{0, 1, 2, 4, 9, 10, 11, 13, 23, 37, 44, 46, 48, 49, 164} {
		if builtinDateFormat(id) {
			t.Errorf("builtinDateFormat(%d) deveria ser falso", id)
		}
	}
}

func TestCleanCell(t *testing.T) {
	cases := map[string]string{
		"  abc  ":             "abc",
		"\uFEFFabc":           "abc",
		"a\x00b\x07c":         "abc",
		"\u00a0 valor \u00a0": "valor",
		"linha1\r\nlinha2":    "linha1\nlinha2",
		"a\tb":                "a\tb",
		"1.234,56":            "1.234,56",
		"São João":            "São João",
		"\t\n":                "",
	}
	for in, want := range cases {
		if got := cleanCell(in); got != want {
			t.Errorf("cleanCell(%q) = %q, esperado %q", in, got, want)
		}
	}
}

func TestMergeIndex(t *testing.T) {
	var m mergeIndex
	m.add(1, 1, 1, 5)   // linha
	m.add(3, 100, 2, 2) // intervalo alto
	m.add(7, 7, 7, 7)   // célula única: ignorada
	m.add(10, 9, 4, 3)  // invertido
	if m.count != 3 {
		t.Fatalf("count = %d", m.count)
	}
	checks := []struct {
		row, col int
		want     bool
	}{
		{1, 1, false}, {1, 2, true}, {1, 5, true}, {1, 6, false},
		{3, 2, false}, {4, 2, true}, {100, 2, true}, {101, 2, false},
		{7, 7, false}, {9, 3, false}, {9, 4, true}, {10, 3, true}, {10, 4, true},
	}
	for _, c := range checks {
		if got := m.covered(c.row, c.col); got != c.want {
			t.Errorf("covered(%d,%d) = %v, esperado %v", c.row, c.col, got, c.want)
		}
	}
}
