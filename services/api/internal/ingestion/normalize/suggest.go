package normalize

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// suggestSampleRows é quantas linhas de dados a sugestão examina.
const suggestSampleRows = 200

// fieldBlocked marca coluna cujo cabeçalho foi reconhecido como algo que não deve ser mapeado
// (saldo em relatório de transações, vencimento, quantidade, percentual): ela não entra na
// dedução por conteúdo.
const fieldBlocked model.Field = "-"

// Origem da evidência de um campo sugerido.
const (
	evidenceContent = 1 // só o conteúdo da coluna
	evidenceHeader  = 2 // só o cabeçalho (coluna sem dados na amostra)
	evidenceBoth    = 3 // cabeçalho e conteúdo concordam
)

// columnProfile resume o conteúdo de uma coluna na amostra.
type columnProfile struct {
	index  int
	header string // texto original do cabeçalho
	key    string // cabeçalho reduzido por keyOf
	byRow  []string
	values []string // células não vazias

	filled       int
	dates        int
	numbers      int
	money        int // números com separador decimal ou símbolo de moeda
	percents     int
	integers     int
	directions   int
	kinds        int
	statuses     int
	installments int
	taxIDs       int
	texts        int // nem data nem número
	textLength   int
	distinct     int
}

// share informa se ao menos percent% das células preenchidas satisfazem a contagem.
func (p *columnProfile) share(count, percent int) bool {
	return p.filled > 0 && count*100 >= percent*p.filled
}

func (p *columnProfile) percentOf(count int) int {
	if p.filled == 0 {
		return 0
	}
	return count * 100 / p.filled
}

func (p *columnProfile) name() string {
	if p.header != "" {
		return fmt.Sprintf("coluna %d (%s)", p.index+1, quote(p.header))
	}
	return fmt.Sprintf("coluna %d", p.index+1)
}

func profileColumns(table parsed.Table, header int, sample []int) []*columnProfile {
	width := tableWidth(table)
	profiles := make([]*columnProfile, width)
	for column := 0; column < width; column++ {
		p := &columnProfile{index: column}
		if header >= 0 && column < len(table.Rows[header]) {
			p.header = cleanText(table.Rows[header][column], 80)
			p.key = keyOf(p.header)
		}
		seen := make(map[string]bool)
		for _, row := range sample {
			value := ""
			if column < len(table.Rows[row]) {
				value = strings.TrimSpace(strings.ReplaceAll(table.Rows[row][column], "\u00a0", " "))
			}
			p.byRow = append(p.byRow, value)
			if value == "" {
				continue
			}
			p.values = append(p.values, value)
			p.filled++
			if !seen[value] {
				seen[value] = true
				p.distinct++
			}
			p.observe(value)
		}
		profiles[column] = p
	}
	return profiles
}

func (p *columnProfile) observe(value string) {
	isDate, isNumber := false, false
	if _, err := scanDate(value, ""); err == nil || errors.Is(err, ErrAmbiguousDate) {
		isDate = true
		p.dates++
	}
	if scanned, err := scanAmount(value); err == nil {
		isNumber = true
		p.numbers++
		if scanned.hasFraction || scanned.currency != "" {
			p.money++
		}
		if scanned.shape == shapeInteger && scanned.currency == "" {
			p.integers++
		}
	}
	// Percentual é número seguido de "%"; texto que só menciona "%" ("CDB 100% CDI") não conta.
	if trimmed := strings.TrimSpace(strings.TrimSuffix(value, "%")); trimmed != value {
		if _, err := scanAmount(trimmed); err == nil {
			p.percents++
		}
	}
	if _, ok := parseDirection(value); ok {
		p.directions++
	}
	if _, ok := parseKind(value); ok {
		p.kinds++
	}
	if _, ok := parseStatus(value); ok {
		p.statuses++
	}
	if reInstallment.MatchString(strings.Trim(fold(value), " .")) {
		p.installments++
	}
	if _, result := normalizeTaxID(value); result == taxIDValid {
		p.taxIDs++
	}
	if !isDate && !isNumber {
		p.texts++
		p.textLength += utf8.RuneCountInString(value)
	}
}

func wordSet(key string) func(words ...string) bool {
	set := make(map[string]bool)
	for _, word := range strings.Fields(key) {
		set[word] = true
	}
	return func(words ...string) bool {
		for _, word := range words {
			if set[word] {
				return true
			}
		}
		return false
	}
}

// Marcador interno: data de liquidação/pagamento, que em extrato bancário pode ser a única data.
const fieldSettlementDate model.Field = "settlement-date"

// classifyHeader associa um cabeçalho a um campo. Devolve vazio para cabeçalho desconhecido e
// fieldBlocked para cabeçalho reconhecido que não deve ser mapeado. A ordem dos testes importa:
// "data de crédito" é data, "valor da taxa" é taxa, "saldo" nunca é valor.
func classifyHeader(p *columnProfile, target model.Target) model.Field {
	key := p.key
	has := wordSet(key)
	forTransactions := target == model.TargetTransactions
	only := func(transactions, bank model.Field) model.Field {
		if forTransactions {
			return transactions
		}
		return bank
	}

	switch key {
	case "":
		return ""
	case "d c", "c d", "dc", "debito credito", "credito debito", "deb cred", "cred deb",
		"entrada saida", "saida entrada", "sentido", "natureza", "in out":
		return model.FieldDirection
	}

	if has("data", "dt", "date") || key == "dia" || key == "competencia" || key == "vencimento" || key == "liquidacao" {
		switch {
		case has("competencia"):
			return only(model.FieldCompetenceDate, fieldBlocked)
		case has("vencimento", "emissao", "cancelamento", "criacao", "atualizacao", "agendamento", "estorno", "validade", "nascimento"):
			return fieldBlocked
		case has("liquidacao", "credito", "pagamento", "recebimento", "repasse", "compensacao", "deposito", "settlement", "payout", "baixa"):
			return fieldSettlementDate
		}
		return model.FieldOccurredAt
	}

	switch {
	case has("hora", "horario", "time", "bandeira", "cartao", "meio", "forma", "modalidade"):
		return fieldBlocked
	case has("cpf", "cnpj"):
		return model.FieldCounterpartyTaxID
	case has("saldo", "balance"):
		return only(fieldBlocked, model.FieldBalanceAfter)
	case has("moeda", "currency"):
		return model.FieldCurrency
	case has("parcela", "parcelas", "installment", "installments", "parc"):
		if !forTransactions {
			return fieldBlocked
		}
		plural := has("parcelas", "installments", "qtd", "qtde", "quantidade", "total")
		switch {
		case p.share(p.installments, 50):
			return model.FieldInstallment
		case plural:
			return model.FieldInstallmentTotal
		case p.filled == 0 || p.share(p.integers, 50):
			return model.FieldInstallmentNumber
		}
		return fieldBlocked
	case has("quantidade", "qtd", "qtde", "qty", "percentual", "aliquota"), p.percents > 0:
		return fieldBlocked
	case has("bruto", "bruta", "gross"):
		return only(model.FieldGrossAmount, model.FieldAmount)
	case has("liquido", "liquida", "net"):
		return only(model.FieldNetAmount, fieldBlocked)
	case has("desconto", "descontos", "discount", "abatimento"):
		return only(model.FieldDiscountAmount, fieldBlocked)
	case has("imposto", "impostos", "tributo", "tributos", "tax", "taxes", "iof", "irrf", "iss"):
		return only(model.FieldTaxAmount, fieldBlocked)
	case has("taxa", "taxas", "tarifa", "tarifas", "fee", "fees", "mdr", "comissao"):
		return only(model.FieldFeeAmount, fieldBlocked)
	case has("debito", "debitos", "debit", "saida", "saidas"):
		return model.FieldDebit
	case has("credito", "creditos", "credit", "entrada", "entradas"):
		return model.FieldCredit
	case has("valor", "vlr", "vl", "amount", "value", "montante", "quantia"), key == "total":
		return model.FieldAmount
	case has("status", "situacao"):
		return only(model.FieldStatus, fieldBlocked)
	case has("tipo", "type", "categoria"):
		// Em relatório de vendas, "Crédito"/"Débito" numa coluna "Tipo" costuma ser a modalidade do
		// cartão, não o sentido: só o extrato bancário aceita a coluna de tipo como sentido.
		switch {
		case !forTransactions && p.share(p.directions, 50):
			return model.FieldDirection
		case !forTransactions:
			return model.FieldMovementType
		case p.share(p.kinds, 50):
			return model.FieldKind
		}
		return fieldBlocked
	case (has("id", "nsu", "tid", "fitid", "identificador") || key == "codigo" || key == "codigo da transacao" || key == "codigo transacao") &&
		!has("cliente", "pagador", "comprador", "customer", "vendedor", "loja", "estabelecimento", "conta", "usuario", "produto"):
		return model.FieldExternalID
	case has("referencia", "ref", "reference", "pedido", "order", "autorizacao"):
		return only(model.FieldExternalReference, model.FieldDocumentNumber)
	case has("documento", "doc", "docto", "cheque"), key == "numero", key == "n", key == "no", key == "num":
		if p.share(p.taxIDs, 50) {
			return model.FieldCounterpartyTaxID
		}
		return only(model.FieldExternalReference, model.FieldDocumentNumber)
	case has("historico", "descricao", "lancamento", "lancamentos", "memo", "description", "detalhe", "detalhes", "observacao", "obs"):
		return model.FieldDescription
	case has("cliente", "pagador", "sacado", "favorecido", "beneficiario", "contraparte", "comprador", "customer", "payer", "fornecedor", "nome"),
		key == "razao social":
		return model.FieldCounterpartyName
	}
	return ""
}

func isDateField(field model.Field) bool {
	switch field {
	case model.FieldOccurredAt, model.FieldSettledAt, model.FieldCompetenceDate, fieldSettlementDate:
		return true
	}
	return false
}

func isMoneyField(field model.Field) bool {
	switch field {
	case model.FieldAmount, model.FieldDebit, model.FieldCredit, model.FieldGrossAmount, model.FieldNetAmount,
		model.FieldFeeAmount, model.FieldTaxAmount, model.FieldDiscountAmount, model.FieldBalanceAfter:
		return true
	}
	return false
}

// contentAgrees confere se o conteúdo da coluna sustenta o campo que o cabeçalho indica.
func contentAgrees(field model.Field, p *columnProfile) bool {
	if p.filled == 0 {
		return true
	}
	switch {
	case isDateField(field):
		return p.share(p.dates, 50)
	case isMoneyField(field):
		return p.share(p.numbers, 50) && p.percents == 0
	case field == model.FieldDirection:
		return p.share(p.directions, 50)
	case field == model.FieldStatus:
		return p.share(p.statuses, 50)
	}
	return true
}

func contentSummary(field model.Field, p *columnProfile) string {
	switch {
	case p.filled == 0:
		return "sem dados na amostra para confirmar"
	case isDateField(field):
		return fmt.Sprintf("%d%% das células são datas", p.percentOf(p.dates))
	case isMoneyField(field):
		return fmt.Sprintf("%d%% das células são valores", p.percentOf(p.numbers))
	case field == model.FieldDirection:
		return fmt.Sprintf("%d%% das células indicam entrada ou saída", p.percentOf(p.directions))
	}
	return fmt.Sprintf("%d células preenchidas na amostra", p.filled)
}

// suggester acumula a sugestão em construção.
type suggester struct {
	target   model.Target
	table    parsed.Table
	profiles []*columnProfile
	sample   []int
	columns  map[model.Field]int
	evidence map[model.Field]int
	reasons  map[model.Field]string
	claimed  map[int]bool
}

func (s *suggester) assign(field model.Field, p *columnProfile, evidence int, reason string) {
	s.columns[field] = p.index
	s.evidence[field] = evidence
	s.reasons[field] = reason
	s.claimed[p.index] = true
}

func (s *suggester) drop(field model.Field) {
	delete(s.columns, field)
	delete(s.evidence, field)
	delete(s.reasons, field)
}

func (s *suggester) has(field model.Field) bool {
	_, ok := s.columns[field]
	return ok
}

func (s *suggester) note(field model.Field, text string) {
	if current := s.reasons[field]; current != "" {
		s.reasons[field] = current + " " + text
		return
	}
	s.reasons[field] = text
}

// Suggest propõe o mapeamento de colunas de uma tabela, pelos cabeçalhos e pelo conteúdo.
//
// A sugestão prefere deixar um campo sem coluna a mapear errado: a coluna de saldo nunca é
// proposta como valor, um identificador que se repete na amostra não é proposto como
// identificador único, e duas colunas numéricas sem cabeçalho só são mapeadas quando uma é
// comprovadamente o saldo acumulado da outra. Mapping.Table fica em zero: quem conhece o índice
// da tabela no arquivo é o chamador.
func Suggest(table parsed.Table, target model.Target) model.Suggestion {
	out := model.Suggestion{
		Mapping: model.Mapping{HeaderRow: -1, Columns: map[model.Field]int{}, AmountMode: model.AmountSigned},
		Reasons: map[model.Field]string{},
	}
	if target != model.TargetBankStatement && target != model.TargetTransactions {
		return out
	}
	header := table.HeaderRow
	if header < 0 || header >= len(table.Rows) {
		header = -1
	}
	out.Mapping.HeaderRow = header

	var dataRows []int
	for index := header + 1; index < len(table.Rows); index++ {
		dataRows = append(dataRows, index)
	}
	sample := dataRows
	if len(sample) > suggestSampleRows {
		sample = sample[:suggestSampleRows]
	}
	s := &suggester{
		target:   target,
		table:    table,
		profiles: profileColumns(table, header, sample),
		sample:   sample,
		columns:  out.Mapping.Columns,
		evidence: map[model.Field]int{},
		reasons:  out.Reasons,
		claimed:  map[int]bool{},
	}

	s.fromHeaders()
	s.fromContent()
	out.Mapping.AmountMode = s.resolveAmountMode()
	s.findBalance()

	dateAmbiguous, decimalAmbiguous := s.detectFormats(&out.Mapping)
	out.Mapping.SkipRows = s.proposeSkipRows(dataRows, out.Mapping)

	required := []model.Field{model.FieldOccurredAt}
	switch out.Mapping.AmountMode {
	case model.AmountDebitCredit:
		required = append(required, model.FieldDebit, model.FieldCredit)
	case model.AmountDirectionColumn:
		required = append(required, mainAmountField(target, out.Mapping), model.FieldDirection)
	default:
		required = append(required, mainAmountField(target, out.Mapping))
	}
	found, score := 0, 0.0
	for _, field := range required {
		if !s.has(field) {
			out.Missing = append(out.Missing, field)
			continue
		}
		found++
		switch s.evidence[field] {
		case evidenceBoth:
			score += 1.0
		case evidenceHeader:
			score += 0.8
		default:
			score += 0.6
		}
	}
	out.Complete = len(out.Missing) == 0
	if out.Complete {
		out.Confidence = score / float64(len(required))
		if dateAmbiguous {
			out.Confidence -= 0.15
		}
		if decimalAmbiguous {
			out.Confidence -= 0.15
		}
	} else {
		out.Confidence = 0.4 * float64(found) / float64(len(required))
	}
	if out.Confidence < 0 {
		out.Confidence = 0
	}
	if len(out.Reasons) == 0 {
		out.Reasons = nil
	}
	return out
}

// fromHeaders mapeia as colunas cujo cabeçalho é reconhecido e cujo conteúdo não o contradiz.
func (s *suggester) fromHeaders() {
	var settlement *columnProfile
	for _, p := range s.profiles {
		field := classifyHeader(p, s.target)
		switch field {
		case "":
			continue
		case fieldBlocked:
			s.claimed[p.index] = true
			continue
		}
		if !contentAgrees(field, p) {
			// Cabeçalho e conteúdo discordam: a coluna fica de fora e não é reaproveitada por dedução.
			s.claimed[p.index] = true
			continue
		}
		if field == fieldSettlementDate {
			s.claimed[p.index] = true
			if settlement == nil {
				settlement = p
			}
			continue
		}
		if field == model.FieldExternalID && p.filled > 0 && p.distinct < p.filled {
			s.claimed[p.index] = true
			fallback := model.FieldDocumentNumber
			if s.target == model.TargetTransactions {
				fallback = model.FieldExternalReference
			}
			if !s.has(fallback) {
				s.assign(fallback, p, evidenceBoth, fmt.Sprintf(
					"%s: o cabeçalho sugere um identificador, mas os valores se repetem na amostra (%d distintos em %d); foi mapeada como referência, não como identificador único.",
					p.name(), p.distinct, p.filled))
			}
			continue
		}
		if s.has(field) {
			s.claimed[p.index] = true
			continue
		}
		evidence := evidenceBoth
		if p.filled == 0 {
			evidence = evidenceHeader
		}
		s.assign(field, p, evidence, fmt.Sprintf("%s: cabeçalho reconhecido; %s.", p.name(), contentSummary(field, p)))
	}

	if settlement == nil {
		return
	}
	evidence := evidenceBoth
	if settlement.filled == 0 {
		evidence = evidenceHeader
	}
	if s.target == model.TargetTransactions {
		s.assign(model.FieldSettledAt, settlement, evidence, fmt.Sprintf(
			"%s: cabeçalho de data de liquidação ou pagamento; %s.", settlement.name(), contentSummary(model.FieldSettledAt, settlement)))
	}
	if !s.has(model.FieldOccurredAt) {
		s.assign(model.FieldOccurredAt, settlement, evidence, fmt.Sprintf(
			"%s: é a única coluna de data reconhecida pelo cabeçalho; confirme se ela representa a data do lançamento.", settlement.name()))
	}
}

func (s *suggester) unclaimed() []*columnProfile {
	var out []*columnProfile
	for _, p := range s.profiles {
		if !s.claimed[p.index] && p.filled > 0 {
			out = append(out, p)
		}
	}
	return out
}

func (s *suggester) hasAmountSource() bool {
	return s.has(model.FieldAmount) || s.has(model.FieldGrossAmount) || s.has(model.FieldDebit) || s.has(model.FieldCredit)
}

// fromContent deduz, pelo conteúdo, os campos essenciais que os cabeçalhos não resolveram.
func (s *suggester) fromContent() {
	if !s.has(model.FieldOccurredAt) {
		for _, p := range s.unclaimed() {
			if p.share(p.dates, 80) {
				s.assign(model.FieldOccurredAt, p, evidenceContent, fmt.Sprintf(
					"%s: sem cabeçalho reconhecido; %d%% das células são datas.", p.name(), p.percentOf(p.dates)))
				break
			}
		}
	}

	if !s.hasAmountSource() {
		var numeric []*columnProfile
		for _, p := range s.unclaimed() {
			if p.share(p.numbers, 80) && p.share(p.money, 50) && !p.share(p.dates, 50) && p.percents == 0 {
				numeric = append(numeric, p)
			}
		}
		switch {
		case len(numeric) == 1:
			s.assign(model.FieldAmount, numeric[0], evidenceContent, fmt.Sprintf(
				"%s: sem cabeçalho reconhecido; é a única coluna de valores (%d%% das células).", numeric[0].name(), numeric[0].percentOf(numeric[0].numbers)))
		case len(numeric) > 1:
			amount, balance := findRunningBalance(numeric)
			if amount == nil {
				s.note(model.FieldAmount, fmt.Sprintf(
					"Há %d colunas de valores sem cabeçalho reconhecido e não foi possível distinguir o valor do lançamento de saldo ou de outros valores; escolha a coluna manualmente.", len(numeric)))
				break
			}
			s.assign(model.FieldAmount, amount, evidenceContent, fmt.Sprintf(
				"%s: sem cabeçalho reconhecido; a %s é o saldo acumulado desta coluna, o que a identifica como valor do lançamento.", amount.name(), balance.name()))
			if s.target == model.TargetBankStatement {
				s.assign(model.FieldBalanceAfter, balance, evidenceContent, fmt.Sprintf(
					"%s: cada célula é a anterior somada ao valor do lançamento (saldo acumulado).", balance.name()))
			} else {
				s.claimed[balance.index] = true
			}
		}
	}

	if !s.has(model.FieldDescription) {
		var best *columnProfile
		for _, p := range s.unclaimed() {
			if !p.share(p.texts, 60) {
				continue
			}
			if best == nil || p.textLength*best.texts > best.textLength*p.texts {
				best = p
			}
		}
		if best != nil {
			s.assign(model.FieldDescription, best, evidenceContent, fmt.Sprintf(
				"%s: sem cabeçalho reconhecido; é a coluna de texto mais longa.", best.name()))
		}
	}
}

// findRunningBalance procura, entre colunas numéricas, um par em que uma é o saldo acumulado da outra.
func findRunningBalance(columns []*columnProfile) (amount, balance *columnProfile) {
	for _, a := range columns {
		for _, b := range columns {
			if a != b && isRunningBalance(a, b) {
				return a, b
			}
		}
	}
	return nil, nil
}

// isRunningBalance confere, em aritmética decimal exata, se saldo[i] = saldo[i−1] + valor[i]
// (extrato em ordem cronológica) ou saldo[i−1] = saldo[i] + valor[i−1] (ordem inversa) em pelo
// menos 80% dos pares de linhas consecutivas.
func isRunningBalance(amount, balance *columnProfile) bool {
	style, ambiguous := DetectDecimalStyle(append(append([]string{}, amount.values...), balance.values...))
	if ambiguous {
		return false
	}
	type pair struct {
		amount, balance decimal.Decimal
		ok              bool
	}
	rows := make([]pair, len(amount.byRow))
	for i := range rows {
		a, errA := ParseDecimal(amount.byRow[i], style)
		b, errB := ParseDecimal(balance.byRow[i], style)
		rows[i] = pair{a, b, errA == nil && errB == nil}
	}
	pairs, forward, backward := 0, 0, 0
	for i := 1; i < len(rows); i++ {
		if !rows[i].ok || !rows[i-1].ok {
			continue
		}
		pairs++
		if rows[i].balance.Sub(rows[i-1].balance).Equal(rows[i].amount) {
			forward++
		}
		if rows[i-1].balance.Sub(rows[i].balance).Equal(rows[i-1].amount) {
			backward++
		}
	}
	if pairs < 2 {
		return false
	}
	return forward*100 >= 80*pairs || backward*100 >= 80*pairs
}

// resolveAmountMode escolhe o modo de valor coerente com as colunas encontradas e remove do
// mapeamento as colunas que o modo não usa.
func (s *suggester) resolveAmountMode() model.AmountMode {
	if s.target == model.TargetTransactions && s.has(model.FieldGrossAmount) && s.has(model.FieldAmount) {
		s.drop(model.FieldAmount)
	}
	if s.target == model.TargetBankStatement && s.has(model.FieldGrossAmount) {
		s.drop(model.FieldGrossAmount)
	}
	hasMain := s.has(model.FieldAmount) || s.has(model.FieldGrossAmount)
	hasDebit, hasCredit := s.has(model.FieldDebit), s.has(model.FieldCredit)

	switch {
	case hasMain:
		s.drop(model.FieldDebit)
		s.drop(model.FieldCredit)
		if s.has(model.FieldDirection) {
			return model.AmountDirectionColumn
		}
		return model.AmountSigned

	case hasDebit && hasCredit:
		s.drop(model.FieldDirection)
		return model.AmountDebitCredit

	case hasDebit || hasCredit:
		from, mode, sense := model.FieldDebit, model.AmountAllOutflow, "saídas"
		if hasCredit {
			from, mode, sense = model.FieldCredit, model.AmountAllInflow, "entradas"
		}
		p := s.profiles[s.columns[from]]
		evidence := s.evidence[from]
		s.drop(from)
		s.drop(model.FieldDirection)
		s.assign(model.FieldAmount, p, evidence, fmt.Sprintf(
			"%s: é a única coluna de valores e o cabeçalho indica que todas as linhas são %s.", p.name(), sense))
		return mode
	}
	s.drop(model.FieldDirection)
	return model.AmountSigned
}

// findBalance reconhece, em extrato bancário, uma coluna sem cabeçalho que é o saldo acumulado do valor.
func (s *suggester) findBalance() {
	if s.target != model.TargetBankStatement || s.has(model.FieldBalanceAfter) || !s.has(model.FieldAmount) {
		return
	}
	amount := s.profiles[s.columns[model.FieldAmount]]
	for _, p := range s.unclaimed() {
		if p.share(p.numbers, 80) && isRunningBalance(amount, p) {
			s.assign(model.FieldBalanceAfter, p, evidenceContent, fmt.Sprintf(
				"%s: cada célula é a anterior somada ao valor do lançamento (saldo acumulado).", p.name()))
			return
		}
	}
}

// detectFormats preenche o formato de data e o estilo decimal pelas colunas mapeadas.
func (s *suggester) detectFormats(m *model.Mapping) (dateAmbiguous, decimalAmbiguous bool) {
	var dates, amounts []string
	var firstMoney model.Field
	for _, field := range model.AllFields {
		index, ok := s.columns[field]
		if !ok {
			continue
		}
		switch {
		case isDateField(field):
			dates = append(dates, s.profiles[index].values...)
		case isMoneyField(field):
			if firstMoney == "" {
				firstMoney = field
			}
			amounts = append(amounts, s.profiles[index].values...)
		}
	}
	m.DateFormat, dateAmbiguous = DetectDateFormat(dates)
	if dateAmbiguous {
		s.note(model.FieldOccurredAt,
			"O formato de data é ambíguo na amostra (dia e mês nunca passam de 12, ou há datas conflitantes): informe se o arquivo usa dia/mês ou mês/dia.")
	}
	m.DecimalStyle, decimalAmbiguous = DetectDecimalStyle(amounts)
	if decimalAmbiguous && firstMoney != "" {
		s.note(firstMoney,
			"O separador decimal é ambíguo na amostra (valores como \"1.234\" sem nenhum valor que o resolva, ou estilos conflitantes): informe se o arquivo usa vírgula ou ponto decimal.")
	}
	return dateAmbiguous, decimalAmbiguous
}

// proposeSkipRows propõe ignorar linhas de total ou de saldo no início e no fim dos dados.
// Só entra a linha cujo primeiro texto começa por "total", "totais", "subtotal" ou "saldo" e que
// não seria um lançamento válido: sem data legível ou sem nenhum valor nas colunas de valor.
func (s *suggester) proposeSkipRows(dataRows []int, m model.Mapping) []int {
	isSummary := func(row int) bool {
		cells := s.table.Rows[row]
		first := ""
		for _, cell := range cells {
			text := strings.TrimSpace(cell)
			if text == "" {
				continue
			}
			if _, err := scanDate(text, ""); err == nil || errors.Is(err, ErrAmbiguousDate) {
				continue
			}
			if _, err := scanAmount(text); err == nil {
				continue
			}
			first = keyOf(text)
			break
		}
		words := strings.Fields(first)
		if len(words) == 0 {
			return false
		}
		switch words[0] {
		case "total", "totais", "subtotal", "saldo", "saldos":
		default:
			return false
		}
		cell := func(field model.Field) string {
			index, ok := m.Columns[field]
			if !ok || index >= len(cells) {
				return ""
			}
			return strings.TrimSpace(cells[index])
		}
		if _, err := scanDate(cell(model.FieldOccurredAt), m.DateFormat); err != nil && !errors.Is(err, ErrAmbiguousDate) {
			return true
		}
		for _, field := range []model.Field{model.FieldAmount, model.FieldGrossAmount, model.FieldDebit, model.FieldCredit} {
			if _, err := scanAmount(cell(field)); !errors.Is(err, ErrEmptyValue) {
				return false
			}
		}
		return true
	}

	var skip []int
	start := 0
	for start < len(dataRows) && isSummary(dataRows[start]) {
		skip = append(skip, dataRows[start])
		start++
	}
	end := len(dataRows)
	var tail []int
	for end > start && isSummary(dataRows[end-1]) {
		tail = append([]int{dataRows[end-1]}, tail...)
		end--
	}
	skip = append(skip, tail...)
	if len(skip) > 0 {
		lines := make([]string, len(skip))
		for i, row := range skip {
			number := row + 1
			if row < len(s.table.SourceRows) {
				number = s.table.SourceRows[row]
			}
			lines[i] = fmt.Sprint(number)
		}
		s.reasons[ReasonSkipRows] = fmt.Sprintf(
			"Linhas do arquivo propostas para ignorar por serem totais ou saldos, não lançamentos: %s.", strings.Join(lines, ", "))
	}
	return skip
}
