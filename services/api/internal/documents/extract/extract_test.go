package extract

import (
	"strings"
	"testing"
	"unicode/utf8"
)

const contrato = `CLÁUSULA 5ª – DAS TAXAS. A CONTRATANTE pagará a taxa de 2,49% sobre o valor bruto de cada transação no crédito à vista. Para o débito, a taxa será de 1,19%.

5.2 A tarifa fixa por transação aprovada é de R$ 0,39. A mensalidade é de R$ 1.234,56 e o repasse ocorre em D+30.

CLÁUSULA 8ª – DO ATRASO. O atraso sujeita a parte a multa de 2% (dois por cento) sobre o débito e juros de mora de 1% ao mês, calculados pro rata die.

CLÁUSULA 9ª – DO REAJUSTE. Os valores serão reajustados anualmente pela variação do IPCA.

CLÁUSULA 10 – DA RESCISÃO. Qualquer das partes poderá rescindir o contrato mediante aviso prévio de 30 (trinta) dias. O cancelamento antecipado obriga ao pagamento de multa de R$ 5.000,00.

Este contrato vigora a partir de 1º de março de 2026 até 28/02/2027, por 12 meses, e os pagamentos vencem em 5 dias úteis.`

func byMatched(t *testing.T, found []Finding, matched string) Finding {
	t.Helper()
	for _, f := range found {
		if f.Matched == matched {
			return f
		}
	}
	t.Fatalf("termo %q não foi extraído; obtidos: %v", matched, matchedOf(found))
	return Finding{}
}

func matchedOf(found []Finding) []string {
	out := make([]string, len(found))
	for i, f := range found {
		out[i] = f.Kind + ":" + f.Matched
	}
	return out
}

func TestPageExtractsTypedValuesWithLiteralExcerpt(t *testing.T) {
	found := Page(contrato)
	runes := []rune(contrato)

	// Toda sugestão aponta o trecho literal: os deslocamentos recortam exatamente o termo e a frase.
	for _, f := range found {
		if got := string(runes[f.Start:f.End]); got != f.Matched {
			t.Errorf("deslocamento do termo não confere: %q ≠ %q", got, f.Matched)
		}
		if got := string(runes[f.ExcerptStart:f.ExcerptEnd]); got != f.Excerpt {
			t.Errorf("deslocamento do trecho não confere: %q ≠ %q", got, f.Excerpt)
		}
		if !strings.Contains(contrato, f.Excerpt) || !strings.Contains(f.Excerpt, f.Matched) {
			t.Errorf("trecho %q não é literal ou não contém o termo %q", f.Excerpt, f.Matched)
		}
		if f.ExcerptStart > f.Start || f.ExcerptEnd < f.End {
			t.Errorf("termo %q fora do próprio trecho", f.Matched)
		}
		if utf8.RuneCountInString(f.Excerpt) > maxExcerptRunes+utf8.RuneCountInString(f.Matched)+2 {
			t.Errorf("trecho longo demais: %d caracteres", utf8.RuneCountInString(f.Excerpt))
		}
	}

	fee := byMatched(t, found, "2,49%")
	if fee.Kind != KindPercentage || fee.Unit != UnitPercent || fee.Rate.String() != "2.49" {
		t.Errorf("taxa: %+v", fee)
	}
	if !strings.HasPrefix(fee.Excerpt, "A CONTRATANTE pagará") || !strings.HasSuffix(fee.Excerpt, "crédito à vista.") {
		t.Errorf("trecho da taxa não é a frase: %q", fee.Excerpt)
	}
	if byMatched(t, found, "1,19%").Rate.String() != "1.19" {
		t.Error("taxa de débito")
	}

	fixed := byMatched(t, found, "R$ 0,39")
	if fixed.Kind != KindMonetaryValue || fixed.Amount.String() != "0.39" || fixed.Currency != "BRL" {
		t.Errorf("tarifa fixa: %+v", fixed)
	}
	if got := byMatched(t, found, "R$ 1.234,56").Amount.String(); got != "1234.56" {
		t.Errorf("milhar e centavos: %s", got)
	}
	settlement := byMatched(t, found, "D+30")
	if settlement.Kind != KindDeadline || settlement.Unit != UnitDays || *settlement.Quantity != 30 {
		t.Errorf("prazo de repasse: %+v", settlement)
	}
}

func TestPageClassifiesByContext(t *testing.T) {
	found := Page(contrato)

	var penalty, interest *Finding
	for i := range found {
		f := &found[i]
		if f.Rate != nil && f.Rate.String() == "2" {
			penalty = f
		}
		if f.Rate != nil && f.Rate.String() == "1" {
			interest = f
		}
	}
	if penalty == nil || penalty.Kind != KindPenalty || penalty.Unit != UnitPercent {
		t.Fatalf("multa de 2%% não reconhecida como multa: %+v", penalty)
	}
	if interest == nil || interest.Kind != KindInterest || interest.Unit != UnitPercentPerMonth {
		t.Fatalf("juros de 1%% ao mês não reconhecidos: %+v", interest)
	}
	if !strings.HasSuffix(interest.Matched, "ao mês") {
		t.Errorf("a periodicidade faz parte do termo: %q", interest.Matched)
	}
	if !penalty.Confidence.GreaterThan(confGeneric) {
		t.Errorf("contexto específico deve ter confiança maior que a genérica")
	}

	fine := byMatched(t, found, "R$ 5.000,00")
	if fine.Kind != KindPenalty || fine.Amount.String() != "5000" {
		t.Errorf("multa em reais: %+v", fine)
	}

	notice := byMatched(t, found, "30 (trinta) dias")
	if notice.Kind != KindTermination || notice.Unit != UnitDays || *notice.Quantity != 30 {
		t.Errorf("aviso prévio: %+v", notice)
	}
	business := byMatched(t, found, "5 dias úteis")
	if business.Unit != UnitBusinessDays || *business.Quantity != 5 {
		t.Errorf("dias úteis: %+v", business)
	}
	term := byMatched(t, found, "12 meses")
	if term.Unit != UnitMonths || *term.Quantity != 12 {
		t.Errorf("meses: %+v", term)
	}

	start := byMatched(t, found, "1º de março de 2026")
	if start.Kind != KindDate || start.Date.Format("2006-01-02") != "2026-03-01" {
		t.Errorf("data por extenso: %+v", start)
	}
	if got := byMatched(t, found, "28/02/2027").Date.Format("2006-01-02"); got != "2027-02-28" {
		t.Errorf("data numérica: %s", got)
	}

	// Condição sem número: o reajuste pelo IPCA vira sugestão textual, com a frase inteira.
	var adjustment *Finding
	for i := range found {
		if found[i].Kind == KindAdjustment && found[i].Unit == UnitText {
			adjustment = &found[i]
		}
	}
	if adjustment == nil || !strings.Contains(adjustment.Excerpt, "IPCA") {
		t.Fatalf("condição de reajuste não sugerida: %v", matchedOf(found))
	}
	if !adjustment.Confidence.Equal(confText) {
		t.Errorf("condição textual tem a menor confiança: %s", adjustment.Confidence)
	}
}

func TestPageIsDeterministic(t *testing.T) {
	first := matchedOf(Page(contrato))
	for i := 0; i < 5; i++ {
		if got := matchedOf(Page(contrato)); strings.Join(got, "|") != strings.Join(first, "|") {
			t.Fatalf("execução %d diferente da primeira", i)
		}
	}
}

func TestPageIsHonestAboutWhatItDoesNotRecognize(t *testing.T) {
	cases := map[string]string{
		"vazio":                  "   \n  ",
		"sem valores":            "As partes elegem o foro da comarca de São Paulo.",
		"percentual por extenso": "A taxa será de dois por cento sobre o faturamento.",
		"percentual ambíguo":     "Índice acumulado de 1.000% no período.",
		"data impossível":        "Assinado em 31/02/2026.",
		"documento e telefone":   "CNPJ 12.345.678/0001-90, telefone (11) 3333-4444.",
	}
	for name, text := range cases {
		if found := Page(text); len(found) != 0 {
			t.Errorf("%s: não deveria sugerir nada, sugeriu %v", name, matchedOf(found))
		}
	}
}

func TestPagePercentFormats(t *testing.T) {
	cases := map[string]string{
		"taxa de 2,49%":                  "2.49",
		"taxa de 2.49%":                  "2.49",
		"taxa de 0,38 %":                 "0.38",
		"taxa de 12%":                    "12",
		"taxa de 3 por cento":            "3",
		"taxa de 0,00000001%":            "0.00000001",
		"taxa de 100,00%":                "100",
		"taxa de 1,5% (um e meio)":       "1.5",
		"desconto de 10 (dez) por cento": "10",
	}
	for text, want := range cases {
		found := Page(text)
		if len(found) != 1 || found[0].Rate == nil {
			t.Errorf("%q: esperava um percentual, obteve %v", text, matchedOf(found))
			continue
		}
		if got := found[0].Rate.String(); got != want {
			t.Errorf("%q: %s ≠ %s", text, got, want)
		}
	}
}

func TestPageMoneyFormats(t *testing.T) {
	cases := map[string][2]string{
		"valor de R$ 1.234.567,89":       {"1234567.89", "BRL"},
		"valor de R$1500":                {"1500", "BRL"},
		"valor de R$ 0,01":               {"0.01", "BRL"},
		"valor de 250,00 reais":          {"250", "BRL"},
		"valor de US$ 99,90":             {"99.9", "USD"},
		"valor de R$ 999.999.999.999,99": {"999999999999.99", "BRL"},
	}
	for text, want := range cases {
		found := Page(text)
		if len(found) != 1 || found[0].Amount == nil {
			t.Errorf("%q: esperava um valor, obteve %v", text, matchedOf(found))
			continue
		}
		if found[0].Amount.String() != want[0] || found[0].Currency != want[1] {
			t.Errorf("%q: %s %s", text, found[0].Amount, found[0].Currency)
		}
	}
}

func TestSentenceDoesNotSplitNumbersOrAbbreviations(t *testing.T) {
	text := "Nos termos do art. 5º da Lei 1.234, a multa é de 10% a.m. sobre o saldo. Outra frase."
	found := Page(text)
	if len(found) != 1 {
		t.Fatalf("esperava só a multa: %v", matchedOf(found))
	}
	if want := "Nos termos do art. 5º da Lei 1.234, a multa é de 10% a.m. sobre o saldo."; found[0].Excerpt != want {
		t.Errorf("trecho: %q", found[0].Excerpt)
	}
	if found[0].Unit != UnitPercentPerMonth || found[0].Kind != KindPenalty {
		t.Errorf("multa mensal: %+v", found[0])
	}
}
