package reconciliation

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/reconciliation/engine"
)

func conflictCode(err error) string {
	var c *ConflictError
	if errors.As(err, &c) {
		return c.Code
	}
	return ""
}

func eventTypes(item *ItemDetail) string {
	var out []string
	for _, ev := range item.Events {
		out = append(out, ev.EventType)
	}
	return strings.Join(out, ",")
}

// BR-029: toda associação registra justificativa, critérios atendidos e confiança. Associação e
// desassociação manuais exigem justificativa e são reversíveis com histórico; nada é excluído, e a
// decisão de uma pessoa nunca é sobrescrita por uma execução automática posterior.
func TestBR029AssociationsAreJustifiedAndReversibleWithHistory(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)
	scope := f.Scope()

	auto := e.seedTx(f, txSeed{ExternalID: "HIST-0001", Gross: "150.00", OccurredAt: day(10), Description: "Pedido 1"})
	autoMov := e.seedMov(f, movSeed{Amount: "150.00", OccurredAt: day(10), Document: str("HIST-0001")})
	band := e.seedTx(f, txSeed{Gross: "111.11", OccurredAt: day(12), Description: "VENDA BALCAO"})
	bandMov := e.seedMov(f, movSeed{Amount: "111.11", OccurredAt: day(12), Description: "PIX RECEBIDO"})

	first := e.run(f)
	// Toda associação produzida pelo motor tem justificativa, critérios e confiança.
	for _, item := range e.items(f, first.ID) {
		if strings.TrimSpace(item.Justification) == "" {
			t.Errorf("resultado %s sem justificativa", item.ID)
		}
		if len(item.Transactions) > 0 && len(item.Movements) > 0 {
			if item.Confidence == nil || len(item.MatchedCriteria) == 0 || len(criteria(t, item.Criteria)) != 13 {
				t.Errorf("associação %s sem confiança ou critérios", item.ID)
			}
		}
	}

	// --- Justificativa é obrigatória em toda decisão ---------------------------------------------
	autoItem := e.itemOf(f, KindTransaction, auto)
	for _, text := range []string{"", "   ", "ok"} {
		_, fields, err := e.service.Unmatch(ctx, scope, autoItem.ID, text, RequestInfo{})
		if err != nil || len(fields) != 1 || fields[0].Field != "justification" {
			t.Fatalf("desassociação sem justificativa deveria ser recusada: %v %+v", err, fields)
		}
	}
	if _, fields, _ := e.service.ManualMatch(ctx, scope, ManualMatchRequest{TransactionIDs: []string{auto.String()},
		MovementIDs: []string{autoMov.String()}}, RequestInfo{}); len(fields) != 1 || fields[0].Code != "required" {
		t.Fatalf("associação manual sem justificativa deveria ser recusada: %+v", fields)
	}
	bandItem := e.itemOf(f, KindTransaction, band)
	if _, fields, _ := e.service.Approve(ctx, scope, bandItem.ID, nil, "", RequestInfo{}); len(fields) != 1 {
		t.Fatalf("aprovação sem justificativa deveria ser recusada: %+v", fields)
	}
	if e.itemOf(f, KindTransaction, auto).ID != autoItem.ID {
		t.Fatal("decisão recusada não pode alterar o resultado")
	}

	// --- Aprovação de uma ressalva: autor, instante, justificativa -------------------------------
	approved, fields, err := e.service.Approve(ctx, scope, bandItem.ID, nil, "Conferido com o extrato do cliente.", RequestInfo{RequestID: "req-1"})
	if err != nil || len(fields) > 0 {
		t.Fatalf("aprovação falhou: %v %+v", err, fields)
	}
	if approved.ReviewState != ReviewApproved || approved.ReviewedBy == nil || approved.ReviewedBy.ID != f.UserID ||
		approved.ReviewedAt == nil || deref(approved.ReviewNotes) != "Conferido com o extrato do cliente." {
		t.Errorf("aprovação sem autor, instante ou justificativa: %+v", approved.ReviewedBy)
	}
	if eventTypes(approved) != "approved" || approved.Events[0].Actor.ID != f.UserID ||
		approved.Events[0].Justification != "Conferido com o extrato do cliente." || approved.Events[0].CreatedAt.IsZero() {
		t.Errorf("histórico da aprovação: %+v", approved.Events)
	}
	if _, _, err := e.service.Approve(ctx, scope, bandItem.ID, nil, "Aprovando de novo.", RequestInfo{}); conflictCode(err) != "reconciliation_not_pending" {
		t.Errorf("segunda aprovação deveria conflitar: %v", err)
	}

	// --- Desassociação de uma associação automática ----------------------------------------------
	undone, fields, err := e.service.Unmatch(ctx, scope, autoItem.ID, "O crédito pertence a outro pedido.", RequestInfo{})
	if err != nil || len(fields) > 0 {
		t.Fatalf("desassociação falhou: %v %+v", err, fields)
	}
	if undone.Active || deref(undone.EndKind) != EndUnmatched || undone.EndedBy == nil || undone.EndedBy.ID != f.UserID ||
		undone.EndedAt == nil || deref(undone.EndReason) != "O crédito pertence a outro pedido." {
		t.Errorf("encerramento sem autor, instante ou motivo: %+v", undone.Item)
	}
	if len(undone.Transactions) != 1 || len(undone.Movements) != 1 || eventTypes(undone) != "unmatched" {
		t.Errorf("o resultado encerrado continua mostrando o que associava: %s", eventTypes(undone))
	}
	if e.txStatus(auto) != "unreconciled" || e.movLink(autoMov) != nil {
		t.Errorf("registros deveriam voltar a não conciliados: %s / %v", e.txStatus(auto), e.movLink(autoMov))
	}
	e.noActiveItem(f, KindTransaction, auto)
	if _, _, err := e.service.Unmatch(ctx, scope, autoItem.ID, "Desfazendo de novo.", RequestInfo{}); conflictCode(err) != "reconciliation_item_inactive" {
		t.Errorf("desassociar resultado encerrado deveria conflitar: %v", err)
	}

	// A execução seguinte respeita as duas decisões humanas: não refaz o par desfeito nem mexe na aprovação.
	second := e.run(f)
	if got := e.itemOf(f, KindTransaction, auto); got.Status != engine.StatusUnmatched || len(got.Movements) != 0 {
		t.Fatalf("a execução refez um par desfeito por uma pessoa: %s", got.Status)
	}
	if e.movLink(autoMov) != nil {
		t.Error("a movimentação desassociada voltou a apontar para a transação")
	}
	kept := e.itemOf(f, KindTransaction, band)
	if kept.ID != bandItem.ID || kept.ReviewState != ReviewApproved || !kept.Active {
		t.Fatal("a execução sobrescreveu um resultado aprovado por uma pessoa")
	}
	if second.Counts.Preserved != 1 {
		t.Errorf("a execução deveria contar 1 resultado preservado: %+v", second.Counts)
	}

	// --- Associação manual: reverte a desassociação ----------------------------------------------
	manual, fields, err := e.service.ManualMatch(ctx, scope, ManualMatchRequest{
		TransactionIDs: []string{auto.String()}, MovementIDs: []string{autoMov.String()},
		Justification: "Cliente confirmou por e-mail que o crédito é deste pedido.",
	}, RequestInfo{})
	if err != nil || len(fields) > 0 {
		t.Fatalf("associação manual falhou: %v %+v", err, fields)
	}
	if manual.Origin != OriginManual || manual.MatchType != engine.MatchManual || manual.Status != engine.StatusReconciledWithRemarks ||
		manual.CreatedBy == nil || manual.CreatedBy.ID != f.UserID || manual.ReviewState != ReviewApproved {
		t.Errorf("associação manual: %s/%s/%s", manual.Origin, manual.MatchType, manual.Status)
	}
	if !strings.Contains(manual.Justification, "Cliente confirmou por e-mail") || manual.Confidence == nil ||
		len(criteria(t, manual.Criteria)) != 13 || deref(manual.AmountDifference) != "0.000000" {
		t.Errorf("associação manual sem justificativa, critérios ou confiança: %q", manual.Justification)
	}
	if eventTypes(manual) != "manual_matched" || e.txStatus(auto) != engine.StatusReconciledWithRemarks {
		t.Errorf("histórico %s, estado %s", eventTypes(manual), e.txStatus(auto))
	}
	if link := e.movLink(autoMov); link == nil || *link != auto {
		t.Error("a movimentação deveria apontar para a transação associada manualmente")
	}
	if n := e.count(`SELECT count(*) FROM reconciliation_rejections WHERE client_id = $1 AND revoked_at IS NULL`, f.ClientID); n != 0 {
		t.Errorf("a associação manual deveria revogar a rejeição do par: restam %d", n)
	}
	if _, _, err := e.service.ManualMatch(ctx, scope, ManualMatchRequest{TransactionIDs: []string{auto.String()},
		MovementIDs: []string{bandMov.String()}, Justification: "Tentativa de trocar em silêncio."}, RequestInfo{}); conflictCode(err) != "reconciliation_already_matched" {
		t.Errorf("registro já associado não pode ser reassociado sem desassociar: %v", err)
	}

	// A decisão manual nunca é sobrescrita por execução automática posterior.
	third := e.run(f)
	if got := e.itemOf(f, KindTransaction, auto); got.ID != manual.ID || got.Origin != OriginManual {
		t.Fatal("a execução sobrescreveu uma associação manual")
	}
	if third.Counts.Preserved != 2 || third.Counts.Items != 0 {
		t.Errorf("a terceira execução não deveria produzir nada novo: %+v", third.Counts)
	}

	// --- E a associação manual também é reversível -----------------------------------------------
	if _, _, err := e.service.Unmatch(ctx, scope, manual.ID, "Associação feita no pedido errado.", RequestInfo{}); err != nil {
		t.Fatalf("desassociação da associação manual falhou: %v", err)
	}
	if e.txStatus(auto) != "unreconciled" || e.movLink(autoMov) != nil {
		t.Error("desassociar a associação manual deveria liberar os registros")
	}

	// --- Histórico: tudo o que já foi decidido sobre o registro continua lá ---------------------
	history, err := e.service.History(ctx, scope, KindTransaction, auto)
	if err != nil {
		t.Fatal(err)
	}
	var trail []string
	for _, item := range history.Items {
		kind := "vigente"
		if !item.Active {
			kind = deref(item.EndKind)
		}
		trail = append(trail, item.Origin+":"+item.Status+":"+kind+"["+eventTypes(&item)+"]")
	}
	want := "manual:reconciled_with_remarks:unmatched[manual_matched,unmatched] | " +
		"engine:unmatched:replaced[replaced] | " +
		"engine:auto_reconciled:unmatched[unmatched]"
	if strings.Join(trail, " | ") != want {
		t.Errorf("histórico do registro:\n  veio     %s\n  esperado %s", strings.Join(trail, " | "), want)
	}
	movHistory, err := e.service.History(ctx, scope, KindMovement, autoMov)
	if err != nil || len(movHistory.Items) != 3 {
		t.Errorf("histórico pela movimentação: %d resultado(s), erro %v", len(movHistory.Items), err)
	}

	// Trilha de auditoria: cada decisão humana tem a sua entrada, com autor.
	for action, expected := range map[string]int{
		"reconciliation.item_approved": 1, "reconciliation.unmatched": 2, "reconciliation.manual_matched": 1,
		"reconciliation.run_requested": 3, "reconciliation.run_completed": 3,
	} {
		if n := e.count(`SELECT count(*) FROM activity_logs WHERE client_id = $1 AND action = $2`, f.ClientID, action); n != expected {
			t.Errorf("activity_logs %s: %d, esperado %d", action, n, expected)
		}
	}
	if n := e.count(`SELECT count(*) FROM activity_logs WHERE client_id = $1 AND action IN
		('reconciliation.item_approved', 'reconciliation.unmatched', 'reconciliation.manual_matched')
		AND actor_user_id IS DISTINCT FROM $2`, f.ClientID, f.UserID); n != 0 {
		t.Errorf("%d decisão(ões) humana(s) sem autor na trilha", n)
	}

	// Nada é excluído: o papel da aplicação não consegue apagar resultado nem reescrever o histórico.
	for _, statement := range []string{
		`DELETE FROM reconciliation_items WHERE client_id = $1`,
		`DELETE FROM reconciliation_events WHERE client_id = $1`,
		`DELETE FROM reconciliation_rejections WHERE client_id = $1`,
		`UPDATE reconciliation_events SET justification = 'reescrito' WHERE client_id = $1`,
	} {
		err := e.app.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, statement, f.ClientID)
			return err
		})
		if err == nil {
			t.Errorf("o papel da aplicação conseguiu executar: %s", statement)
		}
	}
	if n := e.count(`SELECT count(*) FROM reconciliation_items WHERE client_id = $1`, f.ClientID); n != 5 {
		t.Errorf("resultados gravados: %d, esperado 5 (nenhum excluído)", n)
	}
}

// Sugestões da fila de revisão: aprovar um candidato cria a associação com histórico; rejeitar os
// candidatos impede o motor de sugeri-los de novo.
func TestReviewQueueApproveAndRejectSuggestions(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)
	scope := f.Scope()

	tx := e.seedTx(f, txSeed{Gross: "300.00", OccurredAt: day(10), Description: "PIX RECEBIDO CLIENTE GAMA"})
	movA := e.seedMov(f, movSeed{Amount: "300.00", OccurredAt: day(10), Description: "PIX RECEBIDO CLIENTE GAMA"})
	movB := e.seedMov(f, movSeed{Amount: "300.00", OccurredAt: day(10), Description: "PIX RECEBIDO CLIENTE GAMA"})
	other := e.secondAccount(f)
	weak := e.seedTx(f, txSeed{Gross: "400.00", OccurredAt: day(10), Description: "VENDA"})
	weakMov := e.seedMov(f, movSeed{Amount: "400.00", OccurredAt: day(12), Description: "TED", AccountID: &other})
	e.run(f)

	// A fila de revisão traz os cinco resultados pendentes, com os candidatos contados.
	active := true
	queue, _, err := e.service.ListItems(ctx, scope, ItemFilter{Active: &active, ReviewState: ReviewPending})
	if err != nil || len(queue) != 5 {
		t.Fatalf("fila de revisão: %d resultado(s), erro %v", len(queue), err)
	}
	for _, item := range queue {
		if item.Status != engine.StatusAwaitingReview || item.CandidateCount == 0 {
			t.Errorf("item da fila: %s com %d candidato(s)", item.Status, item.CandidateCount)
		}
	}

	item := e.itemOf(f, KindTransaction, tx)
	if _, fields, _ := e.service.Approve(ctx, scope, item.ID, nil, "Sem dizer qual candidato.", RequestInfo{}); len(fields) != 1 || fields[0].Field != "candidate_id" {
		t.Fatalf("aprovar resultado ambíguo sem escolher o candidato deveria ser recusado: %+v", fields)
	}
	var chosen *Candidate
	for i := range item.Candidates {
		if item.Candidates[i].Record.ID == movB {
			chosen = &item.Candidates[i]
		}
	}
	if chosen == nil || !chosen.Available || chosen.Rejected {
		t.Fatalf("candidato esperado não está disponível: %+v", chosen)
	}
	result, fields, err := e.service.Approve(ctx, scope, item.ID, chosen.ID, "Comprovante confere com o segundo crédito.", RequestInfo{})
	if err != nil || len(fields) > 0 {
		t.Fatalf("aprovação da sugestão falhou: %v %+v", err, fields)
	}
	if result.ID == item.ID || result.Origin != OriginManual || result.Status != engine.StatusReconciledWithRemarks ||
		result.ReasonCode != ReasonSuggestionApproved || result.PreviousItemID == nil || *result.PreviousItemID != item.ID {
		t.Errorf("associação aprovada: %s/%s/%s", result.Origin, result.Status, result.ReasonCode)
	}
	if len(result.Movements) != 1 || result.Movements[0].ID != movB || deref(result.Confidence) != "1.0000" ||
		eventTypes(result) != "suggestion_approved" {
		t.Errorf("associação aprovada deveria carregar a explicação do motor: %s", eventTypes(result))
	}
	old, err := e.service.GetItem(ctx, scope, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if old.Active || deref(old.EndKind) != EndReplaced || old.ReplacedByItemID == nil || *old.ReplacedByItemID != result.ID {
		t.Errorf("o resultado anterior deveria ficar no histórico como substituído")
	}
	for _, c := range old.Candidates {
		want := "pending"
		if c.Record.ID == movB {
			want = "accepted"
		}
		if c.Decision != want {
			t.Errorf("candidato %s: decisão %s, esperada %s", c.Record.ID, c.Decision, want)
		}
	}
	if link := e.movLink(movB); link == nil || *link != tx {
		t.Error("a movimentação aprovada deveria apontar para a transação")
	}
	if e.movLink(movA) != nil || e.txStatus(tx) != engine.StatusReconciledWithRemarks {
		t.Errorf("estado após a aprovação: %s", e.txStatus(tx))
	}
	// A outra movimentação continua na fila, e o seu candidato agora aparece como indisponível.
	left := e.itemOf(f, KindMovement, movA)
	if left.Status != engine.StatusAwaitingReview || len(left.Candidates) != 1 || left.Candidates[0].Available {
		t.Errorf("a movimentação preterida deveria ver a transação como indisponível: %+v", left.Candidates)
	}
	if _, _, err := e.service.Approve(ctx, scope, left.ID, left.Candidates[0].ID, "Tentando usar a mesma transação.", RequestInfo{}); conflictCode(err) != "reconciliation_counterpart_unavailable" {
		t.Errorf("contraparte já associada não pode ser aprovada de novo: %v", err)
	}

	// Rejeição do único candidato: o resultado deixa a fila e vira "sem correspondência".
	weakItem := e.itemOf(f, KindTransaction, weak)
	rejected, fields, err := e.service.Reject(ctx, scope, weakItem.ID, nil, "Crédito de outra operação, conferido com o cliente.", RequestInfo{})
	if err != nil || len(fields) > 0 {
		t.Fatalf("rejeição falhou: %v %+v", err, fields)
	}
	if rejected.Status != engine.StatusUnmatched || rejected.ReasonCode != ReasonCandidatesRejected ||
		rejected.ReviewState != ReviewRejected || rejected.Candidates[0].Decision != "rejected" || eventTypes(rejected) != "candidate_rejected" {
		t.Errorf("rejeição: %s/%s/%s [%s]", rejected.Status, rejected.ReasonCode, rejected.ReviewState, eventTypes(rejected))
	}
	// O mesmo par some também do lado da movimentação.
	if side := e.itemOf(f, KindMovement, weakMov); side.Status != engine.StatusUnmatched || side.Candidates[0].Decision != "rejected" {
		t.Errorf("o lado da movimentação deveria refletir a rejeição: %s", side.Status)
	}
	if e.txStatus(weak) != engine.StatusUnmatched {
		t.Errorf("estado da transação após a rejeição: %s", e.txStatus(weak))
	}

	// A execução seguinte não volta a sugerir o par rejeitado nem toca na associação aprovada.
	e.run(f)
	if got := e.itemOf(f, KindTransaction, weak); got.Status != engine.StatusUnmatched || len(got.Candidates) != 0 {
		t.Errorf("o motor voltou a sugerir um par rejeitado: %s com %d candidato(s)", got.Status, len(got.Candidates))
	}
	if got := e.itemOf(f, KindTransaction, tx); got.ID != result.ID {
		t.Error("a execução sobrescreveu a sugestão aprovada")
	}
	if got := e.itemOf(f, KindMovement, movA); got.Status != engine.StatusUnmatched {
		t.Errorf("a movimentação preterida deveria ficar sem correspondência: %s", got.Status)
	}
	// A busca de candidatos ao vivo marca o par rejeitado.
	live, err := e.service.Candidates(ctx, scope, KindTransaction, weak)
	if err != nil {
		t.Fatal(err)
	}
	if len(live.Candidates) != 1 || !live.Candidates[0].Rejected || live.Candidates[0].Record.ID != weakMov ||
		live.Candidates[0].Confidence != "0.6111" || len(criteria(t, live.Candidates[0].Criteria)) != 13 {
		t.Errorf("candidatos ao vivo: %+v", live.Candidates)
	}
}

// Associação manual: 1:N e N:1, moedas e sentidos diferentes nunca se associam, e valor divergente
// fica registrado como divergência com a diferença exata.
func TestManualMatchRules(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	g := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)
	scope := f.Scope()
	match := func(txs, movs []uuid.UUID) (*ItemDetail, map[string]string, error) {
		req := ManualMatchRequest{Justification: "Conferido manualmente com o comprovante."}
		for _, id := range txs {
			req.TransactionIDs = append(req.TransactionIDs, id.String())
		}
		for _, id := range movs {
			req.MovementIDs = append(req.MovementIDs, id.String())
		}
		item, fields, err := e.service.ManualMatch(ctx, scope, req, RequestInfo{})
		codes := map[string]string{}
		for _, field := range fields {
			codes[field.Field] = field.Code
		}
		return item, codes, err
	}

	sale := e.seedTx(f, txSeed{Gross: "1000.00", OccurredAt: day(5), Description: "Venda parcelada no boleto"})
	part1 := e.seedMov(f, movSeed{Amount: "600.00", OccurredAt: day(6), Description: "BOLETO 1"})
	part2 := e.seedMov(f, movSeed{Amount: "399.50", OccurredAt: day(20), Description: "BOLETO 2"})
	item, codes, err := match([]uuid.UUID{sale}, []uuid.UUID{part1, part2})
	if err != nil || len(codes) > 0 {
		t.Fatalf("associação 1:N falhou: %v %v", err, codes)
	}
	// 600 + 399,50 = 999,50 contra 1000,00: diferença de −0,50, acima da tolerância → divergente.
	if item.Cardinality != "1:N" || item.Status != engine.StatusDivergent || deref(item.AmountDifference) != "-0.500000" ||
		deref(item.MovementAmount) != "999.500000" || len(item.Movements) != 2 {
		t.Errorf("1:N: %s %s diferença %s", item.Cardinality, item.Status, deref(item.AmountDifference))
	}
	if e.txStatus(sale) != engine.StatusDivergent || e.movLink(part1) == nil || e.movLink(part2) == nil {
		t.Errorf("1:N: estado %s", e.txStatus(sale))
	}

	a := e.seedTx(f, txSeed{Gross: "40.00", OccurredAt: day(8)})
	b := e.seedTx(f, txSeed{Gross: "60.00", OccurredAt: day(8)})
	lump := e.seedMov(f, movSeed{Amount: "100.00", OccurredAt: day(9), Description: "REPASSE"})
	item, codes, err = match([]uuid.UUID{a, b}, []uuid.UUID{lump})
	if err != nil || len(codes) > 0 {
		t.Fatalf("associação N:1 falhou: %v %v", err, codes)
	}
	if item.Cardinality != "N:1" || item.Status != engine.StatusReconciledWithRemarks || deref(item.AmountDifference) != "0.000000" {
		t.Errorf("N:1: %s %s diferença %s", item.Cardinality, item.Status, deref(item.AmountDifference))
	}
	// N:1: a movimentação não aponta para uma única transação (o vínculo é o resultado, com os seus membros).
	if e.movLink(lump) != nil || e.txStatus(a) != engine.StatusReconciledWithRemarks || e.txStatus(b) != engine.StatusReconciledWithRemarks {
		t.Errorf("N:1: estados %s / %s, vínculo %v", e.txStatus(a), e.txStatus(b), e.movLink(lump))
	}

	usd := e.seedTx(f, txSeed{Gross: "70.00", Currency: "USD", OccurredAt: day(8)})
	brl := e.seedMov(f, movSeed{Amount: "70.00", OccurredAt: day(8)})
	if _, codes, _ := match([]uuid.UUID{usd}, []uuid.UUID{brl}); codes["movement_ids"] != "currency_mismatch" {
		t.Errorf("moedas diferentes nunca se associam, nem manualmente: %v", codes)
	}
	out := e.seedMov(f, movSeed{Amount: "70.00", Currency: "USD", Direction: "outflow", OccurredAt: day(8)})
	if _, codes, _ := match([]uuid.UUID{usd}, []uuid.UUID{out}); codes["movement_ids"] != "direction_mismatch" {
		t.Errorf("entrada não se associa a saída: %v", codes)
	}
	c := e.seedTx(f, txSeed{Gross: "10.00", OccurredAt: day(8)})
	d := e.seedTx(f, txSeed{Gross: "10.00", OccurredAt: day(8)})
	m1 := e.seedMov(f, movSeed{Amount: "10.00", OccurredAt: day(8)})
	m2 := e.seedMov(f, movSeed{Amount: "10.00", OccurredAt: day(8)})
	if _, codes, _ := match([]uuid.UUID{c, d}, []uuid.UUID{m1, m2}); codes["movement_ids"] != "many_to_many" {
		t.Errorf("N:N não é aceito: %v", codes)
	}
	if _, codes, _ := match([]uuid.UUID{c, c}, []uuid.UUID{m1}); codes["transaction_ids"] != "duplicated" {
		t.Errorf("registro repetido: %v", codes)
	}
	if _, codes, _ := match(nil, []uuid.UUID{m1}); codes["transaction_ids"] != "required" {
		t.Errorf("lado vazio: %v", codes)
	}
	// Registro de outro cliente: inexistente para este escopo, e também quando misturado com um registro do próprio.
	foreignTx := e.seedTx(g, txSeed{Gross: "10.00", OccurredAt: day(8)})
	foreignMov := e.seedMov(g, movSeed{Amount: "10.00", OccurredAt: day(8)})
	if _, codes, _ := match([]uuid.UUID{foreignTx}, []uuid.UUID{m1}); codes["transaction_ids"] != "not_found" {
		t.Errorf("transação de outro cliente: %v", codes)
	}
	if _, codes, _ := match([]uuid.UUID{c}, []uuid.UUID{foreignMov}); codes["movement_ids"] != "not_found" {
		t.Errorf("movimentação de outro cliente: %v", codes)
	}
	if _, codes, _ := match([]uuid.UUID{c, foreignTx}, []uuid.UUID{m1}); codes["transaction_ids"] != "not_found" {
		t.Errorf("mistura de clientes: %v", codes)
	}
	if e.txStatus(foreignTx) != "unreconciled" || e.txStatus(c) != "unreconciled" {
		t.Error("pedido recusado não pode alterar registros")
	}
}
