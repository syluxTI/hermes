package documents

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/documents/extract"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// Critério de aceite: o original nunca é alterado. Depois de todo o fluxo — leitura do texto,
// validação de extração, edição de metadados, nova versão e reprocessamento —, o que está guardado
// tem o mesmo checksum do que foi enviado, e a versão anterior continua intacta.
func TestOriginalIsNeverAltered(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	first := textPDF(t, contractLines)
	doc := e.create(e.fx, "contract", "contrato.pdf", first)
	if doc.Current.ChecksumSHA256 != sum(first) || doc.Current.FileSize != int64(len(first)) {
		t.Fatalf("checksum ou tamanho registrado difere do enviado: %+v", doc.Current)
	}
	if doc.Current.TextStatus != TextPending || doc.CurrentVersion != 1 {
		t.Fatalf("estado inicial: %+v", doc.Current)
	}
	if failures := e.drain(); len(failures) > 0 {
		t.Fatalf("leitura do texto: %v", failures)
	}

	// Decisão humana, edição de metadados e reprocessamento não tocam o conteúdo.
	extractions := e.extractions(e.fx, doc.ID)
	if len(extractions) == 0 {
		t.Fatal("nenhuma extração sugerida")
	}
	if _, err := e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, extractions[0].ID, Review{Decision: "confirm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(ctx, e.fx.Scope(), audit(e.fx), doc.ID, func(m *Metadata) error {
		m.Title = "Contrato de credenciamento revisado"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Reprocess(ctx, e.fx.Scope(), audit(e.fx), doc.ID, 0); err != nil {
		t.Fatal(err)
	}

	// Nova versão: a anterior permanece, com o mesmo conteúdo.
	second := textPDF(t, append(append([]string{}, contractLines...), "Aditivo: a taxa passa a 2,19%."))
	updated, err := e.svc.AddVersion(ctx, e.fx.Scope(), audit(e.fx), doc.ID, nil, upload("contrato-v2.pdf", second))
	if err != nil {
		t.Fatal(err)
	}
	if updated.CurrentVersion != 2 || updated.Current.ChecksumSHA256 != sum(second) {
		t.Fatalf("versão 2: %+v", updated.Current)
	}
	if failures := e.drain(); len(failures) > 0 {
		t.Fatalf("leitura do texto da versão 2: %v", failures)
	}

	for version, original := range map[int][]byte{1: first, 2: second} {
		stored := e.download(e.fx, doc.ID, version)
		if !bytes.Equal(stored, original) || sum(stored) != sum(original) {
			t.Errorf("versão %d: o armazenado difere do enviado", version)
		}
		if err := e.store.Verify(ctx, e.storedKey(doc.ID, version)); err != nil {
			t.Errorf("versão %d: o armazenamento não confere com a chave: %v", version, err)
		}
	}
	full := e.get(e.fx, doc.ID)
	if len(full.Versions) != 2 || full.Versions[1].Version != 1 || full.Versions[1].ChecksumSHA256 != sum(first) ||
		full.Versions[1].FileName != "contrato.pdf" || full.Versions[1].TextStatus != TextReady {
		t.Fatalf("a versão 1 mudou depois da versão 2: %+v", full.Versions)
	}
	if full.Title != "Contrato de credenciamento revisado" {
		t.Errorf("metadado não atualizado: %q", full.Title)
	}

	// As extrações da versão 1 continuam apontando a versão 1.
	for _, x := range e.extractions(e.fx, doc.ID) {
		if x.ID == extractions[0].ID && (x.Version != 1 || x.Status != ExtractionConfirmed) {
			t.Errorf("extração da versão 1 foi alterada: %+v", x)
		}
	}
	for _, action := range []string{"documents.uploaded", "documents.version_added", "documents.updated",
		"documents.downloaded", "documents.text_extracted", "documents.extraction_confirmed"} {
		if e.logCount(e.fx.ClientID, action) == 0 {
			t.Errorf("ação %s não ficou na trilha", action)
		}
	}
}

// O papel da aplicação não tem UPDATE no conteúdo nem DELETE; e o gatilho recusa a alteração de
// conteúdo até para quem tem o privilégio.
func TestApplicationRoleCannotAlterOrDeleteOriginal(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	doc := e.create(e.fx, "contract", "contrato.pdf", textPDF(t, contractLines))
	e.drain()
	extraction := e.extractions(e.fx, doc.ID)[0]

	denied := map[string][]any{
		`UPDATE document_versions SET checksum_sha256 = repeat('0', 64) WHERE document_id = $1`:      {doc.ID},
		`UPDATE document_versions SET storage_key = 'sha256/00/00/x' WHERE document_id = $1`:         {doc.ID},
		`UPDATE document_versions SET file_size = 1, file_name = 'outro.pdf' WHERE document_id = $1`: {doc.ID},
		`DELETE FROM document_versions WHERE document_id = $1`:                                       {doc.ID},
		`DELETE FROM documents WHERE id = $1`:                                                        {doc.ID},
		`DELETE FROM document_pages WHERE document_version_id = $1`:                                  {doc.Current.ID},
		`UPDATE document_pages SET page_number = 99 WHERE document_version_id = $1`:                  {doc.Current.ID},
		`DELETE FROM document_extractions WHERE id = $1`:                                             {extraction.ID},
		`UPDATE document_extractions SET excerpt = 'outro', value_rate = 9 WHERE id = $1`:            {extraction.ID},
		`UPDATE document_extractions SET document_version_id = gen_random_uuid() WHERE id = $1`:      {extraction.ID},
	}
	for statement, args := range denied {
		err := e.app.InScope(ctx, e.fx.Scope(), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, statement, args...)
			return err
		})
		if pgCode(err) != "42501" {
			t.Errorf("%s: esperava privilégio insuficiente (42501), veio %v", statement, err)
		}
	}

	// Mesmo o dono do esquema é barrado pelo gatilho ao tentar mudar o conteúdo de uma versão.
	_, err := e.admin.Exec(ctx, `UPDATE document_versions SET checksum_sha256 = repeat('0', 64) WHERE document_id = $1`, doc.ID)
	if pgCode(err) != "23001" {
		t.Errorf("o gatilho de imutabilidade deveria recusar a alteração (23001), veio %v", err)
	}
	if got := e.get(e.fx, doc.ID).Current.ChecksumSHA256; got != doc.Current.ChecksumSHA256 {
		t.Errorf("checksum mudou: %s", got)
	}
}

// Critério de aceite: toda extração referencia documento e trecho. Cada sugestão do extrator aponta
// documento, versão, página e a posição exata do trecho literal, com método, versão e confiança.
func TestExtractionReferencesDocumentPageAndLiteralExcerpt(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	second := []string{"Página dois.", "Cláusula 12. O repasse ocorre em D+30 e a mensalidade é de R$ 1.234,56."}
	doc := e.create(e.fx, "contract", "contrato.pdf", textPDF(t, contractLines, second))
	if failures := e.drain(); len(failures) > 0 {
		t.Fatalf("leitura: %v", failures)
	}
	current := e.get(e.fx, doc.ID).Current
	if current.TextStatus != TextReady || current.PageCount == nil || *current.PageCount != 2 || current.OCRApplied {
		t.Fatalf("versão lida: %+v", current)
	}
	if current.ExtractorVersion == nil || *current.ExtractorVersion != extract.Version {
		t.Errorf("versão do extrator não gravada: %v", current.ExtractorVersion)
	}
	pages, err := e.svc.Pages(ctx, e.fx.Scope(), doc.ID, 0)
	if err != nil || len(pages.Pages) != 2 {
		t.Fatalf("páginas: %v %+v", err, pages)
	}
	text := map[int][]rune{}
	for _, p := range pages.Pages {
		text[p.PageNumber] = []rune(*p.Text)
	}

	extractions := e.extractions(e.fx, doc.ID)
	byMatch := map[string]Extraction{}
	for _, x := range extractions {
		if x.DocumentID != doc.ID || x.DocumentVersionID != current.ID || x.Version != 1 {
			t.Errorf("extração sem referência ao documento e à versão: %+v", x)
		}
		if x.PageNumber == nil || x.CharStart == nil || x.CharEnd == nil || !x.ExcerptLocated {
			t.Fatalf("extração sem página ou posição: %+v", x)
		}
		page := text[*x.PageNumber]
		if got := string(page[*x.CharStart:*x.CharEnd]); got != x.MatchedText {
			t.Errorf("a posição não recorta o termo: %q ≠ %q", got, x.MatchedText)
		}
		if !strings.Contains(string(page), x.Excerpt) || !strings.Contains(x.Excerpt, x.MatchedText) {
			t.Errorf("trecho não é literal da página %d: %q", *x.PageNumber, x.Excerpt)
		}
		if x.ExtractionMethod != MethodParser || x.ExtractorVersion == nil || *x.ExtractorVersion != extract.Version {
			t.Errorf("método ou versão do extrator ausente: %+v", x)
		}
		if x.Status != ExtractionSuggested || x.ReviewedBy != nil || x.FromOCR {
			t.Errorf("extração nasce como sugestão sem revisor: %+v", x)
		}
		if c := decimal.RequireFromString(x.Confidence); c.LessThanOrEqual(decimal.Zero) || c.GreaterThan(decimal.NewFromInt(1)) {
			t.Errorf("confiança fora de (0, 1]: %s", x.Confidence)
		}
		byMatch[x.MatchedText] = x
	}

	fee := byMatch["2,49%"]
	if fee.Kind != extract.KindPercentage || fee.ValueRate == nil || *fee.ValueRate != "2.49000000" || fee.Unit != extract.UnitPercent {
		t.Errorf("taxa de 2,49%%: %+v", fee)
	}
	if fee.ValueAmount != nil || fee.ValueQuantity != nil || fee.ValueDate != nil {
		t.Errorf("valores que não existem devem ser nulos: %+v", fee)
	}
	fixed := byMatch["R$ 0,39"]
	if fixed.ValueAmount == nil || *fixed.ValueAmount != "0.390000" || *fixed.ValueCurrency != "BRL" {
		t.Errorf("tarifa fixa: %+v", fixed)
	}
	interest := byMatch["1% ao mês"]
	if interest.Kind != extract.KindInterest || interest.Unit != extract.UnitPercentPerMonth {
		t.Errorf("juros: %+v", interest)
	}
	monthly := byMatch["R$ 1.234,56"]
	if monthly.PageNumber == nil || *monthly.PageNumber != 2 || *monthly.ValueAmount != "1234.560000" {
		t.Errorf("valor da página 2: %+v", monthly)
	}
	settlement := byMatch["D+30"]
	if settlement.ValueQuantity == nil || *settlement.ValueQuantity != 30 || *settlement.PageNumber != 2 {
		t.Errorf("prazo de repasse: %+v", settlement)
	}

	// Reaplicar o extrator não duplica nem altera sugestões.
	result, err := e.svc.Reprocess(ctx, e.fx.Scope(), audit(e.fx), doc.ID, 0)
	if err != nil || result.Queued || result.NewSuggestions != 0 {
		t.Fatalf("reprocessamento: %+v %v", result, err)
	}
	if again := e.extractions(e.fx, doc.ID); len(again) != len(extractions) {
		t.Errorf("reprocessar duplicou extrações: %d → %d", len(extractions), len(again))
	}
}

// Nada extraído vale como fato sem validação humana: a decisão tem autor, instante e justificativa,
// e pode ser revertida com histórico.
func TestExtractionOnlyBecomesFactByHumanDecision(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	doc := e.create(e.fx, "contract", "contrato.pdf", textPDF(t, contractLines))
	e.drain()
	extractions := e.extractions(e.fx, doc.ID)
	target, other := extractions[0], extractions[1]

	confirmed, err := e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, target.ID, Review{Decision: "confirm", Note: "Conferido com o original"})
	if err != nil {
		t.Fatal(err)
	}
	if confirmed.Status != ExtractionConfirmed || confirmed.ReviewedBy == nil || confirmed.ReviewedBy.ID != e.fx.UserID ||
		confirmed.ReviewedAt == nil || confirmed.ReviewNote == nil {
		t.Fatalf("confirmação sem autor, instante ou nota: %+v", confirmed)
	}
	// Decidir de novo exige reverter antes.
	var conflictErr *ConflictError
	if _, err := e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, target.ID, Review{Decision: "reject", Note: "x"}); !errors.As(err, &conflictErr) {
		t.Fatalf("decidir duas vezes deveria conflitar: %v", err)
	}
	// Rejeitar e reverter exigem justificativa.
	var validation *ValidationError
	if _, err := e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, other.ID, Review{Decision: "reject"}); !errors.As(err, &validation) {
		t.Fatalf("rejeição sem justificativa deveria falhar: %v", err)
	}
	rejected, err := e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, other.ID, Review{Decision: "reject", Note: "Valor de outra cláusula"})
	if err != nil || rejected.Status != ExtractionRejected {
		t.Fatalf("rejeição: %+v %v", rejected, err)
	}
	if _, err := e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, target.ID, Review{Decision: "revert"}); !errors.As(err, &validation) {
		t.Fatalf("reversão sem justificativa deveria falhar: %v", err)
	}
	reverted, err := e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, target.ID, Review{Decision: "revert", Note: "Confirmado por engano"})
	if err != nil || reverted.Status != ExtractionSuggested || reverted.ReviewedBy != nil {
		t.Fatalf("reversão: %+v %v", reverted, err)
	}
	for action, want := range map[string]int{"documents.extraction_confirmed": 1, "documents.extraction_rejected": 1,
		"documents.extraction_reverted": 1} {
		if got := e.logCount(e.fx.ClientID, action); got != want {
			t.Errorf("trilha de %s: %d", action, got)
		}
	}
	counts := e.get(e.fx, doc.ID).ExtractionCounts
	if counts.Confirmed != 0 || counts.Rejected != 1 || counts.Suggested != len(extractions)-1 {
		t.Errorf("contagem por estado: %+v", counts)
	}

	// O banco também recusa decisão sem autor.
	_, err = e.admin.Exec(ctx, `UPDATE document_extractions SET status = 'confirmed' WHERE id = $1`, target.ID)
	if pgCode(err) != "23514" {
		t.Errorf("confirmar sem revisor deveria violar a restrição (23514), veio %v", err)
	}
}

// BR-014: valor vindo de OCR nunca é confirmado sem conferência explícita, e o documento registra
// que houve OCR e com qual confiança.
func TestOCRValueRequiresExplicitConfirmation(t *testing.T) {
	ocr := &fakeOCR{text: "A taxa contratada é de 2,49% sobre o valor bruto.", confidence: 0.8}
	e := newEnv(t, ocr)
	ctx := ctxT(t)
	doc := e.create(e.fx, "contract", "digitalizado.pdf", scannedPDF(t, 40))
	if failures := e.drain(); len(failures) > 0 {
		t.Fatalf("leitura com OCR: %v", failures)
	}
	current := e.get(e.fx, doc.ID).Current
	if !current.OCRApplied || current.OCRConfidence == nil || *current.OCRConfidence != "0.8000" ||
		current.OCREngine == nil || *current.OCREngine != "ocr-de-teste" {
		t.Fatalf("o documento deveria registrar o OCR e a confiança: %+v", current)
	}
	pages, err := e.svc.Pages(ctx, e.fx.Scope(), doc.ID, 0)
	if err != nil || len(pages.Pages) != 1 || !pages.Pages[0].FromOCR || *pages.Pages[0].OCRConfidence != "0.8000" {
		t.Fatalf("página de OCR: %+v %v", pages, err)
	}
	extractions := e.extractions(e.fx, doc.ID)
	if len(extractions) != 1 {
		t.Fatalf("esperava uma extração, vieram %d", len(extractions))
	}
	x := extractions[0]
	// Confiança da regra genérica (0,75) ponderada pela do OCR (0,8).
	if !x.FromOCR || x.Confidence != "0.6000" || x.Status != ExtractionSuggested {
		t.Fatalf("extração de OCR: %+v", x)
	}

	var validation *ValidationError
	_, err = e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, x.ID, Review{Decision: "confirm"})
	if !errors.As(err, &validation) || validation.Fields[0].Code != "ocr_unconfirmed" {
		t.Fatalf("confirmar valor de OCR sem conferência deveria falhar com ocr_unconfirmed: %v", err)
	}
	if got := e.extractions(e.fx, doc.ID)[0].Status; got != ExtractionSuggested {
		t.Fatalf("a extração não pode ter sido confirmada: %s", got)
	}
	confirmed, err := e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, x.ID, Review{Decision: "confirm", ConfirmOCR: true})
	if err != nil || confirmed.Status != ExtractionConfirmed || !confirmed.OCRConfirmed {
		t.Fatalf("confirmação com conferência: %+v %v", confirmed, err)
	}

	// O banco recusa confirmar valor de OCR sem a conferência, mesmo com revisor.
	if _, err := e.svc.ReviewExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, x.ID, Review{Decision: "revert", Note: "teste"}); err != nil {
		t.Fatal(err)
	}
	err = e.app.InScope(ctx, e.fx.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE document_extractions SET status = 'confirmed', reviewed_by = $2, reviewed_at = now()
			WHERE id = $1`, x.ID, e.fx.UserID)
		return err
	})
	if pgCode(err) != "23514" {
		t.Errorf("confirmar OCR sem conferência deveria violar a restrição (23514), veio %v", err)
	}
}

// Sem motor de OCR, documento digitalizado falha com o motivo e nenhum texto ou valor é inventado.
func TestScannedDocumentWithoutOCRFailsHonestly(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	data := scannedPDF(t, 60)
	doc := e.create(e.fx, "receipt", "comprovante.pdf", data)
	failures := e.drain()
	if len(failures) != 1 {
		t.Fatalf("a tarefa deveria falhar de forma definitiva: %v", failures)
	}
	current := e.get(e.fx, doc.ID).Current
	if current.TextStatus != TextFailed || current.TextFailure == nil || !strings.Contains(*current.TextFailure, "OCR") {
		t.Fatalf("estado da leitura: %+v", current)
	}
	pages, err := e.svc.Pages(ctx, e.fx.Scope(), doc.ID, 0)
	if err != nil || len(pages.Pages) != 0 || len(e.extractions(e.fx, doc.ID)) != 0 {
		t.Fatalf("não deveria haver texto nem extração: %+v %v", pages, err)
	}
	// O original segue preservado e baixável.
	if !bytes.Equal(e.download(e.fx, doc.ID, 0), data) {
		t.Error("o original deveria estar intacto")
	}
	// Reprocessar devolve a leitura para a fila, com nova tentativa.
	result, err := e.svc.Reprocess(ctx, e.fx.Scope(), audit(e.fx), doc.ID, 0)
	if err != nil || !result.Queued || result.Document.Current.TextStatus != TextPending {
		t.Fatalf("reprocessamento: %+v %v", result, err)
	}
}

// Formato sem leitor: o original é guardado, o estado diz a verdade, e a extração manual é aceita
// como transcrição (trecho não localizado).
func TestUnsupportedFormatIsStoredAndDeclared(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	binary := append([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 1}, bytes.Repeat([]byte{0, 7, 255}, 200)...)
	doc := e.create(e.fx, "receipt", "foto.png", binary)
	if failures := e.drain(); len(failures) != 0 {
		t.Fatalf("formato sem leitor não é erro da tarefa: %v", failures)
	}
	current := e.get(e.fx, doc.ID).Current
	if current.TextStatus != TextUnsupported || current.TextFailure == nil {
		t.Fatalf("estado: %+v", current)
	}
	if !bytes.Equal(e.download(e.fx, doc.ID, 0), binary) {
		t.Error("o original deveria estar intacto")
	}
	amount := decimal.RequireFromString("150.5")
	manual, err := e.svc.CreateExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, ManualExtraction{
		Excerpt: "Valor pago: R$ 150,50", Kind: extract.KindMonetaryValue, Unit: extract.UnitCurrency,
		Amount: &amount, Currency: "brl"})
	if err != nil {
		t.Fatal(err)
	}
	if manual.ExcerptLocated || manual.PageNumber != nil || manual.CharStart != nil || manual.ExtractionMethod != MethodManual ||
		*manual.ValueAmount != "150.500000" || *manual.ValueCurrency != "BRL" || manual.Status != ExtractionSuggested {
		t.Fatalf("extração manual transcrita: %+v", manual)
	}
}

// Extração manual sobre texto lido precisa citar a página: o trecho tem de existir nela.
func TestManualExtractionMustQuoteThePage(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	text := "CONTRATO\n\nCláusula 3. A anuidade é de R$ 1.200,00,\npaga em 12 parcelas.\fPágina 2: multa de 10%."
	doc := e.create(e.fx, "contract", "contrato.txt", []byte(text))
	if failures := e.drain(); len(failures) != 0 {
		t.Fatalf("leitura de texto puro: %v", failures)
	}
	current := e.get(e.fx, doc.ID).Current
	if current.TextStatus != TextReady || *current.PageCount != 2 || current.DetectedFormat != "text" {
		t.Fatalf("texto puro: %+v", current)
	}
	page := 1
	rate := decimal.RequireFromString("10")
	var validation *ValidationError
	_, err := e.svc.CreateExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, ManualExtraction{PageNumber: &page,
		Excerpt: "multa de 10%", Kind: extract.KindPenalty, Unit: extract.UnitPercent, Rate: &rate})
	if !errors.As(err, &validation) || validation.Fields[0].Code != "excerpt_not_found" {
		t.Fatalf("trecho que não está na página 1 deveria ser recusado: %v", err)
	}
	_, err = e.svc.CreateExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, ManualExtraction{
		Excerpt: "multa de 10%", Kind: extract.KindPenalty, Unit: extract.UnitPercent, Rate: &rate})
	if !errors.As(err, &validation) || validation.Fields[0].Field != "page_number" {
		t.Fatalf("sem página deveria ser recusado: %v", err)
	}

	// O trecho digitado com outro espaçamento é localizado, e o que fica gravado é o literal da página.
	quantity := 12
	manual, err := e.svc.CreateExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, ManualExtraction{PageNumber: &page,
		Excerpt: "A anuidade é de R$ 1.200,00, paga em 12 parcelas.", MatchedText: "12 parcelas",
		Kind: extract.KindDeadline, Unit: extract.UnitMonths, Quantity: &quantity})
	if err != nil {
		t.Fatal(err)
	}
	if !manual.ExcerptLocated || manual.Excerpt != "A anuidade é de R$ 1.200,00,\npaga em 12 parcelas." {
		t.Fatalf("trecho literal: %+v", manual)
	}
	runes := []rune(strings.Split(text, "\f")[0])
	if got := string(runes[*manual.CharStart:*manual.CharEnd]); got != "12 parcelas" {
		t.Errorf("posição do termo: %q", got)
	}
	if manual.Confidence != "1.0000" || manual.CreatedBy == nil || manual.CreatedBy.ID != e.fx.UserID {
		t.Errorf("autor e confiança da extração manual: %+v", manual)
	}

	// Unidade e valor coerentes: percentual sem taxa é recusado.
	_, err = e.svc.CreateExtraction(ctx, e.fx.Scope(), audit(e.fx), doc.ID, ManualExtraction{PageNumber: &page,
		Excerpt: "A anuidade", Kind: extract.KindPercentage, Unit: extract.UnitPercent})
	if !errors.As(err, &validation) || validation.Fields[0].Field != "value_rate" {
		t.Fatalf("percentual sem taxa: %v", err)
	}
}

// Planilha (tabela de taxas) vira texto por página, com as células separadas.
func TestSpreadsheetIsReadAsText(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	csv := "Modalidade;Bandeira;Taxa\nCrédito à vista;Visa;2,49%\nDébito;Visa;1,19%\n"
	doc := e.create(e.fx, "fee_table", "tabela-de-taxas.csv", []byte(csv))
	if failures := e.drain(); len(failures) != 0 {
		t.Fatalf("leitura da planilha: %v", failures)
	}
	pages, err := e.svc.Pages(ctx, e.fx.Scope(), doc.ID, 0)
	if err != nil || len(pages.Pages) != 1 || !strings.Contains(*pages.Pages[0].Text, "Crédito à vista | Visa | 2,49%") {
		t.Fatalf("texto da planilha: %+v %v", pages, err)
	}
	if len(pages.Version.Warnings) == 0 {
		t.Error("a conversão de planilha em texto deveria ser avisada")
	}
	rates := 0
	for _, x := range e.extractions(e.fx, doc.ID) {
		if x.Kind == extract.KindPercentage {
			rates++
		}
	}
	if rates != 2 {
		t.Errorf("esperava duas taxas sugeridas, vieram %d", rates)
	}
}

// O mesmo conteúdo não é guardado duas vezes para o mesmo cliente, e a recusa não apaga o original.
func TestDuplicateContentIsRefused(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	data := textPDF(t, contractLines)
	doc := e.create(e.fx, "contract", "contrato.pdf", data)

	var dup *DuplicateError
	_, err := e.svc.Create(ctx, e.fx.Scope(), audit(e.fx), Metadata{CompanyID: &e.fx.CompanyID, DocType: "contract"}, upload("copia.pdf", data))
	if !errors.As(err, &dup) || dup.DocumentID != doc.ID || dup.SameDocument {
		t.Fatalf("reenvio do mesmo arquivo: %v", err)
	}
	_, err = e.svc.AddVersion(ctx, e.fx.Scope(), audit(e.fx), doc.ID, nil, upload("contrato.pdf", data))
	if !errors.As(err, &dup) || !dup.SameDocument {
		t.Fatalf("nova versão idêntica: %v", err)
	}
	if !bytes.Equal(e.download(e.fx, doc.ID, 0), data) {
		t.Fatal("a recusa da duplicata não pode remover o original")
	}
	if got := e.get(e.fx, doc.ID); got.CurrentVersion != 1 || len(got.Versions) != 1 {
		t.Errorf("nenhuma versão deveria ter sido criada: %+v", got.Versions)
	}

	// Outro cliente pode guardar o mesmo conteúdo: são documentos distintos sobre o mesmo objeto.
	other := e.fixture()
	otherDoc := e.create(other, "contract", "contrato.pdf", data)
	if otherDoc.ID == doc.ID || otherDoc.ClientID != other.ClientID {
		t.Fatalf("documento do outro cliente: %+v", otherDoc)
	}

	// Arquivo vazio é recusado sem deixar registro.
	var validation *ValidationError
	_, err = e.svc.Create(ctx, e.fx.Scope(), audit(e.fx), Metadata{CompanyID: &e.fx.CompanyID, DocType: "other"}, upload("vazio.pdf", nil))
	if !errors.As(err, &validation) || validation.Fields[0].Code != "empty_file" {
		t.Fatalf("arquivo vazio: %v", err)
	}
}

// Isolamento entre clientes: nada de um cliente é visível, baixável ou alterável pelo escopo de outro.
func TestIsolationBetweenClients(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	other := e.fixture()
	doc := e.create(e.fx, "contract", "contrato.pdf", textPDF(t, contractLines))
	e.drain()
	extraction := e.extractions(e.fx, doc.ID)[0]

	if _, err := e.svc.Get(ctx, other.Scope(), doc.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("leitura por outro cliente: %v", err)
	}
	if _, err := e.svc.Open(ctx, other.Scope(), audit(other), doc.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("download por outro cliente: %v", err)
	}
	if _, err := e.svc.Pages(ctx, other.Scope(), doc.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("texto por outro cliente: %v", err)
	}
	if _, err := e.svc.Extractions(ctx, other.Scope(), doc.ID, ExtractionFilter{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("extrações por outro cliente: %v", err)
	}
	if _, err := e.svc.AddVersion(ctx, other.Scope(), audit(other), doc.ID, nil, upload("x.pdf", []byte("outro conteúdo"))); !errors.Is(err, ErrNotFound) {
		t.Errorf("nova versão por outro cliente: %v", err)
	}
	if _, err := e.svc.Update(ctx, other.Scope(), audit(other), doc.ID, func(m *Metadata) error { m.Title = "x"; return nil }); !errors.Is(err, ErrNotFound) {
		t.Errorf("edição por outro cliente: %v", err)
	}
	if _, err := e.svc.ReviewExtraction(ctx, other.Scope(), audit(other), doc.ID, extraction.ID, Review{Decision: "confirm"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("validação por outro cliente: %v", err)
	}
	if _, err := e.svc.Reprocess(ctx, other.Scope(), audit(other), doc.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("reprocessamento por outro cliente: %v", err)
	}
	listed, _, err := e.svc.List(ctx, other.Scope(), ListFilter{})
	if err != nil || len(listed) != 0 {
		t.Errorf("a lista do outro cliente deveria estar vazia: %d %v", len(listed), err)
	}

	// Enviar para a empresa de outro cliente, ou vincular conta de outro cliente, é recusado.
	var validation *ValidationError
	_, err = e.svc.Create(ctx, other.Scope(), audit(other), Metadata{CompanyID: &e.fx.CompanyID, DocType: "other"}, upload("a.txt", []byte("conteúdo a")))
	if !errors.As(err, &validation) || validation.Fields[0].Field != "company_id" {
		t.Errorf("empresa de outro cliente: %v", err)
	}
	unrestricted := db.UnrestrictedScope(&e.fx.UserID)
	_, err = e.svc.Create(ctx, unrestricted, audit(e.fx), Metadata{CompanyID: &e.fx.CompanyID, DocType: "other",
		FinancialAccountID: &other.AccountID}, upload("b.txt", []byte("conteúdo b")))
	if !errors.As(err, &validation) || validation.Fields[0].Field != "financial_account_id" {
		t.Errorf("conta de outro cliente: %v", err)
	}

	// A tarefa só enxerga o cliente dela: um identificador de versão trocado não alcança outra carteira.
	pending := e.create(e.fx, "other", "pendente.txt", []byte("taxa de 3%"))
	var taskID uuid.UUID
	var payload string
	if err := e.admin.QueryRow(ctx, `SELECT id, payload::text FROM tasks WHERE client_id = $1 AND queue = $2 AND status = 'queued'`,
		e.fx.ClientID, QueueName).Scan(&taskID, &payload); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.HandleExtract(ctx, jobOf(taskID, other.ClientID, payload)); err != nil {
		t.Fatalf("tarefa com cliente trocado deveria ser ignorada sem erro: %v", err)
	}
	if got := e.get(e.fx, pending.ID).Current.TextStatus; got != TextPending {
		t.Errorf("a versão não deveria ter sido processada por tarefa de outro cliente: %s", got)
	}
}

// Filtros e busca da biblioteca, inclusive no texto extraído.
func TestListFiltersAndSearch(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	contract := e.create(e.fx, "contract", "contrato.pdf", textPDF(t, contractLines), func(m *Metadata) {
		m.Title = "Contrato Adquirente Alfa"
		m.FinancialAccountID = &e.fx.AccountID
	})
	receipt := e.create(e.fx, "receipt", "recibo.txt", []byte("Recibo de pagamento da mensalidade de janeiro."),
		func(m *Metadata) { m.Title = "Recibo de janeiro" })
	e.drain()

	list := func(f ListFilter) []uuid.UUID {
		t.Helper()
		docs, _, err := e.svc.List(ctx, e.fx.Scope(), f)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]uuid.UUID, len(docs))
		for i, d := range docs {
			ids[i] = d.ID
		}
		return ids
	}
	only := func(name string, got []uuid.UUID, want uuid.UUID) {
		t.Helper()
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if got := list(ListFilter{}); len(got) != 2 || got[0] != receipt.ID {
		t.Errorf("lista completa, mais recente primeiro: %v", got)
	}
	only("tipo", list(ListFilter{DocType: "contract"}), contract.ID)
	only("título", list(ListFilter{Query: "adquirente"}), contract.ID)
	only("nome do arquivo", list(ListFilter{Query: "recibo.txt"}), receipt.ID)
	only("conta", list(ListFilter{FinancialAccountID: &e.fx.AccountID}), contract.ID)
	only("empresa e tipo", list(ListFilter{CompanyID: &e.fx.CompanyID, DocType: "receipt"}), receipt.ID)
	if got := list(ListFilter{Query: "IPCA"}); len(got) != 0 {
		t.Errorf("sem in_text a busca não olha o texto: %v", got)
	}
	only("busca no texto", list(ListFilter{Query: "IPCA", InText: true}), contract.ID)
	only("extrações pendentes", list(ListFilter{PendingExtractions: true}), contract.ID)

	// Paginação por cursor, estável.
	first, next, err := e.svc.List(ctx, e.fx.Scope(), ListFilter{Limit: 1})
	if err != nil || len(first) != 1 || next == "" {
		t.Fatalf("primeira página: %d %q %v", len(first), next, err)
	}
	second, end, err := e.svc.List(ctx, e.fx.Scope(), ListFilter{Limit: 1, Cursor: next})
	if err != nil || len(second) != 1 || end != "" || second[0].ID == first[0].ID {
		t.Fatalf("segunda página: %d %q %v", len(second), end, err)
	}
	if _, _, err := e.svc.List(ctx, e.fx.Scope(), ListFilter{Cursor: "###"}); !errors.Is(err, errInvalidCursor) {
		t.Errorf("cursor inválido: %v", err)
	}
}

// Versão parada sem tarefa viva é encerrada como falha, com o motivo.
func TestReconcileStuckVersions(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	doc := e.create(e.fx, "other", "nota.txt", []byte("Texto qualquer."))
	// A tarefa some (cancelada) e a versão fica antiga.
	if _, err := e.admin.Exec(ctx, `DELETE FROM tasks WHERE client_id = $1 AND queue = $2`, e.fx.ClientID, QueueName); err != nil {
		t.Fatal(err)
	}
	err := pgx.BeginFunc(ctx, e.admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE document_versions SET updated_at = now() - interval '10 minutes' WHERE document_id = $1`, doc.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.reconcileStuck(ctx, e.clients); err != nil || n != 1 {
		t.Fatalf("reconciliação: %d versão(ões), erro %v", n, err)
	}
	current := e.get(e.fx, doc.ID).Current
	if current.TextStatus != TextFailed || current.TextFailure == nil || *current.TextFailure != reasonTaskGone {
		t.Fatalf("versão presa: %+v", current)
	}
	if err := e.store.Verify(ctx, e.storedKey(doc.ID, 1)); err != nil {
		t.Errorf("o original deveria seguir no armazenamento: %v", err)
	}
}
