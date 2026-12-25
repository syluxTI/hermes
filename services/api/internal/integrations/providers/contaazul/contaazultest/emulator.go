// Package contaazultest emula a API da Conta Azul conforme a documentação oficial, para a suíte de
// contrato e para os testes do motor de sincronização. É apoio de teste: nenhum código de produção o importa.
package contaazultest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/integrations/provider/contracttest"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

const (
	ClientID     = "client-id-emulado-0123456789abcdef0123456789abcdef"
	ClientSecret = "client-secret-emulado-fedcba9876543210"
	// AuthCode é o código de autorização que o emulador aceita uma única vez.
	AuthCode = "codigo-de-autorizacao-emulado-0001"
)

type item struct {
	id        string
	due       string
	changed   string
	amount    string
	direction string
	payload   json.RawMessage
}

type Emulator struct {
	contracttest.Faults
	server *httptest.Server

	mu       sync.Mutex
	items    map[provider.Resource][]item
	access   string
	refresh  string
	serial   int
	revoked  bool
	codeUsed bool
}

func New(t *testing.T) *Emulator {
	e := &Emulator{items: map[provider.Resource][]item{}, access: "acesso-emulado-0000", refresh: "renovacao-emulada-0000"}
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token", e.token)
	mux.HandleFunc("/v1/financeiro/eventos-financeiros/contas-a-receber/buscar", e.search(provider.ResourceReceivables))
	mux.HandleFunc("/v1/financeiro/eventos-financeiros/contas-a-pagar/buscar", e.search(provider.ResourcePayables))
	e.server = httptest.NewServer(e.Wrap(mux))
	t.Cleanup(e.server.Close)
	return e
}

func (e *Emulator) URL() string { return e.server.URL }

func (e *Emulator) Session() provider.Session {
	e.mu.Lock()
	defer e.mu.Unlock()
	return provider.Session{
		Secrets: map[string]string{
			provider.SecretClientID: ClientID, provider.SecretClientSecret: ClientSecret,
			provider.SecretAccessToken: e.access, provider.SecretRefreshToken: e.refresh,
		},
		Settings: map[string]string{},
	}
}

// ClientSession devolve só a credencial da aplicação, como fica a conexão antes do consentimento.
func ClientSession() provider.Session {
	return provider.Session{Secrets: map[string]string{
		provider.SecretClientID: ClientID, provider.SecretClientSecret: ClientSecret}, Settings: map[string]string{}}
}

func (e *Emulator) Window() provider.Window {
	loc := txfilter.Location()
	return provider.Window{
		From: time.Date(2026, 1, 1, 0, 0, 0, 0, loc),
		To:   time.Date(2026, 3, 31, 23, 0, 0, 0, loc),
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (e *Emulator) issue() map[string]any {
	e.serial++
	e.access = fmt.Sprintf("acesso-emulado-%04d", e.serial)
	e.refresh = fmt.Sprintf("renovacao-emulada-%04d", e.serial)
	return map[string]any{"access_token": e.access, "refresh_token": e.refresh, "expires_in": 3600, "token_type": "Bearer"}
}

func (e *Emulator) token(w http.ResponseWriter, r *http.Request) {
	id, secret, ok := r.BasicAuth()
	if r.Method != http.MethodPost || !ok || id != ClientID || secret != ClientSecret {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_subtype": "invalid_client"})
		return
	}
	_ = r.ParseForm()
	e.mu.Lock()
	defer e.mu.Unlock()
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		if r.PostForm.Get("code") != AuthCode || e.codeUsed || r.PostForm.Get("redirect_uri") == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		e.codeUsed, e.revoked = true, false
		writeJSON(w, http.StatusOK, e.issue())
	case "refresh_token":
		switch {
		case e.revoked:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_subtype": "access_revoked"})
		case r.PostForm.Get("refresh_token") != e.refresh:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_subtype": "invalid_refresh_token"})
		default:
			writeJSON(w, http.StatusOK, e.issue())
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
	}
}

func (e *Emulator) search(resource provider.Resource) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		access := e.access
		e.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+access {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		query := r.URL.Query()
		page, errPage := strconv.Atoi(query.Get("pagina"))
		size, errSize := strconv.Atoi(query.Get("tamanho_pagina"))
		from, to := query.Get("data_vencimento_de"), query.Get("data_vencimento_ate")
		if errPage != nil || errSize != nil || page < 1 || size < 1 || from == "" || to == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "pagina, tamanho_pagina, data_vencimento_de e data_vencimento_ate são obrigatórios"})
			return
		}
		changedFrom, changedTo := query.Get("data_alteracao_de"), query.Get("data_alteracao_ate")
		e.mu.Lock()
		matched := []json.RawMessage{}
		for _, it := range e.items[resource] {
			if it.due < from || it.due > to {
				continue
			}
			if changedFrom != "" && (it.changed < changedFrom || it.changed > changedTo) {
				continue
			}
			matched = append(matched, it.payload)
		}
		e.mu.Unlock()
		start := (page - 1) * size
		items := []json.RawMessage{}
		if start < len(matched) {
			items = matched[start:min(start+size, len(matched))]
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"itens_totais": len(matched), "itens": items,
			"totais": map[string]int{"ativo": len(matched), "inativo": 0, "todos": len(matched)},
		})
	}
}

// Installment monta uma parcela no formato documentado. total entra como número JSON, com a grafia dada.
func Installment(resource provider.Resource, id, due, total, status string) json.RawMessage {
	party := `"cliente":{"id":"35473eec-4e74-11ee-b500-9f61de8a8b8b","nome":"Cliente Emulado"}`
	if resource == provider.ResourcePayables {
		party = `"fornecedor":{"id":"45473eec-4e74-11ee-b500-9f61de8a8b8b","nome":"Fornecedor Emulado"}`
	}
	return json.RawMessage(fmt.Sprintf(`{"id":%q,"descricao":"Parcela emulada","data_vencimento":%q,"status":"PENDING",`+
		`"status_traduzido":%q,"total":%s,"nao_pago":%s,"pago":0,"data_criacao":"2026-01-01T09:00:00","data_alteracao":%q,`+
		`"data_competencia":%q,"categorias":[],"centros_custo":[],%s}`, id, due, status, total, total, due+"T10:00:00", due, party))
}

func (e *Emulator) Seed(resource provider.Resource, n int) {
	direction, prefix := "inflow", "r"
	if resource == provider.ResourcePayables {
		direction, prefix = "outflow", "p"
	}
	items := make([]item, 0, n)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("%s6a28b6e-efe4-11ee-8ef8-%012d", prefix, i+1)
		due := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i%80).Format(time.DateOnly)
		amount := contracttest.SampleAmount(i)
		items = append(items, item{id: id, due: due, changed: due + "T10:00:00", amount: amount, direction: direction,
			payload: Installment(resource, id, due, amount, "EM_ABERTO")})
	}
	e.mu.Lock()
	e.items[resource] = items
	e.mu.Unlock()
}

var fieldNames = map[string][]string{
	contracttest.FieldAmount:      {"total"},
	contracttest.FieldDate:        {"data_competencia", "data_vencimento"},
	contracttest.FieldExternalID:  {"id"},
	contracttest.FieldStatus:      {"status_traduzido"},
	contracttest.FieldDescription: {"descricao"},
}

var recordOrder = []string{"id", "descricao", "data_vencimento", "status", "status_traduzido", "total", "nao_pago",
	"pago", "data_criacao", "data_alteracao", "data_competencia", "categorias", "centros_custo", "cliente", "fornecedor"}

func (e *Emulator) Record(resource provider.Resource, overrides map[string]string) json.RawMessage {
	fields := map[string]string{
		"id": `"r6a28b6e-efe4-11ee-8ef8-000000000001"`, "descricao": `"Parcela emulada"`,
		"data_vencimento": `"2026-02-03"`, "status": `"PENDING"`, "status_traduzido": `"EM_ABERTO"`,
		"total": `19.99`, "nao_pago": `19.99`, "pago": `0`, "data_criacao": `"2026-01-01T09:00:00"`,
		"data_alteracao": `"2026-02-03T10:00:00"`, "data_competencia": `"2026-02-03"`,
		"categorias": `[]`, "centros_custo": `[]`,
		"cliente": `{"id":"35473eec-4e74-11ee-b500-9f61de8a8b8b","nome":"Cliente Emulado"}`,
	}
	if resource == provider.ResourcePayables {
		fields["id"] = `"p6a28b6e-efe4-11ee-8ef8-000000000001"`
		delete(fields, "cliente")
		fields["fornecedor"] = `{"id":"45473eec-4e74-11ee-b500-9f61de8a8b8b","nome":"Fornecedor Emulado"}`
	}
	return contracttest.Assemble(recordOrder, fields, fieldNames, overrides)
}

func (e *Emulator) HasField(_ provider.Resource, field string) bool {
	_, ok := fieldNames[field]
	return ok
}

const declaredMore = 1_000_000

func (e *Emulator) PageBody(_ provider.Resource, spec contracttest.PageSpec) string {
	total := len(spec.Items)
	switch {
	case spec.Total != nil:
		total = *spec.Total
	case spec.MorePages:
		total = declaredMore
	}
	return fmt.Sprintf(`{"itens_totais":%d,"itens":[%s],"totais":{"ativo":%d,"inativo":0,"todos":%d}}`,
		total, contracttest.JoinRecords(spec.Items), total, total)
}

func (e *Emulator) Expected(resource provider.Resource, externalID string) (string, string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, it := range e.items[resource] {
		if it.id == externalID {
			return it.amount, it.direction, true
		}
	}
	return "", "", false
}

func (e *Emulator) Webhook(string, []byte) (*http.Request, []byte, bool) { return nil, nil, false }

func (e *Emulator) ExpireAccess() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.serial++
	e.access = fmt.Sprintf("acesso-emulado-expirado-%04d", e.serial)
}

func (e *Emulator) RevokeRefresh() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.revoked = true
}
