package reports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	pdfreader "github.com/ledongthuc/pdf"
	"github.com/shopspring/decimal"
	"github.com/xuri/excelize/v2"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// expectedIDs roda o txfilter por SQL direto, como a listagem faria, e devolve os ids na ordem da exportação.
func (e *env) expectedIDs(scope db.Scope, query url.Values) []string {
	e.t.Helper()
	filter, errs := txfilter.FromQuery(query)
	if len(errs) > 0 {
		e.t.Fatalf("filtro de referência inválido: %+v", errs)
	}
	where, args := filter.Where("t", 1)
	var ids []string
	err := e.app.InScope(ctxT(e.t), scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.id::text FROM transactions t WHERE `+where+` ORDER BY t.occurred_at, t.id`, args...)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		e.t.Fatalf("consulta de referência falhou: %v", err)
	}
	return ids
}

func bodyFilters(query url.Values) map[string]any {
	out := map[string]any{}
	for key, values := range query {
		out[key] = values[0]
	}
	return out
}

func pdfText(t *testing.T, data []byte) (string, int) {
	t.Helper()
	if !bytes.HasPrefix(data, []byte("%PDF-")) || !bytes.Contains(data[len(data)-32:], []byte("%%EOF")) {
		t.Fatalf("arquivo não é um PDF válido")
	}
	reader, err := pdfreader.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("PDF ilegível: %v", err)
	}
	plain, err := reader.GetPlainText()
	if err != nil {
		t.Fatalf("texto do PDF ilegível: %v", err)
	}
	text, err := io.ReadAll(plain)
	if err != nil {
		t.Fatalf("texto do PDF ilegível: %v", err)
	}
	return string(text), reader.NumPage()
}

func TestExportReflectsExactlyTheScreenFilters(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)
	ingestion := e.seedIngestion(fx, "imported")

	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	seeds := []txSeed{
		{Gross: "100.000000", Net: str("97.000000"), Fee: str("3.000000"), OccurredAt: base, Description: "Venda Alfa", AccountID: &fx.AccountID},
		{Gross: "250.500000", OccurredAt: base.Add(24 * time.Hour), Description: "Venda Beta", Status: "pending"},
		{Gross: "80.000000", Direction: "outflow", Kind: "payment", OccurredAt: base.Add(48 * time.Hour), Description: "Fornecedor Gama", AccountID: &fx.AccountID},
		{Gross: "15.250000", Direction: "outflow", Kind: "fee", OccurredAt: base.Add(72 * time.Hour), Description: "Tarifa bancária"},
		{Gross: "999.990000", Currency: "USD", OccurredAt: base.Add(96 * time.Hour), Description: "Venda em dólar"},
		{Gross: "40.000000", Fee: str("1.200000"), OccurredAt: base.Add(120 * time.Hour), Description: "Venda importada 100%", IngestionID: &ingestion},
		{Gross: "55.000000", OccurredAt: base.Add(120 * time.Hour), Description: "Mesmo instante", Kind: "charge", Status: "canceled"},
		// 23:30 de 31/05 em São Paulo = 02:30 UTC de 01/06: pertence a maio no filtro civil.
		{Gross: "70.000000", OccurredAt: time.Date(2026, 6, 1, 2, 30, 0, 0, time.UTC), Description: "Virada do dia"},
		{Gross: "33.000000", OccurredAt: time.Date(2026, 6, 1, 3, 30, 0, 0, time.UTC), Description: "Já em junho"},
		{Gross: "12.000000", OccurredAt: base, Description: "Excluída", Deleted: true},
	}
	for _, seed := range seeds {
		e.seedTx(fx, seed)
	}
	e.seedTx(other, txSeed{Gross: "1.000000", OccurredAt: base, Description: "Venda Alfa de outro cliente"})

	cases := map[string]url.Values{
		"sem filtro":                {},
		"período civil":             {"date_from": {"2026-05-01"}, "date_to": {"2026-05-31"}},
		"instante exato":            {"date_from": {"2026-05-02T00:00:00Z"}, "date_to": {"2026-05-04T12:00:00Z"}},
		"sentido e tipo":            {"direction": {"outflow"}, "kind": {"payment,fee"}},
		"moeda":                     {"currency": {"USD"}},
		"situação":                  {"status": {"pending,canceled"}},
		"conta":                     {"financial_account_id": {fx.AccountID.String()}},
		"busca com curinga literal": {"q": {"100%"}},
		"faixa de valor":            {"min_amount": {"40"}, "max_amount": {"100.000000"}},
		"com taxa":                  {"has_fee": {"true"}},
		"sem taxa e origem":         {"has_fee": {"false"}, "source_kind": {"manual"}},
		"ingestão":                  {"ingestion_id": {ingestion.String()}},
		"competência":               {"date_field": {"competence_date"}, "date_from": {"2026-05-31"}, "date_to": {"2026-05-31"}},
		"sem resultado":             {"q": {"não existe nenhuma assim"}},
		"cliente e empresa":         {"client_id": {fx.ClientID.String()}, "company_id": {fx.CompanyID.String()}},
	}

	scope := fx.Scope()
	for name, query := range cases {
		t.Run(name, func(t *testing.T) {
			e.t = t
			want := e.expectedIDs(scope, query)
			if name == "sem filtro" && len(want) != len(seeds)-1 {
				t.Fatalf("massa inesperada: %d transações visíveis, esperadas %d", len(want), len(seeds)-1)
			}
			if name == "período civil" && len(want) != 8 {
				t.Fatalf("o filtro civil de maio deveria pegar 8 transações (inclusive a das 23:30 locais), pegou %d", len(want))
			}

			t.Run("csv", func(t *testing.T) {
				e.t = t
				report := e.export(scope, TypeTransactions, FormatCSV, bodyFilters(query))
				header, rows := parseCSV(t, e.content(report))
				got := columnValues(rows, columnIndex(t, header, "Identificador"))
				assertSameOrder(t, want, got)
				assertRowCount(t, report, len(want))
			})
			t.Run("xlsx", func(t *testing.T) {
				e.t = t
				report := e.export(scope, TypeTransactions, FormatXLSX, bodyFilters(query))
				file := openXLSX(t, e.content(report))
				rows, err := file.GetRows(sheetData)
				if err != nil {
					t.Fatal(err)
				}
				got := columnValues(rows[1:], columnIndex(t, rows[0], "Identificador"))
				assertSameOrder(t, want, got)
				assertRowCount(t, report, len(want))
			})
			t.Run("pdf", func(t *testing.T) {
				e.t = t
				report := e.export(scope, TypeTransactions, FormatPDF, bodyFilters(query))
				text, pages := pdfText(t, e.content(report))
				assertRowCount(t, report, len(want))
				if pages < 1 {
					t.Fatalf("PDF sem páginas")
				}
				if marker := fmt.Sprintf("Total de registros: %d", len(want)); !strings.Contains(text, marker) {
					t.Fatalf("PDF não traz %q", marker)
				}
			})
		})
	}
}

func assertSameOrder(t *testing.T, want, got []string) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("o arquivo tem %d linhas; o filtro seleciona %d", len(got), len(want))
	}
	for i := range want {
		if want[i] != got[i] {
			t.Fatalf("linha %d: arquivo tem %s; o filtro seleciona %s", i+1, got[i], want[i])
		}
	}
}

func assertRowCount(t *testing.T, report *Report, want int) {
	t.Helper()
	if report.RowCount == nil || *report.RowCount != want {
		t.Fatalf("row_count = %v; esperado %d", report.RowCount, want)
	}
}

func TestExportUsesTheRequesterScopeSnapshot(t *testing.T) {
	e := newEnv(t)
	mine := dbtest.NewFixture(t, e.admin)
	foreign := dbtest.NewFixture(t, e.admin)
	a := e.seedTx(mine, txSeed{Gross: "10.000000", Description: "da carteira"})
	b := e.seedTx(mine, txSeed{Gross: "20.000000", Description: "da carteira", OccurredAt: time.Date(2026, 3, 11, 0, 0, 0, 0, time.UTC)})
	e.seedTx(foreign, txSeed{Gross: "30.000000", Description: "de outra carteira"})

	// O analista restrito pede "tudo", sem filtro de cliente. O worker é irrestrito, mas o arquivo
	// precisa sair só com os clientes da carteira de quem pediu.
	report := e.export(mine.Scope(), TypeTransactions, FormatCSV, nil)
	if report.ClientID != nil {
		t.Fatalf("relatório sem filtro de cliente não deveria ter client_id")
	}
	if report.scopeAll || len(report.scopeClientIDs) != 1 || report.scopeClientIDs[0] != mine.ClientID {
		t.Fatalf("instantâneo de escopo incorreto: all=%v ids=%v", report.scopeAll, report.scopeClientIDs)
	}
	header, rows := parseCSV(t, e.content(report))
	got := columnValues(rows, columnIndex(t, header, "Identificador"))
	assertSameOrder(t, []string{a.String(), b.String()}, got)

	// O pedido de um usuário irrestrito, com o mesmo filtro vazio, enxerga os dois clientes.
	admin := e.export(mine.Unrestricted(), TypeTransactions, FormatCSV,
		map[string]any{"date_from": "2026-03-10", "date_to": "2026-03-11", "q": "carteira"})
	if !admin.scopeAll {
		t.Fatalf("instantâneo de escopo irrestrito não gravado")
	}
	header, rows = parseCSV(t, e.content(admin))
	clients := map[string]bool{}
	for _, value := range columnValues(rows, columnIndex(t, header, "Descrição")) {
		clients[value] = true
	}
	if !clients["da carteira"] || !clients["de outra carteira"] {
		t.Fatalf("exportação irrestrita deveria conter os dois clientes: %v", clients)
	}
}

func TestExportPreservesEdgeValuesNullsAndNeutralizesFormulas(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	base := time.Date(2026, 7, 1, 2, 30, 0, 123456000, time.UTC) // 30/06 23:30 em São Paulo

	tiny := e.seedTx(fx, txSeed{Gross: "0.000001", Net: str("0.000001"), Fee: str("0"), OccurredAt: base, Description: "=HYPERLINK(\"http://x\")"})
	huge := e.seedTx(fx, txSeed{Gross: "99999999999999.999999", Net: str("99999999999999.999999"),
		OccurredAt: base.Add(time.Hour), Description: "+55 11 99999", Counterparty: str("@importador")})
	plain := e.seedTx(fx, txSeed{Gross: "1234.560000", OccurredAt: base.Add(2 * time.Hour), Description: "-10 de desconto",
		Counterparty: str("\tTabulado")})
	fifteen := e.seedTx(fx, txSeed{Gross: "123456789.123456", OccurredAt: base.Add(3 * time.Hour), Description: "Açaí & Cia — São João"})

	t.Run("csv", func(t *testing.T) {
		e.t = t
		report := e.export(fx.Scope(), TypeTransactions, FormatCSV, nil)
		header, rows := parseCSV(t, e.content(report))
		col := func(name string) []string { return columnValues(rows, columnIndex(t, header, name)) }
		assertSameOrder(t, []string{tiny.String(), huge.String(), plain.String(), fifteen.String()}, col("Identificador"))

		assertEqualList(t, "Valor bruto", col("Valor bruto"), []string{"0.000001", "99999999999999.999999", "1234.560000", "123456789.123456"})
		// Líquido desconhecido é célula vazia; taxa zero apurada é "0.000000", não vazio.
		assertEqualList(t, "Valor líquido", col("Valor líquido"), []string{"0.000001", "99999999999999.999999", "", ""})
		assertEqualList(t, "Taxa", col("Taxa"), []string{"0.000000", "", "", ""})
		assertEqualList(t, "Imposto", col("Imposto"), []string{"", "", "", ""})
		assertEqualList(t, "Conta", col("Conta"), []string{"", "", "", ""})
		assertEqualList(t, "Descrição", col("Descrição"),
			[]string{"'=HYPERLINK(\"http://x\")", "'+55 11 99999", "'-10 de desconto", "Açaí & Cia — São João"})
		assertEqualList(t, "Contraparte", col("Contraparte"), []string{"", "'@importador", "'\tTabulado", ""})
		// Instante em ISO 8601 com o deslocamento do fuso da instância e microssegundos preservados.
		if got := col("Data da ocorrência")[0]; got != "2026-06-30T23:30:00.123456-03:00" {
			t.Fatalf("data da ocorrência = %q", got)
		}
		if got := col("Data de competência")[0]; got != "2026-06-30" {
			t.Fatalf("data de competência = %q", got)
		}
		for _, name := range []string{"Sistema de origem", "Registro de origem", "Registro bruto"} {
			for i, value := range col(name) {
				if value == "" {
					t.Fatalf("linha %d sem %s: todo número exportado precisa ser rastreável", i+1, name)
				}
			}
		}
		if got := col("Sentido")[0]; got != "Entrada" {
			t.Fatalf("sentido = %q", got)
		}
	})

	t.Run("xlsx", func(t *testing.T) {
		e.t = t
		report := e.export(fx.Scope(), TypeTransactions, FormatXLSX, nil)
		file := openXLSX(t, e.content(report))
		header, err := file.GetRows(sheetData)
		if err != nil {
			t.Fatal(err)
		}
		cellOf := func(name string, row int) (value string, kind excelize.CellType) {
			column, _ := excelize.ColumnNumberToName(columnIndex(t, header[0], name) + 1)
			ref := fmt.Sprintf("%s%d", column, row)
			value, err := file.GetCellValue(sheetData, ref, excelize.Options{RawCellValue: true})
			if err != nil {
				t.Fatal(err)
			}
			kind, err = file.GetCellType(sheetData, ref)
			if err != nil {
				t.Fatal(err)
			}
			return value, kind
		}
		assertNumeric := func(name string, row int, want string) {
			t.Helper()
			value, kind := cellOf(name, row)
			if kind != excelize.CellTypeUnset && kind != excelize.CellTypeNumber {
				t.Fatalf("%s linha %d deveria ser numérica; tipo %v valor %q", name, row, kind, value)
			}
			got, err := decimal.NewFromString(value)
			if err != nil || !got.Equal(decimal.RequireFromString(want)) {
				t.Fatalf("%s linha %d = %q; esperado exatamente %s", name, row, value, want)
			}
		}
		assertNumeric("Valor bruto", 2, "0.000001")
		assertNumeric("Valor bruto", 4, "1234.56")
		assertNumeric("Valor bruto", 5, "123456789.123456")
		assertNumeric("Taxa", 2, "0")

		// Vinte dígitos significativos não cabem em double: a célula vai como texto, sem perda.
		value, kind := cellOf("Valor bruto", 3)
		if value != "99999999999999.999999" || (kind != excelize.CellTypeSharedString && kind != excelize.CellTypeInlineString) {
			t.Fatalf("valor de borda deveria estar em texto exato; tipo %v valor %q", kind, value)
		}
		if value, _ := cellOf("Valor líquido", 4); value != "" {
			t.Fatalf("líquido desconhecido deveria ser célula vazia, veio %q", value)
		}
		if value, _ := cellOf("Descrição", 2); value != `=HYPERLINK("http://x")` {
			t.Fatalf("descrição alterada no XLSX: %q", value)
		}
		if formula, _ := file.GetCellFormula(sheetData, "S2"); formula != "" {
			t.Fatalf("texto virou fórmula no XLSX: %q", formula)
		}

		// A data é data real do Excel, no horário local.
		rows, err := file.GetRows(sheetData)
		if err != nil {
			t.Fatal(err)
		}
		if got := rows[1][columnIndex(t, rows[0], "Data da ocorrência")]; got != "30/06/2026 23:30:00" {
			t.Fatalf("data formatada = %q", got)
		}
		if got := rows[1][columnIndex(t, rows[0], "Data de competência")]; got != "30/06/2026" {
			t.Fatalf("competência formatada = %q", got)
		}

		meta, err := file.GetRows(sheetMetadata)
		if err != nil {
			t.Fatal(err)
		}
		labels := map[string]string{}
		for _, row := range meta {
			if len(row) >= 2 && row[0] != "" {
				labels[row[0]] = row[1]
			}
		}
		for _, required := range []string{"Relatório", "Período", "Cliente", "Filtros aplicados", "Fontes", "Metodologia",
			"Limitações", "Evidências", "Data de geração", "Responsável", "Total de linhas", "Observações", "Precisão dos valores"} {
			if strings.TrimSpace(labels[required]) == "" {
				t.Fatalf("metadado %q ausente (BR-114): %v", required, labels)
			}
		}
		if labels["Total de linhas"] != "4" {
			t.Fatalf("total de linhas nos metadados = %q", labels["Total de linhas"])
		}
		if !strings.Contains(labels["Precisão dos valores"], "2 célula(s) de valor estão gravadas como texto") {
			t.Fatalf("metadados não registram as células em texto: %q", labels["Precisão dos valores"])
		}
		if !strings.Contains(labels["Fontes"], "4 registro(s) neste arquivo: 0 de arquivo importado (em 0 ingestão(ões)), 4 de lançamento manual") {
			t.Fatalf("fontes não apuradas: %q", labels["Fontes"])
		}
	})

	t.Run("pdf", func(t *testing.T) {
		e.t = t
		report := e.export(fx.Scope(), TypeTransactions, FormatPDF, map[string]any{"direction": "inflow"})
		text, _ := pdfText(t, e.content(report))
		for _, marker := range []string{"Total de registros: 4", "Metodologia", "Limita", "Respons", "Fontes", "Filtros aplicados"} {
			if !strings.Contains(text, marker) {
				t.Fatalf("PDF sem %q", marker)
			}
		}
	})
}

func assertEqualList(t *testing.T, name string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d valores, esperados %d (%v)", name, len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s linha %d = %q; esperado %q", name, i+1, got[i], want[i])
		}
	}
}

func TestExportWithZeroRowsIsValid(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)

	for _, format := range Formats {
		t.Run(format, func(t *testing.T) {
			e.t = t
			report := e.export(fx.Scope(), TypeTransactions, format, nil)
			assertRowCount(t, report, 0)
			data := e.content(report)
			if report.FileSize == nil || *report.FileSize != int64(len(data)) || len(data) == 0 {
				t.Fatalf("file_size = %v; arquivo tem %d bytes", report.FileSize, len(data))
			}
			switch format {
			case FormatCSV:
				header, rows := parseCSV(t, data)
				if len(rows) != 0 || len(header) != len(transactionsDataset(exportFilter{Type: TypeTransactions}).Columns) {
					t.Fatalf("CSV vazio deveria ter só o cabeçalho: %d linhas, %d colunas", len(rows), len(header))
				}
			case FormatXLSX:
				rows, err := openXLSX(t, data).GetRows(sheetData)
				if err != nil || len(rows) != 1 {
					t.Fatalf("XLSX vazio deveria ter só o cabeçalho: %d linhas (%v)", len(rows), err)
				}
			case FormatPDF:
				text, _ := pdfText(t, data)
				if !strings.Contains(text, "Total de registros: 0") || !strings.Contains(text, "Nenhum registro encontrado") {
					t.Fatalf("PDF vazio sem a indicação de nenhum registro")
				}
			}
			if report.Sources[0].Records == nil || *report.Sources[0].Records != 0 {
				t.Fatalf("fontes deveriam registrar zero registros: %+v", report.Sources)
			}
		})
	}
}

func TestGenerateIsIdempotentAndRecordsFile(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	e.seedTx(fx, txSeed{Gross: "10.000000"})
	ctx := ctxT(t)

	created, fields, err := e.service.Create(ctx, fx.Scope(), CreateRequest{Type: TypeTransactions, Format: FormatCSV,
		Filters: map[string]any{"client_id": fx.ClientID.String(), "date_from": "2026-03-01", "date_to": "2026-03-31"},
		Notes:   "  conferência mensal  "}, RequestInfo{RequestID: "req-1"})
	if err != nil || len(fields) > 0 {
		t.Fatalf("criação falhou: %v %+v", err, fields)
	}
	if created.Status != StatusQueued || created.DownloadAvailable {
		t.Fatalf("relatório recém-criado deveria estar enfileirado: %+v", created)
	}
	if created.ClientID == nil || *created.ClientID != fx.ClientID {
		t.Fatalf("client_id deveria vir do filtro")
	}
	if deref(created.PeriodStart) != "2026-03-01" || deref(created.PeriodEnd) != "2026-03-31" {
		t.Fatalf("período = %v a %v", deref(created.PeriodStart), deref(created.PeriodEnd))
	}
	if deref(created.Notes) != "conferência mensal" || created.Methodology == "" || created.Limitations == "" {
		t.Fatalf("metadados do pedido incompletos: %+v", created)
	}
	if created.RequestedBy.ID != fx.UserID || created.RequestedBy.FullName == "" {
		t.Fatalf("responsável incorreto: %+v", created.RequestedBy)
	}
	if len(e.queue.enqueued) != 1 || len(e.queue.notified) != 1 {
		t.Fatalf("esperado um job enfileirado e uma notificação: %+v %v", e.queue.enqueued, e.queue.notified)
	}
	task := e.queue.enqueued[0]
	if task.Queue != "reports" || task.Type != "reports.generate" || task.Key != "reports.generate:"+created.ID.String() ||
		task.ClientID == nil || *task.ClientID != fx.ClientID {
		t.Fatalf("job enfileirado incorreto: %+v", task)
	}
	if payload, ok := task.Payload.(map[string]string); !ok || payload["report_id"] != created.ID.String() {
		t.Fatalf("payload do job incorreto: %#v", task.Payload)
	}

	handler := e.service.JobHandler()
	payload := []byte(`{"report_id":"` + created.ID.String() + `"}`)
	if err := handler(ctx, payload); err != nil {
		t.Fatalf("job falhou: %v", err)
	}
	first := e.reload(created.ID)
	if first.Status != StatusReady || !first.DownloadAvailable || first.GeneratedAt == nil || first.ExpiresAt == nil {
		t.Fatalf("relatório deveria estar pronto: %+v", first)
	}
	if days := first.ExpiresAt.Sub(*first.GeneratedAt).Hours() / 24; days < 29.9 || days > 30.1 {
		t.Fatalf("validade deveria seguir reports.expiration_days (30): %.2f dias", days)
	}
	data := e.content(first)
	if deref(first.ChecksumSHA256) == "" || *first.FileSize != int64(len(data)) || !strings.HasSuffix(deref(first.FileName), ".csv") {
		t.Fatalf("dados do arquivo incompletos: %+v", first)
	}

	if err := handler(ctx, payload); err != nil {
		t.Fatalf("segunda execução do job falhou: %v", err)
	}
	second := e.reload(created.ID)
	if e.storage.puts != 1 {
		t.Fatalf("gerar de novo um relatório pronto regravou o arquivo: %d gravações", e.storage.puts)
	}
	if !second.GeneratedAt.Equal(*first.GeneratedAt) || deref(second.ChecksumSHA256) != deref(first.ChecksumSHA256) {
		t.Fatalf("relatório pronto foi alterado pela segunda execução")
	}

	// Payload ilegível e relatório inexistente não geram repetição infinita.
	if err := handler(ctx, []byte(`{"report_id":"x"}`)); err != nil {
		t.Fatalf("payload inválido deveria ser descartado sem erro: %v", err)
	}
	if err := e.service.Generate(ctx, uuid.New()); err != nil {
		t.Fatalf("relatório inexistente deveria ser descartado sem erro: %v", err)
	}

	var actions []string
	rows, err := e.admin.Query(ctx, `SELECT action FROM activity_logs WHERE entity_type = 'report' AND entity_id = $1 ORDER BY occurred_at, action`, created.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	if actions, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		t.Fatal(err)
	}
	if strings.Join(actions, ",") != "reports.requested,reports.generated" {
		t.Fatalf("trilha do relatório = %v", actions)
	}
}

func TestGenerateFailureIsRetriableAndRecovers(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	e.seedTx(fx, txSeed{Gross: "10.000000"})
	ctx := ctxT(t)

	created, _, err := e.service.Create(ctx, fx.Scope(), CreateRequest{Type: TypeTransactions, Format: FormatXLSX}, RequestInfo{})
	if err != nil {
		t.Fatal(err)
	}
	e.storage.failPut = errors.New("disco cheio em /segredo/interno")
	if err := e.service.Generate(ctx, created.ID); err == nil {
		t.Fatalf("falha de armazenamento deveria devolver erro para o job repetir")
	}
	failed := e.reload(created.ID)
	if failed.Status != StatusFailed || deref(failed.FailureReason) == "" {
		t.Fatalf("relatório deveria estar falho com motivo: %+v", failed)
	}
	if strings.Contains(*failed.FailureReason, "segredo") {
		t.Fatalf("motivo de falha expõe detalhe interno: %q", *failed.FailureReason)
	}

	e.storage.failPut = nil
	if err := e.service.Generate(ctx, created.ID); err != nil {
		t.Fatalf("repetição falhou: %v", err)
	}
	if recovered := e.reload(created.ID); recovered.Status != StatusReady || recovered.FailureReason != nil {
		t.Fatalf("repetição deveria concluir o relatório: %+v", recovered)
	}

	// Falha no enfileiramento desfaz a criação: não sobra relatório órfão.
	e.queue.fail = errors.New("fila indisponível")
	before := countReports(t, e, fx.UserID)
	if _, _, err := e.service.Create(ctx, fx.Scope(), CreateRequest{Type: TypeTransactions, Format: FormatCSV}, RequestInfo{}); err == nil {
		t.Fatalf("criação deveria falhar quando a fila falha")
	}
	if after := countReports(t, e, fx.UserID); after != before {
		t.Fatalf("criação com fila falha deixou relatório gravado")
	}
}

func countReports(t *testing.T, e *env, userID uuid.UUID) int {
	t.Helper()
	var n int
	if err := e.admin.QueryRow(context.Background(), `SELECT count(*) FROM reports WHERE generated_by = $1`, userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPDFAboveRowLimitFailsDefinitively(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	raw := e.seedRaw(fx.ClientID, nil)
	e.exec(`
		INSERT INTO transactions (client_id, company_id, source_kind, source_system, source_record_id, raw_record_id,
		        direction, kind, gross_amount, currency, occurred_at, competence_date, description, status,
		        idempotency_key, justification)
		SELECT $1, $2, 'manual', 'teste', 'lote-' || n, $3, 'inflow', 'sale', n::numeric / 100, 'BRL',
		       timestamptz '2026-01-01 12:00:00+00' + (n || ' minutes')::interval, date '2026-01-01', 'Linha ' || n,
		       'settled', 'lote-' || n, 'massa de teste'
		FROM generate_series(1, $4::int) AS n`, fx.ClientID, fx.CompanyID, raw, PDFMaxRows+1)
	ctx := ctxT(t)

	created, _, err := e.service.Create(ctx, fx.Scope(), CreateRequest{Type: TypeTransactions, Format: FormatPDF}, RequestInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.service.Generate(ctx, created.ID); err != nil {
		t.Fatalf("falha definitiva não deve pedir repetição do job: %v", err)
	}
	failed := e.reload(created.ID)
	if failed.Status != StatusFailed || !strings.Contains(deref(failed.FailureReason), "CSV ou XLSX") {
		t.Fatalf("PDF acima do teto deveria falhar orientando CSV/XLSX: %+v", failed.FailureReason)
	}
	if e.storage.puts != 0 {
		t.Fatalf("PDF recusado não deveria gravar arquivo")
	}

	// O mesmo recorte sai inteiro em CSV, em streaming.
	report := e.export(fx.Scope(), TypeTransactions, FormatCSV, nil)
	assertRowCount(t, report, PDFMaxRows+1)
	_, rows := parseCSV(t, e.content(report))
	if len(rows) != PDFMaxRows+1 {
		t.Fatalf("CSV com %d linhas; esperadas %d", len(rows), PDFMaxRows+1)
	}

	// No limite exato o PDF é gerado.
	within := e.export(fx.Scope(), TypeTransactions, FormatPDF, map[string]any{"min_amount": "0.02"})
	assertRowCount(t, within, PDFMaxRows)
	if _, pages := pdfText(t, e.content(within)); pages < 2 {
		t.Fatalf("PDF de %d linhas deveria ter várias páginas, tem %d", PDFMaxRows, pages)
	}
}

func TestOtherReportTypes(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)
	at := time.Date(2026, 8, 10, 14, 0, 0, 0, time.UTC)

	t.Run("financial_movements", func(t *testing.T) {
		e.t = t
		first := e.seedMovement(fx, "inflow", "500.000000", str("1500.000000"), at, "Depósito")
		second := e.seedMovement(fx, "outflow", "2000.000000", str("-500.000000"), at.Add(time.Hour), "=cmd|' /C calc'!A0")
		e.seedMovement(fx, "inflow", "1.000000", nil, at.AddDate(0, 1, 0), "fora do período")
		e.seedMovement(other, "inflow", "9.000000", nil, at, "outro cliente")

		report := e.export(fx.Scope(), TypeFinancialMovements, FormatCSV, map[string]any{"date_from": "2026-08-10", "date_to": "2026-08-10"})
		header, rows := parseCSV(t, e.content(report))
		assertSameOrder(t, []string{first.String(), second.String()}, columnValues(rows, columnIndex(t, header, "Identificador")))
		// Saldo negativo é número legítimo gerado pelo sistema: não recebe o prefixo de proteção.
		assertEqualList(t, "Saldo após", columnValues(rows, columnIndex(t, header, "Saldo após")), []string{"1500.000000", "-500.000000"})
		assertEqualList(t, "Descrição", columnValues(rows, columnIndex(t, header, "Descrição")), []string{"Depósito", "'=cmd|' /C calc'!A0"})

		outflows := e.export(fx.Scope(), TypeFinancialMovements, FormatXLSX, map[string]any{"direction": []any{"outflow"}})
		sheet, err := openXLSX(t, e.content(outflows)).GetRows(sheetData, excelize.Options{RawCellValue: true})
		if err != nil {
			t.Fatal(err)
		}
		assertSameOrder(t, []string{second.String()}, columnValues(sheet[1:], columnIndex(t, sheet[0], "Identificador")))
		if got := sheet[1][columnIndex(t, sheet[0], "Saldo após")]; got != "-500" {
			t.Fatalf("saldo negativo no XLSX = %q", got)
		}

		pdf := e.export(fx.Scope(), TypeFinancialMovements, FormatPDF, nil)
		if text, _ := pdfText(t, e.content(pdf)); !strings.Contains(text, "Total de registros: 3") {
			t.Fatalf("PDF de movimentações sem o total")
		}
	})

	t.Run("payment_fees", func(t *testing.T) {
		e.t = t
		txID := e.seedTx(fx, txSeed{Gross: "1000.000000", Fee: str("25.000000"), OccurredAt: at})
		deleted := e.seedTx(fx, txSeed{Gross: "1.000000", OccurredAt: at, Deleted: true})
		raw := e.seedRaw(fx.ClientID, nil)
		var feeID uuid.UUID
		err := e.admin.QueryRow(context.Background(), `
			INSERT INTO payment_fees (client_id, transaction_id, fee_type, charged_amount, charged_rate, provider_key, raw_record_id)
			VALUES ($1, $2, 'mdr', 25, 0.025, 'teste', $3) RETURNING id`, fx.ClientID, txID, raw).Scan(&feeID)
		if err != nil {
			t.Fatal(err)
		}
		e.exec(`INSERT INTO payment_fees (client_id, transaction_id, fee_type, charged_amount, provider_key, raw_record_id)
			VALUES ($1, $2, 'gateway', 1, 'teste', $3)`, fx.ClientID, deleted, raw)

		report := e.export(fx.Scope(), TypePaymentFees, FormatCSV, map[string]any{"fee_type": "mdr,gateway"})
		header, rows := parseCSV(t, e.content(report))
		assertSameOrder(t, []string{feeID.String()}, columnValues(rows, columnIndex(t, header, "Identificador")))
		row := rows[0]
		checks := map[string]string{"Valor cobrado": "25.000000", "Alíquota cobrada": "0.02500000", "Valor esperado": "",
			"Diferença": "", "Base do valor esperado": "Sem base de comparação", "Transação": txID.String(), "Tipo de taxa": "MDR"}
		for name, want := range checks {
			if got := row[columnIndex(t, header, name)]; got != want {
				t.Fatalf("%s = %q; esperado %q", name, got, want)
			}
		}
		for _, format := range []string{FormatXLSX, FormatPDF} {
			assertRowCount(t, e.export(fx.Scope(), TypePaymentFees, format, nil), 1)
		}
	})

	t.Run("staging_records", func(t *testing.T) {
		e.t = t
		ingestion := e.seedIngestion(fx, "staged")
		e.exec(`INSERT INTO staging_records (client_id, ingestion_id, row_number, raw_payload, normalized, validation_status, validation_errors)
			VALUES ($1, $2, 2, '{"cells":["01/08/2026","10,00"]}', '{"gross_amount":"10.000000"}', 'valid', '[]'),
			       ($1, $2, 3, '{"cells":["xx","abc"]}', NULL, 'invalid',
			        '[{"field":"amount","code":"invalid_amount","message":"Valor ilegível","severity":"error"},{"field":"occurred_at","code":"invalid_date","message":"Data ilegível","severity":"error"}]'),
			       ($1, $2, 4, '{"cells":["01/08/2026","10,00"]}', '{"gross_amount":"10.000000"}', 'duplicate', '[]')`,
			fx.ClientID, ingestion)
		e.exec(`UPDATE staging_records SET duplicate_of_row_number = 2 WHERE ingestion_id = $1 AND row_number = 4`, ingestion)

		report := e.export(fx.Scope(), TypeStagingRecords, FormatCSV, map[string]any{"ingestion_id": ingestion.String()})
		header, rows := parseCSV(t, e.content(report))
		assertEqualList(t, "Linha", columnValues(rows, columnIndex(t, header, "Linha")), []string{"2", "3", "4"})
		assertEqualList(t, "Situação de validação", columnValues(rows, columnIndex(t, header, "Situação de validação")),
			[]string{"Válida", "Inválida", "Duplicada"})
		if got := rows[1][columnIndex(t, header, "Problemas")]; got != "amount: Valor ilegível; occurred_at: Data ilegível" {
			t.Fatalf("problemas = %q", got)
		}
		if got := rows[2][columnIndex(t, header, "Duplicata de")]; got != "linha 2" {
			t.Fatalf("duplicata de = %q", got)
		}
		if got := rows[0][columnIndex(t, header, "Dados originais")]; !strings.Contains(got, "01/08/2026") {
			t.Fatalf("dados originais = %q", got)
		}
		if report.ClientID == nil || *report.ClientID != fx.ClientID || report.CompanyID != nil {
			t.Fatalf("client_id deveria ser derivado da ingestão: %+v", report)
		}

		invalid := e.export(fx.Scope(), TypeStagingRecords, FormatXLSX,
			map[string]any{"ingestion_id": ingestion.String(), "validation_status": []any{"invalid", "duplicate"}})
		assertRowCount(t, invalid, 2)
		assertRowCount(t, e.export(fx.Scope(), TypeStagingRecords, FormatPDF, map[string]any{"ingestion_id": ingestion.String()}), 3)
	})
}

func TestCreateValidation(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)
	foreignIngestion := e.seedIngestion(other, "staged")
	ctx := ctxT(t)

	cases := []struct {
		name  string
		req   CreateRequest
		field string
		code  string
	}{
		{"tipo inválido", CreateRequest{Type: "audits", Format: "csv"}, "type", "invalid_value"},
		{"formato inválido", CreateRequest{Type: TypeTransactions, Format: "ods"}, "format", "invalid_value"},
		{"filtro desconhecido", CreateRequest{Type: TypeTransactions, Format: "csv", Filters: map[string]any{"categoria": "x"}}, "filters.categoria", "unsupported_filter"},
		{"filtro de outro tipo", CreateRequest{Type: TypeFinancialMovements, Format: "csv", Filters: map[string]any{"kind": "sale"}}, "filters.kind", "unsupported_filter"},
		{"data inválida", CreateRequest{Type: TypeTransactions, Format: "csv", Filters: map[string]any{"date_from": "31/12/2026"}}, "filters.date_from", "invalid_date"},
		{"lista inválida", CreateRequest{Type: TypeTransactions, Format: "csv", Filters: map[string]any{"direction": []any{"inflow", "lateral"}}}, "filters.direction", "invalid_value"},
		{"valor em objeto", CreateRequest{Type: TypeTransactions, Format: "csv", Filters: map[string]any{"q": map[string]any{"a": 1}}}, "filters.q", "invalid_value"},
		{"staging sem ingestão", CreateRequest{Type: TypeStagingRecords, Format: "csv"}, "filters.ingestion_id", "required"},
		{"situação de staging inválida", CreateRequest{Type: TypeStagingRecords, Format: "csv",
			Filters: map[string]any{"ingestion_id": uuid.NewString(), "validation_status": "ok"}}, "filters.validation_status", "invalid_value"},
		{"cliente fora do escopo", CreateRequest{Type: TypeTransactions, Format: "csv", Filters: map[string]any{"client_id": other.ClientID.String()}}, "filters.client_id", "not_found"},
		{"empresa fora do escopo", CreateRequest{Type: TypeTransactions, Format: "csv", Filters: map[string]any{"company_id": other.CompanyID.String()}}, "filters.company_id", "not_found"},
		{"conta fora do escopo", CreateRequest{Type: TypeTransactions, Format: "csv", Filters: map[string]any{"financial_account_id": other.AccountID.String()}}, "filters.financial_account_id", "not_found"},
		{"ingestão fora do escopo", CreateRequest{Type: TypeStagingRecords, Format: "csv", Filters: map[string]any{"ingestion_id": foreignIngestion.String()}}, "filters.ingestion_id", "not_found"},
		{"observação longa", CreateRequest{Type: TypeTransactions, Format: "csv", Notes: strings.Repeat("a", maxNotesLength+1)}, "notes", "too_long"},
	}
	before := countReports(t, e, fx.UserID)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			report, fields, err := e.service.Create(ctx, fx.Scope(), tc.req, RequestInfo{})
			if err != nil {
				t.Fatalf("erro inesperado: %v", err)
			}
			if report != nil {
				t.Fatalf("pedido inválido criou relatório")
			}
			for _, field := range fields {
				if field.Field == tc.field && field.Code == tc.code {
					return
				}
			}
			t.Fatalf("esperado erro %s/%s; veio %+v", tc.field, tc.code, fields)
		})
	}
	if after := countReports(t, e, fx.UserID); after != before || len(e.queue.enqueued) != 0 {
		t.Fatalf("pedidos inválidos deixaram rastro: %d relatórios, %d jobs", after-before, len(e.queue.enqueued))
	}

	// Empresa de um cliente e client_id de outro: os dois visíveis para o irrestrito, mas incoerentes.
	_, fields, err := e.service.Create(ctx, fx.Unrestricted(), CreateRequest{Type: TypeTransactions, Format: "csv",
		Filters: map[string]any{"client_id": fx.ClientID.String(), "company_id": other.CompanyID.String()}}, RequestInfo{})
	if err != nil || len(fields) != 1 || fields[0].Code != "client_mismatch" {
		t.Fatalf("esperado client_mismatch: %v %+v", err, fields)
	}

	// Número em min_amount segue como decimal exato até o filtro gravado.
	report, fields, err := e.service.Create(ctx, fx.Scope(), CreateRequest{Type: TypeTransactions, Format: "csv",
		Filters: map[string]any{"min_amount": json.Number("0.10"), "has_fee": true, "kind": []any{"sale", "charge"},
			"company_id": fx.CompanyID.String(), "currency": "brl"}}, RequestInfo{})
	if err != nil || len(fields) > 0 {
		t.Fatalf("pedido válido recusado: %v %+v", err, fields)
	}
	want := map[string]string{"min_amount": "0.1", "has_fee": "true", "kind": "[charge sale]", "currency": "BRL",
		"company_id": fx.CompanyID.String()}
	for key, value := range want {
		if got := fmt.Sprint(report.Filters[key]); got != value {
			t.Fatalf("filtro gravado %s = %s; esperado %s", key, got, value)
		}
	}
	if report.ClientID == nil || *report.ClientID != fx.ClientID || report.CompanyID == nil || *report.CompanyID != fx.CompanyID {
		t.Fatalf("cliente e empresa deveriam ser derivados do filtro de empresa: %+v", report)
	}
}

func TestSharedStorageKeyIsNotDeletedWhileReferenced(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)

	// Dois CSV sem linhas têm exatamente o mesmo conteúdo e, portanto, a mesma chave.
	first := e.export(fx.Scope(), TypeTransactions, FormatCSV, nil)
	second := e.export(fx.Scope(), TypeTransactions, FormatCSV, nil)
	if *first.storageKey != *second.storageKey {
		t.Fatalf("esperada a mesma chave para conteúdo idêntico")
	}
	key := *first.storageKey

	if err := e.service.Delete(ctx, fx.Scope(), first.ID, RequestInfo{}); err != nil {
		t.Fatal(err)
	}
	if !e.storage.exists(key) {
		t.Fatalf("o arquivo ainda referenciado por outro relatório foi apagado")
	}
	if _, err := e.service.Open(ctx, fx.Scope(), second.ID, RequestInfo{}); err != nil {
		t.Fatalf("o segundo relatório deveria continuar baixável: %v", err)
	}

	// O prazo vence: a rotina expira o segundo e, sem mais referências, apaga o arquivo.
	e.exec(`UPDATE reports SET expires_at = now() - interval '1 minute' WHERE id = $1`, second.ID)
	if _, err := e.service.Open(ctx, fx.Scope(), second.ID, RequestInfo{}); !errors.Is(err, ErrExpired) {
		t.Fatalf("relatório vencido deveria recusar download: %v", err)
	}
	if _, err := e.service.ExpireDue(ctx); err != nil {
		t.Fatal(err)
	}
	if expired := e.reload(second.ID); expired.Status != StatusExpired || expired.storageKey != nil || expired.DownloadAvailable {
		t.Fatalf("relatório deveria estar expirado: %+v", expired)
	}
	if e.storage.exists(key) {
		t.Fatalf("arquivo sem referência deveria ter sido apagado")
	}
}
