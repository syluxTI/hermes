package tenancy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// B11: onboarded_at é preenchido na primeira vez que o cliente fica ativo, por qualquer caminho —
// inclusive passando por "suspended" — e não muda nas ativações seguintes.
func TestOnboardedAtIsSetOnFirstActivationByAnyPath(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	repo := NewRepository(database)
	ctx := context.Background()
	actor := Actor{UserID: &fixture.UserID}

	client, err := repo.CreateClient(ctx, fixture.Unrestricted(), ClientInput{LegalName: "Cliente em Implantação",
		TaxID: dbtest.UniqueTaxID()}, actor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dbtest.Purge(t, admin, client.ID) })
	if client.Status != "onboarding" || client.OnboardedAt != nil {
		t.Fatalf("cliente recém-criado: %+v", client)
	}
	setStatus := func(status string) *Client {
		t.Helper()
		updated, err := repo.UpdateClient(ctx, fixture.Unrestricted(), client.ID, actor, func(c *Client) error {
			c.Status = status
			return nil
		})
		if err != nil {
			t.Fatalf("mudança para %s: %v", status, err)
		}
		return updated
	}
	if suspended := setStatus("suspended"); suspended.OnboardedAt != nil {
		t.Fatalf("cliente suspenso antes de ativar não foi implantado: %v", suspended.OnboardedAt)
	}
	active := setStatus("active")
	if active.OnboardedAt == nil {
		t.Fatal("onboarded_at deveria ser preenchido na primeira ativação, mesmo vindo de suspended")
	}
	setStatus("suspended")
	if again := setStatus("active"); again.OnboardedAt == nil || !again.OnboardedAt.Equal(*active.OnboardedAt) {
		t.Fatalf("onboarded_at mudou na reativação: %v → %v", active.OnboardedAt, again.OnboardedAt)
	}
}

// B9: a criação de empresa trava o cliente pai. Uma exclusão lógica do cliente em andamento é
// esperada, e a empresa não nasce sob um cliente excluído.
func TestCompanyCreationWaitsForConcurrentClientDeletion(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	repo := NewRepository(database)
	ctx := context.Background()
	client, err := repo.CreateClient(ctx, fixture.Unrestricted(), ClientInput{LegalName: "Cliente a Excluir",
		TaxID: dbtest.UniqueTaxID()}, Actor{UserID: &fixture.UserID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dbtest.Purge(t, admin, client.ID) })

	deletion, err := admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = deletion.Rollback(context.Background()) }()
	if _, err := deletion.Exec(ctx, `UPDATE clients SET deleted_at = now() WHERE id = $1`, client.ID); err != nil {
		t.Fatal(err)
	}

	api := router(repo, unrestricted(fixture))
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- call(t, api, http.MethodPost, "/clients/"+client.ID.String()+"/companies", map[string]any{
			"legal_name": "Empresa Órfã LTDA", "tax_id": randomCNPJ(t, true),
		})
	}()
	select {
	case response := <-done:
		t.Fatalf("a criação não esperou a exclusão em andamento do cliente: %d %s", response.Code, response.Body.String())
	case <-time.After(500 * time.Millisecond):
	}
	if err := deletion.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case response := <-done:
		expectStatus(t, response, http.StatusNotFound)
	case <-time.After(10 * time.Second):
		t.Fatal("a criação não terminou depois da exclusão do cliente")
	}
	var companies int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM companies WHERE client_id = $1`, client.ID).Scan(&companies); err != nil {
		t.Fatal(err)
	}
	if companies != 0 {
		t.Fatalf("empresa criada sob cliente excluído: %d", companies)
	}
}
