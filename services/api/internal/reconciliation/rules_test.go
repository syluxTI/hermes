package reconciliation

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/reconciliation/engine"
)

// BR-020: identificador externo coincidente, mesmo valor e mesma moeda → correspondência exata, confiança 1,0.
func TestBR020ExactMatch(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)

	// Identificador em campo próprio (número do documento), com data fora da janela de fato: BR-020 não fala em data.
	tx1 := e.seedTx(f, txSeed{ExternalID: "PED-2026-0001", Gross: "150.00", OccurredAt: day(10), Description: "Pedido 1"})
	mov1 := e.seedMov(f, movSeed{Amount: "150.00", OccurredAt: day(12), Document: str("PED-2026-0001"), Description: "TED RECEBIDA"})
	// Identificador dentro do histórico do banco.
	tx2 := e.seedTx(f, txSeed{ExternalID: "NSU778899", Gross: "89.90", OccurredAt: day(11), Description: "Venda cartão"})
	mov2 := e.seedMov(f, movSeed{Amount: "89.90", OccurredAt: day(11), Description: "PIX RECEBIDO NSU778899 LOJA"})
	// BR-002: mesmo identificador e mesmo número, moedas diferentes — nunca se correspondem.
	tx3 := e.seedTx(f, txSeed{ExternalID: "PED-USD-0001", Gross: "80.00", Currency: "USD", OccurredAt: day(15)})
	mov3 := e.seedMov(f, movSeed{Amount: "80.00", Currency: "BRL", OccurredAt: day(15), Document: str("PED-USD-0001")})

	run := e.run(f)
	if run.Counts.AutoReconciled != 2 || run.Counts.Unmatched != 2 {
		t.Fatalf("contagens inesperadas: %+v", run.Counts)
	}
	for _, c := range []struct{ tx, mov uuid.UUID }{{tx1, mov1}, {tx2, mov2}} {
		item := e.itemOf(f, KindTransaction, c.tx)
		expectItem(t, item, engine.StatusAutoReconciled, engine.MatchExact, engine.ReasonExactMatch)
		if deref(item.Confidence) != "1.0000" {
			t.Errorf("confiança %s, esperada 1.0000", deref(item.Confidence))
		}
		if len(item.Movements) != 1 || item.Movements[0].ID != c.mov || item.Cardinality != "1:1" {
			t.Errorf("par inesperado: %+v", item.Movements)
		}
		if deref(item.AmountDifference) != "0.000000" || item.ReviewState != ReviewNone {
			t.Errorf("diferença %s / revisão %s", deref(item.AmountDifference), item.ReviewState)
		}
		if got := criteria(t, item.Criteria)[engine.CriterionTransactionID]; got.Outcome != engine.OutcomeMet {
			t.Errorf("critério do identificador deveria estar atendido: %+v", got)
		}
		if e.txStatus(c.tx) != engine.StatusAutoReconciled {
			t.Errorf("transactions.reconciliation_status = %s", e.txStatus(c.tx))
		}
		if link := e.movLink(c.mov); link == nil || *link != c.tx {
			t.Errorf("financial_movements.transaction_id não aponta para a transação: %v", link)
		}
	}
	usd := e.itemOf(f, KindTransaction, tx3)
	expectItem(t, usd, engine.StatusUnmatched, engine.MatchNone, engine.ReasonMissingMovement)
	brl := e.itemOf(f, KindMovement, mov3)
	expectItem(t, brl, engine.StatusUnmatched, engine.MatchNone, engine.ReasonMissingTransaction)
	if len(usd.Candidates) != 0 || len(brl.Candidates) != 0 || e.movLink(mov3) != nil {
		t.Error("registros de moedas diferentes não podem ser candidatos um do outro")
	}
}

// BR-021: confiança = soma ponderada dos critérios atendidos, normalizada em [0, 1], com a
// contribuição de cada critério gravada junto do resultado.
func TestBR021ApproximateWeightedScore(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	tx := e.seedTx(f, txSeed{Gross: "200.00", Net: str("194.00"), Fee: str("6.00"), OccurredAt: day(10),
		SettledAt: dayPtr(10), Description: "VENDA LOJA CENTRO"})
	mov := e.seedMov(f, movSeed{Amount: "194.00", OccurredAt: day(10), Description: "VENDA LOJA NORTE"})

	e.run(f)
	item := e.itemOf(f, KindTransaction, tx)
	expectItem(t, item, engine.StatusAutoReconciled, engine.MatchApproximate, engine.ReasonApproximateMatch)
	// líquido 0,15 + data do fato 0,15 + liquidação 0,10 + taxa 0,05 + instituição 0,05 + descrição 0,05 × 2/4
	// = 0,525 sobre 0,55 avaliáveis (o bruto não é esperado no banco; identificadores e contraparte ausentes).
	if deref(item.Confidence) != "0.9545" {
		t.Fatalf("confiança %s, esperada 0.9545", deref(item.Confidence))
	}
	got := criteria(t, item.Criteria)
	if len(got) != 13 {
		t.Fatalf("esperava os treze critérios na explicação, vieram %d", len(got))
	}
	want := map[string][2]string{
		engine.CriterionTransactionID:     {engine.OutcomeNotApplicable, "0.000000"},
		engine.CriterionChargeID:          {engine.OutcomeNotApplicable, "0.000000"},
		engine.CriterionExternalReference: {engine.OutcomeNotApplicable, "0.000000"},
		engine.CriterionGrossAmount:       {engine.OutcomeNotApplicable, "0.000000"},
		engine.CriterionNetAmount:         {engine.OutcomeMet, "0.150000"},
		engine.CriterionOccurredDate:      {engine.OutcomeMet, "0.150000"},
		engine.CriterionSettlementDate:    {engine.OutcomeMet, "0.100000"},
		engine.CriterionTaxID:             {engine.OutcomeNotApplicable, "0.000000"},
		engine.CriterionCustomer:          {engine.OutcomeNotApplicable, "0.000000"},
		engine.CriterionInstallment:       {engine.OutcomeNotApplicable, "0.000000"},
		engine.CriterionFee:               {engine.OutcomeMet, "0.050000"},
		engine.CriterionInstitution:       {engine.OutcomeMet, "0.050000"},
		engine.CriterionDescription:       {engine.OutcomePartial, "0.025000"},
	}
	for key, expected := range want {
		if got[key].Outcome != expected[0] || got[key].Contribution != expected[1] {
			t.Errorf("%s: %s/%s, esperado %s/%s", key, got[key].Outcome, got[key].Contribution, expected[0], expected[1])
		}
		if got[key].Note == "" {
			t.Errorf("%s: critério sem explicação", key)
		}
	}
	if strings.Join(item.MatchedCriteria, ",") != "net_amount,occurred_date,settlement_date,fee,institution,description" {
		t.Errorf("critérios atendidos: %v", item.MatchedCriteria)
	}
	if deref(item.AmountBasis) != "net" || deref(item.TransactionAmount) != "194.000000" || deref(item.MovementAmount) != "194.000000" {
		t.Errorf("base %s, esperado %s, movimentado %s", deref(item.AmountBasis), deref(item.TransactionAmount), deref(item.MovementAmount))
	}
	if len(item.Movements) != 1 || item.Movements[0].ID != mov {
		t.Fatalf("movimentação associada inesperada")
	}
}

// BR-022: confiança ≥ 0,90 e candidato único → auto_reconciled.
func TestBR022AutoReconciledWhenUniqueAndConfident(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	tx := e.seedTx(f, txSeed{Gross: "100.00", OccurredAt: day(10), Description: "PIX RECEBIDO CLIENTE ALFA"})
	mov := e.seedMov(f, movSeed{Amount: "100.00", OccurredAt: day(10), Description: "PIX RECEBIDO CLIENTE ALFA"})

	run := e.run(f)
	item := e.itemOf(f, KindTransaction, tx)
	expectItem(t, item, engine.StatusAutoReconciled, engine.MatchApproximate, engine.ReasonApproximateMatch)
	if deref(item.Confidence) != "1.0000" || item.ReviewState != ReviewNone || item.Origin != OriginEngine {
		t.Errorf("confiança %s, revisão %s, origem %s", deref(item.Confidence), item.ReviewState, item.Origin)
	}
	if link := e.movLink(mov); link == nil || *link != tx {
		t.Error("a movimentação deveria apontar para a transação")
	}
	if run.Counts.AutoReconciled != 1 || run.Counts.RequiresReview != 0 || run.Counts.Items != 1 {
		t.Errorf("contagens: %+v", run.Counts)
	}
	// O limiar vem do ruleset congelado na execução, não de um valor fixo no código.
	var ruleset engine.Ruleset
	if err := json.Unmarshal(run.Ruleset, &ruleset); err != nil || ruleset.AutoMatchConfidence.String() != "0.9" {
		t.Errorf("limiar automático congelado: %v (%v)", ruleset.AutoMatchConfidence, err)
	}
}

// BR-023: confiança entre 0,70 e 0,90, ou divergência apenas de data dentro da janela →
// reconciled_with_remarks, com a ressalva descrita.
func TestBR023ReconciledWithRemarks(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	// bruto 0,20 + data 0,15 + instituição 0,05 sobre 0,45 (descrições sem palavra em comum) = 0,8888.
	band := e.seedTx(f, txSeed{Gross: "111.11", OccurredAt: day(10), Description: "VENDA BALCAO"})
	bandMov := e.seedMov(f, movSeed{Amount: "111.11", OccurredAt: day(10), Description: "PIX RECEBIDO"})
	// Tudo confere menos a data: 1 dia de distância em janela de 3 → 0,15 × 3/4. Total 0,4125/0,45 = 0,9166.
	late := e.seedTx(f, txSeed{Gross: "222.22", OccurredAt: day(10), Description: "PIX RECEBIDO CLIENTE BETA"})
	lateMov := e.seedMov(f, movSeed{Amount: "222.22", OccurredAt: day(11), Description: "PIX RECEBIDO CLIENTE BETA"})

	run := e.run(f)
	item := e.itemOf(f, KindTransaction, band)
	expectItem(t, item, engine.StatusReconciledWithRemarks, engine.MatchApproximate, engine.ReasonConfidenceBand)
	if deref(item.Confidence) != "0.8888" || !strings.Contains(deref(item.Remarks), "0,8888") {
		t.Errorf("confiança %s, ressalva %q", deref(item.Confidence), deref(item.Remarks))
	}
	if item.ReviewState != ReviewPending || len(item.Movements) != 1 || item.Movements[0].ID != bandMov {
		t.Errorf("ressalva deveria associar e ficar pendente de aprovação: %s", item.ReviewState)
	}

	item = e.itemOf(f, KindTransaction, late)
	expectItem(t, item, engine.StatusReconciledWithRemarks, engine.MatchApproximate, engine.ReasonDateDivergence)
	if deref(item.Confidence) != "0.9166" || item.DateDifferenceDays == nil || *item.DateDifferenceDays != 1 {
		t.Errorf("confiança %s, diferença de data %v", deref(item.Confidence), item.DateDifferenceDays)
	}
	if !strings.Contains(deref(item.Remarks), "1 dia") || item.Movements[0].ID != lateMov {
		t.Errorf("ressalva de data não descrita: %q", deref(item.Remarks))
	}
	if got := criteria(t, item.Criteria)[engine.CriterionOccurredDate]; got.Outcome != engine.OutcomePartial || got.Contribution != "0.112500" {
		t.Errorf("data do fato deveria decair com a distância: %+v", got)
	}
	if e.txStatus(band) != engine.StatusReconciledWithRemarks || e.txStatus(late) != engine.StatusReconciledWithRemarks {
		t.Error("transactions.reconciliation_status não acompanhou o resultado")
	}
	if run.Counts.ReconciledWithRemarks != 2 || run.Counts.RequiresReview != 2 {
		t.Errorf("contagens: %+v", run.Counts)
	}
}

// BR-024: confiança < 0,70, ou mais de um candidato acima de 0,70 → awaiting_review.
// Registro ambíguo nunca é associado automaticamente.
func TestBR024AmbiguousIsNeverAutoAssociated(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	other := e.secondAccount(f)

	// Uma transação, duas movimentações idênticas: cada par, sozinho, teria confiança 1,0.
	tx := e.seedTx(f, txSeed{Gross: "300.00", OccurredAt: day(10), Description: "PIX RECEBIDO CLIENTE GAMA"})
	movA := e.seedMov(f, movSeed{Amount: "300.00", OccurredAt: day(10), Description: "PIX RECEBIDO CLIENTE GAMA"})
	movB := e.seedMov(f, movSeed{Amount: "300.00", OccurredAt: day(10), Description: "PIX RECEBIDO CLIENTE GAMA"})
	// Candidato único, mas fraco: outra conta, 2 dias depois, descrição sem relação.
	// bruto 0,20 + data 0,15 × 2/4 sobre 0,45 = 0,6111.
	weak := e.seedTx(f, txSeed{Gross: "400.00", OccurredAt: day(10), Description: "VENDA"})
	weakMov := e.seedMov(f, movSeed{Amount: "400.00", OccurredAt: day(12), Description: "TED", AccountID: &other})

	run := e.run(f)
	item := e.itemOf(f, KindTransaction, tx)
	expectItem(t, item, engine.StatusAwaitingReview, engine.MatchNone, engine.ReasonAmbiguous)
	if len(item.Movements) != 0 || item.Confidence != nil || item.ReviewState != ReviewPending {
		t.Fatalf("registro ambíguo foi associado: %+v", item.Movements)
	}
	if len(item.Candidates) != 2 {
		t.Fatalf("esperava os dois candidatos ordenados, vieram %d", len(item.Candidates))
	}
	seen := map[uuid.UUID]bool{}
	for i, c := range item.Candidates {
		if c.Rank != i+1 || c.Confidence != "1.0000" || !c.ValueAgrees || c.Decision != "pending" {
			t.Errorf("candidato %d: %+v", i, c)
		}
		if len(criteria(t, c.Criteria)) != 13 {
			t.Errorf("candidato %d sem a explicação por critério", i)
		}
		seen[c.Record.ID] = true
	}
	if !seen[movA] || !seen[movB] {
		t.Error("os candidatos deveriam ser as duas movimentações")
	}
	for _, mov := range []uuid.UUID{movA, movB} {
		side := e.itemOf(f, KindMovement, mov)
		expectItem(t, side, engine.StatusAwaitingReview, engine.MatchNone, engine.ReasonAmbiguous)
		if len(side.Transactions) != 0 || len(side.Candidates) != 1 || side.Candidates[0].Record.ID != tx {
			t.Errorf("movimentação ambígua: %+v", side.Candidates)
		}
		if e.movLink(mov) != nil {
			t.Error("movimentação ambígua não pode apontar para transação")
		}
	}
	if e.txStatus(tx) != engine.StatusAwaitingReview {
		t.Errorf("estado da transação: %s", e.txStatus(tx))
	}

	item = e.itemOf(f, KindTransaction, weak)
	expectItem(t, item, engine.StatusAwaitingReview, engine.MatchNone, engine.ReasonLowConfidence)
	if len(item.Candidates) != 1 || item.Candidates[0].Confidence != "0.6111" || item.Candidates[0].Record.ID != weakMov {
		t.Errorf("candidato fraco: %+v", item.Candidates)
	}
	if e.movLink(weakMov) != nil {
		t.Error("candidato abaixo do piso não pode ser associado")
	}
	// Nenhum resultado desta execução associa os dois lados.
	for _, it := range e.items(f, run.ID) {
		if len(it.Transactions) > 0 && len(it.Movements) > 0 {
			t.Errorf("resultado %s associou registros ambíguos", it.ID)
		}
	}
	if run.Counts.AwaitingReview != 5 || run.Counts.AutoReconciled != 0 || run.Counts.ReconciledWithRemarks != 0 {
		t.Errorf("contagens: %+v", run.Counts)
	}
}

// BR-025: divergência de valor acima da tolerância com identificador coincidente → divergent.
func TestBR025DivergentWithMatchingIdentifier(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	tx := e.seedTx(f, txSeed{ExternalID: "COB-555000", Gross: "150.00", OccurredAt: day(10), Description: "Mensalidade"})
	mov := e.seedMov(f, movSeed{Amount: "148.00", OccurredAt: day(10), Document: str("COB-555000"), Description: "Mensalidade"})

	run := e.run(f)
	item := e.itemOf(f, KindTransaction, tx)
	expectItem(t, item, engine.StatusDivergent, engine.MatchApproximate, engine.ReasonAmountMismatch)
	if deref(item.AmountDifference) != "-2.000000" || deref(item.TransactionAmount) != "150.000000" || deref(item.MovementAmount) != "148.000000" {
		t.Errorf("diferença %s (esperado %s × movimentado %s)", deref(item.AmountDifference), deref(item.TransactionAmount), deref(item.MovementAmount))
	}
	if len(item.Movements) != 1 || item.Movements[0].ID != mov || item.ReviewState != ReviewPending {
		t.Errorf("a divergência deveria ligar os dois registros e ir à revisão")
	}
	if !strings.Contains(item.Justification, "BR-025") || e.txStatus(tx) != engine.StatusDivergent {
		t.Errorf("justificativa %q / estado %s", item.Justification, e.txStatus(tx))
	}
	if run.Counts.Divergent != 1 || run.Counts.AutoReconciled != 0 {
		t.Errorf("contagens: %+v", run.Counts)
	}
}

// BR-026: sem candidato acima de 0,50 → unmatched. A ausência é resultado de primeira classe dos
// dois lados: transação liquidada sem movimentação e movimentação sem transação.
func TestBR026UnmatchedAndAbsenceDetection(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	other := e.secondAccount(f)

	settled := e.seedTx(f, txSeed{Gross: "510.00", Status: "settled", OccurredAt: day(5), Description: "Venda sem crédito"})
	pending := e.seedTx(f, txSeed{Gross: "520.00", Status: "pending", OccurredAt: day(5), Description: "Venda a receber"})
	alone := e.seedMov(f, movSeed{Amount: "530.00", OccurredAt: day(5), Description: "DEPOSITO NAO IDENTIFICADO"})
	// Mesmo valor, mas 3 dias depois, em outra conta, outro CNPJ e sem palavra em comum:
	// (0,20 + 0,15 × 1/4) / 0,60 = 0,3958 — abaixo de 0,50, nem candidato é.
	far := e.seedTx(f, txSeed{Gross: "540.00", OccurredAt: day(20), Description: "VENDA", TaxID: str("11111111000111")})
	farMov := e.seedMov(f, movSeed{Amount: "540.00", OccurredAt: day(23), Description: "TED", TaxID: str("22222222000122"), AccountID: &other})
	// Transação cancelada não é esperada no banco: fica fora da conciliação.
	canceled := e.seedTx(f, txSeed{Gross: "550.00", Status: "canceled", OccurredAt: day(5)})
	// Transação excluída logicamente também.
	deleted := e.seedTx(f, txSeed{Gross: "560.00", OccurredAt: day(5), Deleted: true})

	run := e.run(f)
	item := e.itemOf(f, KindTransaction, settled)
	expectItem(t, item, engine.StatusUnmatched, engine.MatchNone, engine.ReasonMissingMovement)
	if item.AmountDifference != nil || item.MovementAmount != nil || deref(item.TransactionAmount) != "510.000000" {
		t.Errorf("ausência não tem diferença nem valor movimentado: %s / %s", deref(item.AmountDifference), deref(item.MovementAmount))
	}
	expectItem(t, e.itemOf(f, KindTransaction, pending), engine.StatusUnmatched, engine.MatchNone, engine.ReasonPendingSettlement)
	item = e.itemOf(f, KindMovement, alone)
	expectItem(t, item, engine.StatusUnmatched, engine.MatchNone, engine.ReasonMissingTransaction)
	if item.TransactionAmount != nil || deref(item.MovementAmount) != "530.000000" {
		t.Errorf("movimentação sem transação: esperado desconhecido, veio %s", deref(item.TransactionAmount))
	}
	farItem := e.itemOf(f, KindTransaction, far)
	expectItem(t, farItem, engine.StatusUnmatched, engine.MatchNone, engine.ReasonMissingMovement)
	if len(farItem.Candidates) != 0 {
		t.Errorf("par abaixo de 0,50 não é candidato: %+v", farItem.Candidates)
	}
	expectItem(t, e.itemOf(f, KindMovement, farMov), engine.StatusUnmatched, engine.MatchNone, engine.ReasonMissingTransaction)
	e.noActiveItem(f, KindTransaction, canceled)
	e.noActiveItem(f, KindTransaction, deleted)
	if e.txStatus(settled) != engine.StatusUnmatched || e.txStatus(canceled) != "unreconciled" {
		t.Errorf("estados: %s / %s", e.txStatus(settled), e.txStatus(canceled))
	}
	if run.Counts.Unmatched != 5 || run.Counts.Transactions != 3 || run.Counts.Movements != 2 {
		t.Errorf("contagens: %+v", run.Counts)
	}
}

// BR-027: tolerância de R$ 0,01 absoluto ou 0,01% relativo, o que for maior; janela de 3 dias para
// o fato e 7 para a liquidação; configurável, com o valor vigente congelado em cada execução.
func TestBR027TolerancesAndWindows(t *testing.T) {
	e := newEnv(t)
	// A diferença material sobe para este teste tratar só de tolerância (BR-030 tem teste próprio).
	e.settings.set(settingMaterialDifference, "1000.00")
	f := dbtest.NewFixture(t, e.admin)

	pair := func(id, gross, amount string) (uuid.UUID, uuid.UUID) {
		return e.seedTx(f, txSeed{ExternalID: id, Gross: gross, OccurredAt: day(10)}),
			e.seedMov(f, movSeed{Amount: amount, OccurredAt: day(10), Document: str(id)})
	}
	atLimit, _ := pair("TOL-ABS-LIMITE", "50.00", "50.01")              // 0,01 absoluto: exatamente no limite
	overLimit, _ := pair("TOL-ABS-ACIMA", "50.00", "50.010001")         // um milionésimo acima
	below, _ := pair("TOL-ABS-ABAIXO", "50.00", "49.99")                // limite pelo outro lado
	relLimit, _ := pair("TOL-REL-LIMITE", "1000000.00", "1000100.00")   // 0,01% de 1.000.000 = 100,00
	relOver, _ := pair("TOL-REL-ACIMA", "1000000.00", "1000100.000001") // um milionésimo acima

	// Janela de data, sem identificador: mesma descrição e mesma conta.
	inWindow := e.seedTx(f, txSeed{Gross: "700.00", OccurredAt: day(10), Description: "PIX JANELA TRES"})
	e.seedMov(f, movSeed{Amount: "700.00", OccurredAt: day(13), Description: "PIX JANELA TRES"})
	outWindow := e.seedTx(f, txSeed{Gross: "800.00", OccurredAt: day(10), Description: "PIX JANELA QUATRO"})
	e.seedMov(f, movSeed{Amount: "800.00", OccurredAt: day(14), Description: "PIX JANELA QUATRO"})
	// Liquidação: 7 dias depois do fato ainda é candidata; 8 dias, não.
	settle7 := e.seedTx(f, txSeed{Gross: "900.00", OccurredAt: day(10), Description: "PIX JANELA SETE"})
	e.seedMov(f, movSeed{Amount: "900.00", OccurredAt: day(17), Description: "PIX JANELA SETE"})
	settle8 := e.seedTx(f, txSeed{Gross: "950.00", OccurredAt: day(10), Description: "PIX JANELA OITO"})
	e.seedMov(f, movSeed{Amount: "950.00", OccurredAt: day(18), Description: "PIX JANELA OITO"})

	first := e.run(f)
	check := func(tx uuid.UUID, status, difference string) {
		t.Helper()
		item := e.itemOf(f, KindTransaction, tx)
		if item.Status != status || deref(item.AmountDifference) != difference {
			t.Errorf("%s: estado %s diferença %s, esperado %s / %s", item.Transactions[0].SourceRecordID, item.Status,
				deref(item.AmountDifference), status, difference)
		}
	}
	check(atLimit, engine.StatusAutoReconciled, "0.010000")
	check(overLimit, engine.StatusDivergent, "0.010001")
	check(below, engine.StatusAutoReconciled, "-0.010000")
	check(relLimit, engine.StatusAutoReconciled, "100.000000")
	check(relOver, engine.StatusDivergent, "100.000001")

	// 3 dias: dentro da janela do fato, o peso da data decai para 1/4 → (0,20 + 0,0375 + 0,05 + 0,05)/0,45 = 0,75.
	item := e.itemOf(f, KindTransaction, inWindow)
	expectItem(t, item, engine.StatusReconciledWithRemarks, engine.MatchApproximate, engine.ReasonConfidenceBand)
	if deref(item.Confidence) != "0.7500" {
		t.Errorf("3 dias: confiança %s", deref(item.Confidence))
	}
	// 4 dias: fora da janela do fato → (0,20 + 0,05 + 0,05)/0,45 = 0,6666, abaixo do piso.
	item = e.itemOf(f, KindTransaction, outWindow)
	expectItem(t, item, engine.StatusAwaitingReview, engine.MatchNone, engine.ReasonLowConfidence)
	if len(item.Candidates) != 1 || item.Candidates[0].Confidence != "0.6666" {
		t.Errorf("4 dias: %+v", item.Candidates)
	}
	if item = e.itemOf(f, KindTransaction, settle7); item.Status != engine.StatusAwaitingReview || len(item.Candidates) != 1 {
		t.Errorf("7 dias: ainda dentro da janela de liquidação, deveria ter candidato: %s", item.Status)
	}
	if item = e.itemOf(f, KindTransaction, settle8); item.Status != engine.StatusUnmatched || len(item.Candidates) != 0 {
		t.Errorf("8 dias: fora da janela de liquidação, não deveria ter candidato: %s", item.Status)
	}

	// Configurável: tolerância absoluta 0,02 e janela de fato de 5 dias valem para a execução seguinte...
	e.settings.set(settingToleranceAbsolute, "0.02")
	e.settings.set(settingDateWindow, "5")
	second := e.run(f)
	check(overLimit, engine.StatusAutoReconciled, "0.010001")
	if item = e.itemOf(f, KindTransaction, outWindow); item.Status != engine.StatusReconciledWithRemarks {
		t.Errorf("com janela de 5 dias, 4 dias de distância deveria conciliar com ressalva: %s", item.Status)
	}
	// ...e a execução anterior continua dizendo com quais parâmetros decidiu.
	var before, after engine.Ruleset
	reread, err := e.service.GetRun(ctxT(t), f.Scope(), first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(reread.Ruleset, &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(second.Ruleset, &after); err != nil {
		t.Fatal(err)
	}
	if before.AmountToleranceAbsolute.String() != "0.01" || before.DateWindowDays != 3 ||
		after.AmountToleranceAbsolute.String() != "0.02" || after.DateWindowDays != 5 {
		t.Errorf("ruleset congelado: antes %s/%d, depois %s/%d", before.AmountToleranceAbsolute, before.DateWindowDays,
			after.AmountToleranceAbsolute, after.DateWindowDays)
	}
	if deref(first.InputHash) == deref(second.InputHash) {
		t.Error("parâmetros diferentes têm de produzir input_hash diferente")
	}
}

// BR-028: mesmo valor, mesma contraparte e mesma data, com identificadores distintos e sem vínculo
// de parcelamento → duplicate. Nunca excluído automaticamente; marcado para revisão.
func TestBR028DuplicateDetection(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	one, two := int64(1), int64(2)
	cnpj := str("12345678000199")

	original := e.seedTx(f, txSeed{ExternalID: "DUP-0001", Gross: "77.70", OccurredAt: day(10), TaxID: cnpj,
		Description: "Assinatura mensal", Sequence: &one})
	copyTx := e.seedTx(f, txSeed{ExternalID: "DUP-0002", Gross: "77.70", OccurredAt: day(10), TaxID: cnpj,
		Description: "Assinatura mensal", Sequence: &two})
	credit := e.seedMov(f, movSeed{Amount: "77.70", OccurredAt: day(10), Description: "Assinatura mensal"})
	// Parcelas da mesma venda têm vínculo de parcelamento: não são duplicidade.
	inst1 := e.seedTx(f, txSeed{ExternalID: "PARC-0001", Gross: "88.80", OccurredAt: day(12), TaxID: cnpj,
		Installment: num(1), InstTotal: num(2), Sequence: &one})
	inst2 := e.seedTx(f, txSeed{ExternalID: "PARC-0002", Gross: "88.80", OccurredAt: day(12), TaxID: cnpj,
		Installment: num(2), InstTotal: num(2), Sequence: &two})
	// Contraparte desconhecida não é "mesma contraparte".
	anon1 := e.seedTx(f, txSeed{Gross: "99.90", OccurredAt: day(14), Sequence: &one})
	anon2 := e.seedTx(f, txSeed{Gross: "99.90", OccurredAt: day(14), Sequence: &two})
	// Do lado do banco: dois créditos iguais do mesmo pagador no mesmo dia.
	movOriginal := e.seedMov(f, movSeed{Amount: "33.30", OccurredAt: day(16), TaxID: cnpj, Description: "PIX", Sequence: &one})
	movCopy := e.seedMov(f, movSeed{Amount: "33.30", OccurredAt: day(16), TaxID: cnpj, Description: "PIX", Sequence: &two})

	run := e.run(f)
	item := e.itemOf(f, KindTransaction, copyTx)
	expectItem(t, item, engine.StatusDuplicate, engine.MatchNone, engine.ReasonDuplicate)
	if item.DuplicateOfTransactionID == nil || *item.DuplicateOfTransactionID != original || item.ReviewState != ReviewPending {
		t.Fatalf("duplicidade deveria apontar para a transação original e ir à revisão: %v", item.DuplicateOfTransactionID)
	}
	if len(item.Movements) != 0 || !strings.Contains(item.Justification, "BR-028") {
		t.Errorf("duplicidade não associa nada: %q", item.Justification)
	}
	// A original segue o fluxo normal e concilia com o único crédito.
	first := e.itemOf(f, KindTransaction, original)
	if first.Status != engine.StatusAutoReconciled || len(first.Movements) != 1 || first.Movements[0].ID != credit {
		t.Errorf("a transação original deveria conciliar normalmente: %s", first.Status)
	}
	for _, id := range []uuid.UUID{inst1, inst2, anon1, anon2} {
		if got := e.itemOf(f, KindTransaction, id); got.Status == engine.StatusDuplicate {
			t.Errorf("transação %s marcada como duplicada indevidamente", got.Transactions[0].SourceRecordID)
		}
	}
	dup := e.itemOf(f, KindMovement, movCopy)
	expectItem(t, dup, engine.StatusDuplicate, engine.MatchNone, engine.ReasonDuplicate)
	if dup.DuplicateOfMovementID == nil || *dup.DuplicateOfMovementID != movOriginal {
		t.Errorf("duplicidade de movimentação deveria apontar para a original")
	}
	// Nada foi excluído.
	if n := e.count(`SELECT count(*) FROM transactions WHERE client_id = $1 AND deleted_at IS NULL`, f.ClientID); n != 6 {
		t.Errorf("transações restantes: %d, esperado 6", n)
	}
	if n := e.count(`SELECT count(*) FROM financial_movements WHERE client_id = $1`, f.ClientID); n != 3 {
		t.Errorf("movimentações restantes: %d, esperado 3", n)
	}
	if e.txStatus(copyTx) != engine.StatusDuplicate || run.Counts.Duplicate != 2 {
		t.Errorf("estado %s, contagens %+v", e.txStatus(copyTx), run.Counts)
	}

	// Uma pessoa decide que não é duplicidade: a decisão vale para as execuções seguintes.
	approver := f.Scope()
	if _, fields, err := e.service.Reject(ctxT(t), approver, item.ID, nil, "São duas assinaturas distintas do mesmo cliente.", RequestInfo{}); err != nil || len(fields) > 0 {
		t.Fatalf("rejeição da duplicidade falhou: %v %+v", err, fields)
	}
	if e.txStatus(copyTx) != "unreconciled" {
		t.Errorf("após a rejeição a transação volta a não conciliada: %s", e.txStatus(copyTx))
	}
	e.run(f)
	if got := e.itemOf(f, KindTransaction, copyTx); got.Status == engine.StatusDuplicate {
		t.Error("a execução seguinte refez a duplicidade rejeitada por uma pessoa")
	}
}

// BR-030: divergência que rompe a identidade de BR-004 por valor material, ou divergência material
// em registro de identificador coincidente → critical_inconsistency e notificação imediata.
func TestBR030CriticalInconsistencyNotifies(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)

	// líquido deveria ser 1000 − 30 − 0 − 0 = 970; veio 800: diferença de 170 ≥ 100.
	broken := e.seedTx(f, txSeed{Gross: "1000.00", Net: str("800.00"), Fee: str("30.00"), Tax: str("0"), Discount: str("0"),
		OccurredAt: day(10), Description: "Venda com líquido incoerente"})
	brokenMov := e.seedMov(f, movSeed{Amount: "800.00", OccurredAt: day(10), Description: "Venda com líquido incoerente"})
	// Quebra pequena (5,00) não é material: segue o fluxo normal.
	small := e.seedTx(f, txSeed{Gross: "600.00", Net: str("575.00"), Fee: str("20.00"), Tax: str("0"), Discount: str("0"),
		OccurredAt: day(11), Description: "Venda com quebra pequena"})
	// Dedução desconhecida não é zero: líquido 960 com taxa 30 e imposto desconhecido não prova quebra.
	unknown := e.seedTx(f, txSeed{Gross: "1000.00", Net: str("860.00"), Fee: str("30.00"), OccurredAt: day(12),
		Description: "Venda com imposto desconhecido"})
	// Identificador coincidente com divergência de 200,00 ≥ 100,00.
	material := e.seedTx(f, txSeed{ExternalID: "CRIT-9000", Gross: "5000.00", OccurredAt: day(13)})
	materialMov := e.seedMov(f, movSeed{Amount: "4800.00", OccurredAt: day(13), Document: str("CRIT-9000")})

	run := e.run(f)
	item := e.itemOf(f, KindTransaction, broken)
	expectItem(t, item, engine.StatusCriticalInconsistency, engine.MatchNone, engine.ReasonIdentityBreak)
	if len(item.Movements) != 0 || deref(item.AmountDifference) != "-170.000000" || item.ReviewState != ReviewPending {
		t.Errorf("inconsistência de identidade: diferença %s, movimentos %d", deref(item.AmountDifference), len(item.Movements))
	}
	if !strings.Contains(item.Justification, "BR-030") || !strings.Contains(item.Justification, "BR-004") {
		t.Errorf("justificativa: %q", item.Justification)
	}
	// A transação inconsistente não é associada: a movimentação de 800 fica sem correspondência.
	if got := e.itemOf(f, KindMovement, brokenMov); got.Status != engine.StatusUnmatched || e.movLink(brokenMov) != nil {
		t.Errorf("movimentação da transação inconsistente: %s", got.Status)
	}
	for _, id := range []uuid.UUID{small, unknown} {
		if got := e.itemOf(f, KindTransaction, id); got.Status == engine.StatusCriticalInconsistency {
			t.Errorf("%q não é inconsistência crítica", got.Transactions[0].Description)
		}
	}
	item = e.itemOf(f, KindTransaction, material)
	expectItem(t, item, engine.StatusCriticalInconsistency, engine.MatchApproximate, engine.ReasonMaterialDivergence)
	if deref(item.AmountDifference) != "-200.000000" || len(item.Movements) != 1 || item.Movements[0].ID != materialMov {
		t.Errorf("divergência material: %s", deref(item.AmountDifference))
	}
	if e.txStatus(broken) != engine.StatusCriticalInconsistency || e.txStatus(material) != engine.StatusCriticalInconsistency {
		t.Error("transactions.reconciliation_status não acompanhou a inconsistência crítica")
	}
	if run.Counts.CriticalInconsistency != 2 {
		t.Fatalf("contagens: %+v", run.Counts)
	}

	// Notificação imediata: gravada na mesma transação da execução, crítica, para o cliente.
	var severity, link, body string
	err := e.admin.QueryRow(context.Background(), `
		SELECT severity, link, body FROM notifications
		 WHERE client_id = $1 AND kind = 'reconciliation.critical_inconsistency' AND entity_id = $2`,
		f.ClientID, run.ID.String()).Scan(&severity, &link, &body)
	if err != nil {
		t.Fatalf("notificação de inconsistência crítica não encontrada: %v", err)
	}
	if severity != "critical" || !strings.Contains(link, run.ID.String()) || !strings.Contains(body, "2 inconsistência") {
		t.Errorf("notificação: %s %s %q", severity, link, body)
	}
	// Sem inconsistência crítica, sem notificação.
	g := dbtest.NewFixture(t, e.admin)
	e.seedTx(g, txSeed{Gross: "10.00", OccurredAt: day(10)})
	e.run(g)
	if n := e.count(`SELECT count(*) FROM notifications WHERE client_id = $1`, g.ClientID); n != 0 {
		t.Errorf("execução sem inconsistência gerou %d notificação(ões)", n)
	}
}
