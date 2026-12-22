package perftest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// measurement resume as execuções de uma consulta sob EXPLAIN (ANALYZE, BUFFERS).
type measurement struct {
	MedianMillis float64
	MinMillis    float64
	MaxMillis    float64
	PlanMillis   float64
	Buffers      int64 // blocos compartilhados lidos ou encontrados em cache, no nó raiz
	Nodes        []planNode
	Text         string
}

type planNode struct {
	Type     string
	Relation string
	Index    string
}

// seqScans devolve as tabelas lidas por varredura sequencial.
func (m measurement) seqScans() []string {
	var out []string
	for _, n := range m.Nodes {
		if n.Type == "Seq Scan" {
			out = append(out, n.Relation)
		}
	}
	return out
}

func (m measurement) hasNode(nodeType string) bool {
	for _, n := range m.Nodes {
		if n.Type == nodeType {
			return true
		}
	}
	return false
}

func (m measurement) indexes() []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range m.Nodes {
		if n.Index != "" && !seen[n.Index] {
			seen[n.Index] = true
			out = append(out, n.Index)
		}
	}
	sort.Strings(out)
	return out
}

// summary descreve o plano em uma linha: nós principais e índices usados.
func (m measurement) summary() string {
	var parts []string
	for _, n := range m.Nodes {
		switch {
		case n.Index != "":
			parts = append(parts, n.Type+" "+n.Index)
		case n.Relation != "":
			parts = append(parts, n.Type+" "+n.Relation)
		case n.Type == "Sort" || n.Type == "Incremental Sort" || strings.Contains(n.Type, "Aggregate") || n.Type == "Limit":
			parts = append(parts, n.Type)
		}
	}
	return strings.Join(parts, " → ")
}

func scopeValue(scope db.Scope) string {
	if scope.All {
		return db.ScopeAll
	}
	parts := make([]string, 0, len(scope.ClientIDs))
	for _, id := range scope.ClientIDs {
		parts = append(parts, id.String())
	}
	return strings.Join(parts, ",")
}

// appConn abre uma conexão do papel de aplicação (sujeito a RLS), fora do pool do código sob teste.
func appConn(t *testing.T) *pgx.Conn {
	t.Helper()
	url := os.Getenv("HERMES_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("HERMES_TEST_DATABASE_URL não definida: teste de banco ignorado")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("banco de teste indisponível: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// explainOnce executa a consulta sob EXPLAIN dentro de uma transação com o mesmo escopo que
// db.InScope define, e desfaz a transação (a captura de tarefa é um UPDATE).
func explainOnce(ctx context.Context, conn *pgx.Conn, scope db.Scope, format, sql string, args []any) (string, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.client_scope', $1, true)", scopeValue(scope)); err != nil {
		return "", err
	}
	user := ""
	if scope.UserID != nil {
		user = scope.UserID.String()
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.user_id', $1, true)", user); err != nil {
		return "", err
	}
	rows, err := tx.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT "+format+") "+sql, args...)
	if err != nil {
		return "", err
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	return strings.Join(lines, "\n"), nil
}

type jsonPlan struct {
	Plan          json.RawMessage `json:"Plan"`
	PlanningTime  float64         `json:"Planning Time"`
	ExecutionTime float64         `json:"Execution Time"`
}

type jsonNode struct {
	NodeType     string     `json:"Node Type"`
	RelationName string     `json:"Relation Name"`
	IndexName    string     `json:"Index Name"`
	SharedHit    int64      `json:"Shared Hit Blocks"`
	SharedRead   int64      `json:"Shared Read Blocks"`
	Plans        []jsonNode `json:"Plans"`
}

func flatten(node jsonNode, out *[]planNode) {
	*out = append(*out, planNode{Type: node.NodeType, Relation: node.RelationName, Index: node.IndexName})
	for _, child := range node.Plans {
		flatten(child, out)
	}
}

// measure roda um aquecimento e runs execuções; devolve a mediana e o plano da execução mediana.
func measure(t *testing.T, conn *pgx.Conn, q hotQuery, runs int) measurement {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, err := explainOnce(ctx, conn, q.Scope, "JSON", q.SQL, q.Args); err != nil {
		t.Fatalf("%s: EXPLAIN falhou: %v", q.Name, err)
	}
	type sample struct {
		exec, plan float64
		root       jsonNode
	}
	samples := make([]sample, 0, runs)
	for i := 0; i < runs; i++ {
		raw, err := explainOnce(ctx, conn, q.Scope, "JSON", q.SQL, q.Args)
		if err != nil {
			t.Fatalf("%s: EXPLAIN falhou: %v", q.Name, err)
		}
		var plans []jsonPlan
		if err := json.Unmarshal([]byte(raw), &plans); err != nil || len(plans) == 0 {
			t.Fatalf("%s: plano ilegível: %v", q.Name, err)
		}
		var root jsonNode
		if err := json.Unmarshal(plans[0].Plan, &root); err != nil {
			t.Fatalf("%s: plano ilegível: %v", q.Name, err)
		}
		samples = append(samples, sample{exec: plans[0].ExecutionTime, plan: plans[0].PlanningTime, root: root})
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].exec < samples[j].exec })
	mid := samples[len(samples)/2]
	m := measurement{MedianMillis: mid.exec, MinMillis: samples[0].exec, MaxMillis: samples[len(samples)-1].exec,
		PlanMillis: mid.plan, Buffers: mid.root.SharedHit + mid.root.SharedRead}
	flatten(mid.root, &m.Nodes)
	text, err := explainOnce(ctx, conn, q.Scope, "TEXT", q.SQL, q.Args)
	if err != nil {
		t.Fatalf("%s: EXPLAIN falhou: %v", q.Name, err)
	}
	m.Text = text
	return m
}

func (m measurement) line(name string) string {
	return fmt.Sprintf("%-34s mediana %8.2f ms (mín %.2f, máx %.2f) · planejamento %.2f ms · %6d buffers · %s",
		name, m.MedianMillis, m.MinMillis, m.MaxMillis, m.PlanMillis, m.Buffers, m.summary())
}
