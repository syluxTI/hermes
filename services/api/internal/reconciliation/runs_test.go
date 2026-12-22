package reconciliation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/reconciliation/engine"
)

// seedMixed grava um cenário com todos os tipos de resultado: exato, aproximado, ressalva,
// ambiguidade, divergência, duplicidade, ausência dos dois lados, inconsistência crítica e grupo.
func (e *env) seedMixed(f dbtest.Fixture) {
	e.t.Helper()
	one, two := int64(1), int64(2)
	cnpj := str("12345678000199")
	e.seedTx(f, txSeed{ExternalID: "MIX-0001", Gross: "150.00", OccurredAt: day(3), Description: "Pedido 1"})
	e.seedMov(f, movSeed{Amount: "150.00", OccurredAt: day(3), Document: str("MIX-0001")})
	e.seedTx(f, txSeed{Gross: "200.00", Net: str("194.00"), Fee: str("6.00"), OccurredAt: day(4), SettledAt: dayPtr(4), Description: "VENDA LOJA CENTRO"})
	e.seedMov(f, movSeed{Amount: "194.00", OccurredAt: day(4), Description: "VENDA LOJA NORTE"})
	e.seedTx(f, txSeed{Gross: "111.11", OccurredAt: day(5), Description: "VENDA BALCAO"})
	e.seedMov(f, movSeed{Amount: "111.11", OccurredAt: day(5), Description: "PIX RECEBIDO"})
	// Ambiguidade simétrica: duas transações e duas movimentações idênticas, sem sequência de origem.
	// Só o id desempata — é o caso que denuncia ordenação instável.
	for i := 0; i < 2; i++ {
		e.seedTx(f, txSeed{Gross: "300.00", OccurredAt: day(6), Description: "PIX RECEBIDO CLIENTE GAMA"})
		e.seedMov(f, movSeed{Amount: "300.00", OccurredAt: day(6), Description: "PIX RECEBIDO CLIENTE GAMA"})
	}
	e.seedMov(f, movSeed{Amount: "300.00", OccurredAt: day(7), Description: "PIX RECEBIDO CLIENTE GAMA"})
	e.seedTx(f, txSeed{ExternalID: "MIX-0002", Gross: "150.00", OccurredAt: day(8)})
	e.seedMov(f, movSeed{Amount: "148.00", OccurredAt: day(8), Document: str("MIX-0002")})
	e.seedTx(f, txSeed{ExternalID: "MIX-D1", Gross: "77.70", OccurredAt: day(9), TaxID: cnpj, Sequence: &one})
	e.seedTx(f, txSeed{ExternalID: "MIX-D2", Gross: "77.70", OccurredAt: day(9), TaxID: cnpj, Sequence: &two})
	e.seedTx(f, txSeed{Gross: "510.00", OccurredAt: day(11), Description: "Venda sem crédito"})
	e.seedMov(f, movSeed{Amount: "530.00", OccurredAt: day(11), Description: "DEPOSITO NAO IDENTIFICADO"})
	e.seedTx(f, txSeed{Gross: "1000.00", Net: str("800.00"), Fee: str("30.00"), Tax: str("0"), Discount: str("0"), OccurredAt: day(13)})
	e.seedTx(f, txSeed{ExternalID: "MIX-GRP", Gross: "900.00", OccurredAt: day(15)})
	e.seedMov(f, movSeed{Amount: "400.00", OccurredAt: day(15), Document: str("MIX-GRP"), Sequence: &one})
	e.seedMov(f, movSeed{Amount: "500.00", OccurredAt: day(16), Document: str("MIX-GRP"), Sequence: &two})
	e.seedTx(f, txSeed{Gross: "70.00", Currency: "USD", OccurredAt: day(17), Description: "Invoice"})
	e.seedMov(f, movSeed{Amount: "70.00", Currency: "USD", OccurredAt: day(17), Description: "Invoice"})
}

// signature descreve por inteiro o que uma execução decidiu: cada resultado, na ordem, com estado,
// membros, valores, confiança, critérios, justificativa e candidatos.
func (e *env) signature(f dbtest.Fixture, runID uuid.UUID) []string {
	e.t.Helper()
	var out []string
	for _, item := range e.items(f, runID) {
		detail, err := e.service.GetItem(ctxT(e.t), f.Scope(), item.ID)
		if err != nil {
			e.t.Fatal(err)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d|%s|%s|%s|%s|conf=%s|tx=%s|mov=%s|base=%s|dif=%s|dias=%v|rev=%s|%s|%s|crit=%s|ok=%v",
			item.Seq, item.Status, item.MatchType, item.Cardinality, item.ReasonCode, deref(item.Confidence),
			deref(item.TransactionAmount), deref(item.MovementAmount), deref(item.AmountBasis),
			deref(item.AmountDifference), intText(item.DateDifferenceDays), reviewAtCreation(detail), item.Justification,
			deref(item.Remarks), string(item.Criteria), item.MatchedCriteria)
		for _, r := range item.Transactions {
			fmt.Fprintf(&b, "|T:%s=%s", r.ID, deref(r.MemberAmount))
		}
		for _, r := range item.Movements {
			fmt.Fprintf(&b, "|M:%s=%s", r.ID, deref(r.MemberAmount))
		}
		if item.DuplicateOfTransactionID != nil {
			fmt.Fprintf(&b, "|dupT:%s", item.DuplicateOfTransactionID)
		}
		if item.DuplicateOfMovementID != nil {
			fmt.Fprintf(&b, "|dupM:%s", item.DuplicateOfMovementID)
		}
		for _, c := range detail.Candidates {
			fmt.Fprintf(&b, "|C%d:%s:%s:%s:%v:%s:%s", c.Rank, c.Record.ID, c.MatchType, c.Confidence, c.ValueAgrees,
				deref(c.AmountDifference), string(c.Criteria))
		}
		out = append(out, b.String())
	}
	return out
}

func intText(v *int) string {
	if v == nil {
		return "<nil>"
	}
	return fmt.Sprint(*v)
}

// reviewAtCreation: todo resultado do motor nasce "pending" ou "none"; nenhum destes testes decide nada.
func reviewAtCreation(item *ItemDetail) string { return item.ReviewState }

// Critério de aceite: reexecutar a mesma conciliação com a mesma versão produz resultado idêntico —
// conjunto completo de resultados, pontuações, explicações e candidatos, na mesma ordem.
func TestRerunWithSameVersionProducesIdenticalResult(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	e.seedMixed(f)

	first := e.run(f)
	before := e.signature(f, first.ID)
	second := e.run(f)
	after := e.signature(f, second.ID)
	third := e.run(f)
	last := e.signature(f, third.ID)

	if len(before) < 15 {
		t.Fatalf("o cenário deveria produzir pelo menos 15 resultados, produziu %d", len(before))
	}
	if len(before) != len(after) || len(before) != len(last) {
		t.Fatalf("quantidade de resultados difere: %d, %d, %d", len(before), len(after), len(last))
	}
	for i := range before {
		if before[i] != after[i] || before[i] != last[i] {
			t.Fatalf("resultado %d difere entre execuções:\n  1ª %s\n  2ª %s\n  3ª %s", i, before[i], after[i], last[i])
		}
	}
	if first.ResultHash == nil || deref(first.ResultHash) != deref(second.ResultHash) || deref(first.ResultHash) != deref(third.ResultHash) {
		t.Errorf("result_hash difere: %s, %s, %s", deref(first.ResultHash), deref(second.ResultHash), deref(third.ResultHash))
	}
	if deref(first.InputHash) != deref(second.InputHash) || deref(first.InputHash) != deref(third.InputHash) {
		t.Errorf("input_hash difere: %s, %s", deref(first.InputHash), deref(second.InputHash))
	}
	if first.EngineVersion != engine.Version || first.RulesetVersion != engine.RulesetVersion ||
		second.EngineVersion != first.EngineVersion || string(first.Ruleset) != string(second.Ruleset) {
		t.Errorf("versões: %s/%s", first.EngineVersion, first.RulesetVersion)
	}
	a, b := *first.Counts, *second.Counts
	b.Superseded = 0
	if a != b {
		t.Errorf("contagens diferem:\n  1ª %+v\n  2ª %+v", a, b)
	}
	if second.Counts.Superseded != len(before) || first.Counts.Superseded != 0 {
		t.Errorf("a segunda execução deveria substituir os %d resultados da primeira: %d", len(before), second.Counts.Superseded)
	}
	// Os estados cobertos pelo cenário: todos os sete.
	seen := map[string]bool{}
	for _, line := range before {
		seen[strings.Split(line, "|")[1]] = true
	}
	for _, status := range Statuses {
		if !seen[status] {
			t.Errorf("o cenário não produziu o estado %s", status)
		}
	}
	// A execução anterior continua consultável: nada foi excluído, só encerrado com referência a quem substituiu.
	old := e.items(f, first.ID)
	for _, item := range old {
		if item.Active || deref(item.EndKind) != EndSuperseded || item.SupersededByRunID == nil || *item.SupersededByRunID != second.ID {
			t.Fatalf("resultado da primeira execução deveria estar encerrado como substituído pela segunda: %+v", item.EndKind)
		}
	}
	// Um único resultado vigente por registro, e o estado gravado na transação é o desse resultado.
	if n := e.count(`
		SELECT count(*) FROM transactions t
		 WHERE t.client_id = $1 AND t.reconciliation_status IS DISTINCT FROM COALESCE((
		       SELECT i.status FROM reconciliation_item_members m JOIN reconciliation_items i ON i.id = m.item_id
		        WHERE m.transaction_id = t.id AND m.active AND i.active), 'unreconciled')`, f.ClientID); n != 0 {
		t.Errorf("%d transação(ões) com reconciliation_status diferente do resultado vigente", n)
	}

	// Um dado novo muda a entrada e, portanto, o hash de entrada.
	e.seedMov(f, movSeed{Amount: "12.34", OccurredAt: day(20), Description: "TARIFA"})
	fourth := e.run(f)
	if deref(fourth.InputHash) == deref(first.InputHash) || deref(fourth.ResultHash) == deref(first.ResultHash) {
		t.Error("dados diferentes têm de produzir hashes diferentes")
	}
}

// Isolamento por cliente: a execução de um cliente nunca enxerga registros de outro, e quem não tem
// o cliente na carteira recebe "inexistente" em tudo.
func TestClientIsolation(t *testing.T) {
	e := newEnv(t)
	a := dbtest.NewFixture(t, e.admin)
	b := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)

	// Mesmos identificadores e valores nos dois clientes; em B falta a movimentação.
	txA := e.seedTx(a, txSeed{ExternalID: "ISO-0001", Gross: "150.00", OccurredAt: day(10)})
	movA := e.seedMov(a, movSeed{Amount: "150.00", OccurredAt: day(10), Document: str("ISO-0001")})
	txB := e.seedTx(b, txSeed{ExternalID: "ISO-0001", Gross: "150.00", OccurredAt: day(10)})
	// Em A sobra uma movimentação que casaria perfeitamente com a transação de B.
	spare := e.seedMov(a, movSeed{Amount: "150.00", OccurredAt: day(10), Document: str("ISO-0001-B")})

	runB := e.run(b)
	if got := e.itemOf(b, KindTransaction, txB); got.Status != engine.StatusUnmatched || len(got.Candidates) != 0 {
		t.Fatalf("a transação de B usou registro de A: %s", got.Status)
	}
	if runB.Counts.Movements != 0 || runB.Counts.Transactions != 1 {
		t.Errorf("a execução de B carregou registros de A: %+v", runB.Counts)
	}
	if e.txStatus(txA) != "unreconciled" || e.movLink(movA) != nil || e.movLink(spare) != nil {
		t.Error("a execução de B alterou registros de A")
	}
	runA := e.run(a)
	itemA := e.itemOf(a, KindTransaction, txA)
	if itemA.Status != engine.StatusAutoReconciled || itemA.Movements[0].ID != movA {
		t.Fatalf("conciliação de A: %s", itemA.Status)
	}
	if e.txStatus(txB) != engine.StatusUnmatched {
		t.Error("a execução de A alterou registros de B")
	}
	if n := e.count(`
		SELECT count(*) FROM reconciliation_item_members m
		  LEFT JOIN transactions t ON t.id = m.transaction_id
		  LEFT JOIN financial_movements v ON v.id = m.movement_id
		 WHERE m.client_id IN ($1, $2) AND m.client_id IS DISTINCT FROM COALESCE(t.client_id, v.client_id)`,
		a.ClientID, b.ClientID); n != 0 {
		t.Errorf("%d membro(s) de resultado cruzando clientes", n)
	}

	// Escopo de B sobre objetos de A: tudo inexistente.
	scopeB := b.Scope()
	if _, err := e.service.GetRun(ctx, scopeB, runA.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("execução de A visível para B: %v", err)
	}
	if _, err := e.service.GetItem(ctx, scopeB, itemA.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("resultado de A visível para B: %v", err)
	}
	if _, err := e.service.History(ctx, scopeB, KindTransaction, txA); !errors.Is(err, ErrNotFound) {
		t.Errorf("histórico de A visível para B: %v", err)
	}
	if _, err := e.service.Candidates(ctx, scopeB, KindMovement, movA); !errors.Is(err, ErrNotFound) {
		t.Errorf("candidatos de A visíveis para B: %v", err)
	}
	for name, call := range map[string]func() error{
		"aprovar": func() error {
			_, _, err := e.service.Approve(ctx, scopeB, itemA.ID, nil, "Tentativa de fora do escopo.", RequestInfo{})
			return err
		},
		"rejeitar": func() error {
			_, _, err := e.service.Reject(ctx, scopeB, itemA.ID, nil, "Tentativa de fora do escopo.", RequestInfo{})
			return err
		},
		"desassociar": func() error {
			_, _, err := e.service.Unmatch(ctx, scopeB, itemA.ID, "Tentativa de fora do escopo.", RequestInfo{})
			return err
		},
	} {
		if err := call(); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s resultado de A com o escopo de B deveria ser inexistente: %v", name, err)
		}
	}
	if _, fields, err := e.service.CreateRun(ctx, scopeB, CreateRunRequest{ClientID: a.ClientID.String(),
		PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"}, RequestInfo{}); err != nil || len(fields) != 1 || fields[0].Code != "not_found" {
		t.Errorf("B não pode iniciar execução para A: %v %+v", err, fields)
	}
	if n := e.count(`SELECT count(*) FROM reconciliation_runs WHERE client_id = $1`, a.ClientID); n != 1 {
		t.Errorf("execuções de A: %d, esperado 1", n)
	}
	// Listagens com o escopo de B, mesmo pedindo o cliente A explicitamente, não trazem nada de A.
	items, _, err := e.service.ListItems(ctx, scopeB, ItemFilter{ClientID: &a.ClientID})
	if err != nil || len(items) != 0 {
		t.Errorf("listagem de resultados de A com o escopo de B: %d, erro %v", len(items), err)
	}
	runs, _, err := e.service.ListRuns(ctx, scopeB, RunFilter{})
	if err != nil || len(runs) != 1 || runs[0].ID != runB.ID {
		t.Errorf("B deveria ver só a própria execução: %d", len(runs))
	}
	summary, err := e.service.Summary(ctx, scopeB, SummaryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.Transactions) != 1 || summary.Transactions[0].Count != 1 || summary.Transactions[0].Status != engine.StatusUnmatched ||
		len(summary.Movements) != 0 {
		t.Errorf("resumo de B inclui dados de A: %+v / %+v", summary.Transactions, summary.Movements)
	}
	if itemA.ID == uuid.Nil || e.itemOf(a, KindTransaction, txA).ID != itemA.ID {
		t.Error("as tentativas de B alteraram o resultado de A")
	}
}

// Correspondência em grupo: 1:N e N:1 por identificador (automática quando a soma confere) e N:1 por
// soma de líquidos do mesmo dia de liquidação (sempre com ressalva, nunca automática).
func TestGroupMatching(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	one, two, three := int64(1), int64(2), int64(3)

	whole := e.seedTx(f, txSeed{ExternalID: "GRP-1N-0001", Gross: "900.00", OccurredAt: day(3)})
	p1 := e.seedMov(f, movSeed{Amount: "400.00", OccurredAt: day(3), Document: str("GRP-1N-0001"), Sequence: &one})
	p2 := e.seedMov(f, movSeed{Amount: "500.00", OccurredAt: day(4), Document: str("GRP-1N-0001"), Sequence: &two})

	ref := str("REPASSE-778811")
	s1 := e.seedTx(f, txSeed{Gross: "120.00", OccurredAt: day(6), Reference: ref, Sequence: &one})
	s2 := e.seedTx(f, txSeed{Gross: "80.00", OccurredAt: day(6), Reference: ref, Sequence: &two})
	payout := e.seedMov(f, movSeed{Amount: "200.00", OccurredAt: day(7), Description: "REPASSE REPASSE-778811"})

	c1 := e.seedTx(f, txSeed{Gross: "100.00", Net: str("97.00"), OccurredAt: day(12), SettledAt: dayPtr(20), Description: "Cartão A", Sequence: &one})
	c2 := e.seedTx(f, txSeed{Gross: "150.00", Net: str("145.50"), OccurredAt: day(13), SettledAt: dayPtr(20), Description: "Cartão B", Sequence: &two})
	c3 := e.seedTx(f, txSeed{Gross: "50.00", Net: str("48.50"), OccurredAt: day(14), SettledAt: dayPtr(20), Description: "Cartão C", Sequence: &three})
	settlement := e.seedMov(f, movSeed{Amount: "291.00", OccurredAt: day(20), Description: "LIQUIDACAO ADQUIRENTE"})

	run := e.run(f)
	item := e.itemOf(f, KindTransaction, whole)
	expectItem(t, item, engine.StatusAutoReconciled, engine.MatchExact, engine.ReasonGroupIdentifier)
	if item.Cardinality != "1:N" || len(item.Movements) != 2 || item.Movements[0].ID != p1 || item.Movements[1].ID != p2 ||
		deref(item.MovementAmount) != "900.000000" || deref(item.AmountDifference) != "0.000000" {
		t.Errorf("1:N por identificador: %s, %d movimentações, soma %s", item.Cardinality, len(item.Movements), deref(item.MovementAmount))
	}
	// 1:N: cada movimentação aponta para a única transação do resultado.
	if link := e.movLink(p2); link == nil || *link != whole {
		t.Error("as partes de um 1:N deveriam apontar para a transação")
	}

	item = e.itemOf(f, KindMovement, payout)
	expectItem(t, item, engine.StatusAutoReconciled, engine.MatchExact, engine.ReasonGroupIdentifier)
	if item.Cardinality != "N:1" || len(item.Transactions) != 2 || item.Transactions[0].ID != s1 || item.Transactions[1].ID != s2 ||
		deref(item.TransactionAmount) != "200.000000" {
		t.Errorf("N:1 por identificador: %s, %d transações", item.Cardinality, len(item.Transactions))
	}
	if e.txStatus(s1) != engine.StatusAutoReconciled || e.txStatus(s2) != engine.StatusAutoReconciled || e.movLink(payout) != nil {
		t.Errorf("N:1: estados %s/%s", e.txStatus(s1), e.txStatus(s2))
	}

	item = e.itemOf(f, KindMovement, settlement)
	expectItem(t, item, engine.StatusReconciledWithRemarks, engine.MatchApproximate, engine.ReasonGroupSum)
	if item.Cardinality != "N:1" || len(item.Transactions) != 3 || deref(item.AmountBasis) != "net" ||
		deref(item.TransactionAmount) != "291.000000" || item.ReviewState != ReviewPending {
		t.Errorf("N:1 por soma: %s, %d transações, base %s, soma %s", item.Cardinality, len(item.Transactions),
			deref(item.AmountBasis), deref(item.TransactionAmount))
	}
	got := map[uuid.UUID]string{}
	for _, r := range item.Transactions {
		got[r.ID] = deref(r.MemberAmount)
	}
	if got[c1] != "97.000000" || got[c2] != "145.500000" || got[c3] != "48.500000" {
		t.Errorf("valores dos membros: %v", got)
	}
	if run.Counts.AutoReconciled != 2 || run.Counts.ReconciledWithRemarks != 1 || run.Counts.Items != 3 {
		t.Errorf("contagens: %+v", run.Counts)
	}
}

// Ciclo de vida da execução como tarefa de fila: validação, enfileiramento, falha com nova
// tentativa, falha definitiva e execução presa.
func TestRunLifecycleAsQueueJob(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)
	scope := f.Scope()
	e.seedTx(f, txSeed{Gross: "10.00", OccurredAt: day(10)})

	for name, c := range map[string]struct {
		req   CreateRunRequest
		field string
		code  string
	}{
		"sem cliente":       {CreateRunRequest{PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"}, "client_id", "required"},
		"cliente inválido":  {CreateRunRequest{ClientID: "x", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"}, "client_id", "invalid_uuid"},
		"data inválida":     {CreateRunRequest{ClientID: f.ClientID.String(), PeriodStart: "01/03/2026", PeriodEnd: "2026-03-31"}, "period_start", "invalid_date"},
		"período invertido": {CreateRunRequest{ClientID: f.ClientID.String(), PeriodStart: "2026-03-31", PeriodEnd: "2026-03-01"}, "period_end", "before_period_start"},
		"período longo":     {CreateRunRequest{ClientID: f.ClientID.String(), PeriodStart: "2025-01-01", PeriodEnd: "2026-03-01"}, "period_end", "period_too_long"},
		"conta de outro":    {CreateRunRequest{ClientID: f.ClientID.String(), FinancialAccountID: uuid.NewString(), PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"}, "financial_account_id", "not_found"},
		"empresa de outro":  {CreateRunRequest{ClientID: f.ClientID.String(), CompanyID: uuid.NewString(), PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"}, "company_id", "not_found"},
	} {
		_, fields, err := e.service.CreateRun(ctx, scope, c.req, RequestInfo{})
		if err != nil || len(fields) != 1 || fields[0].Field != c.field || fields[0].Code != c.code {
			t.Errorf("%s: esperado %s/%s, veio %+v (erro %v)", name, c.field, c.code, fields, err)
		}
	}
	if len(e.queue.enqueued) != 0 || e.count(`SELECT count(*) FROM reconciliation_runs WHERE client_id = $1`, f.ClientID) != 0 {
		t.Fatal("pedido inválido não pode criar execução nem tarefa")
	}

	run, fields, err := e.service.CreateRun(ctx, scope, CreateRunRequest{ClientID: f.ClientID.String(),
		CompanyID: f.CompanyID.String(), FinancialAccountID: f.AccountID.String(),
		PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"}, RequestInfo{RequestID: "req-run"})
	if err != nil || len(fields) > 0 {
		t.Fatalf("criação falhou: %v %+v", err, fields)
	}
	if run.RequestedBy.ID != f.UserID || run.EngineVersion != engine.Version || run.Counts != nil || run.DurationMs != nil ||
		run.PeriodStart != "2026-03-01" || run.PeriodEnd != "2026-03-31" || run.AccountName == nil {
		t.Errorf("execução criada: %+v", run)
	}
	if len(e.queue.enqueued) != 1 || len(e.queue.notified) != 1 || e.queue.notified[0] != QueueName {
		t.Fatalf("a execução deveria enfileirar uma tarefa e avisar o worker: %+v / %v", e.queue.enqueued, e.queue.notified)
	}
	task := e.queue.enqueued[0]
	if task.Queue != QueueName || task.Type != TaskType || task.Key != TaskType+":"+run.ID.String() ||
		task.ClientID == nil || *task.ClientID != f.ClientID {
		t.Errorf("tarefa enfileirada: %+v", task)
	}
	payload, _ := json.Marshal(task.Payload)

	// Payload ilegível ou de execução inexistente: nada a repetir.
	if err := e.service.HandleJob(ctx, json.RawMessage(`{"run_id":`), 1, 3); err != nil {
		t.Errorf("payload ilegível não deve gerar nova tentativa: %v", err)
	}
	if err := e.service.HandleJob(ctx, json.RawMessage(`{"run_id":"`+uuid.NewString()+`"}`), 1, 3); err != nil {
		t.Errorf("execução inexistente não deve gerar nova tentativa: %v", err)
	}

	// Falha com nova tentativa: o ruleset congelado foi corrompido; a execução volta para a fila.
	var saved string
	if err := e.admin.QueryRow(context.Background(), `SELECT ruleset::text FROM reconciliation_runs WHERE id = $1`, run.ID).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	if _, err := e.admin.Exec(context.Background(), `UPDATE reconciliation_runs SET ruleset = '{"version":"1.0.0"}' WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.service.HandleJob(ctx, payload, 1, 3); err == nil {
		t.Fatal("ruleset inválido deveria falhar a execução")
	}
	retrying, _ := e.service.GetRun(ctx, scope, run.ID)
	if retrying.Status != RunQueued || retrying.FailureReason == nil || retrying.FinishedAt != nil || retrying.Counts != nil {
		t.Errorf("enquanto há nova tentativa a execução volta para a fila com o motivo: %s %v", retrying.Status, retrying.FailureReason)
	}
	if strings.Contains(deref(retrying.FailureReason), "ruleset") {
		t.Errorf("o motivo exposto não deve carregar detalhe interno: %q", deref(retrying.FailureReason))
	}
	// A execução falha por inteiro: nenhum resultado parcial fica gravado.
	if n := e.count(`SELECT count(*) FROM reconciliation_items WHERE client_id = $1`, f.ClientID); n != 0 {
		t.Errorf("execução que falhou deixou %d resultado(s) parcial(is)", n)
	}
	// Corrigido o problema, a tentativa seguinte conclui.
	if _, err := e.admin.Exec(context.Background(), `UPDATE reconciliation_runs SET ruleset = $2::jsonb WHERE id = $1`, run.ID, saved); err != nil {
		t.Fatal(err)
	}
	if err := e.service.HandleJob(ctx, payload, 2, 3); err != nil {
		t.Fatalf("a segunda tentativa deveria concluir: %v", err)
	}
	done, _ := e.service.GetRun(ctx, scope, run.ID)
	if done.Status != RunCompleted || done.FailureReason != nil || done.Counts == nil || done.Counts.Unmatched != 1 ||
		done.StartedAt == nil || done.FinishedAt == nil || done.DurationMs == nil {
		t.Fatalf("execução concluída: %s %+v", done.Status, done.Counts)
	}
	// Entrega repetida da mesma tarefa: nada é refeito.
	if err := e.service.HandleJob(ctx, payload, 3, 3); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM reconciliation_items WHERE client_id = $1`, f.ClientID); n != 1 {
		t.Errorf("entrega repetida refez a execução: %d resultado(s)", n)
	}

	// Falha definitiva: última tentativa.
	broken, _, err := e.service.CreateRun(ctx, scope, CreateRunRequest{ClientID: f.ClientID.String(),
		PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"}, RequestInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.admin.Exec(context.Background(), `UPDATE reconciliation_runs SET ruleset = '{"version":"1.0.0"}' WHERE id = $1`, broken.ID); err != nil {
		t.Fatal(err)
	}
	brokenPayload, _ := json.Marshal(map[string]string{"run_id": broken.ID.String()})
	if err := e.service.HandleJob(ctx, brokenPayload, 3, 3); err == nil {
		t.Fatal("esperava erro na última tentativa")
	}
	failed, _ := e.service.GetRun(ctx, scope, broken.ID)
	if failed.Status != RunFailed || failed.FailureReason == nil || failed.FinishedAt == nil || failed.Counts != nil {
		t.Errorf("falha definitiva: %s %v", failed.Status, failed.FailureReason)
	}
	if n := e.count(`SELECT count(*) FROM activity_logs WHERE client_id = $1 AND action = 'reconciliation.run_failed' AND entity_id = $2`,
		f.ClientID, broken.ID.String()); n != 1 {
		t.Errorf("falha definitiva deveria ir para a trilha: %d", n)
	}
	// O resultado vigente da execução boa continua intacto.
	if n := e.count(`SELECT count(*) FROM reconciliation_items WHERE client_id = $1 AND active`, f.ClientID); n != 1 {
		t.Errorf("a falha alterou resultados vigentes: %d", n)
	}

	// Execução presa: a tarefa não existe mais; a rotina a encerra como falha.
	stuck, _, err := e.service.CreateRun(ctx, scope, CreateRunRequest{ClientID: f.ClientID.String(),
		PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"}, RequestInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := e.service.reconcileStuck(ctx, []uuid.UUID{stuck.ID}, time.Hour); err != nil || n != 0 {
		t.Errorf("execução recém-criada está dentro da carência: %d %v", n, err)
	}
	if n, err := e.service.reconcileStuck(ctx, []uuid.UUID{stuck.ID, done.ID}, 0); err != nil || n != 1 {
		t.Errorf("a rotina deveria encerrar só a execução presa: %d %v", n, err)
	}
	gone, _ := e.service.GetRun(ctx, scope, stuck.ID)
	if gone.Status != RunFailed || gone.FailureReason == nil {
		t.Errorf("execução presa: %s", gone.Status)
	}

	// Listagem com cursor: três execuções, uma por página, da mais recente para a mais antiga.
	var listed []uuid.UUID
	cursor := ""
	for {
		page, next, err := e.service.ListRuns(ctx, scope, RunFilter{ClientID: &f.ClientID, Limit: 1, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range page {
			listed = append(listed, r.ID)
		}
		if !next.HasMore {
			break
		}
		cursor = next.NextCursor
	}
	if len(listed) != 3 || listed[0] != stuck.ID || listed[2] != run.ID {
		t.Errorf("listagem das execuções: %v", listed)
	}
	if only, _, _ := e.service.ListRuns(ctx, scope, RunFilter{Status: RunCompleted}); len(only) != 1 || only[0].ID != run.ID {
		t.Errorf("filtro por estado: %d", len(only))
	}
	if _, _, err := e.service.ListRuns(ctx, scope, RunFilter{Cursor: "não-é-cursor"}); !errors.Is(err, errInvalidCursor) {
		t.Errorf("cursor inválido: %v", err)
	}
}

// Escopo e período da execução: só os registros do período recebem resultado; os da margem servem
// de contraparte; conta fora do escopo fica intocada.
func TestRunScopeAndPeriod(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	other := e.secondAccount(f)
	april := func(d int) time.Time { return time.Date(2026, 4, d, 15, 0, 0, 0, time.UTC) }

	// Venda em 31/03 creditada em 02/04: a movimentação está fora do período, mas dentro da margem.
	edge := e.seedTx(f, txSeed{ExternalID: "EDGE-0001", Gross: "640.00", OccurredAt: day(31)})
	edgeMov := e.seedMov(f, movSeed{Amount: "640.00", OccurredAt: april(2), Document: str("EDGE-0001")})
	// Movimentação de abril sem par: fora do período, não recebe resultado de ausência.
	aprilOnly := e.seedMov(f, movSeed{Amount: "55.00", OccurredAt: april(3), Description: "TARIFA ABRIL"})
	// Outra conta: fora do escopo quando a execução é por conta.
	elsewhere := e.seedMov(f, movSeed{Amount: "77.00", OccurredAt: day(10), Description: "OUTRA CONTA", AccountID: &other})

	run := e.runScoped(f, CreateRunRequest{ClientID: f.ClientID.String(), FinancialAccountID: f.AccountID.String(),
		PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"})
	item := e.itemOf(f, KindTransaction, edge)
	if item.Status != engine.StatusAutoReconciled || item.Movements[0].ID != edgeMov {
		t.Errorf("a transação do último dia deveria achar o crédito na margem: %s", item.Status)
	}
	e.noActiveItem(f, KindMovement, aprilOnly)
	e.noActiveItem(f, KindMovement, elsewhere)
	if run.Counts.Items != 1 || run.Counts.Unmatched != 0 {
		t.Errorf("contagens: %+v", run.Counts)
	}
	// A execução de abril não desfaz o par que cruza o período (um dos membros é primário, ambos carregados):
	// ela o refaz de forma idêntica, e dá resultado à movimentação que estava só na margem.
	second := e.runScoped(f, CreateRunRequest{ClientID: f.ClientID.String(), PeriodStart: "2026-04-01", PeriodEnd: "2026-04-30"})
	if got := e.itemOf(f, KindTransaction, edge); got.Status != engine.StatusAutoReconciled || got.Movements[0].ID != edgeMov {
		t.Errorf("o par que cruza o período deveria continuar conciliado: %s", got.Status)
	}
	if got := e.itemOf(f, KindMovement, aprilOnly); got.Status != engine.StatusUnmatched {
		t.Errorf("a movimentação de abril deveria ficar sem correspondência: %s", got.Status)
	}
	e.noActiveItem(f, KindMovement, elsewhere)
	if second.Counts.Items != 2 {
		t.Errorf("contagens de abril: %+v", second.Counts)
	}
}

// Resumo por estado: por moeda, nunca somando moedas diferentes; "unreconciled" é o que nenhuma
// execução alcançou.
func TestSummaryByStatusNeverSumsCurrencies(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)
	e.seedTx(f, txSeed{ExternalID: "SUM-0001", Gross: "100.00", OccurredAt: day(10)})
	e.seedMov(f, movSeed{Amount: "100.00", OccurredAt: day(10), Document: str("SUM-0001")})
	e.seedTx(f, txSeed{ExternalID: "SUM-0002", Gross: "250.50", OccurredAt: day(11)})
	e.seedMov(f, movSeed{Amount: "250.50", OccurredAt: day(11), Document: str("SUM-0002")})
	e.seedTx(f, txSeed{Gross: "70.00", Currency: "USD", OccurredAt: day(12), Description: "Invoice 1"})
	e.seedTx(f, txSeed{Gross: "30.25", Currency: "USD", OccurredAt: day(13), Description: "Invoice 2"})
	e.seedMov(f, movSeed{Amount: "999.99", Currency: "USD", OccurredAt: day(14), Description: "WIRE"})

	find := func(list []StatusTotal, status, currency string) *StatusTotal {
		for i := range list {
			if list[i].Status == status && list[i].Currency == currency {
				return &list[i]
			}
		}
		return nil
	}
	before, err := e.service.Summary(ctx, f.Scope(), SummaryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if got := find(before.Transactions, "unreconciled", "BRL"); got == nil || got.Count != 2 || got.Amount != "350.500000" {
		t.Errorf("antes da execução, BRL não conciliado: %+v", got)
	}
	if got := find(before.Transactions, "unreconciled", "USD"); got == nil || got.Count != 2 || got.Amount != "100.250000" {
		t.Errorf("antes da execução, USD não conciliado: %+v", got)
	}
	if before.ReviewPending != 0 {
		t.Errorf("fila antes da execução: %d", before.ReviewPending)
	}

	e.run(f)
	after, err := e.service.Summary(ctx, f.Scope(), SummaryFilter{ClientID: &f.ClientID})
	if err != nil {
		t.Fatal(err)
	}
	if got := find(after.Transactions, engine.StatusAutoReconciled, "BRL"); got == nil || got.Count != 2 || got.Amount != "350.500000" {
		t.Errorf("BRL conciliado: %+v", got)
	}
	if got := find(after.Transactions, engine.StatusUnmatched, "USD"); got == nil || got.Count != 2 || got.Amount != "100.250000" {
		t.Errorf("USD sem correspondência: %+v", got)
	}
	if len(after.Transactions) != 2 {
		t.Errorf("uma linha por estado e moeda, sem total geral: %+v", after.Transactions)
	}
	if got := find(after.Movements, engine.StatusAutoReconciled, "BRL"); got == nil || got.Count != 2 || got.Amount != "350.500000" {
		t.Errorf("movimentações BRL: %+v", got)
	}
	if got := find(after.Movements, engine.StatusUnmatched, "USD"); got == nil || got.Count != 1 || got.Amount != "999.990000" {
		t.Errorf("movimentações USD: %+v", got)
	}
	if len(after.Accounts) != 2 {
		t.Fatalf("por conta: uma linha por conta, estado e moeda: %+v", after.Accounts)
	}
	for _, row := range after.Accounts {
		if row.FinancialAccountID != f.AccountID || row.AccountName == "" {
			t.Errorf("linha por conta: %+v", row)
		}
	}
	// Filtro por período (data do fato, no fuso da instância).
	from := time.Date(2026, 3, 11, 0, 0, 0, 0, time.FixedZone("BRT", -3*3600))
	to := from.AddDate(0, 0, 1)
	sliced, err := e.service.Summary(ctx, f.Scope(), SummaryFilter{From: &from, To: &to})
	if err != nil {
		t.Fatal(err)
	}
	if len(sliced.Transactions) != 1 || sliced.Transactions[0].Amount != "250.500000" || len(sliced.Movements) != 1 {
		t.Errorf("resumo do dia 11: %+v", sliced.Transactions)
	}
}

// Volume: alguns milhares de registros de cada lado, com o tempo medido. O motor trabalha por janelas
// de moeda, sentido e valor (busca binária) e por índice de identificador; o carregamento usa os
// índices de 0018. Quadrático ingênuo seriam 9 milhões de pares.
func TestVolumeFewThousandRecordsEachSide(t *testing.T) {
	if testing.Short() {
		t.Skip("teste de volume ignorado em modo curto")
	}
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	const n = 3000
	raw := e.seedRaw(f.ClientID, "transaction")
	rawMov := e.seedRaw(f.ClientID, "bank_movement")
	// Valores todos distintos (passo de 0,37, maior que a tolerância relativa no topo da faixa), espalhados
	// em 28 dias. Metade com identificador (correspondência exata), metade sem (aproximada por valor,
	// data, conta e descrição).
	if _, err := e.admin.Exec(context.Background(), `
		INSERT INTO transactions (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, raw_record_id, direction, kind, gross_amount, currency, occurred_at,
		        competence_date, description, status, idempotency_key, source_sequence)
		SELECT $1, $2, $3, 'file', 'file:vendas',
		       CASE WHEN i % 2 = 0 THEN 'id:VOL-' || lpad(i::text, 6, '0') ELSE 'h:' || md5(i::text) || '#1' END,
		       $4, 'inflow', 'sale', 100 + i * 0.37, 'BRL',
		       timestamptz '2026-03-01 15:00:00+00' + make_interval(days => i % 28),
		       date '2026-03-01' + (i % 28), 'VENDA LOTE ' || i, 'settled', gen_random_uuid()::text, i
		  FROM generate_series(1, $5) AS i`, f.ClientID, f.CompanyID, f.AccountID, raw, n); err != nil {
		t.Fatalf("carga de transações: %v", err)
	}
	if _, err := e.admin.Exec(context.Background(), `
		INSERT INTO financial_movements (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, direction, amount, currency, occurred_at, description, document_number,
		        raw_record_id, idempotency_key, source_sequence)
		SELECT $1, $2, $3, 'file', 'file:extrato', 'h:' || md5('m' || i::text) || '#1', 'inflow', 100 + i * 0.37, 'BRL',
		       timestamptz '2026-03-01 15:00:00+00' + make_interval(days => i % 28),
		       'VENDA LOTE ' || i, CASE WHEN i % 2 = 0 THEN 'VOL-' || lpad(i::text, 6, '0') END,
		       $4, gen_random_uuid()::text, i
		  FROM generate_series(1, $5) AS i`, f.ClientID, f.CompanyID, f.AccountID, rawMov, n); err != nil {
		t.Fatalf("carga de movimentações: %v", err)
	}

	began := time.Now()
	run := e.run(f)
	elapsed := time.Since(began)
	t.Logf("volume: %d transações × %d movimentações conciliadas em %s (duration_ms gravado: %d)", n, n, elapsed.Round(time.Millisecond), *run.DurationMs)

	if run.Counts.Transactions != n || run.Counts.Movements != n || run.Counts.AutoReconciled != n || run.Counts.Items != n {
		t.Fatalf("contagens: %+v", run.Counts)
	}
	if got := e.count(`SELECT count(*) FROM transactions WHERE client_id = $1 AND reconciliation_status = 'auto_reconciled'`, f.ClientID); got != n {
		t.Errorf("transações conciliadas: %d", got)
	}
	if got := e.count(`SELECT count(*) FROM financial_movements WHERE client_id = $1 AND transaction_id IS NOT NULL`, f.ClientID); got != n {
		t.Errorf("movimentações vinculadas: %d", got)
	}
	if got := e.count(`SELECT count(*) FROM reconciliation_items WHERE client_id = $1 AND match_type = 'exact'`, f.ClientID); got != n/2 {
		t.Errorf("correspondências exatas: %d, esperado %d", got, n/2)
	}
	// Cada par é o par certo: mesmo valor dos dois lados.
	if got := e.count(`
		SELECT count(*) FROM financial_movements m JOIN transactions t ON t.id = m.transaction_id
		 WHERE m.client_id = $1 AND m.amount <> t.gross_amount`, f.ClientID); got != 0 {
		t.Errorf("%d par(es) trocado(s)", got)
	}
	if elapsed > 60*time.Second {
		t.Errorf("a execução levou %s; o limite deste teste é 60s", elapsed)
	}
	// Reexecução em volume: mesmo resultado.
	again := e.run(f)
	if deref(again.ResultHash) != deref(run.ResultHash) || again.Counts.Superseded != n {
		t.Errorf("reexecução em volume: hash %s × %s, substituídos %d", deref(again.ResultHash), deref(run.ResultHash), again.Counts.Superseded)
	}
}

// Transação excluída ou cancelada depois de conciliada: a execução seguinte encerra o resultado (com
// histórico) e libera a movimentação, que volta a ser avaliada.
func TestDeletedOrCanceledTransactionReleasesItsMatch(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	gone := e.seedTx(f, txSeed{ExternalID: "GONE-0001", Gross: "150.00", OccurredAt: day(10)})
	goneMov := e.seedMov(f, movSeed{Amount: "150.00", OccurredAt: day(10), Document: str("GONE-0001")})
	canceled := e.seedTx(f, txSeed{ExternalID: "GONE-0002", Gross: "260.00", OccurredAt: day(11)})
	canceledMov := e.seedMov(f, movSeed{Amount: "260.00", OccurredAt: day(11), Document: str("GONE-0002")})
	kept := e.seedTx(f, txSeed{ExternalID: "GONE-0003", Gross: "370.00", OccurredAt: day(12)})

	first := e.run(f)
	old := e.itemOf(f, KindTransaction, gone)
	if first.Counts.AutoReconciled != 2 || e.movLink(goneMov) == nil {
		t.Fatalf("cenário inicial: %+v", first.Counts)
	}
	// Uma pessoa aprova nada aqui; a exclusão e o cancelamento acontecem no razão (Fase 4).
	if _, err := e.admin.Exec(context.Background(), `UPDATE transactions SET deleted_at = now() WHERE id = $1`, gone); err != nil {
		t.Fatal(err)
	}
	if _, err := e.admin.Exec(context.Background(), `UPDATE transactions SET status = 'canceled' WHERE id = $1`, canceled); err != nil {
		t.Fatal(err)
	}

	second := e.run(f)
	for _, mov := range []uuid.UUID{goneMov, canceledMov} {
		item := e.itemOf(f, KindMovement, mov)
		if item.Status != engine.StatusUnmatched || item.ReasonCode != engine.ReasonMissingTransaction || e.movLink(mov) != nil {
			t.Errorf("a movimentação deveria voltar a ficar sem correspondência: %s", item.Status)
		}
	}
	e.noActiveItem(f, KindTransaction, gone)
	e.noActiveItem(f, KindTransaction, canceled)
	ended, err := e.service.GetItem(ctxT(t), f.Scope(), old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ended.Active || deref(ended.EndKind) != EndSuperseded || ended.SupersededByRunID == nil || *ended.SupersededByRunID != second.ID ||
		!strings.Contains(deref(ended.EndReason), "excluída ou cancelada") {
		t.Errorf("o resultado antigo deveria ficar no histórico com o motivo: %v %q", ended.EndKind, deref(ended.EndReason))
	}
	if e.txStatus(canceled) != "unreconciled" || e.txStatus(kept) != engine.StatusUnmatched {
		t.Errorf("estados: %s / %s", e.txStatus(canceled), e.txStatus(kept))
	}
	if second.Counts.Unmatched != 3 || second.Counts.Transactions != 1 {
		t.Errorf("contagens: %+v", second.Counts)
	}
}
