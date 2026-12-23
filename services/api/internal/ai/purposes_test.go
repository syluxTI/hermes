package ai

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestEveryPurposeRunsUnderAIRole executa as oito finalidades de ponta a ponta contra o PostgreSQL
// real: o contexto é lido com o papel hermes_ai (só colunas concedidas), a chamada vai ao emulador
// da Messages API e a resposta vira proposta com os cinco blocos.
func TestEveryPurposeRunsUnderAIRole(t *testing.T) {
	e := newEnv(t)
	fx := e.fx
	name := "Padaria Estrela LTDA"
	txID := e.seedTx(fx, txSeed{Gross: "150.00", Fee: sp("3.00"), Description: "VENDA CARTAO Padaria Estrela LTDA", Name: &name})
	e.seedTx(fx, txSeed{Gross: "9800.00", Description: "VENDA CARTAO VALOR ATIPICO", When: at(12)})
	movID := e.seedMov(fx, "147.00", "CREDITO VENDAS PADARIA ESTRELA LTDA", &name, at(11))
	docID := e.seedDocument(fx, "CLÁUSULA 5 — A taxa de desconto (MDR) é de 2,5% sobre o valor bruto de cada venda.",
		"CLÁUSULA 9 — O prazo de liquidação é de 30 dias corridos.")
	audit := e.seedAudit(fx)
	disputeID := e.seedDispute(fx, audit, "Banco Exemplo S.A.")

	section := func(req emuRequest, prefix string) string {
		refs := refsIn(req, prefix)
		return answerJSON(refs[:1], map[string]any{"title": "Visão geral", "text": "Texto de apoio.", "source_refs": refs[:1]})
	}
	cases := []struct {
		purpose string
		req     AnalysisRequest
		answer  func(req emuRequest) string
		items   int
	}{
		{PurposeDocumentInterpretation, AnalysisRequest{EntityID: docID.String()}, func(req emuRequest) string {
			return answerJSON([]string{"page:1"}, map[string]any{"page_ref": "page:1",
				"excerpt": "A taxa de desconto (MDR) é de 2,5% sobre o valor bruto de cada venda.", "matched_text": "2,5%",
				"kind": "percentage", "unit": "percent", "value_amount": nil, "value_currency": nil, "value_rate": "2.5",
				"value_quantity": nil, "value_date": nil, "note": "Taxa contratada."})
		}, 1},
		{PurposeTransactionClassification, AnalysisRequest{EntityID: txID.String()}, func(req emuRequest) string {
			refs := refsIn(req, "transaction:")
			return answerJSON(refs, map[string]any{"transaction_ref": refs[0], "proposed_kind": "sale",
				"proposed_category": "Venda em cartão", "rationale": "A descrição indica venda em cartão."})
		}, 1},
		{PurposeAnomalyDetection, AnalysisRequest{EntityID: fx.CompanyID.String(), PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"},
			func(req emuRequest) string {
				refs := refsIn(req, "transaction:")
				return answerJSON(refs[:1], map[string]any{"transaction_refs": refs[:1], "title": "Valor fora da faixa",
					"description": "O valor destoa das demais vendas do período.", "attention": "medium"})
			}, 1},
		{PurposeReconciliationSuggestion, AnalysisRequest{EntityID: txID.String()}, func(req emuRequest) string {
			refs := refsIn(req, "movement:")
			return answerJSON(append(refsIn(req, "transaction:"), refs[0]), map[string]any{"movement_ref": refs[0],
				"rationale": "Valor próximo do líquido e data no dia seguinte."})
		}, 1},
		{PurposeAuditSummary, AnalysisRequest{EntityID: audit.AuditID.String()},
			func(req emuRequest) string { return section(req, "finding:") }, 1},
		{PurposeEvidenceOrganization, AnalysisRequest{EntityID: audit.AuditID.String()}, func(req emuRequest) string {
			finding, evidence := refsIn(req, "finding:"), refsIn(req, "evidence:")
			return answerJSON(evidence, map[string]any{"finding_ref": finding[0], "evidence_refs": evidence,
				"note": "Falta o contrato que sustentaria a tarifa."})
		}, 1},
		{PurposeDisputeGroundsDraft, AnalysisRequest{EntityID: disputeID.String()},
			func(req emuRequest) string { return section(req, "finding:") }, 1},
		{PurposeReportAssistance, AnalysisRequest{EntityID: fx.CompanyID.String(), PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"},
			func(req emuRequest) string { return section(req, "total:") }, 1},
	}
	if len(cases) != len(purposes) {
		t.Fatalf("o teste cobre %d finalidades e o sistema tem %d", len(cases), len(purposes))
	}
	for _, tc := range cases {
		t.Run(tc.purpose, func(t *testing.T) {
			e.t = t
			e.consent(fx, tc.purpose)
			e.emu.answer(tc.answer)
			tc.req.Purpose = tc.purpose
			before := e.emu.count()
			run := e.analyse(fx, tc.req)
			proposal := e.proposal(fx, run)
			if e.emu.count() != before+1 {
				t.Fatalf("esperava exatamente uma chamada ao provedor, houve %d", e.emu.count()-before)
			}
			purpose, _ := purposeOf(tc.purpose)
			sent := e.emu.last()
			if sent.Body.System != purpose.System() || sent.Body.Model != testModel {
				t.Fatalf("instruções de sistema ou modelo diferentes do versionado")
			}
			if !json.Valid(sent.Body.OutputConfig.Format.Schema) || sent.Body.OutputConfig.Format.Type != "json_schema" {
				t.Fatalf("esquema de saída ausente ou inválido na requisição")
			}
			var stored StoredOutput
			if err := json.Unmarshal(proposal.Output, &stored); err != nil {
				t.Fatal(err)
			}
			if len(stored.Items) != tc.items {
				t.Fatalf("itens na proposta: %d, esperado %d (descartados: %+v)", len(stored.Items), tc.items, stored.Discarded)
			}
			if stored.Origin.Provider != "anthropic" || stored.Origin.Model != testModel ||
				stored.Origin.PromptVersion != purpose.PromptVersion || len(stored.Origin.DataCategories) == 0 {
				t.Fatalf("origem incompleta: %+v", stored.Origin)
			}
			if proposal.Status != ProposalProposed || proposal.PromptVersion != purpose.PromptVersion {
				t.Fatalf("proposta deveria nascer aguardando decisão: %+v", proposal)
			}
			// O que saiu não carrega o nome da contraparte nem identificadores.
			user := sent.User()
			for _, forbidden := range []string{"Padaria Estrela", "PADARIA ESTRELA", "12345-6", "Banco Exemplo"} {
				if strings.Contains(user, forbidden) {
					t.Fatalf("o dado enviado contém %q, que deveria ter sido retirado: %s", forbidden, user)
				}
			}
		})
	}
	_ = movID
}

// TestOutputSchemasRespectProviderLimits confere os esquemas de saída contra as regras de esquema da
// saída estruturada: todo objeto fecha additionalProperties e lista todas as propriedades em required.
func TestOutputSchemasRespectProviderLimits(t *testing.T) {
	var walk func(path string, node any)
	walk = func(path string, node any) {
		switch v := node.(type) {
		case map[string]any:
			if v["type"] == "object" {
				if v["additionalProperties"] != false {
					t.Errorf("%s: objeto sem additionalProperties=false", path)
				}
				props, _ := v["properties"].(map[string]any)
				required, _ := v["required"].([]any)
				if len(props) != len(required) {
					t.Errorf("%s: %d propriedades e %d obrigatórias", path, len(props), len(required))
				}
			}
			for _, banned := range []string{"minimum", "maximum", "minLength", "maxLength", "pattern", "maxItems"} {
				if _, has := v[banned]; has {
					t.Errorf("%s: restrição %s não é aceita pela saída estruturada", path, banned)
				}
			}
			for key, child := range v {
				walk(path+"/"+key, child)
			}
		case []any:
			for _, child := range v {
				walk(path, child)
			}
		}
	}
	for _, purpose := range purposes {
		var schema any
		if err := json.Unmarshal(purpose.Schema(), &schema); err != nil {
			t.Fatalf("%s: esquema inválido: %v", purpose.Key, err)
		}
		walk(purpose.Key, schema)
		if strings.TrimSpace(purpose.PromptVersion) == "" || !strings.Contains(purpose.System(), contextOpen) {
			t.Errorf("%s: prompt sem versão ou sem a regra do delimitador", purpose.Key)
		}
	}
}
