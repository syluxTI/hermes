package integrations

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/normalize"
	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

// counts é o resultado da gravação de um lote de registros.
type counts struct {
	fetched, promoted, duplicate, updated, conflict, rejected int
}

func (c *counts) add(o counts) {
	c.fetched += o.fetched
	c.promoted += o.promoted
	c.duplicate += o.duplicate
	c.updated += o.updated
	c.conflict += o.conflict
	c.rejected += o.rejected
}

func hashHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// canonicalJSON reescreve o JSON com chaves ordenadas e sem espaços, preservando a grafia dos números.
// É a forma sobre a qual se calcula o hash de uma versão: reler o mesmo registro reproduz o mesmo hash.
func canonicalJSON(raw []byte) ([]byte, any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return nil, nil, err
	}
	out, err := json.Marshal(tree)
	return out, tree, err
}

// sourceSystem é a origem lógica dos registros de uma conexão, no molde da ingestão por arquivo
// ("file:<conta>" ou "file:<empresa>"): o provedor mais a conta de destino, para movimentação, ou a
// empresa, para transação. Desconectar e reconectar o mesmo provedor reproduz as mesmas identidades.
func sourceSystem(c *Connection, recordType string) string {
	if recordType == provider.RecordBankMovement && c.FinancialAccount != nil {
		return "integration:" + c.ProviderKey + ":" + c.FinancialAccount.ID.String()
	}
	return "integration:" + c.ProviderKey + ":" + c.CompanyID.String()
}

// rawRecordPayload monta o conteúdo do raw_record no molde de ingestion.rawRecordPayload: o objeto do
// provedor intocado em "data", a proveniência ao redor, e o SHA-256 de json.Marshal do mapa — a forma
// canônica que o ledger recalcula em GET .../source.
func rawRecordPayload(c *Connection, syncID uuid.UUID, rec provider.RawRecord, contentHash string, data any) ([]byte, string, error) {
	body, err := json.Marshal(map[string]any{
		"integration_id":      c.ID.String(),
		"integration_sync_id": syncID.String(),
		"provider":            c.ProviderKey,
		"resource":            string(rec.Resource),
		"external_id":         rec.ExternalID,
		"content_hash":        contentHash,
		"data":                data,
	})
	if err != nil {
		return nil, "", err
	}
	return body, hashHex(body), nil
}

var (
	amountPattern   = regexp.MustCompile(`^\d{1,14}(\.\d{1,6})?$`)
	signedPattern   = regexp.MustCompile(`^-?\d{1,14}(\.\d{1,6})?$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
	txStatuses      = []string{"pending", "settled", "canceled", "refunded", "disputed"}
)

// checkNormalized recusa, com motivo, o registro que violaria o núcleo. Uma linha ruim é rejeitada
// sozinha; ela não derruba a página inteira nem entra com valor ajustado.
func checkNormalized(n model.Normalized, recordType string) string {
	if !oneOf(n.Direction, "inflow", "outflow") {
		return "sentido do lançamento ausente ou inválido"
	}
	if !amountPattern.MatchString(n.Amount) {
		return "valor fora do formato decimal aceito"
	}
	if !currencyPattern.MatchString(n.Currency) {
		return "moeda ausente ou inválida"
	}
	if _, err := time.Parse(time.RFC3339, n.OccurredAt); err != nil {
		return "data do fato ausente ou inválida"
	}
	if _, err := time.Parse(time.DateOnly, n.CompetenceDate); err != nil {
		return "data de competência ausente ou inválida"
	}
	if n.ExternalID == nil || strings.TrimSpace(*n.ExternalID) == "" {
		return "registro sem identificador externo"
	}
	for name, value := range map[string]*string{"líquido": n.NetAmount, "taxa": n.FeeAmount, "imposto": n.TaxAmount, "desconto": n.DiscountAmount} {
		if value != nil && !amountPattern.MatchString(*value) {
			return "valor de " + name + " fora do formato decimal aceito"
		}
	}
	if n.BalanceAfter != nil && !signedPattern.MatchString(*n.BalanceAfter) {
		return "saldo fora do formato decimal aceito"
	}
	if n.SettledAt != nil {
		if _, err := time.Parse(time.RFC3339, *n.SettledAt); err != nil {
			return "data de liquidação inválida"
		}
	}
	if recordType == provider.RecordTransaction {
		if n.Target != model.TargetTransactions {
			return "registro de transação normalizado para outro destino"
		}
		if n.Kind != "" && !oneOf(n.Kind, txfilter.Kinds...) {
			return "tipo de transação desconhecido: " + n.Kind
		}
		if n.Status != "" && !oneOf(n.Status, txStatuses...) {
			return "estado de transação desconhecido: " + n.Status
		}
	} else if n.Target != model.TargetBankStatement {
		return "lançamento de extrato normalizado para outro destino"
	}
	return ""
}

const promoteTransaction = `
WITH x AS (SELECT $9::jsonb AS n),
ins AS (
	INSERT INTO transactions (id, client_id, company_id, financial_account_id, source_kind, source_system,
		source_record_id, raw_record_id, integration_sync_id, direction, kind, gross_amount, net_amount, fee_amount,
		tax_amount, discount_amount, currency, occurred_at, settled_at, competence_date, counterparty_name,
		counterparty_tax_id, description, installment_number, installment_total, external_reference, status,
		idempotency_key, source_sequence)
	SELECT $1, $2, $3, $4, 'integration', $5, $6, $7, $8, x.n->>'direction',
		COALESCE(NULLIF(x.n->>'kind', ''), 'other'), (x.n->>'amount')::numeric, (x.n->>'net_amount')::numeric,
		(x.n->>'fee_amount')::numeric, (x.n->>'tax_amount')::numeric, (x.n->>'discount_amount')::numeric,
		x.n->>'currency', (x.n->>'occurred_at')::timestamptz, (x.n->>'settled_at')::timestamptz,
		(x.n->>'competence_date')::date, x.n->>'counterparty_name', x.n->>'counterparty_tax_id',
		COALESCE(x.n->>'description', ''), (x.n->>'installment_number')::int, (x.n->>'installment_total')::int,
		x.n->>'external_reference', COALESCE(NULLIF(x.n->>'status', ''), 'pending'), $10, $11
	FROM x
	ON CONFLICT DO NOTHING
	RETURNING id
), raw AS (
	INSERT INTO raw_records (id, client_id, source_kind, integration_sync_id, provider_key, record_type, external_id,
		payload, payload_hash)
	SELECT $7, $2, 'integration', $8, $12, 'transaction', $13, $14::jsonb, $15 FROM ins
), fees AS (
	INSERT INTO payment_fees (client_id, transaction_id, fee_type, charged_amount, currency, provider_key, raw_record_id)
	SELECT $2, $1, 'other', (x.n->>'fee_amount')::numeric, x.n->>'currency', $12, $7 FROM x, ins
	WHERE (x.n->>'fee_amount')::numeric > 0
), logs AS (
	INSERT INTO activity_logs (client_id, actor_type, action, entity_type, entity_id, after)
	SELECT $2, 'integration', 'transactions.imported', 'transaction', $1::text,
		jsonb_build_object('integration_id', $16::uuid, 'integration_sync_id', $8::uuid, 'provider', $12::text,
			'raw_record_id', $7::uuid, 'source_record_id', $6::text)
	FROM ins
)
SELECT id FROM ins`

const promoteMovement = `
WITH x AS (SELECT $9::jsonb AS n),
ins AS (
	INSERT INTO financial_movements (id, client_id, company_id, financial_account_id, source_kind, source_system,
		source_record_id, integration_sync_id, direction, movement_type, amount, currency, balance_after, occurred_at,
		description, document_number, counterparty_name, counterparty_tax_id, raw_record_id, idempotency_key,
		source_sequence)
	SELECT $1, $2, $3, $4, 'integration', $5, $6, $8, x.n->>'direction', NULLIF(x.n->>'movement_type', ''),
		(x.n->>'amount')::numeric, x.n->>'currency', (x.n->>'balance_after')::numeric,
		(x.n->>'occurred_at')::timestamptz, COALESCE(x.n->>'description', ''), x.n->>'document_number',
		x.n->>'counterparty_name', x.n->>'counterparty_tax_id', $7, $10, $11
	FROM x
	ON CONFLICT DO NOTHING
	RETURNING id
), raw AS (
	INSERT INTO raw_records (id, client_id, source_kind, integration_sync_id, provider_key, record_type, external_id,
		payload, payload_hash)
	SELECT $7, $2, 'integration', $8, $12, 'bank_movement', $13, $14::jsonb, $15 FROM ins
)
SELECT id FROM ins`

// persistRecords grava um lote entregue pelo provedor (uma página de sincronização ou os registros de
// um webhook), na transação do chamador. Para cada registro, nesta ordem:
//
//  1. o payload como veio entra em integration_records, antes de qualquer normalização;
//  2. ele é normalizado; o que não normaliza fica rejeitado com o motivo, nunca descartado;
//  3. sem correspondente no núcleo, é promovido com a identidade idempotente da ingestão
//     (raw_record + transação/movimentação em um único comando, como em ingestion/commit.go);
//  4. já existente e igual, é duplicata; já existente com mudança de ciclo de vida (estado, liquidação,
//     líquido), a transação é atualizada com trilha antes/depois e novo raw_record; já existente com
//     mudança no que define o lançamento (valor, data, descrição), nada é alterado: fica em conflito,
//     para revisão humana.
func (s *Service) persistRecords(ctx context.Context, tx pgx.Tx, c *Connection, syncID uuid.UUID, eventID *uuid.UUID,
	adapter provider.Adapter, records []provider.RawRecord) (counts, error) {
	var out counts
	for _, rec := range records {
		out.fetched++
		canonical, tree, err := canonicalJSON(rec.Payload)
		if err != nil || strings.TrimSpace(rec.ExternalID) == "" {
			return out, &provider.ProtocolError{Detail: "o provedor entregou um registro sem identificador ou que não é JSON"}
		}
		if detail := unstorable(rec.ExternalID, canonical); detail != "" {
			return out, &provider.ProtocolError{Detail: detail}
		}
		var recID uuid.UUID
		err = tx.QueryRow(ctx,
			`INSERT INTO integration_records (client_id, integration_id, integration_sync_id, webhook_event_id, resource,
				record_type, external_id, payload, payload_hash)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9)
			 ON CONFLICT (integration_id, resource, external_id, payload_hash) DO NOTHING
			 RETURNING id`,
			c.ClientID, c.ID, syncID, eventID, string(rec.Resource), rec.RecordType, rec.ExternalID, string(canonical),
			hashHex(canonical)).Scan(&recID)
		if errors.Is(err, pgx.ErrNoRows) {
			// Esta versão exata do registro já foi coletada: reler a janela não repete nada. Só o que ficou
			// rejeitado é reavaliado, porque o motivo pode ter deixado de existir (conta vinculada depois,
			// por exemplo); enquanto existir, a execução volta a contá-lo como rejeitado.
			var previous string
			if err := tx.QueryRow(ctx,
				`SELECT id, status FROM integration_records
				  WHERE integration_id = $1 AND resource = $2 AND external_id = $3 AND payload_hash = $4 FOR UPDATE`,
				c.ID, string(rec.Resource), rec.ExternalID, hashHex(canonical)).Scan(&recID, &previous); err != nil {
				return out, err
			}
			if previous != RecordRejected {
				out.duplicate++
				continue
			}
		} else if err != nil {
			return out, err
		}
		outcome, err := s.settleRecord(ctx, tx, c, syncID, adapter, rec, tree)
		if err != nil {
			return out, err
		}
		normalized := any(nil)
		if outcome.normalized != nil {
			normalized = string(outcome.normalized)
		}
		if _, err := tx.Exec(ctx,
			`UPDATE integration_records SET status = $2, reason = $3, normalized = $4::jsonb, raw_record_id = $5,
				transaction_id = $6, movement_id = $7, processed_at = now()
			  WHERE id = $1`, recID, outcome.status, nullable(outcome.reason), normalized, outcome.rawID,
			outcome.transactionID, outcome.movementID); err != nil {
			return out, err
		}
		switch outcome.status {
		case RecordPromoted:
			out.promoted++
		case RecordDuplicate:
			out.duplicate++
		case RecordUpdated:
			out.updated++
		case RecordConflict:
			out.conflict++
		case RecordRejected:
			out.rejected++
		}
	}
	return out, nil
}

const (
	maxExternalIDBytes = 2048
)

var nulEscape = string([]byte{92, 'u', '0', '0', '0', '0'})

func unstorable(externalID string, canonical []byte) string {
	if n := len(externalID); n > maxExternalIDBytes {
		return fmt.Sprintf("o provedor entregou um registro com identificador de %d bytes, acima do limite de %d que o armazenamento aceita",
			n, maxExternalIDBytes)
	}
	if strings.ContainsRune(externalID, 0) || strings.Contains(string(canonical), nulEscape) {
		return "o provedor entregou um registro com byte nulo no conteúdo, que o armazenamento não aceita"
	}
	return ""
}

type recordOutcome struct {
	status        string
	reason        string
	normalized    []byte
	rawID         *uuid.UUID
	transactionID *uuid.UUID
	movementID    *uuid.UUID
}

func rejected(reason string) recordOutcome {
	return recordOutcome{status: RecordRejected, reason: truncate(reason, 400)}
}

func (s *Service) settleRecord(ctx context.Context, tx pgx.Tx, c *Connection, syncID uuid.UUID, adapter provider.Adapter,
	rec provider.RawRecord, tree any) (recordOutcome, error) {
	n, err := adapter.Normalize(rec)
	var recordErr *provider.RecordError
	switch {
	case errors.As(err, &recordErr):
		return rejected(recordErr.Reason), nil
	case errors.Is(err, provider.ErrCapabilityUnsupported):
		return rejected("o adaptador não normaliza este tipo de registro"), nil
	case err != nil:
		return recordOutcome{}, err
	}
	if n.ExternalID == nil || strings.TrimSpace(*n.ExternalID) != rec.ExternalID {
		return rejected("identificador externo divergente entre o registro e a normalização"), nil
	}
	if reason := checkNormalized(n, rec.RecordType); reason != "" {
		return rejected(reason), nil
	}
	normalizedJSON, err := json.Marshal(n)
	if err != nil {
		return recordOutcome{}, err
	}
	if rec.RecordType == provider.RecordBankMovement && c.FinancialAccount == nil {
		out := rejected("não há conta financeira vinculada à conexão para receber o lançamento de extrato")
		out.normalized = normalizedJSON
		return out, nil
	}
	identity := normalize.NewIdentifier(sourceSystem(c, rec.RecordType)).Next(n)
	payload, payloadHash, err := rawRecordPayload(c, syncID, rec, identity.ContentHash, tree)
	if err != nil {
		return recordOutcome{}, err
	}
	var sequence *int64
	if rec.Sequence != 0 {
		sequence = &rec.Sequence
	}
	var accountID *uuid.UUID
	if c.FinancialAccount != nil {
		accountID = &c.FinancialAccount.ID
	}
	out := recordOutcome{normalized: normalizedJSON}

	if rec.RecordType == provider.RecordBankMovement {
		var existingID uuid.UUID
		var existingHash *string
		err := tx.QueryRow(ctx,
			`SELECT m.id, r.payload->>'content_hash' FROM financial_movements m JOIN raw_records r ON r.id = m.raw_record_id
			  WHERE m.client_id = $1 AND m.source_system = $2 AND m.source_record_id = $3`,
			c.ClientID, identity.SourceSystem, identity.SourceRecordID).Scan(&existingID, &existingHash)
		if err == nil {
			out.movementID = &existingID
			if existingHash != nil && *existingHash != identity.ContentHash {
				out.status = RecordConflict
				out.reason = "O provedor entregou este lançamento de extrato com conteúdo diferente do já gravado. Nada foi alterado; revise."
				return out, nil
			}
			out.status = RecordDuplicate
			return out, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return recordOutcome{}, err
		}
		newID, rawID := uuid.New(), uuid.New()
		rows, err := tx.Query(ctx, promoteMovement, newID, c.ClientID, c.CompanyID, accountID, identity.SourceSystem,
			identity.SourceRecordID, rawID, syncID, string(normalizedJSON), identity.IdempotencyKey, sequence,
			c.ProviderKey, rec.ExternalID, string(payload), payloadHash)
		if err != nil {
			return recordOutcome{}, fmt.Errorf("promoção da movimentação falhou: %w", err)
		}
		inserted, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return recordOutcome{}, fmt.Errorf("promoção da movimentação falhou: %w", err)
		}
		if len(inserted) == 0 {
			out.status = RecordDuplicate
			return out, nil
		}
		out.status, out.movementID, out.rawID = RecordPromoted, &newID, &rawID
		return out, nil
	}

	var existing struct {
		id             uuid.UUID
		status         string
		settledAt      *time.Time
		netAmount      *string
		reconciliation string
		deleted        bool
		contentHash    *string
	}
	err = tx.QueryRow(ctx,
		`SELECT t.id, t.status, t.settled_at, t.net_amount::text, t.reconciliation_status, t.deleted_at IS NOT NULL,
		        r.payload->>'content_hash'
		   FROM transactions t JOIN raw_records r ON r.id = t.raw_record_id
		  WHERE t.client_id = $1 AND t.source_system = $2 AND t.source_record_id = $3
		    FOR UPDATE OF t`, c.ClientID, identity.SourceSystem, identity.SourceRecordID).
		Scan(&existing.id, &existing.status, &existing.settledAt, &existing.netAmount, &existing.reconciliation,
			&existing.deleted, &existing.contentHash)
	if errors.Is(err, pgx.ErrNoRows) {
		newID, rawID := uuid.New(), uuid.New()
		rows, err := tx.Query(ctx, promoteTransaction, newID, c.ClientID, c.CompanyID, accountID, identity.SourceSystem,
			identity.SourceRecordID, rawID, syncID, string(normalizedJSON), identity.IdempotencyKey, sequence,
			c.ProviderKey, rec.ExternalID, string(payload), payloadHash, c.ID)
		if err != nil {
			return recordOutcome{}, fmt.Errorf("promoção da transação falhou: %w", err)
		}
		inserted, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return recordOutcome{}, fmt.Errorf("promoção da transação falhou: %w", err)
		}
		if len(inserted) == 0 {
			out.status = RecordDuplicate
			return out, nil
		}
		out.status, out.transactionID, out.rawID = RecordPromoted, &newID, &rawID
		return out, nil
	}
	if err != nil {
		return recordOutcome{}, err
	}

	out.transactionID = &existing.id
	if existing.contentHash != nil && *existing.contentHash != identity.ContentHash {
		out.status = RecordConflict
		out.reason = "O provedor alterou campos que definem o lançamento (valor, data, descrição ou contraparte) depois da promoção. Nada foi alterado; revise."
		return out, nil
	}
	newStatus := n.Status
	if newStatus == "" {
		newStatus = existing.status
	}
	var newSettled *time.Time
	if n.SettledAt != nil {
		at, _ := time.Parse(time.RFC3339, *n.SettledAt)
		newSettled = &at
	}
	settledChanged := newSettled != nil && (existing.settledAt == nil || !existing.settledAt.Equal(*newSettled))
	netChanged := false
	if n.NetAmount != nil {
		netChanged = true
		if existing.netAmount != nil {
			left, errLeft := decimal.NewFromString(*existing.netAmount)
			right, errRight := decimal.NewFromString(*n.NetAmount)
			netChanged = errLeft != nil || errRight != nil || !left.Equal(right)
		}
	}
	if newStatus == existing.status && !settledChanged && !netChanged {
		out.status = RecordDuplicate
		return out, nil
	}
	switch {
	case existing.deleted:
		out.status, out.reason = RecordConflict, "O provedor atualizou um lançamento que foi excluído no Hermes. Nada foi alterado; revise."
		return out, nil
	case existing.reconciliation != "unreconciled":
		out.status, out.reason = RecordConflict, "O provedor atualizou um lançamento que já passou pela conciliação. Nada foi alterado; revise."
		return out, nil
	}
	rawID := uuid.New()
	if _, err := tx.Exec(ctx,
		`INSERT INTO raw_records (id, client_id, source_kind, integration_sync_id, provider_key, record_type, external_id,
			payload, payload_hash)
		 VALUES ($1, $2, 'integration', $3, $4, 'transaction', $5, $6::jsonb, $7)`,
		rawID, c.ClientID, syncID, c.ProviderKey, rec.ExternalID, string(payload), payloadHash); err != nil {
		return recordOutcome{}, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE transactions SET status = $2, settled_at = COALESCE($3, settled_at),
			net_amount = COALESCE($4::numeric, net_amount)
		  WHERE id = $1`, existing.id, newStatus, newSettled, n.NetAmount); err != nil {
		return recordOutcome{}, err
	}
	before := map[string]any{"status": existing.status, "settled_at": existing.settledAt, "net_amount": existing.netAmount}
	after := map[string]any{"status": newStatus, "settled_at": existing.settledAt, "net_amount": existing.netAmount,
		"integration_id": c.ID, "integration_sync_id": syncID, "provider": c.ProviderKey, "raw_record_id": rawID}
	if newSettled != nil {
		after["settled_at"] = newSettled
	}
	if n.NetAmount != nil {
		after["net_amount"] = *n.NetAmount
	}
	beforeJSON, _ := json.Marshal(before)
	afterJSON, _ := json.Marshal(after)
	if _, err := tx.Exec(ctx,
		`INSERT INTO activity_logs (client_id, actor_type, action, entity_type, entity_id, before, after)
		 VALUES ($1, 'integration', 'transactions.provider_updated', 'transaction', $2, $3::jsonb, $4::jsonb)`,
		c.ClientID, existing.id.String(), string(beforeJSON), string(afterJSON)); err != nil {
		return recordOutcome{}, err
	}
	out.status, out.rawID = RecordUpdated, &rawID
	return out, nil
}
