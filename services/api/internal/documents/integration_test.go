package documents

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/contracts"
	"github.com/sylux/hermes/services/api/internal/documents/extract"
)

func opt[T any](value T) contracts.Opt[T] { return contracts.Opt[T]{Set: true, Value: value} }

// Fluxo inteiro da fase pelos serviços reais: documento → extração sugerida → validação humana →
// cláusula contratual apoiada na extração. A sugestão não serve de fonte antes da validação; depois
// de usada, a validação não pode ser desfeita; e o documento ganha vínculo ativo com o contrato.
func TestExtractionFeedsContractClauseOnlyAfterValidation(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	contractService := contracts.NewService(e.app)
	actor := contracts.Actor{UserID: &e.fx.UserID, RequestID: "teste-" + uuid.NewString()[:8]}

	doc := e.create(e.fx, "contract", "contrato.pdf", textPDF(t, contractLines))
	if failures := e.drain(); len(failures) != 0 {
		t.Fatal(failures)
	}
	var fee Extraction
	for _, x := range e.extractions(e.fx, doc.ID) {
		if x.MatchedText == "2,49%" {
			fee = x
		}
	}
	if fee.ID == uuid.Nil {
		t.Fatal("a taxa de 2,49% não foi sugerida")
	}

	contract, err := contractService.Create(ctx, e.fx.Scope(), contracts.ContractInput{CompanyID: e.fx.CompanyID,
		Title: "Credenciamento Alfa", CounterpartyName: "Adquirente Alfa", CounterpartyKind: "acquirer",
		DocumentID: &doc.ID, EffectiveFrom: "2026-01-01"}, actor)
	if err != nil {
		t.Fatalf("criação do contrato: %v", err)
	}
	clause := contracts.ClauseInput{ClauseType: opt("fee_rate"), Label: opt("Taxa de crédito à vista"),
		Unit: opt(extract.UnitPercent), ValueRate: opt(contracts.Decimal(*fee.ValueRate)),
		ValidFrom: opt("2026-01-01"), ExtractionID: opt(fee.ID)}

	// Sugestão ainda não validada não sustenta cláusula.
	if _, err := contractService.CreateClause(ctx, e.fx.Scope(), contract.ID, clause, actor); err == nil {
		t.Fatal("cláusula apoiada em extração não confirmada deveria ser recusada")
	}
	if _, err := e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, fee.ID, Review{Decision: "confirm"}); err != nil {
		t.Fatal(err)
	}
	created, err := contractService.CreateClause(ctx, e.fx.Scope(), contract.ID, clause, actor)
	if err != nil {
		t.Fatalf("cláusula a partir da extração confirmada: %v", err)
	}
	// O valor chega exato à cláusula, e a referência à fonte vem da extração.
	if created.ValueRate == nil || *created.ValueRate != "2.49000000" || created.Unit != extract.UnitPercent {
		t.Errorf("valor da cláusula: %+v", created)
	}
	if created.DocumentID == nil || *created.DocumentID != doc.ID || created.PageNumber == nil || *created.PageNumber != 1 ||
		created.TextExcerpt == nil || *created.TextExcerpt != fee.Excerpt || created.ExtractionMethod != MethodParser {
		t.Errorf("referência à fonte herdada da extração: %+v", created)
	}

	// A extração passa a estar em uso, e a validação não pode mais ser desfeita.
	var used Extraction
	for _, x := range e.extractions(e.fx, doc.ID) {
		if x.ID == fee.ID {
			used = x
		}
	}
	if !used.InUse || used.Status != ExtractionConfirmed {
		t.Fatalf("a extração deveria estar em uso: %+v", used)
	}
	var conflictErr *ConflictError
	_, err = e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, fee.ID, Review{Decision: "revert", Note: "engano"})
	if !errors.As(err, &conflictErr) || conflictErr.Code != "extraction_in_use" {
		t.Fatalf("reverter extração em uso deveria conflitar com extraction_in_use: %v", err)
	}

	// O documento mostra o contrato e tem vínculo ativo (impede expurgo); a lista filtra por contrato.
	full := e.get(e.fx, doc.ID)
	if len(full.Contracts) != 1 || full.Contracts[0].ID != contract.ID || full.Contracts[0].Role != "source" {
		t.Fatalf("contratos do documento: %+v", full.Contracts)
	}
	if !full.Retention.ActiveLink || full.Retention.Basis != retentionContractual || full.Retention.Until != nil {
		t.Errorf("retenção com contrato em vigor: %+v", full.Retention)
	}
	listed, _, err := e.svc.List(ctx, e.fx.Scope(), ListFilter{ContractID: &contract.ID})
	if err != nil || len(listed) != 1 || listed[0].ID != doc.ID {
		t.Errorf("filtro por contrato: %d %v", len(listed), err)
	}
}
