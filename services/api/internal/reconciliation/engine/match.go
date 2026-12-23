package engine

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Classe de um par, do mais forte para o mais fraco.
const (
	classWeak      = 0 // candidato (≥ piso de candidato), mas não associável sem uma pessoa
	classStrong    = 1 // valor confere e confiança ≥ piso de revisão
	classDivergent = 2 // identificador coincide, valor não confere (BR-025)
	classExact     = 3 // identificador coincide e valor confere (BR-020)
)

type pair struct {
	t, m  int
	ev    Evaluation
	class int
}

type matcher struct {
	sc       *Scorer
	rs       Ruleset
	txs      []Transaction
	movs     []Movement
	rejected map[Pair]bool
	tFree    []bool
	mFree    []bool
	pairs    []pair
	tPairs   [][]int
	mPairs   [][]int
	byAmount map[string][]int
	items    []Item
}

func before(at1 time.Time, seq1 *int64, id1 uuid.UUID, at2 time.Time, seq2 *int64, id2 uuid.UUID) bool {
	if !at1.Equal(at2) {
		return at1.Before(at2)
	}
	s1, s2 := int64(math.MaxInt64), int64(math.MaxInt64)
	if seq1 != nil {
		s1 = *seq1
	}
	if seq2 != nil {
		s2 = *seq2
	}
	if s1 != s2 {
		return s1 < s2
	}
	return bytes.Compare(id1[:], id2[:]) < 0
}

// Run executa a conciliação sobre a entrada. Não altera a entrada.
func Run(in Input) (Result, error) {
	sc, err := NewScorer(in.Ruleset)
	if err != nil {
		return Result{}, err
	}
	m := &matcher{
		sc: sc, rs: in.Ruleset, rejected: in.RejectedPairs,
		txs:  append([]Transaction(nil), in.Transactions...),
		movs: append([]Movement(nil), in.Movements...),
	}
	if m.rs.MaxCandidates <= 0 {
		m.rs.MaxCandidates = DefaultMaxCandidates
	}
	sort.Slice(m.txs, func(i, j int) bool {
		a, b := &m.txs[i], &m.txs[j]
		return before(a.OccurredAt, a.SourceSequence, a.ID, b.OccurredAt, b.SourceSequence, b.ID)
	})
	sort.Slice(m.movs, func(i, j int) bool {
		a, b := &m.movs[i], &m.movs[j]
		return before(a.OccurredAt, a.SourceSequence, a.ID, b.OccurredAt, b.SourceSequence, b.ID)
	})
	m.tFree = make([]bool, len(m.txs))
	m.mFree = make([]bool, len(m.movs))
	for i := range m.txs {
		sc.PrepareTransaction(&m.txs[i])
		m.tFree[i] = !m.txs[i].Locked
	}
	for i := range m.movs {
		sc.PrepareMovement(&m.movs[i])
		m.mFree[i] = !m.movs[i].Locked
	}

	m.detectIdentityBreaks()
	m.detectDuplicates()
	m.buildPairs()
	m.matchIdentifierGroups()
	m.matchPairs()
	m.matchSettlementGroups()
	m.remaining()

	sort.SliceStable(m.items, func(i, j int) bool {
		if m.items[i].sortSide != m.items[j].sortSide {
			return m.items[i].sortSide < m.items[j].sortSide
		}
		return m.items[i].sortIndex < m.items[j].sortIndex
	})
	return Result{Items: m.items}, nil
}

func comma(d decimal.Decimal, places int32) string {
	return strings.Replace(d.StringFixed(places), ".", ",", 1)
}

func amountText(d decimal.Decimal, currency string) string {
	value := d.StringFixed(6)
	value = strings.TrimRight(value, "0")
	if dot := strings.IndexByte(value, '.'); len(value)-dot-1 < 2 {
		value += strings.Repeat("0", 2-(len(value)-dot-1))
	}
	return currency + " " + strings.Replace(value, ".", ",", 1)
}

func labels(keys []string) string {
	if len(keys) == 0 {
		return "nenhum"
	}
	out := make([]string, len(keys))
	for i, key := range keys {
		out[i] = CriterionLabels[key]
	}
	return strings.Join(out, ", ")
}

func ptr[T any](v T) *T { return &v }

// --- BR-004 / BR-030: identidade de valores rompida por valor material ------------------------------

// identityBreak devolve a diferença entre o líquido informado e o líquido possível. Dedução
// desconhecida não é tratada como zero: com alguma dedução desconhecida só é possível provar que o
// líquido é grande demais (deduções só diminuem o líquido).
func (m *matcher) identityBreak(t *Transaction) (difference, expected decimal.Decimal, complete, broken bool) {
	if t.Net == nil || (t.Fee == nil && t.Tax == nil && t.Discount == nil) {
		return decimal.Zero, decimal.Zero, false, false
	}
	expected = t.Gross
	complete = true
	for _, d := range []*decimal.Decimal{t.Fee, t.Tax, t.Discount} {
		if d == nil {
			complete = false
			continue
		}
		expected = expected.Sub(*d)
	}
	difference = t.Net.Sub(expected)
	material := difference.Abs().GreaterThanOrEqual(m.rs.MaterialDifference) && !m.sc.Within(difference, t.Gross)
	if complete {
		return difference, expected, true, material
	}
	return difference, expected, false, material && difference.IsPositive()
}

func (m *matcher) detectIdentityBreaks() {
	for i := range m.txs {
		t := &m.txs[i]
		if !m.tFree[i] {
			continue
		}
		difference, expected, complete, broken := m.identityBreak(t)
		if !broken {
			continue
		}
		m.tFree[i] = false
		if !t.Primary {
			continue
		}
		detail := "líquido " + amountText(*t.Net, t.Currency) + " difere de bruto − taxas − impostos − descontos = " +
			amountText(expected, t.Currency)
		if !complete {
			detail = "líquido " + amountText(*t.Net, t.Currency) + " é maior que bruto − deduções conhecidas = " +
				amountText(expected, t.Currency) + " (há dedução desconhecida, que só poderia reduzir o líquido)"
		}
		m.items = append(m.items, Item{
			Status: StatusCriticalInconsistency, MatchType: MatchNone, Cardinality: CardinalityNone,
			ReasonCode:     ReasonIdentityBreak,
			TransactionIDs: []uuid.UUID{t.ID}, TransactionAmounts: []decimal.Decimal{t.Gross},
			Currency: t.Currency, TransactionAmount: ptr(t.Gross), AmountBasis: BasisGross,
			AmountDifference: ptr(difference), Criteria: []Criterion{}, Matched: []string{},
			Justification: "Inconsistência crítica (BR-030): identidade de valores da transação rompida (BR-004) — " + detail +
				", diferença de " + amountText(difference, t.Currency) + ", igual ou acima do valor material de " +
				amountText(m.rs.MaterialDifference, t.Currency) + ". A transação não foi associada a nenhuma movimentação.",
			ReviewPending: true, sortSide: 0, sortIndex: i,
		})
	}
}

// --- BR-028: duplicidade -------------------------------------------------------------------------

func counterpartyKey(taxDigits string, nameTokens []string) string {
	if taxDigits != "" {
		return "T:" + taxDigits
	}
	if len(nameTokens) > 0 {
		return "N:" + strings.Join(nameTokens, " ")
	}
	return ""
}

func (m *matcher) detectDuplicates() {
	firstTx := map[string]int{}
	for i := range m.txs {
		t := &m.txs[i]
		cp := counterpartyKey(t.taxDigits, t.nameTokens)
		// Contraparte desconhecida não é "mesma contraparte"; parcela tem vínculo de parcelamento.
		if cp == "" || t.InstallmentNumber != nil {
			continue
		}
		key := strings.Join([]string{t.CompanyID.String(), t.Direction, t.Currency, t.Gross.StringFixed(6),
			strconv.Itoa(t.day), cp}, "|")
		origin, seen := firstTx[key]
		if !seen {
			firstTx[key] = i
			continue
		}
		o := &m.txs[origin]
		sameIdentifier := o.ExternalID != "" && identifier(o.ExternalID) == identifier(t.ExternalID)
		if !m.tFree[i] || !t.Primary || t.NotDuplicate || sameIdentifier {
			continue
		}
		m.tFree[i] = false
		m.items = append(m.items, Item{
			Status: StatusDuplicate, MatchType: MatchNone, Cardinality: CardinalityNone, ReasonCode: ReasonDuplicate,
			TransactionIDs: []uuid.UUID{t.ID}, TransactionAmounts: []decimal.Decimal{t.Gross},
			Currency: t.Currency, TransactionAmount: ptr(t.Gross), AmountBasis: BasisGross,
			Criteria: []Criterion{}, Matched: []string{}, DuplicateOfTx: ptr(o.ID),
			Justification: "Possível duplicidade (BR-028): mesmo valor (" + amountText(t.Gross, t.Currency) +
				"), mesma contraparte e mesma data (" + dayString(t.day) + ") de outra transação, com identificadores " +
				"distintos e sem vínculo de parcelamento. Nada foi excluído: o registro aguarda revisão.",
			ReviewPending: true, sortSide: 0, sortIndex: i,
		})
	}

	firstMov := map[string]int{}
	for i := range m.movs {
		v := &m.movs[i]
		cp := counterpartyKey(v.taxDigits, v.nameTokens)
		if cp == "" || v.installment != nil {
			continue
		}
		key := strings.Join([]string{v.AccountID.String(), v.Direction, v.Currency, v.Amount.StringFixed(6),
			strconv.Itoa(v.day), cp}, "|")
		origin, seen := firstMov[key]
		if !seen {
			firstMov[key] = i
			continue
		}
		o := &m.movs[origin]
		sameIdentifier := o.ExternalID != "" && identifier(o.ExternalID) == identifier(v.ExternalID)
		if !m.mFree[i] || !v.Primary || v.NotDuplicate || sameIdentifier {
			continue
		}
		m.mFree[i] = false
		m.items = append(m.items, Item{
			Status: StatusDuplicate, MatchType: MatchNone, Cardinality: CardinalityNone, ReasonCode: ReasonDuplicate,
			MovementIDs: []uuid.UUID{v.ID}, MovementAmounts: []decimal.Decimal{v.Amount},
			Currency: v.Currency, MovementAmount: ptr(v.Amount),
			Criteria: []Criterion{}, Matched: []string{}, DuplicateOfMov: ptr(o.ID),
			Justification: "Possível duplicidade (BR-028): mesmo valor (" + amountText(v.Amount, v.Currency) +
				"), mesma contraparte e mesma data (" + dayString(v.day) + ") de outra movimentação da mesma conta, com " +
				"identificadores distintos e sem vínculo de parcelamento. Nada foi excluído: o registro aguarda revisão.",
			ReviewPending: true, sortSide: 1, sortIndex: i,
		})
	}
}

// --- Candidatos ----------------------------------------------------------------------------------

func bucket(currency, direction string) string { return currency + "|" + direction }

// amountRange devolve as movimentações do balde com valor em [lo, hi], na ordem do índice por valor.
func (m *matcher) amountRange(key string, lo, hi decimal.Decimal) []int {
	list := m.byAmount[key]
	start := sort.Search(len(list), func(i int) bool { return m.movs[list[i]].Amount.GreaterThanOrEqual(lo) })
	end := start
	for end < len(list) && m.movs[list[end]].Amount.LessThanOrEqual(hi) {
		end++
	}
	return list[start:end]
}

func (m *matcher) dateGate(t *Transaction) (lo, hi int) {
	lo = t.day - m.rs.DateWindowDays
	hi = t.day + max(m.rs.DateWindowDays, m.rs.SettlementWindowDays)
	if t.hasSettled {
		lo = min(lo, t.settledDay-m.rs.SettlementWindowDays)
		hi = max(hi, t.settledDay+m.rs.SettlementWindowDays)
	}
	return lo, hi
}

// buildPairs monta os pares candidatos sem comparar todos contra todos: cada transação consulta
// apenas as movimentações do mesmo balde (moeda e sentido) dentro da faixa de valor tolerada e da
// janela de data, as que carregam um de seus identificadores e as do mesmo CPF/CNPJ na janela.
func (m *matcher) buildPairs() {
	m.byAmount = map[string][]int{}
	byIdentifier := map[string][]int{}
	byTax := map[string][]int{}
	for i := range m.movs {
		v := &m.movs[i]
		if !m.mFree[i] {
			continue
		}
		key := bucket(v.Currency, v.Direction)
		m.byAmount[key] = append(m.byAmount[key], i)
		for id := range v.identifiers {
			byIdentifier[id] = append(byIdentifier[id], i)
		}
		if v.taxDigits != "" {
			byTax[key+"|"+v.taxDigits] = append(byTax[key+"|"+v.taxDigits], i)
		}
	}
	for _, list := range m.byAmount {
		sort.Slice(list, func(a, b int) bool {
			if c := m.movs[list[a]].Amount.Cmp(m.movs[list[b]].Amount); c != 0 {
				return c < 0
			}
			return list[a] < list[b]
		})
	}

	m.tPairs = make([][]int, len(m.txs))
	m.mPairs = make([][]int, len(m.movs))
	for ti := range m.txs {
		t := &m.txs[ti]
		if !m.tFree[ti] {
			continue
		}
		key := bucket(t.Currency, t.Direction)
		lo, hi := m.dateGate(t)
		found := map[int]bool{}
		for _, value := range []string{t.ExternalID, t.ChargeID, t.ExternalReference} {
			id := identifier(value)
			if len(id) < minIdentifierLength {
				continue
			}
			for _, mi := range byIdentifier[id] {
				if hasIdentifier(&m.movs[mi], value) {
					found[mi] = true
				}
			}
		}
		values := []decimal.Decimal{t.Gross}
		if t.Net != nil {
			values = append(values, *t.Net)
		}
		for _, value := range values {
			tolerance := m.sc.Tolerance(value)
			for _, mi := range m.amountRange(key, value.Sub(tolerance), value.Add(tolerance)) {
				if day := m.movs[mi].day; day >= lo && day <= hi {
					found[mi] = true
				}
			}
		}
		if t.taxDigits != "" {
			for _, mi := range byTax[key+"|"+t.taxDigits] {
				if day := m.movs[mi].day; day >= lo && day <= hi {
					found[mi] = true
				}
			}
		}
		candidates := make([]int, 0, len(found))
		for mi := range found {
			candidates = append(candidates, mi)
		}
		sort.Ints(candidates)
		for _, mi := range candidates {
			v := &m.movs[mi]
			// BR-002: moedas diferentes nunca se correspondem. O sentido também tem de ser o mesmo.
			if v.Currency != t.Currency || v.Direction != t.Direction {
				continue
			}
			if !t.Primary && !v.Primary {
				continue
			}
			if m.rejected[Pair{TransactionID: t.ID, MovementID: v.ID}] {
				continue
			}
			ev := m.sc.Pair(t, v)
			if !ev.IdentifierMet && ev.Confidence.LessThan(m.rs.CandidateFloor) {
				continue
			}
			class := classWeak
			switch {
			case ev.Exact:
				class = classExact
			case ev.IdentifierMet:
				class = classDivergent
			case ev.ValueAgrees && ev.Confidence.GreaterThanOrEqual(m.rs.ReviewConfidenceFloor):
				class = classStrong
			}
			index := len(m.pairs)
			m.pairs = append(m.pairs, pair{t: ti, m: mi, ev: ev, class: class})
			m.tPairs[ti] = append(m.tPairs[ti], index)
			m.mPairs[mi] = append(m.mPairs[mi], index)
		}
	}
	rank := func(list []int, other func(p *pair) int) {
		sort.SliceStable(list, func(a, b int) bool {
			pa, pb := &m.pairs[list[a]], &m.pairs[list[b]]
			if c := pa.ev.Confidence.Cmp(pb.ev.Confidence); c != 0 {
				return c > 0
			}
			if da, db := abs(pa.ev.DateDiff), abs(pb.ev.DateDiff); da != db {
				return da < db
			}
			return other(pa) < other(pb)
		})
	}
	for ti := range m.tPairs {
		rank(m.tPairs[ti], func(p *pair) int { return p.m })
	}
	for mi := range m.mPairs {
		rank(m.mPairs[mi], func(p *pair) int { return p.t })
	}
}

func (m *matcher) alive(p int) bool {
	return m.tFree[m.pairs[p].t] && m.mFree[m.pairs[p].m]
}

// --- Grupos ligados por identificador (N:1 e 1:N exatos) --------------------------------------------

func (m *matcher) identifierPairs(list []int) []int {
	var out []int
	for _, p := range list {
		if m.alive(p) && m.pairs[p].ev.IdentifierMet {
			out = append(out, p)
		}
	}
	return out
}

func (m *matcher) matchIdentifierGroups() {
	// N:1 — várias transações com o mesmo identificador de repasse em uma única movimentação.
	for mi := range m.movs {
		if !m.mFree[mi] {
			continue
		}
		group := m.identifierPairs(m.mPairs[mi])
		if len(group) < 2 {
			continue
		}
		exclusive := true
		txs := make([]*Transaction, 0, len(group))
		indexes := make([]int, 0, len(group))
		for _, p := range group {
			ti := m.pairs[p].t
			if len(m.identifierPairs(m.tPairs[ti])) != 1 {
				exclusive = false
				break
			}
			indexes = append(indexes, ti)
		}
		if !exclusive {
			continue
		}
		sort.Ints(indexes)
		for _, ti := range indexes {
			txs = append(txs, &m.txs[ti])
		}
		ev := m.sc.Group(txs, []*Movement{&m.movs[mi]})
		if !ev.ValueAgrees {
			continue
		}
		m.acceptGroup(indexes, []int{mi}, ev, true)
	}
	// 1:N — uma transação recebida em várias movimentações que carregam o seu identificador.
	for ti := range m.txs {
		if !m.tFree[ti] {
			continue
		}
		group := m.identifierPairs(m.tPairs[ti])
		if len(group) < 2 {
			continue
		}
		exclusive := true
		indexes := make([]int, 0, len(group))
		for _, p := range group {
			mi := m.pairs[p].m
			if len(m.identifierPairs(m.mPairs[mi])) != 1 {
				exclusive = false
				break
			}
			indexes = append(indexes, mi)
		}
		if !exclusive {
			continue
		}
		sort.Ints(indexes)
		movs := make([]*Movement, 0, len(indexes))
		for _, mi := range indexes {
			movs = append(movs, &m.movs[mi])
		}
		ev := m.sc.Group([]*Transaction{&m.txs[ti]}, movs)
		if !ev.ValueAgrees {
			continue
		}
		m.acceptGroup([]int{ti}, indexes, ev, true)
	}
}

func (m *matcher) acceptGroup(tis, mis []int, ev Evaluation, byIdentifier bool) {
	item := Item{
		Cardinality: CardinalityManyToOne, Currency: m.txs[tis[0]].Currency,
		Criteria: ev.Criteria, Matched: ev.Matched, AmountBasis: ev.Basis,
		TransactionAmount: ptr(ev.Expected), AmountDifference: ptr(ev.Difference),
		sortSide: 0, sortIndex: tis[0],
	}
	if len(tis) == 1 {
		item.Cardinality = CardinalityOneToMany
	}
	total := decimal.Zero
	for _, ti := range tis {
		t := &m.txs[ti]
		m.tFree[ti] = false
		amount := t.Gross
		if ev.Basis == BasisNet && t.Net != nil {
			amount = *t.Net
		}
		item.TransactionIDs = append(item.TransactionIDs, t.ID)
		item.TransactionAmounts = append(item.TransactionAmounts, amount)
	}
	for _, mi := range mis {
		v := &m.movs[mi]
		m.mFree[mi] = false
		total = total.Add(v.Amount)
		item.MovementIDs = append(item.MovementIDs, v.ID)
		item.MovementAmounts = append(item.MovementAmounts, v.Amount)
	}
	item.MovementAmount = ptr(total)
	shape := fmt.Sprintf("%d transação(ões) × %d movimentação(ões)", len(tis), len(mis))
	if byIdentifier {
		ev.IdentifierMet, ev.Exact, ev.Confidence = true, true, one
		item.Status, item.MatchType, item.ReasonCode = StatusAutoReconciled, MatchExact, ReasonGroupIdentifier
		item.Justification = "Correspondência exata de grupo (BR-020), " + shape + ": todos os registros carregam o " +
			"mesmo identificador externo, a soma dos valores (" + amountText(ev.Expected, item.Currency) +
			") confere com o movimentado (" + amountText(total, item.Currency) + ") e a moeda é a mesma. Confiança 1,0000."
	} else {
		item.Status, item.MatchType, item.ReasonCode = StatusReconciledWithRemarks, MatchApproximate, ReasonGroupSum
		item.ReviewPending = true
		item.DateDifferenceDays = ptr(ev.DateDiff)
		item.Justification = "Correspondência aproximada de grupo (BR-021), " + shape + ": a soma dos valores líquidos das " +
			"transações liquidadas na mesma data (" + amountText(ev.Expected, item.Currency) + ") confere com a única " +
			"movimentação compatível (" + amountText(total, item.Currency) + "). Confiança " + comma(ev.Confidence, 4) +
			". Critérios atendidos: " + labels(ev.Matched) + "."
		item.Remarks = "Correspondência por soma de grupo, sem identificador em comum: associada com ressalva e sujeita à " +
			"aprovação de uma pessoa (BR-023)."
	}
	item.Confidence = ptr(ev.Confidence)
	m.items = append(m.items, item)
}

// --- Pares 1:1 -----------------------------------------------------------------------------------

// propose devolve o único par que o registro pode assumir sem ambiguidade, se houver.
//
// BR-024: mais de um candidato acima do piso de revisão é ambiguidade. Um identificador coincidente
// é determinante: candidatos sem identificador não tornam ambígua uma correspondência exata; duas
// correspondências exatas, sim. Quando o identificador coincide mas o valor diverge, qualquer outro
// candidato forte também é ambiguidade (o identificador aponta um registro, o valor aponta outro).
func (m *matcher) propose(list []int) (int, bool) {
	best := classWeak
	for _, p := range list {
		if m.alive(p) && m.pairs[p].class > best {
			best = m.pairs[p].class
		}
	}
	if best == classWeak {
		return 0, false
	}
	chosen, count := 0, 0
	for _, p := range list {
		if !m.alive(p) {
			continue
		}
		class := m.pairs[p].class
		if class == best || (best == classDivergent && class == classStrong) {
			chosen = p
			count++
		}
	}
	return chosen, count == 1
}

// matchPairs associa os pares em que cada lado é o único candidato forte do outro. Ninguém "ganha"
// um registro disputado: a ordem de processamento não influi no resultado. As rodadas se repetem
// porque um registro consumido deixa de ser candidato dos demais.
func (m *matcher) matchPairs() {
	for {
		proposal := make([]int, len(m.txs))
		for ti := range m.txs {
			proposal[ti] = -1
			if !m.tFree[ti] {
				continue
			}
			if p, ok := m.propose(m.tPairs[ti]); ok {
				proposal[ti] = p
			}
		}
		var accepted []int
		for mi := range m.movs {
			if !m.mFree[mi] {
				continue
			}
			if p, ok := m.propose(m.mPairs[mi]); ok && proposal[m.pairs[p].t] == p {
				accepted = append(accepted, p)
			}
		}
		if len(accepted) == 0 {
			return
		}
		for _, p := range accepted {
			m.acceptPair(&m.pairs[p])
		}
	}
}

func (m *matcher) acceptPair(p *pair) {
	t, v := &m.txs[p.t], &m.movs[p.m]
	m.tFree[p.t], m.mFree[p.m] = false, false
	ev := p.ev
	item := Item{
		Cardinality: CardinalityOneToOne, Currency: t.Currency,
		TransactionIDs: []uuid.UUID{t.ID}, TransactionAmounts: []decimal.Decimal{ev.Expected},
		MovementIDs: []uuid.UUID{v.ID}, MovementAmounts: []decimal.Decimal{v.Amount},
		Confidence: ptr(ev.Confidence), Criteria: ev.Criteria, Matched: ev.Matched,
		TransactionAmount: ptr(ev.Expected), MovementAmount: ptr(v.Amount), AmountBasis: ev.Basis,
		AmountDifference: ptr(ev.Difference), DateDifferenceDays: ptr(ev.DateDiff),
		sortSide: 0, sortIndex: p.t,
	}
	basis := "valor bruto"
	if ev.Basis == BasisNet {
		basis = "valor líquido"
	}
	met := "Critérios atendidos: " + labels(ev.Matched) + "."
	switch p.class {
	case classExact:
		item.Status, item.MatchType, item.ReasonCode = StatusAutoReconciled, MatchExact, ReasonExactMatch
		item.Justification = "Correspondência exata (BR-020): identificador externo coincidente, mesmo valor (" + basis + " " +
			amountText(ev.Expected, t.Currency) + " × movimentação " + amountText(v.Amount, t.Currency) +
			") e mesma moeda. Confiança 1,0000. " + met
	case classDivergent:
		item.MatchType, item.ReviewPending = MatchApproximate, true
		item.Status, item.ReasonCode = StatusDivergent, ReasonAmountMismatch
		rule := "Divergência (BR-025)"
		if ev.Difference.Abs().GreaterThanOrEqual(m.rs.MaterialDifference) {
			item.Status, item.ReasonCode = StatusCriticalInconsistency, ReasonMaterialDivergence
			rule = "Inconsistência crítica (BR-030): divergência igual ou acima do valor material de " +
				amountText(m.rs.MaterialDifference, t.Currency) + " em registro de identificador coincidente (BR-025)"
		}
		item.Justification = rule + ": identificador externo coincidente, mas a movimentação (" +
			amountText(v.Amount, t.Currency) + ") difere do " + basis + " esperado (" + amountText(ev.Expected, t.Currency) +
			") em " + amountText(ev.Difference, t.Currency) + ", acima da tolerância de " +
			amountText(m.sc.Tolerance(ev.Expected), t.Currency) + " (BR-027). " + met
	default:
		item.MatchType = MatchApproximate
		head := "Correspondência aproximada (BR-021) com confiança " + comma(ev.Confidence, 4) + " e candidato único"
		switch {
		case ev.Confidence.LessThan(m.rs.AutoMatchConfidence):
			item.Status, item.ReasonCode, item.ReviewPending = StatusReconciledWithRemarks, ReasonConfidenceBand, true
			item.Justification = head + " (BR-023). " + met
			item.Remarks = "Confiança " + comma(ev.Confidence, 4) + " entre o piso de revisão " +
				comma(m.rs.ReviewConfidenceFloor, 2) + " e o limiar automático " + comma(m.rs.AutoMatchConfidence, 2) + "."
		case ev.DateDiff != 0:
			item.Status, item.ReasonCode, item.ReviewPending = StatusReconciledWithRemarks, ReasonDateDivergence, true
			item.Justification = head + " (BR-023). " + met
			item.Remarks = fmt.Sprintf("Divergência apenas de data: a movimentação está a %d dia(s) da data de referência "+
				"da transação, dentro da janela.", abs(ev.DateDiff))
		default:
			item.Status, item.ReasonCode = StatusAutoReconciled, ReasonApproximateMatch
			item.Justification = head + ", igual ou acima do limiar automático " + comma(m.rs.AutoMatchConfidence, 2) +
				" (BR-022). " + met
		}
	}
	m.items = append(m.items, item)
}

// --- Grupos por soma na data de liquidação (N:1 aproximado) ----------------------------------------

// matchSettlementGroups trata o repasse agrupado: várias vendas da mesma origem, liquidadas na mesma
// data, creditadas em uma única movimentação pelo total líquido. Só o grupo inteiro é testado — não
// há busca de subconjuntos, que seria tão arbitrária quanto custosa.
func (m *matcher) matchSettlementGroups() {
	type group struct {
		members    []int
		settledDay int
	}
	var order []string
	groups := map[string]*group{}
	for ti := range m.txs {
		t := &m.txs[ti]
		if !m.tFree[ti] || !t.hasSettled || t.Net == nil {
			continue
		}
		account := "-"
		if t.AccountID != nil {
			account = t.AccountID.String()
		}
		key := strings.Join([]string{t.Currency, t.Direction, account, t.SourceSystem, strconv.Itoa(t.settledDay)}, "|")
		g, ok := groups[key]
		if !ok {
			g = &group{settledDay: t.settledDay}
			groups[key] = g
			order = append(order, key)
		}
		g.members = append(g.members, ti)
	}
	candidates := map[string][]int{}
	claims := map[int]int{}
	for _, key := range order {
		g := groups[key]
		if len(g.members) < 2 {
			continue
		}
		first := &m.txs[g.members[0]]
		sum := decimal.Zero
		primary := false
		for _, ti := range g.members {
			sum = sum.Add(*m.txs[ti].Net)
			primary = primary || m.txs[ti].Primary
		}
		tolerance := m.sc.Tolerance(sum)
		for _, mi := range m.amountRange(bucket(first.Currency, first.Direction), sum.Sub(tolerance), sum.Add(tolerance)) {
			v := &m.movs[mi]
			if !m.mFree[mi] || abs(v.day-g.settledDay) > m.rs.DateWindowDays {
				continue
			}
			if first.AccountID != nil && *first.AccountID != v.AccountID {
				continue
			}
			if !primary && !v.Primary {
				continue
			}
			rejected := false
			for _, ti := range g.members {
				rejected = rejected || m.rejected[Pair{TransactionID: m.txs[ti].ID, MovementID: v.ID}]
			}
			if rejected {
				continue
			}
			candidates[key] = append(candidates[key], mi)
			claims[mi]++
		}
	}
	for _, key := range order {
		list := candidates[key]
		// Mais de uma movimentação compatível, ou movimentação compatível com mais de um grupo, é ambiguidade.
		if len(list) != 1 || claims[list[0]] != 1 {
			continue
		}
		g := groups[key]
		txs := make([]*Transaction, 0, len(g.members))
		for _, ti := range g.members {
			txs = append(txs, &m.txs[ti])
		}
		ev := m.sc.Group(txs, []*Movement{&m.movs[list[0]]})
		if !ev.ValueAgrees {
			continue
		}
		m.acceptGroup(g.members, list, ev, false)
	}
}

// --- O que sobrou: fila de revisão e ausências -----------------------------------------------------

func (m *matcher) remaining() {
	for ti := range m.txs {
		t := &m.txs[ti]
		if !m.tFree[ti] || !t.Primary {
			continue
		}
		item := Item{
			MatchType: MatchNone, Cardinality: CardinalityNone, Currency: t.Currency,
			TransactionIDs: []uuid.UUID{t.ID}, TransactionAmounts: []decimal.Decimal{t.Gross},
			TransactionAmount: ptr(t.Gross), AmountBasis: BasisGross,
			Criteria: []Criterion{}, Matched: []string{}, sortSide: 0, sortIndex: ti,
		}
		var live []*pair
		for _, p := range m.tPairs[ti] {
			if m.alive(p) {
				live = append(live, &m.pairs[p])
			}
		}
		if len(live) == 0 {
			item.Status = StatusUnmatched
			if t.Status == "settled" {
				item.ReasonCode = ReasonMissingMovement
				item.Justification = fmt.Sprintf("Sem correspondência (BR-026): transação liquidada sem movimentação bancária "+
					"dentro da janela (%d dia(s) em torno do fato, %d dia(s) para a liquidação). Nenhum candidato com confiança "+
					"igual ou acima de %s.", m.rs.DateWindowDays, m.rs.SettlementWindowDays, comma(m.rs.CandidateFloor, 2))
			} else {
				item.ReasonCode = ReasonPendingSettlement
				item.Justification = "Sem correspondência (BR-026): nenhuma movimentação candidata com confiança igual ou acima de " +
					comma(m.rs.CandidateFloor, 2) + ". A transação não consta como liquidada, então a ausência de movimentação " +
					"pode ser esperada."
			}
		} else {
			m.awaiting(&item, live, "movimentações")
			for _, p := range live[:min(len(live), m.rs.MaxCandidates)] {
				item.Candidates = append(item.Candidates, Candidate{
					MovementID: ptr(m.movs[p.m].ID), MatchType: candidateType(p), Evaluation: p.ev})
			}
		}
		m.items = append(m.items, item)
	}
	for mi := range m.movs {
		v := &m.movs[mi]
		if !m.mFree[mi] || !v.Primary {
			continue
		}
		item := Item{
			MatchType: MatchNone, Cardinality: CardinalityNone, Currency: v.Currency,
			MovementIDs: []uuid.UUID{v.ID}, MovementAmounts: []decimal.Decimal{v.Amount}, MovementAmount: ptr(v.Amount),
			Criteria: []Criterion{}, Matched: []string{}, sortSide: 1, sortIndex: mi,
		}
		var live []*pair
		for _, p := range m.mPairs[mi] {
			if m.alive(p) {
				live = append(live, &m.pairs[p])
			}
		}
		if len(live) == 0 {
			item.Status, item.ReasonCode = StatusUnmatched, ReasonMissingTransaction
			item.Justification = "Sem correspondência (BR-026): movimentação bancária sem transação correspondente. Nenhum " +
				"candidato com confiança igual ou acima de " + comma(m.rs.CandidateFloor, 2) + "."
		} else {
			m.awaiting(&item, live, "transações")
			for _, p := range live[:min(len(live), m.rs.MaxCandidates)] {
				item.Candidates = append(item.Candidates, Candidate{
					TransactionID: ptr(m.txs[p.t].ID), MatchType: candidateType(p), Evaluation: p.ev})
			}
		}
		m.items = append(m.items, item)
	}
}

func candidateType(p *pair) string {
	if p.ev.Exact {
		return MatchExact
	}
	return MatchApproximate
}

// awaiting preenche o resultado que vai para a fila de revisão, com o motivo de não ter sido associado.
func (m *matcher) awaiting(item *Item, live []*pair, counterpart string) {
	item.Status, item.ReviewPending = StatusAwaitingReview, true
	strong := 0
	for _, p := range live {
		if p.class != classWeak {
			strong++
		}
	}
	best := live[0]
	switch {
	case strong > 1:
		item.ReasonCode = ReasonAmbiguous
		item.Justification = fmt.Sprintf("Aguardando revisão (BR-024): %d %s candidatas acima do piso de %s. Registro "+
			"ambíguo nunca é associado automaticamente.", strong, counterpart, comma(m.rs.ReviewConfidenceFloor, 2))
	case strong == 1:
		item.ReasonCode = ReasonAmbiguous
		item.Justification = "Aguardando revisão (BR-024): há um candidato acima do piso de " +
			comma(m.rs.ReviewConfidenceFloor, 2) + ", mas ele também é candidato de outro registro. Registro ambíguo " +
			"nunca é associado automaticamente."
	case !best.ev.ValueAgrees:
		item.ReasonCode = ReasonAmountMismatch
		item.Justification = "Aguardando revisão (BR-024): o melhor candidato (confiança " + comma(best.ev.Confidence, 4) +
			") tem valor divergente em " + amountText(best.ev.Difference, item.Currency) +
			", acima da tolerância (BR-027). Valor divergente sem identificador coincidente não é associado automaticamente."
	default:
		item.ReasonCode = ReasonLowConfidence
		item.Justification = "Aguardando revisão (BR-024): o melhor candidato tem confiança " + comma(best.ev.Confidence, 4) +
			", abaixo do piso de " + comma(m.rs.ReviewConfidenceFloor, 2) + "."
	}
}
