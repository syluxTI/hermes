// Package engine é o núcleo determinístico da auditoria por evidências: dado um fato cobrado e as
// fontes localizadas para o valor esperado, devolve o achado com os doze campos da Seção 10.
//
// O pacote não toca banco nem relógio: a mesma entrada, com a mesma versão, produz o mesmo resultado
// (BR-015). Todo cálculo é decimal exato, sem arredondamento (BR-001, BR-003).
package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	// Version identifica o código do motor; RulesetVersion, o conjunto de regras que ele aplica.
	Version        = "1.0.0"
	RulesetVersion = "2026.12.1"
)

// As nove classificações da Seção 10. O motor só produz as quatro primeiras: uma diferença apurada
// nasce como divergência identificada, e evoluir dali é decisão humana fundamentada (BR-042).
const (
	ClassRegular            = "regular"
	ClassDivergence         = "divergence_identified"
	ClassNoBasis            = "no_documentary_basis_found"
	ClassSpecialistReview   = "requires_specialist_review"
	ClassPossiblyUndue      = "possibly_undue"
	ClassDuplicated         = "duplicated"
	ClassAboveContract      = "above_contracted_rate"
	ClassTaxInconsistency   = "possible_tax_inconsistency"
	ClassIrregularConfirmed = "irregular_confirmed"
)

// Classifications lista as nove, na ordem de exibição.
var Classifications = []string{ClassRegular, ClassDivergence, ClassPossiblyUndue, ClassDuplicated,
	ClassAboveContract, ClassNoBasis, ClassTaxInconsistency, ClassSpecialistReview, ClassIrregularConfirmed}

// Fontes do valor esperado, na ordem da hierarquia de BR §4.1 (1 = maior).
const (
	SourceContractClause = "contract_clause"
	SourceAmendment      = "contract_amendment"
	SourceFeeTable       = "fee_table"
	SourceProviderDoc    = "provider_doc"
	SourceLegalRule      = "legal_rule"
	SourceNone           = "none"
)

// SourceRank devolve a posição da fonte na hierarquia; 0 para fonte desconhecida ou ausente.
func SourceRank(source string) int {
	switch source {
	case SourceContractClause:
		return 1
	case SourceAmendment:
		return 2
	case SourceFeeTable:
		return 3
	case SourceProviderDoc:
		return 4
	case SourceLegalRule:
		return 5
	}
	return 0
}

// Resultados da busca de cláusula, espelhando contracts.Outcome*.
const (
	OutcomeFound              = "found"
	OutcomeNoContract         = "no_contract"
	OutcomeContractNotInForce = "contract_not_in_force"
	OutcomeNoClause           = "no_clause"
	OutcomeAmbiguous          = "ambiguous"
	OutcomeNoCounterparty     = "no_counterparty"
)

const (
	FactPaymentFee     = "payment_fee"
	FactFeeTransaction = "fee_transaction"
)

// Ruleset é o conjunto de regras congelado em cada auditoria (BR-047).
type Ruleset struct {
	Version string `json:"version"`
	// AmountTolerance é a diferença absoluta, na moeda da cobrança, até a qual cobrado e esperado
	// são considerados iguais.
	AmountTolerance decimal.Decimal `json:"amount_tolerance"`
	Timezone        string          `json:"timezone"`
	// ClauseTypes diz, por tipo de taxa, quais tipos de cláusula compõem o valor esperado.
	ClauseTypes map[string][]string `json:"clause_types"`
}

// DefaultClauseTypes: taxas percentuais podem ter parcela fixa por transação (ex.: 2,99% + R$ 0,49).
func DefaultClauseTypes() map[string][]string {
	return map[string][]string{
		"mdr":          {"fee_rate", "fixed_fee"},
		"gateway":      {"fee_rate", "fixed_fee"},
		"processing":   {"fee_rate", "fixed_fee"},
		"installment":  {"fee_rate", "fixed_fee"},
		"other":        {"fee_rate", "fixed_fee"},
		"anticipation": {"anticipation_rate"},
		"bank_tariff":  {"fixed_fee"},
		"interest":     {"interest"},
		"penalty":      {"penalty"},
	}
}

// RuleKey identifica a regra aplicada a um tipo de taxa.
func RuleKey(feeType string) string { return "fee_charged_vs_expected." + feeType }

// Declared é o valor esperado que a própria origem do dado informou junto com a taxa.
type Declared struct {
	Source string
	Amount *decimal.Decimal
	Rate   *decimal.Decimal
}

// Fact é o fato auditado: uma taxa cobrada.
type Fact struct {
	Kind        string
	Key         string
	FeeType     string
	Charged     decimal.Decimal
	ChargedRate *decimal.Decimal
	// Base é o valor sobre o qual um percentual incide (bruto da transação); nulo quando não se conhece.
	Base     *decimal.Decimal
	Currency string
	Date     string
	Declared *Declared
}

// Clause é a versão de cláusula localizada, com o que o motor precisa para calcular e explicar.
type Clause struct {
	ID            uuid.UUID        `json:"id"`
	ContractID    uuid.UUID        `json:"contract_id"`
	ContractTitle string           `json:"contract_title"`
	ClauseType    string           `json:"clause_type"`
	Label         string           `json:"label"`
	Version       int              `json:"version"`
	Unit          string           `json:"unit"`
	Rate          *decimal.Decimal `json:"rate"`
	Amount        *decimal.Decimal `json:"amount"`
	Currency      string           `json:"currency"`
	ValidFrom     string           `json:"valid_from"`
	ValidTo       *string          `json:"valid_to"`
	Validated     bool             `json:"validated"`
	// Source é contract_clause, contract_amendment ou fee_table.
	Source           string           `json:"source"`
	AmendmentNumber  *int             `json:"amendment_number"`
	DocumentID       *uuid.UUID       `json:"document_id"`
	DocumentTitle    *string          `json:"document_title"`
	PageNumber       *int             `json:"page_number"`
	TextExcerpt      *string          `json:"text_excerpt"`
	ExtractionMethod string           `json:"extraction_method"`
	Confidence       *decimal.Decimal `json:"confidence"`
}

// Lookup é o resultado da busca de um tipo de cláusula para o fato.
type Lookup struct {
	ClauseType string
	Outcome    string
	Reason     string
	Clause     *Clause
	Candidates []Clause
	// ContractEnded é verdadeiro quando há contrato com a contraparte mas ele terminou antes da data do fato.
	ContractEnded bool
	ContractID    *uuid.UUID
	ContractTitle string
}

// Step é um passo do cálculo explicado.
type Step struct {
	Key     string  `json:"key"`
	Label   string  `json:"label"`
	Formula string  `json:"formula,omitempty"`
	Value   *string `json:"value"`
	Unit    string  `json:"unit,omitempty"`
	Note    string  `json:"note,omitempty"`
}

// Conflict registra uma divergência entre fontes do valor esperado: prevalece a de maior hierarquia,
// e o conflito fica no achado (BR §4.1).
type Conflict struct {
	PrevailingSource string  `json:"prevailing_source"`
	OverriddenSource string  `json:"overridden_source"`
	PrevailingValue  *string `json:"prevailing_value"`
	OverriddenValue  *string `json:"overridden_value"`
	Description      string  `json:"description"`
}

// Result é o achado calculado.
type Result struct {
	Classification          string
	Expected                *decimal.Decimal
	ExpectedRate            *decimal.Decimal
	Difference              *decimal.Decimal
	Impact                  *decimal.Decimal
	ExpectedSource          string
	SourceValidated         bool
	SourceConflict          bool
	Conflicts               []Conflict
	Confidence              decimal.Decimal
	Rationale               string
	Limitations             string
	RequiresValidation      bool
	NeedsReview             bool
	Steps                   []Step
	Clauses                 []Clause
	ClauseOutcome           string
	ChargedAfterContractEnd bool
	ContractID              *uuid.UUID
	Hash                    string
}

func text(d decimal.Decimal) *string {
	s := d.String()
	return &s
}

func money(d decimal.Decimal, currency string) string {
	return currency + " " + d.StringFixed(2)
}

// pickByHierarchy resolve uma ambiguidade entre cláusulas pela hierarquia de fontes: vence a única
// candidata da fonte de maior hierarquia. Empate na fonte mais alta continua ambíguo.
func pickByHierarchy(candidates []Clause) (*Clause, []Clause) {
	if len(candidates) == 0 {
		return nil, nil
	}
	sorted := append([]Clause{}, candidates...)
	sort.SliceStable(sorted, func(i, j int) bool {
		ri, rj := SourceRank(sorted[i].Source), SourceRank(sorted[j].Source)
		if ri != rj {
			return ri < rj
		}
		return sorted[i].ID.String() < sorted[j].ID.String()
	})
	if len(sorted) > 1 && SourceRank(sorted[0].Source) == SourceRank(sorted[1].Source) {
		return nil, sorted
	}
	return &sorted[0], sorted[1:]
}

// clauseValue calcula o que a cláusula determina para o fato. ok falso = não calculável, com o motivo;
// skip verdadeiro = a cláusula não se aplica por transação e é ignorada sem impedir o cálculo.
func clauseValue(c Clause, f Fact) (value decimal.Decimal, formula string, ok, skip bool, why string) {
	switch c.Unit {
	case "percent":
		if c.Rate == nil {
			return value, "", false, false, "a cláusula não informa o percentual"
		}
		if f.Base == nil {
			return value, "", false, false, "o valor-base da transação não é conhecido, e a cláusula é percentual"
		}
		value = f.Base.Mul(*c.Rate).Shift(-2)
		return value, fmt.Sprintf("%s × %s%% ÷ 100", f.Base.String(), c.Rate.String()), true, false, ""
	case "currency":
		if c.Amount == nil {
			return value, "", false, false, "a cláusula não informa o valor"
		}
		if c.Currency != "" && c.Currency != f.Currency {
			return value, "", false, false,
				"a cláusula está em " + c.Currency + " e a cobrança em " + f.Currency + ": moedas não são comparadas sem conversão registrada"
		}
		return *c.Amount, "valor fixo por cobrança", true, false, ""
	case "currency_per_month":
		return value, "", false, true, "valor mensal, não aplicável a uma cobrança isolada"
	}
	return value, "", false, false,
		"a unidade da cláusula (" + c.Unit + ") depende de prazo ou de interpretação e não é calculada automaticamente"
}

// Evaluate aplica a hierarquia de fontes ao fato e devolve o achado.
//
// Ordem: (1–3) cláusulas contratuais localizadas por vigência — contrato, aditivo, tabela de taxas —,
// (4) valor esperado informado pela origem do dado. Norma legal (5) não é aplicada automaticamente:
// entra como evidência anexada por humano. Sem fonte, o achado é "sem base documental" (BR-041).
func Evaluate(f Fact, lookups []Lookup, rs Ruleset) Result {
	r := Result{ExpectedSource: SourceNone, Confidence: decimal.NewFromInt(1), RequiresValidation: true, NeedsReview: true}
	r.Steps = append(r.Steps, Step{Key: "charged", Label: "Valor cobrado", Value: text(f.Charged), Unit: f.Currency})
	if f.Base != nil {
		r.Steps = append(r.Steps, Step{Key: "base", Label: "Valor-base (bruto da transação)", Value: text(*f.Base), Unit: f.Currency})
	} else {
		r.Steps = append(r.Steps, Step{Key: "base", Label: "Valor-base", Value: nil,
			Note: "Desconhecido: a cobrança não está ligada a um valor-base na mesma moeda."})
	}

	limitations := []string{"Normas legais não são aplicadas automaticamente pelo motor: quando couber, anexe a norma como evidência."}
	var reasons, blockers []string
	var used []Clause
	expected := decimal.Zero
	outcomes := make([]string, 0, len(lookups))

	for _, l := range lookups {
		outcomes = append(outcomes, l.ClauseType+":"+l.Outcome)
		if l.ContractEnded {
			r.ChargedAfterContractEnd = true
		}
		if l.ContractID != nil && r.ContractID == nil {
			id := *l.ContractID
			r.ContractID = &id
		}
		clause := l.Clause
		if l.Outcome == OutcomeAmbiguous {
			chosen, rest := pickByHierarchy(l.Candidates)
			if chosen == nil {
				blockers = append(blockers, fmt.Sprintf("Há %d cláusulas de %s igualmente aplicáveis na data, da mesma fonte: a escolha exige revisão humana.",
					len(l.Candidates), l.ClauseType))
				continue
			}
			clause = chosen
			for _, other := range rest {
				r.SourceConflict = true
				r.Conflicts = append(r.Conflicts, Conflict{
					PrevailingSource: chosen.Source, OverriddenSource: other.Source,
					Description: fmt.Sprintf("A cláusula \"%s\" (v%d) prevaleceu sobre \"%s\" (v%d) pela hierarquia de fontes.",
						chosen.Label, chosen.Version, other.Label, other.Version),
				})
			}
		}
		if clause == nil {
			if l.Reason != "" {
				reasons = append(reasons, l.Reason)
			}
			continue
		}
		value, formula, ok, skip, why := clauseValue(*clause, f)
		if skip {
			r.Steps = append(r.Steps, Step{Key: "clause_skipped", Label: fmt.Sprintf("Cláusula \"%s\" (v%d)", clause.Label, clause.Version),
				Value: nil, Note: "Ignorada: " + why + "."})
			continue
		}
		if !ok {
			blockers = append(blockers, fmt.Sprintf("Cláusula \"%s\" (v%d): %s.", clause.Label, clause.Version, why))
			used = append(used, *clause)
			continue
		}
		vigencia := "vigente desde " + clause.ValidFrom
		if clause.ValidTo != nil {
			vigencia = "vigente de " + clause.ValidFrom + " a " + *clause.ValidTo
		}
		r.Steps = append(r.Steps, Step{
			Key: "clause", Label: fmt.Sprintf("Cláusula \"%s\" (v%d, %s) — %s", clause.Label, clause.Version, vigencia, clause.ContractTitle),
			Formula: formula, Value: text(value), Unit: f.Currency,
		})
		expected = expected.Add(value)
		used = append(used, *clause)
	}
	r.Clauses = used
	r.ClauseOutcome = strings.Join(outcomes, ",")

	computed := 0
	for _, s := range r.Steps {
		if s.Key == "clause" {
			computed++
		}
	}

	var declared *decimal.Decimal
	if f.Declared != nil {
		switch {
		case f.Declared.Amount != nil:
			v := *f.Declared.Amount
			declared = &v
		case f.Declared.Rate != nil && f.Base != nil:
			v := f.Base.Mul(*f.Declared.Rate).Shift(-2)
			declared = &v
		}
	}

	switch {
	case len(blockers) > 0:
		// Há fonte, mas ela não permite conclusão automática: nunca se preenche com suposição.
		r.Classification = ClassSpecialistReview
		r.Confidence = decimal.NewFromInt(0)
		r.Rationale = "Foi localizada base contratual para esta cobrança, mas o valor esperado não pôde ser calculado automaticamente. " +
			strings.Join(blockers, " ")
		limitations = append(limitations, "O valor esperado não foi calculado; a comparação depende de análise especializada.")
		if len(used) > 0 {
			r.ContractID = &used[0].ContractID
		}
	case computed > 0:
		primary := used[0]
		r.ExpectedSource = primary.Source
		r.SourceValidated = true
		for _, c := range used {
			if !c.Validated {
				r.SourceValidated = false
			}
		}
		r.ContractID = &primary.ContractID
		exp := expected
		diff := f.Charged.Sub(exp)
		r.Expected, r.Difference = &exp, &diff
		if f.Base != nil && f.Base.IsPositive() {
			rate := exp.Shift(2).DivRound(*f.Base, 8)
			r.ExpectedRate = &rate
		}
		r.Steps = append(r.Steps,
			Step{Key: "expected", Label: "Valor esperado", Value: text(exp), Unit: f.Currency},
			Step{Key: "difference", Label: "Diferença (cobrado − esperado)", Formula: f.Charged.String() + " − " + exp.String(),
				Value: text(diff), Unit: f.Currency})
		if declared != nil && declared.Sub(exp).Abs().GreaterThan(rs.AmountTolerance) {
			r.SourceConflict = true
			r.Conflicts = append(r.Conflicts, Conflict{
				PrevailingSource: primary.Source, OverriddenSource: declaredSource(f.Declared.Source),
				PrevailingValue: text(exp), OverriddenValue: text(*declared),
				Description: "O valor esperado informado pela origem do dado difere do calculado pela cláusula contratual; " +
					"prevaleceu a fonte de maior hierarquia.",
			})
		}
		r.classifyDifference(f, rs, diff, exp)
		if !r.SourceValidated {
			// BR-046: cláusula sem validação humana é indício, não fundamento.
			r.Classification = ClassSpecialistReview
			r.Impact = nil
			r.NeedsReview, r.RequiresValidation = true, true
			r.Confidence = decimal.RequireFromString("0.5")
			for _, c := range used {
				if !c.Validated && c.Confidence != nil && c.Confidence.LessThan(r.Confidence) {
					r.Confidence = *c.Confidence
				}
			}
			r.Rationale = "A cláusula vigente na data ainda não tem validação humana: o valor esperado abaixo é um indício e não fundamenta classificação definitiva. " + r.Rationale
			limitations = append(limitations, "Valor esperado calculado a partir de cláusula não validada por humano; valide a cláusula e reexecute a auditoria.")
		}
	case declared != nil:
		r.ExpectedSource = declaredSource(f.Declared.Source)
		exp := *declared
		diff := f.Charged.Sub(exp)
		r.Expected, r.Difference = &exp, &diff
		if f.Declared.Rate != nil {
			rate := *f.Declared.Rate
			r.ExpectedRate = &rate
		}
		r.Steps = append(r.Steps,
			Step{Key: "declared", Label: "Valor esperado informado pela origem do dado (" + r.ExpectedSource + ")", Value: text(exp), Unit: f.Currency},
			Step{Key: "difference", Label: "Diferença (cobrado − esperado)", Formula: f.Charged.String() + " − " + exp.String(),
				Value: text(diff), Unit: f.Currency})
		r.classifyDifference(f, rs, diff, exp)
		r.NeedsReview, r.RequiresValidation = r.Classification != ClassRegular, true
		r.Confidence = decimal.RequireFromString("0.8")
		if r.ExpectedSource != SourceProviderDoc {
			r.Confidence = decimal.RequireFromString("0.6")
		}
		r.Rationale += " O valor esperado veio da própria origem do dado; nenhuma cláusula correspondente foi localizada na biblioteca de contratos."
		limitations = append(limitations, "Valor esperado informado pela origem do dado, sem documento localizado na biblioteca para conferência.")
	default:
		r.Classification = ClassNoBasis
		r.Steps = append(r.Steps, Step{Key: "expected", Label: "Valor esperado", Value: nil,
			Note: "Desconhecido: nenhuma fonte documental foi localizada."})
		why := "Nenhuma cláusula contratual, tabela de taxas ou documentação do provedor foi localizada para esta cobrança na data do fato."
		if len(reasons) > 0 {
			why += " " + strings.Join(dedupe(reasons), " ")
		}
		r.Rationale = why + " Ausência de base documental não indica cobrança indevida: indica que a base precisa ser localizada."
		limitations = append(limitations, "Sem valor esperado não há diferença nem impacto apurados.")
	}
	if r.ChargedAfterContractEnd {
		r.Rationale += " A cobrança ocorreu depois do término do contrato com a contraparte."
	}
	if r.SourceConflict {
		r.RequiresValidation = true
		r.Rationale += " Há conflito entre fontes do valor esperado, registrado neste achado."
	}
	r.Limitations = strings.Join(limitations, " ")
	r.Hash = r.hash(f)
	return r
}

func declaredSource(source string) string {
	switch source {
	case "contract":
		return SourceContractClause
	case "fee_table":
		return SourceFeeTable
	}
	return SourceProviderDoc
}

func dedupe(items []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, item := range items {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}

// classifyDifference decide entre regular e divergência identificada. Diferença não é irregularidade
// (BR-042): o motor apenas constata.
func (r *Result) classifyDifference(f Fact, rs Ruleset, diff, expected decimal.Decimal) {
	switch {
	case diff.Abs().LessThanOrEqual(rs.AmountTolerance):
		zero := decimal.Zero
		r.Classification, r.Impact = ClassRegular, &zero
		r.NeedsReview, r.RequiresValidation = false, false
		r.Rationale = fmt.Sprintf("O valor cobrado (%s) coincide com o esperado (%s), dentro da tolerância de %s.",
			money(f.Charged, f.Currency), money(expected, f.Currency), money(rs.AmountTolerance, f.Currency))
	case diff.IsPositive():
		impact := diff
		r.Classification, r.Impact = ClassDivergence, &impact
		r.Rationale = fmt.Sprintf("O valor cobrado (%s) é maior que o esperado (%s) em %s. É uma divergência identificada, não uma irregularidade: a conclusão depende de revisão humana fundamentada.",
			money(f.Charged, f.Currency), money(expected, f.Currency), money(diff, f.Currency))
	default:
		zero := decimal.Zero
		r.Classification, r.Impact = ClassDivergence, &zero
		r.Rationale = fmt.Sprintf("O valor cobrado (%s) é menor que o esperado (%s) em %s. A divergência é favorável e não gera impacto financeiro a recuperar.",
			money(f.Charged, f.Currency), money(expected, f.Currency), money(diff.Neg(), f.Currency))
	}
}

// hash resume o resultado: se nada do que determina o achado mudou, o hash é o mesmo.
func (r *Result) hash(f Fact) string {
	opt := func(d *decimal.Decimal) string {
		if d == nil {
			return "null"
		}
		return d.String()
	}
	parts := []string{f.Key, f.Charged.String(), opt(f.Base), f.Currency, f.Date, r.Classification,
		opt(r.Expected), opt(r.Difference), opt(r.Impact), r.ExpectedSource,
		fmt.Sprint(r.SourceValidated), fmt.Sprint(r.SourceConflict), fmt.Sprint(r.ChargedAfterContractEnd), r.ClauseOutcome}
	for _, c := range r.Clauses {
		parts = append(parts, c.ID.String(), fmt.Sprint(c.Version), fmt.Sprint(c.Validated))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:])
}
