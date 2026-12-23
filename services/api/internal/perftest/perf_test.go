package perftest

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/audits"
	"github.com/sylux/hermes/services/api/internal/dashboard"
	"github.com/sylux/hermes/services/api/internal/ingestion"
	"github.com/sylux/hermes/services/api/internal/leakage"
	"github.com/sylux/hermes/services/api/internal/ledger"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/reconciliation"
)

// Variáveis de ambiente (todas opcionais):
//
//	HERMES_PERF_ROWS    transações e movimentações do cliente principal (padrão 20000)
//	HERMES_PERF_RUNS    execuções por consulta, de onde sai a mediana (padrão 5)
//	HERMES_PERF_ONLY    mede só as consultas cujo nome começa com este prefixo
//	HERMES_PERF_REPORT  arquivo que recebe a medição completa, com os planos; com ele definido
//	                    os limites não reprovam o teste (é o modo de medição antes/depois)
const (
	defaultRows = 20000
	defaultRuns = 5
)

func envInt(name string, fallback int) int {
	if raw := strings.TrimSpace(os.Getenv(name)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

// TestHotQueries cria o volume uma vez e verifica, sobre ele, os planos das consultas quentes e
// o tempo dos repositórios reais. Os limites são folgados (ordens de grandeza): pegam a perda de
// um índice ou uma consulta que passou a varrer a tabela, não variação de máquina.
func TestHotQueries(t *testing.T) {
	if testing.Short() {
		t.Skip("regressão de desempenho ignorada em -short")
	}
	app := dbtest.App(t)
	admin := dbtest.Admin(t)
	rows := envInt("HERMES_PERF_ROWS", defaultRows)
	runs := envInt("HERMES_PERF_RUNS", defaultRuns)
	reportPath := strings.TrimSpace(os.Getenv("HERMES_PERF_REPORT"))
	v := newVolume(t, admin, rows)

	t.Run("planos", func(t *testing.T) {
		conn := appConn(t)
		var report strings.Builder
		fmt.Fprintf(&report, "# Medição de %s · %d transações + %d movimentações no cliente principal · %d execuções por consulta\n\n",
			time.Now().Format(time.RFC3339), rows, rows, runs)
		for _, q := range hotQueries(t, v) {
			m := measure(t, conn, q, runs)
			t.Log(m.line(q.Name))
			fmt.Fprintf(&report, "## %s — %s\n\n%s\n\n```\n%s\n```\n\n", q.Name, q.About, m.line(q.Name), m.Text)
			if reportPath != "" {
				continue
			}
			if q.MaxMillis > 0 && m.MedianMillis > q.MaxMillis {
				t.Errorf("%s: mediana de %.1f ms acima do limite de %.0f ms\n%s", q.Name, m.MedianMillis, q.MaxMillis, m.Text)
			}
			for _, scanned := range m.seqScans() {
				for _, forbidden := range q.NoSeqScan {
					if scanned == forbidden {
						t.Errorf("%s: varredura sequencial em %s\n%s", q.Name, scanned, m.Text)
					}
				}
			}
			if q.MaxBuffers > 0 && m.Buffers > q.MaxBuffers {
				t.Errorf("%s: %d blocos tocados, acima do limite de %d\n%s", q.Name, m.Buffers, q.MaxBuffers, m.Text)
			}
			if q.NoSort && (m.hasNode("Sort") || m.hasNode("Incremental Sort")) {
				t.Errorf("%s: a ordenação deixou de vir do índice\n%s", q.Name, m.Text)
			}
		}
		if reportPath != "" {
			if err := os.WriteFile(reportPath, []byte(report.String()), 0o600); err != nil {
				t.Fatalf("gravação do relatório de medição falhou: %v", err)
			}
			t.Logf("relatório de medição gravado em %s", reportPath)
		}
	})

	t.Run("repositórios reais", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		client := v.Fixture.ClientID
		all := v.Fixture.Unrestricted()
		restricted := v.Fixture.Scope()
		filter := mustFilter(t, url.Values{"client_id": {client.String()}})
		month := mustFilter(t, url.Values{"client_id": {client.String()},
			"date_from": {time.Now().AddDate(0, 0, -60).Format(time.DateOnly)},
			"date_to":   {time.Now().AddDate(0, 0, -30).Format(time.DateOnly)}})

		// timed mede a segunda de duas chamadas: a primeira paga conexão e preparo de instrução.
		timed := func(name string, limit time.Duration, call func() error) {
			t.Helper()
			if err := call(); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			started := time.Now()
			if err := call(); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			elapsed := time.Since(started)
			t.Logf("%-44s %8.1f ms (limite %d ms)", name, float64(elapsed.Microseconds())/1000, limit.Milliseconds())
			if reportPath == "" && elapsed > limit {
				t.Errorf("%s levou %s, acima do limite de %s", name, elapsed, limit)
			}
		}

		ledgerRepo := ledger.NewRepository(app)
		timed("ledger.ListTransactions (3 páginas)", 2*time.Second, func() error {
			seen := map[uuid.UUID]bool{}
			cursor := ""
			for page := 0; page < 3; page++ {
				list, next, err := ledgerRepo.ListTransactions(ctx, all, filter, "", 50, cursor)
				if err != nil {
					return err
				}
				if len(list) != 50 || !next.HasMore {
					return fmt.Errorf("página %d com %d registros (has_more=%t)", page, len(list), next.HasMore)
				}
				for _, item := range list {
					if seen[item.ID] {
						return fmt.Errorf("transação %s repetida entre páginas", item.ID)
					}
					seen[item.ID] = true
				}
				cursor = next.NextCursor
			}
			return nil
		})
		timed("ledger.ListTransactions (carteira restrita)", time.Second, func() error {
			list, _, err := ledgerRepo.ListTransactions(ctx, restricted, mustFilter(t, url.Values{}), "", 50, "")
			if err == nil && len(list) != 50 {
				err = fmt.Errorf("%d registros", len(list))
			}
			return err
		})
		timed("ledger.SummarizeTransactions (cliente)", 5*time.Second, func() error {
			summary, err := ledgerRepo.SummarizeTransactions(ctx, all, filter)
			if err == nil && summary.Count != int64(rows) {
				err = fmt.Errorf("resumo com %d transações, esperado %d", summary.Count, rows)
			}
			return err
		})
		timed("ledger.SummarizeTransactions (30 dias)", 2*time.Second, func() error {
			_, err := ledgerRepo.SummarizeTransactions(ctx, all, month)
			return err
		})
		timed("ledger.ListMovements", time.Second, func() error {
			list, _, err := ledgerRepo.ListMovements(ctx, all, ledger.MovementFilter{ClientID: &client}, 50, "")
			if err == nil && len(list) != 50 {
				err = fmt.Errorf("%d registros", len(list))
			}
			return err
		})
		timed("ledger.SummarizeMovements (cliente)", 5*time.Second, func() error {
			summary, err := ledgerRepo.SummarizeMovements(ctx, all, ledger.MovementFilter{ClientID: &client})
			if err == nil && summary.Count != int64(rows) {
				err = fmt.Errorf("resumo com %d movimentações, esperado %d", summary.Count, rows)
			}
			return err
		})

		dashboardRepo := dashboard.NewRepository(app)
		timed("dashboard.Summary (cliente)", 10*time.Second, func() error {
			_, err := dashboardRepo.Summary(ctx, all, filter, time.Now())
			return err
		})
		timed("dashboard.Summary (30 dias)", 5*time.Second, func() error {
			_, err := dashboardRepo.Summary(ctx, all, month, time.Now())
			return err
		})
		timed("dashboard.Chart cash_flow (cliente)", 10*time.Second, func() error {
			_, err := dashboardRepo.Chart(ctx, all, "cash_flow", filter, "", time.Now())
			return err
		})

		reconciliationService := reconciliation.NewService(reconciliation.NewRepository(app), nil, nil)
		active := true
		timed("reconciliation.ListItems (fila de revisão)", 2*time.Second, func() error {
			list, _, err := reconciliationService.ListItems(ctx, all, reconciliation.ItemFilter{
				ClientID: &client, ReviewState: "pending", Active: &active, Limit: 50})
			if err == nil && len(list) != 50 {
				err = fmt.Errorf("%d registros", len(list))
			}
			return err
		})

		auditsService := audits.NewService(app, nil, nil)
		timed("audits.ListFindings", 2*time.Second, func() error {
			list, _, err := auditsService.ListFindings(ctx, all, audits.FindingFilter{ClientID: &client, Limit: 50})
			if err == nil && len(list) != 50 {
				err = fmt.Errorf("%d registros", len(list))
			}
			return err
		})

		leakageService := leakage.NewService(app, nil, nil)
		timed("leakage.ListFindings", 2*time.Second, func() error {
			list, _, err := leakageService.ListFindings(ctx, all, leakage.Filter{ClientID: &client, Limit: 50})
			if err == nil && len(list) != 50 {
				err = fmt.Errorf("%d registros", len(list))
			}
			return err
		})

		ingestionRepo := ingestion.NewRepository(app)
		timed("ingestion.Staging", 2*time.Second, func() error {
			list, _, summary, err := ingestionRepo.Staging(ctx, restricted, v.StagedIngestionID, "", 50, "")
			if err == nil && (len(list) != 50 || summary == nil) {
				err = fmt.Errorf("%d registros", len(list))
			}
			return err
		})

		opsRepo := ops.NewRepository(app)
		timed("ops.ListLogs (por entidade)", time.Second, func() error {
			list, _, err := opsRepo.ListLogs(ctx, all, ops.LogFilter{EntityType: "transaction",
				EntityID: v.SampleTransactionID.String()}, 50, nil)
			if err == nil && len(list) == 0 {
				err = fmt.Errorf("nenhum registro de trilha")
			}
			return err
		})
		timed("ops.ListLogs (global)", time.Second, func() error {
			_, _, err := opsRepo.ListLogs(ctx, all, ops.LogFilter{}, 50, nil)
			return err
		})
		timed("ops.ListTasks (global)", time.Second, func() error {
			_, _, err := opsRepo.ListTasks(ctx, all, ops.TaskFilter{}, 50, nil)
			return err
		})
		timed("ops.QueuesStatus", 2*time.Second, func() error {
			_, _, err := opsRepo.QueuesStatus(ctx, all)
			return err
		})
	})
}
