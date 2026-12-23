package ingestion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ingestion/entity"
	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/normalize"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

const commitBatch = 1000

// errNothingNew: entre a validação e o commit, outra importação promoveu todas as linhas.
var errNothingNew = errors.New("nenhuma linha nova a promover")

// promoteItem é uma linha a promover, como viaja para o SQL do lote.
type promoteItem struct {
	StagingID      uuid.UUID       `json:"staging_id"`
	RawID          uuid.UUID       `json:"raw_id"`
	RecID          uuid.UUID       `json:"rec_id"`
	Payload        json.RawMessage `json:"payload"`
	PayloadHash    string          `json:"payload_hash"`
	SourceRecordID string          `json:"source_record_id"`
	IdempotencyKey string          `json:"idempotency_key"`
	TableIndex     int             `json:"table_index"`
	RowNumber      int             `json:"row_number"`
	Seq            int64           `json:"seq"`
	N              json.RawMessage `json:"n"`

	status string
}

const promoteInput = `
WITH input AS (
	SELECT * FROM jsonb_to_recordset($1::jsonb) AS x(staging_id uuid, raw_id uuid, rec_id uuid, payload jsonb,
		payload_hash text, source_record_id text, idempotency_key text, table_index int, row_number int, seq bigint, n jsonb)
)`

// Cada lote é um único comando: o registro financeiro entra com ON CONFLICT DO NOTHING e o
// raw_record, a taxa, a trilha e o ponteiro do staging só são gravados para as linhas que de fato
// entraram. Assim uma corrida com outra importação não aborta a transação nem deixa raw_record
// órfão (raw_records é imutável: não haveria como removê-lo depois).
const promoteTransactions = promoteInput + `,
ins AS (
	INSERT INTO transactions (id, client_id, company_id, financial_account_id, source_kind, source_system,
		source_record_id, raw_record_id, ingestion_id, direction, kind, gross_amount, net_amount, fee_amount,
		tax_amount, discount_amount, currency, occurred_at, settled_at, competence_date, counterparty_name,
		counterparty_tax_id, description, installment_number, installment_total, external_reference, status,
		idempotency_key, created_by, source_sequence)
	SELECT x.rec_id, $2, $3, $4, 'file', $5, x.source_record_id, x.raw_id, $6, x.n->>'direction',
		COALESCE(NULLIF(x.n->>'kind', ''), 'other'), (x.n->>'amount')::numeric, (x.n->>'net_amount')::numeric,
		(x.n->>'fee_amount')::numeric, (x.n->>'tax_amount')::numeric, (x.n->>'discount_amount')::numeric,
		x.n->>'currency', (x.n->>'occurred_at')::timestamptz, (x.n->>'settled_at')::timestamptz,
		(x.n->>'competence_date')::date, x.n->>'counterparty_name', x.n->>'counterparty_tax_id',
		COALESCE(x.n->>'description', ''), (x.n->>'installment_number')::int, (x.n->>'installment_total')::int,
		x.n->>'external_reference', COALESCE(NULLIF(x.n->>'status', ''), 'pending'), x.idempotency_key, $7, x.seq
	FROM input x
	ON CONFLICT DO NOTHING
	RETURNING id
), raw AS (
	INSERT INTO raw_records (id, client_id, source_kind, ingestion_id, provider_key, record_type, external_id,
		payload, payload_hash, created_by)
	SELECT x.raw_id, $2, 'file', $6, 'file', 'transaction', x.n->>'external_id', x.payload, x.payload_hash, $7
	FROM input x JOIN ins ON ins.id = x.rec_id
), fees AS (
	INSERT INTO payment_fees (client_id, transaction_id, fee_type, charged_amount, currency, provider_key, raw_record_id)
	SELECT $2, x.rec_id, 'other', (x.n->>'fee_amount')::numeric, x.n->>'currency', 'file', x.raw_id
	FROM input x JOIN ins ON ins.id = x.rec_id
	WHERE (x.n->>'fee_amount')::numeric > 0
), logs AS (
	INSERT INTO activity_logs (client_id, actor_user_id, actor_type, action, entity_type, entity_id, after,
		ip, user_agent, request_id)
	SELECT $2, $7, $8, 'transactions.imported', 'transaction', x.rec_id::text,
		jsonb_build_object('ingestion_id', $6::uuid, 'file_name', $9::text, 'table_index', x.table_index,
			'row_number', x.row_number, 'raw_record_id', x.raw_id, 'source_record_id', x.source_record_id),
		$10::inet, $11, $12
	FROM input x JOIN ins ON ins.id = x.rec_id
), upd AS (
	UPDATE staging_records s SET promoted_transaction_id = x.rec_id, raw_record_id = x.raw_id
	FROM input x JOIN ins ON ins.id = x.rec_id
	WHERE s.id = x.staging_id
)
SELECT id FROM ins`

const promoteMovements = promoteInput + `,
ins AS (
	INSERT INTO financial_movements (id, client_id, company_id, financial_account_id, source_kind, source_system,
		source_record_id, ingestion_id, direction, movement_type, amount, currency, balance_after, occurred_at,
		description, document_number, counterparty_name, counterparty_tax_id, raw_record_id, idempotency_key,
		source_sequence)
	SELECT x.rec_id, $2, $3, $4, 'file', $5, x.source_record_id, $6, x.n->>'direction',
		NULLIF(x.n->>'movement_type', ''), (x.n->>'amount')::numeric, x.n->>'currency',
		(x.n->>'balance_after')::numeric, (x.n->>'occurred_at')::timestamptz, COALESCE(x.n->>'description', ''),
		x.n->>'document_number', x.n->>'counterparty_name', x.n->>'counterparty_tax_id', x.raw_id, x.idempotency_key, x.seq
	FROM input x
	ON CONFLICT DO NOTHING
	RETURNING id
), raw AS (
	INSERT INTO raw_records (id, client_id, source_kind, ingestion_id, provider_key, record_type, external_id,
		payload, payload_hash, created_by)
	SELECT x.raw_id, $2, 'file', $6, 'file', 'bank_movement', x.n->>'external_id', x.payload, x.payload_hash, $7
	FROM input x JOIN ins ON ins.id = x.rec_id
), upd AS (
	UPDATE staging_records s SET promoted_movement_id = x.rec_id, raw_record_id = x.raw_id
	FROM input x JOIN ins ON ins.id = x.rec_id
	WHERE s.id = x.staging_id
)
SELECT id FROM ins`

// rawRecordPayload monta o conteúdo do raw_record: a linha como veio do arquivo e a proveniência.
// O hash é o SHA-256 de json.Marshal deste mapa (chaves ordenadas, sem espaços), a mesma forma
// canônica que o ledger recalcula a partir do JSONB em GET .../source.
//
// content_hash é o hash de conteúdo da linha normalizada (normalize.ContentHash) no momento da
// promoção. Como o raw_record é imutável, ele diz para sempre com que conteúdo aquele identificador
// externo entrou, e é o que a validação compara para distinguir reimportação de conflito de identificador.
func rawRecordPayload(rec *record, tableIndex, rowNumber int, raw, contentHash string) ([]byte, string, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var data any
	if err := dec.Decode(&data); err != nil {
		return nil, "", fmt.Errorf("linha de staging ilegível: %w", err)
	}
	body, err := json.Marshal(map[string]any{
		"ingestion_id":         rec.ID.String(),
		"file_name":            rec.FileName,
		"file_checksum_sha256": rec.ChecksumSHA256,
		"detected_format":      rec.DetectedFormat,
		"attempt":              rec.Attempt,
		"table_index":          tableIndex,
		"row_number":           rowNumber,
		"content_hash":         contentHash,
		"data":                 data,
	})
	if err != nil {
		return nil, "", err
	}
	return body, hashText(string(body)), nil
}

func (s *Service) ocrMinConfidence(ctx context.Context) decimal.Decimal {
	if s.settings != nil {
		if value, err := s.settings.Decimal(ctx, ops.KeyIngestionOCRMinConfidence); err == nil {
			return value
		}
	}
	return decimal.New(85, -2)
}

// Commit promove as linhas válidas do staging ao núcleo em uma única transação: ou tudo, ou nada.
// Repetir com o mesmo Idempotency-Key devolve o resultado original sem promover de novo.
func (s *Service) Commit(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID, in CommitInput) (*CommitResult, error) {
	if strings.TrimSpace(in.IdempotencyKey) == "" {
		return nil, invalid("O cabeçalho Idempotency-Key é obrigatório no commit", "Idempotency-Key", "required")
	}
	minConfidence := s.ocrMinConfidence(ctx)
	for try := 0; ; try++ {
		var result *CommitResult
		err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			result, err = s.commitTx(ctx, tx, scope, audit, id, in, minConfidence)
			return err
		})
		switch {
		case err == nil:
			return result, nil
		case isRetryableTx(err) && try < 2:
			continue
		case errors.Is(err, errNothingNew):
			return nil, s.revalidateAfterRace(ctx, scope, audit, id)
		}
		return nil, err
	}
}

// revalidateAfterRace refaz a validação quando o commit descobre que nada mais há a promover:
// o staging estava desatualizado em relação ao núcleo.
func (s *Service) revalidateAfterRace(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID) error {
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := getRecord(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if rec.Status != StatusStaged {
			return nil
		}
		if err := s.startValidation(ctx, tx, rec); err != nil {
			return err
		}
		entry := audit
		entry.ClientID = &rec.ClientID
		entry.Action = "ingestion.validation_requested"
		entry.EntityType = "ingestion"
		entry.EntityID = id.String()
		entry.Before = map[string]any{"status": rec.Status}
		entry.After = map[string]any{"status": StatusValidating, "reason": "staging desatualizado no commit"}
		return ops.LogTx(ctx, tx, entry)
	})
	if err != nil {
		return err
	}
	s.queue.Notify(ctx, QueueName)
	return stateError("Todas as linhas deste arquivo foram promovidas por outra importação depois da validação. " +
		"Nada foi gravado e a validação está sendo refeita")
}

func (s *Service) commitTx(ctx context.Context, tx pgx.Tx, scope db.Scope, audit ops.Entry, id uuid.UUID,
	in CommitInput, minConfidence decimal.Decimal) (*CommitResult, error) {
	rec, err := getRecord(ctx, tx, id, true)
	if err != nil {
		return nil, err
	}
	request := hashText(in.IdempotencyKey)
	switch rec.Status {
	case StatusImported:
		if rec.meta.Commit != nil && rec.meta.Commit.Request == request {
			result := rec.meta.Commit.Result
			result.Ingestion = rec.Ingestion
			return &result, nil
		}
		return nil, stateError("A importação já foi promovida")
	case StatusStaged:
	default:
		return nil, stateError("Só é possível promover uma importação validada (estado staged); o estado atual é " + rec.Status)
	}
	// BR-014: valor lido por OCR nunca é promovido sem confirmação humana explícita.
	if rec.OCRApplied && !in.ConfirmOCR {
		detail := "O arquivo foi lido por OCR: confira os valores e confirme a leitura para promover"
		return nil, &ValidationError{Code: model.CodeOCRUnconfirmed, Detail: detail, Issues: []model.Issue{
			{Field: "confirm_ocr", Code: model.CodeOCRUnconfirmed, Message: detail, Severity: model.SeverityError}}}
	}

	counts := map[string]int{}
	rows, err := tx.Query(ctx,
		`SELECT validation_status, count(*)::int FROM staging_records WHERE ingestion_id = $1 GROUP BY 1`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			rows.Close()
			return nil, err
		}
		counts[name] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	statuses := []string{RowValid}
	if in.IncludeWarnings {
		statuses = append(statuses, RowWarning)
	}
	promotable := counts[RowValid]
	if in.IncludeWarnings {
		promotable += counts[RowWarning]
	}
	if promotable == 0 {
		detail := "Não há linha a promover sem incluir as linhas com aviso"
		return nil, &ValidationError{Code: "nothing_to_promote", Detail: detail, Issues: []model.Issue{
			{Field: "include_warnings", Code: "nothing_to_promote", Message: detail, Severity: model.SeverityError}}}
	}

	isStatement := rec.Target == model.TargetBankStatement
	descriptor := descriptorFor(rec.Target)
	system := sourceSystem(rec)
	actorType := "system"
	if scope.UserID != nil {
		actorType = "user"
	}
	var ip *string
	if addr, err := netip.ParseAddr(strings.TrimSpace(audit.IP)); err == nil {
		text := addr.String()
		ip = &text
	}
	nullable := func(value string) *string {
		if strings.TrimSpace(value) == "" {
			return nil
		}
		return &value
	}

	orders := map[int]string{}
	if descriptor == nil {
		orders, err = detectEntryOrders(ctx, tx, id)
		if err != nil {
			return nil, err
		}
	}
	promotion := entity.Promotion{
		ClientID: rec.ClientID, CompanyID: rec.CompanyID, IngestionID: rec.ID, FileName: rec.FileName,
		UserID: scope.UserID, ActorType: actorType, IP: ip, UserAgent: nullable(audit.UserAgent),
		RequestID: nullable(audit.RequestID),
	}

	promoted := 0
	var createdIDs []uuid.UUID
	conflicts := map[string]int{}
	byTable := map[int][]uuid.UUID{}
	lastTable, lastRow := -1, -1
	for batch := 1; ; batch++ {
		items, err := loadPromotable(ctx, tx, rec, descriptor, statuses, orders, lastTable, lastRow)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			break
		}
		lastTable, lastRow = items[len(items)-1].TableIndex, items[len(items)-1].RowNumber
		var ids []uuid.UUID
		if descriptor != nil {
			ids, err = promoteEntities(ctx, tx, descriptor, promotion, items)
		} else {
			body, marshalErr := json.Marshal(items)
			if marshalErr != nil {
				return nil, marshalErr
			}
			var inserted pgx.Rows
			if isStatement {
				inserted, err = tx.Query(ctx, promoteMovements, string(body), rec.ClientID, rec.CompanyID,
					rec.FinancialAccountID, system, rec.ID, scope.UserID)
			} else {
				inserted, err = tx.Query(ctx, promoteTransactions, string(body), rec.ClientID, rec.CompanyID,
					rec.FinancialAccountID, system, rec.ID, scope.UserID, actorType, rec.FileName, ip,
					nullable(audit.UserAgent), nullable(audit.RequestID))
			}
			if err == nil {
				ids, err = pgx.CollectRows(inserted, pgx.RowTo[uuid.UUID])
			}
		}
		if err != nil {
			return nil, fmt.Errorf("promoção do lote %d falhou: %w", batch, err)
		}
		done := make(map[uuid.UUID]bool, len(ids))
		for _, recID := range ids {
			done[recID] = true
		}
		var lost []promoteItem
		for _, item := range items {
			if done[item.RecID] {
				promoted++
				createdIDs = append(createdIDs, item.RecID)
				byTable[item.TableIndex] = append(byTable[item.TableIndex], item.RecID)
			} else {
				lost = append(lost, item)
				conflicts[item.status]++
			}
		}
		if descriptor != nil {
			if err := markEntityRaceDuplicates(ctx, tx, descriptor, rec.ClientID, lost); err != nil {
				return nil, err
			}
		} else if err := markRaceDuplicates(ctx, tx, rec, system, lost); err != nil {
			return nil, err
		}
		if batch == 1 && promotable >= analyzeThreshold {
			if err := refreshRawRecordStats(ctx, tx); err != nil {
				return nil, err
			}
		}
		if s.commitHook != nil {
			if err := s.commitHook(batch); err != nil {
				return nil, err
			}
		}
		if len(items) < commitBatch {
			break
		}
	}
	lostTotal := conflicts[RowValid] + conflicts[RowWarning]
	if promoted == 0 {
		if descriptor == nil {
			return nil, errNothingNew
		}
		return s.settleEmptyEntityCommit(ctx, tx, audit, rec, counts, conflicts, lostTotal, request)
	}

	var statementIDs []uuid.UUID
	if isStatement && descriptor == nil {
		statementIDs, err = createStatements(ctx, tx, rec, byTable, orders, scope.UserID)
		if err != nil {
			return nil, err
		}
	}

	if _, err := tx.Exec(ctx,
		`UPDATE ingestions SET status = 'imported', imported_at = now(), imported_by = $2::uuid, promoted_count = $3,
			valid_count = valid_count - $4, warning_count = warning_count - $5, duplicate_count = duplicate_count + $6,
			ocr_confirmed_by = CASE WHEN $7::bool THEN $2::uuid END,
			ocr_confirmed_at = CASE WHEN $7::bool THEN now() END
		 WHERE id = $1`, id, scope.UserID, promoted, conflicts[RowValid], conflicts[RowWarning], lostTotal,
		rec.OCRApplied); err != nil {
		return nil, err
	}
	final, err := getRecord(ctx, tx, id, false)
	if err != nil {
		return nil, err
	}
	result := &CommitResult{
		Ingestion:         final.Ingestion,
		Promoted:          promoted,
		SkippedDuplicates: counts[RowDuplicate] + lostTotal,
		SkippedInvalid:    counts[RowInvalid],
	}
	if !in.IncludeWarnings {
		result.SkippedWarnings = counts[RowWarning]
	}
	if len(statementIDs) > 0 {
		result.BankStatementID = &statementIDs[0]
	}
	if descriptor != nil {
		result.EntityIDs = createdIDs
	}
	if err := mergeMeta(ctx, tx, id, map[string]any{"commit": commitMemo{Request: request, Result: *result}}); err != nil {
		return nil, err
	}

	entry := audit
	entry.ClientID = &rec.ClientID
	entry.Action = "ingestion.imported"
	entry.EntityType = "ingestion"
	entry.EntityID = id.String()
	entry.Before = map[string]any{"status": StatusStaged}
	after := map[string]any{
		"status": StatusImported, "file_name": rec.FileName, "checksum_sha256": rec.ChecksumSHA256,
		"target": string(rec.Target), "promoted": promoted, "skipped_duplicates": result.SkippedDuplicates,
		"skipped_invalid": result.SkippedInvalid, "skipped_warnings": result.SkippedWarnings,
		"include_warnings": in.IncludeWarnings, "bank_statement_ids": statementIDs, "ocr_applied": rec.OCRApplied,
	}
	if rec.OCRApplied {
		after["ocr_confirmed"] = true
		after["ocr_confidence"] = rec.OCRConfidence
		after["ocr_min_confidence"] = minConfidence.String()
		below := true
		if rec.OCRConfidence != nil {
			if confidence, err := decimal.NewFromString(*rec.OCRConfidence); err == nil {
				below = confidence.LessThan(minConfidence)
			}
		}
		after["ocr_below_min_confidence"] = below
	}
	entry.After = after
	if err := ops.LogTx(ctx, tx, entry); err != nil {
		return nil, err
	}
	return result, nil
}

// analyzeThreshold é a partir de quantas linhas promovíveis o commit confere as estatísticas de raw_records.
const analyzeThreshold = 5000

// refreshRawRecordStats evita um custo quadrático medido na promoção de arquivos grandes.
//
// Cada linha promovida dispara duas conferências de chave estrangeira contra raw_records por
// (id, client_id). Com as estatísticas da tabela vazias (base nova, ou tabela que estava vazia no
// último autoanalyze), o planejador escolhe para essa conferência o índice que começa por
// client_id e percorre todos os registros do cliente, inclusive os inseridos pelo próprio commit:
// 20 mil linhas levaram 69 s. Um ANALYZE dentro da transação enxerga as linhas do primeiro lote e
// devolve a conferência ao índice único. Ele só tem efeito se o papel da aplicação tiver o
// privilégio MAINTAIN em raw_records; sem o privilégio o PostgreSQL apenas avisa e segue.
func refreshRawRecordStats(ctx context.Context, tx pgx.Tx) error {
	var tuples float64
	if err := tx.QueryRow(ctx, `SELECT reltuples FROM pg_class WHERE oid = 'raw_records'::regclass`).Scan(&tuples); err != nil {
		return err
	}
	if tuples >= commitBatch {
		return nil
	}
	_, err := tx.Exec(ctx, `ANALYZE raw_records`)
	return err
}

// loadPromotable lê o próximo lote de linhas promovíveis, na ordem do arquivo.
func loadPromotable(ctx context.Context, tx pgx.Tx, rec *record, descriptor *entity.Descriptor,
	statuses []string, orders map[int]string, afterTable, afterRow int) ([]promoteItem, error) {
	rows, err := tx.Query(ctx,
		`SELECT id, table_index, row_number, raw_payload::text, normalized::text, source_record_id,
			idempotency_key, validation_status
		 FROM staging_records
		 WHERE ingestion_id = $1 AND validation_status = ANY($2) AND (table_index, row_number) > ($3, $4)
		   AND promoted_transaction_id IS NULL AND promoted_movement_id IS NULL
		   AND promoted_entity_id IS NULL
		 ORDER BY table_index, row_number LIMIT $5`, rec.ID, statuses, afterTable, afterRow, commitBatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []promoteItem
	for rows.Next() {
		var item promoteItem
		var raw string
		var normalized, sourceID, key *string
		if err := rows.Scan(&item.StagingID, &item.TableIndex, &item.RowNumber, &raw, &normalized, &sourceID,
			&key, &item.status); err != nil {
			return nil, err
		}
		if normalized == nil || sourceID == nil || key == nil {
			return nil, fmt.Errorf("linha %d em staging marcada como promovível sem identidade", item.RowNumber)
		}
		contentHash := ""
		if descriptor != nil {
			var value entity.Record
			if err := json.Unmarshal([]byte(*normalized), &value); err != nil {
				return nil, fmt.Errorf("linha %d em staging com cadastro normalizado ilegível: %w", item.RowNumber, err)
			}
			contentHash = entity.ContentHash(value)
		} else {
			var n model.Normalized
			if err := json.Unmarshal([]byte(*normalized), &n); err != nil {
				return nil, fmt.Errorf("linha %d em staging com registro normalizado ilegível: %w", item.RowNumber, err)
			}
			contentHash = normalize.ContentHash(n)
		}
		payload, hash, err := rawRecordPayload(rec, item.TableIndex, item.RowNumber, raw, contentHash)
		if err != nil {
			return nil, err
		}
		item.Seq = sourceSequence(item.TableIndex, item.RowNumber, orders[item.TableIndex])
		item.RawID, item.RecID = uuid.New(), uuid.New()
		item.Payload, item.PayloadHash = payload, hash
		item.SourceRecordID, item.IdempotencyKey = *sourceID, *key
		item.N = json.RawMessage(*normalized)
		items = append(items, item)
	}
	return items, rows.Err()
}

// markRaceDuplicates reclassifica como duplicata as linhas que outra importação promoveu entre a
// validação e o commit.
func markRaceDuplicates(ctx context.Context, tx pgx.Tx, rec *record, system string, lost []promoteItem) error {
	if len(lost) == 0 {
		return nil
	}
	ids := make([]string, len(lost))
	for i, item := range lost {
		ids[i] = item.SourceRecordID
	}
	existing, err := existingInCore(ctx, tx, rec, system, ids)
	if err != nil {
		return err
	}
	issue, err := json.Marshal([]model.Issue{{
		Code: model.CodeDuplicateInLedger, Severity: model.SeverityError,
		Message: "Este lançamento foi promovido por outra importação depois da validação e não foi promovido de novo.",
	}})
	if err != nil {
		return err
	}
	column := "duplicate_of_transaction_id"
	if rec.Target == model.TargetBankStatement {
		column = "duplicate_of_movement_id"
	}
	for _, item := range lost {
		var duplicateOf *uuid.UUID
		if found, ok := existing[item.SourceRecordID]; ok {
			duplicateOf = &found.id
		}
		if _, err := tx.Exec(ctx,
			`UPDATE staging_records SET validation_status = 'duplicate', `+column+` = $2,
				validation_errors = validation_errors || $3::jsonb
			 WHERE id = $1`, item.StagingID, duplicateOf, string(issue)); err != nil {
			return err
		}
	}
	return nil
}

// declaredBalance devolve o saldo declarado se ele couber em NUMERIC(20,6) sem arredondar.
func declaredBalance(value *string) *string {
	if value == nil {
		return nil
	}
	parsedValue, err := decimal.NewFromString(strings.TrimSpace(*value))
	if err != nil || parsedValue.Exponent() < -6 || parsedValue.Abs().GreaterThanOrEqual(decimal.New(1, 14)) {
		return nil
	}
	text := parsedValue.StringFixed(6)
	return &text
}

// createStatements grava um bank_statement por extrato com movimentação promovida e liga as
// movimentações a ele. Período e saldo vêm só do que o arquivo declara (OFX); arquivo tabular
// não declara nenhum dos dois, e eles ficam nulos.
func createStatements(ctx context.Context, tx pgx.Tx, rec *record, byTable map[int][]uuid.UUID, orders map[int]string,
	userID *uuid.UUID) ([]uuid.UUID, error) {
	var currency string
	if err := tx.QueryRow(ctx,
		`SELECT currency::text FROM financial_accounts WHERE id = $1`, rec.FinancialAccountID).Scan(&currency); err != nil {
		return nil, fmt.Errorf("leitura da conta de destino falhou: %w", err)
	}
	tables := make([]int, 0, len(byTable))
	for index := range byTable {
		tables = append(tables, index)
	}
	sort.Ints(tables)
	var out []uuid.UUID
	for _, index := range tables {
		movements := byTable[index]
		var start, end, closing *string
		if !isTabular(rec.DetectedFormat) && index < len(rec.meta.Statements) {
			info := rec.meta.Statements[index]
			start, end, closing = info.PeriodStart, info.PeriodEnd, declaredBalance(info.LedgerBalance)
			if start != nil && end != nil && *start > *end {
				start, end = nil, nil
			}
		}
		statementID := uuid.New()
		if _, err := tx.Exec(ctx,
			`INSERT INTO bank_statements (id, client_id, company_id, financial_account_id, period_start, period_end,
				opening_balance, closing_balance, currency, source_kind, ingestion_id, checksum, movement_count, created_by,
				entry_order)
			 VALUES ($1, $2, $3, $4, $5::date, $6::date, NULL, $7::numeric, $8, 'file', $9, $10, $11, $12, $13)`,
			statementID, rec.ClientID, rec.CompanyID, rec.FinancialAccountID, start, end, closing, currency,
			rec.ID, rec.ChecksumSHA256, len(movements), userID, nullableOrder(orders[index])); err != nil {
			return nil, fmt.Errorf("gravação do extrato falhou: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`UPDATE financial_movements SET bank_statement_id = $1 WHERE id = ANY($2)`, statementID, movements); err != nil {
			return nil, fmt.Errorf("ligação das movimentações ao extrato falhou: %w", err)
		}
		out = append(out, statementID)
	}
	return out, nil
}

func (s *Service) settleEmptyEntityCommit(ctx context.Context, tx pgx.Tx, audit ops.Entry, rec *record,
	counts, conflicts map[string]int, lostTotal int, request string) (*CommitResult, error) {
	reason := "Nenhum cadastro novo: todas as linhas válidas já existem na base. Nada foi gravado."
	if _, err := tx.Exec(ctx,
		`UPDATE ingestions SET status = 'rejected', failure_reason = $2, promoted_count = 0,
			valid_count = valid_count - $3, warning_count = warning_count - $4,
			duplicate_count = duplicate_count + $5
		 WHERE id = $1`, rec.ID, reason, conflicts[RowValid], conflicts[RowWarning], lostTotal); err != nil {
		return nil, err
	}
	final, err := getRecord(ctx, tx, rec.ID, false)
	if err != nil {
		return nil, err
	}
	result := &CommitResult{
		Ingestion:         final.Ingestion,
		Promoted:          0,
		SkippedDuplicates: counts[RowDuplicate] + lostTotal,
		SkippedInvalid:    counts[RowInvalid],
	}
	if err := mergeMeta(ctx, tx, rec.ID, map[string]any{"commit": commitMemo{Request: request, Result: *result}}); err != nil {
		return nil, err
	}
	entry := audit
	entry.ClientID = &rec.ClientID
	entry.Action = "ingestion.rejected"
	entry.EntityType = "ingestion"
	entry.EntityID = rec.ID.String()
	entry.Before = map[string]any{"status": StatusStaged}
	entry.After = map[string]any{"status": StatusRejected, "failure_reason": reason, "promoted": 0,
		"skipped_duplicates": result.SkippedDuplicates, "target": string(rec.Target)}
	if err := ops.LogTx(ctx, tx, entry); err != nil {
		return nil, err
	}
	return result, nil
}
