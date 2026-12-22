package ledger

import (
	"encoding/json"
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

func TestTransactionsAreIsolatedByClientScope(t *testing.T) {
	e := newEnv(t)
	other := dbtest.NewFixture(t, e.admin)
	mine := e.seedTx(e.fx, txSeed{Description: "minha"})
	theirs := e.seedTx(other, txSeed{Description: "alheia"})
	theirsManual := e.seedTx(other, txSeed{Manual: true})
	ctx := ctxT(t)

	items := e.allTransactions(mustFilter(t, ""), "", 50, nil)
	if len(items) != 1 || items[0].ID != mine {
		t.Fatalf("escopo restrito listou %d registros; esperado só o próprio", len(items))
	}
	if items[0].Company.LegalName == "" || items[0].Company.ID != e.fx.CompanyID {
		t.Fatalf("empresa não resolvida: %+v", items[0].Company)
	}

	// Pedir explicitamente o cliente alheio não fura a RLS.
	leaked := e.allTransactions(mustFilter(t, "client_id="+other.ClientID.String()), "", 50, nil)
	if len(leaked) != 0 {
		t.Fatalf("filtro client_id expôs %d registros de outro cliente", len(leaked))
	}

	if _, err := e.repo.GetTransaction(ctx, e.fx.Scope(), theirs); !errors.Is(err, ErrNotFound) {
		t.Fatalf("leitura de transação alheia: %v", err)
	}
	if _, err := e.repo.TransactionSource(ctx, e.fx.Scope(), theirs); !errors.Is(err, ErrNotFound) {
		t.Fatalf("leitura de source alheio: %v", err)
	}
	if _, err := e.repo.TransactionFees(ctx, e.fx.Scope(), theirs); !errors.Is(err, ErrNotFound) {
		t.Fatalf("leitura de taxas alheias: %v", err)
	}
	if _, err := e.repo.TransactionTimeline(ctx, e.fx.Scope(), theirs); !errors.Is(err, ErrNotFound) {
		t.Fatalf("leitura de linha do tempo alheia: %v", err)
	}
	patch, err := ParseTransactionPatch([]byte(`{"kind":"refund","reason":"tentativa"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.repo.UpdateTransaction(ctx, e.fx.Scope(), theirs, patch, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("alteração de transação alheia: %v", err)
	}
	if err := e.repo.DeleteTransaction(ctx, e.fx.Scope(), theirsManual, "tentativa", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("exclusão de transação alheia: %v", err)
	}
	var kind string
	var deleted *time.Time
	if err := e.admin.QueryRow(ctx, `SELECT kind FROM transactions WHERE id = $1`, theirs).Scan(&kind); err != nil {
		t.Fatal(err)
	}
	if err := e.admin.QueryRow(ctx, `SELECT deleted_at FROM transactions WHERE id = $1`, theirsManual).Scan(&deleted); err != nil {
		t.Fatal(err)
	}
	if kind != "sale" || deleted != nil {
		t.Fatalf("transação alheia foi alterada: kind=%s deleted=%v", kind, deleted)
	}

	// O dono enxerga; o escopo irrestrito também.
	if _, err := e.repo.GetTransaction(ctx, other.Scope(), theirs); err != nil {
		t.Fatalf("dono não leu a própria transação: %v", err)
	}
	if _, err := e.repo.GetTransaction(ctx, e.fx.Unrestricted(), theirs); err != nil {
		t.Fatalf("escopo irrestrito não leu: %v", err)
	}

	summary, err := e.repo.SummarizeTransactions(ctx, e.fx.Scope(), mustFilter(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if summary.Count != 1 {
		t.Fatalf("resumo contou %d registros; esperado 1", summary.Count)
	}
}

func TestTransactionFiltersSelectExactlyTheExpectedRecords(t *testing.T) {
	e := newEnv(t)
	other := dbtest.NewFixture(t, e.admin)
	e.seedTx(other, txSeed{})

	company2 := e.insert(`INSERT INTO companies (client_id, legal_name, tax_id) VALUES ($1, 'Segunda Empresa', $2) RETURNING id`,
		e.fx.ClientID, dbtest.UniqueTaxID())
	ing1 := e.seedIngestion(e.fx, "principal.csv")
	ing2 := e.seedIngestion(e.fx, "secundario.csv")
	seed := func(s txSeed) uuid.UUID {
		if s.Ingestion == nil && !s.Manual {
			s.Ingestion = &ing1
		}
		return e.seedTx(e.fx, s)
	}

	ids := map[string]uuid.UUID{
		"base":     seed(txSeed{}),
		"company2": seed(txSeed{Company: company2}),
		"account":  seed(txSeed{Account: &e.fx.AccountID}),
		"ing2":     seed(txSeed{Ingestion: &ing2}),
		"out":      seed(txSeed{Direction: "outflow", Kind: "payment"}),
		"settled":  seed(txSeed{Status: "settled", Reconciliation: "auto_reconciled"}),
		"usd":      seed(txSeed{Currency: "USD"}),
		"big":      seed(txSeed{Gross: "5000"}),
		"desc":     seed(txSeed{Description: "Pagamento fornecedor 100%_real"}),
		"fee":      seed(txSeed{Gross: "50", Fee: strp("2.5")}),
		// 23:59:59 de 30/11 e 00:00:00 de 01/12 no fuso da instância (UTC−3).
		"edge_nov": seed(txSeed{OccurredAt: time.Date(2026, 12, 1, 2, 59, 59, 0, time.UTC)}),
		"edge_dec": seed(txSeed{OccurredAt: time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)}),
		"manual":   seed(txSeed{Manual: true}),
	}
	seed(txSeed{Deleted: true, Description: "excluída"})

	all := make([]string, 0, len(ids))
	for name := range ids {
		all = append(all, name)
	}
	except := func(names ...string) []string {
		var out []string
		for _, name := range all {
			skip := false
			for _, n := range names {
				skip = skip || n == name
			}
			if !skip {
				out = append(out, name)
			}
		}
		return out
	}

	cases := []struct {
		query string
		want  []string
	}{
		{"", all},
		{"client_id=" + e.fx.ClientID.String(), all},
		{"client_id=" + other.ClientID.String(), nil},
		{"company_id=" + company2.String(), []string{"company2"}},
		{"financial_account_id=" + e.fx.AccountID.String(), []string{"account"}},
		{"ingestion_id=" + ing2.String(), []string{"ing2"}},
		{"ingestion_id=" + ing1.String(), except("ing2", "manual")},
		{"direction=outflow", []string{"out"}},
		{"direction=inflow,outflow", all},
		{"kind=payment", []string{"out"}},
		{"status=settled", []string{"settled"}},
		{"status=settled,pending", all},
		{"reconciliation_status=auto_reconciled", []string{"settled"}},
		{"source_kind=manual", []string{"manual"}},
		{"source_kind=file", except("manual")},
		{"currency=USD", []string{"usd"}},
		{"min_amount=5000", []string{"big"}},
		{"max_amount=50", []string{"fee"}},
		{"min_amount=50&max_amount=100", except("big")},
		{"q=100%25_real", []string{"desc"}},
		{"q=FORNECEDOR", []string{"desc"}},
		{"has_fee=true", []string{"fee"}},
		{"has_fee=false", except("fee")},
		{"date_to=2026-11-30", []string{"edge_nov"}},
		{"date_from=2026-12-01&date_to=2026-12-01", []string{"edge_dec"}},
		{"date_from=2026-12-01", except("edge_nov")},
		{"date_field=competence_date&date_to=2026-11-30", []string{"edge_nov"}},
		{"date_field=competence_date&date_from=2026-12-01&date_to=2026-12-01", []string{"edge_dec"}},
		{"date_from=2026-12-01T03:00:00Z&date_to=2026-12-01T03:00:01Z", []string{"edge_dec"}},
		{"date_from=2026-12-01T02:59:59Z&date_to=2026-12-01T03:00:00Z", []string{"edge_nov"}},
		{"direction=outflow&currency=USD", nil},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			filter := mustFilter(t, tc.query)
			got := idSet(e.allTransactions(filter, "", 5, nil))
			want := map[uuid.UUID]bool{}
			for _, name := range tc.want {
				want[ids[name]] = true
			}
			if len(got) != len(want) {
				t.Fatalf("listou %d registros; esperado %d", len(got), len(want))
			}
			for id := range want {
				if !got[id] {
					t.Fatalf("registro esperado ausente: %s", id)
				}
			}
			// O resumo usa o mesmo filtro e precisa contar o mesmo conjunto.
			summary, err := e.repo.SummarizeTransactions(ctxT(t), e.fx.Scope(), filter)
			if err != nil {
				t.Fatal(err)
			}
			if summary.Count != int64(len(want)) {
				t.Fatalf("resumo contou %d; listagem tem %d", summary.Count, len(want))
			}
		})
	}
}

func TestKeysetPaginationHasNoRepetitionOrGap(t *testing.T) {
	e := newEnv(t)
	ing := e.seedIngestion(e.fx, "lote.csv")
	want := map[uuid.UUID]bool{}
	// 23 registros com muitos empates: 3 instantes, 3 valores e 2 competências.
	for i := 0; i < 23; i++ {
		id := e.seedTx(e.fx, txSeed{
			Ingestion:  &ing,
			OccurredAt: baseTime.Add(time.Duration(i%3) * time.Hour),
			Gross:      []string{"10", "10.000001", "20"}[i%3],
			Competence: []string{"2026-12-10", "2026-12-11"}[i%2],
		})
		want[id] = true
	}

	for _, sortKey := range TransactionSorts {
		t.Run(sortKey, func(t *testing.T) {
			items := e.allTransactions(mustFilter(t, "ingestion_id="+ing.String()), sortKey, 4, nil)
			if len(items) != len(want) {
				t.Fatalf("percorreu %d registros; esperado %d", len(items), len(want))
			}
			for _, item := range items {
				if !want[item.ID] {
					t.Fatalf("registro inesperado %s", item.ID)
				}
			}
			assertSorted(t, items, sortKey)
		})
	}

	t.Run("inserção no meio do percurso", func(t *testing.T) {
		filter := mustFilter(t, "ingestion_id="+ing.String())
		var ahead, behind uuid.UUID
		items := e.allTransactions(filter, "-occurred_at", 4, func(page int) {
			if page != 2 {
				return
			}
			// Um registro que cai antes do cursor (já percorrido) e outro que cai depois (ainda por vir).
			behind = e.seedTx(e.fx, txSeed{Ingestion: &ing, OccurredAt: baseTime.Add(48 * time.Hour)})
			ahead = e.seedTx(e.fx, txSeed{Ingestion: &ing, OccurredAt: baseTime.Add(-48 * time.Hour)})
		})
		got := idSet(items)
		for id := range want {
			if !got[id] {
				t.Fatalf("lacuna: registro original %s não foi entregue", id)
			}
		}
		if !got[ahead] {
			t.Fatal("registro inserido adiante do cursor deveria aparecer")
		}
		if got[behind] {
			t.Fatal("registro inserido atrás do cursor não deveria aparecer neste percurso")
		}
		if len(items) != len(want)+1 {
			t.Fatalf("percorreu %d registros; esperado %d", len(items), len(want)+1)
		}
		assertSorted(t, items, "-occurred_at")
	})

	t.Run("cursor de outra ordenação é recusado", func(t *testing.T) {
		filter := mustFilter(t, "ingestion_id="+ing.String())
		_, page, err := e.repo.ListTransactions(ctxT(t), e.fx.Scope(), filter, "-occurred_at", 2, "")
		if err != nil || page.NextCursor == "" {
			t.Fatalf("primeira página: %v", err)
		}
		if _, _, err := e.repo.ListTransactions(ctxT(t), e.fx.Scope(), filter, "gross_amount", 2, page.NextCursor); !errors.Is(err, ErrInvalidCursor) {
			t.Fatalf("cursor de outra ordenação aceito: %v", err)
		}
		if _, _, err := e.repo.ListTransactions(ctxT(t), e.fx.Scope(), filter, "-occurred_at", 2, "lixo!"); !errors.Is(err, ErrInvalidCursor) {
			t.Fatalf("cursor corrompido aceito: %v", err)
		}
	})
}

func assertSorted(t *testing.T, items []Transaction, sortKey string) {
	t.Helper()
	desc := sortKey[0] == '-'
	compare := func(a, b Transaction) int {
		var c int
		switch sortKey {
		case "gross_amount", "-gross_amount":
			c = decimal.RequireFromString(a.GrossAmount).Cmp(decimal.RequireFromString(b.GrossAmount))
		case "competence_date", "-competence_date":
			c = cmpString(a.CompetenceDate, b.CompetenceDate)
		default:
			c = a.OccurredAt.Compare(b.OccurredAt)
		}
		if c == 0 {
			c = compareUUID(a.ID, b.ID)
		}
		if desc {
			c = -c
		}
		return c
	}
	if !sort.SliceIsSorted(items, func(i, j int) bool { return compare(items[i], items[j]) < 0 }) {
		t.Fatalf("resultado fora de ordem para %s", sortKey)
	}
}

func cmpString(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// compareUUID segue a ordenação do PostgreSQL para uuid (bytes).
func compareUUID(a, b uuid.UUID) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func TestSummaryAddsExactlyAndNeverMixesCurrencies(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)

	empty, err := e.repo.SummarizeTransactions(ctx, e.fx.Scope(), mustFilter(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if empty.Count != 0 || empty.Totals == nil || len(empty.Totals) != 0 {
		t.Fatalf("sem registros o resumo deve ser count 0 e totals []: %+v", empty)
	}
	raw, _ := json.Marshal(empty)
	if string(raw) != `{"count":0,"totals":[]}` {
		t.Fatalf("JSON do resumo vazio: %s", raw)
	}

	ing := e.seedIngestion(e.fx, "somas.csv")
	// Três parcelas de 0,1: em float dariam 0,30000000000000004.
	for i := 0; i < 3; i++ {
		e.seedTx(e.fx, txSeed{Ingestion: &ing, Gross: "0.1", Net: strp("0.1")})
	}
	// Uma entrada sem líquido nem taxa conhecidos e uma com taxa zero apurada.
	e.seedTx(e.fx, txSeed{Ingestion: &ing, Gross: "1"})
	e.seedTx(e.fx, txSeed{Ingestion: &ing, Gross: "1", Fee: strp("0")})
	// Bordas de NUMERIC(20,6) em saídas.
	e.seedTx(e.fx, txSeed{Ingestion: &ing, Direction: "outflow", Gross: "0.000001", Fee: strp("0.000001")})
	e.seedTx(e.fx, txSeed{Ingestion: &ing, Direction: "outflow", Gross: "99999999999999.999999", Tax: strp("99999999999999.999999")})
	e.seedTx(e.fx, txSeed{Ingestion: &ing, Direction: "outflow", Gross: "99999999999999.999999"})
	// Outra moeda.
	e.seedTx(e.fx, txSeed{Ingestion: &ing, Currency: "USD", Gross: "7.5", Discount: strp("0.5")})
	// Excluída logicamente: não entra.
	e.seedTx(e.fx, txSeed{Ingestion: &ing, Gross: "1000", Deleted: true})

	summary, err := e.repo.SummarizeTransactions(ctx, e.fx.Scope(), mustFilter(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if summary.Count != 9 || len(summary.Totals) != 2 {
		t.Fatalf("count=%d moedas=%d; esperado 9 e 2", summary.Count, len(summary.Totals))
	}
	brl, usd := summary.Totals[0], summary.Totals[1]
	if brl.Currency != "BRL" || usd.Currency != "USD" {
		t.Fatalf("moedas fora de ordem: %s, %s", brl.Currency, usd.Currency)
	}
	if brl.Count != 8 || brl.Inflow == nil || brl.Outflow == nil {
		t.Fatalf("BRL: %+v", brl)
	}
	in := brl.Inflow
	if in.Count != 5 || in.GrossAmount != "2.300000" {
		t.Fatalf("entradas BRL: count=%d gross=%s", in.Count, in.GrossAmount)
	}
	if in.NetAmount == nil || *in.NetAmount != "0.300000" || in.NetAmountKnown != 3 {
		t.Fatalf("líquido BRL: %v conhecido em %d", in.NetAmount, in.NetAmountKnown)
	}
	if in.FeeAmount == nil || *in.FeeAmount != "0.000000" || in.FeeAmountKnown != 1 {
		t.Fatalf("taxa zero apurada deve somar 0.000000 com 1 conhecido: %v / %d", in.FeeAmount, in.FeeAmountKnown)
	}
	if in.TaxAmount != nil || in.TaxAmountKnown != 0 || in.DiscountAmount != nil || in.DiscountAmountKnown != 0 {
		t.Fatalf("componente desconhecido deve ser null com 0 conhecidos: %+v", in)
	}
	out := brl.Outflow
	if out.Count != 3 || out.GrossAmount != "199999999999999.999999" {
		t.Fatalf("saídas BRL: count=%d gross=%s", out.Count, out.GrossAmount)
	}
	if out.FeeAmount == nil || *out.FeeAmount != "0.000001" || out.FeeAmountKnown != 1 {
		t.Fatalf("taxa de borda: %v / %d", out.FeeAmount, out.FeeAmountKnown)
	}
	if out.TaxAmount == nil || *out.TaxAmount != "99999999999999.999999" || out.TaxAmountKnown != 1 {
		t.Fatalf("imposto de borda: %v / %d", out.TaxAmount, out.TaxAmountKnown)
	}
	if out.NetAmount != nil || out.NetAmountKnown != 0 {
		t.Fatalf("líquido desconhecido deve ser null: %v", out.NetAmount)
	}
	if usd.Count != 1 || usd.Outflow != nil || usd.Inflow == nil || usd.Inflow.GrossAmount != "7.500000" ||
		usd.Inflow.DiscountAmount == nil || *usd.Inflow.DiscountAmount != "0.500000" {
		t.Fatalf("USD: %+v / %+v", usd, usd.Inflow)
	}

	only, err := e.repo.SummarizeTransactions(ctx, e.fx.Scope(), mustFilter(t, "direction=inflow&max_amount=0.1"))
	if err != nil {
		t.Fatal(err)
	}
	if only.Count != 3 || only.Totals[0].Inflow.GrossAmount != "0.300000" {
		t.Fatalf("três parcelas de 0.1 devem somar exatamente 0.300000: %+v", only.Totals[0].Inflow)
	}

	// A listagem devolve os valores de borda sem perda.
	items := e.allTransactions(mustFilter(t, "direction=outflow"), "gross_amount", 2, nil)
	if len(items) != 3 || items[0].GrossAmount != "0.000001" || items[2].GrossAmount != "99999999999999.999999" {
		t.Fatalf("valores de borda na listagem: %v", grossOf(items))
	}
	if items[0].NetAmount != nil || items[0].FeeAmount == nil || *items[0].FeeAmount != "0.000001" {
		t.Fatalf("nulos e valores da borda: net=%v fee=%v", items[0].NetAmount, items[0].FeeAmount)
	}
	encoded, _ := json.Marshal(items[0])
	var decoded map[string]any
	_ = json.Unmarshal(encoded, &decoded)
	if decoded["gross_amount"] != "0.000001" || decoded["net_amount"] != nil {
		t.Fatalf("JSON: gross=%v (%T) net=%v", decoded["gross_amount"], decoded["gross_amount"], decoded["net_amount"])
	}
}

func grossOf(items []Transaction) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.GrossAmount)
	}
	return out
}

func TestTransactionDetailSourceFeesAndTimeline(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	ing := e.seedIngestion(e.fx, "vendas-dezembro.csv")
	id := e.seedTx(e.fx, txSeed{Ingestion: &ing, Account: &e.fx.AccountID, Gross: "250.5", Description: "Venda <cartão> & cia"})
	var rawID uuid.UUID
	if err := e.admin.QueryRow(ctx, `SELECT raw_record_id FROM transactions WHERE id = $1`, id).Scan(&rawID); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO staging_records (client_id, ingestion_id, row_number, table_index, raw_payload,
			validation_status, raw_record_id, promoted_transaction_id)
		VALUES ($1, $2, 17, 0, '{"cells":[]}'::jsonb, 'valid', $3, $4)`, e.fx.ClientID, ing, rawID, id)
	e.seedFee(e.fx, id, "mdr", "5.01", "BRL", nil, "none")
	e.seedFee(e.fx, id, "gateway", "1", "BRL", strp("0.9"), "contract")

	detail, err := e.repo.GetTransaction(ctx, e.fx.Scope(), id)
	if err != nil {
		t.Fatal(err)
	}
	if detail.GrossAmount != "250.500000" || detail.RawRecordID != rawID {
		t.Fatalf("detalhe: gross=%s raw=%s", detail.GrossAmount, detail.RawRecordID)
	}
	if detail.Ingestion == nil || detail.Ingestion.FileName != "vendas-dezembro.csv" || detail.Ingestion.ImportedAt == nil {
		t.Fatalf("ingestão resumida ausente: %+v", detail.Ingestion)
	}
	if detail.FinancialAccount == nil || detail.FinancialAccount.ID != e.fx.AccountID || detail.FinancialAccount.DisplayName == "" {
		t.Fatalf("conta não resolvida: %+v", detail.FinancialAccount)
	}

	source, err := e.repo.TransactionSource(ctx, e.fx.Scope(), id)
	if err != nil {
		t.Fatal(err)
	}
	if source.Integrity != IntegrityVerified || source.IntegrityMethod == nil || source.ComputedHash != source.RawRecord.PayloadHash {
		t.Fatalf("integridade: %s (%v)", source.Integrity, source.IntegrityMethod)
	}
	if source.RawRecord.ID != rawID || source.RawRecord.SourceKind != "file" || len(source.RawRecord.Payload) == 0 {
		t.Fatalf("raw_record: %+v", source.RawRecord)
	}
	if source.Ingestion == nil || source.Ingestion.ID != ing || len(source.Ingestion.ChecksumSHA256) != 64 ||
		source.Ingestion.RowNumber == nil || *source.Ingestion.RowNumber != 17 {
		t.Fatalf("ingestão de origem: %+v", source.Ingestion)
	}

	// Um hash que não corresponde ao payload armazenado é denunciado.
	tampered := e.insert(
		`INSERT INTO raw_records (client_id, source_kind, ingestion_id, provider_key, record_type, payload, payload_hash)
		 VALUES ($1, 'file', $2, 'csv', 'transaction', '{"valor":"1"}'::jsonb, $3) RETURNING id`,
		e.fx.ClientID, ing, sha256Hex([]byte(`{"valor":"2"}`)))
	key := uuid.NewString()
	tamperedTx := e.insert(
		`INSERT INTO transactions (client_id, company_id, source_kind, source_system, source_record_id, raw_record_id,
			ingestion_id, direction, gross_amount, occurred_at, competence_date, idempotency_key)
		 VALUES ($1, $2, 'file', 'csv', $3, $4, $5, 'inflow', 1, now(), current_date, $3) RETURNING id`,
		e.fx.ClientID, e.fx.CompanyID, key, tampered, ing)
	bad, err := e.repo.TransactionSource(ctx, e.fx.Scope(), tamperedTx)
	if err != nil {
		t.Fatal(err)
	}
	if bad.Integrity != IntegrityMismatch || bad.IntegrityMethod != nil {
		t.Fatalf("hash divergente deveria ser mismatch: %s", bad.Integrity)
	}

	fees, err := e.repo.TransactionFees(ctx, e.fx.Scope(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(fees) != 2 {
		t.Fatalf("taxas: %d", len(fees))
	}
	byType := map[string]PaymentFee{}
	for _, f := range fees {
		byType[f.FeeType] = f
	}
	if mdr := byType["mdr"]; mdr.ChargedAmount != "5.010000" || mdr.ExpectedAmount != nil || mdr.ExpectedRate != nil ||
		mdr.DifferenceAmount != nil || mdr.ExpectedSource != "none" {
		t.Fatalf("taxa sem base documental: %+v", mdr)
	}
	if gw := byType["gateway"]; gw.ExpectedAmount == nil || *gw.ExpectedAmount != "0.900000" || gw.ExpectedSource != "contract" {
		t.Fatalf("taxa com base: %+v", gw)
	}
	encoded, _ := json.Marshal(byType["mdr"])
	var decoded map[string]any
	_ = json.Unmarshal(encoded, &decoded)
	if v, ok := decoded["expected_amount"]; !ok || v != nil || decoded["expected_source"] != "none" {
		t.Fatalf("JSON da taxa sem base: %s", encoded)
	}

	// Linha do tempo: importação e, depois, a alteração feita pelo usuário.
	patch, err := ParseTransactionPatch([]byte(`{"kind":"refund","reason":"classificação corrigida"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.repo.UpdateTransaction(ctx, e.fx.Scope(), id, patch, "req-123"); err != nil {
		t.Fatal(err)
	}
	events, err := e.repo.TransactionTimeline(ctx, e.fx.Scope(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("linha do tempo com %d eventos; esperado 2", len(events))
	}
	if events[0].Action != "ingestion.imported" || events[0].Source != "ingestion" || events[0].Actor == nil ||
		events[0].Actor.ID != e.fx.UserID {
		t.Fatalf("evento de importação: %+v", events[0])
	}
	update := events[1]
	if update.Action != "transactions.updated" || update.Actor == nil || update.Actor.FullName == "" ||
		update.RequestID == nil || *update.RequestID != "req-123" || update.OccurredAt.Before(events[0].OccurredAt) {
		t.Fatalf("evento de alteração: %+v", update)
	}
	var before, after map[string]any
	_ = json.Unmarshal(update.Before, &before)
	_ = json.Unmarshal(update.After, &after)
	if before["kind"] != "sale" || after["kind"] != "refund" || after["reason"] != "classificação corrigida" {
		t.Fatalf("before/after: %s → %s", update.Before, update.After)
	}
}

func TestListLimitsAndSortValidation(t *testing.T) {
	e := newEnv(t)
	_, _, err := e.repo.ListTransactions(ctxT(t), e.fx.Scope(), mustFilter(t, ""), "amount", 10, "")
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("ordenação desconhecida aceita: %v", err)
	}
	for raw, want := range map[string]int{"": 50, "1": 1, "200": 200} {
		if got, ok := parseLimit(raw); !ok || got != want {
			t.Fatalf("limit %q = %d, %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"0", "201", "-1", "abc", "1.5"} {
		if _, ok := parseLimit(raw); ok {
			t.Fatalf("limit %q deveria ser recusado", raw)
		}
	}
}
