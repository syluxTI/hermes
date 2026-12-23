package normalize

import (
	"reflect"
	"strings"
	"testing"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

func tableOf(header int, rows ...[]string) parsed.Table {
	source := make([]int, len(rows))
	for i := range rows {
		source[i] = i + 1
	}
	return parsed.Table{Name: "Planilha1", HeaderRow: header, Rows: rows, SourceRows: source}
}

func expectColumns(t *testing.T, name string, got model.Suggestion, want map[model.Field]int) {
	t.Helper()
	if !reflect.DeepEqual(got.Mapping.Columns, want) {
		t.Errorf("%s: colunas %v, esperado %v", name, got.Mapping.Columns, want)
	}
	for field := range got.Mapping.Columns {
		if strings.TrimSpace(got.Reasons[field]) == "" {
			t.Errorf("%s: campo %q sugerido sem justificativa", name, field)
		}
	}
}

// normalizeAll aplica a sugestão à tabela inteira e devolve os registros das linhas sem erro.
func normalizeAll(t *testing.T, name string, table parsed.Table, s model.Suggestion, target model.Target) []model.Normalized {
	t.Helper()
	if problems := CheckMapping(s.Mapping, table, target); len(problems) != 0 {
		t.Fatalf("%s: a sugestão completa não passa em CheckMapping: %+v", name, problems)
	}
	var out []model.Normalized
	for _, index := range DataRows(table, s.Mapping) {
		normalized, issues := Row(table.Rows[index], s.Mapping, Options{Target: target, Now: testNow})
		if hasError(issues) {
			t.Errorf("%s: linha %d inválida: %+v", name, index, issues)
			continue
		}
		out = append(out, normalized)
	}
	return out
}

func TestSuggestExtratoComValorESaldo(t *testing.T) {
	table := tableOf(1,
		[]string{"Extrato de conta corrente", "", "", "", ""},
		[]string{"Data", "Histórico", "Documento", "Valor (R$)", "Saldo (R$)"},
		[]string{"01/12/2026", "SALDO ANTERIOR", "", "", "1.000,00"},
		[]string{"13/12/2026", "PIX RECEBIDO JOAO", "000101", "1.234,56", "2.234,56"},
		[]string{"14/12/2026", "TARIFA PACOTE", "000102", "-34,56", "2.200,00"},
		[]string{"15/12/2026", "PAGAMENTO BOLETO", "000103", "-200,00", "2.000,00"},
		[]string{"", "SALDO FINAL", "", "", "2.000,00"},
	)
	got := Suggest(table, model.TargetBankStatement)
	expectColumns(t, "extrato", got, map[model.Field]int{
		model.FieldOccurredAt: 0, model.FieldDescription: 1, model.FieldDocumentNumber: 2,
		model.FieldAmount: 3, model.FieldBalanceAfter: 4,
	})
	m := got.Mapping
	if m.AmountMode != model.AmountSigned || m.DateFormat != DateDMY || m.DecimalStyle != StyleBR || m.HeaderRow != 1 {
		t.Errorf("modo %q, data %q, decimal %q, cabeçalho %d", m.AmountMode, m.DateFormat, m.DecimalStyle, m.HeaderRow)
	}
	if !got.Complete || len(got.Missing) != 0 || got.Confidence != 1 {
		t.Errorf("completa %v, faltando %v, confiança %v", got.Complete, got.Missing, got.Confidence)
	}
	if !reflect.DeepEqual(m.SkipRows, []int{2, 6}) || got.Reasons[ReasonSkipRows] == "" {
		t.Errorf("linhas ignoradas %v (%q), esperado [2 6]", m.SkipRows, got.Reasons[ReasonSkipRows])
	}
	if !reflect.DeepEqual(DataRows(table, m), []int{3, 4, 5}) {
		t.Errorf("linhas de dados %v", DataRows(table, m))
	}
	rows := normalizeAll(t, "extrato", table, got, model.TargetBankStatement)
	if len(rows) != 3 || rows[0].Amount != "1234.560000" || rows[0].Direction != DirectionInflow ||
		rows[1].Amount != "34.560000" || rows[1].Direction != DirectionOutflow || str(rows[2].BalanceAfter) != "2000.000000" {
		t.Errorf("registros: %+v", rows)
	}
}

func TestSuggestExtratoComDebitoECredito(t *testing.T) {
	table := tableOf(0,
		[]string{"Data Lançamento", "Lançamento", "Débito", "Crédito", "Saldo"},
		[]string{"13/12/2026", "PIX RECEBIDO", "", "1.234,56", "2.234,56"},
		[]string{"14/12/2026", "TARIFA", "34,56", "", "2.200,00"},
		[]string{"15/12/2026", "BOLETO", "200,00", "", "2.000,00"},
	)
	got := Suggest(table, model.TargetBankStatement)
	expectColumns(t, "débito e crédito", got, map[model.Field]int{
		model.FieldOccurredAt: 0, model.FieldDescription: 1, model.FieldDebit: 2, model.FieldCredit: 3, model.FieldBalanceAfter: 4,
	})
	if got.Mapping.AmountMode != model.AmountDebitCredit || !got.Complete || len(got.Mapping.SkipRows) != 0 {
		t.Errorf("modo %q, completa %v, ignoradas %v", got.Mapping.AmountMode, got.Complete, got.Mapping.SkipRows)
	}
	rows := normalizeAll(t, "débito e crédito", table, got, model.TargetBankStatement)
	if len(rows) != 3 || rows[0].Direction != DirectionInflow || rows[1].Direction != DirectionOutflow || rows[1].Amount != "34.560000" {
		t.Errorf("registros: %+v", rows)
	}
}

func TestSuggestExtratoComColunaDeSentido(t *testing.T) {
	table := tableOf(0,
		[]string{"Dt. Mov.", "Histórico", "Nº Doc", "Valor", "D/C", "Agência"},
		[]string{"13/12/2026", "PIX RECEBIDO", "101", "1.234,56", "C", "0001"},
		[]string{"14/12/2026", "TARIFA", "102", "34,56", "D", "0001"},
	)
	got := Suggest(table, model.TargetBankStatement)
	expectColumns(t, "coluna de sentido", got, map[model.Field]int{
		model.FieldOccurredAt: 0, model.FieldDescription: 1, model.FieldDocumentNumber: 2,
		model.FieldAmount: 3, model.FieldDirection: 4,
	})
	if got.Mapping.AmountMode != model.AmountDirectionColumn || !got.Complete {
		t.Errorf("modo %q, completa %v", got.Mapping.AmountMode, got.Complete)
	}
	rows := normalizeAll(t, "coluna de sentido", table, got, model.TargetBankStatement)
	if len(rows) != 2 || rows[0].Direction != DirectionInflow || rows[1].Direction != DirectionOutflow {
		t.Errorf("registros: %+v", rows)
	}

	// Em extrato, a coluna "Tipo" com D/C é o sentido.
	byType := tableOf(0,
		[]string{"Data", "Descrição", "Tipo", "Valor"},
		[]string{"13/12/2026", "PIX", "Crédito", "10,00"},
		[]string{"14/12/2026", "TARIFA", "Débito", "5,00"},
	)
	got = Suggest(byType, model.TargetBankStatement)
	if got.Mapping.Columns[model.FieldDirection] != 2 || got.Mapping.AmountMode != model.AmountDirectionColumn {
		t.Errorf("tipo como sentido: %+v", got.Mapping)
	}
}

func TestSuggestRelatorioDeGateway(t *testing.T) {
	table := tableOf(0,
		[]string{"Data da venda", "Data de liquidação", "ID da transação", "Cliente", "CPF/CNPJ", "Valor bruto", "Taxa", "Valor líquido", "Parcela", "Status", "Tipo", "Bandeira", "Data de vencimento"},
		[]string{"13/12/2026 10:15", "14/01/2027", "TX-1001", "Maria Souza", "529.982.247-25", "R$ 1.000,00", "R$ 35,00", "R$ 965,00", "1/3", "Pago", "Crédito", "Visa", "20/12/2026"},
		[]string{"14/12/2026 11:30", "15/01/2027", "TX-1002", "João Lima", "11.222.333/0001-81", "R$ 250,00", "R$ 8,75", "R$ 241,25", "2/3", "Pendente", "Débito", "Master", "21/12/2026"},
		[]string{"15/12/2026 09:00", "", "TX-1003", "Ana Reis", "***.111.222-**", "R$ 80,00", "R$ 2,80", "R$ 77,20", "", "Cancelado", "Crédito", "Elo", "22/12/2026"},
	)
	got := Suggest(table, model.TargetTransactions)
	expectColumns(t, "gateway", got, map[model.Field]int{
		model.FieldOccurredAt: 0, model.FieldSettledAt: 1, model.FieldExternalID: 2, model.FieldCounterpartyName: 3,
		model.FieldCounterpartyTaxID: 4, model.FieldGrossAmount: 5, model.FieldFeeAmount: 6, model.FieldNetAmount: 7,
		model.FieldInstallment: 8, model.FieldStatus: 9,
	})
	if got.Mapping.AmountMode != model.AmountSigned || got.Mapping.DateFormat != DateDMY || got.Mapping.DecimalStyle != StyleBR || !got.Complete {
		t.Errorf("mapeamento: %+v (completa %v)", got.Mapping, got.Complete)
	}
	rows := normalizeAll(t, "gateway", table, got, model.TargetTransactions)
	if len(rows) != 3 {
		t.Fatalf("registros: %+v", rows)
	}
	first := rows[0]
	if first.Amount != "1000.000000" || str(first.NetAmount) != "965.000000" || str(first.FeeAmount) != "35.000000" ||
		first.TaxAmount != nil || first.DiscountAmount != nil || first.Direction != DirectionInflow ||
		first.Status != "settled" || first.Kind != "other" || str(first.ExternalID) != "TX-1001" ||
		first.InstallmentNumber == nil || *first.InstallmentNumber != 1 || *first.InstallmentTotal != 3 ||
		str(first.CounterpartyTaxID) != "52998224725" || first.OccurredAt != "2026-12-13T13:15:00Z" {
		t.Errorf("primeira transação: %+v", first)
	}
	if rows[2].CounterpartyTaxID != nil || rows[2].SettledAt != nil || rows[2].Status != "canceled" || rows[2].InstallmentNumber != nil {
		t.Errorf("terceira transação: %+v", rows[2])
	}
}

func TestSuggestXLSX(t *testing.T) {
	// Planilha tipada: datas em ISO 8601 e números brutos com ponto.
	table := tableOf(0,
		[]string{"Data", "Descrição", "Valor", "Saldo"},
		[]string{"2026-12-01", "DEPOSITO", "1500", "2500"},
		[]string{"2026-12-02", "TARIFA", "-12.5", "2487.5"},
		[]string{"2026-12-03T14:30:00", "PIX", "-0.1", "2487.4"},
	)
	got := Suggest(table, model.TargetBankStatement)
	if got.Mapping.DateFormat != DateYMD || got.Mapping.DecimalStyle != StyleUS || !got.Complete || got.Confidence != 1 {
		t.Errorf("data %q, decimal %q, completa %v, confiança %v", got.Mapping.DateFormat, got.Mapping.DecimalStyle, got.Complete, got.Confidence)
	}
	rows := normalizeAll(t, "xlsx", table, got, model.TargetBankStatement)
	if len(rows) != 3 || rows[0].Amount != "1500.000000" || rows[1].Amount != "12.500000" || rows[2].Amount != "0.100000" ||
		rows[2].OccurredAt != "2026-12-03T17:30:00Z" || str(rows[2].BalanceAfter) != "2487.400000" {
		t.Errorf("registros: %+v", rows)
	}
}

func TestSuggestSemCabecalho(t *testing.T) {
	table := tableOf(-1,
		[]string{"13/12/2026", "PIX RECEBIDO DE JOAO DA SILVA", "1.234,56", "2.234,56"},
		[]string{"14/12/2026", "TARIFA PACOTE DE SERVICOS", "-34,56", "2.200,00"},
		[]string{"15/12/2026", "PAGAMENTO DE BOLETO", "-200,00", "2.000,00"},
		[]string{"16/12/2026", "TED ENVIADA", "-500,00", "1.500,00"},
	)
	got := Suggest(table, model.TargetBankStatement)
	expectColumns(t, "sem cabeçalho", got, map[model.Field]int{
		model.FieldOccurredAt: 0, model.FieldDescription: 1, model.FieldAmount: 2, model.FieldBalanceAfter: 3,
	})
	if got.Mapping.HeaderRow != -1 || !got.Complete || got.Confidence >= 1 || got.Confidence <= 0 {
		t.Errorf("cabeçalho %d, completa %v, confiança %v", got.Mapping.HeaderRow, got.Complete, got.Confidence)
	}
	if rows := normalizeAll(t, "sem cabeçalho", table, got, model.TargetBankStatement); len(rows) != 4 {
		t.Errorf("registros: %+v", rows)
	}

	// Extrato em ordem inversa (mais recente primeiro): o saldo acumulado ainda é reconhecido.
	reversed := tableOf(-1, table.Rows[3], table.Rows[2], table.Rows[1], table.Rows[0])
	got = Suggest(reversed, model.TargetBankStatement)
	if got.Mapping.Columns[model.FieldAmount] != 2 || got.Mapping.Columns[model.FieldBalanceAfter] != 3 || !got.Complete {
		t.Errorf("ordem inversa: %+v", got.Mapping.Columns)
	}

	// Uma única coluna de valores: é o valor.
	single := tableOf(-1,
		[]string{"13/12/2026", "PIX RECEBIDO", "1.234,56"},
		[]string{"14/12/2026", "TARIFA", "-34,56"},
	)
	got = Suggest(single, model.TargetBankStatement)
	if got.Mapping.Columns[model.FieldAmount] != 2 || !got.Complete {
		t.Errorf("coluna única: %+v", got.Mapping.Columns)
	}
}

// Duas colunas numéricas sem relação de saldo: melhor não mapear do que mapear errado.
func TestSuggestNaoAdivinha(t *testing.T) {
	table := tableOf(-1,
		[]string{"13/12/2026", "VENDA 1", "100,00", "97,00"},
		[]string{"14/12/2026", "VENDA 2", "200,00", "194,00"},
		[]string{"15/12/2026", "VENDA 3", "300,00", "291,00"},
	)
	got := Suggest(table, model.TargetBankStatement)
	if _, mapped := got.Mapping.Columns[model.FieldAmount]; mapped || got.Complete {
		t.Errorf("valor adivinhado: %+v", got.Mapping.Columns)
	}
	if !reflect.DeepEqual(got.Missing, []model.Field{model.FieldAmount}) || got.Reasons[model.FieldAmount] == "" {
		t.Errorf("faltando %v, motivo %q", got.Missing, got.Reasons[model.FieldAmount])
	}
	if got.Confidence > 0.4 {
		t.Errorf("confiança alta demais para sugestão incompleta: %v", got.Confidence)
	}
	if problems := CheckMapping(got.Mapping, table, model.TargetBankStatement); findIssue(problems, model.CodeRequired) == nil {
		t.Errorf("CheckMapping deveria acusar o valor faltando: %+v", problems)
	}

	// A coluna de saldo nunca é proposta como valor.
	onlyBalance := tableOf(0,
		[]string{"Data", "Histórico", "Saldo"},
		[]string{"13/12/2026", "PIX", "2.234,56"},
		[]string{"14/12/2026", "TARIFA", "2.200,00"},
	)
	got = Suggest(onlyBalance, model.TargetBankStatement)
	if _, mapped := got.Mapping.Columns[model.FieldAmount]; mapped || got.Complete || got.Mapping.Columns[model.FieldBalanceAfter] != 2 {
		t.Errorf("saldo como valor: %+v", got.Mapping.Columns)
	}
	// No destino transactions o saldo também não vira valor.
	got = Suggest(onlyBalance, model.TargetTransactions)
	if len(got.Mapping.Columns) != 2 || got.Complete || !reflect.DeepEqual(got.Missing, []model.Field{model.FieldGrossAmount}) {
		t.Errorf("saldo em transações: %+v faltando %v", got.Mapping.Columns, got.Missing)
	}

	// Identificador que se repete não é identificador único.
	repeated := tableOf(0,
		[]string{"Data", "Histórico", "ID", "Valor"},
		[]string{"13/12/2026", "PIX", "0", "10,00"},
		[]string{"14/12/2026", "TARIFA", "0", "-5,00"},
	)
	got = Suggest(repeated, model.TargetBankStatement)
	if _, mapped := got.Mapping.Columns[model.FieldExternalID]; mapped || got.Mapping.Columns[model.FieldDocumentNumber] != 2 {
		t.Errorf("identificador repetido: %+v", got.Mapping.Columns)
	}

	// Em relatório de vendas, "Tipo" com Crédito/Débito é modalidade do cartão, não sentido.
	cardType := tableOf(0,
		[]string{"Data", "Tipo", "Valor"},
		[]string{"13/12/2026", "Crédito", "10,00"},
		[]string{"14/12/2026", "Débito", "5,00"},
	)
	got = Suggest(cardType, model.TargetTransactions)
	if _, mapped := got.Mapping.Columns[model.FieldDirection]; mapped || got.Mapping.AmountMode != model.AmountSigned {
		t.Errorf("modalidade de cartão como sentido: %+v", got.Mapping)
	}

	// Coluna de percentual não é taxa em dinheiro; vencimento não é data da transação.
	percent := tableOf(0,
		[]string{"Data de vencimento", "Data da venda", "Valor", "Taxa"},
		[]string{"20/12/2026", "13/12/2026", "10,00", "3,5%"},
	)
	got = Suggest(percent, model.TargetTransactions)
	if _, mapped := got.Mapping.Columns[model.FieldFeeAmount]; mapped || got.Mapping.Columns[model.FieldOccurredAt] != 1 {
		t.Errorf("percentual e vencimento: %+v", got.Mapping.Columns)
	}
}

func TestSuggestModosPelasColunas(t *testing.T) {
	// Relatório só de saídas: a coluna vira o valor e todas as linhas são saídas.
	onlyDebit := tableOf(0,
		[]string{"Data", "Descrição", "Saídas"},
		[]string{"13/12/2026", "ALUGUEL", "1.500,00"},
		[]string{"14/12/2026", "ENERGIA", "320,45"},
	)
	got := Suggest(onlyDebit, model.TargetBankStatement)
	expectColumns(t, "só saídas", got, map[model.Field]int{model.FieldOccurredAt: 0, model.FieldDescription: 1, model.FieldAmount: 2})
	if got.Mapping.AmountMode != model.AmountAllOutflow || !got.Complete {
		t.Errorf("só saídas: modo %q, completa %v", got.Mapping.AmountMode, got.Complete)
	}
	rows := normalizeAll(t, "só saídas", onlyDebit, got, model.TargetBankStatement)
	if len(rows) != 2 || rows[0].Direction != DirectionOutflow || rows[0].Amount != "1500.000000" {
		t.Errorf("só saídas: %+v", rows)
	}

	onlyCredit := tableOf(0,
		[]string{"Data", "Crédito"},
		[]string{"13/12/2026", "1.500,00"},
	)
	got = Suggest(onlyCredit, model.TargetTransactions)
	if got.Mapping.AmountMode != model.AmountAllInflow || got.Mapping.Columns[model.FieldAmount] != 1 || !got.Complete {
		t.Errorf("só entradas: %+v", got.Mapping)
	}
	if rows := normalizeAll(t, "só entradas", onlyCredit, got, model.TargetTransactions); len(rows) != 1 || rows[0].Direction != DirectionInflow {
		t.Errorf("só entradas: %+v", rows)
	}

	// Com coluna de valor, as colunas de débito e crédito ficam de fora: o mapeamento precisa ser coerente.
	mixed := tableOf(0,
		[]string{"Data", "Valor", "Débito", "Crédito", "Valor bruto"},
		[]string{"13/12/2026", "-10,00", "10,00", "", "10,00"},
		[]string{"14/12/2026", "25,50", "", "25,50", "25,50"},
	)
	got = Suggest(mixed, model.TargetBankStatement)
	expectColumns(t, "valor com débito e crédito", got, map[model.Field]int{model.FieldOccurredAt: 0, model.FieldAmount: 1})
	if got.Mapping.AmountMode != model.AmountSigned {
		t.Errorf("valor com débito e crédito: modo %q", got.Mapping.AmountMode)
	}
	normalizeAll(t, "valor com débito e crédito", mixed, got, model.TargetBankStatement)
	// Em transações, o valor bruto prevalece sobre a coluna genérica de valor.
	got = Suggest(mixed, model.TargetTransactions)
	expectColumns(t, "bruto prevalece", got, map[model.Field]int{model.FieldOccurredAt: 0, model.FieldGrossAmount: 4})
	normalizeAll(t, "bruto prevalece", mixed, got, model.TargetTransactions)

	// Valor com cabeçalho e saldo sem cabeçalho: o saldo é reconhecido pela soma acumulada.
	unnamedBalance := tableOf(0,
		[]string{"Data", "Histórico", "Valor", ""},
		[]string{"13/12/2026", "PIX", "100,00", "1.100,00"},
		[]string{"14/12/2026", "TARIFA", "-10,00", "1.090,00"},
		[]string{"15/12/2026", "TED", "-90,00", "1.000,00"},
	)
	got = Suggest(unnamedBalance, model.TargetBankStatement)
	if got.Mapping.Columns[model.FieldBalanceAfter] != 3 || got.Mapping.Columns[model.FieldAmount] != 2 {
		t.Errorf("saldo sem cabeçalho: %+v", got.Mapping.Columns)
	}

	// Texto que menciona percentual continua sendo histórico.
	withPercent := tableOf(0,
		[]string{"Data", "Histórico", "Valor"},
		[]string{"13/12/2026", "RENDIMENTO CDB 100% CDI", "1,23"},
		[]string{"14/12/2026", "RENDIMENTO CDB 100% CDI", "1,24"},
	)
	got = Suggest(withPercent, model.TargetBankStatement)
	if got.Mapping.Columns[model.FieldDescription] != 1 || !got.Complete {
		t.Errorf("histórico com percentual: %+v", got.Mapping.Columns)
	}
}

func TestSuggestTabelaInutil(t *testing.T) {
	cases := map[string]parsed.Table{
		"texto":            tableOf(-1, []string{"foo", "bar"}, []string{"baz", "qux"}),
		"vazia":            tableOf(-1),
		"só cabeçalho":     tableOf(0, []string{"Nome", "Endereço"}),
		"cabeçalho alheio": tableOf(0, []string{"Produto", "Estoque"}, []string{"Parafuso", "muitos"}),
	}
	for name, table := range cases {
		for _, target := range []model.Target{model.TargetBankStatement, model.TargetTransactions} {
			got := Suggest(table, target)
			if got.Complete || len(got.Missing) != 2 || got.Confidence != 0 {
				t.Errorf("%s/%s: completa %v, faltando %v, confiança %v", name, target, got.Complete, got.Missing, got.Confidence)
			}
			if _, mapped := got.Mapping.Columns[model.FieldAmount]; mapped {
				t.Errorf("%s/%s: valor mapeado em tabela inútil", name, target)
			}
			if problems := CheckMapping(got.Mapping, table, target); len(problems) == 0 {
				t.Errorf("%s/%s: CheckMapping deveria recusar a sugestão incompleta", name, target)
			}
		}
	}
	if got := Suggest(tableOf(0, []string{"Data", "Valor"}), "contracts"); got.Complete || len(got.Mapping.Columns) != 0 {
		t.Errorf("destino desconhecido: %+v", got)
	}
}

func TestSuggestAmbiguidades(t *testing.T) {
	table := tableOf(0,
		[]string{"Data", "Histórico", "Valor"},
		[]string{"01/02/2026", "PIX", "1.234"},
		[]string{"03/04/2026", "TED", "2.500"},
	)
	got := Suggest(table, model.TargetBankStatement)
	if got.Mapping.DateFormat != "" || got.Mapping.DecimalStyle != "" {
		t.Errorf("formatos ambíguos não podem ser adivinhados: %q %q", got.Mapping.DateFormat, got.Mapping.DecimalStyle)
	}
	if !got.Complete || got.Confidence >= 0.75 {
		t.Errorf("completa %v, confiança %v", got.Complete, got.Confidence)
	}
	if !strings.Contains(got.Reasons[model.FieldOccurredAt], "ambíguo") || !strings.Contains(got.Reasons[model.FieldAmount], "ambíguo") {
		t.Errorf("as ambiguidades precisam ser explicadas: %v", got.Reasons)
	}
	// Sem a decisão do operador, as linhas ficam inválidas com o motivo, nunca com valor chutado.
	normalized, issues := Row(table.Rows[1], got.Mapping, bankOptions())
	if findIssue(issues, model.CodeAmbiguousDate) == nil || findIssue(issues, model.CodeAmbiguousAmount) == nil || normalized.Amount != "" {
		t.Errorf("linha ambígua: %+v %+v", normalized, issues)
	}
}

func TestSuggestCabecalhosSinonimos(t *testing.T) {
	cases := []struct {
		target model.Target
		header string
		sample string
		want   model.Field
	}{
		{model.TargetBankStatement, "Data", "13/12/2026", model.FieldOccurredAt},
		{model.TargetBankStatement, "DATA MOVIMENTO", "13/12/2026", model.FieldOccurredAt},
		{model.TargetBankStatement, "Dt. Lançamento", "13/12/2026", model.FieldOccurredAt},
		{model.TargetBankStatement, "Date", "2026-12-13", model.FieldOccurredAt},
		{model.TargetBankStatement, "Histórico", "PIX", model.FieldDescription},
		{model.TargetBankStatement, "Descrição", "PIX", model.FieldDescription},
		{model.TargetBankStatement, "Lançamento", "PIX", model.FieldDescription},
		{model.TargetBankStatement, "Documento", "123", model.FieldDocumentNumber},
		{model.TargetBankStatement, "Nº Doc.", "123", model.FieldDocumentNumber},
		{model.TargetBankStatement, "Referência", "123", model.FieldDocumentNumber},
		{model.TargetBankStatement, "Valor", "10,00", model.FieldAmount},
		{model.TargetBankStatement, "Valor (R$)", "10,00", model.FieldAmount},
		{model.TargetBankStatement, "Saldo", "10,00", model.FieldBalanceAfter},
		{model.TargetBankStatement, "Saldo (R$)", "10,00", model.FieldBalanceAfter},
		{model.TargetBankStatement, "Tipo", "PIX", model.FieldMovementType},
		{model.TargetBankStatement, "Favorecido", "Maria", model.FieldCounterpartyName},
		{model.TargetBankStatement, "CPF/CNPJ", "529.982.247-25", model.FieldCounterpartyTaxID},
		{model.TargetBankStatement, "Moeda", "BRL", model.FieldCurrency},
		{model.TargetTransactions, "Data da transação", "13/12/2026", model.FieldOccurredAt},
		{model.TargetTransactions, "Data de pagamento", "13/12/2026", model.FieldSettledAt},
		{model.TargetTransactions, "Data de crédito", "13/12/2026", model.FieldSettledAt},
		{model.TargetTransactions, "Competência", "13/12/2026", model.FieldCompetenceDate},
		{model.TargetTransactions, "Valor Bruto", "10,00", model.FieldGrossAmount},
		{model.TargetTransactions, "Valor Líquido", "10,00", model.FieldNetAmount},
		{model.TargetTransactions, "Tarifa", "1,00", model.FieldFeeAmount},
		{model.TargetTransactions, "Valor da taxa", "1,00", model.FieldFeeAmount},
		{model.TargetTransactions, "Desconto", "1,00", model.FieldDiscountAmount},
		{model.TargetTransactions, "Imposto", "1,00", model.FieldTaxAmount},
		{model.TargetTransactions, "Parcela", "1/3", model.FieldInstallment},
		{model.TargetTransactions, "Parcela", "1", model.FieldInstallmentNumber},
		{model.TargetTransactions, "Pagador", "Maria", model.FieldCounterpartyName},
		{model.TargetTransactions, "Sacado", "Maria", model.FieldCounterpartyName},
		{model.TargetTransactions, "NSU", "998877", model.FieldExternalID},
		{model.TargetTransactions, "TID", "998877", model.FieldExternalID},
		{model.TargetTransactions, "Id da Transação", "998877", model.FieldExternalID},
		{model.TargetTransactions, "Referência", "PED-1", model.FieldExternalReference},
		{model.TargetTransactions, "Situação", "Pago", model.FieldStatus},
		{model.TargetTransactions, "Status", "pendente", model.FieldStatus},
		{model.TargetTransactions, "Tipo", "Venda", model.FieldKind},
		{model.TargetTransactions, "CNPJ do pagador", "11.222.333/0001-81", model.FieldCounterpartyTaxID},
	}
	for _, c := range cases {
		table := tableOf(0, []string{"X", c.header}, []string{"", c.sample})
		got := Suggest(table, c.target)
		column, ok := got.Mapping.Columns[c.want]
		// A data de liquidação, quando é a única data, também é proposta como data da transação.
		if !ok || column != 1 {
			t.Errorf("%s: cabeçalho %q com %q → %v, esperado %q na coluna 1", c.target, c.header, c.sample, got.Mapping.Columns, c.want)
		}
	}
}

func TestDataRows(t *testing.T) {
	table := tableOf(1, []string{"título"}, []string{"Data", "Valor"}, []string{"a"}, []string{"b"}, []string{"c"}, []string{"total"})
	cases := []struct {
		header int
		skip   []int
		want   []int
	}{
		{1, nil, []int{2, 3, 4, 5}},
		{1, []int{5}, []int{2, 3, 4}},
		{1, []int{5, 2, 99, -1, 0}, []int{3, 4}},
		{-1, nil, []int{0, 1, 2, 3, 4, 5}},
		{0, []int{1}, []int{2, 3, 4, 5}},
		{5, nil, []int{}},
		{-7, nil, []int{0, 1, 2, 3, 4, 5}},
	}
	for _, c := range cases {
		got := DataRows(table, model.Mapping{HeaderRow: c.header, SkipRows: c.skip})
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("DataRows(cabeçalho %d, ignorar %v) = %v, esperado %v", c.header, c.skip, got, c.want)
		}
	}
}

func TestCheckMapping(t *testing.T) {
	table := tableOf(0,
		[]string{"Data", "Histórico", "Valor", "Débito", "Crédito", "D/C"},
		[]string{"13/12/2026", "PIX", "10,00", "", "10,00", "C"},
	)
	valid := func() model.Mapping {
		return model.Mapping{HeaderRow: 0, Columns: columns(model.FieldOccurredAt, 0, model.FieldDescription, 1, model.FieldAmount, 2), AmountMode: model.AmountSigned}
	}
	if problems := CheckMapping(valid(), table, model.TargetBankStatement); len(problems) != 0 {
		t.Fatalf("mapeamento válido recusado: %+v", problems)
	}
	if problems := CheckMapping(valid(), table, model.TargetTransactions); len(problems) != 0 {
		t.Fatalf("\"amount\" vale como valor bruto em transações: %+v", problems)
	}

	cases := []struct {
		name   string
		target model.Target
		change func(m *model.Mapping)
		code   string
		field  model.Field
	}{
		{"sem data", model.TargetBankStatement, func(m *model.Mapping) { delete(m.Columns, model.FieldOccurredAt) }, model.CodeRequired, model.FieldOccurredAt},
		{"sem valor", model.TargetBankStatement, func(m *model.Mapping) { delete(m.Columns, model.FieldAmount) }, model.CodeRequired, model.FieldAmount},
		{"sem valor bruto", model.TargetTransactions, func(m *model.Mapping) { delete(m.Columns, model.FieldAmount) }, model.CodeRequired, model.FieldGrossAmount},
		{"modo vazio", model.TargetBankStatement, func(m *model.Mapping) { m.AmountMode = "" }, CodeInvalidMapping, model.FieldAmount},
		{"modo desconhecido", model.TargetBankStatement, func(m *model.Mapping) { m.AmountMode = "x" }, CodeInvalidMapping, model.FieldAmount},
		{"coluna além da tabela", model.TargetBankStatement, func(m *model.Mapping) { m.Columns[model.FieldAmount] = 6 }, CodeInvalidMapping, model.FieldAmount},
		{"coluna negativa", model.TargetBankStatement, func(m *model.Mapping) { m.Columns[model.FieldDescription] = -1 }, CodeInvalidMapping, model.FieldDescription},
		{"mesma coluna para data e valor", model.TargetBankStatement, func(m *model.Mapping) { m.Columns[model.FieldAmount] = 0 }, CodeInvalidMapping, model.FieldOccurredAt},
		{"campo de outro destino", model.TargetBankStatement, func(m *model.Mapping) { m.Columns[model.FieldNetAmount] = 3 }, CodeInvalidMapping, model.FieldNetAmount},
		{"campo inexistente", model.TargetBankStatement, func(m *model.Mapping) { m.Columns["iban"] = 3 }, CodeInvalidMapping, "iban"},
		{"saldo em transações", model.TargetTransactions, func(m *model.Mapping) { m.Columns[model.FieldBalanceAfter] = 3 }, CodeInvalidMapping, model.FieldBalanceAfter},
		{"débito no modo com sinal", model.TargetBankStatement, func(m *model.Mapping) { m.Columns[model.FieldDebit] = 3 }, CodeInvalidMapping, model.FieldDebit},
		{"sentido no modo com sinal", model.TargetBankStatement, func(m *model.Mapping) { m.Columns[model.FieldDirection] = 5 }, CodeInvalidMapping, model.FieldDirection},
		{"modo de sentido sem a coluna", model.TargetBankStatement, func(m *model.Mapping) { m.AmountMode = model.AmountDirectionColumn }, model.CodeRequired, model.FieldDirection},
		{"débito e crédito sem crédito", model.TargetBankStatement, func(m *model.Mapping) {
			m.AmountMode = model.AmountDebitCredit
			delete(m.Columns, model.FieldAmount)
			m.Columns[model.FieldDebit] = 3
		}, model.CodeRequired, model.FieldCredit},
		{"débito e crédito com valor", model.TargetBankStatement, func(m *model.Mapping) {
			m.AmountMode = model.AmountDebitCredit
			m.Columns[model.FieldDebit] = 3
			m.Columns[model.FieldCredit] = 4
		}, CodeInvalidMapping, model.FieldAmount},
		{"valor e valor bruto juntos", model.TargetTransactions, func(m *model.Mapping) { m.Columns[model.FieldGrossAmount] = 3 }, CodeInvalidMapping, model.FieldAmount},
		{"parcela das duas formas", model.TargetTransactions, func(m *model.Mapping) {
			m.Columns[model.FieldInstallment] = 3
			m.Columns[model.FieldInstallmentNumber] = 4
		}, CodeInvalidMapping, model.FieldInstallment},
		{"total de parcelas sem número", model.TargetTransactions, func(m *model.Mapping) { m.Columns[model.FieldInstallmentTotal] = 3 }, CodeInvalidMapping, model.FieldInstallmentTotal},
		{"formato de data", model.TargetBankStatement, func(m *model.Mapping) { m.DateFormat = "dd/mm" }, CodeInvalidMapping, model.FieldOccurredAt},
		{"estilo decimal", model.TargetBankStatement, func(m *model.Mapping) { m.DecimalStyle = "pt" }, CodeInvalidMapping, ""},
		{"fuso", model.TargetBankStatement, func(m *model.Mapping) { m.Timezone = "Marte/Olympus" }, CodeInvalidMapping, model.FieldOccurredAt},
		{"moeda padrão", model.TargetBankStatement, func(m *model.Mapping) { m.DefaultCurrency = "REAL1" }, model.CodeInvalidCurrency, model.FieldCurrency},
		{"tipo padrão", model.TargetTransactions, func(m *model.Mapping) { m.DefaultKind = "venda" }, model.CodeInvalidKind, model.FieldKind},
		{"cabeçalho fora da tabela", model.TargetBankStatement, func(m *model.Mapping) { m.HeaderRow = 2 }, CodeInvalidMapping, ""},
		{"sem linhas de dados", model.TargetBankStatement, func(m *model.Mapping) { m.SkipRows = []int{1} }, CodeInvalidMapping, ""},
		{"linha ignorada fora da tabela", model.TargetBankStatement, func(m *model.Mapping) { m.SkipRows = []int{9} }, CodeInvalidMapping, ""},
	}
	for _, c := range cases {
		m := valid()
		c.change(&m)
		problems := CheckMapping(m, table, c.target)
		expectIssue(t, c.name, problems, c.code, model.SeverityError, c.field)
	}

	// Combinações coerentes de cada modo.
	accepted := map[string]model.Mapping{
		"débito e crédito": {HeaderRow: 0, AmountMode: model.AmountDebitCredit,
			Columns: columns(model.FieldOccurredAt, 0, model.FieldDebit, 3, model.FieldCredit, 4)},
		"coluna de sentido": {HeaderRow: 0, AmountMode: model.AmountDirectionColumn,
			Columns: columns(model.FieldOccurredAt, 0, model.FieldAmount, 2, model.FieldDirection, 5)},
		"tudo entrada": {HeaderRow: 0, AmountMode: model.AmountAllInflow, Timezone: "America/Manaus", DateFormat: DateDMY,
			DecimalStyle: StyleBR, DefaultCurrency: "usd", Columns: columns(model.FieldOccurredAt, 0, model.FieldAmount, 2)},
		"colunas compartilhadas compatíveis": {HeaderRow: 0, AmountMode: model.AmountSigned,
			Columns: columns(model.FieldOccurredAt, 0, model.FieldAmount, 2, model.FieldDescription, 1, model.FieldCounterpartyName, 1)},
	}
	for name, m := range accepted {
		if problems := CheckMapping(m, table, model.TargetBankStatement); len(problems) != 0 {
			t.Errorf("%s: recusado: %+v", name, problems)
		}
	}
	if problems := CheckMapping(valid(), table, "contracts"); len(problems) != 1 || problems[0].Code != CodeInvalidMapping {
		t.Errorf("destino desconhecido: %+v", problems)
	}
}

func TestCatalogo(t *testing.T) {
	for _, target := range []model.Target{model.TargetBankStatement, model.TargetTransactions} {
		fields := Fields(target)
		seen := map[model.Field]bool{}
		known := map[model.Field]bool{}
		for _, field := range model.AllFields {
			known[field] = true
		}
		required := 0
		for _, info := range fields {
			if !known[info.Key] || seen[info.Key] || strings.TrimSpace(info.Label) == "" || strings.TrimSpace(info.Description) == "" {
				t.Errorf("%s: campo inválido no catálogo: %+v", target, info)
			}
			seen[info.Key] = true
			if info.Required {
				required++
			}
		}
		if !seen[model.FieldOccurredAt] || !seen[model.FieldAmount] || !seen[model.FieldDebit] || !seen[model.FieldCredit] || required != 2 {
			t.Errorf("%s: catálogo incompleto (%d obrigatórios)", target, required)
		}
		modes := AmountModes(target)
		if len(modes) != 5 {
			t.Errorf("%s: %d modos de valor", target, len(modes))
		}
		for _, mode := range modes {
			if !validAmountMode(mode.Key) || strings.TrimSpace(mode.Label) == "" {
				t.Errorf("%s: modo inválido: %+v", target, mode)
			}
		}
	}
	if bank := Fields(model.TargetBankStatement); len(bank) == 0 || bank[0].Key != model.FieldOccurredAt {
		t.Errorf("a data é o primeiro campo do extrato")
	}
	for _, field := range []model.Field{model.FieldNetAmount, model.FieldKind, model.FieldStatus, model.FieldInstallment, model.FieldSettledAt} {
		if applicable(model.TargetBankStatement, field) {
			t.Errorf("%q não pertence ao extrato", field)
		}
	}
	for _, field := range []model.Field{model.FieldBalanceAfter, model.FieldMovementType, model.FieldDocumentNumber} {
		if applicable(model.TargetTransactions, field) {
			t.Errorf("%q não pertence a transações", field)
		}
	}
	if len(Fields("contracts")) != 0 || len(AmountModes("contracts")) != 0 {
		t.Errorf("destino desconhecido não tem catálogo")
	}
	// Devolve cópia: alterar o resultado não altera o catálogo.
	Fields(model.TargetBankStatement)[0].Label = "alterado"
	if Fields(model.TargetBankStatement)[0].Label == "alterado" {
		t.Errorf("Fields devolveu o catálogo interno, não uma cópia")
	}
}
