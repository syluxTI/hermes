package engine

import (
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

var (
	one = decimal.NewFromInt(1)

	criteriaOrder = []string{
		CriterionTransactionID, CriterionChargeID, CriterionExternalReference, CriterionGrossAmount,
		CriterionNetAmount, CriterionOccurredDate, CriterionSettlementDate, CriterionTaxID, CriterionCustomer,
		CriterionInstallment, CriterionFee, CriterionInstitution, CriterionDescription,
	}

	// CriterionLabels são os nomes dos critérios como aparecem nas justificativas.
	CriterionLabels = map[string]string{
		CriterionTransactionID:     "ID da transação",
		CriterionChargeID:          "ID da cobrança",
		CriterionExternalReference: "referência externa",
		CriterionGrossAmount:       "valor bruto",
		CriterionNetAmount:         "valor líquido",
		CriterionOccurredDate:      "data do fato",
		CriterionSettlementDate:    "data de liquidação",
		CriterionTaxID:             "CPF/CNPJ",
		CriterionCustomer:          "cliente",
		CriterionInstallment:       "parcela",
		CriterionFee:               "taxa",
		CriterionInstitution:       "instituição",
		CriterionDescription:       "descrição",
	}

	customerMinSimilarity = decimal.RequireFromString("0.5")
)

// Scorer avalia pares e grupos segundo um ruleset.
type Scorer struct {
	rs      Ruleset
	weights map[string]decimal.Decimal
	loc     *time.Location
}

// NewScorer valida o ruleset: os treze critérios com peso positivo, janelas e limiares coerentes.
func NewScorer(rs Ruleset) (*Scorer, error) {
	weights := make(map[string]decimal.Decimal, len(rs.Weights))
	for _, w := range rs.Weights {
		if _, repeated := weights[w.Key]; repeated {
			return nil, fmt.Errorf("ruleset: peso repetido para o critério %s", w.Key)
		}
		if !w.Weight.IsPositive() {
			return nil, fmt.Errorf("ruleset: peso do critério %s deve ser positivo", w.Key)
		}
		weights[w.Key] = w.Weight
	}
	for _, key := range criteriaOrder {
		if _, ok := weights[key]; !ok {
			return nil, fmt.Errorf("ruleset: critério %s sem peso", key)
		}
	}
	if len(weights) != len(criteriaOrder) {
		return nil, errors.New("ruleset: há peso para critério desconhecido")
	}
	if rs.AmountToleranceAbsolute.IsNegative() || rs.AmountToleranceRelative.IsNegative() {
		return nil, errors.New("ruleset: tolerância de valor negativa")
	}
	if rs.DateWindowDays < 0 || rs.SettlementWindowDays < 0 {
		return nil, errors.New("ruleset: janela de data negativa")
	}
	if rs.MaterialDifference.IsNegative() {
		return nil, errors.New("ruleset: diferença material negativa")
	}
	if !(rs.CandidateFloor.IsPositive() && rs.CandidateFloor.LessThanOrEqual(rs.ReviewConfidenceFloor) &&
		rs.ReviewConfidenceFloor.LessThan(rs.AutoMatchConfidence) && rs.AutoMatchConfidence.LessThanOrEqual(one)) {
		return nil, errors.New("ruleset: exige 0 < piso de candidato ≤ piso de revisão < confiança automática ≤ 1")
	}
	loc, err := time.LoadLocation(rs.Timezone)
	if err != nil {
		return nil, fmt.Errorf("ruleset: fuso %q inválido: %w", rs.Timezone, err)
	}
	return &Scorer{rs: rs, weights: weights, loc: loc}, nil
}

func (s *Scorer) civilDay(t time.Time) int {
	y, m, d := t.In(s.loc).Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func dayString(day int) string {
	return time.Unix(int64(day)*86400, 0).UTC().Format(time.DateOnly)
}

// PrepareTransaction calcula os campos derivados. Deve ser chamado uma vez antes de avaliar.
func (s *Scorer) PrepareTransaction(t *Transaction) {
	t.day = s.civilDay(t.OccurredAt)
	t.hasSettled = t.SettledAt != nil
	if t.hasSettled {
		t.settledDay = s.civilDay(*t.SettledAt)
	}
	t.nameTokens = tokens(t.CounterpartyName, 2)
	t.descTokens = tokens(t.Description, 3)
	t.taxDigits = digitsOnly(t.CounterpartyTaxID)
}

// PrepareMovement calcula os campos derivados. Deve ser chamado uma vez antes de avaliar.
func (s *Scorer) PrepareMovement(m *Movement) {
	m.day = s.civilDay(m.OccurredAt)
	m.nameTokens = tokens(m.CounterpartyName, 2)
	m.descTokens = tokens(m.Description, 3)
	m.taxDigits = digitsOnly(m.CounterpartyTaxID)
	// true: o identificador está em um campo próprio; false: foi achado dentro do histórico.
	m.identifiers = map[string]bool{}
	for _, text := range []string{m.Description} {
		for _, id := range embeddedIdentifiers(text) {
			m.identifiers[id] = false
		}
	}
	for _, value := range []string{m.ExternalID, m.DocumentNumber, m.ChargeID, m.ExternalReference} {
		if id := identifier(value); len(id) >= minIdentifierLength {
			m.identifiers[id] = true
		}
	}
	m.installment = parseInstallment(m.Description + " " + m.DocumentNumber)
}

// hasIdentifier diz se a movimentação carrega o identificador, em campo próprio ou no histórico.
func hasIdentifier(m *Movement, value string) bool {
	id := identifier(value)
	if len(id) < minIdentifierLength {
		return false
	}
	direct, found := m.identifiers[id]
	if !found {
		return false
	}
	return direct || (len(id) >= minEmbeddedIdentifierLength && hasDigit(id))
}

// Tolerance devolve a tolerância de valor de BR-027: o maior entre o absoluto e o relativo.
func (s *Scorer) Tolerance(expected decimal.Decimal) decimal.Decimal {
	relative := expected.Abs().Mul(s.rs.AmountToleranceRelative)
	if relative.GreaterThan(s.rs.AmountToleranceAbsolute) {
		return relative
	}
	return s.rs.AmountToleranceAbsolute
}

// Within diz se a diferença está dentro da tolerância do valor esperado (limite inclusivo).
func (s *Scorer) Within(difference, expected decimal.Decimal) bool {
	return difference.Abs().LessThanOrEqual(s.Tolerance(expected))
}

func money(d decimal.Decimal) *string {
	v := d.StringFixed(6)
	return &v
}

func text(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

// tally acumula os critérios e a pontuação de uma avaliação.
type tally struct {
	s        *Scorer
	ev       Evaluation
	num, den decimal.Decimal
}

func (t *tally) add(key, outcome string, factor decimal.Decimal, tv, mv *string, note string) {
	weight := t.s.weights[key]
	contribution := decimal.Zero
	if outcome != OutcomeNotApplicable {
		t.den = t.den.Add(weight)
		if outcome == OutcomeMet || outcome == OutcomePartial {
			contribution = weight.Mul(factor)
			t.num = t.num.Add(contribution)
			t.ev.Matched = append(t.ev.Matched, key)
		}
	}
	t.ev.Criteria = append(t.ev.Criteria, Criterion{
		Key: key, Weight: weight.StringFixed(2), Outcome: outcome, Contribution: contribution.StringFixed(6),
		TransactionValue: tv, MovementValue: mv, Note: note,
	})
}

func (t *tally) notApplicable(key string, tv, mv *string, note string) {
	t.add(key, OutcomeNotApplicable, decimal.Zero, tv, mv, note)
}

// finish calcula a confiança: soma ponderada dos critérios atendidos sobre a soma dos pesos dos
// critérios avaliáveis (BR-021). Critério sem dado dos dois lados não entra na conta: desconhecido
// não é zero.
func (t *tally) finish() Evaluation {
	if t.ev.Matched == nil {
		t.ev.Matched = []string{}
	}
	if t.den.IsPositive() {
		t.ev.Confidence = t.num.Div(t.den).Truncate(4)
	}
	if t.ev.Confidence.GreaterThan(one) {
		t.ev.Confidence = one
	}
	// BR-020: identificador externo coincidente, mesmo valor e mesma moeda. Confiança 1,0.
	if t.ev.IdentifierMet && t.ev.ValueAgrees {
		t.ev.Exact = true
		t.ev.Confidence = one
	}
	return t.ev
}

// decay é a fração do peso que sobra a uma distância de dias dentro da janela.
func decay(distance, window int) decimal.Decimal {
	return decimal.NewFromInt(int64(window + 1 - distance)).Div(decimal.NewFromInt(int64(window + 1)))
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (t *tally) date(key string, reference, actual, window int, what string) {
	tv, mv := text(dayString(reference)), text(dayString(actual))
	distance := abs(actual - reference)
	switch {
	case distance == 0:
		t.add(key, OutcomeMet, one, tv, mv, "Mesma data.")
	case distance <= window:
		t.add(key, OutcomePartial, decay(distance, window), tv, mv,
			fmt.Sprintf("Movimentação a %d dia(s) da %s, dentro da janela de %d dia(s): o peso decai com a distância.",
				distance, what, window))
	default:
		t.add(key, OutcomeNotMet, decimal.Zero, tv, mv,
			fmt.Sprintf("Movimentação a %d dia(s) da %s, fora da janela de %d dia(s).", distance, what, window))
	}
}

// Pair avalia um par transação × movimentação da mesma moeda e do mesmo sentido.
func (s *Scorer) Pair(tx *Transaction, mov *Movement) Evaluation {
	t := &tally{s: s}

	for _, id := range []struct{ key, value string }{
		{CriterionTransactionID, tx.ExternalID},
		{CriterionChargeID, tx.ChargeID},
		{CriterionExternalReference, tx.ExternalReference},
	} {
		switch {
		case len(identifier(id.value)) < minIdentifierLength:
			t.notApplicable(id.key, text(id.value), nil, "A transação não informa este identificador.")
		case hasIdentifier(mov, id.value):
			t.ev.IdentifierMet = true
			t.add(id.key, OutcomeMet, one, text(id.value), text(id.value), "Identificador presente na movimentação.")
		default:
			// Identificadores de sistemas diferentes não coincidirem é o normal: não conta contra.
			t.notApplicable(id.key, text(id.value), nil,
				"Identificador não encontrado na movimentação: não conta a favor nem contra.")
		}
	}

	grossDiff := mov.Amount.Sub(tx.Gross)
	grossOK := s.Within(grossDiff, tx.Gross)
	netOK := false
	var netDiff decimal.Decimal
	if tx.Net != nil {
		netDiff = mov.Amount.Sub(*tx.Net)
		netOK = s.Within(netDiff, *tx.Net)
	}
	switch {
	case grossOK:
		t.ev.ValueAgrees, t.ev.Basis, t.ev.Expected, t.ev.Difference = true, BasisGross, tx.Gross, grossDiff
	case netOK:
		t.ev.ValueAgrees, t.ev.Basis, t.ev.Expected, t.ev.Difference = true, BasisNet, *tx.Net, netDiff
	case tx.Net != nil && netDiff.Abs().LessThan(grossDiff.Abs()):
		t.ev.Basis, t.ev.Expected, t.ev.Difference = BasisNet, *tx.Net, netDiff
	default:
		t.ev.Basis, t.ev.Expected, t.ev.Difference = BasisGross, tx.Gross, grossDiff
	}

	switch {
	case grossOK:
		t.add(CriterionGrossAmount, OutcomeMet, one, money(tx.Gross), money(mov.Amount),
			"Diferença de "+grossDiff.StringFixed(6)+" dentro da tolerância de "+s.Tolerance(tx.Gross).StringFixed(6)+".")
	case netOK && !tx.Net.Equal(tx.Gross):
		t.notApplicable(CriterionGrossAmount, money(tx.Gross), money(mov.Amount),
			"A movimentação carrega o valor líquido; o bruto não é esperado no banco.")
	default:
		t.add(CriterionGrossAmount, OutcomeNotMet, decimal.Zero, money(tx.Gross), money(mov.Amount),
			"Diferença de "+grossDiff.StringFixed(6)+" acima da tolerância de "+s.Tolerance(tx.Gross).StringFixed(6)+".")
	}
	switch {
	case tx.Net == nil:
		t.notApplicable(CriterionNetAmount, nil, money(mov.Amount), "Valor líquido desconhecido na transação.")
	case netOK:
		t.add(CriterionNetAmount, OutcomeMet, one, money(*tx.Net), money(mov.Amount),
			"Diferença de "+netDiff.StringFixed(6)+" dentro da tolerância de "+s.Tolerance(*tx.Net).StringFixed(6)+".")
	default:
		t.add(CriterionNetAmount, OutcomeNotMet, decimal.Zero, money(*tx.Net), money(mov.Amount),
			"Diferença de "+netDiff.StringFixed(6)+" acima da tolerância de "+s.Tolerance(*tx.Net).StringFixed(6)+".")
	}

	t.date(CriterionOccurredDate, tx.day, mov.day, s.rs.DateWindowDays, "data do fato")
	t.ev.DateDiff = mov.day - tx.day
	if tx.hasSettled {
		t.date(CriterionSettlementDate, tx.settledDay, mov.day, s.rs.SettlementWindowDays, "data de liquidação")
		if abs(mov.day-tx.settledDay) < abs(t.ev.DateDiff) {
			t.ev.DateDiff = mov.day - tx.settledDay
		}
	} else {
		t.notApplicable(CriterionSettlementDate, nil, text(dayString(mov.day)), "Data de liquidação desconhecida na transação.")
	}

	switch {
	case tx.taxDigits == "" || mov.taxDigits == "":
		t.notApplicable(CriterionTaxID, text(tx.taxDigits), text(mov.taxDigits),
			"CPF/CNPJ ausente em um dos lados (só é usado quando autorizado e informado).")
	case tx.taxDigits == mov.taxDigits:
		t.add(CriterionTaxID, OutcomeMet, one, text(tx.taxDigits), text(mov.taxDigits), "Mesmo CPF/CNPJ.")
	default:
		t.add(CriterionTaxID, OutcomeNotMet, decimal.Zero, text(tx.taxDigits), text(mov.taxDigits), "CPF/CNPJ diferentes.")
	}

	if len(tx.nameTokens) == 0 || len(mov.nameTokens) == 0 {
		t.notApplicable(CriterionCustomer, text(tx.CounterpartyName), text(mov.CounterpartyName),
			"Nome da contraparte ausente em um dos lados.")
	} else {
		inter, union := jaccard(tx.nameTokens, mov.nameTokens)
		similarity := decimal.NewFromInt(int64(inter)).Div(decimal.NewFromInt(int64(union)))
		note := fmt.Sprintf("%d de %d palavras em comum.", inter, union)
		switch {
		case inter == union:
			t.add(CriterionCustomer, OutcomeMet, one, text(tx.CounterpartyName), text(mov.CounterpartyName), note)
		case similarity.GreaterThanOrEqual(customerMinSimilarity):
			t.add(CriterionCustomer, OutcomePartial, similarity, text(tx.CounterpartyName), text(mov.CounterpartyName), note)
		default:
			t.add(CriterionCustomer, OutcomeNotMet, decimal.Zero, text(tx.CounterpartyName), text(mov.CounterpartyName), note)
		}
	}

	switch {
	case tx.InstallmentNumber == nil:
		t.notApplicable(CriterionInstallment, nil, nil, "A transação não é parcelada.")
	case mov.installment == nil:
		t.notApplicable(CriterionInstallment, text(installmentText(*tx.InstallmentNumber, tx.InstallmentTotal)), nil,
			"A movimentação não informa parcela.")
	default:
		same := mov.installment.number == *tx.InstallmentNumber &&
			(tx.InstallmentTotal == nil || mov.installment.total == 0 || mov.installment.total == *tx.InstallmentTotal)
		total := mov.installment.total
		var totalPtr *int
		if total != 0 {
			totalPtr = &total
		}
		tv := text(installmentText(*tx.InstallmentNumber, tx.InstallmentTotal))
		mv := text(installmentText(mov.installment.number, totalPtr))
		if same {
			t.add(CriterionInstallment, OutcomeMet, one, tv, mv, "Mesma parcela.")
		} else {
			t.add(CriterionInstallment, OutcomeNotMet, decimal.Zero, tv, mv, "Parcelas diferentes.")
		}
	}

	if tx.Fee == nil {
		t.notApplicable(CriterionFee, nil, nil, "Taxa desconhecida na transação.")
	} else {
		implied := tx.Gross.Sub(mov.Amount)
		if s.Within(implied.Sub(*tx.Fee), tx.Gross) {
			t.add(CriterionFee, OutcomeMet, one, money(*tx.Fee), money(implied),
				"A diferença entre o bruto e a movimentação é a taxa informada.")
		} else {
			t.add(CriterionFee, OutcomeNotMet, decimal.Zero, money(*tx.Fee), money(implied),
				"A diferença entre o bruto e a movimentação não é a taxa informada.")
		}
	}

	switch {
	case tx.AccountID != nil && *tx.AccountID == mov.AccountID:
		t.add(CriterionInstitution, OutcomeMet, one, text(tx.Institution), text(mov.Institution), "Mesma conta financeira.")
	case tx.AccountID != nil:
		t.add(CriterionInstitution, OutcomeNotMet, decimal.Zero, text(tx.Institution), text(mov.Institution),
			"A transação está vinculada a outra conta financeira.")
	default:
		t.notApplicable(CriterionInstitution, nil, text(mov.Institution), "A transação não está vinculada a uma conta financeira.")
	}

	if len(tx.descTokens) == 0 || len(mov.descTokens) == 0 {
		t.notApplicable(CriterionDescription, text(tx.Description), text(mov.Description), "Descrição ausente em um dos lados.")
	} else {
		inter, union := jaccard(tx.descTokens, mov.descTokens)
		note := fmt.Sprintf("Similaridade textual: %d de %d palavras em comum.", inter, union)
		switch {
		case inter == union:
			t.add(CriterionDescription, OutcomeMet, one, text(tx.Description), text(mov.Description), note)
		case inter > 0:
			t.add(CriterionDescription, OutcomePartial,
				decimal.NewFromInt(int64(inter)).Div(decimal.NewFromInt(int64(union))),
				text(tx.Description), text(mov.Description), note)
		default:
			t.add(CriterionDescription, OutcomeNotMet, decimal.Zero, text(tx.Description), text(mov.Description), note)
		}
	}

	return t.finish()
}

func installmentText(number int, total *int) string {
	if total == nil {
		return fmt.Sprintf("%d", number)
	}
	return fmt.Sprintf("%d/%d", number, *total)
}

// Group avalia um grupo: várias transações contra uma movimentação (N:1) ou uma transação contra
// várias movimentações (1:N). Só entram os critérios que fazem sentido para a soma; os demais ficam
// como não aplicáveis, com o motivo.
func (s *Scorer) Group(txs []*Transaction, movs []*Movement) Evaluation {
	t := &tally{s: s}
	n := fmt.Sprintf("%d transação(ões) × %d movimentação(ões)", len(txs), len(movs))

	sumGross, sumNet, sumFee, sumMov := decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero
	allNet, allFee := true, true
	for _, tx := range txs {
		sumGross = sumGross.Add(tx.Gross)
		if tx.Net == nil {
			allNet = false
		} else {
			sumNet = sumNet.Add(*tx.Net)
		}
		if tx.Fee == nil {
			allFee = false
		} else {
			sumFee = sumFee.Add(*tx.Fee)
		}
	}
	for _, mov := range movs {
		sumMov = sumMov.Add(mov.Amount)
	}

	for _, id := range []struct {
		key   string
		value func(*Transaction) string
	}{
		{CriterionTransactionID, func(tx *Transaction) string { return tx.ExternalID }},
		{CriterionChargeID, func(tx *Transaction) string { return tx.ChargeID }},
		{CriterionExternalReference, func(tx *Transaction) string { return tx.ExternalReference }},
	} {
		every, some := true, false
		for _, tx := range txs {
			for _, mov := range movs {
				if hasIdentifier(mov, id.value(tx)) {
					some = true
				} else {
					every = false
				}
			}
		}
		if every && some {
			t.ev.IdentifierMet = true
			t.add(id.key, OutcomeMet, one, text(id.value(txs[0])), text(id.value(txs[0])),
				"Identificador presente em todos os registros do grupo ("+n+").")
		} else {
			t.notApplicable(id.key, nil, nil, "Identificador não é comum a todo o grupo: não conta a favor nem contra.")
		}
	}

	grossDiff := sumMov.Sub(sumGross)
	grossOK := s.Within(grossDiff, sumGross)
	netDiff := sumMov.Sub(sumNet)
	netOK := allNet && s.Within(netDiff, sumNet)
	switch {
	case grossOK:
		t.ev.ValueAgrees, t.ev.Basis, t.ev.Expected, t.ev.Difference = true, BasisGross, sumGross, grossDiff
	case netOK:
		t.ev.ValueAgrees, t.ev.Basis, t.ev.Expected, t.ev.Difference = true, BasisNet, sumNet, netDiff
	case allNet && netDiff.Abs().LessThan(grossDiff.Abs()):
		t.ev.Basis, t.ev.Expected, t.ev.Difference = BasisNet, sumNet, netDiff
	default:
		t.ev.Basis, t.ev.Expected, t.ev.Difference = BasisGross, sumGross, grossDiff
	}
	switch {
	case grossOK:
		t.add(CriterionGrossAmount, OutcomeMet, one, money(sumGross), money(sumMov), "Soma dos brutos confere com a soma das movimentações ("+n+").")
	case netOK && !sumNet.Equal(sumGross):
		t.notApplicable(CriterionGrossAmount, money(sumGross), money(sumMov), "As movimentações carregam a soma dos líquidos.")
	default:
		t.add(CriterionGrossAmount, OutcomeNotMet, decimal.Zero, money(sumGross), money(sumMov),
			"Diferença de "+grossDiff.StringFixed(6)+" entre a soma dos brutos e a soma das movimentações.")
	}
	switch {
	case !allNet:
		t.notApplicable(CriterionNetAmount, nil, money(sumMov), "Há transação do grupo com valor líquido desconhecido.")
	case netOK:
		t.add(CriterionNetAmount, OutcomeMet, one, money(sumNet), money(sumMov), "Soma dos líquidos confere com a soma das movimentações ("+n+").")
	default:
		t.add(CriterionNetAmount, OutcomeNotMet, decimal.Zero, money(sumNet), money(sumMov),
			"Diferença de "+netDiff.StringFixed(6)+" entre a soma dos líquidos e a soma das movimentações.")
	}

	t.notApplicable(CriterionOccurredDate, nil, nil, "As datas do fato dos registros do grupo diferem entre si; a data é avaliada pela liquidação.")
	settledDay, sameSettled := 0, len(movs) == 1
	for i, tx := range txs {
		if !tx.hasSettled || (i > 0 && tx.settledDay != settledDay) {
			sameSettled = false
			break
		}
		settledDay = tx.settledDay
	}
	if sameSettled {
		t.date(CriterionSettlementDate, settledDay, movs[0].day, s.rs.SettlementWindowDays, "data de liquidação")
		t.ev.DateDiff = movs[0].day - settledDay
	} else {
		t.notApplicable(CriterionSettlementDate, nil, nil, "O grupo não tem uma data de liquidação única.")
	}

	t.notApplicable(CriterionTaxID, nil, nil, "Não avaliado em correspondência por grupo.")
	t.notApplicable(CriterionCustomer, nil, nil, "Não avaliado em correspondência por grupo.")
	t.notApplicable(CriterionInstallment, nil, nil, "Não avaliado em correspondência por grupo.")

	if !allFee {
		t.notApplicable(CriterionFee, nil, nil, "Há transação do grupo com taxa desconhecida.")
	} else {
		implied := sumGross.Sub(sumMov)
		if s.Within(implied.Sub(sumFee), sumGross) {
			t.add(CriterionFee, OutcomeMet, one, money(sumFee), money(implied), "A diferença entre a soma dos brutos e as movimentações é a soma das taxas.")
		} else {
			t.add(CriterionFee, OutcomeNotMet, decimal.Zero, money(sumFee), money(implied), "A diferença entre a soma dos brutos e as movimentações não é a soma das taxas.")
		}
	}

	linked, sameAccount := true, true
	for _, tx := range txs {
		if tx.AccountID == nil {
			linked = false
			break
		}
		for _, mov := range movs {
			if *tx.AccountID != mov.AccountID {
				sameAccount = false
			}
		}
	}
	switch {
	case !linked:
		t.notApplicable(CriterionInstitution, nil, text(movs[0].Institution), "Há transação do grupo sem conta financeira vinculada.")
	case sameAccount:
		t.add(CriterionInstitution, OutcomeMet, one, text(txs[0].Institution), text(movs[0].Institution), "Mesma conta financeira em todo o grupo.")
	default:
		t.add(CriterionInstitution, OutcomeNotMet, decimal.Zero, text(txs[0].Institution), text(movs[0].Institution), "Há registros do grupo em contas financeiras diferentes.")
	}
	t.notApplicable(CriterionDescription, nil, nil, "Não avaliado em correspondência por grupo.")

	return t.finish()
}

// Day devolve o número do dia civil do instante no fuso do ruleset (dias desde 1970-01-01).
func (s *Scorer) Day(t time.Time) int { return s.civilDay(t) }

// Midnight devolve o instante da meia-noite do dia civil no fuso do ruleset.
func (s *Scorer) Midnight(day int) time.Time {
	y, m, d := time.Unix(int64(day)*86400, 0).UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, s.loc)
}

// DayOf converte uma data civil AAAA-MM-DD em número do dia.
func DayOf(date string) (int, error) {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return 0, err
	}
	return int(t.Unix() / 86400), nil
}
