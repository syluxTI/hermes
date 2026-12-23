package ledger

import (
	"testing"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// M3: a conta de um lançamento manual tem de ser da mesma empresa e da mesma moeda do lançamento,
// na criação e na alteração. Antes bastava ser do mesmo cliente.
func TestManualTransactionAccountMustMatchCompanyAndCurrency(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	actor := Actor{UserID: e.fx.UserID, FullName: "Analista de Teste"}

	otherCompany := e.insert(`INSERT INTO companies (client_id, legal_name, tax_id) VALUES ($1, 'Outra Empresa', $2) RETURNING id`,
		e.fx.ClientID, dbtest.UniqueTaxID())
	otherCompanyAccount := e.insert(`INSERT INTO financial_accounts (client_id, company_id, kind, display_name, institution_name)
		VALUES ($1, $2, 'bank_account', 'Conta da outra empresa', 'Banco Teste') RETURNING id`, e.fx.ClientID, otherCompany)
	dollarAccount := e.insert(`INSERT INTO financial_accounts (client_id, company_id, kind, display_name, institution_name, currency)
		VALUES ($1, $2, 'bank_account', 'Conta em dólar', 'Banco Teste', 'USD') RETURNING id`, e.fx.ClientID, e.fx.CompanyID)

	create := func(account uuid.UUID) (*Transaction, error) {
		in, err := ParseManualTransaction(manualBody(e.fx.CompanyID, map[string]any{"financial_account_id": account.String()}))
		if err != nil {
			t.Fatal(err)
		}
		created, _, err := e.repo.CreateManualTransaction(ctx, e.fx.Scope(), actor, "chave-"+uuid.NewString(), in, "req")
		return created, err
	}
	if _, err := create(otherCompanyAccount); err == nil || fieldCodes(t, err)["financial_account_id"] != "company_mismatch" {
		t.Fatalf("conta de outra empresa na criação: %v", err)
	}
	if _, err := create(dollarAccount); err == nil || fieldCodes(t, err)["financial_account_id"] != "currency_mismatch" {
		t.Fatalf("conta de outra moeda na criação: %v", err)
	}
	created, err := create(e.fx.AccountID)
	if err != nil {
		t.Fatalf("conta da própria empresa e moeda recusada: %v", err)
	}
	var count int
	if err := e.admin.QueryRow(ctx, `SELECT count(*) FROM transactions WHERE client_id = $1`, e.fx.ClientID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("lançamentos gravados: %d", count)
	}

	patch := func(account uuid.UUID) error {
		p, err := ParseTransactionPatch([]byte(`{"financial_account_id":"` + account.String() + `","reason":"troca de conta"}`))
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.repo.UpdateTransaction(ctx, e.fx.Scope(), created.ID, p, "req")
		return err
	}
	if err := patch(otherCompanyAccount); err == nil || fieldCodes(t, err)["financial_account_id"] != "company_mismatch" {
		t.Fatalf("conta de outra empresa na alteração: %v", err)
	}
	if err := patch(dollarAccount); err == nil || fieldCodes(t, err)["financial_account_id"] != "currency_mismatch" {
		t.Fatalf("conta de outra moeda na alteração: %v", err)
	}
	var account *uuid.UUID
	if err := e.admin.QueryRow(ctx, `SELECT financial_account_id FROM transactions WHERE id = $1`, created.ID).Scan(&account); err != nil {
		t.Fatal(err)
	}
	if account == nil || *account != e.fx.AccountID {
		t.Fatalf("a conta do lançamento mudou apesar da recusa: %v", account)
	}
}
