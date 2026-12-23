package perftest

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/ledger"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// hotQuery é uma consulta quente com os parâmetros e o escopo com que o código a emite.
type hotQuery struct {
	Name  string
	About string
	Scope db.Scope
	SQL   string
	Args  []any

	// Limites da regressão; zero ou vazio = não verificado.
	MaxMillis float64
	NoSeqScan []string // tabelas que não podem ser lidas por varredura sequencial
	NoSort    bool     // a ordem tem de vir do índice (nem Sort nem Incremental Sort)
	// MaxBuffers limita os blocos tocados: é o que denuncia a página que voltou a custar
	// proporcionalmente à profundidade ou ao tamanho da tabela.
	MaxBuffers int64
}

type keyset struct {
	Value string
	Seq   int64
	ID    uuid.UUID
}

func mustFilter(t *testing.T, values url.Values) txfilter.Filter {
	t.Helper()
	filter, errs := txfilter.FromQuery(values)
	if len(errs) > 0 {
		t.Fatalf("filtro de teste inválido: %+v", errs)
	}
	return filter
}

// transactionList reproduz ledger.Repository.ListTransactions com as mesmas peças exportadas
// (colunas, FROM e txfilter.Where); só a montagem do cursor e do ORDER BY é repetida aqui.
func transactionList(filter txfilter.Filter, column, cast string, cur *keyset, limit int) (string, []any) {
	where, args := filter.Where("t", 1)
	if cur != nil {
		args = append(args, cur.Value, cur.Seq, cur.ID)
		where += fmt.Sprintf(" AND %s <= $%d::%s AND (%s, COALESCE(t.source_sequence, 0), t.id) < ($%d::%s, $%d::bigint, $%d::uuid)",
			column, len(args)-2, cast, column, len(args)-2, cast, len(args)-1, len(args))
	}
	args = append(args, limit+1)
	return `SELECT ` + ledger.TransactionColumns + ` FROM ` + ledger.TransactionFrom + ` WHERE ` + where +
		fmt.Sprintf(` ORDER BY %s DESC, COALESCE(t.source_sequence, 0) DESC, t.id DESC LIMIT $%d`, column, len(args)), args
}

const movementColumns = `m.id, m.client_id, m.company_id, m.bank_statement_id, m.financial_account_id, m.transaction_id,
	m.source_kind, m.source_system, m.source_record_id, m.ingestion_id, m.integration_sync_id, m.direction,
	m.movement_type, m.amount::text, m.currency::text, m.balance_after::text, m.occurred_at, m.description,
	m.document_number, m.counterparty_name, m.counterparty_tax_id, m.metadata::text, m.raw_record_id,
	m.created_at, m.updated_at, co.legal_name, fa.display_name, m.source_sequence`

const movementFrom = `financial_movements m
	JOIN companies co ON co.id = m.company_id
	LEFT JOIN financial_accounts fa ON fa.id = m.financial_account_id`

const movementOrder = ` ORDER BY m.occurred_at DESC, COALESCE(m.source_sequence, 0) DESC, m.id DESC LIMIT `

const itemFrom = `reconciliation_items i
	JOIN clients c ON c.id = i.client_id
	LEFT JOIN users ru ON ru.id = i.reviewed_by
	LEFT JOIN users eu ON eu.id = i.ended_by
	LEFT JOIN users cu ON cu.id = i.created_by`

const itemColumns = `i.id, i.client_id, c.legal_name, i.run_id, i.seq, i.status, i.review_state, i.active, i.created_at,
	ru.full_name, eu.full_name, cu.full_name,
	(SELECT count(*) FROM reconciliation_candidates k WHERE k.item_id = i.id)`

const auditFindingFrom = `audit_findings f
	JOIN audits a ON a.id = f.audit_id
	JOIN clients c ON c.id = f.client_id
	JOIN companies co ON co.id = f.company_id
	LEFT JOIN financial_accounts fa ON fa.id = f.financial_account_id
	LEFT JOIN documents d ON d.id = f.reference_document_id
	LEFT JOIN users rv ON rv.id = f.reviewed_by
	LEFT JOIN users ap ON ap.id = f.approved_by
	LEFT JOIN dispute_findings df ON df.audit_finding_id = f.id AND df.active
	LEFT JOIN disputes dp ON dp.id = df.dispute_id`

const leakageFindingFrom = `leakage_findings f JOIN clients c ON c.id = f.client_id JOIN companies co ON co.id = f.company_id
	LEFT JOIN users su ON su.id = f.stage_changed_by`

const logFrom = ` FROM activity_logs l
	LEFT JOIN users u ON u.id = l.actor_user_id
	LEFT JOIN clients c ON c.id = l.client_id`

const logColumns = `l.id, l.client_id, c.legal_name, l.actor_user_id, u.full_name, l.actor_type, l.action,
	l.entity_type, l.entity_id, host(l.ip), l.user_agent, l.request_id, l.occurred_at,
	(l.before IS NOT NULL OR l.after IS NOT NULL)`

const taskFrom = ` FROM tasks t
	LEFT JOIN clients c ON c.id = t.client_id
	LEFT JOIN users u ON u.id = t.assigned_to_user_id`

const taskColumns = `t.id, t.client_id, c.legal_name, t.queue, t.task_type, t.status, t.attempts, t.max_attempts,
	t.last_error, t.scheduled_for, t.started_at, t.finished_at, t.assigned_to_user_id, u.full_name,
	t.due_date, t.priority, t.created_at, t.updated_at, t.payload::text`

// claimSQL é a captura de tarefa de jobs.Runner (um UPDATE: a medição roda em transação desfeita).
const claimSQL = `
	WITH candidata AS (
		SELECT id FROM tasks
		 WHERE queue = ANY($1)
		   AND assigned_to_user_id IS NULL
		   AND scheduled_for <= now()
		   AND (status = 'queued' OR (status = 'running' AND attempts < max_attempts))
		 ORDER BY priority, scheduled_for, created_at
		 LIMIT 1
		   FOR UPDATE SKIP LOCKED
	)
	UPDATE tasks t
	   SET status = 'running', started_at = now(), finished_at = NULL,
	       attempts = t.attempts + 1, lock_token = gen_random_uuid()::text,
	       scheduled_for = now() + $2 * interval '1 second'
	  FROM candidata
	 WHERE t.id = candidata.id
	RETURNING t.id, t.queue, t.task_type, t.client_id, t.payload, t.attempts, t.max_attempts, t.lock_token`

// hotQueries monta o catálogo para o volume criado. Três situações de escopo importam, porque a
// política de RLS é uma função (app_client_scope_allows) que o planejador não transforma em
// condição indexável: operador de carteira restrita sem filtro, operador irrestrito com filtro
// de cliente (o caso comum da equipe da LF) e operador irrestrito sem filtro algum.
func hotQueries(t *testing.T, v *volume) []hotQuery {
	t.Helper()
	restricted := v.Fixture.Scope()
	all := v.Fixture.Unrestricted()
	client := v.Fixture.ClientID
	clientValues := func(extra ...string) url.Values {
		values := url.Values{"client_id": {client.String()}}
		for i := 0; i+1 < len(extra); i += 2 {
			values.Set(extra[i], extra[i+1])
		}
		return values
	}
	day := func(daysAgo int) string { return time.Now().AddDate(0, 0, -daysAgo).Format(time.DateOnly) }
	midnight := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -365).Format(time.RFC3339Nano)
	maxID := uuid.MustParse("ffffffff-ffff-ffff-ffff-ffffffffffff")
	deep := &keyset{Value: midnight, Seq: int64(v.N / 2), ID: maxID}
	const page = 50

	var out []hotQuery
	add := func(q hotQuery) { out = append(out, q) }
	ledgerTables := []string{"transactions"}
	movementTables := []string{"financial_movements"}

	// ---- Razão: transações --------------------------------------------------------------
	sql, args := transactionList(mustFilter(t, clientValues()), "t.occurred_at", "timestamptz", nil, page)
	add(hotQuery{Name: "tx_lista_cliente", About: "Transações, 1ª página, escopo irrestrito + client_id",
		Scope: all, SQL: sql, Args: args, MaxMillis: 500, MaxBuffers: 3000, NoSeqScan: ledgerTables})

	sql, args = transactionList(mustFilter(t, clientValues()), "t.occurred_at", "timestamptz", deep, page)
	add(hotQuery{Name: "tx_lista_cliente_cursor", About: "Transações, página profunda por cursor, irrestrito + client_id",
		Scope: all, SQL: sql, Args: args, MaxMillis: 500, MaxBuffers: 3000, NoSeqScan: ledgerTables})

	sql, args = transactionList(mustFilter(t, url.Values{}), "t.occurred_at", "timestamptz", nil, page)
	add(hotQuery{Name: "tx_lista_restrito", About: "Transações, 1ª página, carteira restrita sem filtro (só RLS)",
		Scope: restricted, SQL: sql, Args: args, MaxMillis: 500, MaxBuffers: 3000, NoSeqScan: ledgerTables, NoSort: true})

	sql, args = transactionList(mustFilter(t, url.Values{}), "t.occurred_at", "timestamptz", deep, page)
	add(hotQuery{Name: "tx_lista_restrito_cursor", About: "Transações, página profunda por cursor, carteira restrita sem filtro",
		Scope: restricted, SQL: sql, Args: args, MaxMillis: 500, MaxBuffers: 3000, NoSeqScan: ledgerTables, NoSort: true})

	sql, args = transactionList(mustFilter(t, url.Values{}), "t.occurred_at", "timestamptz", nil, page)
	add(hotQuery{Name: "tx_lista_global", About: "Transações, 1ª página, irrestrito sem filtro (todos os clientes)",
		Scope: all, SQL: sql, Args: args, MaxMillis: 500, MaxBuffers: 3000, NoSeqScan: ledgerTables, NoSort: true})

	sql, args = transactionList(mustFilter(t, clientValues("date_from", day(60), "date_to", day(30),
		"direction", "inflow", "reconciliation_status", "divergent,awaiting_review")), "t.occurred_at", "timestamptz", nil, page)
	add(hotQuery{Name: "tx_lista_filtros", About: "Transações com período de 30 dias, sentido e situação de conciliação",
		Scope: all, SQL: sql, Args: args, MaxMillis: 500, NoSeqScan: ledgerTables})

	sql, args = transactionList(mustFilter(t, clientValues("financial_account_id", v.Fixture.AccountID.String())),
		"t.occurred_at", "timestamptz", nil, page)
	add(hotQuery{Name: "tx_lista_conta", About: "Transações de uma conta financeira, 1ª página",
		Scope: all, SQL: sql, Args: args, MaxMillis: 500, NoSeqScan: ledgerTables})

	sql, args = transactionList(mustFilter(t, clientValues("ingestion_id", v.ImportedIngestionID.String())),
		"t.occurred_at", "timestamptz", nil, page)
	add(hotQuery{Name: "tx_lista_ingestao", About: "Transações de uma importação (drilldown da ingestão), 1ª página",
		Scope: all, SQL: sql, Args: args, MaxMillis: 1000})

	sql, args = transactionList(mustFilter(t, clientValues("q", "desempenho 4242")), "t.occurred_at", "timestamptz", nil, page)
	add(hotQuery{Name: "tx_lista_busca", About: "Transações com busca textual (ILIKE em quatro colunas)",
		Scope: all, SQL: sql, Args: args, MaxMillis: 2000})

	sql, args = transactionList(mustFilter(t, clientValues()), "t.gross_amount", "numeric", nil, page)
	add(hotQuery{Name: "tx_lista_por_valor", About: "Transações ordenadas por valor bruto (sort=-gross_amount)",
		Scope: all, SQL: sql, Args: args, MaxMillis: 2000})

	summaryWhere, summaryArgs := mustFilter(t, clientValues()).Where("t", 1)
	add(hotQuery{Name: "tx_resumo_cliente", About: "Resumo do razão por moeda e sentido, cliente inteiro",
		Scope: all, Args: summaryArgs, MaxMillis: 3000,
		SQL: `SELECT t.currency::text, t.direction, count(*),
			sum(t.gross_amount)::numeric(40,6)::text,
			sum(t.net_amount)::numeric(40,6)::text, count(t.net_amount),
			sum(t.fee_amount)::numeric(40,6)::text, count(t.fee_amount),
			sum(t.tax_amount)::numeric(40,6)::text, count(t.tax_amount),
			sum(t.discount_amount)::numeric(40,6)::text, count(t.discount_amount)
		FROM transactions t WHERE ` + summaryWhere + `
		GROUP BY t.currency, t.direction ORDER BY t.currency, t.direction`})

	monthWhere, monthArgs := mustFilter(t, clientValues("date_from", day(60), "date_to", day(30))).Where("t", 1)
	add(hotQuery{Name: "tx_resumo_mes", About: "Resumo do razão em um período de 30 dias",
		Scope: all, Args: monthArgs, MaxMillis: 1000, NoSeqScan: ledgerTables,
		SQL: `SELECT t.currency::text, t.direction, count(*), sum(t.gross_amount)::numeric(40,6)::text,
			sum(t.net_amount)::numeric(40,6)::text, count(t.net_amount)
		FROM transactions t WHERE ` + monthWhere + `
		GROUP BY t.currency, t.direction ORDER BY t.currency, t.direction`})

	// ---- Dashboard (mesmo WHERE do txfilter; agregados no formato de loadOverview e timeSeries) ----
	add(hotQuery{Name: "dash_visao_geral_mes", About: "Dashboard: contagem e cobertura de transações do período",
		Scope: all, Args: monthArgs, MaxMillis: 1000, NoSeqScan: ledgerTables,
		SQL: `SELECT count(*), max(t.created_at),
			count(*) FILTER (WHERE t.direction = 'inflow' AND t.kind = ANY('{sale,charge}'::text[])),
			count(t.net_amount) FILTER (WHERE t.direction = 'inflow'),
			count(t.fee_amount) FILTER (WHERE t.direction = 'inflow')
		FROM transactions t WHERE ` + monthWhere})

	add(hotQuery{Name: "dash_serie_cliente", About: "Dashboard: série temporal mensal por moeda, cliente inteiro",
		Scope: all, Args: summaryArgs, MaxMillis: 3000,
		SQL: `SELECT t.currency::text,
			to_char(date_trunc('month', t.occurred_at AT TIME ZONE 'America/Sao_Paulo'), 'YYYY-MM-DD'),
			count(*) FILTER (WHERE t.direction = 'inflow'), count(t.gross_amount) FILTER (WHERE t.direction = 'inflow'),
			(sum(t.gross_amount) FILTER (WHERE t.direction = 'inflow'))::text
		FROM transactions t WHERE ` + summaryWhere + ` GROUP BY 1, 2 ORDER BY 1, 2`})

	// Contas ativas sem lançamento no período: o txfilter numera os parâmetros do período a partir de $2.
	idlePeriod := mustFilter(t, url.Values{"date_from": {day(60)}, "date_to": {day(30)}})
	idleWhere, idleArgs := idlePeriod.Where("t", 2)
	idleArgs = append([]any{client}, idleArgs...)
	idleArgs = append(idleArgs, *idlePeriod.DateFrom, *idlePeriod.DateTo)
	add(hotQuery{Name: "dash_contas_sem_dados", About: "Dashboard: contas ativas sem transação nem movimentação no período",
		Scope: all, Args: idleArgs, MaxMillis: 1000,
		SQL: `SELECT count(*), coalesce((array_agg(fa.display_name ORDER BY fa.display_name))[1:5], '{}')
		FROM financial_accounts fa
		WHERE fa.deleted_at IS NULL AND fa.status = 'active' AND fa.client_id = $1
		  AND NOT EXISTS (SELECT 1 FROM transactions t WHERE t.financial_account_id = fa.id AND ` + idleWhere + `)
		  AND NOT EXISTS (SELECT 1 FROM financial_movements m WHERE m.financial_account_id = fa.id
			AND m.occurred_at >= $4 AND m.occurred_at < $5)`})

	add(hotQuery{Name: "dash_indicadores_mes", About: "Dashboard: indicadores de transações por moeda no período",
		Scope: all, Args: monthArgs, MaxMillis: 1000, NoSeqScan: ledgerTables,
		SQL: `SELECT t.currency::text,
			count(*) FILTER (WHERE t.direction = 'inflow' AND t.status <> 'canceled'),
			count(t.gross_amount) FILTER (WHERE t.direction = 'inflow' AND t.status <> 'canceled'),
			(sum(t.gross_amount) FILTER (WHERE t.direction = 'inflow' AND t.status <> 'canceled'))::text,
			count(t.fee_amount) FILTER (WHERE t.status <> 'canceled'),
			(sum(t.fee_amount) FILTER (WHERE t.status <> 'canceled'))::text
		FROM transactions t WHERE ` + monthWhere + ` GROUP BY t.currency ORDER BY t.currency`})

	// Indicador de valores divergentes (Fase 6) com período: a data de cada resultado vem dos seus membros.
	const itemDate = `(SELECT (coalesce(min(t.occurred_at), min(m.occurred_at)) AT TIME ZONE 'America/Sao_Paulo')::date
	   FROM reconciliation_item_members mb
	   LEFT JOIN transactions t ON t.id = mb.transaction_id
	   LEFT JOIN financial_movements m ON m.id = mb.movement_id
	  WHERE mb.item_id = x.id)`
	add(hotQuery{Name: "dash_divergencias_mes", About: "Dashboard (Fase 6): valores divergentes no período, por moeda",
		Scope: all, Args: []any{client.String(), day(60), day(30)}, MaxMillis: 2000,
		NoSeqScan: []string{"reconciliation_item_members"},
		SQL: `SELECT x.currency::text, sum(abs(x.amount_difference))::text, count(*), count(x.amount_difference)
		FROM reconciliation_items x WHERE x.active AND x.status IN ('divergent', 'critical_inconsistency')
		  AND x.client_id = $1::uuid AND ` + itemDate + ` >= $2::date AND ` + itemDate + ` <= $3::date
		GROUP BY 1 ORDER BY 1`})

	add(hotQuery{Name: "dash_auditado", About: "Dashboard (Fase 7): valores auditados por moeda",
		Scope: all, Args: []any{client.String()}, MaxMillis: 1000,
		SQL: `SELECT x.currency::text, sum(x.charged_value)::text, count(*), count(x.charged_value)
		FROM audit_findings x JOIN audits au ON au.id = x.audit_id
		WHERE x.active AND au.status IN ('approved', 'closed') AND x.client_id = $1::uuid GROUP BY 1 ORDER BY 1`})

	add(hotQuery{Name: "dash_recuperavel", About: "Dashboard (Fase 7): vazamento validado por moeda",
		Scope: all, Args: []any{client.String()}, MaxMillis: 1000,
		SQL: `SELECT x.currency::text, sum(x.amount)::text, count(*), count(x.amount)
		FROM leakage_findings x WHERE x.active AND x.stage = 'validated' AND x.client_id = $1::uuid GROUP BY 1 ORDER BY 1`})

	// ---- Razão: movimentações ------------------------------------------------------------
	add(hotQuery{Name: "mov_lista_cliente", About: "Movimentações, 1ª página, irrestrito + client_id",
		Scope: all, Args: []any{client, page + 1}, MaxMillis: 500, MaxBuffers: 3000, NoSeqScan: movementTables,
		SQL: `SELECT ` + movementColumns + ` FROM ` + movementFrom + ` WHERE TRUE AND m.client_id = $1` + movementOrder + `$2`})

	add(hotQuery{Name: "mov_lista_cliente_cursor", About: "Movimentações, página profunda por cursor, irrestrito + client_id",
		Scope: all, Args: []any{client, deep.Value, deep.Seq, deep.ID, page + 1}, MaxMillis: 500, MaxBuffers: 3000,
		NoSeqScan: movementTables,
		SQL: `SELECT ` + movementColumns + ` FROM ` + movementFrom + ` WHERE TRUE AND m.client_id = $1
			AND m.occurred_at <= $2::timestamptz
			AND (m.occurred_at, COALESCE(m.source_sequence, 0), m.id) < ($2::timestamptz, $3::bigint, $4::uuid)` +
			movementOrder + `$5`})

	add(hotQuery{Name: "mov_lista_restrito", About: "Movimentações, 1ª página, carteira restrita sem filtro (só RLS)",
		Scope: restricted, Args: []any{page + 1}, MaxMillis: 500, MaxBuffers: 3000, NoSeqScan: movementTables, NoSort: true,
		SQL: `SELECT ` + movementColumns + ` FROM ` + movementFrom + ` WHERE TRUE` + movementOrder + `$1`})

	add(hotQuery{Name: "mov_lista_restrito_cursor", About: "Movimentações, página profunda por cursor, carteira restrita sem filtro",
		Scope: restricted, Args: []any{deep.Value, deep.Seq, deep.ID, page + 1}, MaxMillis: 500, MaxBuffers: 3000,
		NoSeqScan: movementTables, NoSort: true,
		SQL: `SELECT ` + movementColumns + ` FROM ` + movementFrom + ` WHERE TRUE
			AND m.occurred_at <= $1::timestamptz
			AND (m.occurred_at, COALESCE(m.source_sequence, 0), m.id) < ($1::timestamptz, $2::bigint, $3::uuid)` +
			movementOrder + `$4`})

	add(hotQuery{Name: "mov_lista_conta", About: "Movimentações de uma conta, 1ª página",
		Scope: all, Args: []any{client, v.Fixture.AccountID, page + 1}, MaxMillis: 500, NoSeqScan: movementTables,
		SQL: `SELECT ` + movementColumns + ` FROM ` + movementFrom +
			` WHERE TRUE AND m.client_id = $1 AND m.financial_account_id = $2` + movementOrder + `$3`})

	add(hotQuery{Name: "mov_resumo_cliente", About: "Resumo de movimentações por moeda e sentido, cliente inteiro",
		Scope: all, Args: []any{client}, MaxMillis: 3000,
		SQL: `SELECT m.currency::text, m.direction, count(*), sum(m.amount)::numeric(40,6)::text
		FROM financial_movements m WHERE TRUE AND m.client_id = $1
		GROUP BY m.currency, m.direction ORDER BY m.currency, m.direction`})

	// ---- Conciliação --------------------------------------------------------------------
	add(hotQuery{Name: "conc_fila_revisao", About: "Fila de revisão da conciliação (pendentes vigentes), 1ª página",
		Scope: all, Args: []any{client, "pending", true, page + 1}, MaxMillis: 500, NoSeqScan: []string{"reconciliation_items"},
		SQL: `SELECT ` + itemColumns + ` FROM ` + itemFrom +
			` WHERE i.client_id = $1 AND i.review_state = $2 AND i.active = $3
			ORDER BY i.created_at DESC, i.seq, i.id LIMIT $4`})

	add(hotQuery{Name: "conc_fila_revisao_restrito", About: "Fila de revisão, carteira restrita sem filtro de cliente",
		Scope: restricted, Args: []any{"pending", true, page + 1}, MaxMillis: 1000,
		SQL: `SELECT ` + itemColumns + ` FROM ` + itemFrom +
			` WHERE i.review_state = $1 AND i.active = $2
			ORDER BY i.created_at DESC, i.seq, i.id LIMIT $3`})

	add(hotQuery{Name: "conc_itens_execucao", About: "Resultados de uma execução de conciliação, 1ª página",
		Scope: all, Args: []any{client, v.RunID, page + 1}, MaxMillis: 500, NoSeqScan: []string{"reconciliation_items"},
		SQL: `SELECT ` + itemColumns + ` FROM ` + itemFrom +
			` WHERE i.client_id = $1 AND i.run_id = $2 ORDER BY i.created_at DESC, i.seq, i.id LIMIT $3`})

	items := make([]uuid.UUID, 0, page)
	for i := 1; len(items) < page; i++ {
		if i%10 != 8 {
			items = append(items, deterministicID(v.Tag, "ri", i))
		}
	}
	add(hotQuery{Name: "conc_membros_pagina", About: "Membros (transações) dos 50 resultados de uma página",
		Scope: all, Args: []any{items}, MaxMillis: 500, NoSeqScan: []string{"reconciliation_item_members"},
		SQL: `SELECT x.item_id, x.amount::text, t.id, t.occurred_at, t.gross_amount::text
		FROM reconciliation_item_members x JOIN transactions t ON t.id = x.transaction_id
		WHERE x.item_id = ANY($1) ORDER BY x.item_id, x.position, x.id`})

	// ---- Achados --------------------------------------------------------------------------
	add(hotQuery{Name: "aud_achados_cliente", About: "Achados de auditoria vigentes, 1ª página",
		Scope: all, Args: []any{client, page + 1}, MaxMillis: 500, MaxBuffers: 3000, NoSeqScan: []string{"audit_findings"}, NoSort: true,
		SQL: `SELECT f.id, f.client_id, c.legal_name, a.code, a.status, co.legal_name, fa.display_name, d.id, rv.full_name,
			ap.full_name, dp.id, f.charged_value::text, f.classification, f.status, f.created_at
		FROM ` + auditFindingFrom + ` WHERE f.client_id = $1 AND f.active
		ORDER BY f.created_at DESC, f.id DESC LIMIT $2`})

	add(hotQuery{Name: "aud_achados_pendentes", About: "Achados pendentes de revisão de uma auditoria",
		Scope: all, Args: []any{client, v.AuditID, []string{"pending_review"}, page + 1}, MaxMillis: 500,
		NoSeqScan: []string{"audit_findings"},
		SQL: `SELECT f.id, f.client_id, c.legal_name, a.code, a.status, co.legal_name, fa.display_name, d.id, rv.full_name,
			ap.full_name, dp.id, f.charged_value::text, f.classification, f.status, f.created_at
		FROM ` + auditFindingFrom + ` WHERE f.client_id = $1 AND f.audit_id = $2 AND f.status = ANY($3::text[]) AND f.active
		ORDER BY f.created_at DESC, f.id DESC LIMIT $4`})

	add(hotQuery{Name: "aud_achados_restrito", About: "Achados de auditoria vigentes, carteira restrita sem filtro (só RLS)",
		Scope: restricted, Args: []any{page + 1}, MaxMillis: 1000,
		SQL: `SELECT f.id, f.client_id, c.legal_name, a.code, a.status, co.legal_name, fa.display_name, d.id, rv.full_name,
			ap.full_name, dp.id, f.charged_value::text, f.classification, f.status, f.created_at
		FROM ` + auditFindingFrom + ` WHERE f.active ORDER BY f.created_at DESC, f.id DESC LIMIT $1`})

	add(hotQuery{Name: "vaz_achados_restrito", About: "Achados de vazamento vigentes, carteira restrita sem filtro (só RLS)",
		Scope: restricted, Args: []any{page + 1}, MaxMillis: 1000,
		SQL: `SELECT f.id, f.client_id, c.legal_name, co.legal_name, f.detector_key, f.stage, f.amount::text, su.full_name,
			f.detected_at
		FROM ` + leakageFindingFrom + ` WHERE f.active ORDER BY f.detected_at DESC, f.id DESC LIMIT $1`})

	add(hotQuery{Name: "vaz_achados_cliente", About: "Achados de vazamento vigentes, 1ª página",
		Scope: all, Args: []any{client, page + 1}, MaxMillis: 500, NoSeqScan: []string{"leakage_findings"},
		SQL: `SELECT f.id, f.client_id, c.legal_name, co.legal_name, f.detector_key, f.stage, f.amount::text, su.full_name,
			f.detected_at
		FROM ` + leakageFindingFrom + ` WHERE f.active AND f.client_id = $1
		ORDER BY f.detected_at DESC, f.id DESC LIMIT $2`})

	add(hotQuery{Name: "vaz_achados_estagio", About: "Achados de vazamento validados (drilldown do dashboard)",
		Scope: all, Args: []any{client, []string{"validated"}, page + 1}, MaxMillis: 500,
		NoSeqScan: []string{"leakage_findings"},
		SQL: `SELECT f.id, f.client_id, c.legal_name, co.legal_name, f.detector_key, f.stage, f.amount::text, su.full_name,
			f.detected_at
		FROM ` + leakageFindingFrom + ` WHERE f.active AND f.client_id = $1 AND f.stage = ANY($2::text[])
		ORDER BY f.detected_at DESC, f.id DESC LIMIT $3`})

	// ---- Staging da ingestão ----------------------------------------------------------------
	const stagingColumns = `id, row_number, table_index, raw_payload::text, normalized::text, validation_status,
		validation_errors::text, duplicate_of_transaction_id, duplicate_of_movement_id,
		duplicate_of_row_number, promoted_transaction_id, promoted_movement_id`
	add(hotQuery{Name: "staging_pagina", About: "Staging de uma ingestão, 1ª página na ordem do arquivo",
		Scope: restricted, Args: []any{v.StagedIngestionID}, MaxMillis: 500, MaxBuffers: 3000, NoSeqScan: []string{"staging_records"}, NoSort: true,
		SQL: `SELECT ` + stagingColumns + ` FROM staging_records WHERE ingestion_id = $1
			ORDER BY table_index, row_number LIMIT 51`})

	add(hotQuery{Name: "staging_cursor", About: "Staging de uma ingestão, página profunda por cursor",
		Scope: restricted, Args: []any{v.StagedIngestionID, 0, v.N / 4}, MaxMillis: 500, MaxBuffers: 3000,
		NoSeqScan: []string{"staging_records"}, NoSort: true,
		SQL: `SELECT ` + stagingColumns + ` FROM staging_records WHERE ingestion_id = $1 AND (table_index, row_number) > ($2, $3)
			ORDER BY table_index, row_number LIMIT 51`})

	add(hotQuery{Name: "staging_invalidas", About: "Staging filtrado por situação (inválidas), página por cursor",
		Scope: restricted, Args: []any{v.StagedIngestionID, "invalid", 0, v.N / 4}, MaxMillis: 500,
		NoSeqScan: []string{"staging_records"},
		SQL: `SELECT ` + stagingColumns + ` FROM staging_records WHERE ingestion_id = $1 AND validation_status = $2
			AND (table_index, row_number) > ($3, $4) ORDER BY table_index, row_number LIMIT 51`})

	add(hotQuery{Name: "staging_resumo", About: "Resumo do staging por situação",
		Scope: restricted, Args: []any{v.StagedIngestionID}, MaxMillis: 1000,
		SQL: `SELECT validation_status, count(*) FROM staging_records WHERE ingestion_id = $1 GROUP BY validation_status`})

	// ---- Trilha de atividade ---------------------------------------------------------------
	add(hotQuery{Name: "trilha_por_entidade", About: "Trilha de uma entidade (linha do tempo da transação)",
		Scope: restricted, Args: []any{v.SampleTransactionID.String()}, MaxMillis: 200, NoSeqScan: []string{"activity_logs"},
		SQL: `SELECT a.id, a.action, a.actor_type, a.actor_user_id, u.full_name, a.occurred_at,
			a.before::text, a.after::text, a.request_id
		 FROM activity_logs a LEFT JOIN users u ON u.id = a.actor_user_id
		 WHERE a.entity_type = 'transaction' AND a.entity_id = $1
		 ORDER BY a.occurred_at, a.id`})

	add(hotQuery{Name: "trilha_lista_entidade", About: "Listagem da trilha filtrada por entidade, 1ª página",
		Scope: all, Args: []any{"transaction", v.SampleTransactionID.String(), page + 1}, MaxMillis: 200,
		NoSeqScan: []string{"activity_logs"},
		SQL: `SELECT ` + logColumns + logFrom + ` WHERE l.entity_type = $1 AND l.entity_id = $2
			ORDER BY l.occurred_at DESC, l.id DESC LIMIT $3`})

	add(hotQuery{Name: "trilha_lista_cliente", About: "Listagem da trilha de um cliente, 1ª página",
		Scope: all, Args: []any{client, page + 1}, MaxMillis: 500, NoSeqScan: []string{"activity_logs"},
		SQL: `SELECT ` + logColumns + logFrom + ` WHERE l.client_id = $1 ORDER BY l.occurred_at DESC, l.id DESC LIMIT $2`})

	add(hotQuery{Name: "trilha_lista_global", About: "Listagem da trilha sem filtro, 1ª página (tela de logs)",
		Scope: all, Args: []any{page + 1}, MaxMillis: 500, MaxBuffers: 3000, NoSort: true, NoSeqScan: []string{"activity_logs"},
		SQL: `SELECT ` + logColumns + logFrom + ` ORDER BY l.occurred_at DESC, l.id DESC LIMIT $1`})

	// ---- Tarefas -----------------------------------------------------------------------------
	add(hotQuery{Name: "tarefas_lista_global", About: "Tarefas sem filtro, 1ª página (tela de tarefas)",
		Scope: all, Args: []any{page + 1}, MaxMillis: 500, MaxBuffers: 3000, NoSort: true, NoSeqScan: []string{"tasks"},
		SQL: `SELECT ` + taskColumns + taskFrom + ` ORDER BY t.created_at DESC, t.id DESC LIMIT $1`})

	add(hotQuery{Name: "tarefas_lista_fila", About: "Tarefas de uma fila em dead_letter ou falha, 1ª página",
		Scope: all, Args: []any{v.Queues[2], []string{"dead_letter", "failed"}, page + 1}, MaxMillis: 500,
		NoSeqScan: []string{"tasks"},
		SQL: `SELECT ` + taskColumns + taskFrom + ` WHERE t.queue = $1 AND t.status = ANY($2)
			ORDER BY t.created_at DESC, t.id DESC LIMIT $3`})

	add(hotQuery{Name: "tarefas_filas_estado", About: "Tarefas por fila e estado (painel de filas)",
		Scope: all, MaxMillis: 1000,
		SQL: `SELECT queue, status, count(*), min(scheduled_for) FILTER (WHERE status = 'queued')
			 FROM tasks GROUP BY queue, status ORDER BY queue, status`})

	add(hotQuery{Name: "tarefas_captura", About: "Captura da próxima tarefa pelo worker (UPDATE ... SKIP LOCKED)",
		Scope: db.UnrestrictedScope(nil), Args: []any{v.Queues, 300.0}, MaxMillis: 200, NoSeqScan: []string{"tasks"},
		SQL: claimSQL})

	if only := strings.TrimSpace(os.Getenv("HERMES_PERF_ONLY")); only != "" {
		var kept []hotQuery
		for _, q := range out {
			if strings.HasPrefix(q.Name, only) {
				kept = append(kept, q)
			}
		}
		return kept
	}
	return out
}
