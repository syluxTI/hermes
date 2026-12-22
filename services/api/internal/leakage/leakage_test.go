package leakage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/audits/audittest"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

const (
	periodStart = "2026-01-01"
	periodEnd   = "2026-06-30"
)

var info = RequestInfo{RequestID: "teste"}

type env struct {
	*audittest.Env
	svc *Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	base := audittest.New(t)
	svc := NewService(base.App, base.Settings, base.Queue)
	svc.now = func() time.Time { return time.Date(2026, 9, 1, 15, 0, 0, 0, time.UTC) }
	return &env{Env: base, svc: svc}
}

func p(v string) *string { return &v }

// run pede e executa uma detecção para o período de teste e devolve a execução concluída.
func (e *env) run(f dbtest.Fixture) *Run {
	e.T.Helper()
	ctx := audittest.Ctx(e.T)
	run, fields, err := e.svc.CreateRun(ctx, f.Scope(), CreateRunRequest{ClientID: f.ClientID.String(),
		PeriodStart: periodStart, PeriodEnd: periodEnd}, info)
	if err != nil || len(fields) > 0 {
		e.T.Fatalf("pedido de detecção falhou: %v %+v", err, fields)
	}
	if err := e.svc.Execute(ctx, run.ID); err != nil {
		e.T.Fatalf("detecção falhou: %v", err)
	}
	done, err := e.svc.GetRun(ctx, f.Scope(), run.ID)
	if err != nil || done.Status != RunCompleted {
		e.T.Fatalf("execução não concluída: %v %+v", err, done)
	}
	return done
}

func (e *env) findings(f dbtest.Fixture, filter Filter) []Finding {
	e.T.Helper()
	filter.Limit = 200
	list, _, err := e.svc.ListFindings(audittest.Ctx(e.T), f.Scope(), filter)
	if err != nil {
		e.T.Fatal(err)
	}
	return list
}

func detectorRuns(t *testing.T, run *Run) map[string]DetectorRun {
	t.Helper()
	var list []DetectorRun
	if err := json.Unmarshal(run.Detectors, &list); err != nil {
		t.Fatal(err)
	}
	out := map[string]DetectorRun{}
	for _, d := range list {
		out[d.Key] = d
	}
	return out
}

func same(t *testing.T, what string, got *string, want string) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: esperado %s, veio nulo", what, want)
	}
	if !decimal.RequireFromString(*got).Equal(decimal.RequireFromString(want)) {
		t.Fatalf("%s: esperado %s, veio %s", what, want, *got)
	}
}

func ruleCode(err error) string {
	var r *RuleError
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

func conflictCode(err error) string {
	var c *ConflictError
	if errors.As(err, &c) {
		return c.Code
	}
	return ""
}

func (e *env) promote(f dbtest.Fixture, id uuid.UUID, req PromoteRequest) *FindingDetail {
	e.T.Helper()
	if req.Justification == "" {
		req.Justification = "Conferido com o extrato e o contrato."
	}
	d, fields, err := e.svc.Promote(audittest.Ctx(e.T), f.Scope(), id, req, info)
	if err != nil || len(fields) > 0 {
		e.T.Fatalf("mudança de estágio para %s falhou: %v %+v", req.TargetStage, err, fields)
	}
	return d
}

// BR-060: os treze detectores são identificados, versionados e declaram método e limitações.
func TestBR060_ThirteenDetectorsIdentifiedAndVersioned(t *testing.T) {
	want := []string{"sale_without_receipt", "partial_receipt", "excess_fee", "duplicate_charge", "missing_refund",
		"unidentified_payment", "withheld_amount", "settlement_divergence", "inconsistent_advance", "recurring_tariff",
		"unclassified_expense", "charge_after_termination", "unregistered_revenue"}
	if len(Detectors) != 13 {
		t.Fatalf("são treze detectores, há %d", len(Detectors))
	}
	seen := map[string]bool{}
	for _, d := range Detectors {
		if seen[d.Key] {
			t.Fatalf("detector repetido: %s", d.Key)
		}
		seen[d.Key] = true
		if d.Version == "" || d.Label == "" || d.Method == "" || d.Limitations == "" || d.Description == "" || d.detect == nil {
			t.Fatalf("detector %s incompleto", d.Key)
		}
	}
	for _, key := range want {
		if !seen[key] {
			t.Fatalf("falta o detector %s", key)
		}
	}
	// A execução grava a versão de cada detector, e o banco só aceita os treze.
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.Admin)
	e.Tx(f, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "other", Gross: "10.00"})
	run := e.run(f)
	runs := detectorRuns(t, run)
	if len(runs) != 13 {
		t.Fatalf("a execução registra os treze detectores: %d", len(runs))
	}
	for key, d := range runs {
		if d.Version != detectorByKey(key).Version {
			t.Fatalf("versão do detector %s não registrada", key)
		}
	}
	if !strings.Contains(string(run.Ruleset), `"detector_versions"`) || run.EngineVersion != EngineVersion {
		t.Fatalf("parâmetros e versões congelados na execução: %s", run.Ruleset)
	}
	found := e.findings(f, Filter{})
	if len(found) != 1 || found[0].DetectorVersion != "1.0.0" {
		t.Fatalf("achado com versão do detector: %+v", found)
	}
	_, err := e.Admin.Exec(context.Background(), `UPDATE leakage_findings SET detector_key = 'detector_inventado' WHERE id = $1`, found[0].ID)
	if err == nil {
		t.Fatal("o banco aceitou detector fora dos treze")
	}
}

type scenario struct {
	// seed monta o caso positivo e os negativos; devolve o valor esperado do único achado e se é estimativa.
	seed     func(e *env, f dbtest.Fixture) (amount string, estimate bool)
	requires string
}

// BR-060: cada detector é testado isoladamente — um cliente novo por detector, com casos que ele deve
// apontar e casos vizinhos que não deve.
func TestBR060_EachDetectorInIsolation(t *testing.T) {
	one := func(id uuid.UUID) []uuid.UUID { return []uuid.UUID{id} }
	scenarios := map[string]scenario{
		"sale_without_receipt": {requires: requiresReconciliation, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			e.ReconRun(f, periodStart, periodEnd)
			e.Tx(f, audittest.Tx{Day: "2026-03-10", Gross: "1000.00", Net: p("970.00"), Recon: "unmatched"})
			e.Tx(f, audittest.Tx{Day: "2026-03-10", Gross: "500.00", Net: p("480.00"), Recon: "auto_reconciled"}) // recebida
			e.Tx(f, audittest.Tx{Day: "2026-03-10", Gross: "300.00", Recon: "unmatched", Status: "canceled"})     // cancelada
			e.Tx(f, audittest.Tx{Day: "2026-08-20", Gross: "700.00", Recon: "unmatched"})                         // fora do período
			return "970.00", false
		}},
		"partial_receipt": {requires: requiresReconciliation, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			run := e.ReconRun(f, periodStart, periodEnd)
			tx := e.Tx(f, audittest.Tx{Day: "2026-03-10", Gross: "1000.00", Recon: "divergent"})
			mov := e.Mov(f, audittest.Mov{Day: "2026-03-12", Amount: "600.00"})
			e.ReconItem(f, run, audittest.ReconItem{Status: "divergent", TxAmount: p("1000.00"), MovAmount: p("600.00"),
				Basis: p("gross"), TxIDs: one(tx), MovIDs: one(mov)})
			// Recebimento a maior não é perda.
			tx2 := e.Tx(f, audittest.Tx{Day: "2026-03-11", Gross: "100.00", Recon: "divergent"})
			mov2 := e.Mov(f, audittest.Mov{Day: "2026-03-12", Amount: "130.00"})
			e.ReconItem(f, run, audittest.ReconItem{Status: "divergent", TxAmount: p("100.00"), MovAmount: p("130.00"),
				Basis: p("gross"), TxIDs: one(tx2), MovIDs: one(mov2)})
			return "400.00", false
		}},
		"settlement_divergence": {requires: requiresReconciliation, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			run := e.ReconRun(f, periodStart, periodEnd)
			tx := e.Tx(f, audittest.Tx{Day: "2026-03-10", Gross: "1000.00", Net: p("970.00"), Fee: p("30.00"), Tax: p("0"), Discount: p("0"), Recon: "divergent"})
			mov := e.Mov(f, audittest.Mov{Day: "2026-03-12", Amount: "950.00"})
			e.ReconItem(f, run, audittest.ReconItem{Status: "divergent", TxAmount: p("970.00"), MovAmount: p("950.00"),
				Basis: p("net"), TxIDs: one(tx), MovIDs: one(mov)})
			return "20.00", false
		}},
		"duplicate_charge": {requires: requiresReconciliation, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			run := e.ReconRun(f, periodStart, periodEnd)
			original := e.Tx(f, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "payment", Gross: "250.00", Name: p("Fornecedor X")})
			dup := e.Tx(f, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "payment", Gross: "250.00", Name: p("Fornecedor X"), Recon: "duplicate"})
			e.ReconItem(f, run, audittest.ReconItem{Status: "duplicate", TxIDs: one(dup), DuplicateTx: &original})
			// Venda duplicada (entrada) não é cobrança duplicada.
			sale := e.Tx(f, audittest.Tx{Day: "2026-03-11", Gross: "80.00", Recon: "auto_reconciled"})
			saleDup := e.Tx(f, audittest.Tx{Day: "2026-03-11", Gross: "80.00", Recon: "duplicate"})
			e.ReconItem(f, run, audittest.ReconItem{Status: "duplicate", TxIDs: one(saleDup), DuplicateTx: &sale})
			return "250.00", false
		}},
		"unidentified_payment": {requires: requiresReconciliation, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			run := e.ReconRun(f, periodStart, periodEnd)
			mov := e.Mov(f, audittest.Mov{Day: "2026-03-10", Direction: "outflow", Amount: "123.45", Description: "PIX ENVIADO"})
			e.ReconItem(f, run, audittest.ReconItem{Status: "unmatched", MovIDs: one(mov)})
			e.Mov(f, audittest.Mov{Day: "2026-03-11", Direction: "outflow", Amount: "55.00", Description: "PIX ENVIADO"}) // não conciliada ainda
			return "123.45", false
		}},
		"unregistered_revenue": {requires: requiresReconciliation, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			run := e.ReconRun(f, periodStart, periodEnd)
			mov := e.Mov(f, audittest.Mov{Day: "2026-03-10", Amount: "321.00", Description: "TED RECEBIDA"})
			e.ReconItem(f, run, audittest.ReconItem{Status: "unmatched", MovIDs: one(mov)})
			return "321.00", false
		}},
		"missing_refund": {requires: requiresLedger, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			e.Tx(f, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "payment", Status: "refunded", Gross: "400.00", Reference: p("PED-1")})
			// Estornado e com o crédito do estorno localizado pela referência.
			e.Tx(f, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "payment", Status: "refunded", Gross: "90.00", Reference: p("PED-2")})
			e.Tx(f, audittest.Tx{Day: "2026-03-15", Kind: "refund", Gross: "90.00", Reference: p("PED-2")})
			return "400.00", false
		}},
		"withheld_amount": {requires: requiresLedger, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			e.Tx(f, audittest.Tx{Day: "2026-03-10", Gross: "1000.00", Fee: p("30.00"), Tax: p("0"), Discount: p("0"), Net: p("950.00")})
			e.Tx(f, audittest.Tx{Day: "2026-03-11", Gross: "1000.00", Fee: p("30.00"), Tax: p("0"), Discount: p("0"), Net: p("970.00")}) // fecha
			e.Tx(f, audittest.Tx{Day: "2026-03-12", Gross: "1000.00", Net: p("900.00")})                                                 // taxa desconhecida: não há como afirmar
			return "20.00", false
		}},
		"inconsistent_advance": {requires: requiresLedger, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			e.Tx(f, audittest.Tx{Day: "2026-03-10", Kind: "advance", Gross: "1000.00", Fee: p("50.00"), Net: p("900.00")})
			e.Tx(f, audittest.Tx{Day: "2026-03-11", Kind: "advance", Gross: "1000.00", Fee: p("50.00"), Tax: p("0"), Discount: p("0"), Net: p("950.00")})
			// Imposto e desconto não informados: o valor é estimativa, com o método declarado.
			return "50.00", true
		}},
		"recurring_tariff": {requires: requiresLedger, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			for _, day := range []string{"2026-01-05", "2026-02-05", "2026-03-05"} {
				e.Mov(f, audittest.Mov{Day: day, Direction: "outflow", Amount: "49.90", Description: "TARIFA PACOTE SERVIÇOS " + day[5:7] + "/2026"})
			}
			// Só dois meses: abaixo do mínimo de recorrência.
			e.Mov(f, audittest.Mov{Day: "2026-01-07", Direction: "outflow", Amount: "12.00", Description: "TARIFA DOC"})
			e.Mov(f, audittest.Mov{Day: "2026-02-07", Direction: "outflow", Amount: "12.00", Description: "TARIFA DOC"})
			// Saída recorrente que não é tarifa.
			for _, day := range []string{"2026-01-10", "2026-02-10", "2026-03-10"} {
				e.Mov(f, audittest.Mov{Day: day, Direction: "outflow", Amount: "3000.00", Description: "ALUGUEL"})
			}
			return "149.70", false
		}},
		"unclassified_expense": {requires: requiresLedger, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			e.Tx(f, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "other", Gross: "77.00"})
			e.Tx(f, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "payment", Gross: "88.00"}) // classificada
			e.Tx(f, audittest.Tx{Day: "2026-03-10", Kind: "other", Gross: "99.00"})                         // entrada
			return "77.00", false
		}},
		"excess_fee": {requires: requiresAudit, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			c := e.Contract(f, "adquirente-teste", "2025-01-01", nil)
			e.Clause(f, c.ID, audittest.Clause{Rate: "2.00", From: "2025-01-01", Validated: true})
			e.Sale(f, "2026-03-10", "1000.00", "adquirente-teste", "35.00")
			e.Sale(f, "2026-03-11", "1000.00", "adquirente-teste", "20.00") // regular
			e.Sale(f, "2026-03-12", "1000.00", "sem-contrato", "50.00")     // sem base documental: não é excedente
			e.Audit(f, periodStart, periodEnd)
			return "15.00", false
		}},
		"charge_after_termination": {requires: requiresAudit, seed: func(e *env, f dbtest.Fixture) (string, bool) {
			c := e.Contract(f, "adquirente-teste", "2025-01-01", p("2026-03-15"))
			e.Clause(f, c.ID, audittest.Clause{Rate: "2.00", From: "2025-01-01", Validated: true})
			e.Sale(f, "2026-03-15", "1000.00", "adquirente-teste", "20.00") // último dia do contrato
			e.Sale(f, "2026-03-20", "1000.00", "adquirente-teste", "20.00")
			e.Audit(f, periodStart, periodEnd)
			return "20.00", false
		}},
	}
	if len(scenarios) != len(Detectors) {
		t.Fatalf("há %d cenários para %d detectores", len(scenarios), len(Detectors))
	}
	for _, d := range Detectors {
		d := d
		t.Run(d.Key, func(t *testing.T) {
			sc := scenarios[d.Key]
			if sc.requires != d.Requires {
				t.Fatalf("dependência declarada %s, cenário pressupõe %s", d.Requires, sc.requires)
			}
			e := newEnv(t)
			f := dbtest.NewFixture(t, e.Admin)
			amount, estimate := sc.seed(e, f)
			run := e.run(f)
			dr := detectorRuns(t, run)[d.Key]
			if !dr.Available || dr.Candidates != 1 || dr.Created != 1 {
				t.Fatalf("execução do detector: %+v", dr)
			}
			found := e.findings(f, Filter{})
			if len(found) != 1 {
				t.Fatalf("esperava exatamente um achado, vieram %d: %+v", len(found), found)
			}
			got := found[0]
			if got.DetectorKey != d.Key || got.Rationale == "" || got.AmountIsEstimate != estimate {
				t.Fatalf("achado: %+v", got)
			}
			same(t, "valor", got.Amount, amount)
			wantStage := StageIdentified
			if estimate {
				wantStage = StageEstimated
				if got.EstimationMethod == nil || *got.EstimationMethod == "" {
					t.Fatal("valor estimado sem método de apuração (BR-063)")
				}
			}
			if got.Stage != wantStage {
				t.Fatalf("estágio inicial %s, veio %s", wantStage, got.Stage)
			}
			if d.Key == "recurring_tariff" && (!got.IsRecurring || len(got.MovementIDs) != 3) {
				t.Fatalf("tarifa recorrente: %+v", got)
			}
			if d.Requires == requiresAudit && got.AuditFindingID == nil {
				t.Fatal("achado vindo de auditoria sem vínculo com o achado de auditoria")
			}
		})
	}
}

// Detector sem os dados de que precisa declara "indisponível: <motivo>" — nunca zero achados em silêncio.
func TestDetectorsDeclareUnavailability(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.Admin)
	// Há venda sem conciliar e taxa cobrada, mas nenhuma conciliação concluída nem auditoria executada.
	e.Tx(f, audittest.Tx{Day: "2026-03-10", Gross: "1000.00", Recon: "unmatched"})
	e.Sale(f, "2026-03-11", "1000.00", "adquirente-teste", "35.00")
	run := e.run(f)
	runs := detectorRuns(t, run)
	for _, d := range Detectors {
		dr := runs[d.Key]
		switch d.Requires {
		case requiresLedger:
			if !dr.Available || dr.Reason != "" {
				t.Fatalf("%s depende só do livro e deveria estar disponível: %+v", d.Key, dr)
			}
		default:
			if dr.Available || !strings.HasPrefix(dr.Reason, "indisponível: ") || len(dr.Reason) < 40 || dr.Candidates != 0 {
				t.Fatalf("%s deveria declarar indisponibilidade com motivo: %+v", d.Key, dr)
			}
		}
	}
	if got := e.findings(f, Filter{}); len(got) != 0 {
		t.Fatalf("detector indisponível não gera achado: %+v", got)
	}
	summary, err := e.svc.DetectorsSummary(audittest.Ctx(t), f.Scope(), Filter{})
	if err != nil || len(summary) != 13 {
		t.Fatalf("resumo dos detectores: %v %d", err, len(summary))
	}
	for _, d := range summary {
		wantUnavailable := d.Requires != requiresLedger
		if (d.Availability.Status == "unavailable") != wantUnavailable {
			t.Fatalf("disponibilidade de %s: %+v", d.Key, d.Availability)
		}
		if wantUnavailable && (d.Availability.Reason == nil || !strings.HasPrefix(*d.Availability.Reason, "indisponível: ")) {
			t.Fatalf("motivo da indisponibilidade de %s: %+v", d.Key, d.Availability)
		}
	}
	// Sem cliente em vista, a disponibilidade é desconhecida — e não "disponível".
	all, err := e.svc.DetectorsSummary(audittest.Ctx(t), f.Unrestricted(), Filter{})
	if err != nil || all[0].Availability.Status != "unknown" {
		t.Fatalf("disponibilidade sem cliente: %v %+v", err, all[0].Availability)
	}
	// Com a conciliação concluída, o detector passa a enxergar a venda.
	e.ReconRun(f, periodStart, periodEnd)
	again := detectorRuns(t, e.run(f))
	if dr := again["sale_without_receipt"]; !dr.Available || dr.Created != 1 {
		t.Fatalf("com conciliação concluída: %+v", dr)
	}
	if again["excess_fee"].Available {
		t.Fatal("sem auditoria o detector de taxa excedente continua indisponível")
	}
}

// BR-061: um achado ocupa um único estágio por vez, e só anda pelos caminhos permitidos.
func TestBR061_SingleStageAtATime(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.Admin)
	e.Tx(f, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "other", Gross: "77.00"})
	e.run(f)
	id := e.findings(f, Filter{})[0].ID
	ctx := audittest.Ctx(t)

	try := func(req PromoteRequest) error {
		if req.Justification == "" {
			req.Justification = "Conferido com o extrato e o contrato."
		}
		_, fields, err := e.svc.Promote(ctx, f.Scope(), id, req, info)
		if len(fields) > 0 {
			return errors.New("campos: " + fields[0].Field + "/" + fields[0].Code)
		}
		return err
	}
	if err := try(PromoteRequest{TargetStage: StageRecovered, RecoveredAmount: p("10"), ProofDocumentID: e.Document(f, "receipt").String()}); conflictCode(err) != "invalid_transition" {
		t.Fatalf("identificado → recuperado: %v", err)
	}
	if err := try(PromoteRequest{TargetStage: StageIdentified}); conflictCode(err) != "same_stage" {
		t.Fatalf("mesmo estágio: %v", err)
	}
	if err := try(PromoteRequest{TargetStage: "inventado"}); err == nil {
		t.Fatal("estágio inexistente aceito")
	}
	if _, fields, _ := e.svc.Promote(ctx, f.Scope(), id, PromoteRequest{TargetStage: StageUnderAnalysis, Justification: "curta"}, info); len(fields) != 1 || fields[0].Field != "justification" {
		t.Fatalf("mudança sem justificativa: %+v", fields)
	}

	path := []PromoteRequest{
		{TargetStage: StageUnderAnalysis},
		{TargetStage: StageValidated},
		{TargetStage: StageDisputed},
		{TargetStage: StageValidated},
		{TargetStage: StageDismissed, DismissKind: "not_a_loss"},
		{TargetStage: StageUnderAnalysis},
	}
	for i, step := range path {
		d := e.promote(f, id, step)
		if d.Stage != step.TargetStage {
			t.Fatalf("passo %d: estágio %s", i, d.Stage)
		}
		if e.Count(`SELECT count(*) FROM leakage_findings WHERE id = $1 AND stage = $2`, id, step.TargetStage) != 1 {
			t.Fatalf("passo %d: o achado não está exatamente em %s", i, step.TargetStage)
		}
		last := d.Events[len(d.Events)-1]
		if last.EventType != "stage_changed" || last.Actor == nil || last.Actor.ID != f.UserID || last.Justification == nil ||
			*last.ToStage != step.TargetStage {
			t.Fatalf("passo %d sem autor/justificativa no histórico: %+v", i, last)
		}
		for _, tr := range d.Transitions {
			if tr.TargetStage == d.Stage {
				t.Fatalf("o estágio atual não é destino de si mesmo: %+v", d.Transitions)
			}
		}
	}
	if e.Count(`SELECT count(*) FROM activity_logs WHERE entity_type = 'leakage_finding' AND entity_id = $1 AND action = 'leakage.stage_changed'`, id.String()) != len(path) {
		t.Fatal("cada mudança de estágio vai para a trilha")
	}
	// O conjunto de estágios é fechado no banco, e o histórico é append-only para o papel da aplicação.
	app := func(query string, args ...any) error {
		return e.App.InScope(ctx, f.Scope(), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, query, args...)
			return err
		})
	}
	if err := app(`UPDATE leakage_findings SET stage = 'potencial' WHERE id = $1`, id); err == nil {
		t.Fatal("o banco aceitou estágio fora dos sete")
	}
	if err := app(`UPDATE leakage_events SET justification = 'reescrita' WHERE finding_id = $1`, id); err == nil {
		t.Fatal("o histórico de estágios foi alterado")
	}
	if err := app(`DELETE FROM leakage_findings WHERE id = $1`, id); err == nil {
		t.Fatal("o achado foi apagado")
	}
}

// BR-062: nenhuma soma cruza estágios nem moedas. Dados em vários estágios e moedas; cada total conferido.
func TestBR062_IndicatorsNeverSumAcrossStagesOrCurrencies(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.Admin)
	expense := func(amount, currency string) uuid.UUID {
		return e.Tx(f, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "other", Gross: amount, Currency: currency})
	}
	identifiedBRL1, identifiedBRL2 := expense("100.00", "BRL"), expense("11.00", "BRL")
	identifiedUSD := expense("30.00", "USD")
	analysisBRL := expense("50.00", "BRL")
	validatedUSD := expense("70.00", "USD")
	validatedEUR := expense("5.00", "EUR")
	disputedBRL := expense("900.00", "BRL")
	recoveredBRL := expense("200.00", "BRL")
	dismissedBRL := expense("80.00", "BRL")
	// Antecipação com imposto não informado: valor estimado.
	e.Tx(f, audittest.Tx{Day: "2026-03-11", Kind: "advance", Gross: "1000.00", Fee: p("50.00"), Net: p("930.00")})
	e.Tx(f, audittest.Tx{Day: "2026-03-11", Kind: "advance", Gross: "1000.00", Fee: p("50.00"), Net: p("940.00"), Currency: "USD"})
	_, _ = identifiedBRL1, identifiedBRL2
	_ = identifiedUSD
	e.run(f)

	byTx := map[uuid.UUID]uuid.UUID{}
	for _, item := range e.findings(f, Filter{}) {
		if len(item.TransactionIDs) == 1 {
			byTx[item.TransactionIDs[0]] = item.ID
		}
	}
	e.promote(f, byTx[analysisBRL], PromoteRequest{TargetStage: StageUnderAnalysis})
	e.promote(f, byTx[validatedUSD], PromoteRequest{TargetStage: StageValidated})
	e.promote(f, byTx[validatedEUR], PromoteRequest{TargetStage: StageValidated})
	e.promote(f, byTx[disputedBRL], PromoteRequest{TargetStage: StageValidated})
	e.promote(f, byTx[disputedBRL], PromoteRequest{TargetStage: StageDisputed})
	e.promote(f, byTx[recoveredBRL], PromoteRequest{TargetStage: StageValidated})
	e.promote(f, byTx[recoveredBRL], PromoteRequest{TargetStage: StageRecovered, RecoveredAmount: p("150.00"),
		ProofDocumentID: e.Document(f, "receipt").String()})
	e.promote(f, byTx[dismissedBRL], PromoteRequest{TargetStage: StageDismissed, DismissKind: "false_positive"})

	summary, err := e.svc.Summary(audittest.Ctx(t), f.Scope(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	type key struct {
		stage, currency string
		estimated       bool
	}
	want := map[key]struct {
		amount string
		count  int64
		basis  string
	}{
		{StageIdentified, "BRL", false}:    {"111.00", 2, "amount"},
		{StageIdentified, "USD", false}:    {"30.00", 1, "amount"},
		{StageEstimated, "BRL", true}:      {"20.00", 1, "amount"},
		{StageEstimated, "USD", true}:      {"10.00", 1, "amount"},
		{StageUnderAnalysis, "BRL", false}: {"50.00", 1, "amount"},
		{StageValidated, "USD", false}:     {"70.00", 1, "amount"},
		{StageValidated, "EUR", false}:     {"5.00", 1, "amount"},
		{StageDisputed, "BRL", false}:      {"900.00", 1, "amount"},
		{StageRecovered, "BRL", false}:     {"150.00", 1, "recovered_amount"},
		{StageDismissed, "BRL", false}:     {"80.00", 1, "amount"},
	}
	if len(summary.Stages) != 7 {
		t.Fatalf("são sete estágios, sempre: %d", len(summary.Stages))
	}
	got := map[key]bool{}
	for i, stage := range summary.Stages {
		if stage.Stage != Stages[i] {
			t.Fatalf("ordem dos estágios: %s", stage.Stage)
		}
		var count int64
		for _, v := range stage.Values {
			k := key{stage.Stage, v.Currency, v.Estimated}
			w, ok := want[k]
			if !ok {
				t.Fatalf("total inesperado %+v = %v", k, v.Amount)
			}
			same(t, stage.Stage+"/"+v.Currency, v.Amount, w.amount)
			if v.Count != w.count || v.AmountBasis != w.basis {
				t.Fatalf("%+v: contagem %d base %s", k, v.Count, v.AmountBasis)
			}
			got[k] = true
			count += v.Count
		}
		if stage.Count != count {
			t.Fatalf("contagem do estágio %s: %d ≠ %d", stage.Stage, stage.Count, count)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("faltam totais: %d de %d", len(got), len(want))
	}
	// Não existe total geral: a resposta só tem estágios, recorrentes e meta — nenhum campo de soma.
	raw, _ := json.Marshal(summary)
	var top map[string]json.RawMessage
	_ = json.Unmarshal(raw, &top)
	if len(top) != 3 || top["stages"] == nil || top["recurring"] == nil || top["meta"] == nil {
		t.Fatalf("campos da resposta: %s", raw)
	}
	if strings.Contains(string(raw), `"total`) || strings.Contains(string(raw), `"grand`) || strings.Contains(string(raw), `"sum`) {
		t.Fatalf("a resposta contém campo de total: %s", raw)
	}
	// Nenhum valor devolvido é a soma de dois estágios ou de duas moedas: confere contra as somas proibidas.
	forbidden := []string{"1496", "1396", "1346", "1291", "141", "100", "30", "1541", "1561", "311", "161"}
	for _, stage := range summary.Stages {
		for _, v := range stage.Values {
			for _, bad := range forbidden {
				if v.Amount != nil && decimal.RequireFromString(*v.Amount).Equal(decimal.RequireFromString(bad)) && bad != "30" && bad != "100" {
					t.Fatalf("total cruzado em %s/%s: %s", stage.Stage, v.Currency, *v.Amount)
				}
			}
		}
	}
	if summary.Meta.Notice == "" || summary.Meta.LastRunAt == nil {
		t.Fatalf("meta: %+v", summary.Meta)
	}
	// O mesmo vale por detector.
	detectors, err := e.svc.DetectorsSummary(audittest.Ctx(t), f.Scope(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range detectors {
		if d.Key != "unclassified_expense" {
			continue
		}
		for _, stage := range d.Stages {
			for _, v := range stage.Values {
				w := want[key{stage.Stage, v.Currency, v.Estimated}]
				same(t, "detector/"+stage.Stage+"/"+v.Currency, v.Amount, w.amount)
			}
		}
	}
	// Filtro por moeda devolve só aquela moeda, em cada estágio.
	usd, err := e.svc.Summary(audittest.Ctx(t), f.Scope(), Filter{Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range usd.Stages {
		for _, v := range stage.Values {
			if v.Currency != "USD" {
				t.Fatalf("filtro por moeda vazou %s", v.Currency)
			}
		}
	}
}

// BR-063: valor estimado jamais é apresentado como recuperado, e todo valor estimado carrega o método.
func TestBR063_EstimatedIsNeverPresentedAsRecovered(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.Admin)
	e.Tx(f, audittest.Tx{Day: "2026-03-11", Kind: "advance", Gross: "1000.00", Fee: p("50.00"), Net: p("930.00")})
	e.run(f)
	item := e.findings(f, Filter{})[0]
	if item.Stage != StageEstimated || !item.AmountIsEstimate || item.EstimationMethod == nil {
		t.Fatalf("achado estimado com método: %+v", item)
	}
	ctx := audittest.Ctx(t)
	app := func(query string, args ...any) error {
		return e.App.InScope(ctx, f.Scope(), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, query, args...)
			return err
		})
	}
	// O banco não aceita estimativa sem método, nem estimativa no estágio "identificado".
	if err := app(`UPDATE leakage_findings SET estimation_method = NULL WHERE id = $1`, item.ID); err == nil {
		t.Fatal("valor estimado sem método de apuração")
	}
	if err := app(`UPDATE leakage_findings SET stage = 'identified' WHERE id = $1`, item.ID); err == nil {
		t.Fatal("valor estimado no estágio identificado")
	}
	// Estimado não vai direto a recuperado.
	_, _, err := e.svc.Promote(ctx, f.Scope(), item.ID, PromoteRequest{TargetStage: StageRecovered, Justification: "Crédito localizado no extrato.",
		RecoveredAmount: p("20.00"), ProofDocumentID: e.Document(f, "receipt").String()}, info)
	if conflictCode(err) != "invalid_transition" {
		t.Fatalf("estimado → recuperado: %v", err)
	}
	// Validado ainda como estimativa e recuperado parcialmente: o total "recuperado" é o valor comprovado
	// (12,34), nunca os 20,00 estimados, e não é rotulado como estimativa.
	e.promote(f, item.ID, PromoteRequest{TargetStage: StageValidated})
	credit := e.Tx(f, audittest.Tx{Day: "2026-04-02", Kind: "adjustment", Gross: "12.34"})
	d := e.promote(f, item.ID, PromoteRequest{TargetStage: StageRecovered, RecoveredAmount: p("12.34"), ProofTransactionID: credit.String()})
	same(t, "recuperado", d.RecoveredAmount, "12.34")
	summary, err := e.svc.Summary(ctx, f.Scope(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range summary.Stages {
		for _, v := range stage.Values {
			if stage.Stage != StageRecovered {
				t.Fatalf("só há valor no estágio recuperado: %s %+v", stage.Stage, v)
			}
			if v.Estimated || v.AmountBasis != "recovered_amount" {
				t.Fatalf("recuperado apresentado como estimativa: %+v", v)
			}
			same(t, "total recuperado", v.Amount, "12.34")
		}
	}
	// Em "estimado", o método é obrigatório também quando o humano estima.
	e.Tx(f, audittest.Tx{Day: "2026-03-12", Direction: "outflow", Kind: "other", Gross: "40.00"})
	e.run(f)
	var other uuid.UUID
	for _, it := range e.findings(f, Filter{Stages: []string{StageIdentified}}) {
		other = it.ID
	}
	e.promote(f, other, PromoteRequest{TargetStage: StageUnderAnalysis})
	if _, fields, _ := e.svc.Promote(ctx, f.Scope(), other, PromoteRequest{TargetStage: StageEstimated, Justification: "Estimativa pela média.",
		Amount: p("35.00")}, info); len(fields) != 1 || fields[0].Field != "estimation_method" {
		t.Fatalf("estimar sem método: %+v", fields)
	}
	est := e.promote(f, other, PromoteRequest{TargetStage: StageEstimated, Amount: p("35.00"), EstimationMethod: "Média dos três meses anteriores."})
	if !est.AmountIsEstimate || est.EstimationMethod == nil {
		t.Fatalf("estimativa humana: %+v", est.Finding)
	}
}

// BR-064: recuperado exige comprovação — crédito identificado ou documento — pelo serviço e pelo banco.
func TestBR064_RecoveredRequiresProof(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.Admin)
	other := dbtest.NewFixture(t, e.Admin)
	e.Tx(f, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "other", Gross: "77.00"})
	e.run(f)
	id := e.findings(f, Filter{})[0].ID
	e.promote(f, id, PromoteRequest{TargetStage: StageValidated})
	ctx := audittest.Ctx(t)
	try := func(req PromoteRequest) (string, error) {
		req.TargetStage, req.Justification = StageRecovered, "Crédito localizado no extrato."
		_, fields, err := e.svc.Promote(ctx, f.Scope(), id, req, info)
		if len(fields) > 0 {
			return fields[0].Field + "/" + fields[0].Code, nil
		}
		return "", err
	}
	if code, _ := try(PromoteRequest{RecoveredAmount: p("77.00")}); code != "proof_transaction_id/proof_required" {
		t.Fatalf("sem comprovação: %s", code)
	}
	if code, _ := try(PromoteRequest{ProofDocumentID: e.Document(f, "receipt").String()}); code != "recovered_amount/required" {
		t.Fatalf("sem valor: %s", code)
	}
	if code, _ := try(PromoteRequest{RecoveredAmount: p("77.00"), ProofDocumentID: e.Document(other, "receipt").String()}); code != "proof_document_id/not_found" {
		t.Fatalf("documento de outro cliente: %s", code)
	}
	outflow := e.Tx(f, audittest.Tx{Day: "2026-04-01", Direction: "outflow", Kind: "payment", Gross: "77.00"})
	if code, _ := try(PromoteRequest{RecoveredAmount: p("77.00"), ProofTransactionID: outflow.String()}); code != "proof_transaction_id/not_found" {
		t.Fatalf("saída não comprova recuperação: %s", code)
	}
	if _, err := try(PromoteRequest{RecoveredAmount: p("90.00"), ProofDocumentID: e.Document(f, "receipt").String()}); ruleCode(err) != "recovered_exceeds_amount" {
		t.Fatalf("recuperado acima do apurado: %v", err)
	}
	app := func(query string, args ...any) error {
		return e.App.InScope(ctx, f.Scope(), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, query, args...)
			return err
		})
	}
	if err := app(`UPDATE leakage_findings SET stage = 'recovered', recovered_amount = 77 WHERE id = $1`, id); err == nil {
		t.Fatal("o banco aceitou recuperado sem comprovação")
	}
	if err := app(`UPDATE leakage_findings SET stage = 'recovered' WHERE id = $1`, id); err == nil {
		t.Fatal("o banco aceitou recuperado sem valor")
	}
	mov := e.Mov(f, audittest.Mov{Day: "2026-04-02", Amount: "77.00", Description: "ESTORNO"})
	d := e.promote(f, id, PromoteRequest{TargetStage: StageRecovered, RecoveredAmount: p("77.00"), ProofMovementID: mov.String()})
	if d.Stage != StageRecovered || d.RecoveryMovementID == nil || *d.RecoveryMovementID != mov {
		t.Fatalf("recuperado com comprovação: %+v", d.Finding)
	}
	// Desfazer a recuperação é uma mudança de estágio com histórico; nada é apagado.
	back := e.promote(f, id, PromoteRequest{TargetStage: StageValidated, Justification: "Crédito era de outro lançamento."})
	if back.RecoveredAmount != nil || back.RecoveryMovementID != nil || len(back.Events) != len(d.Events)+1 {
		t.Fatalf("reversão: %+v", back.Finding)
	}
}

// BR-065: o mesmo fato financeiro não gera achados simultâneos em dois detectores; os correlatos
// agrupam-se no mesmo achado, com vínculo declarado.
func TestBR065_SameFactNeverYieldsTwoFindings(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.Admin)
	e.ReconRun(f, periodStart, periodEnd)
	// Uma venda sem recebimento que também tem valor retido: dois detectores apontam o mesmo registro.
	tx := e.Tx(f, audittest.Tx{Day: "2026-03-10", Gross: "1000.00", Fee: p("30.00"), Tax: p("0"), Discount: p("0"),
		Net: p("950.00"), Recon: "unmatched"})
	run := e.run(f)
	runs := detectorRuns(t, run)
	if runs["sale_without_receipt"].Created != 1 || runs["withheld_amount"].Created != 0 || runs["withheld_amount"].Merged != 1 {
		t.Fatalf("o segundo detector deveria agrupar no achado do primeiro: %+v %+v", runs["sale_without_receipt"], runs["withheld_amount"])
	}
	list := e.findings(f, Filter{})
	if len(list) != 1 {
		t.Fatalf("um fato, um achado: %d", len(list))
	}
	item := list[0]
	if item.DetectorKey != "sale_without_receipt" || len(item.CorrelatedDetectors) != 1 || item.CorrelatedDetectors[0] != "withheld_amount" {
		t.Fatalf("vínculo declarado entre detectores: %+v", item)
	}
	same(t, "o valor do achado é o do detector principal, não a soma", item.Amount, "950.00")
	detail, err := e.svc.GetFinding(audittest.Ctx(t), f.Scope(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Signals) != 2 || !detail.Signals[0].IsPrimary || detail.Signals[1].DetectorKey != "withheld_amount" {
		t.Fatalf("sinais do achado: %+v", detail.Signals)
	}
	same(t, "valor do sinal correlato", detail.Signals[1].Amount, "20.00")
	// Os indicadores contam o fato uma vez.
	summary, _ := e.svc.Summary(audittest.Ctx(t), f.Scope(), Filter{})
	for _, stage := range summary.Stages {
		if stage.Stage == StageIdentified {
			if stage.Count != 1 || len(stage.Values) != 1 {
				t.Fatalf("o fato foi contado mais de uma vez: %+v", stage)
			}
			same(t, "identificado", stage.Values[0].Amount, "950.00")
		} else if stage.Count != 0 {
			t.Fatalf("estágio %s deveria estar vazio", stage.Stage)
		}
	}
	// O banco impede dois achados vigentes sobre o mesmo registro.
	_, err = e.Admin.Exec(context.Background(), `
		WITH extra AS (
		    INSERT INTO leakage_findings (client_id, company_id, detector_key, detector_version, fact_key, occurred_on, stage,
		            amount, currency, confidence, rationale)
		    VALUES ($1, $2, 'withheld_amount', '1.0.0', 'withheld_amount:tx:' || $3::uuid::text, '2026-03-10', 'identified', 20, 'BRL', 0.9, 'duplicado')
		    RETURNING id)
		INSERT INTO leakage_finding_records (client_id, finding_id, transaction_id) SELECT $1, id, $3::uuid FROM extra`,
		f.ClientID, f.CompanyID, tx)
	if err == nil || !strings.Contains(err.Error(), "leakage_finding_records_active_transaction_unique") {
		t.Fatalf("segundo achado vigente sobre o mesmo registro: %v", err)
	}
	// Reexecutar não duplica nem cria o segundo achado.
	again := detectorRuns(t, e.run(f))
	if again["sale_without_receipt"].Unchanged != 1 || again["withheld_amount"].Merged != 1 || len(e.findings(f, Filter{})) != 1 {
		t.Fatalf("reexecução: %+v %+v", again["sale_without_receipt"], again["withheld_amount"])
	}
	if e.Count(`SELECT count(*) FROM leakage_signals WHERE client_id = $1`, f.ClientID) != 2 {
		t.Fatal("a reexecução duplicou sinais")
	}
}

// Reexecução determinística e idempotente; condição que deixa de existir.
func TestRunIsIdempotentAndTracksClearedConditions(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.Admin)
	keep := e.Tx(f, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "other", Gross: "77.00"})
	fixed := e.Tx(f, audittest.Tx{Day: "2026-03-11", Direction: "outflow", Kind: "other", Gross: "10.00"})
	decided := e.Tx(f, audittest.Tx{Day: "2026-03-12", Direction: "outflow", Kind: "other", Gross: "20.00"})
	first := e.run(f)
	if *first.Created != 3 {
		t.Fatalf("três achados: %d", *first.Created)
	}
	events := e.Count(`SELECT count(*) FROM leakage_events WHERE client_id = $1`, f.ClientID)
	second := e.run(f)
	if *second.Created != 0 || *second.Updated != 0 || *second.Unchanged != 3 || *second.Cleared != 0 || *second.ResultHash != *first.ResultHash {
		t.Fatalf("reexecução alterou algo: %+v", second)
	}
	if e.Count(`SELECT count(*) FROM leakage_findings WHERE client_id = $1`, f.ClientID) != 3 ||
		e.Count(`SELECT count(*) FROM leakage_events WHERE client_id = $1`, f.ClientID) != events {
		t.Fatal("a reexecução criou achado ou evento")
	}
	// Entrega duplicada da tarefa não reexecuta; payload ilegível não é repetido.
	if err := e.svc.Execute(audittest.Ctx(t), second.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.HandleJob(audittest.Ctx(t), json.RawMessage(`{"run_id":"x"}`), 1, 3); err != nil {
		t.Fatal(err)
	}

	byTx := map[uuid.UUID]uuid.UUID{}
	for _, item := range e.findings(f, Filter{}) {
		byTx[item.TransactionIDs[0]] = item.ID
	}
	e.promote(f, byTx[decided], PromoteRequest{TargetStage: StageUnderAnalysis})
	// Duas despesas são classificadas no livro; uma tem o valor corrigido.
	ctx := context.Background()
	if _, err := e.Admin.Exec(ctx, `UPDATE transactions SET kind = 'payment' WHERE id = ANY($1)`, []uuid.UUID{fixed, decided}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Admin.Exec(ctx, `UPDATE transactions SET gross_amount = 78 WHERE id = $1`, keep); err != nil {
		t.Fatal(err)
	}
	third := e.run(f)
	if *third.Updated != 1 || *third.Cleared != 2 || *third.Created != 0 {
		t.Fatalf("terceira execução: %+v", third)
	}
	list := e.findings(f, Filter{})
	if len(list) != 2 {
		t.Fatalf("o achado sem decisão humana cuja condição sumiu sai da lista vigente: %d", len(list))
	}
	for _, item := range list {
		switch item.ID {
		case byTx[keep]:
			same(t, "valor atualizado", item.Amount, "78")
		case byTx[decided]:
			if item.Stage != StageUnderAnalysis || !item.ConditionCleared {
				t.Fatalf("achado com decisão humana é mantido e sinalizado: %+v", item)
			}
		default:
			t.Fatalf("achado inesperado: %+v", item)
		}
	}
	gone, err := e.svc.GetFinding(audittest.Ctx(t), f.Scope(), byTx[fixed])
	if err != nil {
		t.Fatal(err)
	}
	if gone.Stage != StageDismissed || gone.DismissKind == nil || *gone.DismissKind != "condition_cleared" || len(gone.Transitions) != 0 {
		t.Fatalf("descartado com motivo, sem apagar: %+v", gone.Finding)
	}
	if _, _, err := e.svc.Promote(audittest.Ctx(t), f.Scope(), byTx[fixed], PromoteRequest{TargetStage: StageUnderAnalysis,
		Justification: "Reabrir achado descartado."}, info); conflictCode(err) != "finding_inactive" {
		t.Fatalf("achado inativo não muda de estágio: %v", err)
	}
	// A condição volta: nasce um achado novo; o descartado fica como histórico.
	if _, err := e.Admin.Exec(ctx, `UPDATE transactions SET kind = 'other' WHERE id = $1`, fixed); err != nil {
		t.Fatal(err)
	}
	fourth := e.run(f)
	if *fourth.Created != 1 || e.Count(`SELECT count(*) FROM leakage_findings WHERE client_id = $1 AND $2 = ANY(transaction_ids)`, f.ClientID, fixed) != 2 {
		t.Fatalf("condição que volta: %+v", fourth)
	}
}

// Isolamento por cliente e validações do pedido de execução.
func TestClientIsolationAndRunRequest(t *testing.T) {
	e := newEnv(t)
	a, b := dbtest.NewFixture(t, e.Admin), dbtest.NewFixture(t, e.Admin)
	e.Tx(a, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "other", Gross: "77.00"})
	e.Tx(b, audittest.Tx{Day: "2026-03-10", Direction: "outflow", Kind: "other", Gross: "88.00"})
	runA, runB := e.run(a), e.run(b)
	ctx := audittest.Ctx(t)
	listA, listB := e.findings(a, Filter{}), e.findings(b, Filter{})
	if len(listA) != 1 || len(listB) != 1 || listA[0].ClientID != a.ClientID {
		t.Fatalf("cada cliente vê só o seu: %d %d", len(listA), len(listB))
	}
	if _, err := e.svc.GetFinding(ctx, a.Scope(), listB[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("achado de outro cliente: %v", err)
	}
	if _, err := e.svc.GetRun(ctx, a.Scope(), runB.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("execução de outro cliente: %v", err)
	}
	if _, _, err := e.svc.Promote(ctx, a.Scope(), listB[0].ID, PromoteRequest{TargetStage: StageUnderAnalysis,
		Justification: "Tentativa fora do escopo."}, info); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mudar estágio de achado de outro cliente: %v", err)
	}
	if _, fields, _ := e.svc.CreateRun(ctx, a.Scope(), CreateRunRequest{ClientID: b.ClientID.String(), PeriodStart: periodStart,
		PeriodEnd: periodEnd}, info); len(fields) != 1 || fields[0].Code != "not_found" {
		t.Fatalf("detecção para cliente fora do escopo: %+v", fields)
	}
	summary, _ := e.svc.Summary(ctx, a.Scope(), Filter{})
	same(t, "resumo de A", summary.Stages[0].Values[0].Amount, "77.00")
	runs, _, err := e.svc.ListRuns(ctx, a.Scope(), RunFilter{})
	if err != nil || len(runs) != 1 || runs[0].ID != runA.ID {
		t.Fatalf("execuções de A: %v %d", err, len(runs))
	}
	// Pedido inválido e execução concorrente.
	if _, fields, _ := e.svc.CreateRun(ctx, a.Scope(), CreateRunRequest{ClientID: a.ClientID.String(), PeriodStart: "2026-06-30",
		PeriodEnd: "2026-01-01"}, info); len(fields) != 1 || fields[0].Code != "before_period_start" {
		t.Fatalf("período invertido: %+v", fields)
	}
	queued, _, err := e.svc.CreateRun(ctx, a.Scope(), CreateRunRequest{ClientID: a.ClientID.String(), PeriodStart: periodStart, PeriodEnd: periodEnd}, info)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.CreateRun(ctx, a.Scope(), CreateRunRequest{ClientID: a.ClientID.String(), PeriodStart: periodStart, PeriodEnd: periodEnd}, info); conflictCode(err) != "run_in_progress" {
		t.Fatalf("segunda detecção com uma em andamento: %v", err)
	}
	// A tarefa sumiu da fila: a rotina de manutenção encerra a execução presa como falha, com motivo.
	n, err := e.svc.reconcileStuck(ctx, []uuid.UUID{queued.ID}, 0)
	if err != nil || n != 1 {
		t.Fatalf("execução presa: %v %d", err, n)
	}
	failed, _ := e.svc.GetRun(ctx, a.Scope(), queued.ID)
	if failed.Status != RunFailed || failed.FailureReason == nil {
		t.Fatalf("execução presa encerrada: %+v", failed)
	}
}
