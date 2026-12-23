package ops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

func TestSanitizedJSONRemovesSensitiveKeysRecursively(t *testing.T) {
	type nested struct {
		APIKey string `json:"api_key"`
		Label  string `json:"label"`
	}
	input := map[string]any{
		"name":           "Conta principal",
		"Password":       "segredo",
		"password_hash":  "x",
		"client_secret":  "x",
		"access_token":   "x",
		"refreshToken":   "x",
		"Authorization":  "Bearer x",
		"account_number": "12345-6",
		"bankAccount_Number": map[string]any{
			"inner": "x",
		},
		"mfa_secret":      "x",
		"MFAEnabled":      true,
		"idempotency_key": "x",
		"amount":          json.RawMessage(`1234.560000`),
		"big":             json.RawMessage(`12345678901234567890.123456`),
		"child": map[string]any{
			"token": "x",
			"keep":  "sim",
			"list": []any{
				map[string]any{"secret": "x", "ok": 1},
				[]any{map[string]any{"PASSWORD": "x", "deep": "fica"}},
			},
		},
		"struct": nested{APIKey: "x", Label: "visível"},
	}
	out, err := sanitizedJSON(input)
	if err != nil {
		t.Fatalf("sanitização falhou: %v", err)
	}
	if out == nil {
		t.Fatal("sanitização devolveu nulo para valor presente")
	}
	lower := strings.ToLower(*out)
	for _, fragment := range sensitiveFragments {
		if strings.Contains(lower, `"`+fragment) || strings.Contains(lower, fragment+`"`) || strings.Contains(lower, fragment+`_`) {
			t.Errorf("chave sensível %q sobreviveu: %s", fragment, *out)
		}
	}
	var tree map[string]any
	if err := json.Unmarshal([]byte(*out), &tree); err != nil {
		t.Fatalf("saída não é JSON: %v", err)
	}
	if len(tree) != 5 {
		t.Errorf("esperava só name, amount, big, child e struct no topo; veio %v", tree)
	}
	child := tree["child"].(map[string]any)
	if child["keep"] != "sim" || len(child) != 2 {
		t.Errorf("filho mal sanitizado: %v", child)
	}
	list := child["list"].([]any)
	if first := list[0].(map[string]any); len(first) != 1 || first["ok"] == nil {
		t.Errorf("item de lista mal sanitizado: %v", first)
	}
	if deep := list[1].([]any)[0].(map[string]any); len(deep) != 1 || deep["deep"] != "fica" {
		t.Errorf("lista aninhada mal sanitizada: %v", deep)
	}
	if s := tree["struct"].(map[string]any); len(s) != 1 || s["label"] != "visível" {
		t.Errorf("struct mal sanitizada: %v", s)
	}
	// A grafia dos números não pode mudar: valor financeiro não passa por float.
	if !strings.Contains(*out, `"amount":1234.560000`) || !strings.Contains(*out, `"big":12345678901234567890.123456`) {
		t.Errorf("número alterado na sanitização: %s", *out)
	}

	for _, empty := range []any{nil, json.RawMessage(`null`), json.RawMessage(``)} {
		got, err := sanitizedJSON(empty)
		if err != nil || got != nil {
			t.Errorf("valor ausente deveria virar NULL; veio %v, %v", got, err)
		}
	}
	if _, err := sanitizedJSON(make(chan int)); err == nil {
		t.Error("valor não serializável deveria falhar")
	}
}

func TestLogTxValidatesRequiredFields(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	cases := map[string]Entry{
		"sem action":          {EntityType: "x"},
		"sem entity_type":     {Action: "x.y"},
		"actor_type inválido": {Action: "x.y", EntityType: "x", ActorType: "robô"},
	}
	for name, entry := range cases {
		if err := logTx(e, f.Scope(), entry); err == nil {
			t.Errorf("%s: LogTx deveria recusar", name)
		}
	}
}

func TestLogTxPersistsSanitizedBeforeAndAfter(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	entityType := uniqueName("ops-test-log")
	entityID := uuid.NewString()

	err := logTx(e, f.Scope(), Entry{
		ClientID: &f.ClientID, ActorUserID: &f.UserID,
		Action: "ops_test.changed", EntityType: entityType, EntityID: entityID,
		Before:    map[string]any{"display_name": "Antiga", "account_number": "000123", "nested": map[string]any{"api_token": "t"}},
		After:     map[string]any{"display_name": "Nova", "password": "p", "limit": json.RawMessage(`"1500.000000"`)},
		IP:        "203.0.113.7",
		UserAgent: "agente", RequestID: "req-1",
	})
	if err != nil {
		t.Fatalf("LogTx falhou: %v", err)
	}
	// IP malformado não pode impedir a trilha.
	if err := logTx(e, f.Scope(), Entry{ClientID: &f.ClientID, Action: "ops_test.noip", EntityType: entityType, IP: "não é ip"}); err != nil {
		t.Fatalf("LogTx com IP inválido falhou: %v", err)
	}

	logs, _, err := e.repo.ListLogs(context.Background(), f.Scope(), LogFilter{EntityType: entityType, EntityID: entityID}, 10, nil)
	if err != nil || len(logs) != 1 {
		t.Fatalf("esperava 1 registro, veio %d (%v)", len(logs), err)
	}
	if !logs[0].HasDetails || logs[0].ActorType != "user" {
		t.Errorf("registro inesperado: %+v", logs[0])
	}
	detail, err := e.repo.GetLog(context.Background(), f.Scope(), logs[0].ID)
	if err != nil {
		t.Fatalf("detalhe falhou: %v", err)
	}
	var before, after map[string]any
	if err := json.Unmarshal(detail.Before, &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(detail.After, &after); err != nil {
		t.Fatal(err)
	}
	if before["display_name"] != "Antiga" || before["account_number"] != nil || len(before["nested"].(map[string]any)) != 0 {
		t.Errorf("before gravado com dado sensível ou incompleto: %s", detail.Before)
	}
	if after["display_name"] != "Nova" || after["password"] != nil || after["limit"] != "1500.000000" {
		t.Errorf("after gravado com dado sensível ou incompleto: %s", detail.After)
	}
	// Confere no banco, pela conexão administrativa, que o dado sensível não foi persistido.
	var stored string
	if err := e.admin.QueryRow(context.Background(),
		`SELECT coalesce(before::text, '') || coalesce(after::text, '') FROM activity_logs WHERE id = $1`, detail.ID).
		Scan(&stored); err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"000123", "api_token", "password"} {
		if strings.Contains(stored, leaked) {
			t.Errorf("dado sensível %q persistido: %s", leaked, stored)
		}
	}
	if detail.IP == nil || *detail.IP != "203.0.113.7" || detail.UserAgent == nil || detail.RequestID == nil {
		t.Errorf("metadados da requisição ausentes: %+v", detail.ActivityLog)
	}
	if detail.ActorName == nil || *detail.ActorName != userName(t, e.admin, f.UserID) || detail.ClientName == nil {
		t.Errorf("nome do ator ou do cliente ausente: %+v", detail.ActivityLog)
	}

	noip, _, err := e.repo.ListLogs(context.Background(), f.Scope(), LogFilter{EntityType: entityType, ActionPrefix: "ops_test.noip"}, 10, nil)
	if err != nil || len(noip) != 1 {
		t.Fatalf("registro sem IP não encontrado: %d (%v)", len(noip), err)
	}
	if noip[0].IP != nil || noip[0].ActorType != "system" || noip[0].HasDetails || noip[0].EntityID != nil {
		t.Errorf("registro sem IP inesperado: %+v", noip[0])
	}
	detailNoIP, err := e.repo.GetLog(context.Background(), f.Scope(), noip[0].ID)
	if err != nil || string(detailNoIP.Before) != "null" || string(detailNoIP.After) != "null" {
		t.Errorf("before/after ausentes deveriam vir como null: %v", err)
	}
}

func TestActivityLogsAreIsolatedByRLS(t *testing.T) {
	e := setup(t)
	mine := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)
	entityType := uniqueName("ops-test-rls")
	t.Cleanup(func() {
		adminExec(t, e.admin, `DELETE FROM activity_logs WHERE entity_type = $1`, entityType)
	})

	entry := func(client *uuid.UUID, id string) Entry {
		return Entry{ClientID: client, Action: "ops_test.rls", EntityType: entityType, EntityID: id}
	}
	if err := logTx(e, mine.Scope(), entry(&mine.ClientID, "meu")); err != nil {
		t.Fatalf("gravação no próprio cliente falhou: %v", err)
	}
	if err := logTx(e, other.Scope(), entry(&other.ClientID, "outro")); err != nil {
		t.Fatalf("gravação no outro cliente falhou: %v", err)
	}
	if err := logTx(e, mine.Scope(), entry(nil, "sem-cliente")); err != nil {
		t.Fatalf("gravação sem cliente falhou: %v", err)
	}
	// Escopo restrito não consegue forjar trilha em nome de outro cliente.
	if err := logTx(e, mine.Scope(), entry(&other.ClientID, "forjado")); err == nil {
		t.Fatal("escopo restrito gravou trilha em cliente fora da carteira")
	}

	ctx := context.Background()
	filter := LogFilter{EntityType: entityType}
	visible, _, err := e.repo.ListLogs(ctx, mine.Scope(), filter, 50, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 1 || *visible[0].EntityID != "meu" {
		t.Fatalf("escopo restrito deveria ver só o próprio registro; viu %d", len(visible))
	}
	all, _, err := e.repo.ListLogs(ctx, mine.Unrestricted(), filter, 50, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("escopo irrestrito deveria ver 3 registros; viu %d", len(all))
	}
	for _, l := range all {
		if *l.EntityID == "meu" {
			continue
		}
		if _, err := e.repo.GetLog(ctx, mine.Scope(), l.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("escopo restrito leu o detalhe de %q: %v", *l.EntityID, err)
		}
	}
	none, _, err := e.repo.ListLogs(ctx, db.Scope{}, filter, 50, nil)
	if err != nil || len(none) != 0 {
		t.Fatalf("escopo vazio deveria ver nada; viu %d (%v)", len(none), err)
	}
	// Pedir explicitamente o cliente alheio não fura a RLS.
	forced, _, err := e.repo.ListLogs(ctx, mine.Scope(), LogFilter{EntityType: entityType, ClientID: &other.ClientID}, 50, nil)
	if err != nil || len(forced) != 0 {
		t.Fatalf("filtro client_id alheio devolveu %d registros (%v)", len(forced), err)
	}
}

func TestActivityLogsFiltersAndStableCursor(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	entityType := uniqueName("ops-test-cursor")
	ctx := context.Background()

	// Mesma transação: todos com o mesmo occurred_at, o que obriga o desempate por id.
	err := e.database.InScope(ctx, f.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		for i := 0; i < 5; i++ {
			action := "ops_test.alpha"
			var actor *uuid.UUID
			if i >= 3 {
				action = "ops_other.beta"
				actor = &f.UserID
			}
			if err := LogTx(ctx, tx, Entry{ClientID: &f.ClientID, ActorUserID: actor, Action: action,
				EntityType: entityType, EntityID: "e" + string(rune('0'+i))}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("massa de teste falhou: %v", err)
	}
	filter := LogFilter{EntityType: entityType}

	seen := map[uuid.UUID]bool{}
	var order []ActivityLog
	first, next, err := e.repo.ListLogs(ctx, f.Scope(), filter, 2, nil)
	if err != nil || len(first) != 2 || next == "" {
		t.Fatalf("primeira página inesperada: %d itens, cursor %q (%v)", len(first), next, err)
	}
	order = append(order, first...)
	// Inserção entre páginas: o registro novo é mais recente e não pode deslocar as páginas seguintes.
	if err := logTx(e, f.Scope(), Entry{ClientID: &f.ClientID, Action: "ops_test.late", EntityType: entityType, EntityID: "tardio"}); err != nil {
		t.Fatal(err)
	}
	for next != "" {
		cur, err := decodeCursor(next)
		if err != nil {
			t.Fatalf("cursor devolvido não decodifica: %v", err)
		}
		var items []ActivityLog
		items, next, err = e.repo.ListLogs(ctx, f.Scope(), filter, 2, cur)
		if err != nil {
			t.Fatal(err)
		}
		order = append(order, items...)
	}
	if len(order) != 5 {
		t.Fatalf("paginação devolveu %d registros, esperava os 5 originais", len(order))
	}
	for i, l := range order {
		if seen[l.ID] {
			t.Fatalf("registro repetido entre páginas: %s", l.ID)
		}
		seen[l.ID] = true
		if *l.EntityID == "tardio" {
			t.Fatal("registro inserido depois apareceu em página posterior")
		}
		if i > 0 {
			prev := order[i-1]
			if l.OccurredAt.After(prev.OccurredAt) || (l.OccurredAt.Equal(prev.OccurredAt) && l.ID.String() >= prev.ID.String()) {
				t.Fatalf("ordem (occurred_at, id) decrescente violada na posição %d", i)
			}
		}
	}

	count := func(f2 LogFilter) int {
		f2.EntityType = entityType
		items, _, err := e.repo.ListLogs(ctx, f.Scope(), f2, 50, nil)
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	if n := count(LogFilter{ActionPrefix: "ops_test."}); n != 4 {
		t.Errorf("prefixo ops_test. deveria casar 4 registros, casou %d", n)
	}
	if n := count(LogFilter{ActionPrefix: "ops_other."}); n != 2 {
		t.Errorf("prefixo ops_other. deveria casar 2 registros, casou %d", n)
	}
	// O prefixo é literal: curingas de LIKE não têm efeito.
	if n := count(LogFilter{ActionPrefix: "ops%"}); n != 0 {
		t.Errorf("prefixo com %% casou %d registros", n)
	}
	if n := count(LogFilter{ActorUserID: &f.UserID}); n != 2 {
		t.Errorf("filtro por ator deveria casar 2, casou %d", n)
	}
	if n := count(LogFilter{EntityID: "e1"}); n != 1 {
		t.Errorf("filtro por entity_id deveria casar 1, casou %d", n)
	}
	if n := count(LogFilter{ClientID: &f.ClientID}); n != 6 {
		t.Errorf("filtro por client_id deveria casar 6, casou %d", n)
	}
	past := time.Now().Add(-time.Hour)
	future := time.Now().Add(time.Hour)
	if n := count(LogFilter{From: &past, To: &future}); n != 6 {
		t.Errorf("intervalo que contém os registros casou %d", n)
	}
	if n := count(LogFilter{From: &future}); n != 0 {
		t.Errorf("intervalo futuro casou %d", n)
	}
	if n := count(LogFilter{To: &past}); n != 0 {
		t.Errorf("intervalo passado casou %d", n)
	}
}

func TestActivityLogsAreAppendOnlyForApplicationRole(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	entityType := uniqueName("ops-test-append")
	if err := logTx(e, f.Scope(), Entry{ClientID: &f.ClientID, Action: "ops_test.append", EntityType: entityType}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	statements := map[string]string{
		"UPDATE":   `UPDATE activity_logs SET action = 'adulterado' WHERE entity_type = $1`,
		"DELETE":   `DELETE FROM activity_logs WHERE entity_type = $1`,
		"TRUNCATE": `TRUNCATE activity_logs`,
	}
	for name, statement := range statements {
		// Escopo irrestrito: o que barra é o privilégio revogado, não a RLS.
		err := e.database.InScope(ctx, f.Unrestricted(), func(ctx context.Context, tx pgx.Tx) error {
			var err error
			if name == "TRUNCATE" {
				_, err = tx.Exec(ctx, statement)
			} else {
				_, err = tx.Exec(ctx, statement, entityType)
			}
			if err == nil {
				// Nunca confirma: se o privilégio existisse, o teste não pode danificar a trilha compartilhada.
				return errors.New("comando aceito pelo papel de aplicação")
			}
			return err
		})
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%s em activity_logs deveria falhar com 42501 (privilégio insuficiente); veio %v", name, err)
		}
	}
	var action string
	if err := e.admin.QueryRow(ctx, `SELECT action FROM activity_logs WHERE entity_type = $1`, entityType).Scan(&action); err != nil {
		t.Fatalf("registro sumiu: %v", err)
	}
	if action != "ops_test.append" {
		t.Fatalf("registro foi alterado: %q", action)
	}
}

func TestActivityLogsHTTP(t *testing.T) {
	e := setup(t)
	mine := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)
	entityType := uniqueName("ops-test-http")
	if err := logTx(e, mine.Scope(), Entry{ClientID: &mine.ClientID, ActorUserID: &mine.UserID, Action: "ops_test.http",
		EntityType: entityType, EntityID: "a", After: map[string]any{"status": "ok", "secret": "x"}}); err != nil {
		t.Fatal(err)
	}
	if err := logTx(e, other.Scope(), Entry{ClientID: &other.ClientID, Action: "ops_test.http", EntityType: entityType, EntityID: "b"}); err != nil {
		t.Fatal(err)
	}
	var otherID uuid.UUID
	if err := e.admin.QueryRow(context.Background(),
		`SELECT id FROM activity_logs WHERE entity_type = $1 AND client_id = $2`, entityType, other.ClientID).Scan(&otherID); err != nil {
		t.Fatal(err)
	}

	denied := router(e.handler, principalFor(e, t, mine, false, "tasks.read"))
	if status, _ := call(t, denied, http.MethodGet, "/activity-logs", nil); status != http.StatusForbidden {
		t.Fatalf("sem logs.read deveria dar 403; deu %d", status)
	}

	engine := router(e.handler, principalFor(e, t, mine, false, "logs.read"))
	status, body := call(t, engine, http.MethodGet, "/activity-logs?entity_type="+entityType+"&action=ops_test.&date_from=2020-01-01", nil)
	if status != http.StatusOK {
		t.Fatalf("listagem deu %d: %s", status, body)
	}
	list := decode[struct {
		Data []map[string]any `json:"data"`
		Page httpx.Page       `json:"page"`
	}](t, body)
	if len(list.Data) != 1 || list.Page.HasMore {
		t.Fatalf("esperava 1 registro sem próxima página: %s", body)
	}
	item := list.Data[0]
	if item["actor_name"] != userName(t, e.admin, mine.UserID) || item["client_name"] == nil || item["has_details"] != true {
		t.Errorf("campos de exibição ausentes: %s", body)
	}
	if _, present := item["after"]; present {
		t.Errorf("a listagem não deveria trazer after: %s", body)
	}

	status, body = call(t, engine, http.MethodGet, "/activity-logs/"+item["id"].(string), nil)
	if status != http.StatusOK {
		t.Fatalf("detalhe deu %d: %s", status, body)
	}
	detail := decode[map[string]any](t, body)
	after, _ := detail["after"].(map[string]any)
	if after["status"] != "ok" || after["secret"] != nil || detail["before"] != nil {
		t.Errorf("detalhe inesperado: %s", body)
	}
	if _, present := detail["before"]; !present {
		t.Errorf("before deveria vir explicitamente como null: %s", body)
	}

	if status, _ := call(t, engine, http.MethodGet, "/activity-logs/"+otherID.String(), nil); status != http.StatusNotFound {
		t.Errorf("registro de outro cliente deveria dar 404; deu %d", status)
	}
	if status, _ := call(t, engine, http.MethodGet, "/activity-logs/nao-e-uuid", nil); status != http.StatusBadRequest {
		t.Errorf("identificador inválido deveria dar 400; deu %d", status)
	}
	for _, query := range []string{"?date_from=ontem", "?cursor=@@", "?limit=0", "?actor_user_id=x", "?date_from=2026-02-01&date_to=2026-01-01"} {
		if status, _ := call(t, engine, http.MethodGet, "/activity-logs"+query, nil); status != http.StatusUnprocessableEntity {
			t.Errorf("%s deveria dar 422; deu %d", query, status)
		}
	}
	// Coleção vazia é array, nunca null.
	_, body = call(t, engine, http.MethodGet, "/activity-logs?entity_type="+uniqueName("inexistente"), nil)
	if !strings.Contains(string(body), `"data":[]`) {
		t.Errorf("coleção vazia deveria ser []: %s", body)
	}
}
