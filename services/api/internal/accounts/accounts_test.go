package accounts

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

var allPermissions = []string{"accounts.read", "accounts.write"}

func testCipher(t *testing.T) *crypto.Cipher {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("aleatoriedade indisponível: %v", err)
	}
	cipher, err := crypto.NewCipher(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatalf("cifra de teste inválida: %v", err)
	}
	return cipher
}

// router monta as rotas reais com um principal injetado no lugar do middleware de autenticação.
func router(repo *Repository, cipher *crypto.Cipher, principal *identity.Principal) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(httpx.RequestIDMiddleware(), func(c *gin.Context) {
		c.Set("principal", principal)
		c.Next()
	})
	NewHandler(repo, cipher).Register(engine.Group("/api/v1"))
	return engine
}

func restricted(f dbtest.Fixture, permissions ...string) *identity.Principal {
	if permissions == nil {
		permissions = allPermissions
	}
	return &identity.Principal{UserID: f.UserID, Status: "active", Permissions: permissions,
		ClientIDs: []uuid.UUID{f.ClientID}}
}

func unrestricted(f dbtest.Fixture) *identity.Principal {
	return &identity.Principal{UserID: f.UserID, Status: "active", Permissions: allPermissions, Unscoped: true}
}

func call(t *testing.T, engine *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	switch value := body.(type) {
	case nil:
	case string:
		raw = []byte(value)
	default:
		var err error
		if raw, err = json.Marshal(value); err != nil {
			t.Fatalf("corpo não serializável: %v", err)
		}
	}
	request := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(raw))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func expectStatus(t *testing.T, recorder *httptest.ResponseRecorder, want int) {
	t.Helper()
	if recorder.Code != want {
		t.Fatalf("status %d, esperado %d; corpo: %s", recorder.Code, want, recorder.Body.String())
	}
}

func decode[T any](t *testing.T, recorder *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(recorder.Body.Bytes(), &out); err != nil {
		t.Fatalf("resposta não é JSON válido: %v; corpo: %s", err, recorder.Body.String())
	}
	return out
}

func hasField(problem httpx.Problem, field string) bool {
	for _, item := range problem.Errors {
		if item.Field == field {
			return true
		}
	}
	return false
}

// trail devolve a trilha da conta inteira como texto, para procurar vazamento do número em claro.
func trail(t *testing.T, admin *pgxpool.Pool, id uuid.UUID) (actions []string, text string) {
	t.Helper()
	rows, err := admin.Query(context.Background(),
		`SELECT action, to_jsonb(l)::text FROM activity_logs l
		  WHERE entity_type = 'financial_account' AND entity_id = $1 ORDER BY occurred_at, id`, id.String())
	if err != nil {
		t.Fatalf("leitura da trilha falhou: %v", err)
	}
	defer rows.Close()
	var all strings.Builder
	for rows.Next() {
		var action, row string
		if err := rows.Scan(&action, &row); err != nil {
			t.Fatalf("leitura da trilha falhou: %v", err)
		}
		actions = append(actions, action)
		all.WriteString(row)
	}
	return actions, all.String()
}

func basePayload(f dbtest.Fixture) map[string]any {
	return map[string]any{
		"company_id":       f.CompanyID.String(),
		"kind":             "bank_account",
		"display_name":     "Conta Movimento",
		"institution_name": "Banco de Teste S.A.",
	}
}

func TestAccountNumberNeverLeaves(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	cipher := testCipher(t)
	api := router(NewRepository(database), cipher, restricted(fixture))
	ctx := context.Background()

	const first, second = "0098765-4", "55512399X"
	payload := basePayload(fixture)
	payload["account_number"] = "  " + first + " "
	payload["institution_code"] = "001"
	payload["branch"] = "1234-5"
	created := call(t, api, http.MethodPost, "/financial-accounts", payload)
	expectStatus(t, created, http.StatusCreated)
	account := decode[Account](t, created)
	if account.AccountNumberMasked == nil || *account.AccountNumberMasked != "*****65-4" {
		t.Fatalf("máscara inesperada: %v", account.AccountNumberMasked)
	}
	if account.ClientID != fixture.ClientID || account.Currency != "BRL" || account.Status != "active" ||
		account.OpeningBalance != nil || account.OpeningBalanceDate != nil || account.CompanyName == "" {
		t.Fatalf("conta criada com dados inesperados: %s", created.Body.String())
	}

	path := "/financial-accounts/" + account.ID.String()
	responses := []*httptest.ResponseRecorder{
		created,
		call(t, api, http.MethodGet, path, nil),
		call(t, api, http.MethodGet, "/financial-accounts?limit=200", nil),
		call(t, api, http.MethodPatch, path, map[string]any{"account_number": second, "display_name": "Conta Renomeada"}),
		call(t, api, http.MethodGet, path, nil),
		// Erros de validação e de formato também não podem ecoar o número recebido.
		call(t, api, http.MethodPatch, path, map[string]any{"account_number": second + "#" + first}),
		call(t, api, http.MethodPatch, path, `{"account_number": "`+first+`", "opening_balance": 12}`),
		call(t, api, http.MethodPost, "/financial-accounts", `{"account_number": "`+first+`", "kind": "x"`),
	}
	for i, response := range responses {
		for _, secret := range []string{first, second, "0098765", "555123"} {
			if strings.Contains(response.Body.String(), secret) {
				t.Fatalf("resposta %d expôs o número da conta em claro: %s", i, response.Body.String())
			}
		}
	}
	expectStatus(t, responses[3], http.StatusOK)
	expectStatus(t, responses[5], http.StatusUnprocessableEntity)
	expectStatus(t, responses[6], http.StatusBadRequest)
	expectStatus(t, responses[7], http.StatusBadRequest)
	if masked := decode[Account](t, responses[4]).AccountNumberMasked; masked == nil || *masked != "*****399X" {
		t.Fatalf("máscara após a troca inesperada: %v", masked)
	}

	var masked string
	var encrypted []byte
	if err := admin.QueryRow(ctx,
		`SELECT account_number_masked, account_number_encrypted FROM financial_accounts WHERE id = $1`, account.ID).
		Scan(&masked, &encrypted); err != nil {
		t.Fatalf("leitura administrativa falhou: %v", err)
	}
	if bytes.Contains(encrypted, []byte(second)) {
		t.Fatal("o número foi gravado em claro na coluna cifrada")
	}
	plain, err := cipher.Open(encrypted)
	if err != nil || string(plain) != second {
		t.Fatalf("o valor cifrado não corresponde ao número informado (err=%v)", err)
	}

	actions, text := trail(t, admin, account.ID)
	if len(actions) != 2 || actions[0] != "financial_accounts.created" || actions[1] != "financial_accounts.updated" {
		t.Fatalf("trilha inesperada: %v", actions)
	}
	for _, secret := range []string{first, second, "0098765", "555123"} {
		if strings.Contains(text, secret) {
			t.Fatalf("a trilha expôs o número da conta em claro: %s", text)
		}
	}
	if !strings.Contains(text, "*****65-4") || !strings.Contains(text, "*****399X") || !strings.Contains(text, `"request_id"`) {
		t.Fatalf("a trilha deveria registrar o número mascarado antes e depois: %s", text)
	}

	// Remover o número limpa os dois campos (a restrição do banco exige o par).
	cleared := call(t, api, http.MethodPatch, path, map[string]any{"account_number": nil})
	expectStatus(t, cleared, http.StatusOK)
	if decode[Account](t, cleared).AccountNumberMasked != nil {
		t.Fatalf("número deveria ter sido removido: %s", cleared.Body.String())
	}
}

func TestMaskAccountNumber(t *testing.T) {
	cases := map[string]string{
		"":     "",
		"1":    "*",
		"1234": "****",
		// B8: nunca mais que metade dos dígitos, e no máximo os 4 últimos caracteres.
		"12345":     "***45",
		"12-34":     "*****",
		"123456":    "***456",
		"1234567":   "****567",
		"12345678":  "****5678",
		"12345-6":   "***45-6",
		"000123456": "*****3456",
		"0001234-X": "*****34-X",
	}
	for input, want := range cases {
		if got := MaskAccountNumber(input); got != want {
			t.Errorf("MaskAccountNumber(%q) = %q, esperado %q", input, got, want)
		}
	}
}

func TestAccountValidation(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	other := dbtest.NewFixture(t, admin)
	api := router(NewRepository(database), testCipher(t), restricted(fixture))

	with := func(extra map[string]any) map[string]any {
		payload := basePayload(fixture)
		for key, value := range extra {
			payload[key] = value
		}
		return payload
	}

	invalid := []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"saldo sem data", with(map[string]any{"opening_balance": "10.00"}), "opening_balance_date"},
		{"data sem saldo", with(map[string]any{"opening_balance_date": "2026-01-01"}), "opening_balance"},
		{"saldo com vírgula", with(map[string]any{"opening_balance": "10,00", "opening_balance_date": "2026-01-01"}), "opening_balance"},
		{"saldo com 7 casas", with(map[string]any{"opening_balance": "1.0000001", "opening_balance_date": "2026-01-01"}), "opening_balance"},
		{"saldo em notação científica", with(map[string]any{"opening_balance": "1e3", "opening_balance_date": "2026-01-01"}), "opening_balance"},
		{"data inexistente", with(map[string]any{"opening_balance": "1", "opening_balance_date": "2026-02-30"}), "opening_balance_date"},
		{"moeda inexistente", with(map[string]any{"currency": "ZZZ"}), "currency"},
		{"moeda malformada", with(map[string]any{"currency": "REAL"}), "currency"},
		{"tipo inválido", with(map[string]any{"kind": "poupanca"}), "kind"},
		{"status inválido", with(map[string]any{"status": "archived"}), "status"},
		{"sem nome", with(map[string]any{"display_name": "  "}), "display_name"},
		{"sem instituição", with(map[string]any{"institution_name": ""}), "institution_name"},
		{"empresa ausente", with(map[string]any{"company_id": ""}), "company_id"},
		{"empresa inexistente", with(map[string]any{"company_id": uuid.NewString()}), "company_id"},
		{"empresa de outro cliente", with(map[string]any{"company_id": other.CompanyID.String()}), "company_id"},
	}
	for _, item := range invalid {
		response := call(t, api, http.MethodPost, "/financial-accounts", item.body)
		if response.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d, esperado 422; corpo: %s", item.name, response.Code, response.Body.String())
			continue
		}
		if !hasField(decode[httpx.Problem](t, response), item.field) {
			t.Errorf("%s: erro sem o campo %s: %s", item.name, item.field, response.Body.String())
		}
	}

	// client_id do corpo é ignorado: o cliente é sempre o da empresa.
	created := call(t, api, http.MethodPost, "/financial-accounts", with(map[string]any{
		"client_id": other.ClientID.String(), "currency": "usd", "kind": "wallet",
		"opening_balance": "-1500.5", "opening_balance_date": "2026-01-31",
	}))
	expectStatus(t, created, http.StatusCreated)
	account := decode[Account](t, created)
	if account.ClientID != fixture.ClientID || account.Currency != "USD" || account.AccountNumberMasked != nil ||
		account.OpeningBalance == nil || *account.OpeningBalance != "-1500.500000" || *account.OpeningBalanceDate != "2026-01-31" {
		t.Fatalf("conta criada com dados inesperados: %s", created.Body.String())
	}

	path := "/financial-accounts/" + account.ID.String()
	half := call(t, api, http.MethodPatch, path, map[string]any{"opening_balance": nil})
	expectStatus(t, half, http.StatusUnprocessableEntity)
	both := call(t, api, http.MethodPatch, path, map[string]any{"opening_balance": nil, "opening_balance_date": nil})
	expectStatus(t, both, http.StatusOK)
	if after := decode[Account](t, both); after.OpeningBalance != nil || after.OpeningBalanceDate != nil {
		t.Fatalf("saldo inicial deveria ter voltado a desconhecido (null): %s", both.Body.String())
	}
	edge := call(t, api, http.MethodPatch, path, map[string]any{
		"opening_balance": "99999999999999.999999", "opening_balance_date": "2025-12-31"})
	expectStatus(t, edge, http.StatusOK)
	if got := decode[Account](t, edge).OpeningBalance; got == nil || *got != "99999999999999.999999" {
		t.Fatalf("precisão decimal perdida no valor de borda: %v", got)
	}
	if !strings.Contains(edge.Body.String(), `"opening_balance":"99999999999999.999999"`) {
		t.Fatalf("dinheiro deve trafegar como string: %s", edge.Body.String())
	}
}

func TestRestrictedScopeCannotSeeOrChangeOtherClientAccount(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	own := dbtest.NewFixture(t, admin)
	other := dbtest.NewFixture(t, admin)
	repo := NewRepository(database)
	cipher := testCipher(t)
	api := router(repo, cipher, restricted(own))
	path := "/financial-accounts/" + other.AccountID.String()

	expectStatus(t, call(t, api, http.MethodGet, path, nil), http.StatusNotFound)
	expectStatus(t, call(t, api, http.MethodPatch, path, map[string]any{"display_name": "Invasão"}), http.StatusNotFound)
	expectStatus(t, call(t, api, http.MethodDelete, path, nil), http.StatusNotFound)

	var name string
	var deleted bool
	if err := admin.QueryRow(context.Background(),
		`SELECT display_name, deleted_at IS NOT NULL FROM financial_accounts WHERE id = $1`, other.AccountID).
		Scan(&name, &deleted); err != nil {
		t.Fatalf("leitura administrativa falhou: %v", err)
	}
	if name == "Invasão" || deleted {
		t.Fatalf("conta de outro cliente foi alterada: nome=%q excluída=%v", name, deleted)
	}

	type page struct {
		Data []Account `json:"data"`
	}
	listed := decode[page](t, call(t, api, http.MethodGet, "/financial-accounts", nil))
	if len(listed.Data) != 1 || listed.Data[0].ID != own.AccountID {
		t.Fatalf("lista do escopo restrito deveria ter só a própria conta: %+v", listed.Data)
	}
	for _, query := range []string{"client_id=" + other.ClientID.String(), "company_id=" + other.CompanyID.String()} {
		response := call(t, api, http.MethodGet, "/financial-accounts?"+query, nil)
		expectStatus(t, response, http.StatusOK)
		if !strings.Contains(response.Body.String(), `"data":[]`) {
			t.Fatalf("filtro fora do escopo deve devolver data vazio, nunca null: %s", response.Body.String())
		}
	}

	// Mover a própria conta para a empresa de outro cliente é recusado como validação, não como erro interno.
	moved := call(t, api, http.MethodPatch, "/financial-accounts/"+own.AccountID.String(),
		map[string]any{"company_id": other.CompanyID.String()})
	expectStatus(t, moved, http.StatusUnprocessableEntity)
	global := router(repo, cipher, unrestricted(own))
	crossed := call(t, global, http.MethodPatch, "/financial-accounts/"+own.AccountID.String(),
		map[string]any{"company_id": other.CompanyID.String()})
	expectStatus(t, crossed, http.StatusUnprocessableEntity)
	if !hasField(decode[httpx.Problem](t, crossed), "company_id") {
		t.Fatalf("erro deveria apontar company_id: %s", crossed.Body.String())
	}

	readOnly := router(repo, cipher, restricted(own, "accounts.read"))
	expectStatus(t, call(t, readOnly, http.MethodPost, "/financial-accounts", basePayload(own)), http.StatusForbidden)
	expectStatus(t, call(t, readOnly, http.MethodDelete, "/financial-accounts/"+own.AccountID.String(), nil), http.StatusForbidden)
	none := router(repo, cipher, restricted(own, "clients.read"))
	expectStatus(t, call(t, none, http.MethodGet, "/financial-accounts", nil), http.StatusForbidden)
}

func TestCompositeForeignKeyRejectsCompanyOfAnotherClient(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	own := dbtest.NewFixture(t, admin)
	other := dbtest.NewFixture(t, admin)

	// Mesmo sem restrição de carteira e sem passar pelo repositório, o banco recusa o par cruzado.
	err := database.InScope(context.Background(), db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO financial_accounts (client_id, company_id, kind, display_name, institution_name)
			 VALUES ($1, $2, 'bank_account', 'Cruzada', 'Banco')`, own.ClientID, other.CompanyID)
		return err
	})
	if err == nil {
		t.Fatal("o banco aceitou conta de um cliente ligada à empresa de outro")
	}
	var validation *ValidationError
	if translated := translateWrite(err); !errors.As(translated, &validation) || validation.Fields[0].Field != "company_id" {
		t.Fatalf("a violação da FK composta deveria virar erro de validação em company_id, veio: %v", translated)
	}
	var count int
	if err := admin.QueryRow(context.Background(),
		`SELECT count(*) FROM financial_accounts WHERE client_id = $1 AND company_id = $2`,
		own.ClientID, other.CompanyID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("conta cruzada não deveria existir (count=%d, err=%v)", count, err)
	}
}

func TestAccountDeleteAndItsBlocks(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	api := router(NewRepository(database), testCipher(t), restricted(fixture))
	ctx := context.Background()

	created := call(t, api, http.MethodPost, "/financial-accounts", basePayload(fixture))
	expectStatus(t, created, http.StatusCreated)
	fresh := decode[Account](t, created)
	path := "/financial-accounts/" + fresh.ID.String()
	expectStatus(t, call(t, api, http.MethodDelete, path, nil), http.StatusNoContent)
	expectStatus(t, call(t, api, http.MethodGet, path, nil), http.StatusNotFound)
	expectStatus(t, call(t, api, http.MethodPatch, path, map[string]any{"status": "closed"}), http.StatusNotFound)
	var deleted bool
	if err := admin.QueryRow(ctx, `SELECT deleted_at IS NOT NULL FROM financial_accounts WHERE id = $1`, fresh.ID).
		Scan(&deleted); err != nil || !deleted {
		t.Fatalf("exclusão deveria ser lógica, com a linha preservada (deleted=%v, err=%v)", deleted, err)
	}
	if actions, _ := trail(t, admin, fresh.ID); len(actions) != 2 || actions[1] != "financial_accounts.deleted" {
		t.Fatalf("trilha da exclusão inesperada: %v", actions)
	}

	// Conta com movimentação e importação ligadas não pode ser excluída.
	err := pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO ingestions (client_id, company_id, financial_account_id, target, file_name, file_size,
			                         storage_key, checksum_sha256)
			 VALUES ($1, $2, $3, 'bank_statement', 'extrato.ofx', 10, 'teste/contas', $4)`,
			fixture.ClientID, fixture.CompanyID, fixture.AccountID, strings.Repeat("b", 64)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO financial_movements (client_id, company_id, financial_account_id, source_kind, source_system,
			     source_record_id, direction, amount, occurred_at, raw_record_id, idempotency_key)
			 VALUES ($1, $2, $3, 'file', 'teste', 'mov-1', 'inflow', 10, now(), gen_random_uuid(), 'mov-1')`,
			fixture.ClientID, fixture.CompanyID, fixture.AccountID)
		return err
	})
	if err != nil {
		t.Fatalf("preparação de histórico falhou: %v", err)
	}
	busy := "/financial-accounts/" + fixture.AccountID.String()
	blocked := call(t, api, http.MethodDelete, busy, nil)
	expectStatus(t, blocked, http.StatusConflict)
	detail := decode[httpx.Problem](t, blocked).Detail
	if !strings.Contains(detail, "movimentações") || !strings.Contains(detail, "importações") || !strings.Contains(detail, "closed") {
		t.Fatalf("detalhe do bloqueio deveria citar o motivo e orientar o status closed: %q", detail)
	}
	expectStatus(t, call(t, api, http.MethodGet, busy, nil), http.StatusOK)

	// Com histórico, moeda não muda; encerrar é o caminho.
	expectStatus(t, call(t, api, http.MethodPatch, busy, map[string]any{"currency": "USD"}), http.StatusConflict)
	closed := call(t, api, http.MethodPatch, busy, map[string]any{"status": "closed"})
	expectStatus(t, closed, http.StatusOK)
	if decode[Account](t, closed).Status != "closed" {
		t.Fatalf("status deveria ser closed: %s", closed.Body.String())
	}
}

func TestAccountCursorPaginationIsStableUnderInsertion(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	repo := NewRepository(database)
	api := router(repo, testCipher(t), restricted(fixture))
	ctx := context.Background()
	actor := Actor{UserID: &fixture.UserID}

	create := func(name, kind string) uuid.UUID {
		account, err := repo.Create(ctx, fixture.Scope(), Account{CompanyID: fixture.CompanyID, Kind: kind,
			DisplayName: name, InstitutionName: "Banco", Currency: "BRL", Status: "active"}, nil, actor)
		if err != nil {
			t.Fatalf("criação de conta falhou: %v", err)
		}
		return account.ID
	}
	original := map[uuid.UUID]bool{fixture.AccountID: true}
	for i := 1; i <= 6; i++ {
		original[create(fmt.Sprintf("Paginação %02d", (i+1)/2), "bank_account")] = true
	}

	type page struct {
		Data []Account  `json:"data"`
		Page httpx.Page `json:"page"`
	}
	seen := map[uuid.UUID]int{}
	cursor := ""
	for round := 0; round < 20; round++ {
		response := call(t, api, http.MethodGet, "/financial-accounts?limit=3&cursor="+cursor, nil)
		expectStatus(t, response, http.StatusOK)
		current := decode[page](t, response)
		for _, account := range current.Data {
			seen[account.ID]++
		}
		if round == 0 {
			create("AAA Inserida no meio", "wallet")
		}
		if !current.Page.HasMore {
			break
		}
		cursor = current.Page.NextCursor
	}
	for id := range original {
		if seen[id] != 1 {
			t.Errorf("conta %s apareceu %d vezes na paginação (esperado 1)", id, seen[id])
		}
	}
	for id, times := range seen {
		if times != 1 {
			t.Errorf("item %s repetido %d vezes", id, times)
		}
	}

	wallets := decode[page](t, call(t, api, http.MethodGet, "/financial-accounts?kind=wallet&q=inserida", nil))
	if len(wallets.Data) != 1 || wallets.Data[0].Kind != "wallet" {
		t.Fatalf("filtro por kind e q deveria achar só a carteira: %+v", wallets.Data)
	}
	expectStatus(t, call(t, api, http.MethodGet, "/financial-accounts?cursor=nao-e-cursor", nil), http.StatusBadRequest)
	expectStatus(t, call(t, api, http.MethodGet, "/financial-accounts?kind=outro", nil), http.StatusUnprocessableEntity)
}
