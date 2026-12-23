package normalize

import (
	"sort"
	"strings"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// DataRows devolve os índices de table.Rows que são linhas de dados: as posteriores a
// m.HeaderRow (todas, quando ele é -1) que não estão em m.SkipRows. Nada além disso é filtrado:
// linha de total ou rodapé que não esteja em SkipRows falha na validação e fica em staging como
// inválida, com o motivo.
func DataRows(table parsed.Table, m model.Mapping) []int {
	skip := make(map[int]bool, len(m.SkipRows))
	for _, index := range m.SkipRows {
		skip[index] = true
	}
	first := m.HeaderRow + 1
	if first < 0 {
		first = 0
	}
	out := make([]int, 0, len(table.Rows))
	for index := first; index < len(table.Rows); index++ {
		if !skip[index] {
			out = append(out, index)
		}
	}
	return out
}

func tableWidth(table parsed.Table) int {
	width := 0
	for _, row := range table.Rows {
		if len(row) > width {
			width = len(row)
		}
	}
	return width
}

// Pares de campos que podem ler a mesma coluna sem contradição.
var compatibleFields = map[[2]model.Field]bool{
	{model.FieldOccurredAt, model.FieldSettledAt}:             true,
	{model.FieldOccurredAt, model.FieldCompetenceDate}:        true,
	{model.FieldSettledAt, model.FieldCompetenceDate}:         true,
	{model.FieldDescription, model.FieldCounterpartyName}:     true,
	{model.FieldDescription, model.FieldMovementType}:         true,
	{model.FieldDirection, model.FieldMovementType}:           true,
	{model.FieldExternalID, model.FieldDocumentNumber}:        true,
	{model.FieldExternalID, model.FieldExternalReference}:     true,
	{model.FieldDocumentNumber, model.FieldExternalReference}: true,
}

func compatible(a, b model.Field) bool {
	return compatibleFields[[2]model.Field{a, b}] || compatibleFields[[2]model.Field{b, a}]
}

// CheckMapping confere se o mapeamento está completo e coerente para a tabela e o destino.
// Resultado vazio significa que as linhas podem ser normalizadas com ele.
func CheckMapping(m model.Mapping, table parsed.Table, target model.Target) []model.Issue {
	var found issues
	if target != model.TargetBankStatement && target != model.TargetTransactions {
		found.fail("", CodeInvalidMapping, "Destino de importação desconhecido: %q.", string(target))
		return found
	}
	label := func(field model.Field) string { return fieldLabel(target, field) }

	if m.HeaderRow < -1 || m.HeaderRow >= len(table.Rows) {
		found.fail("", CodeInvalidMapping, "A linha de cabeçalho (%d) está fora da tabela, que tem %d linhas.", m.HeaderRow, len(table.Rows))
	} else if len(DataRows(table, m)) == 0 {
		found.fail("", CodeInvalidMapping, "A tabela não tem nenhuma linha de dados depois do cabeçalho e das linhas ignoradas.")
	}
	for _, index := range m.SkipRows {
		if index < 0 || index >= len(table.Rows) {
			found.fail("", CodeInvalidMapping, "A linha ignorada %d está fora da tabela, que tem %d linhas.", index, len(table.Rows))
			break
		}
	}
	if !validDateFormat(m.DateFormat) {
		found.fail(model.FieldOccurredAt, CodeInvalidMapping, "Formato de data desconhecido: %q (use dmy, mdy ou ymd).", m.DateFormat)
	}
	if !validStyle(m.DecimalStyle) {
		found.fail("", CodeInvalidMapping, "Separador decimal desconhecido: %q (use br ou us).", m.DecimalStyle)
	}
	if _, err := loadLocation(m.Timezone); err != nil {
		found.fail(model.FieldOccurredAt, CodeInvalidMapping, "Fuso horário desconhecido: %q.", m.Timezone)
	}
	if strings.TrimSpace(m.DefaultCurrency) != "" {
		if _, ok := parseCurrency(m.DefaultCurrency); !ok {
			found.fail(model.FieldCurrency, model.CodeInvalidCurrency, "A moeda padrão %q não é um código de moeda ISO 4217.", m.DefaultCurrency)
		}
	}
	if kind := strings.TrimSpace(m.DefaultKind); kind != "" && target == model.TargetTransactions && !canonicalKind(kind) {
		found.fail(model.FieldKind, model.CodeInvalidKind, "O tipo padrão %q não é um tipo de transação conhecido.", m.DefaultKind)
	}

	// Ordem fixa dos campos, para que o resultado seja determinístico.
	fields := make([]model.Field, 0, len(m.Columns))
	for field := range m.Columns {
		fields = append(fields, field)
	}
	sort.Slice(fields, func(a, b int) bool { return fields[a] < fields[b] })

	width := tableWidth(table)
	mapped := make(map[model.Field]bool, len(fields))
	byColumn := make(map[int][]model.Field)
	for _, field := range fields {
		index := m.Columns[field]
		if !applicable(target, field) {
			found.fail(field, CodeInvalidMapping, "O campo %q não existe para este destino de importação.", string(field))
			continue
		}
		if index < 0 || index >= width {
			found.fail(field, CodeInvalidMapping, "%s: a coluna %d não existe na tabela, que tem %d colunas.", label(field), index+1, width)
			continue
		}
		mapped[field] = true
		byColumn[index] = append(byColumn[index], field)
	}
	columns := make([]int, 0, len(byColumn))
	for index := range byColumn {
		columns = append(columns, index)
	}
	sort.Ints(columns)
	for _, index := range columns {
		sharing := byColumn[index]
		for a := 0; a < len(sharing); a++ {
			for b := a + 1; b < len(sharing); b++ {
				if !compatible(sharing[a], sharing[b]) {
					found.fail(sharing[b], CodeInvalidMapping, "A coluna %d está mapeada para \"%s\" e para \"%s\", que não podem ler a mesma coluna.",
						index+1, label(sharing[a]), label(sharing[b]))
				}
			}
		}
	}

	if !mapped[model.FieldOccurredAt] {
		found.fail(model.FieldOccurredAt, model.CodeRequired, "Falta indicar a coluna de \"%s\".", label(model.FieldOccurredAt))
	}
	found = append(found, checkAmountMode(m, target, mapped)...)

	if target == model.TargetTransactions {
		combined := mapped[model.FieldInstallment]
		number, total := mapped[model.FieldInstallmentNumber], mapped[model.FieldInstallmentTotal]
		if combined && (number || total) {
			found.fail(model.FieldInstallment, CodeInvalidMapping,
				"Mapeie a parcela em uma coluna única (\"3/12\") ou em colunas separadas de número e total, não das duas formas.")
		}
		if total && !number && !combined {
			found.fail(model.FieldInstallmentTotal, CodeInvalidMapping,
				"O total de parcelas só pode ser importado junto com o número da parcela.")
		}
	}
	return found
}

func checkAmountMode(m model.Mapping, target model.Target, mapped map[model.Field]bool) issues {
	var found issues
	label := func(field model.Field) string { return fieldLabel(target, field) }
	if !validAmountMode(m.AmountMode) {
		found.fail(model.FieldAmount, CodeInvalidMapping, "Modo de valor desconhecido: %q.", string(m.AmountMode))
		return found
	}
	main := model.FieldAmount
	hasMain := mapped[model.FieldAmount]
	if target == model.TargetTransactions {
		main = model.FieldGrossAmount
		hasMain = mapped[model.FieldAmount] || mapped[model.FieldGrossAmount]
		if mapped[model.FieldAmount] && mapped[model.FieldGrossAmount] {
			found.fail(model.FieldAmount, CodeInvalidMapping,
				"\"%s\" e \"%s\" estão mapeados ao mesmo tempo; os dois alimentam o valor bruto. Mantenha só um.",
				label(model.FieldAmount), label(model.FieldGrossAmount))
		}
	}

	if m.AmountMode == model.AmountDebitCredit {
		for _, field := range []model.Field{model.FieldDebit, model.FieldCredit} {
			if !mapped[field] {
				found.fail(field, model.CodeRequired, "O modo de débito e crédito exige a coluna de \"%s\".", label(field))
			}
		}
		if hasMain {
			found.fail(main, CodeInvalidMapping,
				"No modo de débito e crédito o valor vem dessas duas colunas; remova o mapeamento da coluna de valor.")
		}
	} else {
		if !hasMain {
			found.fail(main, model.CodeRequired, "Falta indicar a coluna de \"%s\".", label(main))
		}
		for _, field := range []model.Field{model.FieldDebit, model.FieldCredit} {
			if mapped[field] {
				found.fail(field, CodeInvalidMapping,
					"A coluna de \"%s\" só é usada no modo de débito e crédito em colunas separadas.", label(field))
			}
		}
	}

	switch {
	case m.AmountMode == model.AmountDirectionColumn && !mapped[model.FieldDirection]:
		found.fail(model.FieldDirection, model.CodeRequired, "O modo de valor com coluna de sentido exige a coluna de \"%s\".", label(model.FieldDirection))
	case m.AmountMode != model.AmountDirectionColumn && mapped[model.FieldDirection]:
		found.fail(model.FieldDirection, CodeInvalidMapping,
			"A coluna de \"%s\" só é usada no modo de valor com coluna de sentido.", label(model.FieldDirection))
	}
	return found
}
