package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Limites de contexto. Acima deles a análise é recusada com o motivo — o conteúdo nunca é cortado em
// silêncio, porque uma proposta sobre dado parcial pareceria uma proposta sobre o dado inteiro.
const (
	maxDocumentRunes    = 300_000
	maxContextRecords   = 300
	maxEvidenceRecords  = 400
	maxCandidateRecords = 30
	maxPeriodDays       = 366
	candidateWindowDays = 15
)

// analysisParams são os parâmetros opcionais de uma análise, gravados com ela.
type analysisParams struct {
	PeriodStart string `json:"period_start,omitempty"`
	PeriodEnd   string `json:"period_end,omitempty"`
	PageStart   int    `json:"page_start,omitempty"`
	PageEnd     int    `json:"page_end,omitempty"`
}

type runInfo struct {
	ClientID uuid.UUID
	EntityID uuid.UUID
	Params   analysisParams
}

type pageText struct {
	original string
	masked   string
}

// contextData é o contexto mínimo de uma análise: o que vai para o provedor (Payload) e o que o
// sistema guarda para conferir a resposta (refs enviados, texto das páginas, candidatos).
type contextData struct {
	Payload map[string]any
	Refs    map[string]bool

	documentVersion int
	pages           map[int]pageText
	existing        map[string]bool
	transactionRef  string
	movements       map[string]uuid.UUID
	findingEvidence map[string]map[string]bool
}

func newContext() *contextData {
	return &contextData{Payload: map[string]any{}, Refs: map[string]bool{}}
}

func (c *contextData) add(reference string) string {
	c.Refs[reference] = true
	return reference
}

type contextBuilder func(ctx context.Context, tx pgx.Tx, run runInfo) (*contextData, error)

// contextError é a impossibilidade de montar o contexto; a análise termina sem chamar o provedor.
type contextError struct {
	Code   string
	Detail string
}

func (e *contextError) Error() string { return e.Detail }

func noContext(code, detail string, args ...any) error {
	return &contextError{Code: code, Detail: fmt.Sprintf(detail, args...)}
}

var errEntityGone = &contextError{Code: "entity_not_found", Detail: "O registro analisado não existe mais ou não está acessível."}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func stampPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return stamp(*t)
}

func civil(t time.Time) string { return t.Format("2006-01-02") }

func maskPtr(text *string) any {
	if text == nil {
		return nil
	}
	return maskIdentifiers(*text)
}

func buildDocumentContext(ctx context.Context, tx pgx.Tx, run runInfo) (*contextData, error) {
	var (
		docType string
		version int
		purged  *time.Time
	)
	err := tx.QueryRow(ctx, `SELECT doc_type, current_version, purged_at FROM documents WHERE id = $1`, run.EntityID).
		Scan(&docType, &version, &purged)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errEntityGone
	}
	if err != nil {
		return nil, err
	}
	if purged != nil {
		return nil, noContext("document_purged", "O conteúdo do documento foi expurgado ao fim do prazo de retenção.")
	}
	var (
		versionID  uuid.UUID
		textStatus string
	)
	err = tx.QueryRow(ctx, `SELECT id, text_status FROM document_versions WHERE document_id = $1 AND version = $2`,
		run.EntityID, version).Scan(&versionID, &textStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errEntityGone
	}
	if err != nil {
		return nil, err
	}
	if textStatus != "ready" {
		return nil, noContext("document_text_unavailable",
			"A versão corrente do documento não tem texto extraído: sem o texto não há como conferir um trecho proposto.")
	}

	query := `SELECT page_number, COALESCE(text, '') FROM document_pages WHERE document_version_id = $1`
	args := []any{versionID}
	if run.Params.PageStart > 0 {
		args = append(args, run.Params.PageStart)
		query += fmt.Sprintf(" AND page_number >= $%d", len(args))
	}
	if run.Params.PageEnd > 0 {
		args = append(args, run.Params.PageEnd)
		query += fmt.Sprintf(" AND page_number <= $%d", len(args))
	}
	rows, err := tx.Query(ctx, query+" ORDER BY page_number", args...)
	if err != nil {
		return nil, err
	}
	data := newContext()
	data.documentVersion, data.pages, data.existing = version, map[int]pageText{}, map[string]bool{}
	pages := []map[string]any{}
	total := 0
	for rows.Next() {
		var (
			number int
			text   string
		)
		if err := rows.Scan(&number, &text); err != nil {
			rows.Close()
			return nil, err
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		masked := maskIdentifiers(text)
		total += utf8.RuneCountInString(text)
		data.pages[number] = pageText{original: text, masked: masked}
		pages = append(pages, map[string]any{"ref": data.add(fmt.Sprintf("page:%d", number)), "number": number, "text": masked})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(pages) == 0 {
		return nil, noContext("empty_context", "Não há texto nas páginas selecionadas do documento.")
	}
	if total > maxDocumentRunes {
		return nil, noContext("context_too_large",
			"As páginas selecionadas têm %d caracteres, acima do limite de %d por análise. Informe um intervalo de páginas menor.",
			total, maxDocumentRunes)
	}

	rows, err = tx.Query(ctx, `SELECT page_number, kind, excerpt FROM document_extractions
		WHERE document_version_id = $1 AND status <> 'rejected' AND page_number IS NOT NULL
		ORDER BY page_number, id LIMIT 500`, versionID)
	if err != nil {
		return nil, err
	}
	existing := []map[string]any{}
	for rows.Next() {
		var (
			number        int
			kind, excerpt string
		)
		if err := rows.Scan(&number, &kind, &excerpt); err != nil {
			rows.Close()
			return nil, err
		}
		data.existing[extractionKey(number, kind, excerpt)] = true
		if _, sent := data.pages[number]; sent {
			existing = append(existing, map[string]any{"page": number, "kind": kind, "excerpt": maskIdentifiers(excerpt)})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	data.Payload["document"] = map[string]any{"ref": data.add(ref("document", run.EntityID)), "type": docType, "version": version}
	data.Payload["pages"] = pages
	data.Payload["existing_extractions"] = existing
	return data, nil
}

func extractionKey(page int, kind, excerpt string) string {
	return fmt.Sprintf("%d|%s|%s", page, kind, strings.ToLower(strings.Join(strings.Fields(excerpt), " ")))
}

// transactionColumns lista só colunas concedidas ao papel da IA; nome de contraparte é lido para
// virar rótulo ou ser omitido, nunca para ser enviado.
const transactionColumns = `id, direction, kind, status, reconciliation_status, gross_amount::text, net_amount::text,
	fee_amount::text, tax_amount::text, discount_amount::text, currency::text, occurred_at, settled_at, description,
	installment_number, installment_total, counterparty_name`

type transactionRow struct {
	id                             uuid.UUID
	direction, kind, status        string
	reconciliationStatus, currency string
	gross                          string
	net, fee, tax, discount        *string
	occurredAt                     time.Time
	settledAt                      *time.Time
	description                    string
	installment, installments      *int
	counterparty                   *string
}

func scanTransaction(row pgx.Row) (*transactionRow, error) {
	var t transactionRow
	err := row.Scan(&t.id, &t.direction, &t.kind, &t.status, &t.reconciliationStatus, &t.gross, &t.net, &t.fee, &t.tax,
		&t.discount, &t.currency, &t.occurredAt, &t.settledAt, &t.description, &t.installment, &t.installments,
		&t.counterparty)
	return &t, err
}

// payload devolve os campos enviados de uma transação. Valor desconhecido segue nulo (BR-005).
// names nulo omite a contraparte; caso contrário ela vira rótulo.
func (t *transactionRow) payload(data *contextData, names *pseudonyms) map[string]any {
	// O nome da contraparte também é retirado da descrição, onde extratos costumam repeti-lo.
	label := counterpartyPlaceholder
	if names != nil {
		if named := names.label(t.counterparty); named != nil {
			label = *named
		}
	}
	out := map[string]any{
		"ref": data.add(ref("transaction", t.id)), "direction": t.direction, "kind": t.kind, "status": t.status,
		"gross_amount": t.gross, "net_amount": t.net, "fee_amount": t.fee, "tax_amount": t.tax,
		"discount_amount": t.discount, "currency": t.currency, "occurred_at": stamp(t.occurredAt),
		"settled_at": stampPtr(t.settledAt), "description": scrubName(t.description, t.counterparty, label),
		"installment_number": t.installment, "installment_total": t.installments,
	}
	if names != nil {
		out["counterparty"] = names.label(t.counterparty)
	}
	return out
}

func loadTransaction(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*transactionRow, error) {
	t, err := scanTransaction(tx.QueryRow(ctx,
		`SELECT `+transactionColumns+` FROM transactions WHERE id = $1 AND deleted_at IS NULL`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errEntityGone
	}
	return t, err
}

func buildTransactionContext(ctx context.Context, tx pgx.Tx, run runInfo) (*contextData, error) {
	t, err := loadTransaction(ctx, tx, run.EntityID)
	if err != nil {
		return nil, err
	}
	data := newContext()
	data.Payload["transaction"] = t.payload(data, nil)
	data.transactionRef = ref("transaction", t.id)
	return data, nil
}

func buildReconciliationContext(ctx context.Context, tx pgx.Tx, run runInfo) (*contextData, error) {
	t, err := loadTransaction(ctx, tx, run.EntityID)
	if err != nil {
		return nil, err
	}
	switch t.reconciliationStatus {
	case "unreconciled", "unmatched", "awaiting_review":
	default:
		return nil, noContext("already_reconciled", "A transação já tem um resultado de conciliação vigente.")
	}
	names := newPseudonyms()
	data := newContext()
	data.movements = map[string]uuid.UUID{}
	data.transactionRef = ref("transaction", t.id)
	data.Payload["transaction"] = t.payload(data, names)

	from := t.occurredAt.AddDate(0, 0, -candidateWindowDays)
	to := t.occurredAt
	if t.settledAt != nil && t.settledAt.After(to) {
		to = *t.settledAt
	}
	to = to.AddDate(0, 0, candidateWindowDays)
	rows, err := tx.Query(ctx, `
		SELECT id, movement_type, amount::text, occurred_at, description, counterparty_name
		  FROM financial_movements
		 WHERE client_id = $1 AND transaction_id IS NULL AND currency = $2 AND direction = $3
		   AND occurred_at BETWEEN $4 AND $5
		 ORDER BY abs(amount - $6::numeric), occurred_at, id
		 LIMIT $7`, run.ClientID, t.currency, t.direction, from, to, t.gross, maxCandidateRecords)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	movements := []map[string]any{}
	for rows.Next() {
		var (
			id           uuid.UUID
			movementType *string
			amount       string
			occurredAt   time.Time
			description  string
			counterparty *string
		)
		if err := rows.Scan(&id, &movementType, &amount, &occurredAt, &description, &counterparty); err != nil {
			return nil, err
		}
		reference := data.add(ref("movement", id))
		data.movements[reference] = id
		label := names.label(counterparty)
		if label != nil {
			description = scrubName(description, counterparty, *label)
		} else {
			description = maskIdentifiers(description)
		}
		// O nome da contraparte da transação também pode estar na descrição da movimentação.
		if own := names.label(t.counterparty); own != nil {
			description = replaceFold(description, *t.counterparty, *own)
		}
		movements = append(movements, map[string]any{
			"ref": reference, "movement_type": movementType, "amount": amount, "currency": t.currency,
			"direction": t.direction, "occurred_at": stamp(occurredAt), "description": description,
			"counterparty": label,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(movements) == 0 {
		return nil, noContext("no_candidates",
			"Não há movimentação bancária sem associação, na mesma moeda e sentido, a até %d dias da transação.", candidateWindowDays)
	}
	data.Payload["movements"] = movements
	return data, nil
}

func periodOf(params analysisParams) (time.Time, time.Time, error) {
	start, errStart := time.Parse("2006-01-02", params.PeriodStart)
	end, errEnd := time.Parse("2006-01-02", params.PeriodEnd)
	if errStart != nil || errEnd != nil || end.Before(start) {
		return time.Time{}, time.Time{}, noContext("invalid_period", "Período inválido.")
	}
	return start, end, nil
}

func buildAnomalyContext(ctx context.Context, tx pgx.Tx, run runInfo) (*contextData, error) {
	start, end, err := periodOf(run.Params)
	if err != nil {
		return nil, err
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM transactions
		WHERE company_id = $1 AND client_id = $2 AND competence_date BETWEEN $3 AND $4 AND deleted_at IS NULL`,
		run.EntityID, run.ClientID, start, end).Scan(&count); err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, noContext("empty_context", "A empresa não tem transações no período.")
	}
	if count > maxContextRecords {
		return nil, noContext("context_too_large",
			"O período tem %d transações, acima do limite de %d por análise. Escolha um período menor.", count, maxContextRecords)
	}
	rows, err := tx.Query(ctx, `SELECT `+transactionColumns+` FROM transactions
		WHERE company_id = $1 AND client_id = $2 AND competence_date BETWEEN $3 AND $4 AND deleted_at IS NULL
		ORDER BY occurred_at, id`, run.EntityID, run.ClientID, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := newContext()
	transactions := []map[string]any{}
	for rows.Next() {
		t, err := scanTransaction(rows)
		if err != nil {
			return nil, err
		}
		transactions = append(transactions, t.payload(data, nil))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	data.Payload["period"] = map[string]any{"start": civil(start), "end": civil(end)}
	data.Payload["transactions"] = transactions
	return data, nil
}

// buildReportContext envia só totais. As somas são feitas pelo banco (BR-100): o modelo descreve,
// não calcula. Moedas nunca são somadas entre si (BR-002) e taxa desconhecida não vira zero (BR-005).
func buildReportContext(ctx context.Context, tx pgx.Tx, run runInfo) (*contextData, error) {
	start, end, err := periodOf(run.Params)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `
		SELECT to_char(date_trunc('month', competence_date), 'YYYY-MM'), direction, kind, currency::text, count(*),
		       sum(gross_amount)::text, count(fee_amount), sum(fee_amount)::text
		  FROM transactions
		 WHERE company_id = $1 AND client_id = $2 AND competence_date BETWEEN $3 AND $4 AND deleted_at IS NULL
		 GROUP BY 1, 2, 3, 4 ORDER BY 1, 2, 3, 4`, run.EntityID, run.ClientID, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := newContext()
	totals := []map[string]any{}
	for rows.Next() {
		var (
			month, direction, kind, currency, gross string
			count, feeKnown                         int
			fees                                    *string
		)
		if err := rows.Scan(&month, &direction, &kind, &currency, &count, &gross, &feeKnown, &fees); err != nil {
			return nil, err
		}
		totals = append(totals, map[string]any{
			"ref":   data.add(fmt.Sprintf("total:%s:%s:%s:%s", month, direction, kind, currency)),
			"month": month, "direction": direction, "kind": kind, "currency": currency, "transaction_count": count,
			"gross_amount_total": gross, "fee_amount_total": fees, "transactions_with_known_fee": feeKnown,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(totals) == 0 {
		return nil, noContext("empty_context", "A empresa não tem transações no período.")
	}
	if len(totals) > maxContextRecords {
		return nil, noContext("context_too_large", "O período gera %d totais, acima do limite de %d. Escolha um período menor.",
			len(totals), maxContextRecords)
	}
	data.Payload["period"] = map[string]any{"start": civil(start), "end": civil(end)}
	data.Payload["totals"] = totals
	return data, nil
}

const findingColumns = `f.id, f.fee_type, f.occurred_on, f.charged_value::text, f.expected_value::text,
	f.difference_value::text, f.currency::text, f.classification, f.classification_origin, f.status, f.rule_key,
	f.rule_version, f.rationale, f.limitations, f.requires_validation`

// scanFinding lê um achado e devolve os campos enviados. scrub é aplicado aos textos livres.
func scanFinding(row pgx.Row, data *contextData, scrub func(string) string, extra ...any) (map[string]any, error) {
	var (
		id                                               uuid.UUID
		feeType, charged, currency                       string
		occurredOn                                       time.Time
		expected, difference                             *string
		classification, classificationOrigin, status     string
		ruleKey, ruleVersion, rationale, limitationsText string
		requiresValidation                               bool
	)
	dest := append([]any{&id, &feeType, &occurredOn, &charged, &expected, &difference, &currency, &classification,
		&classificationOrigin, &status, &ruleKey, &ruleVersion, &rationale, &limitationsText, &requiresValidation}, extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	return map[string]any{
		"ref": data.add(ref("finding", id)), "fee_type": feeType, "occurred_on": civil(occurredOn),
		"charged_value": charged, "expected_value": expected, "difference_value": difference, "currency": currency,
		"classification": classification, "classification_origin": classificationOrigin, "status": status,
		"rule": ruleKey + "@" + ruleVersion, "rationale": scrub(rationale), "limitations": scrub(limitationsText),
		"requires_validation": requiresValidation,
	}, nil
}

func loadAudit(ctx context.Context, tx pgx.Tx, data *contextData, id uuid.UUID) (map[string]any, error) {
	var (
		code, title, category, status string
		start, end                    time.Time
	)
	err := tx.QueryRow(ctx, `SELECT code, title, category, period_start, period_end, status FROM audits WHERE id = $1`, id).
		Scan(&code, &title, &category, &start, &end, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errEntityGone
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ref": data.add(ref("audit", id)), "code": code, "title": maskIdentifiers(title),
		"category": category, "period_start": civil(start), "period_end": civil(end), "status": status}, nil
}

func buildAuditSummaryContext(ctx context.Context, tx pgx.Tx, run runInfo) (*contextData, error) {
	data := newContext()
	audit, err := loadAudit(ctx, tx, data, run.EntityID)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT `+findingColumns+` FROM audit_findings f
		WHERE f.audit_id = $1 AND f.active ORDER BY f.occurred_on, f.id LIMIT $2`, run.EntityID, maxContextRecords+1)
	if err != nil {
		return nil, err
	}
	findings := []map[string]any{}
	for rows.Next() {
		finding, err := scanFinding(rows, data, maskIdentifiers)
		if err != nil {
			rows.Close()
			return nil, err
		}
		findings = append(findings, finding)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(findings) == 0 {
		return nil, noContext("empty_context", "A auditoria não tem achados vigentes para resumir.")
	}
	if len(findings) > maxContextRecords {
		return nil, noContext("context_too_large", "A auditoria tem mais de %d achados vigentes, acima do limite por análise.",
			maxContextRecords)
	}
	rows, err = tx.Query(ctx, `
		SELECT classification, currency::text, count(*), sum(charged_value)::text, count(difference_value),
		       sum(difference_value)::text
		  FROM audit_findings WHERE audit_id = $1 AND active GROUP BY 1, 2 ORDER BY 1, 2`, run.EntityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	totals := []map[string]any{}
	for rows.Next() {
		var (
			classification, currency, charged string
			count, known                      int
			difference                        *string
		)
		if err := rows.Scan(&classification, &currency, &count, &charged, &known, &difference); err != nil {
			return nil, err
		}
		totals = append(totals, map[string]any{
			"ref":            data.add(fmt.Sprintf("total:%s:%s", classification, currency)),
			"classification": classification, "currency": currency, "finding_count": count,
			"charged_value_total": charged, "difference_value_total": difference, "findings_with_known_difference": known,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	data.Payload["audit"], data.Payload["findings"], data.Payload["totals"] = audit, findings, totals
	return data, nil
}

func buildEvidenceContext(ctx context.Context, tx pgx.Tx, run runInfo) (*contextData, error) {
	data := newContext()
	data.findingEvidence = map[string]map[string]bool{}
	audit, err := loadAudit(ctx, tx, data, run.EntityID)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `
		SELECT e.id, e.audit_finding_id, e.evidence_type, e.origin, e.page_number, e.excerpt, e.note
		  FROM audit_evidences e JOIN audit_findings f ON f.id = e.audit_finding_id
		 WHERE f.audit_id = $1 AND f.active AND e.revoked_at IS NULL
		 ORDER BY e.audit_finding_id, e.id LIMIT $2`, run.EntityID, maxEvidenceRecords+1)
	if err != nil {
		return nil, err
	}
	evidences := []map[string]any{}
	findingIDs := []uuid.UUID{}
	for rows.Next() {
		var (
			id, findingID        uuid.UUID
			evidenceType, origin string
			page                 *int
			excerpt, note        *string
		)
		if err := rows.Scan(&id, &findingID, &evidenceType, &origin, &page, &excerpt, &note); err != nil {
			rows.Close()
			return nil, err
		}
		findingRef := ref("finding", findingID)
		if data.findingEvidence[findingRef] == nil {
			data.findingEvidence[findingRef] = map[string]bool{}
			findingIDs = append(findingIDs, findingID)
		}
		reference := data.add(ref("evidence", id))
		data.findingEvidence[findingRef][reference] = true
		evidences = append(evidences, map[string]any{"ref": reference, "finding_ref": findingRef, "type": evidenceType,
			"origin": origin, "page_number": page, "excerpt": maskPtr(excerpt), "note": maskPtr(note)})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(evidences) == 0 {
		return nil, noContext("empty_context", "Os achados vigentes da auditoria não têm evidências para organizar.")
	}
	if len(evidences) > maxEvidenceRecords {
		return nil, noContext("context_too_large", "A auditoria tem mais de %d evidências, acima do limite por análise.",
			maxEvidenceRecords)
	}
	rows, err = tx.Query(ctx, `SELECT `+findingColumns+` FROM audit_findings f WHERE f.id = ANY($1) ORDER BY f.occurred_on, f.id`,
		findingIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	findings := []map[string]any{}
	for rows.Next() {
		finding, err := scanFinding(rows, data, maskIdentifiers)
		if err != nil {
			return nil, err
		}
		findings = append(findings, finding)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	data.Payload["audit"], data.Payload["findings"], data.Payload["evidences"] = audit, findings, evidences
	return data, nil
}

const counterpartyPlaceholder = "[CONTRAPARTE]"

func buildDisputeContext(ctx context.Context, tx pgx.Tx, run runInfo) (*contextData, error) {
	var (
		code, counterparty, grounds, claimed, currency, status string
		deadline                                               *time.Time
	)
	err := tx.QueryRow(ctx, `SELECT code, counterparty, grounds, claimed_amount::text, currency::text, status, deadline
		FROM disputes WHERE id = $1`, run.EntityID).Scan(&code, &counterparty, &grounds, &claimed, &currency, &status, &deadline)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errEntityGone
	}
	if err != nil {
		return nil, err
	}
	// O nome da contraparte não é enviado: é trocado pelo marcador também onde aparece em texto livre.
	scrub := func(text string) string {
		return maskIdentifiers(replaceFold(text, counterparty, counterpartyPlaceholder))
	}
	data := newContext()
	rows, err := tx.Query(ctx, `SELECT `+findingColumns+`, df.claimed_amount::text
		FROM dispute_findings df JOIN audit_findings f ON f.id = df.audit_finding_id
		WHERE df.dispute_id = $1 AND df.active ORDER BY f.occurred_on, f.id LIMIT $2`, run.EntityID, maxContextRecords+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	findings := []map[string]any{}
	for rows.Next() {
		var claimedAmount string
		finding, err := scanFinding(rows, data, scrub, &claimedAmount)
		if err != nil {
			return nil, err
		}
		finding["claimed_amount"] = claimedAmount
		findings = append(findings, finding)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(findings) == 0 {
		return nil, noContext("empty_context", "A contestação não tem achados vigentes para fundamentar.")
	}
	if len(findings) > maxContextRecords {
		return nil, noContext("context_too_large", "A contestação tem mais de %d achados, acima do limite por análise.",
			maxContextRecords)
	}
	var due any
	if deadline != nil {
		due = civil(*deadline)
	}
	data.Payload["dispute"] = map[string]any{"ref": data.add(ref("dispute", run.EntityID)), "code": code,
		"counterparty": counterpartyPlaceholder, "current_grounds": scrub(grounds), "claimed_amount": claimed,
		"currency": currency, "status": status, "deadline": due}
	data.Payload["findings"] = findings
	return data, nil
}

// replaceFold troca todas as ocorrências de old por replacement, sem diferenciar maiúsculas.
func replaceFold(text, old, replacement string) string {
	old = strings.TrimSpace(old)
	if old == "" {
		return text
	}
	lowerText, lowerOld := strings.ToLower(text), strings.ToLower(old)
	if len(lowerText) != len(text) || len(lowerOld) != len(old) {
		return strings.ReplaceAll(text, old, replacement)
	}
	var b strings.Builder
	for {
		at := strings.Index(lowerText, lowerOld)
		if at < 0 {
			b.WriteString(text)
			return b.String()
		}
		b.WriteString(text[:at])
		b.WriteString(replacement)
		text, lowerText = text[at+len(old):], lowerText[at+len(old):]
	}
}

// scrubName devolve o texto livre sem o nome da contraparte (trocado por label) e com os
// identificadores mascarados.
func scrubName(text string, name *string, label string) string {
	if name != nil {
		text = replaceFold(text, *name, label)
	}
	return maskIdentifiers(text)
}
