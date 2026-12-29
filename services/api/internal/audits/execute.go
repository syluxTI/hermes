package audits

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/audits/engine"
	"github.com/sylux/hermes/services/api/internal/contracts"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// factRow é um fato auditável lido do núcleo financeiro, com o que identifica a contraparte.
type factRow struct {
	fact          engine.Fact
	transactionID uuid.UUID
	paymentFeeID  *uuid.UUID
	rawRecordID   uuid.UUID
	companyID     uuid.UUID
	accountID     *uuid.UUID
	providerKey   *string
	dataSource    string
	occurredOn    time.Time
	counterparty  contracts.CounterpartyRef
	criteria      contracts.Criteria
}

type auditRow struct {
	id          uuid.UUID
	clientID    uuid.UUID
	companyID   *uuid.UUID
	code        string
	category    string
	periodStart string
	periodEnd   string
	status      string
	ruleset     engine.Ruleset
}

func clientLock(ctx context.Context, tx pgx.Tx, clientID uuid.UUID) error {
	// Execução e decisões humanas do mesmo cliente não se intercalam: um fato tem um achado vigente,
	// e quem decide tem de ver o estado final de quem chegou antes.
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('hermes.audits:' || $1::text, 0))`, clientID.String())
	if err != nil {
		return fmt.Errorf("trava de auditoria do cliente falhou: %w", err)
	}
	return nil
}

func optDecimal(value *string) (*decimal.Decimal, error) {
	if value == nil {
		return nil, nil
	}
	d, err := decimal.NewFromString(*value)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func decText(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.String()
	return &s
}

// loadFacts lê, em ordem estável, as taxas do recorte: linhas de payment_fees e transações do tipo
// taxa que não têm linha de payment_fees. A data do fato gerador é a da transação, no fuso da instância.
func loadFacts(ctx context.Context, tx pgx.Tx, audit auditRow) ([]factRow, error) {
	types := categoryFeeTypes[audit.category]
	includeFeeTransactions := audit.category == "all" || audit.category == "other_charges"
	rows, err := tx.Query(ctx, `
		SELECT 'payment_fee', pf.id, t.id, t.company_id, t.financial_account_id, pf.fee_type,
		       pf.charged_amount::text, pf.charged_rate::text, pf.expected_amount::text, pf.expected_rate::text,
		       pf.expected_source, pf.currency, pf.provider_key, pf.raw_record_id,
		       CASE WHEN t.currency = pf.currency THEN t.gross_amount::text END,
		       (t.occurred_at AT TIME ZONE $5)::date, t.source_system,
		       coalesce(t.metadata->>'modality', t.metadata->>'payment_method', ''),
		       coalesce(t.metadata->>'brand', t.metadata->>'card_brand', ''),
		       t.installment_total, ''::text, ''::text
		  FROM payment_fees pf
		  JOIN transactions t ON t.id = pf.transaction_id
		 WHERE pf.client_id = $1 AND t.deleted_at IS NULL
		   AND ($2::uuid IS NULL OR t.company_id = $2)
		   AND (t.occurred_at AT TIME ZONE $5)::date BETWEEN $3::date AND $4::date
		   AND pf.fee_type = ANY($6::text[])
		UNION ALL
		SELECT 'fee_transaction', NULL::uuid, t.id, t.company_id, t.financial_account_id, 'other',
		       t.gross_amount::text, NULL, NULL, NULL, 'none', t.currency, NULL, t.raw_record_id, NULL,
		       (t.occurred_at AT TIME ZONE $5)::date, t.source_system, '', '', NULL::int,
		       coalesce(t.counterparty_name, ''), coalesce(t.counterparty_tax_id, '')
		  FROM transactions t
		 WHERE $7 AND t.client_id = $1 AND t.deleted_at IS NULL AND t.kind = 'fee' AND t.direction = 'outflow'
		   AND ($2::uuid IS NULL OR t.company_id = $2)
		   AND (t.occurred_at AT TIME ZONE $5)::date BETWEEN $3::date AND $4::date
		   AND NOT EXISTS (SELECT 1 FROM payment_fees pf WHERE pf.transaction_id = t.id)
		 ORDER BY 16, 3, 2`,
		audit.clientID, audit.companyID, audit.periodStart, audit.periodEnd, audit.ruleset.Timezone, types,
		includeFeeTransactions)
	if err != nil {
		return nil, fmt.Errorf("leitura das taxas do período falhou: %w", err)
	}
	defer rows.Close()
	var out []factRow
	for rows.Next() {
		var (
			f                                        factRow
			kind, feeType, expectedSource, currency  string
			charged                                  string
			chargedRate, expAmount, expRate, base    *string
			modality, brand, cpName, cpTaxID, source string
			installments                             *int
		)
		if err := rows.Scan(&kind, &f.paymentFeeID, &f.transactionID, &f.companyID, &f.accountID, &feeType,
			&charged, &chargedRate, &expAmount, &expRate, &expectedSource, &currency, &f.providerKey, &f.rawRecordID,
			&base, &f.occurredOn, &source, &modality, &brand, &installments, &cpName, &cpTaxID); err != nil {
			return nil, err
		}
		f.dataSource = source
		if strings.TrimSpace(source) == "" {
			f.dataSource = "origem não informada"
		}
		f.fact = engine.Fact{Kind: kind, FeeType: feeType, Currency: currency, Date: f.occurredOn.Format(time.DateOnly)}
		var err error
		if f.fact.Charged, err = decimal.NewFromString(charged); err != nil {
			return nil, err
		}
		if f.fact.ChargedRate, err = optDecimal(chargedRate); err != nil {
			return nil, err
		}
		if f.fact.Base, err = optDecimal(base); err != nil {
			return nil, err
		}
		if expectedSource != "none" {
			d := &engine.Declared{Source: expectedSource}
			if d.Amount, err = optDecimal(expAmount); err != nil {
				return nil, err
			}
			if d.Rate, err = optDecimal(expRate); err != nil {
				return nil, err
			}
			f.fact.Declared = d
		}
		if kind == engine.FactPaymentFee {
			f.fact.Key = "fee:" + f.paymentFeeID.String()
			if f.providerKey != nil {
				f.counterparty.Name = *f.providerKey
			}
		} else {
			f.fact.Key = "txn:" + f.transactionID.String()
			f.counterparty.Name, f.counterparty.TaxID = cpName, cpTaxID
		}
		f.counterparty.FinancialAccountID = f.accountID
		f.criteria = contracts.Criteria{Modality: modality, Brand: brand, Installments: installments}
		out = append(out, f)
	}
	return out, rows.Err()
}

// resolver localiza as cláusulas por vigência, com cache dentro de uma execução.
type resolver struct {
	tx       pgx.Tx
	cache    map[string]engine.Lookup
	docTypes map[uuid.UUID]string
}

func newResolver(tx pgx.Tx) *resolver {
	return &resolver{tx: tx, cache: map[string]engine.Lookup{}, docTypes: map[uuid.UUID]string{}}
}

func (r *resolver) clause(ctx context.Context, k contracts.Clause, contractTitle string) (engine.Clause, error) {
	c := engine.Clause{
		ID: k.ID, ContractID: k.ContractID, ContractTitle: contractTitle, ClauseType: k.ClauseType, Label: k.Label,
		Version: k.Version, Unit: k.Unit, ValidFrom: k.ValidFrom, ValidTo: k.ValidTo, Validated: k.Validated,
		Source: engine.SourceContractClause, AmendmentNumber: k.AmendmentNumber, DocumentID: k.DocumentID,
		DocumentTitle: k.DocumentTitle, PageNumber: k.PageNumber, TextExcerpt: k.TextExcerpt,
		ExtractionMethod: k.ExtractionMethod,
	}
	var err error
	if c.Rate, err = optDecimal(k.ValueRate); err != nil {
		return c, err
	}
	if c.Amount, err = optDecimal(k.ValueAmount); err != nil {
		return c, err
	}
	if c.Confidence, err = optDecimal(k.Confidence); err != nil {
		return c, err
	}
	if k.ValueCurrency != nil {
		c.Currency = *k.ValueCurrency
	}
	if k.AmendmentID != nil {
		c.Source = engine.SourceAmendment
	}
	if k.DocumentID != nil {
		docType, ok := r.docTypes[*k.DocumentID]
		if !ok {
			if err := r.tx.QueryRow(ctx, `SELECT doc_type FROM documents WHERE id = $1`, *k.DocumentID).Scan(&docType); err != nil &&
				!errors.Is(err, pgx.ErrNoRows) {
				return c, err
			}
			r.docTypes[*k.DocumentID] = docType
		}
		if docType == "fee_table" {
			c.Source = engine.SourceFeeTable
		}
	}
	return c, nil
}

func (r *resolver) lookup(ctx context.Context, f factRow, clauseType string) (engine.Lookup, error) {
	account := ""
	if f.counterparty.FinancialAccountID != nil {
		account = f.counterparty.FinancialAccountID.String()
	}
	installments := ""
	if f.criteria.Installments != nil {
		installments = fmt.Sprint(*f.criteria.Installments)
	}
	key := strings.Join([]string{f.companyID.String(), f.counterparty.Name, f.counterparty.TaxID, account, clauseType,
		f.criteria.Modality, f.criteria.Brand, installments, f.fact.Date}, "|")
	if cached, ok := r.cache[key]; ok {
		return cached, nil
	}
	out := engine.Lookup{ClauseType: clauseType}
	res, err := contracts.ClauseAtTx(ctx, r.tx, contracts.ClauseQuery{
		CompanyID: f.companyID, Counterparty: f.counterparty, ClauseType: clauseType, Criteria: f.criteria, Date: f.occurredOn,
	})
	switch {
	case errors.Is(err, contracts.ErrInvalidQuery):
		out.Outcome = engine.OutcomeNoCounterparty
		out.Reason = "A cobrança não identifica a contraparte (provedor, CNPJ ou conta), e por isso nenhum contrato pôde ser procurado."
	case err != nil:
		return out, err
	default:
		out.Outcome, out.Reason = res.Outcome, res.Reason
		title := ""
		if res.Contract != nil {
			id := res.Contract.ID
			out.ContractID, out.ContractTitle, title = &id, res.Contract.Title, res.Contract.Title
			if res.Outcome == contracts.OutcomeContractNotInForce && f.fact.Date >= res.Contract.EffectiveFrom {
				out.ContractEnded = true
			}
		}
		if res.Clause != nil {
			c, err := r.clause(ctx, *res.Clause, title)
			if err != nil {
				return out, err
			}
			out.Clause = &c
		}
		for _, k := range res.Candidates {
			c, err := r.clause(ctx, k, title)
			if err != nil {
				return out, err
			}
			out.Candidates = append(out.Candidates, c)
		}
	}
	r.cache[key] = out
	return out, nil
}

// evaluated é um fato com o achado calculado.
type evaluated struct {
	row    factRow
	result engine.Result
}

func evaluateAll(ctx context.Context, tx pgx.Tx, audit auditRow, facts []factRow) ([]evaluated, error) {
	res := newResolver(tx)
	out := make([]evaluated, 0, len(facts))
	for _, f := range facts {
		var lookups []engine.Lookup
		for _, clauseType := range audit.ruleset.ClauseTypes[f.fact.FeeType] {
			l, err := res.lookup(ctx, f, clauseType)
			if err != nil {
				return nil, fmt.Errorf("busca de cláusula para %s falhou: %w", f.fact.Key, err)
			}
			lookups = append(lookups, l)
		}
		out = append(out, evaluated{row: f, result: engine.Evaluate(f.fact, lookups, audit.ruleset)})
	}
	return out, nil
}

// calculationJSON é o cálculo explicado gravado no achado: passos, cláusulas com versão e vigência, conflitos.
func calculationJSON(e evaluated, audit auditRow) (string, error) {
	clauses := e.result.Clauses
	if clauses == nil {
		clauses = []engine.Clause{}
	}
	conflicts := e.result.Conflicts
	if conflicts == nil {
		conflicts = []engine.Conflict{}
	}
	raw, err := json.Marshal(map[string]any{
		"engine_version":  engine.Version,
		"ruleset_version": audit.ruleset.Version,
		"rule_key":        engine.RuleKey(e.row.fact.FeeType),
		"fact_date":       e.row.fact.Date,
		"tolerance":       audit.ruleset.AmountTolerance.String(),
		"steps":           e.result.Steps,
		"clauses":         clauses,
		"conflicts":       conflicts,
		"clause_outcome":  e.result.ClauseOutcome,
	})
	return string(raw), err
}

func findingStatus(r engine.Result) string {
	if r.NeedsReview {
		return FindingPending
	}
	return FindingNoReview
}

type existingFinding struct {
	id          uuid.UUID
	auditID     uuid.UUID
	auditStatus string
	origin      string
	hash        string
	status      string
	needsReeval bool
	inDispute   bool
}

func history(ctx context.Context, tx pgx.Tx, clientID, findingID uuid.UUID, event string, fromClass, toClass, fromStatus, toStatus *string,
	rationale string, details any, actor *uuid.UUID, actorType string) error {
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	if details == nil {
		raw = []byte("{}")
	}
	var why *string
	if strings.TrimSpace(rationale) != "" {
		text := strings.TrimSpace(rationale)
		why = &text
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO audit_finding_history (client_id, audit_finding_id, event_type, from_classification, to_classification,
		        from_status, to_status, rationale, details, actor_user_id, actor_type)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11)`,
		clientID, findingID, event, fromClass, toClass, fromStatus, toStatus, why, string(raw), actor, actorType)
	if err != nil {
		return fmt.Errorf("histórico do achado falhou: %w", err)
	}
	return nil
}

func evidenceHash(parts ...any) string {
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// attachEngineEvidence anexa o que o motor sabe provar: o registro bruto de origem, as cláusulas usadas
// (com documento, página e trecho) e o resultado de conciliação vigente da transação. É idempotente.
func attachEngineEvidence(ctx context.Context, tx pgx.Tx, clientID, findingID uuid.UUID, e evaluated) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_evidences (client_id, audit_finding_id, evidence_type, origin, raw_record_id, transaction_id, note, hash)
		VALUES ($1, $2, 'raw_record', 'engine', $3, $4, 'Registro original importado que deu origem à cobrança.', $5)
		ON CONFLICT DO NOTHING`,
		clientID, findingID, e.row.rawRecordID, e.row.transactionID,
		evidenceHash("raw_record", e.row.rawRecordID, e.row.transactionID)); err != nil {
		return fmt.Errorf("evidência de origem falhou: %w", err)
	}
	for _, c := range e.result.Clauses {
		evType := "contract_clause"
		if c.Source == engine.SourceFeeTable {
			evType = "fee_table"
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO audit_evidences (client_id, audit_finding_id, evidence_type, origin, contract_clause_id, document_id,
			        document_version, page_number, excerpt, note, hash)
			VALUES ($1, $2, $3, 'engine', $4, $5, (SELECT current_version FROM documents WHERE id = $5),
			        CASE WHEN $5::uuid IS NOT NULL THEN $6::int END, $7, $8, $9)
			ON CONFLICT DO NOTHING`,
			clientID, findingID, evType, c.ID, c.DocumentID, c.PageNumber, c.TextExcerpt,
			fmt.Sprintf("Cláusula \"%s\", versão %d, usada pelo motor para o valor esperado.", c.Label, c.Version),
			evidenceHash(evType, c.ID, c.Version)); err != nil {
			return fmt.Errorf("evidência de cláusula falhou: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_evidences (client_id, audit_finding_id, evidence_type, origin, reconciliation_item_id, transaction_id, note, hash)
		SELECT $1, $2, 'reconciliation_result', 'engine', i.id, $3,
		       'Resultado de conciliação vigente da transação no momento da auditoria: ' || i.status || '.',
		       encode(sha256(convert_to('reconciliation_result|' || i.id::text, 'UTF8')), 'hex')
		  FROM reconciliation_item_members m
		  JOIN reconciliation_items i ON i.id = m.item_id AND i.active
		 WHERE m.transaction_id = $3 AND m.active
		ON CONFLICT DO NOTHING`, clientID, findingID, e.row.transactionID); err != nil {
		return fmt.Errorf("evidência de conciliação falhou: %w", err)
	}
	return nil
}

// registerClauseUses registra o uso de cada cláusula pelo achado, para que a alteração da cláusula o
// sinalize para reavaliação (BR-075).
func registerClauseUses(ctx context.Context, tx pgx.Tx, findingID uuid.UUID, e evaluated) error {
	day := e.row.occurredOn
	for _, c := range e.result.Clauses {
		if err := contracts.RegisterClauseUseTx(ctx, tx, contracts.ClauseUse{
			ClauseID: c.ID, EntityType: ClauseUseEntity, EntityID: findingID.String(), UsedForDate: &day,
			Note: "Valor esperado do achado de auditoria",
		}); err != nil {
			return err
		}
	}
	return nil
}

const findingComputedColumns = `company_id = $2, financial_account_id = $3, fee_type = $4, provider_key = $5, occurred_on = $6::date,
	base_amount = $7::numeric, charged_rate = $8::numeric, expected_rate = $9::numeric, expected_value = $10::numeric,
	charged_value = $11::numeric, difference_value = $12::numeric, currency = $13, origin = $14, rule_key = $15,
	rule_version = $16, reference_document_id = $17, data_source = $18, confidence = $19::numeric,
	financial_impact = $20::numeric, rationale = $21, limitations = $22, requires_validation = $23,
	expected_source = $24, expected_source_validated = $25, source_conflict = $26, contract_id = $27,
	contract_clause_id = $28, clause_outcome = $29, charged_after_contract_end = $30, calculation = $31::jsonb,
	engine_classification = $32, classification = $32, status = $33, result_hash = $34`

func computedArgs(e evaluated, audit auditRow, calculation string) []any {
	r := e.result
	var docID, clauseID *uuid.UUID
	if len(r.Clauses) > 0 {
		id := r.Clauses[0].ID
		clauseID = &id
		docID = r.Clauses[0].DocumentID
	}
	return []any{e.row.companyID, e.row.accountID, e.row.fact.FeeType, e.row.providerKey, e.row.fact.Date,
		decText(e.row.fact.Base), decText(e.row.fact.ChargedRate), decText(r.ExpectedRate), decText(r.Expected),
		e.row.fact.Charged.String(), decText(r.Difference), e.row.fact.Currency, e.row.fact.Kind,
		engine.RuleKey(e.row.fact.FeeType), audit.ruleset.Version, docID, e.row.dataSource, r.Confidence.String(),
		decText(r.Impact), r.Rationale, r.Limitations, r.RequiresValidation, r.ExpectedSource, r.SourceValidated,
		r.SourceConflict, r.ContractID, clauseID, r.ClauseOutcome, r.ChargedAfterContractEnd, calculation,
		r.Classification, findingStatus(r), r.Hash}
}

func insertFinding(ctx context.Context, tx pgx.Tx, audit auditRow, e evaluated, previous *uuid.UUID) (uuid.UUID, error) {
	calculation, err := calculationJSON(e, audit)
	if err != nil {
		return uuid.Nil, err
	}
	id := uuid.New()
	args := append([]any{id}, computedArgs(e, audit, calculation)...)
	args = append(args, audit.clientID, audit.id, e.row.fact.Kind, e.row.fact.Key, e.row.transactionID, e.row.paymentFeeID,
		e.row.rawRecordID, previous)
	_, err = tx.Exec(ctx, `
		INSERT INTO audit_findings (id, company_id, financial_account_id, fee_type, provider_key, occurred_on, base_amount,
		        charged_rate, expected_rate, expected_value, charged_value, difference_value, currency, origin, rule_key,
		        rule_version, reference_document_id, data_source, confidence, financial_impact, rationale, limitations,
		        requires_validation, expected_source, expected_source_validated, source_conflict, contract_id,
		        contract_clause_id, clause_outcome, charged_after_contract_end, calculation, engine_classification,
		        classification, status, result_hash, client_id, audit_id, fact_kind, fact_key, transaction_id,
		        payment_fee_id, raw_record_id, previous_finding_id)
		VALUES ($1, $2, $3, $4, $5, $6::date, $7::numeric, $8::numeric, $9::numeric, $10::numeric, $11::numeric,
		        $12::numeric, $13, $14, $15, $16, $17, $18, $19::numeric, $20::numeric, $21, $22, $23, $24, $25, $26, $27,
		        $28, $29, $30, $31::jsonb, $32, $32, $33, $34, $35, $36, $37, $38, $39, $40, $41, $42)`, args...)
	if err != nil {
		return uuid.Nil, fmt.Errorf("gravação do achado %s falhou: %w", e.row.fact.Key, err)
	}
	class, status := e.result.Classification, findingStatus(e.result)
	if err := history(ctx, tx, audit.clientID, id, "created", nil, &class, nil, &status, "",
		map[string]any{"audit_id": audit.id, "engine_version": engine.Version, "ruleset_version": audit.ruleset.Version,
			"previous_finding_id": previous}, nil, "worker"); err != nil {
		return uuid.Nil, err
	}
	if err := attachEngineEvidence(ctx, tx, audit.clientID, id, e); err != nil {
		return uuid.Nil, err
	}
	return id, registerClauseUses(ctx, tx, id, e)
}

func recomputeFinding(ctx context.Context, tx pgx.Tx, audit auditRow, e evaluated, ex existingFinding) error {
	calculation, err := calculationJSON(e, audit)
	if err != nil {
		return err
	}
	var before struct {
		Classification string  `json:"classification"`
		Status         string  `json:"status"`
		Expected       *string `json:"expected_value"`
		Charged        string  `json:"charged_value"`
		Difference     *string `json:"difference_value"`
		Source         string  `json:"expected_source"`
	}
	if err := tx.QueryRow(ctx, `SELECT classification, status, expected_value::text, charged_value::text, difference_value::text,
		expected_source FROM audit_findings WHERE id = $1`, ex.id).Scan(&before.Classification, &before.Status,
		&before.Expected, &before.Charged, &before.Difference, &before.Source); err != nil {
		return err
	}
	args := append([]any{ex.id}, computedArgs(e, audit, calculation)...)
	if _, err := tx.Exec(ctx, `UPDATE audit_findings SET `+findingComputedColumns+`,
		needs_reevaluation = false, reevaluation_reason = NULL WHERE id = $1`, args...); err != nil {
		return fmt.Errorf("atualização do achado %s falhou: %w", e.row.fact.Key, err)
	}
	class, status := e.result.Classification, findingStatus(e.result)
	if err := history(ctx, tx, audit.clientID, ex.id, "recomputed", &before.Classification, &class, &before.Status, &status,
		"", map[string]any{"before": before, "after": map[string]any{
			"expected_value": decText(e.result.Expected), "charged_value": e.row.fact.Charged.String(),
			"difference_value": decText(e.result.Difference), "expected_source": e.result.ExpectedSource}},
		nil, "worker"); err != nil {
		return err
	}
	// Evidência de cláusula que o motor anexou e que já não fundamenta o achado é revogada, com motivo.
	keep := make([]uuid.UUID, 0, len(e.result.Clauses))
	for _, c := range e.result.Clauses {
		keep = append(keep, c.ID)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE audit_evidences SET revoked_at = now(), revoke_reason = 'A reexecução da auditoria deixou de usar esta cláusula.'
		 WHERE audit_finding_id = $1 AND origin = 'engine' AND revoked_at IS NULL
		   AND contract_clause_id IS NOT NULL AND NOT (contract_clause_id = ANY($2))`, ex.id, keep); err != nil {
		return fmt.Errorf("revogação de evidência superada falhou: %w", err)
	}
	if err := attachEngineEvidence(ctx, tx, audit.clientID, ex.id, e); err != nil {
		return err
	}
	if err := registerClauseUses(ctx, tx, ex.id, e); err != nil {
		return err
	}
	return resolveStaleUses(ctx, tx, ex.id, nil, "Achado recalculado pela reexecução da auditoria.")
}

func resolveStaleUses(ctx context.Context, tx pgx.Tx, findingID uuid.UUID, by *uuid.UUID, note string) error {
	stale, err := contracts.StaleUsesTx(ctx, tx, ClauseUseEntity, findingID.String())
	if err != nil {
		return err
	}
	for _, use := range stale {
		if err := contracts.ResolveStaleUseTx(ctx, tx, use.ID, by, note); err != nil && !errors.Is(err, contracts.ErrUsageNotFound) {
			return err
		}
	}
	return nil
}

func flagFinding(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, ex existingFinding, reason string) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE audit_findings SET needs_reevaluation = true, reevaluation_reason = $2
		WHERE id = $1 AND (NOT needs_reevaluation OR reevaluation_reason IS DISTINCT FROM $2)`, ex.id, reason)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	return true, history(ctx, tx, clientID, ex.id, "flagged_for_reevaluation", nil, nil, nil, nil, reason, nil, nil, "worker")
}

func closeFinding(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, id uuid.UUID, kind, reason string, by *uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE audit_findings SET active = false, ended_at = now(), end_kind = $2, end_reason = $3,
		superseded_by_audit_id = $4 WHERE id = $1 AND active`, id, kind, reason, by); err != nil {
		return fmt.Errorf("encerramento do achado falhou: %w", err)
	}
	event := "closed"
	if kind == "superseded" {
		event = "superseded"
	}
	return history(ctx, tx, clientID, id, event, nil, nil, nil, nil, reason, map[string]any{"superseded_by_audit_id": by}, nil, "worker")
}

// persist reconcilia os achados calculados com o que já existe. Reexecutar a mesma auditoria sobre a
// mesma base não cria, não altera e não registra nada (idempotência).
func persist(ctx context.Context, tx pgx.Tx, audit auditRow, items []evaluated) (RunStats, error) {
	stats := RunStats{Facts: len(items)}
	rows, err := tx.Query(ctx, `
		SELECT f.fact_key, f.id, f.audit_id, a.status, f.classification_origin, f.result_hash, f.status, f.needs_reevaluation,
		       EXISTS (SELECT 1 FROM dispute_findings d WHERE d.audit_finding_id = f.id AND d.active)
		  FROM audit_findings f JOIN audits a ON a.id = f.audit_id
		 WHERE f.client_id = $1 AND f.active`, audit.clientID)
	if err != nil {
		return stats, err
	}
	existing := map[string]existingFinding{}
	for rows.Next() {
		var key string
		var ex existingFinding
		if err := rows.Scan(&key, &ex.id, &ex.auditID, &ex.auditStatus, &ex.origin, &ex.hash, &ex.status, &ex.needsReeval,
			&ex.inDispute); err != nil {
			rows.Close()
			return stats, err
		}
		existing[key] = ex
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return stats, err
	}

	seen := map[string]bool{}
	for _, e := range items {
		key := e.row.fact.Key
		seen[key] = true
		ex, found := existing[key]
		switch {
		case !found:
			if _, err := insertFinding(ctx, tx, audit, e, nil); err != nil {
				return stats, err
			}
			stats.Created++
		case ex.auditID == audit.id:
			switch {
			case ex.hash == e.result.Hash:
				if ex.origin == originEngine && ex.needsReeval {
					if _, err := tx.Exec(ctx, `UPDATE audit_findings SET needs_reevaluation = false, reevaluation_reason = NULL
						WHERE id = $1`, ex.id); err != nil {
						return stats, err
					}
				}
				stats.Unchanged++
			case ex.origin == originEngine && !ex.inDispute:
				if err := recomputeFinding(ctx, tx, audit, e, ex); err != nil {
					return stats, err
				}
				stats.Updated++
			default:
				// Decisão humana nunca é sobrescrita pelo motor: o achado é sinalizado para reavaliação.
				flagged, err := flagFinding(ctx, tx, audit.clientID, ex,
					"A reexecução da auditoria apurou resultado diferente do que foi revisado. Reabra o achado para recalcular ou registre a reavaliação.")
				if err != nil {
					return stats, err
				}
				if flagged {
					stats.Flagged++
				}
				stats.Preserved++
			}
		case ex.origin == originEngine && !ex.inDispute && ex.auditStatus != StatusApproved && ex.auditStatus != StatusClosed:
			// Reavaliação por outra auditoria: o achado anterior é encerrado com histórico, não sobrescrito (BR-047).
			id := audit.id
			if err := closeFinding(ctx, tx, audit.clientID, ex.id, "superseded",
				"Substituído pelo achado da auditoria "+audit.code+", que reavaliou o mesmo fato.", &id); err != nil {
				return stats, err
			}
			previous := ex.id
			if _, err := insertFinding(ctx, tx, audit, e, &previous); err != nil {
				return stats, err
			}
			stats.Superseded++
			stats.Created++
		default:
			stats.Preserved++
		}
	}

	// Fatos que saíram do recorte (taxa removida, transação excluída): o achado desta auditoria é
	// encerrado se nunca foi revisado; se foi, fica sinalizado.
	for key, ex := range existing {
		if ex.auditID != audit.id || seen[key] {
			continue
		}
		if ex.origin == originEngine && !ex.inDispute {
			if err := closeFinding(ctx, tx, audit.clientID, ex.id, "fact_removed",
				"O fato auditado não está mais no recorte da auditoria (registro removido ou fora do período).", nil); err != nil {
				return stats, err
			}
			stats.Closed++
			continue
		}
		flagged, err := flagFinding(ctx, tx, audit.clientID, ex,
			"O fato auditado não está mais no recorte da auditoria. Reavalie o achado.")
		if err != nil {
			return stats, err
		}
		if flagged {
			stats.Flagged++
		}
	}
	return stats, nil
}

func hashInput(audit auditRow, items []evaluated) string {
	h := sha256.New()
	rs, _ := json.Marshal(audit.ruleset)
	fmt.Fprintf(h, "%s|%s|%s|%s|%s|%s\n", engine.Version, rs, audit.clientID, audit.category, audit.periodStart, audit.periodEnd)
	for _, e := range items {
		f := e.row.fact
		fmt.Fprintf(h, "%s|%s|%s|%s|%s|%s|%s\n", f.Key, f.FeeType, f.Charged.String(), deref(decText(f.Base)), f.Currency, f.Date,
			e.result.ClauseOutcome)
		for _, c := range e.result.Clauses {
			fmt.Fprintf(h, "  %s|%d|%t\n", c.ID, c.Version, c.Validated)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hashResult(items []evaluated) string {
	h := sha256.New()
	for _, e := range items {
		fmt.Fprintf(h, "%s|%s\n", e.row.fact.Key, e.result.Hash)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func deref(value *string) string {
	if value == nil {
		return "null"
	}
	return *value
}

func lockAudit(ctx context.Context, tx pgx.Tx, id uuid.UUID) (auditRow, error) {
	var a auditRow
	var ruleset string
	err := tx.QueryRow(ctx, `SELECT id, client_id, company_id, code, category, period_start::text, period_end::text, status,
		ruleset::text FROM audits WHERE id = $1 FOR UPDATE`, id).
		Scan(&a.id, &a.clientID, &a.companyID, &a.code, &a.category, &a.periodStart, &a.periodEnd, &a.status, &ruleset)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal([]byte(ruleset), &a.ruleset); err != nil {
		return a, fmt.Errorf("ruleset da auditoria %s ilegível: %w", id, err)
	}
	if a.ruleset.Timezone == "" {
		a.ruleset.Timezone = txfilter.InstanceTimezone
	}
	return a, nil
}

// Execute roda uma auditoria enfileirada, com o ruleset congelado nela (BR-047). É idempotente e
// determinística: tudo o que grava acontece em uma única transação; falhou, nada fica pela metade.
func (s *Service) Execute(ctx context.Context, auditID uuid.UUID) error {
	began := s.now()
	scope := db.UnrestrictedScope(nil)

	var clientID uuid.UUID
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			UPDATE audits SET status = 'running', started_at = now(), failure_reason = NULL
			 WHERE id = $1 AND status IN ('queued', 'running') RETURNING client_id`, auditID).Scan(&clientID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reserva da auditoria %s falhou: %w", auditID, err)
	}

	return s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if err := clientLock(ctx, tx, clientID); err != nil {
			return err
		}
		audit, err := lockAudit(ctx, tx, auditID)
		if err != nil {
			return err
		}
		if audit.status != StatusRunning {
			return nil
		}
		facts, err := loadFacts(ctx, tx, audit)
		if err != nil {
			return err
		}
		items, err := evaluateAll(ctx, tx, audit, facts)
		if err != nil {
			return err
		}
		stats, err := persist(ctx, tx, audit, items)
		if err != nil {
			return err
		}
		stats.InputHash, stats.ResultHash = hashInput(audit, items), hashResult(items)
		stats.DurationMs = s.now().Sub(began).Milliseconds()
		statsJSON, _ := json.Marshal(stats)
		if _, err := tx.Exec(ctx, `
			UPDATE audits a
			   SET status = CASE WHEN EXISTS (SELECT 1 FROM audit_findings f
			                                   WHERE f.audit_id = a.id AND f.active AND f.status IN ('pending_review', 'rejected'))
			                     THEN 'in_review' ELSE 'validated' END,
			       finished_at = now(), input_hash = $2, result_hash = $3, run_count = run_count + 1, last_run = $4::jsonb
			 WHERE a.id = $1`, auditID, stats.InputHash, stats.ResultHash, string(statsJSON)); err != nil {
			return fmt.Errorf("fechamento da auditoria falhou: %w", err)
		}
		if err := ops.LogTx(ctx, tx, ops.Entry{
			ClientID: &clientID, ActorType: "worker", Action: "audits.run_completed", EntityType: "audit",
			EntityID: auditID.String(), After: stats,
		}); err != nil {
			return err
		}
		if stats.Created+stats.Updated+stats.Flagged == 0 {
			return nil
		}
		if err := ops.NotifyTx(ctx, tx, ops.Notification{
			ClientID: &clientID, Kind: "audits.run_completed", Severity: "info",
			Title: "Auditoria " + audit.code + " executada",
			Body: fmt.Sprintf("%d cobrança(s) analisada(s): %d achado(s) novo(s), %d atualizado(s), %d sinalizado(s) para reavaliação.",
				stats.Facts, stats.Created, stats.Updated, stats.Flagged),
			Link: "/auditorias?audit_id=" + auditID.String(), EntityType: "audit", EntityID: auditID.String(),
		}); err != nil {
			return err
		}
		if s.mailer == nil {
			return nil
		}
		return s.mailer.EnqueueToClientTx(ctx, tx, clientID, "audits.read", notify.Request{
			Template:   "audit.completed",
			EntityType: "audit",
			EntityID:   auditID.String(),
			Vars:       map[string]string{"audit": audit.code},
			Facts: []notify.Fact{
				{Label: "Cobranças analisadas", Value: strconv.Itoa(stats.Facts), Mono: true},
				{Label: "Achados novos", Value: strconv.Itoa(stats.Created), Mono: true},
				{Label: "Reavaliar", Value: strconv.Itoa(stats.Flagged), Mono: true},
			},
			ActionPath: "/auditorias?audit_id=" + auditID.String(),
		})
	})
}

const (
	reasonRetrying  = "Falha temporária ao executar a auditoria. A execução será repetida automaticamente; nenhum achado parcial foi gravado."
	reasonExhausted = "A execução falhou repetidas vezes por erro interno e não será repetida. Nenhum achado parcial foi gravado. Execute a auditoria de novo; se o problema persistir, acione o suporte."
	reasonTaskGone  = "A execução foi interrompida: a tarefa correspondente falhou em definitivo ou foi cancelada na fila. Nenhum achado parcial foi gravado. Execute a auditoria de novo."
)

// HandleJob executa a tarefa audits.run.
func (s *Service) HandleJob(ctx context.Context, payload json.RawMessage, attempt, maxAttempts int) error {
	var body struct {
		AuditID string `json:"audit_id"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil // payload ilegível nunca passará a ser legível: não adianta repetir
	}
	id, err := uuid.Parse(body.AuditID)
	if err != nil {
		return nil
	}
	err = s.Execute(ctx, id)
	if err == nil {
		return nil
	}
	definitive := attempt >= maxAttempts
	reason := reasonRetrying
	if definitive {
		reason = reasonExhausted
	}
	if markErr := s.markFailed(context.WithoutCancel(ctx), id, reason, definitive); markErr != nil {
		return errors.Join(err, markErr)
	}
	return err
}

func (s *Service) markFailed(ctx context.Context, id uuid.UUID, reason string, definitive bool) error {
	status := StatusQueued
	if definitive {
		status = StatusFailed
	}
	return s.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		var clientID uuid.UUID
		err := tx.QueryRow(ctx, `UPDATE audits SET status = $2, failure_reason = $3
			WHERE id = $1 AND status IN ('queued', 'running') RETURNING client_id`, id, status, reason).Scan(&clientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || !definitive {
			return err
		}
		return ops.LogTx(ctx, tx, ops.Entry{
			ClientID: &clientID, ActorType: "worker", Action: "audits.run_failed", EntityType: "audit",
			EntityID: id.String(), After: map[string]any{"failure_reason": reason},
		})
	})
}

// stuckGrace dá tempo de a tarefa recém-enfileirada aparecer para o worker.
const stuckGrace = 2 * time.Minute

// ReconcileStuck encerra como falha as auditorias cuja tarefa não existe mais em estado executável.
func (s *Service) ReconcileStuck(ctx context.Context) (int, error) {
	return s.reconcileStuck(ctx, nil, stuckGrace)
}

func (s *Service) reconcileStuck(ctx context.Context, only []uuid.UUID, grace time.Duration) (int, error) {
	var ids []uuid.UUID
	err := s.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT a.id FROM audits a
			 WHERE a.status IN ('queued', 'running')
			   AND coalesce(a.queued_at, a.created_at) <= now() - make_interval(secs => $3)
			   AND ($4::uuid[] IS NULL OR a.id = ANY($4))
			   AND NOT EXISTS (
			       SELECT 1 FROM tasks t
			        WHERE t.queue = $1 AND t.idempotency_key LIKE $2 || a.id::text || ':%' AND t.status IN ('queued', 'running'))`,
			QueueName, TaskType+":", grace.Seconds(), only)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("busca de auditorias presas falhou: %w", err)
	}
	for _, id := range ids {
		if err := s.markFailed(ctx, id, reasonTaskGone, true); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}
