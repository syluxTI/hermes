package normalize

import (
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
)

var testNow = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

func bankOptions() Options {
	return Options{Target: model.TargetBankStatement, Now: testNow}
}

func txOptions() Options {
	return Options{Target: model.TargetTransactions, Now: testNow}
}

func columns(pairs ...any) map[model.Field]int {
	out := make(map[model.Field]int)
	for i := 0; i < len(pairs); i += 2 {
		out[pairs[i].(model.Field)] = pairs[i+1].(int)
	}
	return out
}

func findIssue(list []model.Issue, code string) *model.Issue {
	for i := range list {
		if list[i].Code == code {
			return &list[i]
		}
	}
	return nil
}

func hasError(list []model.Issue) bool {
	for _, issue := range list {
		if issue.Severity == model.SeverityError {
			return true
		}
	}
	return false
}

// expectIssue confere que o problema existe, com a severidade e o campo esperados.
func expectIssue(t *testing.T, name string, list []model.Issue, code string, severity model.Severity, field model.Field) {
	t.Helper()
	var issue *model.Issue
	for i := range list {
		if list[i].Code == code && list[i].Field == field {
			issue = &list[i]
			break
		}
	}
	if issue == nil {
		t.Errorf("%s: esperado problema %q no campo %q, obtidos %+v", name, code, field, list)
		return
	}
	if issue.Severity != severity {
		t.Errorf("%s: problema %q com severidade %s, esperado %s", name, code, issue.Severity, severity)
	}
	if strings.TrimSpace(issue.Message) == "" {
		t.Errorf("%s: problema %q sem mensagem", name, code)
	}
}

func expectNoIssues(t *testing.T, name string, list []model.Issue) {
	t.Helper()
	if len(list) != 0 {
		t.Errorf("%s: problemas inesperados: %+v", name, list)
	}
}

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func TestRowExtratoComSinal(t *testing.T) {
	m := model.Mapping{
		HeaderRow: 0,
		Columns: columns(model.FieldOccurredAt, 0, model.FieldDescription, 1, model.FieldDocumentNumber, 2,
			model.FieldAmount, 3, model.FieldBalanceAfter, 4),
		AmountMode: model.AmountSigned,
	}
	got, issues := Row([]string{"15/12/2026", "  PIX  ENVIADO\tJOÃO \u0000DA SILVA ", "000123", "-1.234,56", "-10.000,00"}, m, bankOptions())
	expectNoIssues(t, "extrato", issues)
	if got.Target != model.TargetBankStatement || got.OccurredAt != "2026-12-15T03:00:00Z" || got.CompetenceDate != "2026-12-15" {
		t.Errorf("datas: %+v", got)
	}
	if got.Direction != DirectionOutflow || got.Amount != "1234.560000" || got.Currency != "BRL" {
		t.Errorf("valor: %+v", got)
	}
	if str(got.BalanceAfter) != "-10000.000000" {
		t.Errorf("saldo mantém o sinal: %s", str(got.BalanceAfter))
	}
	if got.Description != "PIX ENVIADO JOÃO DA SILVA" || str(got.DocumentNumber) != "000123" {
		t.Errorf("textos: %q %q", got.Description, str(got.DocumentNumber))
	}
	if got.Kind != "" || got.Status != "" || got.NetAmount != nil || got.SettledAt != nil {
		t.Errorf("campos de transação não pertencem ao extrato: %+v", got)
	}

	credit, issues := Row([]string{"15/12/2026", "TED", "", "R$ 500,00", ""}, m, bankOptions())
	expectNoIssues(t, "crédito", issues)
	if credit.Direction != DirectionInflow || credit.Amount != "500.000000" || credit.BalanceAfter != nil || credit.DocumentNumber != nil {
		t.Errorf("crédito: %+v", credit)
	}
}

func TestRowFusoEViradaDeDia(t *testing.T) {
	m := model.Mapping{Columns: columns(model.FieldOccurredAt, 0, model.FieldAmount, 1), AmountMode: model.AmountSigned, HeaderRow: -1}
	cases := []struct {
		name       string
		raw        string
		timezone   string
		occurredAt string
		competence string
	}{
		{"meia-noite local", "15/12/2026", "", "2026-12-15T03:00:00Z", "2026-12-15"},
		{"23:30 em São Paulo já é o dia seguinte em UTC", "15/12/2026 23:30", "", "2026-12-16T02:30:00Z", "2026-12-15"},
		{"instante em UTC que ainda é o dia anterior em São Paulo", "2026-12-16T01:00:00Z", "", "2026-12-16T01:00:00Z", "2026-12-15"},
		{"fuso explícito do arquivo", "2026-12-15T23:30:00-03:00", "UTC", "2026-12-16T02:30:00Z", "2026-12-16"},
		{"fuso do mapeamento", "15/12/2026", "America/Manaus", "2026-12-15T04:00:00Z", "2026-12-15"},
		{"fuso UTC", "15/12/2026", "UTC", "2026-12-15T00:00:00Z", "2026-12-15"},
		{"fração de segundo", "2026-12-15T10:00:00.5", "UTC", "2026-12-15T10:00:00.5Z", "2026-12-15"},
		// Em 04/11/2018 o horário de verão começou à meia-noite em São Paulo: 00:00 não existiu.
		{"meia-noite inexistente", "2018-11-04", "", "", "2018-11-04"},
	}
	for _, c := range cases {
		mapping := m
		mapping.Timezone = c.timezone
		got, issues := Row([]string{c.raw, "10,00"}, mapping, bankOptions())
		expectNoIssues(t, c.name, issues)
		if c.occurredAt != "" && got.OccurredAt != c.occurredAt {
			t.Errorf("%s: OccurredAt = %q, esperado %q", c.name, got.OccurredAt, c.occurredAt)
		}
		if got.CompetenceDate != c.competence {
			t.Errorf("%s: CompetenceDate = %q, esperado %q", c.name, got.CompetenceDate, c.competence)
		}
		if _, err := time.Parse(time.RFC3339, got.OccurredAt); err != nil || !strings.HasSuffix(got.OccurredAt, "Z") {
			t.Errorf("%s: OccurredAt %q não é RFC 3339 em UTC", c.name, got.OccurredAt)
		}
	}
}

func TestRowDatas(t *testing.T) {
	m := model.Mapping{Columns: columns(model.FieldOccurredAt, 0, model.FieldAmount, 1), AmountMode: model.AmountSigned, HeaderRow: -1}
	cases := []struct {
		name     string
		raw      string
		format   string
		code     string // vazio: nenhum problema
		severity model.Severity
	}{
		{"válida", "22/12/2026", "", "", ""},
		{"amanhã ainda é aceita", "23/12/2026", "", "", ""},
		{"futura", "25/12/2026", "", model.CodeFutureDate, model.SeverityWarning},
		{"muito futura", "2030-01-01", "", model.CodeFutureDate, model.SeverityWarning},
		{"primeiro dia aceito", "01/01/1990", "", "", ""},
		{"anterior a 1990", "31/12/1989", "", model.CodeInvalidDate, model.SeverityError},
		{"impossível", "31/02/2026", "", model.CodeInvalidDate, model.SeverityError},
		{"mês 13", "2026-13-01", "", model.CodeInvalidDate, model.SeverityError},
		{"texto", "TOTAL", "", model.CodeInvalidDate, model.SeverityError},
		{"ambígua sem formato", "01/02/2026", "", model.CodeAmbiguousDate, model.SeverityError},
		{"ambígua com formato", "01/02/2026", DateDMY, "", ""},
		{"vazia", "", "", model.CodeRequired, model.SeverityError},
		{"traço", "-", "", model.CodeRequired, model.SeverityError},
	}
	for _, c := range cases {
		mapping := m
		mapping.DateFormat = c.format
		got, issues := Row([]string{c.raw, "10,00"}, mapping, bankOptions())
		if c.code == "" {
			expectNoIssues(t, c.name, issues)
			continue
		}
		expectIssue(t, c.name, issues, c.code, c.severity, model.FieldOccurredAt)
		if c.severity == model.SeverityError && (got.OccurredAt != "" || got.CompetenceDate != "") {
			t.Errorf("%s: data inválida não pode deixar data no registro: %+v", c.name, got)
		}
		if c.severity == model.SeverityWarning && got.OccurredAt == "" {
			t.Errorf("%s: aviso não pode apagar a data", c.name)
		}
	}

	bad := m
	bad.Timezone = "Marte/Olympus"
	_, issues := Row([]string{"22/12/2026", "10,00"}, bad, bankOptions())
	expectIssue(t, "fuso desconhecido", issues, CodeInvalidMapping, model.SeverityError, model.FieldOccurredAt)
}

func TestRowModoComSinal(t *testing.T) {
	m := model.Mapping{Columns: columns(model.FieldOccurredAt, 0, model.FieldAmount, 1), AmountMode: model.AmountSigned, HeaderRow: -1}
	cases := []struct {
		name      string
		raw       string
		style     string
		amount    string
		direction string
		code      string
		severity  model.Severity
	}{
		{"positivo", "1.234,56", "", "1234.560000", DirectionInflow, "", ""},
		{"negativo", "-1.234,56", "", "1234.560000", DirectionOutflow, "", ""},
		{"negativo à direita", "1.234,56-", "", "1234.560000", DirectionOutflow, "", ""},
		{"parênteses", "(1.234,56)", "", "1234.560000", DirectionOutflow, "", ""},
		{"sufixo D", "1.234,56 D", "", "1234.560000", DirectionOutflow, "", ""},
		{"sufixo C", "1.234,56 C", "", "1234.560000", DirectionInflow, "", ""},
		{"número bruto de XLSX", "-1234.5", StyleUS, "1234.500000", DirectionOutflow, "", ""},
		{"menor valor", "0,000001", "", "0.000001", DirectionInflow, "", ""},
		{"maior valor", "-99.999.999.999.999,999999", "", "99999999999999.999999", DirectionOutflow, "", ""},
		{"ambíguo resolvido", "1.234", StyleBR, "1234.000000", DirectionInflow, "", ""},
		{"zero", "0,00", "", "0.000000", DirectionInflow, model.CodeZeroAmount, model.SeverityWarning},
		{"vazio", "", "", "", "", model.CodeRequired, model.SeverityError},
		{"traço", "-", "", "", "", model.CodeRequired, model.SeverityError},
		{"ambíguo sem estilo", "1.234", "", "", "", model.CodeAmbiguousAmount, model.SeverityError},
		{"sete casas", "1,2345678", "", "", "", model.CodeTooManyDecimals, model.SeverityError},
		{"fora da faixa", "100.000.000.000.000,00", "", "", "", model.CodeOutOfRange, model.SeverityError},
		{"texto", "abc", "", "", "", model.CodeInvalidAmount, model.SeverityError},
		{"notação científica", "1,5E3", "", "", "", model.CodeInvalidAmount, model.SeverityError},
		{"percentual", "10%", "", "", "", model.CodeInvalidAmount, model.SeverityError},
	}
	for _, c := range cases {
		mapping := m
		mapping.DecimalStyle = c.style
		got, issues := Row([]string{"15/12/2026", c.raw}, mapping, bankOptions())
		if c.code == "" {
			expectNoIssues(t, c.name, issues)
		} else {
			expectIssue(t, c.name, issues, c.code, c.severity, model.FieldAmount)
		}
		if got.Amount != c.amount || got.Direction != c.direction {
			t.Errorf("%s: (%q, %q), esperado (%q, %q)", c.name, got.Amount, got.Direction, c.amount, c.direction)
		}
	}
}

func TestRowModoDebitoCredito(t *testing.T) {
	m := model.Mapping{
		Columns:    columns(model.FieldOccurredAt, 0, model.FieldDebit, 1, model.FieldCredit, 2),
		AmountMode: model.AmountDebitCredit, HeaderRow: -1,
	}
	cases := []struct {
		name          string
		debit, credit string
		amount        string
		direction     string
		code          string
		severity      model.Severity
		field         model.Field
	}{
		{"só débito", "100,00", "", "100.000000", DirectionOutflow, "", "", ""},
		{"débito já negativo", "-100,00", "", "100.000000", DirectionOutflow, "", "", ""},
		{"só crédito", "", "250,50", "250.500000", DirectionInflow, "", "", ""},
		{"débito e crédito zero", "100,00", "0,00", "100.000000", DirectionOutflow, "", "", ""},
		{"crédito e débito zero", "0,00", "250,50", "250.500000", DirectionInflow, "", "", ""},
		{"crédito e débito traço", "-", "250,50", "250.500000", DirectionInflow, "", "", ""},
		{"os dois preenchidos", "100,00", "250,50", "", "", model.CodeDebitAndCredit, model.SeverityError, model.FieldDebit},
		{"nenhum", "", "", "", "", model.CodeRequired, model.SeverityError, model.FieldDebit},
		{"os dois zero", "0,00", "0,00", "0.000000", DirectionInflow, model.CodeZeroAmount, model.SeverityWarning, model.FieldCredit},
		{"só débito zero", "0,00", "", "0.000000", DirectionOutflow, model.CodeZeroAmount, model.SeverityWarning, model.FieldDebit},
		{"crédito negativo é estorno", "", "-50,00", "50.000000", DirectionOutflow, CodeNegativeReversal, model.SeverityWarning, model.FieldCredit},
		{"débito inválido", "abc", "10,00", "", "", model.CodeInvalidAmount, model.SeverityError, model.FieldDebit},
		{"crédito com sete casas", "", "1,2345678", "", "", model.CodeTooManyDecimals, model.SeverityError, model.FieldCredit},
	}
	for _, c := range cases {
		got, issues := Row([]string{"15/12/2026", c.debit, c.credit}, m, bankOptions())
		if c.code == "" {
			expectNoIssues(t, c.name, issues)
		} else {
			expectIssue(t, c.name, issues, c.code, c.severity, c.field)
		}
		if got.Amount != c.amount || got.Direction != c.direction {
			t.Errorf("%s: (%q, %q), esperado (%q, %q)", c.name, got.Amount, got.Direction, c.amount, c.direction)
		}
	}
}

func TestRowModoColunaDeSentido(t *testing.T) {
	m := model.Mapping{
		Columns:    columns(model.FieldOccurredAt, 0, model.FieldAmount, 1, model.FieldDirection, 2),
		AmountMode: model.AmountDirectionColumn, HeaderRow: -1,
	}
	outflows := []string{"D", "d", "DB", "Débito", "DEBITO", "debit", "Saída", "saida", "out", "OUTFLOW", "-", "\u2212", "(D)", "D."}
	inflows := []string{"C", "c", "CR", "Crédito", "credito", "CREDIT", "Entrada", "in", "Inflow", "+"}
	for _, word := range outflows {
		got, issues := Row([]string{"15/12/2026", "100,00", word}, m, bankOptions())
		expectNoIssues(t, word, issues)
		if got.Direction != DirectionOutflow || got.Amount != "100.000000" {
			t.Errorf("sentido %q: %+v", word, got)
		}
	}
	for _, word := range inflows {
		got, issues := Row([]string{"15/12/2026", "100,00", word}, m, bankOptions())
		expectNoIssues(t, word, issues)
		if got.Direction != DirectionInflow || got.Amount != "100.000000" {
			t.Errorf("sentido %q: %+v", word, got)
		}
	}

	got, issues := Row([]string{"15/12/2026", "-100,00", "D"}, m, bankOptions())
	expectNoIssues(t, "débito com sinal redundante", issues)
	if got.Direction != DirectionOutflow || got.Amount != "100.000000" {
		t.Errorf("débito com sinal redundante: %+v", got)
	}

	got, issues = Row([]string{"15/12/2026", "-100,00", "C"}, m, bankOptions())
	expectIssue(t, "crédito negativo", issues, CodeNegativeReversal, model.SeverityWarning, model.FieldAmount)
	if got.Direction != DirectionOutflow || got.Amount != "100.000000" {
		t.Errorf("crédito negativo: %+v", got)
	}

	got, issues = Row([]string{"15/12/2026", "100,00", "talvez"}, m, bankOptions())
	expectIssue(t, "sentido desconhecido", issues, model.CodeInvalidDirection, model.SeverityError, model.FieldDirection)
	if got.Amount != "" || got.Direction != "" {
		t.Errorf("sentido desconhecido não pode produzir valor: %+v", got)
	}

	_, issues = Row([]string{"15/12/2026", "100,00", ""}, m, bankOptions())
	expectIssue(t, "sentido vazio", issues, model.CodeRequired, model.SeverityError, model.FieldDirection)
}

func TestRowModosTudoEntradaETudoSaida(t *testing.T) {
	base := model.Mapping{Columns: columns(model.FieldOccurredAt, 0, model.FieldAmount, 1), HeaderRow: -1}
	cases := []struct {
		name      string
		mode      model.AmountMode
		raw       string
		direction string
		code      string
	}{
		{"entrada", model.AmountAllInflow, "100,00", DirectionInflow, ""},
		{"entrada negativa é estorno", model.AmountAllInflow, "-100,00", DirectionOutflow, CodeNegativeReversal},
		{"entrada zero", model.AmountAllInflow, "0", DirectionInflow, model.CodeZeroAmount},
		{"saída", model.AmountAllOutflow, "100,00", DirectionOutflow, ""},
		{"saída negativa é estorno", model.AmountAllOutflow, "(100,00)", DirectionInflow, CodeNegativeReversal},
		{"saída zero", model.AmountAllOutflow, "0,00", DirectionOutflow, model.CodeZeroAmount},
	}
	for _, c := range cases {
		m := base
		m.AmountMode = c.mode
		got, issues := Row([]string{"15/12/2026", c.raw}, m, bankOptions())
		if c.code == "" {
			expectNoIssues(t, c.name, issues)
		} else {
			expectIssue(t, c.name, issues, c.code, model.SeverityWarning, model.FieldAmount)
			if hasError(issues) {
				t.Errorf("%s: a linha deveria continuar promovível: %+v", c.name, issues)
			}
		}
		if got.Direction != c.direction {
			t.Errorf("%s: sentido %q, esperado %q", c.name, got.Direction, c.direction)
		}
		if strings.HasPrefix(got.Amount, "-") {
			t.Errorf("%s: a magnitude nunca é negativa: %q", c.name, got.Amount)
		}
	}

	unknown := base
	unknown.AmountMode = "qualquer"
	_, issues := Row([]string{"15/12/2026", "100,00"}, unknown, bankOptions())
	expectIssue(t, "modo desconhecido", issues, CodeInvalidMapping, model.SeverityError, model.FieldAmount)

	_, issues = Row([]string{"15/12/2026", "100,00"}, base, Options{Target: "contracts", Now: testNow})
	expectIssue(t, "destino desconhecido", issues, CodeInvalidMapping, model.SeverityError, "")
}

func gatewayMapping() model.Mapping {
	return model.Mapping{
		HeaderRow: 0,
		Columns: columns(model.FieldOccurredAt, 0, model.FieldGrossAmount, 1, model.FieldNetAmount, 2,
			model.FieldFeeAmount, 3, model.FieldTaxAmount, 4, model.FieldDiscountAmount, 5),
		AmountMode:   model.AmountSigned,
		DecimalStyle: StyleBR,
	}
}

func TestRowIdentidadeBR004(t *testing.T) {
	cases := []struct {
		name                           string
		gross, net, fee, tax, discount string
		tolerance                      string
		codes                          []string
	}{
		{"fecha com todos os componentes", "100,00", "95,00", "3,00", "1,00", "1,00", "", nil},
		{"fecha na tolerância", "100,00", "95,01", "3,00", "1,00", "1,00", "", nil},
		{"fecha na tolerância para menos", "100,00", "94,99", "3,00", "1,00", "1,00", "", nil},
		{"não fecha por um centavo e meio", "100,00", "95,015", "3,00", "1,00", "1,00", "", []string{model.CodeIdentityMismatch}},
		{"não fecha com todos os componentes", "100,00", "90,00", "3,00", "1,00", "1,00", "", []string{model.CodeIdentityMismatch}},
		{"componentes zero apurados contam", "100,00", "97,00", "3,00", "0,00", "0,00", "", nil},
		{"zero apurado não explica diferença", "100,00", "90,00", "3,00", "0,00", "0,00", "", []string{model.CodeIdentityMismatch}},
		{"componente ausente explica o resíduo", "100,00", "90,00", "3,00", "", "", "", nil},
		{"dois ausentes explicam o resíduo", "100,00", "90,00", "", "1,00", "", "", nil},
		{"ausente não explica líquido a mais", "100,00", "98,00", "3,00", "", "", "", []string{model.CodeIdentityMismatch}},
		{"sem nenhum componente não há o que conferir", "100,00", "90,00", "", "", "", "", nil},
		{"sem líquido não há o que conferir", "100,00", "", "3,00", "1,00", "1,00", "", nil},
		{"líquido maior que o bruto", "100,00", "110,00", "", "", "", "", []string{CodeNetAboveGross}},
		{"líquido maior que o bruto com taxa", "100,00", "110,00", "3,00", "", "", "", []string{CodeNetAboveGross, model.CodeIdentityMismatch}},
		{"líquido igual ao bruto", "100,00", "100,00", "", "", "", "", nil},
		{"tolerância configurada aceita", "100,00", "95,05", "3,00", "1,00", "1,00", "0.05", nil},
		{"tolerância configurada recusa", "100,00", "95,06", "3,00", "1,00", "1,00", "0.05", []string{model.CodeIdentityMismatch}},
		{"taxa escrita negativa", "100,00", "96,50", "-3,50", "", "", "", nil},
		{"seis casas fecham", "0,000003", "0,000001", "0,000001", "0,000001", "0,000000", "0.000001", nil},
	}
	for _, c := range cases {
		opts := txOptions()
		if c.tolerance != "" {
			opts.IdentityTolerance = dec(t, c.tolerance)
		}
		got, issues := Row([]string{"15/12/2026", c.gross, c.net, c.fee, c.tax, c.discount}, gatewayMapping(), opts)
		if hasError(issues) {
			t.Errorf("%s: a identidade nunca invalida a linha: %+v", c.name, issues)
		}
		if len(issues) != len(c.codes) {
			t.Errorf("%s: problemas %+v, esperados %v", c.name, issues, c.codes)
		}
		for _, code := range c.codes {
			expectIssue(t, c.name, issues, code, model.SeverityWarning, model.FieldNetAmount)
		}

		// Nenhum valor é corrigido para fechar a conta, e ausente continua nulo (BR-005).
		check := func(field string, raw string, value *string) {
			if raw == "" {
				if value != nil {
					t.Errorf("%s: %s ausente virou %q", c.name, field, *value)
				}
				return
			}
			want, err := ParseDecimal(raw, StyleBR)
			if err != nil {
				t.Fatal(err)
			}
			if value == nil || *value != FormatAmount(want.Abs()) {
				t.Errorf("%s: %s = %s, esperado %s", c.name, field, str(value), FormatAmount(want.Abs()))
			}
		}
		check("bruto", c.gross, &got.Amount)
		check("líquido", c.net, got.NetAmount)
		check("taxa", c.fee, got.FeeAmount)
		check("imposto", c.tax, got.TaxAmount)
		check("desconto", c.discount, got.DiscountAmount)
	}

	_, issues := Row([]string{"15/12/2026", "100,00", "90,00", "3,00", "1,00", "1,00"}, gatewayMapping(), txOptions())
	mismatch := findIssue(issues, model.CodeIdentityMismatch)
	if mismatch == nil || !strings.Contains(mismatch.Message, "5.000000") || !strings.Contains(mismatch.Message, "BRL") {
		t.Errorf("a mensagem deve trazer a diferença e a moeda: %+v", mismatch)
	}
}

func TestRowComponentes(t *testing.T) {
	// Líquido de sinal oposto ao bruto não é representável em magnitude + sentido.
	got, issues := Row([]string{"15/12/2026", "2,00", "-1,00", "3,00", "", ""}, gatewayMapping(), txOptions())
	expectIssue(t, "líquido de sinal oposto", issues, model.CodeInvalidAmount, model.SeverityError, model.FieldNetAmount)
	if got.NetAmount != nil {
		t.Errorf("líquido de sinal oposto não pode ser gravado: %s", str(got.NetAmount))
	}

	// Estorno: bruto e líquido negativos, sentido de saída, magnitudes positivas.
	got, issues = Row([]string{"15/12/2026", "-100,00", "-96,50", "3,50", "", ""}, gatewayMapping(), txOptions())
	expectNoIssues(t, "estorno", issues)
	if got.Direction != DirectionOutflow || got.Amount != "100.000000" || str(got.NetAmount) != "96.500000" || str(got.FeeAmount) != "3.500000" {
		t.Errorf("estorno: %+v", got)
	}

	// Componente ilegível é erro no próprio campo e não vira zero.
	got, issues = Row([]string{"15/12/2026", "100,00", "95,00", "abc", "1,2345678", ""}, gatewayMapping(), txOptions())
	expectIssue(t, "taxa ilegível", issues, model.CodeInvalidAmount, model.SeverityError, model.FieldFeeAmount)
	expectIssue(t, "imposto com sete casas", issues, model.CodeTooManyDecimals, model.SeverityError, model.FieldTaxAmount)
	if got.FeeAmount != nil || got.TaxAmount != nil || got.DiscountAmount != nil {
		t.Errorf("componentes ilegíveis ou ausentes ficam nulos: %+v", got)
	}

	// A coluna "amount" alimenta o valor bruto quando não há coluna de valor bruto.
	m := model.Mapping{Columns: columns(model.FieldOccurredAt, 0, model.FieldAmount, 1), AmountMode: model.AmountAllInflow, HeaderRow: -1}
	got, issues = Row([]string{"15/12/2026", "59,90"}, m, txOptions())
	expectNoIssues(t, "amount como bruto", issues)
	if got.Amount != "59.900000" || got.Direction != DirectionInflow || got.NetAmount != nil || got.FeeAmount != nil {
		t.Errorf("amount como bruto: %+v", got)
	}
}

func TestRowMoeda(t *testing.T) {
	m := model.Mapping{
		Columns:    columns(model.FieldOccurredAt, 0, model.FieldAmount, 1, model.FieldCurrency, 2),
		AmountMode: model.AmountSigned, HeaderRow: -1,
	}
	cases := []struct {
		name     string
		amount   string
		currency string
		fallback string
		account  string
		want     string
		code     string
		field    model.Field
	}{
		{"padrão BRL", "10,00", "", "", "", "BRL", "", ""},
		{"coluna em minúsculas", "10,00", "usd", "", "", "USD", "", ""},
		{"símbolo R$", "10,00", "R$", "", "BRL", "BRL", "", ""},
		{"símbolo US$", "10,00", "US$", "", "", "USD", "", ""},
		{"moeda padrão do mapeamento", "10,00", "", "eur", "", "EUR", "", ""},
		{"coluna prevalece sobre o padrão", "10,00", "USD", "EUR", "USD", "USD", "", ""},
		{"código inexistente", "10,00", "ABC", "", "", "", model.CodeInvalidCurrency, model.FieldCurrency},
		{"texto", "10,00", "dólar", "", "", "", model.CodeInvalidCurrency, model.FieldCurrency},
		{"padrão inválido", "10,00", "", "XX", "", "", model.CodeInvalidCurrency, model.FieldCurrency},
		{"diverge da conta", "10,00", "USD", "", "BRL", "", model.CodeCurrencyMismatch, model.FieldCurrency},
		{"padrão diverge da conta", "10,00", "", "", "USD", "", model.CodeCurrencyMismatch, model.FieldCurrency},
		{"símbolo no valor coerente", "R$ 10,00", "", "", "BRL", "BRL", "", ""},
		{"símbolo no valor diverge da linha", "US$ 10.00", "", "", "", "BRL", model.CodeCurrencyMismatch, model.FieldAmount},
		{"sigla no valor diverge da linha", "10,00 EUR", "BRL", "", "", "BRL", model.CodeCurrencyMismatch, model.FieldAmount},
	}
	for _, c := range cases {
		mapping := m
		mapping.DefaultCurrency = c.fallback
		opts := bankOptions()
		opts.AccountCurrency = c.account
		got, issues := Row([]string{"15/12/2026", c.amount, c.currency}, mapping, opts)
		if c.code == "" {
			expectNoIssues(t, c.name, issues)
		} else {
			expectIssue(t, c.name, issues, c.code, model.SeverityError, c.field)
		}
		if got.Currency != c.want {
			t.Errorf("%s: moeda %q, esperado %q", c.name, got.Currency, c.want)
		}
		if c.field == model.FieldAmount && got.Amount != "" {
			t.Errorf("%s: valor em outra moeda não pode ser importado: %q", c.name, got.Amount)
		}
	}
}

func TestRowTipoESituacao(t *testing.T) {
	m := model.Mapping{
		Columns:    columns(model.FieldOccurredAt, 0, model.FieldGrossAmount, 1, model.FieldKind, 2, model.FieldStatus, 3),
		AmountMode: model.AmountSigned, HeaderRow: -1,
	}
	kinds := map[string]string{
		"sale": "sale", "Venda": "sale", "VENDAS": "sale", "charge": "charge", "Cobrança": "charge",
		"payment": "payment", "Pagamento": "payment", "refund": "refund", "Estorno": "refund", "Reembolso": "refund",
		"chargeback": "chargeback", "Contestação": "chargeback", "transfer": "transfer", "Transferência": "transfer",
		"fee": "fee", "Taxa": "fee", "Tarifa": "fee", "tax": "tax", "Imposto": "tax",
		"advance": "advance", "Antecipação": "advance", "settlement": "settlement", "Liquidação": "settlement",
		"Repasse": "settlement", "adjustment": "adjustment", "Ajuste": "adjustment", "other": "other", "Outros": "other",
		"": "other",
	}
	for raw, want := range kinds {
		got, issues := Row([]string{"15/12/2026", "10,00", raw, ""}, m, txOptions())
		expectNoIssues(t, raw, issues)
		if got.Kind != want || got.Status != "pending" {
			t.Errorf("tipo %q → (%q, %q), esperado (%q, pending)", raw, got.Kind, got.Status, want)
		}
	}
	statuses := map[string]string{
		"pending": "pending", "Pendente": "pending", "Aguardando": "pending", "Aguardando pagamento": "pending",
		"settled": "settled", "Pago": "settled", "PAGA": "settled", "Liquidado": "settled", "Recebido": "settled",
		"Confirmado": "settled", "canceled": "canceled", "Cancelado": "canceled", "Cancelada": "canceled",
		"refunded": "refunded", "Estornado": "refunded", "disputed": "disputed", "Em disputa": "disputed",
		"": "pending",
	}
	for raw, want := range statuses {
		got, issues := Row([]string{"15/12/2026", "10,00", "", raw}, m, txOptions())
		expectNoIssues(t, raw, issues)
		if got.Status != want {
			t.Errorf("situação %q → %q, esperado %q", raw, got.Status, want)
		}
	}

	got, issues := Row([]string{"15/12/2026", "10,00", "permuta", "aprovada"}, m, txOptions())
	expectIssue(t, "tipo desconhecido", issues, model.CodeInvalidKind, model.SeverityError, model.FieldKind)
	expectIssue(t, "situação desconhecida", issues, model.CodeInvalidStatus, model.SeverityError, model.FieldStatus)
	if got.Kind != "" || got.Status != "" {
		t.Errorf("valores desconhecidos não viram padrão: %+v", got)
	}

	withDefault := m
	withDefault.DefaultKind = "sale"
	got, issues = Row([]string{"15/12/2026", "10,00", "", ""}, withDefault, txOptions())
	expectNoIssues(t, "tipo padrão", issues)
	if got.Kind != "sale" {
		t.Errorf("tipo padrão: %q", got.Kind)
	}
	withDefault.DefaultKind = "venda"
	_, issues = Row([]string{"15/12/2026", "10,00", "", ""}, withDefault, txOptions())
	expectIssue(t, "tipo padrão não canônico", issues, model.CodeInvalidKind, model.SeverityError, model.FieldKind)
}

func TestRowLiquidacaoECompetencia(t *testing.T) {
	m := model.Mapping{
		Columns: columns(model.FieldOccurredAt, 0, model.FieldGrossAmount, 1, model.FieldSettledAt, 2,
			model.FieldCompetenceDate, 3),
		AmountMode: model.AmountSigned, HeaderRow: -1,
	}
	got, issues := Row([]string{"15/12/2026 23:30", "10,00", "17/12/2026", "30/11/2026"}, m, txOptions())
	expectNoIssues(t, "liquidação e competência", issues)
	if got.OccurredAt != "2026-12-16T02:30:00Z" || str(got.SettledAt) != "2026-12-17T03:00:00Z" || got.CompetenceDate != "2026-11-30" {
		t.Errorf("datas: %q %q %q", got.OccurredAt, str(got.SettledAt), got.CompetenceDate)
	}
	// Liquidação informada não muda a situação: ela vem da coluna de situação, nunca de presunção.
	if got.Status != "pending" {
		t.Errorf("situação presumida: %q", got.Status)
	}

	got, issues = Row([]string{"15/12/2026", "10,00", "", ""}, m, txOptions())
	expectNoIssues(t, "sem liquidação", issues)
	if got.SettledAt != nil || got.CompetenceDate != "2026-12-15" {
		t.Errorf("sem liquidação: %+v", got)
	}

	_, issues = Row([]string{"15/12/2026", "10,00", "14/12/2026", ""}, m, txOptions())
	expectIssue(t, "liquidação anterior", issues, CodeSettledBeforeOccurred, model.SeverityWarning, model.FieldSettledAt)

	// Liquidação prevista para o futuro é normal e não gera aviso.
	_, issues = Row([]string{"15/12/2026", "10,00", "15/01/2027", ""}, m, txOptions())
	expectNoIssues(t, "liquidação futura", issues)

	got, issues = Row([]string{"15/12/2026", "10,00", "31/02/2026", "99/99/2026"}, m, txOptions())
	expectIssue(t, "liquidação impossível", issues, model.CodeInvalidDate, model.SeverityError, model.FieldSettledAt)
	expectIssue(t, "competência impossível", issues, model.CodeInvalidDate, model.SeverityError, model.FieldCompetenceDate)
	if got.SettledAt != nil || got.CompetenceDate != "" {
		t.Errorf("datas inválidas não podem ser gravadas: %+v", got)
	}
}

// cnpjDigitsByTable calcula os dígitos do CNPJ pela tabela de pesos da Receita, de forma
// independente da implementação sob teste.
func cnpjDigitsByTable(base string) string {
	weights := [][]int{
		{5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2},
		{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2},
	}
	for _, row := range weights {
		sum := 0
		for i, weight := range row {
			sum += (int(base[i]) - 48) * weight
		}
		digit := 0
		if rest := sum % 11; rest >= 2 {
			digit = 11 - rest
		}
		base += string(rune('0' + digit))
	}
	return base
}

func TestRowCPFCNPJ(t *testing.T) {
	m := model.Mapping{
		Columns:    columns(model.FieldOccurredAt, 0, model.FieldAmount, 1, model.FieldCounterpartyTaxID, 2),
		AmountMode: model.AmountSigned, HeaderRow: -1,
	}
	alphanumeric := cnpjDigitsByTable("A1B2C3D4000X")
	another := cnpjDigitsByTable("ZZ9988770001")
	numeric := cnpjDigitsByTable("112223330001")
	if numeric != "11222333000181" {
		t.Fatalf("a tabela de pesos do teste está errada: %s", numeric)
	}
	wrongDigit := alphanumeric[:13] + string(rune('0'+(int(alphanumeric[13]-'0')+1)%10))

	cases := []struct {
		name    string
		raw     string
		want    string // vazio: nulo
		warning bool
	}{
		{"CPF com máscara", "529.982.247-25", "52998224725", false},
		{"CPF só dígitos", "52998224725", "52998224725", false},
		{"CNPJ com máscara", "11.222.333/0001-81", "11222333000181", false},
		{"CNPJ só dígitos", "11222333000181", "11222333000181", false},
		{"CNPJ alfanumérico oficial", "12.ABC.345/01DE-35", "12ABC34501DE35", false},
		{"CNPJ alfanumérico em minúsculas", "12.abc.345/01de-35", "12ABC34501DE35", false},
		{"CNPJ alfanumérico calculado", alphanumeric, alphanumeric, false},
		{"outro CNPJ alfanumérico calculado", another, another, false},
		{"vazio", "", "", false},
		{"CPF mascarado com asteriscos", "***.982.247-**", "", false},
		{"CPF mascarado com X", "XXX.982.247-XX", "", false},
		{"CNPJ mascarado", "**.222.333/0001-**", "", false},
		{"CPF com dígito errado", "529.982.247-26", "", true},
		{"CPF repetido", "111.111.111-11", "", true},
		{"CNPJ com dígito errado", "11.222.333/0001-82", "", true},
		{"CNPJ alfanumérico com dígito errado", wrongDigit, "", true},
		{"CNPJ com letra no dígito", "12ABC34501DE3X", "", true},
		{"tamanho errado", "1234567", "", true},
		{"zeros à esquerda perdidos", "2998224725", "", true},
		{"texto", "ISENTO", "", true},
	}
	for _, c := range cases {
		got, issues := Row([]string{"15/12/2026", "10,00", c.raw}, m, bankOptions())
		if c.warning {
			expectIssue(t, c.name, issues, model.CodeInvalidTaxID, model.SeverityWarning, model.FieldCounterpartyTaxID)
		} else {
			expectNoIssues(t, c.name, issues)
		}
		if c.want == "" && got.CounterpartyTaxID != nil {
			t.Errorf("%s: documento deveria ficar nulo, obtido %q", c.name, *got.CounterpartyTaxID)
		}
		if c.want != "" && str(got.CounterpartyTaxID) != c.want {
			t.Errorf("%s: documento %s, esperado %q", c.name, str(got.CounterpartyTaxID), c.want)
		}
	}
}

func TestRowParcelas(t *testing.T) {
	combined := model.Mapping{
		Columns:    columns(model.FieldOccurredAt, 0, model.FieldGrossAmount, 1, model.FieldInstallment, 2),
		AmountMode: model.AmountSigned, HeaderRow: -1,
	}
	cases := []struct {
		raw           string
		number, total int // zero: nulo
		invalid       bool
	}{
		{"3/12", 3, 12, false},
		{"03/12", 3, 12, false},
		{"3 / 12", 3, 12, false},
		{"03 de 12", 3, 12, false},
		{"parcela 3 de 12", 3, 12, false},
		{"Parcela 3/12", 3, 12, false},
		{"Parc. 3/12", 3, 12, false},
		{"12/12", 12, 12, false},
		{"1/1", 1, 1, false},
		{"", 0, 0, false},
		{"-", 0, 0, false},
		{"À vista", 0, 0, false},
		{"0/12", 0, 0, true},
		{"13/12", 0, 0, true},
		{"3/0", 0, 0, true},
		{"3", 0, 0, true},
		{"12x", 0, 0, true},
		{"três de doze", 0, 0, true},
		{"1000/2000", 0, 0, true},
	}
	check := func(name string, got model.Normalized, number, total int) {
		t.Helper()
		if (number == 0) != (got.InstallmentNumber == nil) || (number != 0 && *got.InstallmentNumber != number) {
			t.Errorf("%s: número da parcela %v, esperado %d", name, got.InstallmentNumber, number)
		}
		if (total == 0) != (got.InstallmentTotal == nil) || (total != 0 && *got.InstallmentTotal != total) {
			t.Errorf("%s: total de parcelas %v, esperado %d", name, got.InstallmentTotal, total)
		}
	}
	for _, c := range cases {
		got, issues := Row([]string{"15/12/2026", "10,00", c.raw}, combined, txOptions())
		if c.invalid {
			if issue := findIssue(issues, model.CodeInvalidInstallment); issue == nil || issue.Severity != model.SeverityError {
				t.Errorf("parcela %q: esperado erro invalid_installment, obtidos %+v", c.raw, issues)
			}
		} else {
			expectNoIssues(t, c.raw, issues)
		}
		check(c.raw, got, c.number, c.total)
	}

	separate := model.Mapping{
		Columns: columns(model.FieldOccurredAt, 0, model.FieldGrossAmount, 1,
			model.FieldInstallmentNumber, 2, model.FieldInstallmentTotal, 3),
		AmountMode: model.AmountSigned, HeaderRow: -1,
	}
	separateCases := []struct {
		name          string
		rawNumber     string
		rawTotal      string
		number, total int
		invalid       bool
	}{
		{"número e total", "3", "12", 3, 12, false},
		{"com zero à esquerda", "03", "12", 3, 12, false},
		{"só o número", "3", "", 3, 0, false},
		{"nenhum", "", "", 0, 0, false},
		{"só o total", "", "12", 0, 0, true},
		{"número zero", "0", "12", 0, 0, true},
		{"número maior que o total", "13", "12", 0, 0, true},
		{"texto", "três", "12", 0, 0, true},
		{"decimal", "3,5", "12", 0, 0, true},
	}
	for _, c := range separateCases {
		got, issues := Row([]string{"15/12/2026", "10,00", c.rawNumber, c.rawTotal}, separate, txOptions())
		if c.invalid {
			if issue := findIssue(issues, model.CodeInvalidInstallment); issue == nil || issue.Severity != model.SeverityError {
				t.Errorf("%s: esperado erro invalid_installment, obtidos %+v", c.name, issues)
			}
		} else {
			expectNoIssues(t, c.name, issues)
		}
		check(c.name, got, c.number, c.total)
	}
}

func TestRowTextos(t *testing.T) {
	m := model.Mapping{
		Columns: columns(model.FieldOccurredAt, 0, model.FieldAmount, 1, model.FieldDescription, 2,
			model.FieldCounterpartyName, 3, model.FieldExternalID, 4, model.FieldDocumentNumber, 5, model.FieldMovementType, 6),
		AmountMode: model.AmountSigned, HeaderRow: -1,
	}
	long := strings.Repeat("çã", 400)
	got, issues := Row([]string{"15/12/2026", "10,00", long, "  Maria\u00a0 da\r\nSilva  ", " ID-1 ", "-", "pix"}, m, bankOptions())
	expectNoIssues(t, "textos", issues)
	if n := utf8.RuneCountInString(got.Description); n != MaxDescriptionLength || !utf8.ValidString(got.Description) {
		t.Errorf("descrição com %d caracteres (válida: %v), esperado corte em %d", n, utf8.ValidString(got.Description), MaxDescriptionLength)
	}
	if str(got.CounterpartyName) != "Maria da Silva" || str(got.ExternalID) != "ID-1" || got.DocumentNumber != nil || got.MovementType != "pix" {
		t.Errorf("textos: %q %q %v %q", str(got.CounterpartyName), str(got.ExternalID), got.DocumentNumber, got.MovementType)
	}

	// Descrição vazia é permitida: nada é inventado.
	got, issues = Row([]string{"15/12/2026", "10,00", " \t ", "", "", "", ""}, m, bankOptions())
	expectNoIssues(t, "descrição vazia", issues)
	if got.Description != "" || got.CounterpartyName != nil || got.ExternalID != nil || got.MovementType != "" {
		t.Errorf("campos vazios: %+v", got)
	}

	// Bytes inválidos e caracteres invisíveis não chegam ao registro.
	got, _ = Row([]string{"15/12/2026", "10,00", "PIX\xff\xfe \u200bRECEBIDO\u0007 e\u0301"}, m, bankOptions())
	if got.Description != "PIX RECEBIDO é" {
		t.Errorf("descrição suja: %q", got.Description)
	}

	// Linha mais curta que o mapeamento não quebra: os campos ficam ausentes.
	got, issues = Row([]string{"15/12/2026"}, m, bankOptions())
	expectIssue(t, "linha curta", issues, model.CodeRequired, model.SeverityError, model.FieldAmount)
	if got.OccurredAt == "" {
		t.Errorf("linha curta: a data lida deveria permanecer")
	}
	_, issues = Row(nil, m, bankOptions())
	expectIssue(t, "linha vazia", issues, model.CodeRequired, model.SeverityError, model.FieldOccurredAt)
}

// O registro de uma linha válida precisa satisfazer os CHECK de transactions e financial_movements.
func TestRowSatisfazAsRestricoesDoBanco(t *testing.T) {
	amount := regexp.MustCompile(`^\d{1,14}\.\d{6}$`)
	signed := regexp.MustCompile(`^-?\d{1,14}\.\d{6}$`)
	currency := regexp.MustCompile(`^[A-Z]{3}$`)
	kinds := "|sale|charge|payment|refund|chargeback|transfer|fee|tax|advance|settlement|adjustment|other|"
	statuses := "|pending|settled|canceled|refunded|disputed|"

	tx := model.Mapping{
		Columns: columns(model.FieldOccurredAt, 0, model.FieldGrossAmount, 1, model.FieldNetAmount, 2, model.FieldFeeAmount, 3,
			model.FieldKind, 4, model.FieldStatus, 5, model.FieldInstallment, 6, model.FieldCounterpartyTaxID, 7),
		AmountMode: model.AmountSigned, HeaderRow: -1,
	}
	rows := [][]string{
		{"15/12/2026", "1.000,00", "965,00", "-35,00", "Venda", "Pago", "2/10", "529.982.247-25"},
		{"15/12/2026", "-1.000,00", "-965,00", "35,00", "Estorno", "Estornado", "", ""},
		{"2026-12-15T10:00:00Z", "0,01", "", "", "", "", "1/1", ""},
		{"15/12/2026", "99.999.999.999.999,999999", "", "", "", "", "", ""},
	}
	for i, cells := range rows {
		got, issues := Row(cells, tx, txOptions())
		if hasError(issues) {
			t.Fatalf("linha %d: %+v", i, issues)
		}
		if !amount.MatchString(got.Amount) || !currency.MatchString(got.Currency) {
			t.Errorf("linha %d: valor %q moeda %q", i, got.Amount, got.Currency)
		}
		for _, p := range []*string{got.NetAmount, got.FeeAmount, got.TaxAmount, got.DiscountAmount} {
			if p != nil && !amount.MatchString(*p) {
				t.Errorf("linha %d: componente %q não é magnitude com seis casas", i, *p)
			}
		}
		if got.Direction != DirectionInflow && got.Direction != DirectionOutflow {
			t.Errorf("linha %d: sentido %q", i, got.Direction)
		}
		if !strings.Contains(kinds, "|"+got.Kind+"|") || !strings.Contains(statuses, "|"+got.Status+"|") {
			t.Errorf("linha %d: tipo %q situação %q", i, got.Kind, got.Status)
		}
		if got.InstallmentNumber != nil && (*got.InstallmentNumber < 1 || (got.InstallmentTotal != nil && *got.InstallmentTotal < *got.InstallmentNumber)) {
			t.Errorf("linha %d: parcela incoerente", i)
		}
		if _, err := time.Parse(time.RFC3339, got.OccurredAt); err != nil {
			t.Errorf("linha %d: occurred_at %q", i, got.OccurredAt)
		}
		if _, err := time.Parse("2006-01-02", got.CompetenceDate); err != nil {
			t.Errorf("linha %d: competence_date %q", i, got.CompetenceDate)
		}
		if _, err := decimal.NewFromString(got.Amount); err != nil {
			t.Errorf("linha %d: valor ilegível %q", i, got.Amount)
		}
	}

	bank := model.Mapping{
		Columns:    columns(model.FieldOccurredAt, 0, model.FieldAmount, 1, model.FieldBalanceAfter, 2),
		AmountMode: model.AmountSigned, HeaderRow: -1,
	}
	got, issues := Row([]string{"15/12/2026", "-0,01", "-99.999.999.999.999,999999"}, bank, bankOptions())
	expectNoIssues(t, "extrato de borda", issues)
	if !amount.MatchString(got.Amount) || got.BalanceAfter == nil || !signed.MatchString(*got.BalanceAfter) {
		t.Errorf("extrato de borda: %+v", got)
	}
}

// Campos que o destino não aceita são ignorados mesmo que estejam no mapeamento.
func TestRowIgnoraCamposDeOutroDestino(t *testing.T) {
	m := model.Mapping{
		Columns: columns(model.FieldOccurredAt, 0, model.FieldAmount, 1, model.FieldNetAmount, 2,
			model.FieldKind, 3, model.FieldInstallment, 4),
		AmountMode: model.AmountSigned, HeaderRow: -1,
	}
	got, issues := Row([]string{"15/12/2026", "10,00", "abc", "permuta", "9/3"}, m, bankOptions())
	expectNoIssues(t, "campos de transação em extrato", issues)
	if got.NetAmount != nil || got.Kind != "" || got.InstallmentNumber != nil {
		t.Errorf("campos de transação em extrato: %+v", got)
	}
}
