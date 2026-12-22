package engine

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func d(v string) decimal.Decimal { return decimal.RequireFromString(v) }

func dp(v string) *decimal.Decimal {
	x := d(v)
	return &x
}

func ruleset() Ruleset {
	return Ruleset{Version: RulesetVersion, AmountTolerance: d("0.01"), Timezone: "America/Sao_Paulo", ClauseTypes: DefaultClauseTypes()}
}

func fact(charged string, base *string) Fact {
	f := Fact{Kind: FactPaymentFee, Key: "fee:1", FeeType: "mdr", Charged: d(charged), Currency: "BRL", Date: "2026-03-10"}
	if base != nil {
		f.Base = dp(*base)
	}
	return f
}

func percent(rate string, validated bool) Clause {
	return Clause{ID: uuid.New(), ContractID: uuid.New(), ContractTitle: "Credenciamento", ClauseType: "fee_rate", Label: "MDR",
		Version: 1, Unit: "percent", Rate: dp(rate), ValidFrom: "2025-01-01", Validated: validated, Source: SourceContractClause}
}

func found(c Clause) []Lookup {
	return []Lookup{{ClauseType: "fee_rate", Outcome: OutcomeFound, Clause: &c, ContractID: &c.ContractID},
		{ClauseType: "fixed_fee", Outcome: OutcomeNoClause, Reason: "Não há cláusula de tarifa fixa."}}
}

func s(v string) *string { return &v }

// Precisão decimal de percentuais em valores de borda: nada passa por float, nada é arredondado antes
// da comparação.
func TestPercentPrecisionOnEdgeValues(t *testing.T) {
	cases := []struct {
		name, base, rate, charged, expected, diff, class string
	}{
		{"dízima do percentual não some", "0.01", "2.49", "0.000249", "0.000249", "0", ClassRegular},
		{"um centavo de base, taxa de oito casas", "0.01", "0.00000001", "0", "0.000000000001", "-0.000000000001", ClassRegular},
		{"0.1 + 0.2 não vira 0.30000000000000004", "0.30", "33.33333333", "0.10", "0.099999999990", "0.000000000010", ClassRegular},
		{"valor muito grande sem perda", "99999999999999.999999", "3.5", "3500000000000.00", "3499999999999.99999996500", "0.00000003500", ClassRegular},
		{"exatamente na tolerância é regular", "100.00", "2.49", "2.50", "2.4900", "0.0100", ClassRegular},
		{"um milionésimo acima da tolerância é divergência", "100.00", "2.49", "2.500001", "2.4900", "0.010001", ClassDivergence},
		{"100% da base", "1234.56", "100", "1234.56", "1234.5600", "0", ClassRegular},
		{"taxa zero contratada", "1000.00", "0", "5.00", "0", "5", ClassDivergence},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Evaluate(fact(c.charged, s(c.base)), found(percent(c.rate, true)), ruleset())
			if r.Expected == nil || !r.Expected.Equal(d(c.expected)) {
				t.Fatalf("esperado %s, veio %v", c.expected, r.Expected)
			}
			if !r.Difference.Equal(d(c.diff)) {
				t.Fatalf("diferença %s, veio %s", c.diff, r.Difference)
			}
			if r.Classification != c.class {
				t.Fatalf("classificação %s, veio %s", c.class, r.Classification)
			}
		})
	}
}

// BR-042: diferença não é irregularidade — o motor só produz as quatro classificações iniciais.
func TestEngineNeverConcludesIrregularity(t *testing.T) {
	results := []Result{
		Evaluate(fact("50.00", s("100.00")), found(percent("2.49", true)), ruleset()),
		Evaluate(fact("2.49", s("100.00")), found(percent("2.49", true)), ruleset()),
		Evaluate(fact("2.49", s("100.00")), nil, ruleset()),
		Evaluate(fact("1.00", s("100.00")), found(percent("2.49", true)), ruleset()),
	}
	allowed := map[string]bool{ClassRegular: true, ClassDivergence: true, ClassNoBasis: true, ClassSpecialistReview: true}
	for i, r := range results {
		if !allowed[r.Classification] {
			t.Fatalf("resultado %d: o motor produziu %s", i, r.Classification)
		}
	}
	over := results[0]
	if over.Classification != ClassDivergence || !over.Impact.Equal(d("47.51")) || !over.NeedsReview {
		t.Fatalf("cobrança a maior deve nascer como divergência com impacto 47.51 e revisão: %+v", over)
	}
	under := results[3]
	if under.Classification != ClassDivergence || !under.Impact.IsZero() {
		t.Fatalf("cobrança a menor é divergência favorável, sem impacto a recuperar: %s %s", under.Classification, under.Impact)
	}
}

// BR-041: sem fonte, "sem base documental" — nunca indevida, e sem valor esperado inventado.
func TestNoBasisIsNeverUndue(t *testing.T) {
	r := Evaluate(fact("9.90", s("100.00")), []Lookup{{ClauseType: "fee_rate", Outcome: OutcomeNoContract, Reason: "Nenhum contrato com a contraparte."}}, ruleset())
	if r.Classification != ClassNoBasis || r.ExpectedSource != SourceNone {
		t.Fatalf("classificação %s fonte %s", r.Classification, r.ExpectedSource)
	}
	if r.Expected != nil || r.Difference != nil || r.Impact != nil {
		t.Fatalf("sem fonte não há esperado, diferença nem impacto: %v %v %v", r.Expected, r.Difference, r.Impact)
	}
	if !strings.Contains(r.Rationale, "não indica cobrança indevida") {
		t.Fatalf("a fundamentação precisa dizer que ausência de base não é cobrança indevida: %s", r.Rationale)
	}
}

// BR-046: cláusula sem validação humana é indício — valor esperado indicativo, sem impacto e sem
// classificação definitiva.
func TestUnvalidatedClauseIsOnlyAnIndication(t *testing.T) {
	c := percent("2.49", false)
	c.Confidence = dp("0.42")
	r := Evaluate(fact("50.00", s("100.00")), found(c), ruleset())
	if r.Classification != ClassSpecialistReview || r.Impact != nil || r.SourceValidated {
		t.Fatalf("classificação %s impacto %v validada %v", r.Classification, r.Impact, r.SourceValidated)
	}
	if r.Expected == nil || !r.Expected.Equal(d("2.49")) {
		t.Fatalf("o valor esperado indicativo deve aparecer: %v", r.Expected)
	}
	if !r.Confidence.Equal(d("0.42")) {
		t.Fatalf("a confiança explicitada é a da extração: %s", r.Confidence)
	}
}

// §4.1: havendo conflito entre fontes, prevalece a de maior hierarquia e o conflito fica no achado.
func TestSourceHierarchyAndRecordedConflict(t *testing.T) {
	contract := percent("2.00", true)
	table := percent("3.00", true)
	table.Source, table.Label = SourceFeeTable, "Tabela"
	amendment := percent("2.50", true)
	amendment.Source, amendment.Label = SourceAmendment, "Aditivo"
	lookups := []Lookup{{ClauseType: "fee_rate", Outcome: OutcomeAmbiguous, Candidates: []Clause{table, amendment, contract}}}
	f := fact("3.00", s("100.00"))
	f.Declared = &Declared{Source: "provider_doc", Amount: dp("3.00")}
	r := Evaluate(f, lookups, ruleset())
	if r.ExpectedSource != SourceContractClause || !r.Expected.Equal(d("2")) {
		t.Fatalf("deveria prevalecer a cláusula contratual (2.00): fonte %s esperado %s", r.ExpectedSource, r.Expected)
	}
	if !r.SourceConflict || len(r.Conflicts) != 3 {
		t.Fatalf("os três conflitos (aditivo, tabela, origem do dado) precisam estar registrados: %+v", r.Conflicts)
	}

	// Duas cláusulas da mesma fonte: não há hierarquia que decida — vai para revisão, sem valor inventado.
	other := percent("2.20", true)
	r = Evaluate(fact("3.00", s("100.00")), []Lookup{{ClauseType: "fee_rate", Outcome: OutcomeAmbiguous, Candidates: []Clause{contract, other}}}, ruleset())
	if r.Classification != ClassSpecialistReview || r.Expected != nil {
		t.Fatalf("ambiguidade na mesma fonte: %s %v", r.Classification, r.Expected)
	}

	// Só a origem do dado informa o esperado: fonte de nível 4.
	f = fact("3.00", s("100.00"))
	f.Declared = &Declared{Source: "provider_doc", Rate: dp("2.5")}
	r = Evaluate(f, []Lookup{{ClauseType: "fee_rate", Outcome: OutcomeNoContract}}, ruleset())
	if r.ExpectedSource != SourceProviderDoc || !r.Expected.Equal(d("2.5")) || r.Classification != ClassDivergence {
		t.Fatalf("fonte %s esperado %v classe %s", r.ExpectedSource, r.Expected, r.Classification)
	}
}

func TestPercentClauseWithoutBaseAndForeignCurrency(t *testing.T) {
	r := Evaluate(fact("3.00", nil), found(percent("2.49", true)), ruleset())
	if r.Classification != ClassSpecialistReview || r.Expected != nil {
		t.Fatalf("percentual sem valor-base não é calculado: %s %v", r.Classification, r.Expected)
	}
	fixed := percent("0", true)
	fixed.Unit, fixed.Rate, fixed.Amount, fixed.Currency = "currency", nil, dp("1.50"), "USD"
	r = Evaluate(fact("3.00", s("100.00")), found(fixed), ruleset())
	if r.Classification != ClassSpecialistReview || r.Expected != nil {
		t.Fatalf("cláusula em outra moeda não é comparada: %s %v", r.Classification, r.Expected)
	}
}

// Determinismo: o mesmo fato com as mesmas fontes produz o mesmo hash; mudar a cláusula muda o hash.
func TestResultHashIsDeterministic(t *testing.T) {
	c := percent("2.49", true)
	a := Evaluate(fact("3.00", s("100.00")), found(c), ruleset())
	b := Evaluate(fact("3.00", s("100.00")), found(c), ruleset())
	if a.Hash != b.Hash || a.Hash == "" {
		t.Fatalf("hash instável: %s %s", a.Hash, b.Hash)
	}
	c.Version = 2
	if Evaluate(fact("3.00", s("100.00")), found(c), ruleset()).Hash == a.Hash {
		t.Fatal("nova versão da cláusula precisa mudar o hash")
	}
}

func TestNineClassifications(t *testing.T) {
	if len(Classifications) != 9 {
		t.Fatalf("são nove classificações, há %d", len(Classifications))
	}
}
