package ops

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

func notify(e env, scope db.Scope, n Notification) error {
	return e.database.InScope(context.Background(), scope, func(ctx context.Context, tx pgx.Tx) error {
		return NotifyTx(ctx, tx, n)
	})
}

func notificationID(t *testing.T, admin *pgxpool.Pool, kind, title string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := admin.QueryRow(context.Background(),
		`SELECT id FROM notifications WHERE kind = $1 AND title = $2`, kind, title).Scan(&id); err != nil {
		t.Fatalf("notificação %q não encontrada: %v", title, err)
	}
	return id
}

func readAt(t *testing.T, admin *pgxpool.Pool, id uuid.UUID) *time.Time {
	t.Helper()
	var at *time.Time
	if err := admin.QueryRow(context.Background(), `SELECT read_at FROM notifications WHERE id = $1`, id).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

func TestNotifyTxValidates(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	kind := uniqueName("ops-test-notif")
	cases := map[string]Notification{
		"sem kind":             {ClientID: &f.ClientID, Title: "x"},
		"sem title":            {ClientID: &f.ClientID, Kind: kind, Title: "   "},
		"severidade inventada": {ClientID: &f.ClientID, Kind: kind, Title: "x", Severity: "urgent"},
	}
	for name, n := range cases {
		if err := notify(e, f.Scope(), n); err == nil {
			t.Errorf("%s: NotifyTx deveria recusar", name)
		}
	}
	var count int
	if err := e.admin.QueryRow(context.Background(), `SELECT count(*) FROM notifications WHERE client_id = $1`, f.ClientID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("notificação inválida foi gravada (%d)", count)
	}

	// Severidade vazia assume info; campos opcionais vazios viram NULL.
	if err := notify(e, f.Scope(), Notification{ClientID: &f.ClientID, UserID: &f.UserID, Kind: kind, Title: "Padrão"}); err != nil {
		t.Fatalf("notificação mínima falhou: %v", err)
	}
	items, _, unread, err := e.repo.ListNotifications(context.Background(), f.Scope(), NotificationFilter{}, 10, nil)
	if err != nil || len(items) != 1 || unread != 1 {
		t.Fatalf("esperava 1 notificação não lida: %d, %d (%v)", len(items), unread, err)
	}
	if n := items[0]; n.Severity != "info" || n.Link != nil || n.EntityType != nil || n.EntityID != nil || n.Body != "" || n.ReadAt != nil {
		t.Errorf("notificação mínima inesperada: %+v", n)
	}
}

func TestNotificationsVisibilityAndReadState(t *testing.T) {
	e := setup(t)
	mine := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)
	kind := uniqueName("ops-test-notif")
	t.Cleanup(func() { adminExec(t, e.admin, `DELETE FROM notifications WHERE kind = $1`, kind) })
	ctx := context.Background()
	all := mine.Unrestricted()

	emit := func(scope db.Scope, client, user *uuid.UUID, title, severity string) error {
		return notify(e, scope, Notification{ClientID: client, UserID: user, Kind: kind, Severity: severity, Title: title,
			Body: "corpo", Link: "/importacoes/1", EntityType: "ingestion", EntityID: "1"})
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("emissão falhou: %v", err)
		}
	}
	must(emit(mine.Scope(), &mine.ClientID, &mine.UserID, "pessoal", "warning"))
	must(emit(mine.Scope(), &mine.ClientID, nil, "coletiva do cliente", "info"))
	must(emit(all, &other.ClientID, &other.UserID, "pessoal de outro cliente", "critical"))
	must(emit(all, nil, nil, "coletiva da instância", "info"))
	must(emit(all, &mine.ClientID, &other.UserID, "pessoal de colega no meu cliente", "info"))
	must(emit(all, &other.ClientID, &mine.UserID, "pessoal em cliente fora da carteira", "critical"))
	// Escopo restrito não emite notificação para cliente fora da carteira.
	if err := emit(mine.Scope(), &other.ClientID, nil, "forjada", "info"); err == nil {
		t.Fatal("escopo restrito emitiu notificação para outro cliente")
	}

	items, _, unread, err := e.repo.ListNotifications(ctx, mine.Scope(), NotificationFilter{}, 50, nil)
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]NotificationItem{}
	for _, n := range items {
		titles[n.Title] = n
	}
	want := []string{"pessoal", "coletiva do cliente"}
	if len(items) != len(want) || unread != len(want) {
		t.Fatalf("carteira restrita deveria ver %d notificações; viu %d (não lidas: %d): %v", len(want), len(items), unread, titles)
	}
	for _, title := range want {
		if _, ok := titles[title]; !ok {
			t.Errorf("notificação %q deveria estar visível", title)
		}
	}
	if n := titles["pessoal"]; n.ClientName == nil || n.Link == nil || *n.Link != "/importacoes/1" || n.Severity != "warning" {
		t.Errorf("campos da notificação inesperados: %+v", n)
	}
	// Pessoal, mas de cliente fora da carteira: a política recusaria marcá-la como lida, então não é listada.
	if _, ok := titles["pessoal em cliente fora da carteira"]; ok {
		t.Error("notificação de cliente fora da carteira foi listada")
	}

	// Filtros; o total de não lidas ignora o filtro.
	warning, _, unread, err := e.repo.ListNotifications(ctx, mine.Scope(), NotificationFilter{Severity: "warning"}, 50, nil)
	if err != nil || len(warning) != 1 || unread != 2 {
		t.Fatalf("filtro de severidade: %d itens, %d não lidas (%v)", len(warning), unread, err)
	}

	// Escopo irrestrito também enxerga a coletiva da instância, mas não a pessoal de terceiros.
	unrestricted, _, _, err := e.repo.ListNotifications(ctx, all, NotificationFilter{}, 200, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, n := range unrestricted {
		if n.Kind == kind {
			seen[n.Title] = true
		}
	}
	if !seen["coletiva da instância"] || !seen["pessoal em cliente fora da carteira"] ||
		seen["pessoal de outro cliente"] || seen["pessoal de colega no meu cliente"] {
		t.Errorf("visão do escopo irrestrito inesperada: %v", seen)
	}

	personal := notificationID(t, e.admin, kind, "pessoal")
	colleague := notificationID(t, e.admin, kind, "pessoal de colega no meu cliente")
	foreign := notificationID(t, e.admin, kind, "pessoal de outro cliente")
	instance := notificationID(t, e.admin, kind, "coletiva da instância")
	outside := notificationID(t, e.admin, kind, "pessoal em cliente fora da carteira")

	marked, err := e.repo.MarkNotificationRead(ctx, mine.Scope(), personal)
	if err != nil || marked.ReadAt == nil {
		t.Fatalf("marcação como lida falhou: %v", err)
	}
	firstRead := *marked.ReadAt
	again, err := e.repo.MarkNotificationRead(ctx, mine.Scope(), personal)
	if err != nil || again.ReadAt == nil || !again.ReadAt.Equal(firstRead) {
		t.Fatalf("marcar de novo deveria preservar o instante da primeira leitura: %v", err)
	}
	for name, id := range map[string]uuid.UUID{"de colega": colleague, "de outro cliente": foreign, "da instância": instance, "fora da carteira": outside, "inexistente": uuid.New()} {
		if _, err := e.repo.MarkNotificationRead(ctx, mine.Scope(), id); !errors.Is(err, ErrNotFound) {
			t.Errorf("marcar notificação %s deveria dar ErrNotFound: %v", name, err)
		}
	}
	for name, id := range map[string]uuid.UUID{"de colega": colleague, "de outro cliente": foreign, "da instância": instance, "fora da carteira": outside} {
		if readAt(t, e.admin, id) != nil {
			t.Errorf("notificação %s foi marcada como lida por terceiro", name)
		}
	}

	onlyUnread, _, unread, err := e.repo.ListNotifications(ctx, mine.Scope(), NotificationFilter{UnreadOnly: true}, 50, nil)
	if err != nil || len(onlyUnread) != 1 || unread != 1 {
		t.Fatalf("após uma leitura deveria restar 1 não lida: %d, %d (%v)", len(onlyUnread), unread, err)
	}

	updated, err := e.repo.MarkAllNotificationsRead(ctx, mine.Scope())
	if err != nil || updated != 1 {
		t.Fatalf("read-all deveria marcar 1; marcou %d (%v)", updated, err)
	}
	if got := readAt(t, e.admin, personal); got == nil || !got.Equal(firstRead) {
		t.Error("read-all alterou o instante de leitura de notificação já lida")
	}
	for name, id := range map[string]uuid.UUID{"de colega": colleague, "de outro cliente": foreign, "da instância": instance, "fora da carteira": outside} {
		if readAt(t, e.admin, id) != nil {
			t.Errorf("read-all marcou notificação %s", name)
		}
	}
	_, _, unread, err = e.repo.ListNotifications(ctx, mine.Scope(), NotificationFilter{}, 50, nil)
	if err != nil || unread != 0 {
		t.Fatalf("após read-all não deveria restar não lida: %d (%v)", unread, err)
	}

	// Com escopo irrestrito, o mesmo usuário lê e marca a notificação do cliente que a carteira não cobria.
	if _, err := e.repo.MarkNotificationRead(ctx, all, outside); err != nil {
		t.Fatalf("escopo irrestrito não marcou a própria notificação: %v", err)
	}
	if readAt(t, e.admin, outside) == nil {
		t.Error("notificação não ficou marcada como lida")
	}
}

func TestNotificationsHTTPAndCursor(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	kind := uniqueName("ops-test-notif")
	ctx := context.Background()

	// Mesma transação: created_at idêntico, desempate por id.
	err := e.database.InScope(ctx, f.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		for i := 0; i < 5; i++ {
			severity := "info"
			if i == 0 {
				severity = "critical"
			}
			if err := NotifyTx(ctx, tx, Notification{ClientID: &f.ClientID, UserID: &f.UserID, Kind: kind,
				Severity: severity, Title: "n" + string(rune('0'+i))}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	type response struct {
		Data []NotificationItem `json:"data"`
		Page struct {
			NextCursor string `json:"next_cursor"`
			HasMore    bool   `json:"has_more"`
		} `json:"page"`
		Meta struct {
			UnreadCount *int `json:"unread_count"`
		} `json:"meta"`
	}
	// Sem nenhuma permissão RBAC: as notificações próprias são de todo usuário autenticado.
	engine := router(e.handler, principalFor(e, t, f, false))

	seen := map[uuid.UUID]bool{}
	path := "/notifications?limit=2"
	pages := 0
	for {
		status, body := call(t, engine, http.MethodGet, path, nil)
		if status != http.StatusOK {
			t.Fatalf("listagem deu %d: %s", status, body)
		}
		page := decode[response](t, body)
		// A notificação que chega depois da primeira página entra na contagem, mas não nas páginas.
		wantUnread := 5
		if pages > 0 {
			wantUnread = 6
		}
		if page.Meta.UnreadCount == nil || *page.Meta.UnreadCount != wantUnread {
			t.Fatalf("meta.unread_count deveria ser %d: %s", wantUnread, body)
		}
		for _, n := range page.Data {
			if seen[n.ID] {
				t.Fatalf("notificação repetida entre páginas: %s", n.ID)
			}
			seen[n.ID] = true
		}
		pages++
		if pages == 1 {
			// Chegada de notificação nova entre páginas não desloca as seguintes.
			if err := notify(e, f.Scope(), Notification{ClientID: &f.ClientID, UserID: &f.UserID, Kind: kind, Title: "tardia"}); err != nil {
				t.Fatal(err)
			}
		}
		if !page.Page.HasMore {
			break
		}
		path = "/notifications?limit=2&cursor=" + page.Page.NextCursor
	}
	if len(seen) != 5 || pages != 3 {
		t.Fatalf("paginação deveria entregar as 5 originais em 3 páginas; entregou %d em %d", len(seen), pages)
	}

	status, body := call(t, engine, http.MethodGet, "/notifications?severity=critical&unread=true", nil)
	if page := decode[response](t, body); status != http.StatusOK || len(page.Data) != 1 || *page.Meta.UnreadCount != 6 {
		t.Fatalf("filtro combinado inesperado: %d %s", status, body)
	}
	for _, query := range []string{"?severity=grave", "?unread=sim", "?cursor=!!"} {
		if status, _ := call(t, engine, http.MethodGet, "/notifications"+query, nil); status != http.StatusUnprocessableEntity {
			t.Errorf("%s deveria dar 422; deu %d", query, status)
		}
	}

	var one uuid.UUID
	for id := range seen {
		one = id
		break
	}
	status, body = call(t, engine, http.MethodPost, "/notifications/"+one.String()+"/read", nil)
	if item := decode[NotificationItem](t, body); status != http.StatusOK || item.ReadAt == nil || item.ID != one {
		t.Fatalf("leitura deu %d: %s", status, body)
	}
	if status, _ := call(t, engine, http.MethodPost, "/notifications/"+uuid.NewString()+"/read", nil); status != http.StatusNotFound {
		t.Errorf("leitura de inexistente deveria dar 404; deu %d", status)
	}
	// read-all não pode ser capturada por /:id/read.
	status, body = call(t, engine, http.MethodPost, "/notifications/read-all", nil)
	if result := decode[map[string]int](t, body); status != http.StatusOK || result["updated"] != 5 {
		t.Fatalf("read-all deu %d: %s", status, body)
	}
	_, body = call(t, engine, http.MethodGet, "/notifications?unread=true", nil)
	if page := decode[response](t, body); len(page.Data) != 0 || *page.Meta.UnreadCount != 0 || string(body[:9]) != `{"data":[` {
		t.Fatalf("após read-all a lista de não lidas deveria ser vazia: %s", body)
	}
}
