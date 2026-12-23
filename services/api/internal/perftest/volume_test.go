package perftest

import (
	"context"
	"crypto/md5"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// volume é a massa criada para um cliente de fixture. Os identificadores são determinísticos
// (md5 do rótulo + ordinal) para que as tabelas se referenciem sem consultas intermediárias.
type volume struct {
	Fixture dbtest.Fixture
	Tag     string
	N       int

	ImportedIngestionID uuid.UUID
	StagedIngestionID   uuid.UUID
	RunID               uuid.UUID
	AuditID             uuid.UUID
	SampleTransactionID uuid.UUID
	Queues              []string
}

// bigTables são as tabelas vacuumizadas/analisadas antes de medir e depois de limpar.
var bigTables = []string{"transactions", "financial_movements", "raw_records", "payment_fees", "staging_records",
	"activity_logs", "tasks", "reconciliation_items", "reconciliation_item_members", "audit_findings",
	"leakage_findings", "ingestions"}

// dimensionTables são as tabelas pequenas que entram nas junções. Só ANALYZE: sem estatística
// atual delas (as fixtures de teste criam e removem linhas o tempo todo) o planejador estima uma
// fração do resultado real e troca a leitura ordenada pelo índice por ordenação de tudo.
var dimensionTables = []string{"clients", "companies", "financial_accounts", "users", "audits", "reconciliation_runs",
	"reconciliation_candidates", "documents", "disputes", "dispute_findings"}

func deterministicID(tag, kind string, i int) uuid.UUID {
	// Mesmo cálculo do SQL: md5(tag || ':' || kind || ':' || i)::uuid.
	return uuid.UUID(md5.Sum([]byte(fmt.Sprintf("%s:%s:%d", tag, kind, i))))
}

// newVolume cria a massa do cliente principal (todas as tabelas quentes) e a de um cliente de
// ruído (só razão), para que a seletividade por cliente exista de fato. A limpeza é registrada
// antes da criação e confere, por consulta administrativa, que nada ficou.
func newVolume(t *testing.T, admin *pgxpool.Pool, n int) *volume {
	t.Helper()
	var clients []uuid.UUID
	var users []uuid.UUID
	tag := "perf" + uuid.NewString()[:8]

	// Registrada primeiro: roda por último, depois da limpeza das fixtures.
	t.Cleanup(func() { verifyClean(t, admin, tag, clients, users) })

	main := dbtest.NewFixture(t, admin)
	noise := dbtest.NewFixture(t, admin)
	clients = append(clients, main.ClientID, noise.ClientID)
	users = append(users, main.UserID, noise.UserID)
	// Registrada depois das fixtures: roda antes da limpeza delas, com prazo compatível com o volume.
	t.Cleanup(func() { purgeVolume(t, admin, clients) })

	v := &volume{Fixture: main, Tag: tag, N: n}
	started := time.Now()
	insertLedger(t, admin, main, tag, n)
	insertOperational(t, admin, v)
	insertLedger(t, admin, noise, tag+"n", n/4)
	t.Logf("volume criado em %s: %d transações e %d movimentações no cliente principal, %d transações no cliente de ruído",
		time.Since(started).Round(time.Millisecond), n, n, n/4)

	v.ImportedIngestionID = deterministicID(tag, "ing", 1)
	v.StagedIngestionID = deterministicID(tag, "ing", 2)
	v.RunID = deterministicID(tag, "run", 0)
	v.AuditID = deterministicID(tag, "aud", 1)
	v.SampleTransactionID = deterministicID(tag, "tx", 1)
	for q := 0; q < 7; q++ {
		v.Queues = append(v.Queues, fmt.Sprintf("%s-%d", tag, q))
	}
	vacuumAnalyze(t, admin)
	return v
}

func execAdmin(t *testing.T, admin *pgxpool.Pool, what, sql string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	err := pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
		// Carga em lote: os gatilhos de guarda e as FKs são dispensados porque a massa já nasce coerente.
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
	if err != nil {
		t.Fatalf("carga de %s falhou: %v", what, err)
	}
}

// insertLedger cria a ingestão importada, os registros brutos, as transações, as movimentações e
// as taxas. Metade dos lançamentos tem data sem hora (meia-noite), como em extrato sem horário:
// é o caso em que a ordenação depende de source_sequence.
func insertLedger(t *testing.T, admin *pgxpool.Pool, f dbtest.Fixture, tag string, n int) {
	t.Helper()
	execAdmin(t, admin, "ingestão importada", `
		INSERT INTO ingestions (id, client_id, company_id, financial_account_id, target, uploaded_by, file_name, file_size,
			storage_key, checksum_sha256, detected_format, status, row_count, promoted_count, imported_at, imported_by)
		VALUES (md5($5 || ':ing:1')::uuid, $1, $2, $3, 'transactions', $4, 'desempenho.csv', 1,
			'perf/' || $5 || '/1', encode(sha256(($5 || ':1')::bytea), 'hex'), 'csv', 'imported', $6, $6, now(), $4)`,
		f.ClientID, f.CompanyID, f.AccountID, f.UserID, tag, n)

	execAdmin(t, admin, "registros brutos", `
		INSERT INTO raw_records (id, client_id, source_kind, ingestion_id, provider_key, record_type, external_id,
			payload, payload_hash, created_by)
		SELECT md5($3 || ':raw:' || i)::uuid, $1, 'file', md5($3 || ':ing:1')::uuid, 'perf', 'row', i::text,
			jsonb_build_object('linha', i, 'origem', 'desempenho'), encode(sha256(($3 || ':' || i)::bytea), 'hex'), $2
		FROM generate_series(1, $4::int * 2) AS i`,
		f.ClientID, f.UserID, tag, n)

	execAdmin(t, admin, "transações", `
		INSERT INTO transactions (id, client_id, company_id, financial_account_id, source_kind, source_system,
			source_record_id, raw_record_id, ingestion_id, direction, kind, gross_amount, net_amount, fee_amount,
			currency, occurred_at, competence_date, counterparty_name, description, status, reconciliation_status,
			idempotency_key, source_sequence, created_by)
		SELECT md5($5 || ':tx:' || i)::uuid, $1, $2, CASE WHEN i % 10 = 0 THEN NULL ELSE $3::uuid END, 'file', $5,
			i::text, md5($5 || ':raw:' || i)::uuid, md5($5 || ':ing:1')::uuid,
			CASE WHEN i % 4 = 0 THEN 'outflow' ELSE 'inflow' END,
			(ARRAY['sale','sale','sale','charge','payment','refund','fee','transfer'])[1 + i % 8],
			v.gross,
			CASE WHEN i % 3 = 0 THEN NULL ELSE round(v.gross * 0.97, 6) END,
			CASE WHEN i % 3 = 0 THEN NULL ELSE round(v.gross * 0.03, 6) END,
			CASE WHEN i % 20 = 0 THEN 'USD' ELSE 'BRL' END,
			v.ts, (v.ts AT TIME ZONE 'America/Sao_Paulo')::date, 'Contraparte ' || (i % 500),
			'Lançamento de desempenho ' || i,
			(ARRAY['settled','settled','pending','settled','refunded'])[1 + i % 5],
			(ARRAY['unreconciled','auto_reconciled','auto_reconciled','auto_reconciled','divergent','awaiting_review',
				'auto_reconciled','reconciled_with_remarks','unmatched','auto_reconciled'])[1 + i % 10],
			'perf:' || $5 || ':tx:' || i, i, $4
		FROM generate_series(1, $6::int) AS i,
			LATERAL (SELECT ((i::bigint * 7919) % 1000000)::numeric / 100 + 1 AS gross,
				date_trunc('day', now()) - make_interval(days => 1 + i % 730)
					+ CASE WHEN i % 2 = 0 THEN make_interval(secs => i % 86400) ELSE interval '0' END AS ts) AS v`,
		f.ClientID, f.CompanyID, f.AccountID, f.UserID, tag, n)

	execAdmin(t, admin, "movimentações", `
		INSERT INTO financial_movements (id, client_id, company_id, financial_account_id, transaction_id, source_kind,
			source_system, source_record_id, ingestion_id, direction, movement_type, amount, currency, occurred_at,
			description, counterparty_name, raw_record_id, idempotency_key, source_sequence)
		SELECT md5($4 || ':mv:' || i)::uuid, $1, $2, $3,
			CASE WHEN i % 3 = 0 THEN NULL ELSE md5($4 || ':tx:' || i)::uuid END, 'file', $4, i::text,
			md5($4 || ':ing:1')::uuid, CASE WHEN i % 4 = 0 THEN 'outflow' ELSE 'inflow' END, 'pix',
			((i::bigint * 7919) % 1000000)::numeric / 100 + 1, CASE WHEN i % 20 = 0 THEN 'USD' ELSE 'BRL' END,
			date_trunc('day', now()) - make_interval(days => 1 + i % 730)
				+ CASE WHEN i % 2 = 0 THEN make_interval(secs => i % 86400) ELSE interval '0' END,
			'Movimentação de desempenho ' || i, 'Contraparte ' || (i % 500),
			md5($4 || ':raw:' || ($5::int + i))::uuid, 'perf:' || $4 || ':mv:' || i, i
		FROM generate_series(1, $5::int) AS i`,
		f.ClientID, f.CompanyID, f.AccountID, tag, n)

	execAdmin(t, admin, "taxas", `
		INSERT INTO payment_fees (client_id, transaction_id, fee_type, charged_amount, currency, provider_key, raw_record_id)
		SELECT $1, md5($2 || ':tx:' || i)::uuid, 'mdr', round((((i::bigint * 7919) % 1000000)::numeric / 100 + 1) * 0.03, 6),
			CASE WHEN i % 20 = 0 THEN 'USD' ELSE 'BRL' END, 'perf', md5($2 || ':raw:' || i)::uuid
		FROM generate_series(1, $3::int) AS i WHERE i % 5 = 1`,
		f.ClientID, tag, n)
}

// insertOperational cria staging, trilha, tarefas, conciliação, achados de auditoria e de vazamento.
func insertOperational(t *testing.T, admin *pgxpool.Pool, v *volume) {
	t.Helper()
	f, tag, n := v.Fixture, v.Tag, v.N

	execAdmin(t, admin, "ingestão em staging", `
		INSERT INTO ingestions (id, client_id, company_id, financial_account_id, target, uploaded_by, file_name, file_size,
			storage_key, checksum_sha256, detected_format, status, row_count)
		VALUES (md5($5 || ':ing:2')::uuid, $1, $2, $3, 'transactions', $4, 'staging.csv', 1,
			'perf/' || $5 || '/2', encode(sha256(($5 || ':2')::bytea), 'hex'), 'csv', 'staged', $6::int / 2)`,
		f.ClientID, f.CompanyID, f.AccountID, f.UserID, tag, n)

	execAdmin(t, admin, "staging", `
		INSERT INTO staging_records (client_id, ingestion_id, row_number, table_index, raw_payload, normalized,
			validation_status, source_record_id, idempotency_key)
		SELECT $1, md5($2 || ':ing:2')::uuid, i, 0, jsonb_build_object('cells', jsonb_build_array(i::text, 'PIX', '10,00')),
			jsonb_build_object('amount', '10.000000', 'description', 'Linha ' || i),
			(ARRAY['valid','valid','valid','valid','valid','valid','valid','warning','invalid','duplicate'])[1 + i % 10],
			'stg-' || i, 'perf:' || $2 || ':stg:' || i
		FROM generate_series(1, $3::int / 2) AS i`,
		f.ClientID, tag, n)

	execAdmin(t, admin, "trilha de atividade", `
		INSERT INTO activity_logs (client_id, actor_user_id, actor_type, action, entity_type, entity_id, after,
			request_id, occurred_at)
		SELECT $1, $2, 'user',
			(ARRAY['transaction.updated','ingestion.committed','reconciliation.item_reviewed','audit.finding_classified'])[1 + i % 4],
			'transaction', md5($3 || ':tx:' || (1 + i % ($4::int / 4)))::uuid::text,
			jsonb_build_object('ordem', i), 'perf-' || i, now() - make_interval(secs => i * 30)
		FROM generate_series(1, $4::int) AS i`,
		f.ClientID, f.UserID, tag, n)

	// Filas com nome próprio: nenhum worker ou teste de outro pacote captura estas tarefas.
	execAdmin(t, admin, "tarefas", `
		INSERT INTO tasks (client_id, queue, task_type, payload, status, attempts, max_attempts, last_error, scheduled_for,
			started_at, finished_at, idempotency_key, created_at)
		SELECT $1, $2 || '-' || (i % 7), 'perf.noop', jsonb_build_object('ordem', i),
			s.status, CASE WHEN s.status = 'queued' THEN 0 WHEN s.status = 'dead_letter' THEN 5 ELSE 1 END, 5,
			CASE WHEN s.status IN ('failed', 'dead_letter') THEN 'falha simulada da massa de desempenho' END,
			now() - make_interval(mins => i), CASE WHEN s.status <> 'queued' THEN now() - make_interval(mins => i) END,
			CASE WHEN s.status <> 'queued' THEN now() - make_interval(mins => i) END,
			'perf:' || $2 || ':' || i, now() - make_interval(mins => i)
		FROM generate_series(1, $3::int / 2) AS i,
			LATERAL (SELECT CASE WHEN i % 500 = 1 THEN 'queued' WHEN i % 1000 = 2 THEN 'dead_letter'
				WHEN i % 500 = 3 THEN 'failed' ELSE 'succeeded' END AS status) AS s`,
		f.ClientID, tag, n)

	execAdmin(t, admin, "execuções de conciliação", `
		INSERT INTO reconciliation_runs (id, client_id, company_id, period_start, period_end, engine_version,
			ruleset_version, ruleset, input_hash, result_hash, status, item_count, requested_by, requested_at, finished_at)
		SELECT md5($4 || ':run:' || k)::uuid, $1, $2, current_date - 730, current_date, 'perf', 'perf', '{}'::jsonb,
			repeat('a', 64), repeat('b', 64), 'completed', $5::int / 10, $3,
			date_trunc('second', now()) - make_interval(days => k), date_trunc('second', now()) - make_interval(days => k)
		FROM generate_series(0, 4) AS k`,
		f.ClientID, f.CompanyID, f.UserID, tag, n)

	// Os resultados de uma execução nascem na mesma transação: compartilham created_at, e a ordem
	// dentro dela é a do motor (seq). É assim que a fila de revisão pagina.
	execAdmin(t, admin, "resultados de conciliação", `
		INSERT INTO reconciliation_items (id, client_id, run_id, seq, origin, status, match_type, cardinality, reason_code,
			confidence, currency, transaction_amount, movement_amount, justification, review_state, created_at)
		SELECT md5($2 || ':ri:' || i)::uuid, $1, md5($2 || ':run:' || (i % 5))::uuid, i, 'engine', s.status,
			CASE s.status WHEN 'unmatched' THEN 'none' WHEN 'auto_reconciled' THEN 'exact' ELSE 'approximate' END,
			CASE s.status WHEN 'unmatched' THEN 'none' ELSE '1:1' END, 'perf',
			CASE s.status WHEN 'unmatched' THEN NULL WHEN 'auto_reconciled' THEN 1 ELSE 0.7 END,
			'BRL', 10, 10, 'Massa de desempenho',
			CASE s.status WHEN 'awaiting_review' THEN 'pending' ELSE 'none' END,
			date_trunc('second', now()) - make_interval(days => i % 5)
		FROM generate_series(1, $3::int / 2) AS i,
			LATERAL (SELECT CASE i % 10 WHEN 5 THEN 'awaiting_review' WHEN 4 THEN 'divergent' WHEN 8 THEN 'unmatched'
				ELSE 'auto_reconciled' END AS status) AS s`,
		f.ClientID, tag, n)

	execAdmin(t, admin, "membros de conciliação", `
		INSERT INTO reconciliation_item_members (client_id, item_id, side, transaction_id, movement_id, position, amount)
		SELECT $1, md5($2 || ':ri:' || i)::uuid, m.side,
			CASE m.side WHEN 'transaction' THEN md5($2 || ':tx:' || i)::uuid END,
			CASE m.side WHEN 'movement' THEN md5($2 || ':mv:' || i)::uuid END, 0, 10
		FROM generate_series(1, $3::int / 2) AS i, (VALUES ('transaction'), ('movement')) AS m(side)
		WHERE i % 10 <> 8`,
		f.ClientID, tag, n)

	execAdmin(t, admin, "auditoria", `
		INSERT INTO audits (id, client_id, company_id, title, category, period_start, period_end, status, engine_version,
			ruleset_version, ruleset, input_hash, result_hash, finished_at, closed_by, closed_at, created_by)
		VALUES (md5($4 || ':aud:1')::uuid, $1, $2, 'Auditoria de desempenho', 'all', current_date - 730, current_date,
			'closed', 'perf', 'perf', '{}'::jsonb, repeat('a', 64), repeat('b', 64), now(), $3, now(), $3)`,
		f.ClientID, f.CompanyID, f.UserID, tag)

	execAdmin(t, admin, "achados de auditoria", `
		INSERT INTO audit_findings (id, client_id, audit_id, company_id, fact_kind, fact_key, transaction_id,
			raw_record_id, financial_account_id, fee_type, provider_key, occurred_on, base_amount, charged_value,
			expected_value, difference_value, financial_impact, currency, origin, rule_key, rule_version, data_source,
			confidence, rationale, limitations, requires_validation, expected_source, engine_classification,
			classification, status, result_hash, created_at)
		SELECT md5($4 || ':af:' || i)::uuid, $1, md5($4 || ':aud:1')::uuid, $2, 'fee_transaction', 'perf:' || i,
			md5($4 || ':tx:' || i)::uuid, md5($4 || ':raw:' || i)::uuid, $3, 'mdr', 'perf',
			current_date - (1 + i % 730), 100, 3,
			CASE WHEN i % 3 = 0 THEN NULL ELSE 2 END, CASE WHEN i % 3 = 0 THEN NULL ELSE 1 END,
			CASE WHEN i % 3 = 0 THEN NULL ELSE 1 END, 'BRL', 'transaction', 'perf', '1', 'perf', 0.9,
			'Massa de desempenho', 'Massa de desempenho', true,
			CASE WHEN i % 3 = 0 THEN 'none' ELSE 'fee_table' END,
			CASE WHEN i % 3 = 0 THEN 'no_documentary_basis_found' ELSE 'divergence_identified' END,
			CASE WHEN i % 3 = 0 THEN 'no_documentary_basis_found' ELSE 'divergence_identified' END,
			'pending_review', repeat('c', 64), now() - make_interval(secs => i)
		FROM generate_series(1, $5::int / 4) AS i`,
		f.ClientID, f.CompanyID, f.AccountID, tag, n)

	execAdmin(t, admin, "achados de vazamento", `
		INSERT INTO leakage_findings (id, client_id, company_id, detector_key, detector_version, fact_key,
			transaction_ids, occurred_on, stage, amount, currency, confidence, rationale, is_recurring, detected_at)
		SELECT md5($3 || ':lf:' || i)::uuid, $1, $2,
			(ARRAY['sale_without_receipt','partial_receipt','excess_fee','duplicate_charge','recurring_tariff'])[1 + i % 5],
			'1', 'perf:' || i, ARRAY[md5($3 || ':tx:' || i)::uuid], current_date - (1 + i % 730),
			CASE WHEN i % 4 = 0 THEN 'validated' ELSE 'identified' END, 10, 'BRL', 0.8, 'Massa de desempenho',
			i % 5 = 4, now() - make_interval(secs => i)
		FROM generate_series(1, $4::int / 4) AS i`,
		f.ClientID, f.CompanyID, tag, n)
}

// vacuumAnalyze faz a manutenção das tabelas quentes. O banco local acumula tuplas mortas entre
// rodadas de teste, o que distorce plano e contagem de buffers; VACUUM não altera dado algum.
func vacuumAnalyze(t *testing.T, admin *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	for _, table := range bigTables {
		if _, err := admin.Exec(ctx, `VACUUM (ANALYZE) `+pgx.Identifier{table}.Sanitize()); err != nil {
			t.Logf("VACUUM (ANALYZE) em %s não concluído: %v", table, err)
		}
	}
	for _, table := range dimensionTables {
		if _, err := admin.Exec(ctx, `ANALYZE `+pgx.Identifier{table}.Sanitize()); err != nil {
			t.Logf("ANALYZE em %s não concluído: %v", table, err)
		}
	}
}

func clientTables(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx,
		`SELECT c.table_name FROM information_schema.columns c
		 JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		 WHERE c.table_schema = 'public' AND c.column_name = 'client_id' AND c.table_name <> 'clients'
		   AND t.table_type = 'BASE TABLE' ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// purgeVolume remove o volume com prazo compatível com o tamanho (o Purge comum tem 30 s).
func purgeVolume(t *testing.T, admin *pgxpool.Pool, clients []uuid.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	err := pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		tables, err := clientTables(ctx, tx)
		if err != nil {
			return err
		}
		for _, table := range tables {
			if _, err := tx.Exec(ctx,
				`DELETE FROM `+pgx.Identifier{table}.Sanitize()+` WHERE client_id = ANY($1)`, clients); err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Errorf("limpeza do volume de desempenho falhou: %v", err)
	}
}

// verifyClean comprova, pela conexão administrativa, que nada do volume ficou no banco.
func verifyClean(t *testing.T, admin *pgxpool.Pool, tag string, clients, users []uuid.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	err := pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
		tables, err := clientTables(ctx, tx)
		if err != nil {
			return err
		}
		for _, table := range tables {
			var left int64
			if err := tx.QueryRow(ctx,
				`SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()+` WHERE client_id = ANY($1)`, clients).Scan(&left); err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
			if left > 0 {
				t.Errorf("resíduo do volume de desempenho: %d linha(s) em %s", left, table)
			}
		}
		var left int64
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM clients WHERE id = ANY($1))
			+ (SELECT count(*) FROM users WHERE id = ANY($2))
			+ (SELECT count(*) FROM tasks WHERE starts_with(queue, $3))`, clients, users, tag).Scan(&left); err != nil {
			return err
		}
		if left > 0 {
			t.Errorf("resíduo do volume de desempenho: %d cliente(s), usuário(s) ou tarefa(s)", left)
		}
		return nil
	})
	if err != nil {
		t.Errorf("verificação de limpeza falhou: %v", err)
	}
	// Devolve as estatísticas ao estado real, sem as linhas removidas.
	vacuumAnalyze(t, admin)
}
