package securitytest

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// instanceTables é a lista fechada de tabelas sem client_id: dado da instância, não de cliente.
// Tabela nova de dado de cliente sem client_id (e portanto sem RLS por cliente) faz o teste falhar.
var instanceTables = map[string]string{
	"clients":                  "a própria carteira: RLS por id, verificada à parte",
	"users":                    "identidade da instância",
	"sessions":                 "sessões de usuário",
	"mfa_recovery_codes":       "códigos de recuperação de MFA do usuário",
	"roles":                    "catálogo RBAC",
	"permissions":              "catálogo RBAC",
	"role_permissions":         "catálogo RBAC",
	"user_roles":               "concessões de papel (o escopo por cliente nasce daqui)",
	"instance_settings":        "configuração da instância",
	"instance_credentials":     "cofre de credenciais da instância: sem cliente, protegido pela permissão na rota",
	"schema_migrations":        "controle de migrações",
	"legal_references":         "base legal versionada, comum a todos os clientes",
	"legal_reference_reviews":  "revisões da base legal",
	"tax_rules":                "regras tributárias, comuns a todos os clientes",
	"tax_rule_history":         "histórico das regras tributárias",
	"tax_updates":              "atualizações normativas",
	"legal_documents":          "termo de uso, política de privacidade e de cookies: documento da instância, público por desenho",
	"legal_acceptances":        "aceite do titular, não da carteira; append-only e protegido por privilégio",
	"cookie_consents":          "manifestação de cookies por navegador e por titular, não por carteira",
	"encryption_key_rotations": "trilha das rotações da chave de criptografia: operação da instância",
}

// catalogOnly lista as tabelas com client_id em que a linha de prova não pôde ser inserida de forma
// genérica; para elas vale só a verificação de catálogo (RLS habilitada, forçada e com política por
// client_id). Deve ficar vazia: cada entrada precisa do motivo.
var catalogOnly = map[string]string{}

// columnOverrides dá o valor de colunas cujas restrições CHECK o gerador genérico não satisfaz.
var columnOverrides = map[string]map[string]string{
	"ai_proposals": {"output": `'{"origin":{},"evidence":["prova"],"criteria":["prova"],"confidence":{},"limitations":["prova"]}'::jsonb`},
	"ingestions":   {"target": "'transactions'"},
	"audit_findings": {"fact_kind": "'payment_fee'", "payment_fee_id": "gen_random_uuid()",
		"engine_classification": "'no_documentary_basis_found'", "classification": "'no_documentary_basis_found'"},
	"audit_evidences":             {"added_by": "gen_random_uuid()", "transaction_id": "gen_random_uuid()"},
	"audit_finding_history":       {"actor_user_id": "gen_random_uuid()", "rationale": "'linha de prova'"},
	"leakage_events":              {"actor_user_id": "gen_random_uuid()", "justification": "'linha de prova'"},
	"leakage_finding_records":     {"transaction_id": "gen_random_uuid()"},
	"reconciliation_items":        {"match_type": "'none'", "status": "'unmatched'"},
	"raw_records":                 {"source_kind": "'manual'"},
	"integration_records":         {"integration_sync_id": "gen_random_uuid()"},
	"webhook_events":              {"status": "'rejected'", "signature_valid": "false"},
	"integration_credentials":     {"encrypted_payload": `'\x00'::bytea`},
	"reconciliation_item_members": {"side": "'transaction'", "transaction_id": "gen_random_uuid()"},
	"reconciliation_candidates":   {"transaction_id": "gen_random_uuid()"},
	"reconciliation_rejections":   {"kind": "'duplicate'", "transaction_id": "gen_random_uuid()"},
	"contract_clauses":            {"unit": "'text'", "terms": "'linha de prova'"},
	"dispute_recoveries":          {"evidence_document_id": "gen_random_uuid()"},
}

type tableInfo struct {
	Name       string
	RLS        bool
	Forced     bool
	HasClient  bool
	ClientNull bool
	Owner      string
}

func ctxTimeout(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func loadTables(t *testing.T, admin *pgxpool.Pool) []tableInfo {
	t.Helper()
	rows, err := admin.Query(ctxTimeout(t, 20*time.Second), `
		SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity,
		       a.attname IS NOT NULL, coalesce(NOT a.attnotnull, false), pg_get_userbyid(c.relowner)
		  FROM pg_class c
		  JOIN pg_namespace n ON n.oid = c.relnamespace
		  LEFT JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'client_id' AND NOT a.attisdropped
		 WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
		 ORDER BY c.relname`)
	if err != nil {
		t.Fatalf("leitura do catálogo: %v", err)
	}
	tables, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (tableInfo, error) {
		var info tableInfo
		err := row.Scan(&info.Name, &info.RLS, &info.Forced, &info.HasClient, &info.ClientNull, &info.Owner)
		return info, err
	})
	if err != nil {
		t.Fatalf("leitura do catálogo: %v", err)
	}
	return tables
}

// TestRLSCatalogo comprova, para cada tabela com client_id, RLS habilitada E forçada, com política
// que restringe por client_id, aplicável ao papel da aplicação, sem política permissiva paralela.
func TestRLSCatalogo(t *testing.T) {
	admin := dbtest.Admin(t)
	app := dbtest.App(t)
	ctx := ctxTimeout(t, 30*time.Second)

	// O papel da aplicação não pode escapar da RLS por atributo de papel.
	var role string
	var super, bypass bool
	if err := app.Pool().QueryRow(ctx,
		`SELECT current_user, rolsuper, rolbypassrls FROM pg_roles WHERE rolname = current_user`).
		Scan(&role, &super, &bypass); err != nil {
		t.Fatalf("leitura do papel da aplicação: %v", err)
	}
	if super || bypass {
		t.Fatalf("papel da aplicação %s tem superusuário=%v bypassrls=%v: a RLS não se aplica", role, super, bypass)
	}

	tables := loadTables(t, admin)
	withClient := 0
	for _, table := range tables {
		if !table.HasClient {
			if _, known := instanceTables[table.Name]; !known {
				t.Errorf("tabela %s não tem client_id nem está na lista de tabelas de instância: "+
					"dado de cliente precisa de client_id e RLS", table.Name)
			}
			continue
		}
		withClient++
		if _, listed := instanceTables[table.Name]; listed {
			t.Errorf("tabela %s tem client_id mas está listada como tabela de instância", table.Name)
		}
		if !table.RLS {
			t.Errorf("tabela %s tem client_id e NÃO tem RLS habilitada", table.Name)
		}
		if !table.Forced {
			t.Errorf("tabela %s tem client_id e a RLS NÃO é forçada (o dono da tabela escaparia)", table.Name)
		}

		rows, err := admin.Query(ctx, `
			SELECT policyname, permissive, cmd, roles::text[], coalesce(qual, ''), coalesce(with_check, '')
			  FROM pg_policies WHERE schemaname = 'public' AND tablename = $1`, table.Name)
		if err != nil {
			t.Fatalf("%s: leitura das políticas: %v", table.Name, err)
		}
		type policy struct {
			Name, Permissive, Cmd string
			Roles                 []string
			Qual, Check           string
		}
		policies, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (policy, error) {
			var p policy
			err := row.Scan(&p.Name, &p.Permissive, &p.Cmd, &p.Roles, &p.Qual, &p.Check)
			return p, err
		})
		if err != nil {
			t.Fatalf("%s: leitura das políticas: %v", table.Name, err)
		}
		if len(policies) == 0 {
			t.Errorf("tabela %s tem RLS sem nenhuma política", table.Name)
			continue
		}
		for _, p := range policies {
			applies := false
			for _, r := range p.Roles {
				applies = applies || r == "public" || r == role
			}
			if !applies {
				continue
			}
			// Políticas permissivas se somam por OU: cada uma precisa restringir por client_id sozinha.
			if p.Permissive == "PERMISSIVE" {
				if !strings.Contains(p.Qual+p.Check, "app_client_scope_allows(client_id)") {
					t.Errorf("tabela %s, política %s (%s): não restringe por app_client_scope_allows(client_id): USING %q CHECK %q",
						table.Name, p.Name, p.Cmd, p.Qual, p.Check)
				}
				if p.Qual == "true" || p.Check == "true" {
					t.Errorf("tabela %s, política %s: condição sempre verdadeira", table.Name, p.Name)
				}
			}
		}
	}

	// A própria carteira: RLS por id.
	for _, table := range tables {
		if table.Name == "clients" && (!table.RLS || !table.Forced) {
			t.Errorf("tabela clients: RLS habilitada=%v forçada=%v", table.RLS, table.Forced)
		}
	}
	for name := range instanceTables {
		found := false
		for _, table := range tables {
			found = found || table.Name == name
		}
		if !found {
			t.Errorf("tabela de instância listada não existe mais: %s", name)
		}
	}
	if withClient < 45 {
		t.Errorf("apenas %d tabelas com client_id no catálogo: esquema incompleto?", withClient)
	}
	t.Logf("%d tabelas no esquema: %d com client_id (todas com RLS habilitada, forçada e política por cliente), %d de instância",
		len(tables), withClient, len(tables)-withClient)
}

type columnInfo struct {
	Name     string
	Type     string
	NotNull  bool
	HasValue bool // tem default, é identidade ou é gerada
}

var checkList = regexp.MustCompile(`\(?"?(\w+)"?\)?(?:::text)? = ANY \(\(?ARRAY\['([^']*)'`)
var checkEquals = regexp.MustCompile(`\(?"?(\w+)"?\)?(?:::text)? = '([^']*)'`)

// genericValue devolve uma expressão SQL válida para o tipo, para colunas obrigatórias sem default.
func genericValue(col columnInfo, allowed map[string]string) (string, bool) {
	if v, ok := allowed[col.Name]; ok {
		return "'" + strings.ReplaceAll(v, "'", "''") + "'", true
	}
	name := strings.ToLower(col.Name)
	switch {
	case col.Type == "uuid":
		return "gen_random_uuid()", true
	case strings.HasSuffix(col.Type, "[]"):
		return "'{}'::" + col.Type, true
	case strings.Contains(name, "currency"):
		return "'BRL'", true
	case strings.Contains(name, "sha256") || strings.Contains(name, "checksum") || strings.Contains(name, "hash"):
		return "encode(sha256(gen_random_uuid()::text::bytea), 'hex')", true
	case strings.HasPrefix(col.Type, "character("):
		size := strings.TrimSuffix(strings.TrimPrefix(col.Type, "character("), ")")
		return "left(md5(gen_random_uuid()::text) || md5(gen_random_uuid()::text), " + size + ")", true
	case col.Type == "text" || strings.HasPrefix(col.Type, "character"):
		return "'t' || replace(gen_random_uuid()::text, '-', '')", true
	case strings.HasPrefix(col.Type, "numeric") || col.Type == "integer" || col.Type == "bigint" || col.Type == "smallint":
		return "1", true
	case col.Type == "boolean":
		return "false", true
	case col.Type == "date":
		return "current_date", true
	case strings.HasPrefix(col.Type, "timestamp"):
		return "now()", true
	case col.Type == "jsonb" || col.Type == "json":
		return "'{}'", true
	case col.Type == "bytea":
		return `'\x00'::bytea`, true
	case col.Type == "inet":
		return "'192.0.2.1'::inet", true
	case col.Type == "daterange":
		return "daterange(current_date, NULL)", true
	}
	return "", false
}

// insertProbe insere, pela conexão administrativa, uma linha mínima da tabela para o cliente.
// Gatilhos e chaves estrangeiras ficam desligados na transação (como na limpeza de dbtest);
// NOT NULL, CHECK e UNIQUE continuam valendo.
func insertProbe(ctx context.Context, admin *pgxpool.Pool, table string, clientID uuid.UUID) error {
	rows, err := admin.Query(ctx, `
		SELECT a.attname, format_type(a.atttypid, a.atttypmod), a.attnotnull,
		       (a.atthasdef OR a.attidentity <> '' OR a.attgenerated <> '')
		  FROM pg_attribute a
		 WHERE a.attrelid = ('public.' || quote_ident($1))::regclass AND a.attnum > 0 AND NOT a.attisdropped
		 ORDER BY a.attnum`, table)
	if err != nil {
		return err
	}
	columns, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (columnInfo, error) {
		var c columnInfo
		err := row.Scan(&c.Name, &c.Type, &c.NotNull, &c.HasValue)
		return c, err
	})
	if err != nil {
		return err
	}

	// Primeiro valor aceito de cada CHECK do tipo "coluna IN (...)".
	allowed := map[string]string{}
	checks, err := admin.Query(ctx, `
		SELECT pg_get_constraintdef(oid) FROM pg_constraint
		 WHERE conrelid = ('public.' || quote_ident($1))::regclass AND contype = 'c'`, table)
	if err != nil {
		return err
	}
	definitions, err := pgx.CollectRows(checks, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, definition := range definitions {
		for _, match := range checkList.FindAllStringSubmatch(definition, -1) {
			if _, seen := allowed[match[1]]; !seen {
				allowed[match[1]] = match[2]
			}
		}
	}

	names := []string{"client_id"}
	values := []string{"$1"}
	for _, col := range columns {
		if col.Name == "client_id" {
			continue
		}
		if override, ok := columnOverrides[table][col.Name]; ok {
			names = append(names, pgx.Identifier{col.Name}.Sanitize())
			values = append(values, override)
			continue
		}
		if !col.NotNull || col.HasValue {
			continue
		}
		value, ok := genericValue(col, allowed)
		if !ok {
			return fmt.Errorf("coluna %s do tipo %s sem valor genérico", col.Name, col.Type)
		}
		names = append(names, pgx.Identifier{col.Name}.Sanitize())
		values = append(values, value)
	}
	statement := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`,
		pgx.Identifier{table}.Sanitize(), strings.Join(names, ", "), strings.Join(values, ", "))

	return pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, statement, clientID)
		return err
	})
}

// TestRLSIsolaLeituraEmCadaTabela é o teste genérico de isolamento: para CADA tabela com client_id,
// existe uma linha do cliente A e uma do cliente B; o escopo restrito a A lê a sua e não lê a de B,
// um escopo sem carteira não lê nenhuma, e o papel da aplicação sem escopo definido também não.
func TestRLSIsolaLeituraEmCadaTabela(t *testing.T) {
	admin := dbtest.Admin(t)
	app := dbtest.App(t)
	a := dbtest.NewFixture(t, admin)
	b := dbtest.NewFixture(t, admin)
	ctx := ctxTimeout(t, 120*time.Second)

	count := func(scope *db.Scope, table string, clientID uuid.UUID) (int, error) {
		query := `SELECT count(*) FROM ` + pgx.Identifier{table}.Sanitize() + ` WHERE client_id = $1`
		var n int
		if scope == nil {
			// Conexão da aplicação sem InScope: nenhum escopo definido.
			return n, app.Pool().QueryRow(ctx, query, clientID).Scan(&n)
		}
		err := app.InScope(ctx, *scope, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, query, clientID).Scan(&n)
		})
		return n, err
	}

	scopeA := a.Scope()
	scopeB := b.Scope()
	both := db.Scope{UserID: &a.UserID, ClientIDs: []uuid.UUID{a.ClientID, b.ClientID}}
	empty := db.Scope{UserID: &a.UserID}
	unrestricted := a.Unrestricted()

	var covered, fallback []string
	for _, table := range loadTables(t, admin) {
		if !table.HasClient {
			continue
		}
		name := table.Name

		// As fixtures já criam linha em companies e financial_accounts; nas demais, a linha de prova.
		var existing int
		if err := admin.QueryRow(ctx,
			`SELECT count(*) FROM `+pgx.Identifier{name}.Sanitize()+` WHERE client_id = ANY($1)`,
			[]uuid.UUID{a.ClientID, b.ClientID}).Scan(&existing); err != nil {
			t.Fatalf("%s: contagem administrativa: %v", name, err)
		}
		if existing < 2 {
			var insertErr error
			for _, clientID := range []uuid.UUID{a.ClientID, b.ClientID} {
				if err := insertProbe(ctx, admin, name, clientID); err != nil {
					insertErr = err
					break
				}
			}
			if insertErr != nil {
				if _, accepted := catalogOnly[name]; accepted {
					fallback = append(fallback, name)
					continue
				}
				t.Errorf("%s: não foi possível inserir a linha de prova (%v). Ajuste columnOverrides ou, "+
					"em último caso, registre a tabela em catalogOnly com o motivo", name, insertErr)
				continue
			}
		}
		if _, accepted := catalogOnly[name]; accepted {
			t.Errorf("%s está em catalogOnly, mas a linha de prova foi inserida: remova da lista", name)
		}

		// Controle: as duas linhas existem de fato (visão administrativa).
		for _, clientID := range []uuid.UUID{a.ClientID, b.ClientID} {
			var n int
			if err := admin.QueryRow(ctx,
				`SELECT count(*) FROM `+pgx.Identifier{name}.Sanitize()+` WHERE client_id = $1`, clientID).Scan(&n); err != nil || n == 0 {
				t.Fatalf("%s: linha de prova ausente para %s (n=%d, erro=%v)", name, clientID, n, err)
			}
		}

		checks := []struct {
			label    string
			scope    *db.Scope
			client   uuid.UUID
			wantSome bool
		}{
			{"escopo A lê A", &scopeA, a.ClientID, true},
			{"escopo A NÃO lê B", &scopeA, b.ClientID, false},
			{"escopo B lê B", &scopeB, b.ClientID, true},
			{"escopo B NÃO lê A", &scopeB, a.ClientID, false},
			{"escopo A+B lê B", &both, b.ClientID, true},
			{"escopo sem carteira NÃO lê A", &empty, a.ClientID, false},
			{"escopo sem carteira NÃO lê B", &empty, b.ClientID, false},
			{"conexão sem escopo NÃO lê A", nil, a.ClientID, false},
			{"escopo irrestrito lê B", &unrestricted, b.ClientID, true},
		}
		for _, check := range checks {
			n, err := count(check.scope, name, check.client)
			if err != nil {
				t.Errorf("%s: %s: consulta falhou: %v", name, check.label, err)
				continue
			}
			if check.wantSome && n == 0 {
				t.Errorf("%s: %s: nenhuma linha visível (a RLS esconde o que deveria mostrar)", name, check.label)
			}
			if !check.wantSome && n != 0 {
				t.Errorf("%s: %s: %d linha(s) visível(is) — VAZAMENTO ENTRE CLIENTES", name, check.label, n)
			}
		}

		// Sem filtro: tudo que o escopo A enxerga na tabela é de A (ou sem cliente, onde a coluna aceita nulo).
		var foreign int
		err := app.InScope(ctx, scopeA, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{name}.Sanitize()+
				` WHERE client_id IS DISTINCT FROM $1 AND client_id IS NOT NULL`, a.ClientID).Scan(&foreign)
		})
		if err != nil {
			t.Errorf("%s: varredura sem filtro falhou: %v", name, err)
		} else if foreign != 0 {
			t.Errorf("%s: escopo A enxerga %d linha(s) de outros clientes — VAZAMENTO ENTRE CLIENTES", name, foreign)
		}
		covered = append(covered, name)
	}

	// A carteira em si.
	var visible []uuid.UUID
	err := app.InScope(ctx, scopeA, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM clients`)
		if err != nil {
			return err
		}
		visible, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		t.Fatalf("clients: %v", err)
	}
	if len(visible) != 1 || visible[0] != a.ClientID {
		t.Errorf("clients: escopo A enxerga %v, esperado só %s", visible, a.ClientID)
	}

	sort.Strings(fallback)
	for name := range catalogOnly {
		found := false
		for _, f := range fallback {
			found = found || f == name
		}
		if !found {
			t.Logf("catalogOnly: %s não precisou do recurso", name)
		}
	}
	t.Logf("isolamento de leitura comprovado com linhas reais em %d tabelas (+ clients); só por catálogo: %d %v",
		len(covered), len(fallback), fallback)
}

// TestRLSImpedeEscritaEmOutroCliente comprova o WITH CHECK: um escopo restrito a A não grava linha
// com o client_id de B, nem troca o dono de uma linha sua.
func TestRLSImpedeEscritaEmOutroCliente(t *testing.T) {
	admin := dbtest.Admin(t)
	app := dbtest.App(t)
	a := dbtest.NewFixture(t, admin)
	b := dbtest.NewFixture(t, admin)
	ctx := ctxTimeout(t, 30*time.Second)

	err := app.InScope(ctx, a.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO companies (client_id, legal_name, tax_id) VALUES ($1, 'Invasora', $2)`,
			b.ClientID, dbtest.UniqueTaxID())
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "row-level security") {
		t.Errorf("inserção em companies com client_id de outro cliente: erro %v, esperado violação de RLS", err)
	}

	err = app.InScope(ctx, a.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE companies SET client_id = $1 WHERE id = $2`, b.ClientID, a.CompanyID)
		return err
	})
	if err == nil {
		t.Error("escopo A conseguiu transferir a própria empresa para o cliente B")
	}

	var affected int64
	err = app.InScope(ctx, a.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE companies SET legal_name = 'Alterada por A' WHERE id = $1`, b.CompanyID)
		affected = tag.RowsAffected()
		return err
	})
	if err != nil || affected != 0 {
		t.Errorf("escopo A alterou empresa de B: linhas=%d erro=%v", affected, err)
	}
}
