package audits_test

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

	"github.com/sylux/hermes/services/api/internal/audits"
	"github.com/sylux/hermes/services/api/internal/audits/audittest"
	"github.com/sylux/hermes/services/api/internal/audits/engine"
	"github.com/sylux/hermes/services/api/internal/contracts"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

var info = audits.RequestInfo{RequestID: "teste"}

const provider = "adquirente-teste"

func ruleCode(err error) string {
	var r *audits.RuleError
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

func conflictCode(err error) string {
	var c *audits.ConflictError
	if errors.As(err, &c) {
		return c.Code
	}
	return ""
}

func eq(t *testing.T, what string, got *string, want string) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: esperado %s, veio nulo", what, want)
	}
	if !decimal.RequireFromString(*got).Equal(decimal.RequireFromString(want)) {
		t.Fatalf("%s: esperado %s, veio %s", what, want, *got)
	}
}

// base monta um cliente com contrato vigente desde 2025 e cláusula de MDR de 2% validada.
func base(t *testing.T) (*audittest.Env, dbtest.Fixture, *contracts.Contract, *contracts.Clause) {
	t.Helper()
	e := audittest.New(t)
	f := dbtest.NewFixture(t, e.Admin)
	c := e.Contract(f, provider, "2025-01-01", nil)
	k := e.Clause(f, c.ID, audittest.Clause{Rate: "2.00", From: "2025-01-01", Validated: true})
	return e, f, c, k
}

func classify(t *testing.T, e *audittest.Env, scope db.Scope, id uuid.UUID, class string, canApprove bool) (*audits.FindingDetail, error) {
	t.Helper()
	return e.Audits.Classify(audittest.Ctx(t), scope, id, audits.ClassifyRequest{Classification: class,
		Rationale: "Conferido com o documento anexado ao achado."}, canApprove, info)
}

// appUpdate tenta um UPDATE direto com o papel da aplicação, dentro do escopo do cliente.
func appUpdate(t *testing.T, e *audittest.Env, f dbtest.Fixture, query string, args ...any) error {
	t.Helper()
	return e.App.InScope(audittest.Ctx(t), f.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, query, args...)
		return err
	})
}

// BR-040: toda auditoria compara cobrado com esperado, e o esperado tem fonte.
func TestBR040_ExpectedValueAlwaysHasSource(t *testing.T) {
	e, f, contract, clause := base(t)
	_, regular := e.Sale(f, "2026-03-10", "1000.00", provider, "20.00")
	_, over := e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	tx := e.Tx(f, audittest.Tx{Day: "2026-03-12", Gross: "500.00"})
	declared := e.Fee(f, audittest.Fee{TxID: tx, Charged: "9.00", Provider: "gateway-sem-contrato",
		ExpectedAmount: audittest.Ptr("7.50"), ExpectedSource: "provider_doc"})
	_, none := e.Sale(f, "2026-03-13", "800.00", "provedor-desconhecido", "12.00")

	audit := e.Audit(f, "2026-03-01", "2026-03-31")
	if audit.EngineVersion != engine.Version || audit.RulesetVersion != engine.RulesetVersion || audit.Status != audits.StatusInReview {
		t.Fatalf("versões/estado da auditoria: %s %s %s", audit.EngineVersion, audit.RulesetVersion, audit.Status)
	}

	r := e.FindingOf(f, regular)
	if r.Classification != engine.ClassRegular || r.ExpectedSource != engine.SourceContractClause || !r.ExpectedSourceValidated {
		t.Fatalf("regular: %s %s", r.Classification, r.ExpectedSource)
	}
	eq(t, "esperado", r.ExpectedValue, "20.00")
	eq(t, "diferença", r.DifferenceValue, "0")
	if r.ContractID == nil || *r.ContractID != contract.ID || r.ContractClauseID == nil || *r.ContractClauseID != clause.ID {
		t.Fatalf("o achado precisa apontar contrato e cláusula: %v %v", r.ContractID, r.ContractClauseID)
	}

	o := e.FindingOf(f, over)
	eq(t, "esperado", o.ExpectedValue, "20.00")
	eq(t, "cobrado", &o.ChargedValue, "35.00")
	eq(t, "diferença", o.DifferenceValue, "15.00")
	eq(t, "impacto", o.FinancialImpact, "15.00")

	d := e.FindingOf(f, declared)
	if d.ExpectedSource != engine.SourceProviderDoc {
		t.Fatalf("fonte declarada pela origem: %s", d.ExpectedSource)
	}
	eq(t, "esperado declarado", d.ExpectedValue, "7.50")

	n := e.FindingOf(f, none)
	if n.ExpectedSource != engine.SourceNone || n.ExpectedValue != nil || n.DifferenceValue != nil || n.FinancialImpact != nil {
		t.Fatalf("sem fonte não há esperado: %s %v %v %v", n.ExpectedSource, n.ExpectedValue, n.DifferenceValue, n.FinancialImpact)
	}

	// Nenhum achado com valor esperado e sem fonte — nem por UPDATE direto do papel da aplicação.
	if n := e.Count(`SELECT count(*) FROM audit_findings WHERE audit_id = $1 AND expected_value IS NOT NULL AND expected_source = 'none'`, audit.ID); n != 0 {
		t.Fatalf("%d achado(s) com esperado sem fonte", n)
	}
	if err := appUpdate(t, e, f, `UPDATE audit_findings SET expected_value = 1, difference_value = 1 WHERE id = $1`, n.ID); err == nil {
		t.Fatal("o banco aceitou valor esperado sem fonte")
	}
}

// BR-041: sem fonte localizada a classificação é "sem base documental" — jamais "possivelmente indevida".
func TestBR041_NoBasisIsNeverPossiblyUndue(t *testing.T) {
	e, f, _, _ := base(t)
	_, fee := e.Sale(f, "2026-03-13", "800.00", "provedor-desconhecido", "12.00")
	e.Audit(f, "2026-03-01", "2026-03-31")
	d := e.FindingOf(f, fee)
	if d.Classification != engine.ClassNoBasis || d.EngineClassification != engine.ClassNoBasis {
		t.Fatalf("classificação %s", d.Classification)
	}
	if !strings.Contains(d.Rationale, "não indica cobrança indevida") {
		t.Fatalf("fundamentação: %s", d.Rationale)
	}

	// Pelo serviço.
	if _, err := classify(t, e, f.Scope(), d.ID, engine.ClassPossiblyUndue, false); ruleCode(err) != "no_documentary_basis" {
		t.Fatalf("esperava no_documentary_basis, veio %v", err)
	}
	// Por UPDATE direto do papel da aplicação.
	err := appUpdate(t, e, f, `UPDATE audit_findings SET classification = 'possibly_undue', classification_origin = 'human',
		status = 'reviewed', reviewed_by = $2, reviewed_at = now(), review_rationale = 'tentativa direta' WHERE id = $1`, d.ID, f.UserID)
	if err == nil || !strings.Contains(err.Error(), "BR-041") {
		t.Fatalf("o banco deveria recusar por BR-041: %v", err)
	}
	// Referência de mercado não é documento (BR-043) e não destrava.
	if _, fields, err := e.Audits.AddEvidence(audittest.Ctx(t), f.Scope(), d.ID, audits.EvidenceRequest{
		EvidenceType: "market_reference", Note: "Média do setor: 1,2%."}, info); err != nil || len(fields) > 0 {
		t.Fatalf("anexo da referência de mercado: %v %+v", err, fields)
	}
	if _, err := classify(t, e, f.Scope(), d.ID, engine.ClassPossiblyUndue, false); ruleCode(err) != "no_documentary_basis" {
		t.Fatalf("referência de mercado não fundamenta: %v", err)
	}
	// Com documento anexado, um humano pode concluir — fundamentado.
	doc := e.Document(f, "invoice")
	if _, fields, err := e.Audits.AddEvidence(audittest.Ctx(t), f.Scope(), d.ID, audits.EvidenceRequest{
		EvidenceType: "invoice", DocumentID: doc.String(), PageNumber: audittest.Ptr(2), Excerpt: "Tarifa não prevista."}, info); err != nil || len(fields) > 0 {
		t.Fatalf("anexo do documento: %v %+v", err, fields)
	}
	got, err := classify(t, e, f.Scope(), d.ID, engine.ClassPossiblyUndue, false)
	if err != nil || got.Classification != engine.ClassPossiblyUndue || got.EngineClassification != engine.ClassNoBasis {
		t.Fatalf("classificação fundamentada em documento: %v %+v", err, got)
	}
}

// BR-042: diferença não é irregularidade — nasce como divergência identificada, e evoluir exige fundamentação.
func TestBR042_DifferenceIsBornAsDivergence(t *testing.T) {
	e, f, _, _ := base(t)
	_, fee := e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	e.Audit(f, "2026-03-01", "2026-03-31")
	d := e.FindingOf(f, fee)
	if d.Classification != engine.ClassDivergence || d.ClassificationOrigin != "engine" || d.Status != audits.FindingPending {
		t.Fatalf("nasce como divergência pendente de revisão: %s %s %s", d.Classification, d.ClassificationOrigin, d.Status)
	}
	if !strings.Contains(d.Rationale, "não uma irregularidade") || !d.RequiresValidation {
		t.Fatalf("fundamentação/validação: %s %v", d.Rationale, d.RequiresValidation)
	}
	_, err := e.Audits.Classify(audittest.Ctx(t), f.Scope(), d.ID, audits.ClassifyRequest{Classification: engine.ClassAboveContract, Rationale: "curto"}, false, info)
	if ruleCode(err) != "rationale_required" {
		t.Fatalf("evoluir sem fundamentação: %v", err)
	}
	// O banco não deixa o motor concluir além das quatro classificações iniciais.
	if err := appUpdate(t, e, f, `UPDATE audit_findings SET engine_classification = 'possibly_undue' WHERE id = $1`, d.ID); err == nil {
		t.Fatal("o banco aceitou conclusão do motor por cobrança indevida")
	}
	got, err := classify(t, e, f.Scope(), d.ID, engine.ClassAboveContract, false)
	if err != nil || got.Classification != engine.ClassAboveContract || got.Status != audits.FindingReviewed {
		t.Fatalf("evolução fundamentada: %v", err)
	}
}

// BR-043: taxa acima da média de mercado não é indevida; comparação com mercado é contexto, nunca fundamento.
func TestBR043_MarketComparisonIsNeverGrounds(t *testing.T) {
	e, f, _, _ := base(t)
	_, fee := e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	_, regular := e.Sale(f, "2026-03-12", "1000.00", provider, "20.00")
	e.Audit(f, "2026-03-01", "2026-03-31")
	d := e.FindingOf(f, fee)
	for _, class := range []string{engine.ClassPossiblyUndue, engine.ClassAboveContract, engine.ClassDuplicated,
		engine.ClassTaxInconsistency, engine.ClassIrregularConfirmed} {
		_, err := e.Audits.Classify(audittest.Ctx(t), f.Scope(), d.ID, audits.ClassifyRequest{Classification: class,
			Rationale: "A taxa está acima da média praticada no mercado.", Basis: "market_comparison"}, true, info)
		if ruleCode(err) != "market_is_not_basis" {
			t.Fatalf("%s com base em mercado: esperava market_is_not_basis, veio %v", class, err)
		}
	}
	// Taxa dentro do contrato continua regular, por mais alta que seja em relação ao mercado: o motor
	// não tem entrada de mercado, e a evidência de mercado não conta como documental.
	r := e.FindingOf(f, regular)
	if r.Classification != engine.ClassRegular {
		t.Fatalf("taxa contratada cobrada corretamente é regular: %s", r.Classification)
	}
	if _, _, err := e.Audits.AddEvidence(audittest.Ctx(t), f.Scope(), r.ID, audits.EvidenceRequest{EvidenceType: "market_reference",
		Note: "Média de mercado: 1,1%."}, info); err != nil {
		t.Fatal(err)
	}
	after := e.FindingOf(f, regular)
	if after.Classification != engine.ClassRegular || after.EvidenceCount != r.EvidenceCount+1 || after.DocumentaryEvidences != r.DocumentaryEvidences {
		t.Fatalf("referência de mercado não muda a classificação nem conta como documental: %+v", after.Finding)
	}
}

// BR-044: irregular_confirmed é impossível sem evidência documental E revisão humana — pelo serviço e
// por UPDATE direto do papel da aplicação.
func TestBR044_IrregularConfirmedRequiresEvidenceAndReview(t *testing.T) {
	e, f, _, _ := base(t)
	// Achado com fonte declarada pela origem do dado: tem diferença, mas nenhuma evidência documental.
	tx := e.Tx(f, audittest.Tx{Day: "2026-03-12", Gross: "500.00"})
	fee := e.Fee(f, audittest.Fee{TxID: tx, Charged: "9.00", Provider: "gateway-sem-contrato",
		ExpectedAmount: audittest.Ptr("7.50"), ExpectedSource: "provider_doc"})
	e.Audit(f, "2026-03-01", "2026-03-31")
	d := e.FindingOf(f, fee)
	if d.DocumentaryEvidences != 0 {
		t.Fatalf("o cenário pressupõe achado sem evidência documental: %d", d.DocumentaryEvidences)
	}
	reviewer, approver := f.Scope(), audittest.ScopeOf(f, e.User())
	direct := `UPDATE audit_findings SET classification = 'irregular_confirmed', classification_origin = 'human', status = 'approved',
		reviewed_by = $2, reviewed_at = now(), review_rationale = 'tentativa direta', approved_by = $3, approved_at = now() WHERE id = $1`

	// 1) Sem revisão humana: serviço recusa.
	if _, err := classify(t, e, approver, d.ID, engine.ClassIrregularConfirmed, true); ruleCode(err) != "irregular_requires_review" {
		t.Fatalf("sem revisão: %v", err)
	}
	// 2) UPDATE direto sem evidência documental: o gatilho recusa, mesmo com revisor e aprovador distintos.
	if err := appUpdate(t, e, f, direct, d.ID, f.UserID, *approver.UserID); err == nil || !strings.Contains(err.Error(), "BR-044") {
		t.Fatalf("UPDATE direto sem evidência deveria falhar por BR-044: %v", err)
	}
	// 3) Revisado, mas ainda sem evidência documental: serviço recusa.
	if _, err := classify(t, e, reviewer, d.ID, engine.ClassDuplicated, false); err != nil {
		t.Fatal(err)
	}
	if _, err := classify(t, e, approver, d.ID, engine.ClassIrregularConfirmed, true); ruleCode(err) != "irregular_requires_evidence" {
		t.Fatalf("sem evidência documental: %v", err)
	}
	doc := e.Document(f, "invoice")
	with, fields, err := e.Audits.AddEvidence(audittest.Ctx(t), reviewer, d.ID, audits.EvidenceRequest{EvidenceType: "invoice",
		DocumentID: doc.String(), PageNumber: audittest.Ptr(1), Excerpt: "Cobrança em duplicidade."}, info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("anexo: %v %+v", err, fields)
	}
	// 4) Com evidência, mas sem a permissão de aprovação, ou pelo próprio revisor: recusa.
	if _, err := classify(t, e, approver, d.ID, engine.ClassIrregularConfirmed, false); ruleCode(err) != "approval_permission_required" {
		t.Fatalf("sem permissão de aprovação: %v", err)
	}
	if _, err := classify(t, e, reviewer, d.ID, engine.ClassIrregularConfirmed, true); ruleCode(err) != "segregation_of_duties" {
		t.Fatalf("o próprio revisor: %v", err)
	}
	// 5) UPDATE direto com evidência, mas sem revisão registrada (ou com revisor = aprovador): o CHECK recusa.
	if err := appUpdate(t, e, f, `UPDATE audit_findings SET classification = 'irregular_confirmed' WHERE id = $1`, d.ID); err == nil {
		t.Fatal("UPDATE direto sem aprovação deveria falhar")
	}
	if err := appUpdate(t, e, f, direct, d.ID, f.UserID, f.UserID); err == nil {
		t.Fatal("UPDATE direto com revisor = aprovador deveria falhar")
	}
	if err := appUpdate(t, e, f, `UPDATE audit_findings SET classification = 'irregular_confirmed', classification_origin = 'human',
		status = 'approved', reviewed_by = NULL, reviewed_at = NULL, approved_by = $2, approved_at = now() WHERE id = $1`,
		d.ID, *approver.UserID); err == nil {
		t.Fatal("UPDATE direto sem revisão humana deveria falhar")
	}
	// 6) Caminho completo: evidência documental + revisão + confirmação por outra pessoa com permissão.
	got, err := classify(t, e, approver, d.ID, engine.ClassIrregularConfirmed, true)
	if err != nil {
		t.Fatalf("confirmação legítima: %v", err)
	}
	if got.Classification != engine.ClassIrregularConfirmed || got.Status != audits.FindingApproved ||
		got.ReviewedBy == nil || got.ApprovedBy == nil || got.ReviewedBy.ID == got.ApprovedBy.ID || got.RuleVersion == "" {
		t.Fatalf("achado confirmado: %+v", got.Finding)
	}
	// 7) A última evidência documental de uma irregularidade confirmada não pode ser revogada.
	var evidenceID uuid.UUID
	for _, ev := range with.Evidences {
		if ev.Documentary {
			evidenceID = ev.ID
		}
	}
	if _, err := e.Audits.RevokeEvidence(audittest.Ctx(t), reviewer, d.ID, evidenceID, "Documento anexado por engano.", info); ruleCode(err) != "irregular_requires_evidence" {
		t.Fatalf("revogar a última evidência: %v", err)
	}
}

// BR-045: todo achado carrega os doze campos da Seção 10.
func TestBR045_FindingCarriesTheTwelveFields(t *testing.T) {
	e, f, _, _ := base(t)
	doc := e.Document(f, "contract")
	c := e.Contract(f, "provedor-com-documento", "2025-01-01", nil)
	e.Clause(f, c.ID, audittest.Clause{Rate: "3.00", From: "2025-01-01", Validated: true, Document: &doc})
	_, fee := e.Sale(f, "2026-03-11", "1000.00", "provedor-com-documento", "35.00")
	_, none := e.Sale(f, "2026-03-13", "800.00", "provedor-desconhecido", "12.00")
	e.Audit(f, "2026-03-01", "2026-03-31")

	d := e.FindingOf(f, fee)
	raw, _ := json.Marshal(d)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"expected_value", "charged_value", "difference_value", "origin", "rule_key", "rule_version",
		"reference_document", "data_source", "confidence", "financial_impact", "rationale", "limitations", "requires_validation"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("campo %s ausente do achado", key)
		}
	}
	eq(t, "esperado", d.ExpectedValue, "30.00")
	eq(t, "cobrado", &d.ChargedValue, "35.00")
	eq(t, "diferença", d.DifferenceValue, "5.00")
	eq(t, "impacto", d.FinancialImpact, "5.00")
	eq(t, "confiança", &d.Confidence, "1")
	if d.Origin == "" || d.RuleKey != "fee_charged_vs_expected.mdr" || d.RuleVersion != engine.RulesetVersion ||
		d.DataSource != "file:teste" || d.Rationale == "" || d.Limitations == "" || !d.RequiresValidation {
		t.Fatalf("campos textuais: %+v", d.Finding)
	}
	if d.ReferenceDocument == nil || d.ReferenceDocument.ID != doc {
		t.Fatalf("documento de referência: %+v", d.ReferenceDocument)
	}
	// Evidência do motor: registro bruto e cláusula, com documento, versão, página e trecho.
	var clauseEvidence *audits.Evidence
	for i, ev := range d.Evidences {
		if ev.EvidenceType == "contract_clause" {
			clauseEvidence = &d.Evidences[i]
		}
	}
	if clauseEvidence == nil || clauseEvidence.Document == nil || clauseEvidence.DocumentVersion == nil ||
		clauseEvidence.PageNumber == nil || clauseEvidence.Excerpt == nil || clauseEvidence.Origin != "engine" {
		t.Fatalf("evidência da cláusula incompleta: %+v", d.Evidences)
	}
	// Sem fonte: os campos existem e dizem "desconhecido" (nulo), nunca zero.
	n := e.FindingOf(f, none)
	if n.ExpectedValue != nil || n.DifferenceValue != nil || n.FinancialImpact != nil || n.ReferenceDocument != nil {
		t.Fatalf("desconhecido deve ser nulo: %+v", n.Finding)
	}
	if n.Rationale == "" || n.Limitations == "" || n.Origin == "" || n.DataSource == "" {
		t.Fatal("campos textuais obrigatórios vazios no achado sem base")
	}
}

// BR-046: cláusula não validada por humano não fundamenta classificação definitiva.
func TestBR046_UnvalidatedClauseIsOnlyAnIndication(t *testing.T) {
	e := audittest.New(t)
	f := dbtest.NewFixture(t, e.Admin)
	c := e.Contract(f, provider, "2025-01-01", nil)
	clause := e.Clause(f, c.ID, audittest.Clause{Rate: "2.00", From: "2025-01-01", Validated: false})
	_, fee := e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	audit := e.Audit(f, "2026-03-01", "2026-03-31")

	d := e.FindingOf(f, fee)
	if d.Classification != engine.ClassSpecialistReview || d.ExpectedSourceValidated || d.FinancialImpact != nil {
		t.Fatalf("indício: %s validada=%v impacto=%v", d.Classification, d.ExpectedSourceValidated, d.FinancialImpact)
	}
	eq(t, "esperado indicativo", d.ExpectedValue, "20.00")
	if !strings.Contains(d.Rationale, "indício") {
		t.Fatalf("fundamentação: %s", d.Rationale)
	}
	if _, err := classify(t, e, f.Scope(), d.ID, engine.ClassAboveContract, false); ruleCode(err) != "not_above_contract" {
		t.Fatalf("classificação definitiva sobre cláusula não validada: %v", err)
	}
	err := appUpdate(t, e, f, `UPDATE audit_findings SET classification = 'above_contracted_rate', classification_origin = 'human',
		status = 'reviewed', reviewed_by = $2, reviewed_at = now(), review_rationale = 'tentativa direta' WHERE id = $1`, d.ID, f.UserID)
	if err == nil {
		t.Fatal("o banco aceitou \"acima da taxa contratada\" sobre cláusula não validada")
	}

	// Validada a cláusula e reexecutada a auditoria, o achado é recalculado — com histórico.
	if _, err := e.Contracts.ValidateClause(audittest.Ctx(t), f.Scope(), clause.ID, "validate", "conferido", contracts.Actor{UserID: &f.UserID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Audits.RequestRun(audittest.Ctx(t), f.Scope(), audit.ID, info); err != nil {
		t.Fatal(err)
	}
	e.Run(f, audit.ID)
	after := e.FindingOf(f, fee)
	if after.ID != d.ID || after.Classification != engine.ClassDivergence || !after.ExpectedSourceValidated {
		t.Fatalf("recalculado: %s validada=%v", after.Classification, after.ExpectedSourceValidated)
	}
	eq(t, "impacto", after.FinancialImpact, "15.00")
	recomputed := false
	for _, h := range after.History {
		recomputed = recomputed || h.EventType == "recomputed"
	}
	if !recomputed {
		t.Fatalf("o recálculo precisa estar no histórico: %+v", after.History)
	}
}

// BR-047: reexecutar usa a versão original da regra; reavaliar com regra nova cria nova execução, sem sobrescrever.
func TestBR047_RerunKeepsOriginalRulesetAndNewAuditDoesNotOverwrite(t *testing.T) {
	e, f, _, _ := base(t)
	_, fee := e.Sale(f, "2026-03-11", "1000.00", provider, "20.05")
	first := e.Audit(f, "2026-03-01", "2026-03-31")
	original := e.FindingOf(f, fee)
	if original.Classification != engine.ClassDivergence {
		t.Fatalf("com tolerância 0,01 a diferença de 0,05 é divergência: %s", original.Classification)
	}

	e.Settings.Set("audits.amount_tolerance", "1.00")
	if _, err := e.Audits.RequestRun(audittest.Ctx(t), f.Scope(), first.ID, info); err != nil {
		t.Fatal(err)
	}
	rerun := e.Run(f, first.ID)
	if !strings.Contains(string(rerun.Ruleset), `"0.01"`) || strings.Contains(string(rerun.Ruleset), `"1"`) {
		t.Fatalf("o ruleset congelado da auditoria mudou: %s", rerun.Ruleset)
	}
	same := e.FindingOf(f, fee)
	if same.ID != original.ID || same.Classification != engine.ClassDivergence || rerun.ResultHash == nil || *rerun.ResultHash != *first.ResultHash {
		t.Fatalf("a reexecução usou regra nova: %s", same.Classification)
	}

	// Nova auditoria, com a regra vigente agora: nova execução; a anterior não é sobrescrita.
	second := e.Audit(f, "2026-03-01", "2026-03-31")
	if second.ID == first.ID || !strings.Contains(string(second.Ruleset), `"1"`) {
		t.Fatalf("a nova auditoria deveria congelar o ruleset novo: %s", second.Ruleset)
	}
	current := e.FindingOf(f, fee)
	if current.ID == original.ID || current.AuditID != second.ID || current.Classification != engine.ClassRegular {
		t.Fatalf("novo achado: %+v", current.Finding)
	}
	old, err := e.Audits.GetFinding(audittest.Ctx(t), f.Scope(), original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if old.Active || old.EndKind == nil || *old.EndKind != "superseded" || old.Classification != engine.ClassDivergence {
		t.Fatalf("o achado anterior deve ficar encerrado, intacto: %+v", old.Finding)
	}
	eq(t, "diferença preservada", old.DifferenceValue, "0.05")
	if e.Count(`SELECT count(*) FROM audit_findings WHERE client_id = $1 AND fact_key = $2 AND active`, f.ClientID, "fee:"+fee.String()) != 1 {
		t.Fatal("um fato tem exatamente um achado vigente")
	}
	// Auditoria aprovada não é reexecutada nem tem achado substituído por outra.
	reviewer := e.User()
	e.ApproveAudit(f, second.ID, reviewer)
	if _, err := e.Audits.RequestRun(audittest.Ctx(t), f.Scope(), second.ID, info); conflictCode(err) != "audit_finalized" {
		t.Fatalf("auditoria aprovada reexecutada: %v", err)
	}
	e.Settings.Set("audits.amount_tolerance", "0.01")
	third := e.Audit(f, "2026-03-01", "2026-03-31")
	kept := e.FindingOf(f, fee)
	if kept.ID != current.ID || kept.AuditID != second.ID {
		t.Fatalf("achado de auditoria aprovada foi substituído pela auditoria %s", third.Code)
	}
}

// BR-048: nenhuma classificação muda sem registro de quem, quando, de qual valor para qual e por quê.
func TestBR048_EveryClassificationChangeIsRecorded(t *testing.T) {
	e, f, _, _ := base(t)
	_, fee := e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	e.Audit(f, "2026-03-01", "2026-03-31")
	d := e.FindingOf(f, fee)
	before := time.Now().Add(-time.Minute)
	got, err := e.Audits.Classify(audittest.Ctx(t), f.Scope(), d.ID, audits.ClassifyRequest{Classification: engine.ClassAboveContract,
		Rationale: "Cláusula 4.2 fixa 2,00% e a cobrança foi de 3,50%.", Basis: "contract_clause"}, false, info)
	if err != nil {
		t.Fatal(err)
	}
	last := got.History[len(got.History)-1]
	if last.EventType != "classified" || last.Actor == nil || last.Actor.ID != f.UserID || last.ActorType != "user" ||
		last.FromClassification == nil || *last.FromClassification != engine.ClassDivergence ||
		last.ToClassification == nil || *last.ToClassification != engine.ClassAboveContract ||
		last.Rationale == nil || !strings.Contains(*last.Rationale, "Cláusula 4.2") || last.CreatedAt.Before(before) {
		t.Fatalf("histórico incompleto: %+v", last)
	}
	if e.Count(`SELECT count(*) FROM activity_logs WHERE entity_type = 'audit_finding' AND entity_id = $1
		AND action = 'audits.finding_classified' AND actor_user_id = $2`, d.ID.String(), f.UserID) != 1 {
		t.Fatal("a classificação não foi para a trilha de auditoria")
	}
	// Mudança sem registro é impossível: o banco exige autor e fundamentação na classificação humana...
	if err := appUpdate(t, e, f, `UPDATE audit_findings SET classification = 'duplicated', review_rationale = NULL WHERE id = $1`, d.ID); err == nil {
		t.Fatal("o banco aceitou classificação sem fundamentação")
	}
	// ...e o histórico é append-only para o papel da aplicação.
	if err := appUpdate(t, e, f, `UPDATE audit_finding_history SET rationale = 'reescrito' WHERE audit_finding_id = $1`, d.ID); err == nil {
		t.Fatal("o histórico do achado foi alterado")
	}
	if err := appUpdate(t, e, f, `DELETE FROM audit_finding_history WHERE audit_finding_id = $1`, d.ID); err == nil {
		t.Fatal("o histórico do achado foi apagado")
	}
	if err := appUpdate(t, e, f, `DELETE FROM audit_findings WHERE id = $1`, d.ID); err == nil {
		t.Fatal("o achado foi apagado")
	}
	// Reabrir desfaz a decisão com histórico: nada se perde.
	approver := audittest.ScopeOf(f, e.User())
	reopened, err := e.Audits.ReopenFinding(audittest.Ctx(t), approver, d.ID, "Cláusula aplicada era de outro contrato.", info)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Classification != engine.ClassDivergence || reopened.Status != audits.FindingPending || len(reopened.History) != len(got.History)+1 {
		t.Fatalf("reabertura: %s %s %d", reopened.Classification, reopened.Status, len(reopened.History))
	}
}

// Vigência de cláusula nas bordas: primeiro e último dia, e a virada do dia no fuso da instância.
func TestClauseValidityEdges(t *testing.T) {
	e := audittest.New(t)
	f := dbtest.NewFixture(t, e.Admin)
	c := e.Contract(f, provider, "2026-03-01", nil)
	e.Clause(f, c.ID, audittest.Clause{Rate: "2.00", From: "2026-03-01", To: audittest.Ptr("2026-03-31"), Validated: true, Label: "MDR março"})
	e.Clause(f, c.ID, audittest.Clause{Rate: "3.00", From: "2026-04-01", Validated: true, Label: "MDR abril"})

	_, before := e.Sale(f, "2026-02-28", "1000.00", provider, "20.00")
	_, first := e.Sale(f, "2026-03-01", "1000.00", provider, "20.00")
	_, last := e.Sale(f, "2026-03-31", "1000.00", provider, "20.00")
	_, next := e.Sale(f, "2026-04-01", "1000.00", provider, "20.00")
	// 31/03 às 23:30 em Brasília já é 01/04 em UTC: vale o dia no fuso da instância.
	lateNight := time.Date(2026, 4, 1, 2, 30, 0, 0, time.UTC)
	lateTx := e.Tx(f, audittest.Tx{OccurredAt: &lateNight, Gross: "1000.00"})
	late := e.Fee(f, audittest.Fee{TxID: lateTx, Charged: "20.00", Provider: provider})
	// 01/04 às 00:30 em Brasília.
	early := time.Date(2026, 4, 1, 3, 30, 0, 0, time.UTC)
	earlyTx := e.Tx(f, audittest.Tx{OccurredAt: &early, Gross: "1000.00"})
	firstMinute := e.Fee(f, audittest.Fee{TxID: earlyTx, Charged: "20.00", Provider: provider})

	e.Audit(f, "2026-02-01", "2026-04-30")

	if d := e.FindingOf(f, before); d.Classification != engine.ClassNoBasis || d.ExpectedValue != nil {
		t.Fatalf("véspera da vigência: %s %v", d.Classification, d.ExpectedValue)
	}
	for name, fee := range map[string]uuid.UUID{"primeiro dia": first, "último dia": last, "23:30 do último dia": late} {
		d := e.FindingOf(f, fee)
		if d.Classification != engine.ClassRegular {
			t.Fatalf("%s: %s (%s)", name, d.Classification, d.Rationale)
		}
		eq(t, name, d.ExpectedValue, "20.00")
	}
	for name, fee := range map[string]uuid.UUID{"dia seguinte": next, "00:30 do dia seguinte": firstMinute} {
		d := e.FindingOf(f, fee)
		eq(t, name, d.ExpectedValue, "30.00")
		if d.Classification != engine.ClassDivergence || d.OccurredOn != "2026-04-01" {
			t.Fatalf("%s: %s em %s", name, d.Classification, d.OccurredOn)
		}
		// Cobrado a menor: divergência favorável, sem impacto a recuperar.
		eq(t, name+" impacto", d.FinancialImpact, "0")
	}
	if d := e.FindingOf(f, late); d.OccurredOn != "2026-03-31" {
		t.Fatalf("data do fato no fuso da instância: %s", d.OccurredOn)
	}
}

// Cobrança depois do término do contrato: sem base documental, e sinalizada.
func TestChargeAfterContractEnd(t *testing.T) {
	e := audittest.New(t)
	f := dbtest.NewFixture(t, e.Admin)
	c := e.Contract(f, provider, "2025-01-01", audittest.Ptr("2026-03-15"))
	e.Clause(f, c.ID, audittest.Clause{Rate: "2.00", From: "2025-01-01", Validated: true})
	_, lastDay := e.Sale(f, "2026-03-15", "1000.00", provider, "20.00")
	_, after := e.Sale(f, "2026-03-16", "1000.00", provider, "20.00")
	e.Audit(f, "2026-03-01", "2026-03-31")
	if d := e.FindingOf(f, lastDay); d.Classification != engine.ClassRegular || d.ChargedAfterContractEnd {
		t.Fatalf("último dia do contrato: %s %v", d.Classification, d.ChargedAfterContractEnd)
	}
	d := e.FindingOf(f, after)
	if d.Classification != engine.ClassNoBasis || !d.ChargedAfterContractEnd || d.ExpectedValue != nil {
		t.Fatalf("depois do término: %s %v %v", d.Classification, d.ChargedAfterContractEnd, d.ExpectedValue)
	}
}

// Determinismo e idempotência: reexecutar com os mesmos dados não cria, não altera e dá o mesmo hash.
func TestRerunIsDeterministicAndIdempotent(t *testing.T) {
	e, f, _, _ := base(t)
	e.Sale(f, "2026-03-10", "1000.00", provider, "20.00")
	e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	e.Sale(f, "2026-03-13", "800.00", "provedor-desconhecido", "12.00")
	e.Tx(f, audittest.Tx{Day: "2026-03-14", Kind: "fee", Direction: "outflow", Gross: "49.90", Description: "Tarifa avulsa"})
	first := e.Audit(f, "2026-03-01", "2026-03-31")
	snapshot := func() (string, int, int, int) {
		var ids string
		if err := e.Admin.QueryRow(context.Background(), `SELECT string_agg(id::text || ':' || result_hash || ':' || classification, ',' ORDER BY fact_key)
			FROM audit_findings WHERE audit_id = $1 AND active`, first.ID).Scan(&ids); err != nil {
			t.Fatal(err)
		}
		return ids, e.Count(`SELECT count(*) FROM audit_findings WHERE client_id = $1`, f.ClientID),
			e.Count(`SELECT count(*) FROM audit_evidences WHERE client_id = $1`, f.ClientID),
			e.Count(`SELECT count(*) FROM audit_finding_history WHERE client_id = $1`, f.ClientID)
	}
	ids, findings, evidences, history := snapshot()
	if findings != 4 {
		t.Fatalf("quatro fatos, quatro achados: %d", findings)
	}
	for i := 0; i < 2; i++ {
		if _, err := e.Audits.RequestRun(audittest.Ctx(t), f.Scope(), first.ID, info); err != nil {
			t.Fatal(err)
		}
		again := e.Run(f, first.ID)
		var stats audits.RunStats
		if err := json.Unmarshal(again.LastRun, &stats); err != nil {
			t.Fatal(err)
		}
		if stats.Facts != 4 || stats.Created != 0 || stats.Updated != 0 || stats.Unchanged != 4 || stats.Closed != 0 {
			t.Fatalf("reexecução %d alterou algo: %+v", i+1, stats)
		}
		if *again.ResultHash != *first.ResultHash || *again.InputHash != *first.InputHash || again.RunCount != i+2 {
			t.Fatalf("hash instável na reexecução %d", i+1)
		}
		ids2, findings2, evidences2, history2 := snapshot()
		if ids2 != ids || findings2 != findings || evidences2 != evidences || history2 != history {
			t.Fatalf("reexecução %d mudou o estado: %d/%d achados, %d/%d evidências, %d/%d histórico", i+1, findings2, findings,
				evidences2, evidences, history2, history)
		}
	}
	// Execução repetida da mesma tarefa (entrega duplicada pela fila) não faz nada.
	if err := e.Audits.Execute(audittest.Ctx(t), first.ID); err != nil {
		t.Fatal(err)
	}
	if again, _ := e.Audits.GetAudit(audittest.Ctx(t), f.Scope(), first.ID); again.RunCount != 3 {
		t.Fatalf("a entrega duplicada executou de novo: %d", again.RunCount)
	}
	// Payload ilegível não é repetido.
	if err := e.Audits.HandleJob(audittest.Ctx(t), json.RawMessage(`{"audit_id":"x"}`), 1, 3); err != nil {
		t.Fatal(err)
	}
}

// Mecanismo de achado desatualizado: cláusula alterada depois de usada sinaliza o achado (BR-075).
func TestFindingBecomesStaleWhenClauseChanges(t *testing.T) {
	e, f, _, clause := base(t)
	_, fee := e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	_, other := e.Sale(f, "2026-03-13", "800.00", "provedor-desconhecido", "12.00")
	audit := e.Audit(f, "2026-03-01", "2026-03-31")
	d := e.FindingOf(f, fee)
	if len(d.StaleUses) != 0 || d.NeedsReevaluation {
		t.Fatalf("achado novo não tem pendência: %+v", d.StaleUses)
	}
	if _, err := classify(t, e, f.Scope(), d.ID, engine.ClassAboveContract, false); err != nil {
		t.Fatal(err)
	}

	// A cláusula estava errada: é corrigida para 3,50%.
	corrected, err := e.Contracts.NewVersion(audittest.Ctx(t), f.Scope(), clause.ID, contracts.VersionInput{
		Mode: "correct", ChangeReason: "Percentual transcrito errado.",
		Fields: contracts.ClauseInput{ValueRate: contracts.Opt[contracts.Decimal]{Set: true, Value: "3.50"}},
	}, contracts.Actor{UserID: &f.UserID})
	if err != nil {
		t.Fatalf("nova versão da cláusula: %v", err)
	}
	stale := e.FindingOf(f, fee)
	if len(stale.StaleUses) == 0 {
		t.Fatal("o achado que usou a cláusula deveria estar sinalizado como desatualizado")
	}
	yes := true
	list, _, err := e.Audits.ListFindings(audittest.Ctx(t), f.Scope(), audits.FindingFilter{AuditID: &audit.ID, NeedsReevaluation: &yes})
	if err != nil || len(list) != 1 || list[0].ID != d.ID {
		t.Fatalf("filtro \"precisa reavaliar\": %v %d", err, len(list))
	}
	if o := e.FindingOf(f, other); len(o.StaleUses) != 0 {
		t.Fatal("achado que não usou a cláusula não é afetado")
	}

	// Reexecutar não sobrescreve a decisão humana: o achado fica sinalizado, com o motivo.
	if _, err := e.Audits.RequestRun(audittest.Ctx(t), f.Scope(), audit.ID, info); err != nil {
		t.Fatal(err)
	}
	e.Run(f, audit.ID)
	flagged := e.FindingOf(f, fee)
	if flagged.Classification != engine.ClassAboveContract || !flagged.NeedsReevaluation || flagged.ReevaluationReason == nil {
		t.Fatalf("decisão humana preservada e sinalizada: %s %v", flagged.Classification, flagged.NeedsReevaluation)
	}
	eq(t, "valor esperado não foi reescrito por baixo da decisão", flagged.ExpectedValue, "20.00")

	// Reaberto, o achado é recalculado com a cláusula vigente. A versão corrigida ainda não foi validada
	// por humano: o novo valor esperado é só indício (BR-046).
	approver := audittest.ScopeOf(f, e.User())
	if _, err := e.Audits.ReopenFinding(audittest.Ctx(t), approver, d.ID, "Cláusula corrigida; recalcular.", info); err != nil {
		t.Fatal(err)
	}
	rerun := func() audits.FindingDetail {
		if _, err := e.Audits.RequestRun(audittest.Ctx(t), f.Scope(), audit.ID, info); err != nil {
			t.Fatal(err)
		}
		e.Run(f, audit.ID)
		return e.FindingOf(f, fee)
	}
	indication := rerun()
	eq(t, "indício com a versão corrigida", indication.ExpectedValue, "35.00")
	if indication.Classification != engine.ClassSpecialistReview || indication.FinancialImpact != nil {
		t.Fatalf("versão corrigida sem validação é indício: %s %v", indication.Classification, indication.FinancialImpact)
	}
	if _, err := e.Contracts.ValidateClause(audittest.Ctx(t), f.Scope(), corrected.ID, "validate", "conferido", contracts.Actor{UserID: &f.UserID}); err != nil {
		t.Fatal(err)
	}
	fresh := rerun()
	eq(t, "recalculado", fresh.ExpectedValue, "35.00")
	if fresh.ID != d.ID || fresh.Classification != engine.ClassRegular || fresh.NeedsReevaluation || len(fresh.StaleUses) != 0 {
		t.Fatalf("recalculado: %s reavaliar=%v usos=%d", fresh.Classification, fresh.NeedsReevaluation, len(fresh.StaleUses))
	}
}

// Reavaliação resolvida por humano, sem recalcular: fica registrado quem resolveu e por quê.
func TestResolveReevaluation(t *testing.T) {
	e, f, contract, _ := base(t)
	_, fee := e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	e.Audit(f, "2026-03-01", "2026-03-31")
	d := e.FindingOf(f, fee)
	if _, err := e.Audits.ResolveReevaluation(audittest.Ctx(t), f.Scope(), d.ID, "Nada a reavaliar aqui.", info); conflictCode(err) != "nothing_to_reevaluate" {
		t.Fatalf("sem pendência: %v", err)
	}
	// Contrato encerrado retroativamente antes do fato: o uso da cláusula fica desatualizado.
	if _, err := e.Contracts.Terminate(audittest.Ctx(t), f.Scope(), contract.ID, contracts.TerminateInput{TerminatedAt: "2026-03-05",
		Reason: "Rescisão comunicada pela contraparte."}, contracts.Actor{UserID: &f.UserID}); err != nil {
		t.Fatalf("encerramento: %v", err)
	}
	if stale := e.FindingOf(f, fee); len(stale.StaleUses) == 0 {
		t.Fatal("o encerramento do contrato deveria sinalizar o achado")
	}
	got, err := e.Audits.ResolveReevaluation(audittest.Ctx(t), f.Scope(), d.ID, "Rescisão não alcança cobranças do ciclo em curso.", info)
	if err != nil {
		t.Fatal(err)
	}
	last := got.History[len(got.History)-1]
	if len(got.StaleUses) != 0 || last.EventType != "reevaluation_resolved" || last.Actor == nil || last.Actor.ID != f.UserID {
		t.Fatalf("reavaliação resolvida: %d %+v", len(got.StaleUses), last)
	}
}

// Isolamento por cliente: fora do escopo é "não encontrado", e uma auditoria só enxerga o seu cliente.
func TestClientIsolation(t *testing.T) {
	e, a, _, _ := base(t)
	b := dbtest.NewFixture(t, e.Admin)
	cb := e.Contract(b, provider, "2025-01-01", nil)
	e.Clause(b, cb.ID, audittest.Clause{Rate: "9.00", From: "2025-01-01", Validated: true})
	_, feeA := e.Sale(a, "2026-03-11", "1000.00", provider, "35.00")
	_, feeB := e.Sale(b, "2026-03-11", "1000.00", provider, "35.00")
	auditA := e.Audit(a, "2026-03-01", "2026-03-31")
	auditB := e.Audit(b, "2026-03-01", "2026-03-31")
	fa, fb := e.FindingOf(a, feeA), e.FindingOf(b, feeB)
	// Cada cliente usa só o próprio contrato.
	eq(t, "esperado de A (2%)", fa.ExpectedValue, "20.00")
	eq(t, "esperado de B (9%)", fb.ExpectedValue, "90.00")
	if e.Count(`SELECT count(*) FROM audit_findings WHERE audit_id = $1 AND client_id <> $2`, auditA.ID, a.ClientID) != 0 {
		t.Fatal("a auditoria de A gerou achado de outro cliente")
	}

	ctx := audittest.Ctx(t)
	if _, err := e.Audits.GetAudit(ctx, a.Scope(), auditB.ID); !errors.Is(err, audits.ErrNotFound) {
		t.Fatalf("auditoria de outro cliente: %v", err)
	}
	if _, err := e.Audits.GetFinding(ctx, a.Scope(), fb.ID); !errors.Is(err, audits.ErrNotFound) {
		t.Fatalf("achado de outro cliente: %v", err)
	}
	if _, err := classify(t, e, a.Scope(), fb.ID, engine.ClassAboveContract, false); !errors.Is(err, audits.ErrNotFound) {
		t.Fatalf("classificar achado de outro cliente: %v", err)
	}
	if _, _, err := e.Audits.AddEvidence(ctx, a.Scope(), fb.ID, audits.EvidenceRequest{EvidenceType: "calculation", Note: "x"}, info); !errors.Is(err, audits.ErrNotFound) {
		t.Fatalf("evidência em achado de outro cliente: %v", err)
	}
	if _, err := e.Audits.RequestRun(ctx, a.Scope(), auditB.ID, info); !errors.Is(err, audits.ErrNotFound) {
		t.Fatalf("executar auditoria de outro cliente: %v", err)
	}
	if _, fields, err := e.Audits.CreateAudit(ctx, a.Scope(), audits.CreateAuditRequest{ClientID: b.ClientID.String(),
		PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"}, info); err != nil || len(fields) != 1 || fields[0].Code != "not_found" {
		t.Fatalf("criar auditoria para cliente fora do escopo: %v %+v", err, fields)
	}
	list, _, err := e.Audits.ListFindings(ctx, a.Scope(), audits.FindingFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list {
		if item.ClientID != a.ClientID {
			t.Fatal("a listagem vazou achado de outro cliente")
		}
	}
	// Evidência não aponta documento de outro cliente.
	docB := e.Document(b, "invoice")
	if _, fields, err := e.Audits.AddEvidence(ctx, a.Scope(), fa.ID, audits.EvidenceRequest{EvidenceType: "invoice", DocumentID: docB.String()}, info); err != nil || len(fields) != 1 {
		t.Fatalf("documento de outro cliente como evidência: %v %+v", err, fields)
	}
	analysis, err := e.Audits.FeeAnalysis(ctx, a.Scope(), audits.FeeAnalysisFilter{})
	if err != nil || len(analysis.Data) != 1 || analysis.Data[0].FeeCount != 1 {
		t.Fatalf("análise de taxas restrita ao cliente: %v %+v", err, analysis)
	}
}

// Evidências são imutáveis; remover é revogar, com motivo, e a linha permanece.
func TestEvidencesAreImmutableAndRevocable(t *testing.T) {
	e, f, _, _ := base(t)
	tx, fee := e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	run := e.ReconRun(f, "2026-03-01", "2026-03-31")
	item := e.ReconItem(f, run, audittest.ReconItem{Status: "unmatched", TxIDs: []uuid.UUID{tx}})
	e.Audit(f, "2026-03-01", "2026-03-31")
	d := e.FindingOf(f, fee)
	types := map[string]bool{}
	for _, ev := range d.Evidences {
		types[ev.EvidenceType] = true
		if ev.EvidenceType == "reconciliation_result" && (ev.ReconciliationItemID == nil || *ev.ReconciliationItemID != item) {
			t.Fatalf("evidência do resultado de conciliação: %+v", ev)
		}
	}
	for _, want := range []string{"raw_record", "contract_clause", "reconciliation_result"} {
		if !types[want] {
			t.Fatalf("o motor deveria anexar a evidência %s: %v", want, types)
		}
	}
	doc := e.Document(f, "invoice")
	req := audits.EvidenceRequest{EvidenceType: "invoice", DocumentID: doc.String(), DocumentVersion: audittest.Ptr(1),
		PageNumber: audittest.Ptr(3), Excerpt: "Taxa de 3,5% aplicada."}
	with, fields, err := e.Audits.AddEvidence(audittest.Ctx(t), f.Scope(), d.ID, req, info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("anexo: %v %+v", err, fields)
	}
	if _, _, err := e.Audits.AddEvidence(audittest.Ctx(t), f.Scope(), d.ID, req, info); conflictCode(err) != "evidence_already_attached" {
		t.Fatalf("evidência repetida: %v", err)
	}
	req.PageNumber = audittest.Ptr(99)
	if _, fields, _ := e.Audits.AddEvidence(audittest.Ctx(t), f.Scope(), d.ID, req, info); len(fields) != 1 || fields[0].Field != "page_number" {
		t.Fatalf("página além do documento: %+v", fields)
	}
	var id uuid.UUID
	for _, ev := range with.Evidences {
		if ev.EvidenceType == "invoice" {
			id = ev.ID
			if ev.Document == nil || ev.DocumentVersion == nil || *ev.DocumentVersion != 1 || *ev.PageNumber != 3 || ev.Hash == "" || !ev.Documentary {
				t.Fatalf("evidência documental: %+v", ev)
			}
		}
	}
	if err := appUpdate(t, e, f, `UPDATE audit_evidences SET excerpt = 'reescrito' WHERE id = $1`, id); err == nil {
		t.Fatal("o conteúdo de uma evidência foi alterado")
	}
	if err := appUpdate(t, e, f, `DELETE FROM audit_evidences WHERE id = $1`, id); err == nil {
		t.Fatal("uma evidência foi apagada")
	}
	if _, err := e.Audits.RevokeEvidence(audittest.Ctx(t), f.Scope(), d.ID, id, "curto", info); ruleCode(err) != "reason_required" {
		t.Fatalf("revogar sem motivo: %v", err)
	}
	after, err := e.Audits.RevokeEvidence(audittest.Ctx(t), f.Scope(), d.ID, id, "Nota fiscal de outra competência.", info)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range after.Evidences {
		if ev.ID == id {
			found = ev.RevokedAt != nil && ev.RevokedBy != nil && ev.RevokedBy.ID == f.UserID && ev.RevokeReason != nil
		}
	}
	if !found || after.History[len(after.History)-1].EventType != "evidence_revoked" {
		t.Fatalf("revogação preserva a linha, com autor e motivo: %+v", after.Evidences)
	}
	if _, err := e.Audits.RevokeEvidence(audittest.Ctx(t), f.Scope(), d.ID, id, "Nota fiscal de outra competência.", info); conflictCode(err) != "evidence_already_revoked" {
		t.Fatalf("revogar duas vezes: %v", err)
	}
}

// Aprovação da auditoria: só com a revisão concluída, e nunca por quem revisou.
func TestAuditApprovalAndSegregationOfDuties(t *testing.T) {
	e, f, _, _ := base(t)
	_, fee := e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	e.Sale(f, "2026-03-12", "1000.00", provider, "20.00")
	audit := e.Audit(f, "2026-03-01", "2026-03-31")
	if audit.PendingReview != 1 || audit.Status != audits.StatusInReview {
		t.Fatalf("um achado aguarda revisão: %d %s", audit.PendingReview, audit.Status)
	}
	approver := audittest.ScopeOf(f, e.User())
	ctx := audittest.Ctx(t)
	if _, err := e.Audits.ApproveAudit(ctx, approver, audit.ID, "", info); ruleCode(err) != "review_incomplete" {
		t.Fatalf("aprovar com revisão pendente: %v", err)
	}
	d := e.FindingOf(f, fee)
	if _, err := classify(t, e, f.Scope(), d.ID, engine.ClassAboveContract, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Audits.ApproveFinding(ctx, f.Scope(), d.ID, "", info); ruleCode(err) != "segregation_of_duties" {
		t.Fatalf("revisor aprovando o próprio achado: %v", err)
	}
	if _, err := e.Audits.ApproveAudit(ctx, f.Scope(), audit.ID, "", info); ruleCode(err) != "segregation_of_duties" {
		t.Fatalf("revisor aprovando a auditoria: %v", err)
	}
	if _, err := e.Audits.RejectFinding(ctx, approver, d.ID, "Falta citar a cláusula aplicada.", info); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Audits.ApproveAudit(ctx, approver, audit.ID, "", info); ruleCode(err) != "review_incomplete" {
		t.Fatalf("aprovar com achado devolvido: %v", err)
	}
	if _, err := classify(t, e, f.Scope(), d.ID, engine.ClassAboveContract, false); err != nil {
		t.Fatal(err)
	}
	approved, err := e.Audits.ApproveAudit(ctx, approver, audit.ID, "Conferido.", info)
	if err != nil {
		t.Fatal(err)
	}
	final := e.FindingOf(f, fee)
	if approved.Status != audits.StatusApproved || approved.ApprovedBy == nil || final.Status != audits.FindingApproved ||
		final.ApprovedBy.ID != *approver.UserID || final.ReviewedBy.ID != f.UserID {
		t.Fatalf("aprovação: %s %s", approved.Status, final.Status)
	}
	if _, err := classify(t, e, f.Scope(), d.ID, engine.ClassDuplicated, false); conflictCode(err) != "finding_locked" {
		t.Fatalf("classificar depois da aprovação: %v", err)
	}
	if len(approved.Totals) != 1 || approved.Totals[0].Currency != "BRL" {
		t.Fatalf("totais por moeda: %+v", approved.Totals)
	}
	eq(t, "impacto total", approved.Totals[0].FinancialImpact, "15.00")
}

// Totais e análise de taxas: moedas nunca somadas; sem base documental aparece à parte, nunca como taxa zero.
func TestFeeAnalysisComparesLikeWithLike(t *testing.T) {
	e, f, _, _ := base(t)
	e.Sale(f, "2026-03-10", "1000.00", provider, "20.00")
	e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	e.Sale(f, "2026-03-13", "800.00", "provedor-desconhecido", "12.00")
	usd := e.Tx(f, audittest.Tx{Day: "2026-03-14", Gross: "100.00", Currency: "USD"})
	e.Fee(f, audittest.Fee{TxID: usd, Charged: "4.00", Currency: "USD", Provider: provider})
	ctx := audittest.Ctx(t)

	before, err := e.Audits.FeeAnalysis(ctx, f.Scope(), audits.FeeAnalysisFilter{GroupBy: "provider"})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range before.Data {
		if row.ContractedStatus != "not_audited" || row.ContractedRate != nil || row.NotAuditedCount != row.FeeCount {
			t.Fatalf("antes de auditar não há taxa contratada: %+v", row)
		}
	}

	audit := e.Audit(f, "2026-03-01", "2026-03-31")
	if len(audit.Totals) != 2 {
		t.Fatalf("um total por moeda, nunca somados: %+v", audit.Totals)
	}
	for _, total := range audit.Totals {
		switch total.Currency {
		case "BRL":
			eq(t, "analisado BRL", &total.AnalyzedAmount, "67.00")
			eq(t, "impacto BRL", total.FinancialImpact, "15.00")
		case "USD":
			eq(t, "analisado USD", &total.AnalyzedAmount, "4.00")
		default:
			t.Fatalf("moeda inesperada %s", total.Currency)
		}
	}

	after, err := e.Audits.FeeAnalysis(ctx, f.Scope(), audits.FeeAnalysisFilter{GroupBy: "provider"})
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]audits.FeeAnalysisRow{}
	for _, row := range after.Data {
		rows[*row.GroupKey+"/"+row.Currency] = row
	}
	if len(rows) != 3 {
		t.Fatalf("uma linha por provedor e moeda: %d", len(rows))
	}
	brl := rows[provider+"/BRL"]
	eq(t, "cobrado", &brl.ChargedAmount, "55.00")
	eq(t, "taxa efetiva", brl.EffectiveRate, "2.75")
	eq(t, "taxa contratada", brl.ContractedRate, "2")
	eq(t, "taxa efetiva do subconjunto contratado", brl.ContractedEffectiveRate, "2.75")
	eq(t, "diferença", brl.ContractedDifference, "15.00")
	if brl.ContractedStatus != "complete" || brl.DivergenceCount != 1 || brl.NoBasisCount != 0 {
		t.Fatalf("linha BRL: %+v", brl)
	}
	unknown := rows["provedor-desconhecido/BRL"]
	if unknown.ContractedRate != nil || unknown.ContractedStatus != "no_documentary_basis" || unknown.NoBasisCount != 1 || unknown.FinancialImpact != nil {
		t.Fatalf("sem base documental não vira taxa zero nem impacto: %+v", unknown)
	}
	eq(t, "taxa efetiva do sem base", unknown.EffectiveRate, "1.5")
	usdRow := rows[provider+"/USD"]
	eq(t, "USD separado", &usdRow.ChargedAmount, "4.00")
	eq(t, "USD efetiva", usdRow.EffectiveRate, "4")
}

// Dado alterado depois da revisão humana: o motor não sobrescreve a decisão; sinaliza.
func TestHumanDecisionSurvivesRerun(t *testing.T) {
	e, f, _, _ := base(t)
	_, fee := e.Sale(f, "2026-03-11", "1000.00", provider, "35.00")
	_, removed := e.Sale(f, "2026-03-12", "1000.00", provider, "36.00")
	audit := e.Audit(f, "2026-03-01", "2026-03-31")
	d := e.FindingOf(f, fee)
	gone := e.FindingOf(f, removed)
	if _, err := classify(t, e, f.Scope(), d.ID, engine.ClassAboveContract, false); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := e.Admin.Exec(ctx, `UPDATE payment_fees SET charged_amount = 40 WHERE id = $1`, fee); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Admin.Exec(ctx, `UPDATE transactions SET deleted_at = now() WHERE id = (SELECT transaction_id FROM payment_fees WHERE id = $1)`, removed); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Audits.RequestRun(audittest.Ctx(t), f.Scope(), audit.ID, info); err != nil {
		t.Fatal(err)
	}
	e.Run(f, audit.ID)
	kept := e.FindingOf(f, fee)
	eq(t, "valor revisado preservado", &kept.ChargedValue, "35.00")
	if kept.Classification != engine.ClassAboveContract || !kept.NeedsReevaluation {
		t.Fatalf("decisão humana: %s reavaliar=%v", kept.Classification, kept.NeedsReevaluation)
	}
	closed, err := e.Audits.GetFinding(audittest.Ctx(t), f.Scope(), gone.ID)
	if err != nil {
		t.Fatal(err)
	}
	if closed.Active || closed.EndKind == nil || *closed.EndKind != "fact_removed" {
		t.Fatalf("fato removido encerra o achado nunca revisado, com motivo: %+v", closed.Finding)
	}
}
