package ledger

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

func manualBody(companyID uuid.UUID, overrides map[string]any) []byte {
	body := map[string]any{
		"company_id":    companyID.String(),
		"direction":     "outflow",
		"kind":          "adjustment",
		"gross_amount":  "150.50",
		"currency":      "BRL",
		"occurred_at":   "2026-12-01T01:30:00Z",
		"description":   "Ajuste de tarifa",
		"justification": "Tarifa cobrada fora do extrato, conforme e-mail do banco",
	}
	for key, value := range overrides {
		if value == nil {
			delete(body, key)
		} else {
			body[key] = value
		}
	}
	raw, _ := json.Marshal(body)
	return raw
}

func fieldCodes(t *testing.T, err error) map[string]string {
	t.Helper()
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("esperado erro de validação, veio: %v", err)
	}
	out := map[string]string{}
	for _, f := range validation.Fields {
		out[f.Field] = f.Code
	}
	return out
}

func TestParseManualTransactionValidation(t *testing.T) {
	company := uuid.New()

	in, err := ParseManualTransaction(manualBody(company, nil))
	if err != nil {
		t.Fatalf("corpo válido recusado: %v", err)
	}
	if in.GrossAmount != "150.500000" || in.NetAmount != nil || in.FeeAmount != nil {
		t.Fatalf("valores: gross=%s net=%v fee=%v", in.GrossAmount, in.NetAmount, in.FeeAmount)
	}
	// 01:30 UTC de 01/12 ainda é 30/11 no fuso da instância.
	if in.CompetenceDate != "2026-11-30" {
		t.Fatalf("competência padrão = %s; esperado 2026-11-30", in.CompetenceDate)
	}
	if in.Status != "pending" {
		t.Fatalf("status padrão = %s", in.Status)
	}

	t.Run("dinheiro como número JSON é recusado", func(t *testing.T) {
		for _, field := range []string{"gross_amount", "net_amount", "fee_amount", "tax_amount", "discount_amount"} {
			_, err := ParseManualTransaction(manualBody(company, map[string]any{field: 150.5}))
			if code := fieldCodes(t, err)[field]; code != "must_be_decimal_string" {
				t.Fatalf("%s numérico: código %q", field, code)
			}
		}
	})

	t.Run("formato dos valores", func(t *testing.T) {
		for _, value := range []string{"-1", "1.0000001", "123456789012345", "1,50", "1e3", "", " 1", "abc", "+1", ".5"} {
			_, err := ParseManualTransaction(manualBody(company, map[string]any{"gross_amount": value}))
			if code := fieldCodes(t, err)["gross_amount"]; code != "invalid_amount" {
				t.Fatalf("gross_amount %q: código %q", value, code)
			}
		}
		for value, want := range map[string]string{"0": "0.000000", "0.000001": "0.000001",
			"99999999999999.999999": "99999999999999.999999", "10": "10.000000"} {
			in, err := ParseManualTransaction(manualBody(company, map[string]any{"gross_amount": value}))
			if err != nil || in.GrossAmount != want {
				t.Fatalf("gross_amount %q: %v / %v", value, in, err)
			}
		}
	})

	t.Run("campos obrigatórios e domínios", func(t *testing.T) {
		_, err := ParseManualTransaction([]byte(`{}`))
		codes := fieldCodes(t, err)
		for _, field := range []string{"company_id", "direction", "gross_amount", "currency", "occurred_at", "justification"} {
			if codes[field] != "required" {
				t.Fatalf("%s: código %q; esperado required", field, codes[field])
			}
		}
		_, err = ParseManualTransaction(manualBody(company, map[string]any{
			"direction": "sideways", "kind": "gift", "status": "done", "currency": "real",
			"occurred_at": "01/12/2026", "competence_date": "2026-13-01", "company_id": "x",
			"justification": "   ", "amount": "1", "installment_total": 3,
		}))
		codes = fieldCodes(t, err)
		want := map[string]string{"direction": "invalid_value", "kind": "invalid_value", "status": "invalid_value",
			"currency": "invalid_currency", "occurred_at": "invalid_datetime", "competence_date": "invalid_date",
			"company_id": "invalid_uuid", "justification": "required", "amount": "unknown_field",
			"installment_total": "inconsistent_installments"}
		for field, code := range want {
			if codes[field] != code {
				t.Fatalf("%s: código %q; esperado %q (todos: %v)", field, codes[field], code, codes)
			}
		}
		_, err = ParseManualTransaction(manualBody(company, map[string]any{"installment_number": 4, "installment_total": 3}))
		if fieldCodes(t, err)["installment_total"] != "inconsistent_installments" {
			t.Fatal("parcela maior que o total aceita")
		}
		if _, err := ParseManualTransaction(manualBody(company, map[string]any{"installment_number": 2, "installment_total": 3})); err != nil {
			t.Fatalf("parcelas coerentes recusadas: %v", err)
		}
		if _, err := ParseManualTransaction([]byte(`[1,2]`)); err == nil {
			t.Fatal("corpo que não é objeto aceito")
		}
	})

	t.Run("identidade bruto − deduções = líquido", func(t *testing.T) {
		full := map[string]any{"gross_amount": "100", "fee_amount": "2.5", "tax_amount": "1", "discount_amount": "0.5"}
		full["net_amount"] = "96"
		if _, err := ParseManualTransaction(manualBody(company, full)); err != nil {
			t.Fatalf("identidade exata recusada: %v", err)
		}
		full["net_amount"] = "96.01"
		if _, err := ParseManualTransaction(manualBody(company, full)); err != nil {
			t.Fatalf("desvio de 0.01 está dentro da tolerância: %v", err)
		}
		full["net_amount"] = "96.010001"
		_, err := ParseManualTransaction(manualBody(company, full))
		if fieldCodes(t, err)["net_amount"] != "identity_mismatch" {
			t.Fatalf("identidade quebrada aceita: %v", err)
		}
		if !strings.Contains(err.Error(), "96.000000") || !strings.Contains(err.Error(), "0.010001") {
			t.Fatalf("a mensagem deve explicar a diferença: %s", err)
		}
		// Com um componente desconhecido não há como conferir: entra, e o componente fica null.
		partial := map[string]any{"gross_amount": "100", "net_amount": "50", "fee_amount": "2.5"}
		if _, err := ParseManualTransaction(manualBody(company, partial)); err != nil {
			t.Fatalf("identidade parcial não deve ser conferida: %v", err)
		}
	})
}

func TestManualTransactionIsIdempotentAndKeepsItsProof(t *testing.T) {
	e := newEnv(t)
	other := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)
	actor := Actor{UserID: e.fx.UserID, FullName: "Analista de Teste"}
	key := "chave-" + uuid.NewString()

	body := manualBody(e.fx.CompanyID, map[string]any{
		"financial_account_id": e.fx.AccountID.String(),
		"net_amount":           "148.00", "fee_amount": "2.50", "tax_amount": "0", "discount_amount": "0",
		"metadata": map[string]any{"origem": "e-mail <banco> & cia", "nivel": 2, "taxa": 1.50},
	})
	in, err := ParseManualTransaction(body)
	if err != nil {
		t.Fatal(err)
	}
	created, isNew, err := e.repo.CreateManualTransaction(ctx, e.fx.Scope(), actor, key, in, "req-1")
	if err != nil {
		t.Fatal(err)
	}
	if !isNew {
		t.Fatal("primeira chamada deveria criar")
	}
	if created.SourceKind != "manual" || created.SourceSystem != "manual" || created.SourceRecordID != key {
		t.Fatalf("origem: %s/%s/%s", created.SourceKind, created.SourceSystem, created.SourceRecordID)
	}
	if created.GrossAmount != "150.500000" || *created.NetAmount != "148.000000" || *created.FeeAmount != "2.500000" ||
		*created.TaxAmount != "0.000000" || created.CompetenceDate != "2026-11-30" || created.ClientID != e.fx.ClientID {
		t.Fatalf("registro criado: %+v", created)
	}
	if created.Justification == nil || *created.Justification == "" || created.CreatedBy == nil || *created.CreatedBy != e.fx.UserID {
		t.Fatalf("justificativa/autor: %v / %v", created.Justification, created.CreatedBy)
	}

	// Repetir a mesma chave com o mesmo corpo devolve o original e não cria outro.
	again, isNew, err := e.repo.CreateManualTransaction(ctx, e.fx.Scope(), actor, key, in, "req-2")
	if err != nil {
		t.Fatal(err)
	}
	if isNew || again.ID != created.ID {
		t.Fatalf("repetição criou outro registro: novo=%v id=%s", isNew, again.ID)
	}
	var transactions, raws, logs int
	if err := e.admin.QueryRow(ctx, `SELECT count(*) FROM transactions WHERE client_id = $1`, e.fx.ClientID).Scan(&transactions); err != nil {
		t.Fatal(err)
	}
	if err := e.admin.QueryRow(ctx, `SELECT count(*) FROM raw_records WHERE client_id = $1`, e.fx.ClientID).Scan(&raws); err != nil {
		t.Fatal(err)
	}
	if err := e.admin.QueryRow(ctx,
		`SELECT count(*) FROM activity_logs WHERE entity_type = 'transaction' AND entity_id = $1 AND action = 'transactions.created'`,
		created.ID.String()).Scan(&logs); err != nil {
		t.Fatal(err)
	}
	if transactions != 1 || raws != 1 || logs != 1 {
		t.Fatalf("transações=%d raw_records=%d trilha=%d; esperado 1/1/1", transactions, raws, logs)
	}

	// Mesma chave com outro corpo é conflito.
	different, err := ParseManualTransaction(manualBody(e.fx.CompanyID, map[string]any{"gross_amount": "150.51"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.repo.CreateManualTransaction(ctx, e.fx.Scope(), actor, key, different, ""); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("mesma chave com outro corpo: %v", err)
	}

	// A prova: raw_record manual, com o corpo recebido, o ator e o instante, e hash conferido.
	source, err := e.repo.TransactionSource(ctx, e.fx.Scope(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if source.Integrity != IntegrityVerified || source.Ingestion != nil {
		t.Fatalf("integridade do lançamento manual: %s", source.Integrity)
	}
	raw := source.RawRecord
	if raw.ID != created.RawRecordID || raw.SourceKind != "manual" || raw.ProviderKey != "manual" || raw.RecordType != "transaction" {
		t.Fatalf("raw_record: %+v", raw)
	}
	var payload struct {
		Request map[string]any `json:"request"`
		Actor   struct {
			UserID   string `json:"user_id"`
			FullName string `json:"full_name"`
		} `json:"actor"`
		RecordedAt string `json:"recorded_at"`
	}
	if err := json.Unmarshal(raw.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Request["gross_amount"] != "150.50" || payload.Actor.UserID != e.fx.UserID.String() ||
		payload.Actor.FullName != "Analista de Teste" {
		t.Fatalf("payload: %s", raw.Payload)
	}
	if _, err := time.Parse(time.RFC3339Nano, payload.RecordedAt); err != nil {
		t.Fatalf("recorded_at: %v", err)
	}

	events, err := e.repo.TransactionTimeline(ctx, e.fx.Scope(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Action != "transactions.created" || events[0].Actor == nil ||
		events[0].Actor.ID != e.fx.UserID || events[0].RequestID == nil || *events[0].RequestID != "req-1" {
		t.Fatalf("linha do tempo: %+v", events)
	}

	// Empresa de outro cliente não é visível; conta de outro cliente não pode ser usada.
	foreign, _ := ParseManualTransaction(manualBody(other.CompanyID, nil))
	_, _, err = e.repo.CreateManualTransaction(ctx, e.fx.Scope(), actor, "k-"+uuid.NewString(), foreign, "")
	if fieldCodes(t, err)["company_id"] != "not_found" {
		t.Fatalf("empresa alheia: %v", err)
	}
	foreignAccount, _ := ParseManualTransaction(manualBody(e.fx.CompanyID, map[string]any{"financial_account_id": other.AccountID.String()}))
	_, _, err = e.repo.CreateManualTransaction(ctx, e.fx.Unrestricted(), actor, "k-"+uuid.NewString(), foreignAccount, "")
	if fieldCodes(t, err)["financial_account_id"] != "not_found" {
		t.Fatalf("conta de outro cliente: %v", err)
	}
	if err := e.admin.QueryRow(ctx, `SELECT count(*) FROM raw_records WHERE client_id = $1`, e.fx.ClientID).Scan(&raws); err != nil {
		t.Fatal(err)
	}
	if raws != 1 {
		t.Fatalf("tentativa recusada deixou raw_record órfão: %d", raws)
	}

	// Requisições simultâneas com a mesma chave criam um único registro.
	raceKey := "corrida-" + uuid.NewString()
	raceIn, _ := ParseManualTransaction(manualBody(e.fx.CompanyID, nil))
	type result struct {
		id  uuid.UUID
		err error
	}
	results := make(chan result, 6)
	for i := 0; i < 6; i++ {
		go func() {
			tx, _, err := e.repo.CreateManualTransaction(ctx, e.fx.Scope(), actor, raceKey, raceIn, "")
			if err != nil {
				results <- result{err: err}
				return
			}
			results <- result{id: tx.ID}
		}()
	}
	ids := map[uuid.UUID]bool{}
	for i := 0; i < 6; i++ {
		r := <-results
		if r.err != nil {
			t.Fatalf("corrida: %v", r.err)
		}
		ids[r.id] = true
	}
	if len(ids) != 1 {
		t.Fatalf("corrida criou %d registros", len(ids))
	}
}

func TestPatchChangesOnlyClassification(t *testing.T) {
	e := newEnv(t)
	other := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)
	id := e.seedTx(e.fx, txSeed{Gross: "100", Net: strp("90")})

	t.Run("valores, moeda, direção, datas e origem são imutáveis", func(t *testing.T) {
		for _, field := range []string{"gross_amount", "net_amount", "fee_amount", "tax_amount", "discount_amount",
			"currency", "direction", "occurred_at", "settled_at", "source_kind", "source_system", "source_record_id",
			"raw_record_id", "ingestion_id", "company_id", "client_id"} {
			_, err := ParseTransactionPatch([]byte(`{"` + field + `":"1","kind":"refund","reason":"teste"}`))
			if code := fieldCodes(t, err)[field]; code != "immutable" {
				t.Fatalf("%s: código %q; esperado immutable", field, code)
			}
			if !strings.Contains(err.Error(), "lançamento de ajuste") {
				t.Fatalf("a mensagem deve orientar o lançamento de ajuste: %s", err)
			}
		}
		_, err := ParseTransactionPatch([]byte(`{"reconciliation_status":"divergent","reason":"teste"}`))
		if fieldCodes(t, err)["reconciliation_status"] != "not_editable_here" {
			t.Fatalf("reconciliation_status: %v", err)
		}
		_, err = ParseTransactionPatch([]byte(`{"kind":"refund"}`))
		if fieldCodes(t, err)["reason"] != "required" {
			t.Fatalf("motivo obrigatório: %v", err)
		}
		if _, err := ParseTransactionPatch([]byte(`{"reason":"só o motivo"}`)); err == nil {
			t.Fatal("PATCH sem campo de classificação aceito")
		}
		_, err = ParseTransactionPatch([]byte(`{"kind":null,"status":"x","foo":1,"reason":"r"}`))
		codes := fieldCodes(t, err)
		if codes["kind"] != "required" || codes["status"] != "invalid_value" || codes["foo"] != "unknown_field" {
			t.Fatalf("códigos: %v", codes)
		}
	})

	e.exec(`UPDATE transactions SET metadata = '{"a":1,"b":"x"}'::jsonb WHERE id = $1`, id)
	patch, err := ParseTransactionPatch([]byte(`{
		"kind":"chargeback","status":"disputed","competence_date":"2026-11-30","counterparty_name":"ACME Ltda",
		"counterparty_tax_id":"12345678000199","description":"Contestação do cliente","external_reference":"REF-9",
		"installment_number":2,"installment_total":5,"financial_account_id":"` + e.fx.AccountID.String() + `",
		"metadata":{"b":"y","c":[1,2]},"reason":"Reclassificação após análise"}`))
	if err != nil {
		t.Fatal(err)
	}
	updated, err := e.repo.UpdateTransaction(ctx, e.fx.Scope(), id, patch, "req-patch")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Kind != "chargeback" || updated.Status != "disputed" || updated.CompetenceDate != "2026-11-30" ||
		*updated.CounterpartyName != "ACME Ltda" || *updated.ExternalReference != "REF-9" ||
		*updated.InstallmentNumber != 2 || *updated.InstallmentTotal != 5 ||
		updated.FinancialAccountID == nil || *updated.FinancialAccountID != e.fx.AccountID ||
		updated.FinancialAccount == nil || updated.Description != "Contestação do cliente" {
		t.Fatalf("alteração não aplicada: %+v", updated)
	}
	if updated.GrossAmount != "100.000000" || *updated.NetAmount != "90.000000" || updated.Currency != "BRL" ||
		updated.Direction != "inflow" || updated.ReconciliationStatus != "unreconciled" {
		t.Fatalf("campo imutável mudou: %+v", updated)
	}
	var metadata map[string]any
	_ = json.Unmarshal(updated.Metadata, &metadata)
	if metadata["a"] != float64(1) || metadata["b"] != "y" || metadata["c"] == nil {
		t.Fatalf("merge raso de metadata: %s", updated.Metadata)
	}

	var before, after string
	var actor uuid.UUID
	var requestID string
	if err := e.admin.QueryRow(ctx,
		`SELECT before::text, after::text, actor_user_id, request_id FROM activity_logs
		 WHERE entity_type = 'transaction' AND entity_id = $1 AND action = 'transactions.updated'`, id.String()).
		Scan(&before, &after, &actor, &requestID); err != nil {
		t.Fatalf("trilha da alteração: %v", err)
	}
	var b, a map[string]any
	_ = json.Unmarshal([]byte(before), &b)
	_ = json.Unmarshal([]byte(after), &a)
	if b["kind"] != "sale" || a["kind"] != "chargeback" || b["status"] != "pending" || a["status"] != "disputed" ||
		b["counterparty_name"] != nil || a["counterparty_name"] != "ACME Ltda" ||
		a["reason"] != "Reclassificação após análise" || actor != e.fx.UserID || requestID != "req-patch" {
		t.Fatalf("before=%s after=%s", before, after)
	}
	if _, ok := b["gross_amount"]; ok {
		t.Fatal("trilha registrou campo que não mudou")
	}

	// Limpar campo anulável e manter parcelas coerentes com o que já está gravado.
	clear, _ := ParseTransactionPatch([]byte(`{"counterparty_name":null,"external_reference":"","reason":"limpeza"}`))
	cleared, err := e.repo.UpdateTransaction(ctx, e.fx.Scope(), id, clear, "")
	if err != nil {
		t.Fatal(err)
	}
	if cleared.CounterpartyName != nil || cleared.ExternalReference != nil {
		t.Fatalf("campos não foram limpos: %v / %v", cleared.CounterpartyName, cleared.ExternalReference)
	}
	bad, _ := ParseTransactionPatch([]byte(`{"installment_total":1,"reason":"teste"}`))
	if _, err := e.repo.UpdateTransaction(ctx, e.fx.Scope(), id, bad, ""); fieldCodes(t, err)["installment_total"] != "inconsistent_installments" {
		t.Fatalf("total menor que a parcela gravada: %v", err)
	}
	orphan, _ := ParseTransactionPatch([]byte(`{"installment_number":null,"reason":"teste"}`))
	if _, err := e.repo.UpdateTransaction(ctx, e.fx.Scope(), id, orphan, ""); fieldCodes(t, err)["installment_total"] != "inconsistent_installments" {
		t.Fatalf("total sem número de parcela: %v", err)
	}
	foreign, _ := ParseTransactionPatch([]byte(`{"financial_account_id":"` + other.AccountID.String() + `","reason":"teste"}`))
	if _, err := e.repo.UpdateTransaction(ctx, e.fx.Unrestricted(), id, foreign, ""); fieldCodes(t, err)["financial_account_id"] != "not_found" {
		t.Fatalf("conta de outro cliente: %v", err)
	}

	// Alteração sem efeito não gera evento.
	same, _ := ParseTransactionPatch([]byte(`{"kind":"chargeback","reason":"nada muda"}`))
	if _, err := e.repo.UpdateTransaction(ctx, e.fx.Scope(), id, same, ""); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := e.admin.QueryRow(ctx,
		`SELECT count(*) FROM activity_logs WHERE entity_type = 'transaction' AND entity_id = $1`, id.String()).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("trilha com %d eventos; esperado 2", count)
	}
}

func TestDeleteIsLogicalAndOnlyForManualEntries(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	imported := e.seedTx(e.fx, txSeed{})
	manual := e.seedTx(e.fx, txSeed{Manual: true})

	if _, err := ValidateReason("   "); err == nil {
		t.Fatal("motivo vazio aceito")
	}
	if err := e.repo.DeleteTransaction(ctx, e.fx.Scope(), imported, "limpeza", ""); !errors.Is(err, ErrImportedImmutable) {
		t.Fatalf("exclusão de registro importado: %v", err)
	}
	if err := e.repo.DeleteTransaction(ctx, e.fx.Scope(), manual, "lançado em duplicidade", "req-del"); err != nil {
		t.Fatal(err)
	}
	var deletedAt *time.Time
	if err := e.admin.QueryRow(ctx, `SELECT deleted_at FROM transactions WHERE id = $1`, manual).Scan(&deletedAt); err != nil {
		t.Fatalf("a linha deveria continuar no banco: %v", err)
	}
	if deletedAt == nil {
		t.Fatal("deleted_at não foi preenchido")
	}
	var after string
	if err := e.admin.QueryRow(ctx,
		`SELECT after::text FROM activity_logs WHERE entity_type = 'transaction' AND entity_id = $1
		 AND action = 'transactions.deleted' AND actor_user_id = $2`, manual.String(), e.fx.UserID).Scan(&after); err != nil {
		t.Fatalf("trilha da exclusão: %v", err)
	}
	if !strings.Contains(after, "lançado em duplicidade") {
		t.Fatalf("motivo ausente da trilha: %s", after)
	}

	items := e.allTransactions(mustFilter(t, ""), "", 50, nil)
	if len(items) != 1 || items[0].ID != imported {
		t.Fatalf("listagem após exclusão: %d registros", len(items))
	}
	if _, err := e.repo.GetTransaction(ctx, e.fx.Scope(), manual); !errors.Is(err, ErrNotFound) {
		t.Fatalf("registro excluído ainda é lido: %v", err)
	}
	if err := e.repo.DeleteTransaction(ctx, e.fx.Scope(), manual, "de novo", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("segunda exclusão: %v", err)
	}
	if err := e.repo.DeleteTransaction(ctx, e.fx.Scope(), uuid.New(), "inexistente", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("exclusão de id inexistente: %v", err)
	}
	var importedDeleted *time.Time
	if err := e.admin.QueryRow(ctx, `SELECT deleted_at FROM transactions WHERE id = $1`, imported).Scan(&importedDeleted); err != nil || importedDeleted != nil {
		t.Fatalf("registro importado foi tocado: %v / %v", importedDeleted, err)
	}
}
