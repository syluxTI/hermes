package ai

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/documents"
)

// itemValidator confere os itens de uma resposta contra o contexto enviado. O que não confere é
// descartado com o motivo; o que resta é normalizado para a forma gravada na proposta. Erro
// devolvido rejeita a resposta inteira.
type itemValidator func(raw []json.RawMessage, data *contextData) ([]any, []Discarded, error)

func discard(kind, reason, detail string) Discarded {
	return Discarded{Kind: kind, Reason: reason, Detail: truncate(detail, 160)}
}

// DocumentItem é uma extração proposta e já conferida contra o texto da página.
type DocumentItem struct {
	Version       int     `json:"version"`
	PageNumber    int     `json:"page_number"`
	CharStart     int     `json:"char_start"`
	CharEnd       int     `json:"char_end"`
	Excerpt       string  `json:"excerpt"`
	MatchedText   string  `json:"matched_text"`
	Kind          string  `json:"kind"`
	Unit          string  `json:"unit"`
	ValueAmount   *string `json:"value_amount"`
	ValueCurrency *string `json:"value_currency"`
	ValueRate     *string `json:"value_rate"`
	ValueQuantity *int    `json:"value_quantity"`
	ValueDate     *string `json:"value_date"`
	Note          string  `json:"note"`
}

// extraction converte o item gravado na entrada do módulo de documentos.
func (d DocumentItem) extraction() (documents.ManualExtraction, error) {
	page := d.PageNumber
	m := documents.ManualExtraction{Version: d.Version, PageNumber: &page, Excerpt: d.Excerpt, MatchedText: d.MatchedText,
		Kind: d.Kind, Unit: d.Unit, Quantity: d.ValueQuantity}
	if d.ValueCurrency != nil {
		m.Currency = *d.ValueCurrency
	}
	var err error
	if m.Amount, err = parseDecimal(d.ValueAmount); err != nil {
		return m, err
	}
	if m.Rate, err = parseDecimal(d.ValueRate); err != nil {
		return m, err
	}
	if d.ValueDate != nil && strings.TrimSpace(*d.ValueDate) != "" {
		date, err := time.Parse("2006-01-02", strings.TrimSpace(*d.ValueDate))
		if err != nil {
			return m, err
		}
		m.Date = &date
	}
	return m, nil
}

func parseDecimal(value *string) (*decimal.Decimal, error) {
	if value == nil || strings.TrimSpace(*value) == "" {
		return nil, nil
	}
	parsed, err := decimal.NewFromString(strings.TrimSpace(*value))
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

func decimalString(value *decimal.Decimal) *string {
	if value == nil {
		return nil
	}
	text := value.String()
	return &text
}

// validateDocumentItems confere cada trecho contra o texto da página (BR-071): trecho que não existe
// literalmente no documento é descartado. A posição é achada no texto mascarado, que tem o mesmo
// comprimento do original, e o trecho gravado é o do original.
func validateDocumentItems(raw []json.RawMessage, data *contextData) ([]any, []Discarded, error) {
	var (
		items     []any
		discarded []Discarded
	)
	seen := map[string]bool{}
	for _, entry := range raw {
		var in struct {
			PageRef       string  `json:"page_ref"`
			Excerpt       string  `json:"excerpt"`
			MatchedText   string  `json:"matched_text"`
			Kind          string  `json:"kind"`
			Unit          string  `json:"unit"`
			ValueAmount   *string `json:"value_amount"`
			ValueCurrency *string `json:"value_currency"`
			ValueRate     *string `json:"value_rate"`
			ValueQuantity *int    `json:"value_quantity"`
			ValueDate     *string `json:"value_date"`
			Note          string  `json:"note"`
		}
		if err := decodeStrict(entry, &in); err != nil {
			return nil, nil, rejectOutput("item de extração fora do esquema: %v", err)
		}
		number, err := strconv.Atoi(strings.TrimPrefix(in.PageRef, "page:"))
		page, sent := data.pages[number]
		if err != nil || !sent || !strings.HasPrefix(in.PageRef, "page:") {
			discarded = append(discarded, discard("extraction", "unknown_page", in.PageRef))
			continue
		}
		start, end, found := documents.LocateExcerpt(page.masked, in.Excerpt)
		if !found {
			discarded = append(discarded, discard("extraction", "excerpt_not_found", in.Excerpt))
			continue
		}
		original, masked := []rune(page.original), []rune(page.masked)
		literal := string(original[start:end])
		matched := ""
		if ms, me, ok := documents.LocateExcerpt(string(masked[start:end]), in.MatchedText); ok {
			matched = string(original[start+ms : start+me])
		}
		item := DocumentItem{Version: data.documentVersion, PageNumber: number, CharStart: start, CharEnd: end,
			Excerpt: literal, MatchedText: matched, Kind: in.Kind, Unit: in.Unit, ValueAmount: in.ValueAmount,
			ValueCurrency: in.ValueCurrency, ValueRate: in.ValueRate, ValueQuantity: in.ValueQuantity,
			ValueDate: in.ValueDate, Note: clean(in.Note)}
		extraction, err := item.extraction()
		if err == nil {
			err = documents.ValidateAssisted(&extraction)
		}
		if err != nil {
			discarded = append(discarded, discard("extraction", "invalid_value", in.Excerpt))
			continue
		}
		// A validação zera os valores que não pertencem à unidade: o item gravado reflete isso.
		item.ValueAmount, item.ValueRate, item.ValueQuantity = decimalString(extraction.Amount), decimalString(extraction.Rate), extraction.Quantity
		item.ValueCurrency, item.ValueDate = nil, nil
		if extraction.Currency != "" {
			currency := extraction.Currency
			item.ValueCurrency = &currency
		}
		if extraction.Date != nil {
			date := extraction.Date.Format("2006-01-02")
			item.ValueDate = &date
		}
		key := extractionKey(number, item.Kind, literal)
		if data.existing[key] || seen[key] {
			discarded = append(discarded, discard("extraction", "already_extracted", literal))
			continue
		}
		seen[key] = true
		items = append(items, item)
	}
	return items, discarded, nil
}

// ClassificationItem é a classificação proposta para uma transação. Ela não altera a transação.
type ClassificationItem struct {
	TransactionRef   string `json:"transaction_ref"`
	ProposedKind     string `json:"proposed_kind"`
	ProposedCategory string `json:"proposed_category"`
	Rationale        string `json:"rationale"`
}

func validateClassificationItems(raw []json.RawMessage, data *contextData) ([]any, []Discarded, error) {
	if len(raw) != 1 {
		return nil, nil, rejectOutput("a classificação deve ter exatamente um item")
	}
	var item ClassificationItem
	if err := decodeStrict(raw[0], &item); err != nil {
		return nil, nil, rejectOutput("item de classificação fora do esquema: %v", err)
	}
	item.ProposedCategory, item.Rationale = clean(item.ProposedCategory), clean(item.Rationale)
	if item.TransactionRef != data.transactionRef {
		return nil, nil, rejectOutput("a classificação aponta uma transação que não foi enviada")
	}
	if !containsString(transactionKinds, item.ProposedKind) || item.ProposedCategory == "" || item.Rationale == "" ||
		tooLong(item.ProposedCategory, 120) || tooLong(item.Rationale, maxTextRunes) {
		return nil, nil, rejectOutput("classificação proposta inválida")
	}
	return []any{item}, nil, nil
}

// AnomalyItem é um apontamento: indício para verificação humana, nunca um achado.
type AnomalyItem struct {
	TransactionRefs []string `json:"transaction_refs"`
	Title           string   `json:"title"`
	Description     string   `json:"description"`
	Attention       string   `json:"attention"`
}

// knownRefs devolve, sem repetição, os refs com o prefixo dado que foram de fato enviados.
func knownRefs(refs []string, prefix string, data *contextData) (known []string, unknown int) {
	seen := map[string]bool{}
	for _, reference := range refs {
		reference = clean(reference)
		if !strings.HasPrefix(reference, prefix) || !data.Refs[reference] {
			unknown++
			continue
		}
		if !seen[reference] {
			seen[reference] = true
			known = append(known, reference)
		}
	}
	return known, unknown
}

func validateAnomalyItems(raw []json.RawMessage, data *contextData) ([]any, []Discarded, error) {
	var (
		items     []any
		discarded []Discarded
	)
	for _, entry := range raw {
		var item AnomalyItem
		if err := decodeStrict(entry, &item); err != nil {
			return nil, nil, rejectOutput("apontamento fora do esquema: %v", err)
		}
		item.Title, item.Description = clean(item.Title), clean(item.Description)
		known, unknown := knownRefs(item.TransactionRefs, "transaction:", data)
		if unknown > 0 {
			discarded = append(discarded, discard("anomaly_ref", "unknown_ref", item.Title))
		}
		if len(known) == 0 || item.Title == "" || item.Description == "" || !containsString(confidenceLevels, item.Attention) ||
			tooLong(item.Title, 200) || tooLong(item.Description, maxTextRunes) {
			discarded = append(discarded, discard("anomaly", "invalid_item", item.Title))
			continue
		}
		item.TransactionRefs = known
		items = append(items, item)
	}
	return items, discarded, nil
}

// ReconciliationItem é uma movimentação apontada como possível contraparte da transação.
type ReconciliationItem struct {
	MovementRef string    `json:"movement_ref"`
	MovementID  uuid.UUID `json:"movement_id"`
	Rationale   string    `json:"rationale"`
}

const maxReconciliationItems = 3

func validateReconciliationItems(raw []json.RawMessage, data *contextData) ([]any, []Discarded, error) {
	var (
		items     []any
		discarded []Discarded
	)
	seen := map[string]bool{}
	for _, entry := range raw {
		var in struct {
			MovementRef string `json:"movement_ref"`
			Rationale   string `json:"rationale"`
		}
		if err := decodeStrict(entry, &in); err != nil {
			return nil, nil, rejectOutput("sugestão de conciliação fora do esquema: %v", err)
		}
		id, sent := data.movements[clean(in.MovementRef)]
		switch {
		case !sent:
			// Só as movimentações enviadas como candidatas podem ser sugeridas.
			discarded = append(discarded, discard("movement", "unknown_ref", in.MovementRef))
		case seen[in.MovementRef]:
			discarded = append(discarded, discard("movement", "duplicated", in.MovementRef))
		case clean(in.Rationale) == "" || tooLong(in.Rationale, maxTextRunes):
			discarded = append(discarded, discard("movement", "invalid_item", in.MovementRef))
		case len(items) >= maxReconciliationItems:
			discarded = append(discarded, discard("movement", "over_limit", in.MovementRef))
		default:
			seen[in.MovementRef] = true
			items = append(items, ReconciliationItem{MovementRef: clean(in.MovementRef), MovementID: id, Rationale: clean(in.Rationale)})
		}
	}
	return items, discarded, nil
}

// SectionItem é uma seção de texto de apoio, com as fontes que a sustentam.
type SectionItem struct {
	Title      string   `json:"title"`
	Text       string   `json:"text"`
	SourceRefs []string `json:"source_refs"`
}

const maxSectionRunes = 6000

// validateSections exige fonte conferida em toda seção: texto sem fonte enviada é descartado.
func validateSections(raw []json.RawMessage, data *contextData) ([]any, []Discarded, error) {
	var (
		items     []any
		discarded []Discarded
	)
	for _, entry := range raw {
		var item SectionItem
		if err := decodeStrict(entry, &item); err != nil {
			return nil, nil, rejectOutput("seção fora do esquema: %v", err)
		}
		item.Title, item.Text = clean(item.Title), clean(item.Text)
		known, unknown := knownRefs(item.SourceRefs, "", data)
		if unknown > 0 {
			discarded = append(discarded, discard("section_source", "unknown_ref", item.Title))
		}
		if len(known) == 0 {
			discarded = append(discarded, discard("section", "no_source", item.Title))
			continue
		}
		if item.Title == "" || item.Text == "" || tooLong(item.Title, 200) || tooLong(item.Text, maxSectionRunes) {
			discarded = append(discarded, discard("section", "invalid_item", item.Title))
			continue
		}
		item.SourceRefs = known
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, nil, rejectOutput("nenhuma seção com fonte conferida")
	}
	return items, discarded, nil
}

// EvidenceOrderItem é a ordem de apresentação proposta para as evidências de um achado.
type EvidenceOrderItem struct {
	FindingRef   string   `json:"finding_ref"`
	EvidenceRefs []string `json:"evidence_refs"`
	Note         string   `json:"note"`
}

func validateEvidenceItems(raw []json.RawMessage, data *contextData) ([]any, []Discarded, error) {
	var (
		items     []any
		discarded []Discarded
	)
	seen := map[string]bool{}
	for _, entry := range raw {
		var item EvidenceOrderItem
		if err := decodeStrict(entry, &item); err != nil {
			return nil, nil, rejectOutput("organização de evidências fora do esquema: %v", err)
		}
		item.FindingRef, item.Note = clean(item.FindingRef), clean(item.Note)
		own := data.findingEvidence[item.FindingRef]
		if own == nil || seen[item.FindingRef] {
			discarded = append(discarded, discard("finding", "unknown_ref", item.FindingRef))
			continue
		}
		var order []string
		used := map[string]bool{}
		for _, reference := range item.EvidenceRefs {
			reference = clean(reference)
			// Evidência de outro achado, ou inexistente, não entra na ordem proposta.
			if !own[reference] || used[reference] {
				discarded = append(discarded, discard("evidence", "unknown_ref", reference))
				continue
			}
			used[reference] = true
			order = append(order, reference)
		}
		if len(order) == 0 || tooLong(item.Note, maxTextRunes) {
			discarded = append(discarded, discard("finding", "invalid_item", item.FindingRef))
			continue
		}
		seen[item.FindingRef] = true
		item.EvidenceRefs = order
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, nil, rejectOutput("nenhum achado com evidências conferidas")
	}
	return items, discarded, nil
}
