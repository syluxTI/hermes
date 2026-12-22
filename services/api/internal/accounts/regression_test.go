package accounts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// B9: a criação de conta trava a empresa pai. Uma exclusão lógica da empresa em andamento é
// esperada, e a conta não nasce sob uma empresa excluída.
func TestAccountCreationWaitsForConcurrentCompanyDeletion(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	ctx := context.Background()
	var companyID string
	if err := admin.QueryRow(ctx, `INSERT INTO companies (client_id, legal_name, tax_id) VALUES ($1, 'Empresa a Excluir', $2) RETURNING id::text`,
		fixture.ClientID, dbtest.UniqueTaxID()).Scan(&companyID); err != nil {
		t.Fatal(err)
	}

	deletion, err := admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = deletion.Rollback(context.Background()) }()
	if _, err := deletion.Exec(ctx, `UPDATE companies SET deleted_at = now() WHERE id = $1`, companyID); err != nil {
		t.Fatal(err)
	}

	api := router(NewRepository(database), testCipher(t), restricted(fixture))
	payload := basePayload(fixture)
	payload["company_id"] = companyID
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- call(t, api, http.MethodPost, "/financial-accounts", payload) }()
	select {
	case response := <-done:
		t.Fatalf("a criação não esperou a exclusão em andamento da empresa: %d %s", response.Code, response.Body.String())
	case <-time.After(500 * time.Millisecond):
	}
	if err := deletion.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case response := <-done:
		if response.Code != http.StatusUnprocessableEntity {
			t.Fatalf("empresa excluída deveria ser recusada com 422: %d %s", response.Code, response.Body.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a criação não terminou depois da exclusão da empresa")
	}
	var accounts int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM financial_accounts WHERE company_id = $1`, companyID).Scan(&accounts); err != nil {
		t.Fatal(err)
	}
	if accounts != 0 {
		t.Fatalf("conta criada sob empresa excluída: %d", accounts)
	}
}
