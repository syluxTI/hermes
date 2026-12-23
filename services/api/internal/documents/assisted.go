package documents

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ops"
)

// AssistedExtraction é uma extração proposta pela camada de IA e encaminhada por uma pessoa à fila
// de validação. Nasce como sugestão (BR-103): quem a confirma é quem tem contracts.validate.
type AssistedExtraction struct {
	ManualExtraction
	// ExtractorVersion identifica o modelo e a versão do prompt que produziram a proposta.
	ExtractorVersion string
	Confidence       decimal.Decimal
}

// ValidateAssisted aplica à proposta as mesmas regras de uma extração manual, sem gravar nada.
func ValidateAssisted(in *ManualExtraction) error {
	return in.validate()
}

// CreateAssistedExtractionTx grava, na transação do chamador, uma extração com método ai_assisted e
// estado suggested. O trecho precisa existir literalmente no texto da página (BR-071): proposta cujo
// trecho não é localizado é recusada, nunca gravada como transcrição.
func (s *Service) CreateAssistedExtractionTx(ctx context.Context, tx pgx.Tx, entry ops.Entry, actor uuid.UUID,
	documentID uuid.UUID, in AssistedExtraction) (*Extraction, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	if in.Version < 1 || in.PageNumber == nil {
		return nil, invalid("A proposta precisa indicar versão e página", "page_number", "required")
	}
	doc, err := s.repo.getDocument(ctx, tx, documentID)
	if err != nil {
		return nil, err
	}
	if doc.PurgedAt != nil {
		return nil, ErrPurged
	}
	v, err := getVersion(ctx, tx, documentID, in.Version, false)
	if err != nil {
		return nil, invalid("Versão inexistente", "version", "not_found")
	}
	if v.TextStatus != TextReady {
		return nil, invalid("A versão não tem texto disponível para conferir o trecho", "version", "text_unavailable")
	}
	var (
		text    *string
		fromOCR bool
	)
	err = tx.QueryRow(ctx,
		`SELECT text, from_ocr FROM document_pages WHERE document_version_id = $1 AND page_number = $2`,
		v.ID, *in.PageNumber).Scan(&text, &fromOCR)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, invalid("A versão não tem essa página", "page_number", "not_found")
	}
	if err != nil {
		return nil, err
	}
	start, end, literal, ok := locate(deref(text), in.Excerpt, in.MatchedText)
	if !ok {
		return nil, invalid("O trecho proposto não foi encontrado no texto da página", "excerpt", "excerpt_not_found")
	}
	matched := in.MatchedText
	if matched == "" {
		matched = literal
	}
	var id uuid.UUID
	err = tx.QueryRow(ctx,
		`INSERT INTO document_extractions (client_id, document_id, document_version_id, page_number, char_start,
		        char_end, excerpt, matched_text, excerpt_located, kind, value_amount, value_currency, value_rate,
		        value_quantity, value_date, unit, extraction_method, extractor_version, confidence, from_ocr, created_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, true, $9, $10::numeric, $11, $12::numeric, $13, $14, $15,
		         'ai_assisted', $16, $17::numeric, $18, $19)
		 RETURNING id`,
		doc.ClientID, documentID, v.ID, in.PageNumber, start, end, literal, matched, in.Kind,
		decimalText(in.Amount), nullable(in.Currency), decimalText(in.Rate), in.Quantity, in.Date, in.Unit,
		nullable(in.ExtractorVersion), in.Confidence.StringFixed(4), fromOCR, actor).Scan(&id)
	if err != nil {
		return nil, err
	}
	out, err := getExtraction(ctx, tx, documentID, id, false)
	if err != nil {
		return nil, err
	}
	entry.ClientID, entry.Action, entry.EntityType, entry.EntityID = &doc.ClientID, "documents.extraction_created", "document_extraction", id.String()
	entry.After = extractionLog(out)
	return out, ops.LogTx(ctx, tx, entry)
}

// LocateExcerpt procura o trecho no texto da página, ignorando diferenças de espaçamento, e devolve
// a posição em caracteres Unicode no texto original.
func LocateExcerpt(pageText, excerpt string) (start, end int, ok bool) {
	return findNormalized(pageText, excerpt)
}
