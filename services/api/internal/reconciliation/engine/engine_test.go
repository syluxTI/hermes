package engine

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func dec(v string) decimal.Decimal { return decimal.RequireFromString(v) }

func decPtr(v string) *decimal.Decimal {
	d := dec(v)
	return &d
}

func testRuleset() Ruleset {
	return Ruleset{
		Version: RulesetVersion, Weights: DefaultWeights(),
		AmountToleranceAbsolute: dec("0.01"), AmountToleranceRelative: dec("0.0001"),
		DateWindowDays: 3, SettlementWindowDays: 7,
		AutoMatchConfidence: dec("0.90"), ReviewConfidenceFloor: dec("0.70"),
		CandidateFloor: CandidateFloorDefault, MaterialDifference: dec("100.00"),
		MaxCandidates: DefaultMaxCandidates, Timezone: "America/Sao_Paulo",
	}
}

// id devolve um UUID fixo: os testes puros não dependem de UUID aleatório.
func id(n int) uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("00000000-0000-4000-8000-%012d", n))
}

func at(day int) time.Time { return time.Date(2026, 3, day, 15, 0, 0, 0, time.UTC) }

func account() *uuid.UUID {
	v := id(900)
	return &v
}

func tx(n int, gross string, day int, mutate ...func(*Transaction)) Transaction {
	t := Transaction{ID: id(n), CompanyID: id(800), AccountID: account(), SourceSystem: "file:vendas",
		Direction: "inflow", Status: "settled", Currency: "BRL", Gross: dec(gross), OccurredAt: at(day),
		Institution: "Banco Teste", Primary: true}
	for _, fn := range mutate {
		fn(&t)
	}
	return t
}

func mov(n int, amount string, day int, mutate ...func(*Movement)) Movement {
	m := Movement{ID: id(n), CompanyID: id(800), AccountID: *account(), SourceSystem: "file:extrato",
		Direction: "inflow", Currency: "BRL", Amount: dec(amount), OccurredAt: at(day),
		Institution: "Banco Teste", Primary: true}
	for _, fn := range mutate {
		fn(&m)
	}
	return m
}

func run(t *testing.T, in Input) Result {
	t.Helper()
	if in.Ruleset.Version == "" {
		in.Ruleset = testRuleset()
	}
	result, err := Run(in)
	if err != nil {
		t.Fatalf("motor falhou: %v", err)
	}
	return result
}

// dump descreve o resultado por inteiro, para comparar execuções.
func dump(r Result) string {
	var b strings.Builder
	for i, item := range r.Items {
		conf := "-"
		if item.Confidence != nil {
			conf = item.Confidence.StringFixed(4)
		}
		fmt.Fprintf(&b, "%d %s %s %s %s conf=%s T=%v M=%v %s", i, item.Status, item.MatchType, item.Cardinality,
			item.ReasonCode, conf, item.TransactionIDs, item.MovementIDs, item.Justification)
		for _, c := range item.Criteria {
			fmt.Fprintf(&b, " %s:%s:%s", c.Key, c.Outcome, c.Contribution)
		}
		for _, c := range item.Candidates {
			fmt.Fprintf(&b, " C[%v %v %s]", c.TransactionID, c.MovementID, c.Evaluation.Confidence.StringFixed(4))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func find(t *testing.T, r Result, record uuid.UUID) Item {
	t.Helper()
	for _, item := range r.Items {
		for _, x := range append(append([]uuid.UUID{}, item.TransactionIDs...), item.MovementIDs...) {
			if x == record {
				return item
			}
		}
	}
	t.Fatalf("registro %s sem resultado", record)
	return Item{}
}

// A ordem em que os registros chegam não muda nada: a ordenação é total (data, sequência de
// origem, id) e nenhuma decisão depende de ordem de mapa, relógio ou aleatoriedade.
func TestResultDoesNotDependOnInputOrder(t *testing.T) {
	var txs []Transaction
	var movs []Movement
	n := 1
	next := func() int { n++; return n }
	for i := 0; i < 40; i++ {
		day := 1 + i%20
		switch i % 5 {
		case 0: // exato
			ext := fmt.Sprintf("PED-%04d", i)
			txs = append(txs, tx(next(), "150.00", day, func(t *Transaction) { t.ExternalID = ext }))
			movs = append(movs, mov(next(), "150.00", day, func(m *Movement) { m.DocumentNumber = ext }))
		case 1: // ambíguo: valores e datas iguais entre vários registros
			txs = append(txs, tx(next(), "300.00", 5, func(t *Transaction) { t.Description = "PIX RECEBIDO" }))
			movs = append(movs, mov(next(), "300.00", 5, func(m *Movement) { m.Description = "PIX RECEBIDO" }))
		case 2: // aproximado único
			amount := fmt.Sprintf("%d.37", 1000+i)
			txs = append(txs, tx(next(), amount, day, func(t *Transaction) { t.Description = "VENDA LOJA" }))
			movs = append(movs, mov(next(), amount, day+1, func(m *Movement) { m.Description = "VENDA LOJA" }))
		case 3: // ausências dos dois lados
			txs = append(txs, tx(next(), fmt.Sprintf("%d.11", 5000+i), day))
			movs = append(movs, mov(next(), fmt.Sprintf("%d.99", 7000+i), day))
		case 4: // duplicidade
			txs = append(txs, tx(next(), "77.70", 9, func(t *Transaction) { t.CounterpartyTaxID = "12345678000199" }))
		}
	}
	reference := dump(run(t, Input{Transactions: append([]Transaction{}, txs...), Movements: append([]Movement{}, movs...)}))
	if strings.Count(reference, "\n") < 40 {
		t.Fatalf("cenário pequeno demais:\n%s", reference)
	}
	for _, status := range []string{StatusAutoReconciled, StatusReconciledWithRemarks, StatusAwaitingReview, StatusDuplicate, StatusUnmatched} {
		if !strings.Contains(reference, " "+status+" ") {
			t.Errorf("o cenário não produziu %s", status)
		}
	}
	// Embaralhamento com semente fixa: o teste em si é reproduzível.
	rng := rand.New(rand.NewSource(20260322))
	for round := 0; round < 25; round++ {
		a := append([]Transaction{}, txs...)
		b := append([]Movement{}, movs...)
		rng.Shuffle(len(a), func(i, j int) { a[i], a[j] = a[j], a[i] })
		rng.Shuffle(len(b), func(i, j int) { b[i], b[j] = b[j], b[i] })
		if got := dump(run(t, Input{Transactions: a, Movements: b})); got != reference {
			t.Fatalf("rodada %d: o resultado mudou com a ordem de entrada", round)
		}
	}
}

// Registro ambíguo nunca é associado automaticamente, em nenhuma configuração simétrica.
func TestAmbiguityIsNeverResolvedAutomatically(t *testing.T) {
	for _, shape := range [][2]int{{1, 2}, {2, 1}, {2, 2}, {3, 3}, {2, 5}} {
		var txs []Transaction
		var movs []Movement
		for i := 0; i < shape[0]; i++ {
			txs = append(txs, tx(10+i, "300.00", 5, func(t *Transaction) { t.Description = "PIX RECEBIDO" }))
		}
		for i := 0; i < shape[1]; i++ {
			movs = append(movs, mov(50+i, "300.00", 5, func(m *Movement) { m.Description = "PIX RECEBIDO" }))
		}
		result := run(t, Input{Transactions: txs, Movements: movs})
		if len(result.Items) != shape[0]+shape[1] {
			t.Fatalf("%v: %d resultados", shape, len(result.Items))
		}
		for _, item := range result.Items {
			if item.Status != StatusAwaitingReview || len(item.TransactionIDs)+len(item.MovementIDs) != 1 || !item.ReviewPending {
				t.Errorf("%v: registro ambíguo virou %s com %d membro(s)", shape, item.Status, len(item.TransactionIDs)+len(item.MovementIDs))
			}
			if len(item.Candidates) == 0 || len(item.Candidates) > DefaultMaxCandidates {
				t.Errorf("%v: %d candidato(s)", shape, len(item.Candidates))
			}
		}
	}
	// Um identificador desfaz a ambiguidade: o par identificado concilia; o outro crédito sobra sozinho.
	txs := []Transaction{tx(10, "300.00", 5, func(t *Transaction) { t.ExternalID = "PED-777001" })}
	movs := []Movement{mov(50, "300.00", 5), mov(51, "300.00", 5, func(m *Movement) { m.DocumentNumber = "PED-777001" })}
	result := run(t, Input{Transactions: txs, Movements: movs})
	if item := find(t, result, id(10)); item.Status != StatusAutoReconciled || item.MatchType != MatchExact || item.MovementIDs[0] != id(51) {
		t.Errorf("identificador deveria decidir: %s %v", item.Status, item.MovementIDs)
	}
	if item := find(t, result, id(50)); item.Status != StatusUnmatched {
		t.Errorf("o crédito sem identificador deveria sobrar: %s", item.Status)
	}
}

// BR-027 no limite decimal: a tolerância é inclusiva; um milionésimo acima já diverge.
func TestToleranceEdges(t *testing.T) {
	s, err := NewScorer(testRuleset())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		expected, difference string
		within               bool
	}{
		{"50.00", "0.01", true},
		{"50.00", "-0.01", true},
		{"50.00", "0.010001", false},
		{"50.00", "-0.010001", false},
		{"100.00", "0.01", true},             // 0,01% de 100 = 0,01: os dois limites coincidem
		{"100.01", "0.010001", true},         // 0,01% de 100,01 = 0,010001
		{"100.01", "0.010002", false},        //
		{"1000000.00", "100.00", true},       // relativo maior que o absoluto
		{"1000000.00", "100.000001", false},  //
		{"1000000.00", "-100.000001", false}, //
		{"0.00", "0.01", true},
		{"0.00", "0.010001", false},
	} {
		if got := s.Within(dec(c.difference), dec(c.expected)); got != c.within {
			t.Errorf("esperado %s, diferença %s: dentro=%v, esperado %v (tolerância %s)", c.expected, c.difference, got,
				c.within, s.Tolerance(dec(c.expected)))
		}
	}
	if got := s.Tolerance(dec("-1000000.00")); !got.Equal(dec("100")) {
		t.Errorf("a tolerância relativa usa o valor absoluto: %s", got)
	}
}

// Moedas diferentes nunca se correspondem, e sentido diferente também não: nem como candidato.
func TestCurrenciesAndDirectionsNeverMatch(t *testing.T) {
	txs := []Transaction{
		tx(10, "80.00", 5, func(t *Transaction) { t.ExternalID = "PED-USD-01"; t.Currency = "USD" }),
		tx(11, "90.00", 6, func(t *Transaction) { t.ExternalID = "PED-OUT-01"; t.Direction = "outflow" }),
	}
	movs := []Movement{
		mov(50, "80.00", 5, func(m *Movement) { m.DocumentNumber = "PED-USD-01" }),
		mov(51, "90.00", 6, func(m *Movement) { m.DocumentNumber = "PED-OUT-01" }),
	}
	result := run(t, Input{Transactions: txs, Movements: movs})
	if len(result.Items) != 4 {
		t.Fatalf("esperava quatro ausências, vieram %d", len(result.Items))
	}
	for _, item := range result.Items {
		if item.Status != StatusUnmatched || len(item.Candidates) != 0 {
			t.Errorf("%s com %d candidato(s): moeda ou sentido diferente não pode casar", item.Status, len(item.Candidates))
		}
	}
}

// Desconhecido não é zero: líquido, taxa e deduções ausentes não entram na conta nem contam contra.
func TestUnknownIsNotZero(t *testing.T) {
	s, err := NewScorer(testRuleset())
	if err != nil {
		t.Fatal(err)
	}
	a := tx(10, "100.00", 5)
	b := mov(50, "100.00", 5)
	s.PrepareTransaction(&a)
	s.PrepareMovement(&b)
	ev := s.Pair(&a, &b)
	outcomes := map[string]Criterion{}
	for _, c := range ev.Criteria {
		outcomes[c.Key] = c
	}
	for _, key := range []string{CriterionNetAmount, CriterionFee, CriterionSettlementDate, CriterionTaxID, CriterionCustomer, CriterionInstallment} {
		if outcomes[key].Outcome != OutcomeNotApplicable || outcomes[key].TransactionValue != nil {
			t.Errorf("%s: dado ausente deveria ser não aplicável e sem valor: %+v", key, outcomes[key])
		}
	}
	if !ev.Confidence.Equal(dec("1")) {
		t.Errorf("critérios sem dado não podem derrubar a confiança: %s", ev.Confidence)
	}
	// Líquido conhecido e igual a zero é um dado: não bate com a movimentação de 100 pelo líquido.
	zero := tx(11, "100.00", 5, func(t *Transaction) { t.Net = decPtr("0") })
	s.PrepareTransaction(&zero)
	ev = s.Pair(&zero, &b)
	for _, c := range ev.Criteria {
		if c.Key == CriterionNetAmount && (c.Outcome == OutcomeNotApplicable || c.TransactionValue == nil) {
			t.Errorf("líquido zero é conhecido e deve ser avaliado: %+v", c)
		}
	}
	// Identidade de BR-004: com dedução desconhecida só se prova que o líquido é grande demais.
	result := run(t, Input{Transactions: []Transaction{
		tx(20, "1000.00", 5, func(t *Transaction) { t.Net = decPtr("500.00"); t.Fee = decPtr("30.00") }),  // imposto desconhecido: nada provado
		tx(21, "1000.00", 6, func(t *Transaction) { t.Net = decPtr("1200.00"); t.Fee = decPtr("30.00") }), // líquido > bruto − taxa por 230
		tx(22, "1000.00", 7, func(t *Transaction) {
			t.Net, t.Fee, t.Tax, t.Discount = decPtr("500.00"), decPtr("30.00"), decPtr("0"), decPtr("0")
		}),
	}})
	if got := find(t, result, id(20)); got.Status == StatusCriticalInconsistency {
		t.Error("dedução desconhecida não prova quebra de identidade")
	}
	if got := find(t, result, id(21)); got.Status != StatusCriticalInconsistency {
		t.Errorf("líquido maior que o possível é quebra provada: %s", got.Status)
	}
	if got := find(t, result, id(22)); got.Status != StatusCriticalInconsistency || !got.AmountDifference.Equal(dec("-470")) {
		t.Errorf("quebra com todas as deduções conhecidas: %s %v", got.Status, got.AmountDifference)
	}
}

// Registros de margem e travados: servem (ou não) de contraparte, mas nunca recebem resultado próprio.
func TestMarginAndLockedRecords(t *testing.T) {
	txs := []Transaction{
		tx(10, "640.00", 31, func(t *Transaction) { t.ExternalID = "EDGE-0001" }),
		tx(11, "55.00", 10, func(t *Transaction) { t.Primary = false }),
		tx(12, "91.00", 12, func(t *Transaction) { t.ExternalID = "LOCK-0001" }),
	}
	movs := []Movement{
		mov(50, "640.00", 31, func(m *Movement) { m.DocumentNumber = "EDGE-0001"; m.Primary = false }),
		mov(51, "55.00", 10, func(m *Movement) { m.Primary = false }),
		mov(52, "91.00", 12, func(m *Movement) { m.DocumentNumber = "LOCK-0001"; m.Locked = true }),
	}
	result := run(t, Input{Transactions: txs, Movements: movs})
	if len(result.Items) != 2 {
		t.Fatalf("esperava 2 resultados (par da borda e ausência), vieram %d:\n%s", len(result.Items), dump(result))
	}
	if item := find(t, result, id(10)); item.Status != StatusAutoReconciled || item.MovementIDs[0] != id(50) {
		t.Errorf("registro primário deveria usar a contraparte da margem: %s", item.Status)
	}
	if item := find(t, result, id(12)); item.Status != StatusUnmatched || len(item.Candidates) != 0 {
		t.Errorf("contraparte travada por decisão humana não é candidata: %s", item.Status)
	}
	// Par rejeitado por uma pessoa: nem associação nem candidato.
	result = run(t, Input{Transactions: txs[:1], Movements: movs[:1],
		RejectedPairs: map[Pair]bool{{TransactionID: id(10), MovementID: id(50)}: true}})
	if item := find(t, result, id(10)); item.Status != StatusUnmatched || len(item.Candidates) != 0 {
		t.Errorf("par rejeitado foi refeito: %s", item.Status)
	}
}

func TestRulesetValidation(t *testing.T) {
	for name, mutate := range map[string]func(*Ruleset){
		"peso ausente":         func(r *Ruleset) { r.Weights = r.Weights[1:] },
		"peso repetido":        func(r *Ruleset) { r.Weights = append(r.Weights, r.Weights[0]) },
		"peso zero":            func(r *Ruleset) { r.Weights[0].Weight = decimal.Zero },
		"tolerância negativa":  func(r *Ruleset) { r.AmountToleranceAbsolute = dec("-0.01") },
		"janela negativa":      func(r *Ruleset) { r.DateWindowDays = -1 },
		"piso acima do limiar": func(r *Ruleset) { r.ReviewConfidenceFloor = dec("0.95") },
		"limiar acima de um":   func(r *Ruleset) { r.AutoMatchConfidence = dec("1.5") },
		"fuso inexistente":     func(r *Ruleset) { r.Timezone = "Marte/Olympus" },
	} {
		rs := testRuleset()
		rs.Weights = append([]Weight{}, rs.Weights...)
		mutate(&rs)
		if _, err := NewScorer(rs); err == nil {
			t.Errorf("%s: ruleset inválido foi aceito", name)
		}
	}
	if _, err := NewScorer(testRuleset()); err != nil {
		t.Errorf("ruleset padrão recusado: %v", err)
	}
	total := decimal.Zero
	for _, w := range DefaultWeights() {
		total = total.Add(w.Weight)
	}
	if len(DefaultWeights()) != 13 || !total.Equal(dec("2.08")) {
		t.Errorf("pesos de BUSINESS_RULES §3.1: %d critérios somando %s", len(DefaultWeights()), total)
	}
}

func TestTextHelpers(t *testing.T) {
	if got := fold("Ação Çedilha épica"); got != "ACAO CEDILHA EPICA" {
		t.Errorf("fold: %q", got)
	}
	if got := parseInstallment("COMPRA PARCELA 2/6 LOJA"); got == nil || got.number != 2 || got.total != 6 {
		t.Errorf("parcela: %+v", got)
	}
	// Data não é parcela.
	if got := parseInstallment("PIX 10/03 LOJA"); got != nil {
		t.Errorf("data lida como parcela: %+v", got)
	}
	m := mov(1, "1.00", 1, func(m *Movement) { m.Description = "PIX RECEBIDO NSU778899 LOJA 12" })
	s, _ := NewScorer(testRuleset())
	s.PrepareMovement(&m)
	if !hasIdentifier(&m, identifier("nsu778899")) {
		t.Error("identificador dentro do histórico não foi reconhecido")
	}
	// Texto curto ou sem dígito não vale como identificador solto no histórico.
	if hasIdentifier(&m, identifier("LOJA")) || hasIdentifier(&m, identifier("12")) {
		t.Error("palavra comum ou número curto não pode valer como identificador")
	}
}
