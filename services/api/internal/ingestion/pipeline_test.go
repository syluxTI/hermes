package ingestion

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsers"
	"github.com/sylux/hermes/services/api/internal/ingestion/pdfocr"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

var baseEntries = []string{
	ofxEntry("CREDIT", "20261201", "1500.00", "F001", "PIX RECEBIDO JOAO & FILHOS <LTDA>"),
	ofxEntry("DEBIT", "20261202", "-35.90", "F002", "TARIFA PACOTE"),
	ofxEntry("DEBIT", "20261203", "-0.01", "F003", "COMPRA CARTAO"),
}

// Critérios da fase: o mesmo arquivo não duplica, um arquivo diferente com as mesmas linhas só
// promove o que é novo, e todo registro promovido aponta para um raw_record íntegro.
func TestOFXEndToEndAndReimport(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	// F002 repetido em lançamento distinto e um lançamento sem FITID, duas vezes idêntico.
	entries := append(append([]string{}, baseEntries...),
		ofxEntry("DEBIT", "20261203", "-10.00", "F002", "OUTRO LANCAMENTO COM O MESMO FITID"),
		ofxEntry("DEBIT", "20261204", "-5.00", "", "TARIFA AVULSA"),
		ofxEntry("DEBIT", "20261204", "-5.00", "", "TARIFA AVULSA"))
	file := ofxFile("987654321", "1444.09", entries...)

	ing := e.accepted(fx, model.TargetBankStatement, "extrato.ofx", file)
	if ing.Status != StatusUploaded || ing.DetectedFormat != "ofx" || ing.FileSize != int64(len(file)) {
		t.Fatalf("ingestão recém-criada inesperada: %+v", ing)
	}
	if ing.UploadedBy == nil || ing.UploadedBy.ID != fx.UserID {
		t.Fatalf("uploaded_by ausente: %+v", ing.UploadedBy)
	}
	if _, err := e.store.Stat(ctxT(t), mustKey(t, ing.ChecksumSHA256)); err != nil {
		t.Fatalf("o original não está no armazenamento sob a chave do checksum: %v", err)
	}
	e.expectCoreEmpty(fx.ClientID)

	e.mustDrain()
	staged := e.expectStatus(fx, ing.ID, StatusStaged)
	if staged.RowCount != 6 || staged.ValidCount != 5 || staged.DuplicateCount != 1 || staged.ErrorCount != 0 {
		t.Fatalf("contadores da validação: %+v", staged)
	}
	e.expectCoreEmpty(fx.ClientID)

	preview, err := e.svc.Preview(ctxT(t), fx.Scope(), ing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Statements) != 1 || preview.Suggestion != nil || preview.Mapping != nil || len(preview.Tables) != 0 {
		t.Fatalf("prévia de OFX: %+v", preview)
	}
	st := preview.Statements[0]
	if st.AccountID != "****4321" || st.EntryCount != 6 || st.PeriodStart == nil || *st.PeriodStart != "2026-12-01" ||
		st.LedgerBalance == nil || *st.LedgerBalance != "1444.09" {
		t.Fatalf("resumo do extrato (a conta deve vir mascarada): %+v", st)
	}

	records, summary := e.staging(fx, ing.ID, "")
	if summary.Total != 6 || summary.Valid != 5 || summary.Duplicate != 1 {
		t.Fatalf("resumo do staging: %+v", summary)
	}
	dup := records[3]
	if dup.ValidationStatus != RowDuplicate || dup.DuplicateOf == nil || dup.DuplicateOf.Kind != "row" ||
		dup.DuplicateOf.RowNumber == nil || *dup.DuplicateOf.RowNumber != 2 ||
		!strings.Contains(string(dup.Issues), model.CodeDuplicateInFile) {
		t.Fatalf("FITID repetido deveria ser duplicata da linha 2: %+v %s", dup.DuplicateOf, dup.Issues)
	}
	filtered, _ := e.staging(fx, ing.ID, RowDuplicate)
	if len(filtered) != 1 || filtered[0].ID != dup.ID {
		t.Fatalf("filtro de staging por situação: %d", len(filtered))
	}

	key := uuid.NewString()
	result, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: true, IdempotencyKey: key})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if result.Promoted != 5 || result.SkippedDuplicates != 1 || result.SkippedInvalid != 0 || result.BankStatementID == nil ||
		result.Ingestion.Status != StatusImported || result.Ingestion.PromotedCount != 5 || result.Ingestion.ImportedAt == nil {
		t.Fatalf("resultado do commit: %+v", result)
	}
	if n := e.count("financial_movements", fx.ClientID); n != 5 {
		t.Fatalf("movimentações: %d", n)
	}
	if n := e.count("raw_records", fx.ClientID); n != 5 {
		t.Fatalf("raw_records: %d", n)
	}
	if n := e.expectAllVerified(fx, ing.ID); n != 5 {
		t.Fatalf("registros promovidos conferidos: %d", n)
	}

	// Extrato: período e saldo final declarados pelo arquivo; saldo inicial o OFX não declara.
	var start, end, closing, opening *string
	var movements, linked int
	if err := e.admin.QueryRow(ctxT(t),
		`SELECT period_start::text, period_end::text, closing_balance::text, opening_balance::text, movement_count,
			(SELECT count(*) FROM financial_movements m WHERE m.bank_statement_id = s.id)
		 FROM bank_statements s WHERE id = $1`, *result.BankStatementID).Scan(&start, &end, &closing, &opening, &movements, &linked); err != nil {
		t.Fatal(err)
	}
	if start == nil || *start != "2026-12-01" || end == nil || *end != "2026-12-04" || closing == nil ||
		*closing != "1444.090000" || opening != nil || movements != 5 || linked != 5 {
		t.Fatalf("extrato gravado: %v %v %v %v %d %d", start, end, closing, opening, movements, linked)
	}
	var amount, direction string
	var balanceAfter *string
	if err := e.admin.QueryRow(ctxT(t),
		`SELECT amount::text, direction, balance_after::text FROM financial_movements
		 WHERE client_id = $1 AND source_record_id = 'id:F002'`, fx.ClientID).Scan(&amount, &direction, &balanceAfter); err != nil {
		t.Fatal(err)
	}
	if amount != "35.900000" || direction != "outflow" || balanceAfter != nil {
		t.Fatalf("movimentação F002: %s %s %v", amount, direction, balanceAfter)
	}

	// Idempotência do commit: mesma chave devolve o mesmo resultado; outra chave é conflito.
	again, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: true, IdempotencyKey: key})
	if err != nil || again.Promoted != 5 || *again.BankStatementID != *result.BankStatementID {
		t.Fatalf("repetição do commit com a mesma chave: %+v %v", again, err)
	}
	if _, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: true}); !isState(err) {
		t.Fatalf("commit de ingestão já importada deveria ser conflito: %v", err)
	}
	if n := e.count("financial_movements", fx.ClientID); n != 5 {
		t.Fatalf("a repetição do commit duplicou movimentações: %d", n)
	}

	// Mesmo arquivo de novo: duplicate_file apontando a ingestão existente, nada criado.
	repeated := e.upload(fx, model.TargetBankStatement, "extrato (1).ofx", file)
	if repeated.Outcome != OutcomeDuplicateFile || repeated.DuplicateOf == nil || repeated.DuplicateOf.ID != ing.ID || repeated.Ingestion != nil {
		t.Fatalf("reenvio do mesmo arquivo: %+v", repeated)
	}
	if n := e.count("ingestions", fx.ClientID); n != 1 {
		t.Fatalf("reenvio criou ingestão: %d", n)
	}

	// Extrato reexportado com um lançamento a mais: só o novo é promovido.
	longer := ofxFile("987654321", "1244.09", append(append([]string{}, entries...),
		ofxEntry("DEBIT", "20261204", "-200.00", "F099", "TED ENVIADA"))...)
	second := e.accepted(fx, model.TargetBankStatement, "extrato-atualizado.ofx", longer)
	e.mustDrain()
	restaged := e.expectStatus(fx, second.ID, StatusStaged)
	if restaged.ValidCount != 1 || restaged.DuplicateCount != 6 {
		t.Fatalf("contadores do extrato reexportado: %+v", restaged)
	}
	againRecords, _ := e.staging(fx, second.ID, RowDuplicate)
	inLedger := 0
	for _, record := range againRecords {
		if record.DuplicateOf != nil && record.DuplicateOf.Kind == "movement" && record.DuplicateOf.ID != nil {
			inLedger++
		}
	}
	if inLedger != 5 {
		t.Fatalf("duplicatas apontando a movimentação já promovida: %d", inLedger)
	}
	secondResult := e.mustCommit(fx, second.ID)
	if secondResult.Promoted != 1 || secondResult.SkippedDuplicates != 6 {
		t.Fatalf("commit do extrato reexportado: %+v", secondResult)
	}
	if n := e.count("financial_movements", fx.ClientID); n != 6 {
		t.Fatalf("movimentações depois do segundo extrato: %d", n)
	}
	e.expectAllVerified(fx, second.ID)

	// Reprocessar a ingestão importada cria outra, que não promove nada.
	reprocessed, err := e.svc.Reprocess(ctxT(t), fx.Scope(), audit(fx), ing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reprocessed.ID == ing.ID || reprocessed.ReprocessedFromID == nil || *reprocessed.ReprocessedFromID != ing.ID {
		t.Fatalf("reprocessamento de importada: %+v", reprocessed)
	}
	e.mustDrain()
	rejected := e.expectStatus(fx, reprocessed.ID, StatusRejected)
	if rejected.FailureReason == nil || rejected.DuplicateCount != 6 {
		t.Fatalf("reprocessamento deveria terminar sem linha nova: %+v", rejected)
	}
	if n := e.count("financial_movements", fx.ClientID); n != 6 {
		t.Fatalf("reprocessamento duplicou movimentações: %d", n)
	}

	// Trilha de auditoria das transições.
	for _, action := range []string{"ingestion.uploaded", "ingestion.parsed", "ingestion.staged", "ingestion.imported", "ingestion.reprocessed", "ingestion.rejected"} {
		var n int
		if err := e.admin.QueryRow(ctxT(t),
			`SELECT count(*) FROM activity_logs WHERE client_id = $1 AND action = $2`, fx.ClientID, action).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Fatalf("trilha sem a ação %s", action)
		}
	}
	var notified int
	if err := e.admin.QueryRow(ctxT(t),
		`SELECT count(*) FROM notifications WHERE client_id = $1 AND user_id = $2 AND kind = 'ingestion.staged'`,
		fx.ClientID, fx.UserID).Scan(&notified); err != nil {
		t.Fatal(err)
	}
	if notified == 0 {
		t.Fatal("o autor do upload não foi avisado do fim da validação")
	}
}

func mustKey(t *testing.T, checksum string) string {
	t.Helper()
	key, err := storage.KeyFor(checksum)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

const csvHeader = "Data;Descrição;Valor bruto;Taxa;Valor líquido\n"

func decimalCSV() string {
	var b strings.Builder
	b.WriteString(csvHeader)
	b.WriteString("01/12/2026;Menor valor;0,000001;;\n")
	b.WriteString("01/12/2026;Maior valor;99999999999999,999999;;\n")
	b.WriteString("02/12/2026;Milhar brasileiro <b>&</b> \"aspas\";1.234,56;;\n")
	b.WriteString("02/12/2026;Venda com taxa;100,00;2,50;97,50\n")
	for i := 0; i < 10; i++ {
		b.WriteString("03/12/2026;Dez centavos;0,10;;\n")
	}
	b.WriteString("04/12/2026;Sete casas;0,1234567;;\n")
	return b.String()
}

var txMapping = model.Mapping{
	Table: 0, HeaderRow: 0, AmountMode: model.AmountAllInflow, DateFormat: "dmy", DecimalStyle: "br",
	Columns: columns(model.FieldOccurredAt, 0, model.FieldDescription, 1, model.FieldGrossAmount, 2,
		model.FieldFeeAmount, 3, model.FieldNetAmount, 4),
}

// Precisão decimal de borda ponta a ponta, CSV com ponto e vírgula e vírgula decimal.
func TestCSVTransactionsDecimalEdges(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	ing := e.accepted(fx, model.TargetTransactions, "vendas.csv", []byte(decimalCSV()))
	if ing.DetectedFormat != "csv" {
		t.Fatalf("formato detectado: %s", ing.DetectedFormat)
	}
	e.mustDrain()
	e.expectStatus(fx, ing.ID, StatusAwaitingMapping)

	preview, err := e.svc.Preview(ctxT(t), fx.Scope(), ing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Tables) != 1 || preview.Tables[0].ColumnCount != 5 || preview.Tables[0].TotalRows != 16 ||
		len(preview.Tables[0].Headers) != 5 || preview.Tables[0].Headers[2] != "Valor bruto" ||
		preview.Tables[0].Rows[1].RowNumber != 2 || preview.Tables[0].Rows[1].Index != 1 {
		t.Fatalf("prévia da tabela: %+v", preview.Tables)
	}
	if preview.Suggestion == nil || preview.Mapping != nil || len(preview.Fields) == 0 || len(preview.AmountModes) != 5 {
		t.Fatalf("prévia sem sugestão, campos ou modos: %+v", preview)
	}
	if column, ok := preview.Suggestion.Mapping.Columns[model.FieldGrossAmount]; !ok || column != 2 {
		t.Fatalf("a sugestão deveria mapear o valor bruto na coluna 2: %+v", preview.Suggestion.Mapping)
	}

	// Validar sem mapeamento salvo e mapeamento incoerente.
	if _, err := e.svc.RequestValidation(ctxT(t), fx.Scope(), audit(fx), ing.ID); !isState(err) {
		t.Fatalf("validação sem mapeamento salvo deveria ser conflito: %v", err)
	}
	broken := txMapping
	broken.Columns = columns(model.FieldDescription, 1, model.FieldGrossAmount, 42)
	_, err = e.svc.SaveMapping(ctxT(t), fx.Scope(), audit(fx), ing.ID, broken)
	var validation *ValidationError
	if !errors.As(err, &validation) || len(validation.Issues) < 2 {
		t.Fatalf("mapeamento incoerente deveria devolver os erros por campo: %v", err)
	}

	e.mapAndValidate(fx, ing.ID, txMapping)
	staged := e.expectStatus(fx, ing.ID, StatusStaged)
	if staged.RowCount != 15 || staged.ValidCount != 14 || staged.ErrorCount != 1 || staged.WarningCount != 0 {
		t.Fatalf("contadores: %+v", staged)
	}
	bad, _ := e.staging(fx, ing.ID, RowInvalid)
	if len(bad) != 1 || bad[0].RowNumber != 16 || !strings.Contains(string(bad[0].Issues), model.CodeTooManyDecimals) {
		t.Fatalf("a linha de sete casas deveria ser inválida, nunca arredondada: %+v", bad)
	}
	e.expectCoreEmpty(fx.ClientID)

	result := e.mustCommit(fx, ing.ID)
	if result.Promoted != 14 || result.SkippedInvalid != 1 || result.BankStatementID != nil {
		t.Fatalf("commit: %+v", result)
	}
	read := func(description string) string {
		t.Helper()
		var value string
		if err := e.admin.QueryRow(ctxT(t),
			`SELECT gross_amount::text FROM transactions WHERE client_id = $1 AND description = $2 LIMIT 1`,
			fx.ClientID, description).Scan(&value); err != nil {
			t.Fatalf("%s: %v", description, err)
		}
		return value
	}
	for description, want := range map[string]string{
		"Menor valor": "0.000001", "Maior valor": "99999999999999.999999",
		`Milhar brasileiro <b>&</b> "aspas"`: "1234.560000", "Dez centavos": "0.100000",
	} {
		if got := read(description); got != want {
			t.Fatalf("%s: lido %s, esperado %s", description, got, want)
		}
	}
	var sum string
	var ten int
	if err := e.admin.QueryRow(ctxT(t),
		`SELECT sum(gross_amount)::text, count(*) FROM transactions WHERE client_id = $1 AND description = 'Dez centavos'`,
		fx.ClientID).Scan(&sum, &ten); err != nil {
		t.Fatal(err)
	}
	if sum != "1.000000" || ten != 10 {
		t.Fatalf("soma de dez vezes 0,10: %s em %d linhas", sum, ten)
	}
	if n := e.count("transactions", fx.ClientID); n != 14 {
		t.Fatalf("a linha de sete casas não pode ter sido promovida: %d transações", n)
	}
	// Componentes desconhecidos ficam nulos; taxa conhecida vira payment_fee.
	var net, fee *string
	if err := e.admin.QueryRow(ctxT(t),
		`SELECT net_amount::text, fee_amount::text FROM transactions WHERE client_id = $1 AND description = 'Menor valor'`,
		fx.ClientID).Scan(&net, &fee); err != nil {
		t.Fatal(err)
	}
	if net != nil || fee != nil {
		t.Fatalf("líquido e taxa desconhecidos deveriam ser nulos: %v %v", net, fee)
	}
	var charged, expectedSource string
	if err := e.admin.QueryRow(ctxT(t),
		`SELECT pf.charged_amount::text, pf.expected_source FROM payment_fees pf
		 JOIN transactions t ON t.id = pf.transaction_id AND t.raw_record_id = pf.raw_record_id
		 WHERE pf.client_id = $1 AND t.description = 'Venda com taxa' AND t.net_amount = 97.5`, fx.ClientID).
		Scan(&charged, &expectedSource); err != nil {
		t.Fatalf("payment_fee da venda com taxa: %v", err)
	}
	if charged != "2.500000" || expectedSource != "none" || e.count("payment_fees", fx.ClientID) != 1 {
		t.Fatalf("taxa gravada: %s %s", charged, expectedSource)
	}

	if n := e.expectAllVerified(fx, ing.ID); n != 14 {
		t.Fatalf("transações conferidas: %d", n)
	}
	// Uma entrada de trilha por transação, que a linha do tempo do ledger lê.
	var logged int
	if err := e.admin.QueryRow(ctxT(t),
		`SELECT count(*) FROM activity_logs a JOIN transactions t ON t.id::text = a.entity_id
		 WHERE a.client_id = $1 AND a.entity_type = 'transaction' AND a.action = 'transactions.imported'
		   AND a.actor_user_id = $2`, fx.ClientID, fx.UserID).Scan(&logged); err != nil {
		t.Fatal(err)
	}
	if logged != 14 {
		t.Fatalf("trilha por transação: %d", logged)
	}
	var anyID uuid.UUID
	if err := e.admin.QueryRow(ctxT(t), `SELECT id FROM transactions WHERE client_id = $1 LIMIT 1`, fx.ClientID).Scan(&anyID); err != nil {
		t.Fatal(err)
	}
	timeline, err := e.ledger.TransactionTimeline(ctxT(t), fx.Scope(), anyID)
	if err != nil || len(timeline) < 2 {
		t.Fatalf("linha do tempo do ledger: %d eventos, %v", len(timeline), err)
	}

	// O mesmo CSV com BOM e uma linha a mais é outro arquivo: só a linha nova é promovida.
	extended := "\ufeff" + decimalCSV() + "05/12/2026;Linha nova;7,00;;\n"
	second := e.accepted(fx, model.TargetTransactions, "vendas-v2.csv", []byte(extended))
	e.mustDrain()
	e.mapAndValidate(fx, second.ID, txMapping)
	restaged := e.expectStatus(fx, second.ID, StatusStaged)
	if restaged.ValidCount != 1 || restaged.DuplicateCount != 14 || restaged.ErrorCount != 1 {
		t.Fatalf("contadores do CSV reexportado: %+v", restaged)
	}
	secondResult := e.mustCommit(fx, second.ID)
	if secondResult.Promoted != 1 || secondResult.SkippedDuplicates != 14 || e.count("transactions", fx.ClientID) != 15 {
		t.Fatalf("commit do CSV reexportado: %+v", secondResult)
	}
	if e.count("raw_records", fx.ClientID) != 15 {
		t.Fatalf("raw_records: %d", e.count("raw_records", fx.ClientID))
	}
}

// Vírgula americana: milhar com vírgula e decimal com ponto, em CSV separado por vírgula.
func TestCSVAmericanDecimal(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	file := "Date,Description,Amount\n2026-12-01,Wire in,\"1,234.56\"\n2026-12-02,Card fee,-0.10\n2026-12-03,Refund,\"12,345,678.000001\"\n"
	ing := e.accepted(fx, model.TargetBankStatement, "statement.csv", []byte(file))
	e.mustDrain()
	e.mapAndValidate(fx, ing.ID, model.Mapping{
		HeaderRow: 0, AmountMode: model.AmountSigned, DateFormat: "ymd", DecimalStyle: "us",
		Columns: columns(model.FieldOccurredAt, 0, model.FieldDescription, 1, model.FieldAmount, 2),
	})
	e.expectStatus(fx, ing.ID, StatusStaged)
	result := e.mustCommit(fx, ing.ID)
	if result.Promoted != 3 || result.BankStatementID == nil {
		t.Fatalf("commit: %+v", result)
	}
	rows, err := e.admin.Query(ctxT(t),
		`SELECT description, amount::text, direction FROM financial_movements WHERE client_id = $1 ORDER BY occurred_at`, fx.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := [][3]string{{"Wire in", "1234.560000", "inflow"}, {"Card fee", "0.100000", "outflow"}, {"Refund", "12345678.000001", "inflow"}}
	for i := 0; rows.Next(); i++ {
		var got [3]string
		if err := rows.Scan(&got[0], &got[1], &got[2]); err != nil {
			t.Fatal(err)
		}
		if got != want[i] {
			t.Fatalf("movimentação %d: %v, esperado %v", i, got, want[i])
		}
	}
	// Arquivo tabular não declara período nem saldos: ficam nulos, nunca presumidos.
	var start, end, opening, closing *string
	if err := e.admin.QueryRow(ctxT(t),
		`SELECT period_start::text, period_end::text, opening_balance::text, closing_balance::text
		 FROM bank_statements WHERE id = $1`, *result.BankStatementID).Scan(&start, &end, &opening, &closing); err != nil {
		t.Fatal(err)
	}
	if start != nil || end != nil || opening != nil || closing != nil {
		t.Fatalf("extrato tabular com período ou saldo presumido: %v %v %v %v", start, end, opening, closing)
	}
	e.expectAllVerified(fx, ing.ID)
}

func TestXLSXBankStatement(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	book := excelize.NewFile()
	sheet := book.GetSheetName(0)
	rows := [][]any{
		{"Data", "Histórico", "Valor", "Saldo"},
		{"01/12/2026", "PIX RECEBIDO", 1500.0, 1500.0},
		{"02/12/2026", "TARIFA", -35.9, 1464.1},
		{"03/12/2026", "COMPRA", -0.01, 1464.09},
	}
	for i, row := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := book.SetSheetRow(sheet, cell, &row); err != nil {
			t.Fatal(err)
		}
	}
	var buffer bytes.Buffer
	if err := book.Write(&buffer); err != nil {
		t.Fatal(err)
	}
	ing := e.accepted(fx, model.TargetBankStatement, "extrato.xlsx", buffer.Bytes())
	if ing.DetectedFormat != "xlsx" {
		t.Fatalf("formato detectado: %s", ing.DetectedFormat)
	}
	e.mustDrain()
	e.expectStatus(fx, ing.ID, StatusAwaitingMapping)
	preview, err := e.svc.Preview(ctxT(t), fx.Scope(), ing.ID)
	if err != nil {
		t.Fatal(err)
	}
	suggestion := preview.Suggestion
	if suggestion == nil || !suggestion.Complete || suggestion.Mapping.DecimalStyle != "us" {
		t.Fatalf("a sugestão para planilha deveria ser completa e com decimal \"us\": %+v", suggestion)
	}
	// O mapeamento sugerido é salvo sem estilo decimal: o pipeline fixa "us" para planilha.
	mapping := suggestion.Mapping
	mapping.DecimalStyle = ""
	// As três datas do arquivo servem como dia/mês e como mês/dia: a sugestão não escolhe, o operador informa.
	if mapping.DateFormat != "" {
		t.Fatalf("data ambígua não deveria ter formato sugerido: %q", mapping.DateFormat)
	}
	mapping.DateFormat = "dmy"
	e.mapAndValidate(fx, ing.ID, mapping)
	staged := e.expectStatus(fx, ing.ID, StatusStaged)
	if staged.ValidCount+staged.WarningCount != 3 {
		t.Fatalf("contadores: %+v", staged)
	}
	saved, _ := e.svc.Preview(ctxT(t), fx.Scope(), ing.ID)
	if saved.Mapping == nil || saved.Mapping.DecimalStyle != "us" {
		t.Fatalf("mapeamento salvo: %+v", saved.Mapping)
	}
	result := e.mustCommit(fx, ing.ID)
	if result.Promoted != 3 {
		t.Fatalf("commit: %+v", result)
	}
	var amount, direction string
	var balance *string
	if err := e.admin.QueryRow(ctxT(t),
		`SELECT amount::text, direction, balance_after::text FROM financial_movements
		 WHERE client_id = $1 AND description = 'TARIFA'`, fx.ClientID).Scan(&amount, &direction, &balance); err != nil {
		t.Fatal(err)
	}
	if amount != "35.900000" || direction != "outflow" || balance == nil || *balance != "1464.100000" {
		t.Fatalf("movimentação da planilha: %s %s %v", amount, direction, balance)
	}
	e.expectAllVerified(fx, ing.ID)
}

// Critério da fase: arquivo inválido não contamina a base.
func TestInvalidFilesDoNotContaminate(t *testing.T) {
	e := newEnv(t, parsers.New(pdfocr.NewPDF(nil, pdfocr.Options{})))
	fx := e.fx

	t.Run("formato não suportado e arquivo vazio são recusados no upload", func(t *testing.T) {
		in := UploadInput{CompanyID: fx.CompanyID, Target: model.TargetTransactions, Files: []UploadFile{
			memFile("imagem.bin", []byte{0x00, 0x01, 0x02, 0xff, 0xfe, 0x00, 0x10, 0x80, 0x00, 0x00}),
			memFile("vazio.csv", nil),
			memFile("extrato.ofx", ofxFile("1", "", baseEntries...)),
			memFile("grande.csv", bytes.Repeat([]byte("a;b\n"), 5<<20)),
		}}
		results, err := e.svc.Upload(ctxT(t), fx.Scope(), audit(fx), in)
		if err != nil {
			t.Fatal(err)
		}
		codes := []string{"unsupported_format", "empty", "invalid_target", "too_large"}
		for i, result := range results {
			if result.Outcome != OutcomeRejected || result.Reason == nil || result.Code != codes[i] || result.Ingestion != nil {
				t.Fatalf("arquivo %d: %+v", i, result)
			}
		}
		if n := e.count("ingestions", fx.ClientID); n != 0 {
			t.Fatalf("arquivo recusado criou ingestão: %d", n)
		}
	})

	t.Run("arquivo corrompido falha na leitura com motivo", func(t *testing.T) {
		ing := e.accepted(fx, model.TargetTransactions, "relatorio.pdf", []byte("%PDF-1.7\nisto nao e um pdf de verdade\n%%EOF\n"))
		failures := e.drain()
		if len(failures) != 1 || !jobs.IsPermanent(failures[0]) {
			t.Fatalf("a leitura de arquivo corrompido deveria ser erro definitivo: %v", failures)
		}
		failed := e.expectStatus(fx, ing.ID, StatusFailed)
		if failed.FailureReason == nil || *failed.FailureReason == "" {
			t.Fatal("falha de leitura sem motivo")
		}
		if _, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: true}); !isState(err) {
			t.Fatalf("commit de ingestão que falhou: %v", err)
		}
		if _, err := e.svc.Preview(ctxT(t), fx.Scope(), ing.ID); !isState(err) {
			t.Fatalf("prévia de ingestão que falhou: %v", err)
		}
	})

	t.Run("arquivo sem linha válida é rejeitado", func(t *testing.T) {
		file := csvHeader + "ontem;Texto;muito;;\nsem data;Outro;caro;;\n"
		ing := e.accepted(fx, model.TargetTransactions, "lixo.csv", []byte(file))
		e.mustDrain()
		e.mapAndValidate(fx, ing.ID, txMapping)
		rejected := e.expectStatus(fx, ing.ID, StatusRejected)
		if rejected.FailureReason == nil || rejected.ErrorCount != 2 || rejected.ValidCount != 0 {
			t.Fatalf("rejeição: %+v", rejected)
		}
		_, summary := e.staging(fx, ing.ID, "")
		if summary.Invalid != 2 {
			t.Fatalf("as linhas inválidas devem permanecer em staging com o motivo: %+v", summary)
		}
		if _, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: true}); !isState(err) {
			t.Fatalf("commit de ingestão rejeitada: %v", err)
		}
	})

	t.Run("falha no meio do commit desfaz tudo", func(t *testing.T) {
		ing := e.accepted(fx, model.TargetTransactions, "vendas.csv", []byte(decimalCSV()))
		e.mustDrain()
		e.mapAndValidate(fx, ing.ID, txMapping)
		boom := errors.New("falha forçada depois do primeiro lote")
		e.svc.commitHook = func(int) error { return boom }
		_, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: true})
		e.svc.commitHook = nil
		if !errors.Is(err, boom) {
			t.Fatalf("o commit deveria propagar a falha: %v", err)
		}
		e.expectCoreEmpty(fx.ClientID)
		still := e.expectStatus(fx, ing.ID, StatusStaged)
		if still.PromotedCount != 0 || still.ImportedAt != nil {
			t.Fatalf("a ingestão não pode ter avançado: %+v", still)
		}
		records, _ := e.staging(fx, ing.ID, "")
		for _, record := range records {
			if record.Promoted != nil {
				t.Fatal("staging marcado como promovido depois de commit desfeito")
			}
		}
		var logs int
		if err := e.admin.QueryRow(ctxT(t),
			`SELECT count(*) FROM activity_logs WHERE client_id = $1 AND entity_type = 'transaction'`, fx.ClientID).Scan(&logs); err != nil {
			t.Fatal(err)
		}
		if logs != 0 {
			t.Fatalf("trilha de transação gravada por commit desfeito: %d", logs)
		}
	})

	e.expectCoreEmpty(fx.ClientID)
}

func TestIsolationBetweenClients(t *testing.T) {
	e := newEnv(t, nil)
	owner := e.fx
	intruder := e.fixture()
	ing := e.accepted(owner, model.TargetTransactions, "vendas.csv", []byte(decimalCSV()))
	e.mustDrain()
	e.mapAndValidate(owner, ing.ID, txMapping)
	e.expectStatus(owner, ing.ID, StatusStaged)

	ctx := ctxT(t)
	scope := intruder.Scope()
	entry := audit(intruder)
	attempts := map[string]func() error{
		"leitura":        func() error { _, err := e.svc.Get(ctx, scope, ing.ID); return err },
		"prévia":         func() error { _, err := e.svc.Preview(ctx, scope, ing.ID); return err },
		"staging":        func() error { _, _, _, err := e.svc.Staging(ctx, scope, ing.ID, "", 10, ""); return err },
		"mapeamento":     func() error { _, err := e.svc.SaveMapping(ctx, scope, entry, ing.ID, txMapping); return err },
		"validação":      func() error { _, err := e.svc.RequestValidation(ctx, scope, entry, ing.ID); return err },
		"commit":         func() error { _, err := e.commit(intruder, ing.ID, CommitInput{IncludeWarnings: true}); return err },
		"reprocessar":    func() error { _, err := e.svc.Reprocess(ctx, scope, entry, ing.ID); return err },
		"descartar":      func() error { return e.svc.Discard(ctx, scope, entry, ing.ID) },
		"upload alheio":  func() error { return uploadTo(e, intruder, owner.CompanyID, nil) },
		"conta alheia":   func() error { return uploadTo(e, intruder, intruder.CompanyID, &owner.AccountID) },
		"empresa alheia": func() error { return uploadTo(e, intruder, owner.CompanyID, &owner.AccountID) },
	}
	for name, attempt := range attempts {
		if err := attempt(); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s por usuário de outra carteira deveria ser 404: %v", name, err)
		}
	}
	list, _, err := e.svc.List(ctx, scope, ListFilter{})
	if err != nil || len(list) != 0 {
		t.Fatalf("a listagem de outra carteira deveria vir vazia: %d %v", len(list), err)
	}
	mine, _, err := e.svc.List(ctx, owner.Scope(), ListFilter{Query: "VENDAS", Status: StatusStaged})
	if err != nil || len(mine) != 1 || mine[0].ID != ing.ID {
		t.Fatalf("listagem do dono com filtro: %d %v", len(mine), err)
	}
	// Tarefa com cliente trocado não alcança a ingestão de outra carteira.
	foreign := intruder.ClientID
	job := jobs.Job{Type: TaskValidate, ClientID: &foreign, Attempt: 1, MaxAttempts: 5,
		Payload: []byte(fmt.Sprintf(`{"ingestion_id":%q,"attempt":1,"run":1}`, ing.ID))}
	if err := e.svc.HandleValidate(ctx, job); err != nil {
		t.Fatalf("tarefa de outra carteira deveria ser ignorada: %v", err)
	}
	e.expectStatus(owner, ing.ID, StatusStaged)

	// O mesmo arquivo para outro cliente não é duplicata: o checksum é único por cliente.
	other := e.accepted(intruder, model.TargetTransactions, "vendas.csv", []byte(decimalCSV()))
	if other.ID == ing.ID || other.ClientID != intruder.ClientID {
		t.Fatalf("ingestão do segundo cliente: %+v", other)
	}
	e.mustDrain()

	// Descartar a ingestão de um cliente não apaga o original que a do outro ainda usa.
	key := mustKey(t, ing.ChecksumSHA256)
	if err := e.svc.Discard(ctx, intruder.Scope(), audit(intruder), other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Stat(ctx, key); err != nil {
		t.Fatalf("o original compartilhado foi removido: %v", err)
	}
	e.mustCommit(owner, ing.ID)
	if n := e.count("transactions", intruder.ClientID); n != 0 {
		t.Fatalf("transações no cliente errado: %d", n)
	}
}

// uploadTo tenta um upload com o escopo de fx para a empresa e a conta informadas.
func uploadTo(e *env, fx dbtest.Fixture, companyID uuid.UUID, accountID *uuid.UUID) error {
	target := model.TargetTransactions
	if accountID != nil {
		target = model.TargetBankStatement
	}
	_, err := e.svc.Upload(ctxT(e.t), fx.Scope(), audit(fx), UploadInput{
		CompanyID: companyID, FinancialAccountID: accountID, Target: target,
		Files: []UploadFile{memFile("alheio.csv", []byte(decimalCSV()))},
	})
	return err
}

func readTestdata(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.FromSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// ocrParser é um leitor dublê que devolve uma tabela como se viesse de OCR.
type ocrParser struct {
	mu         sync.Mutex
	calls      int
	confidence float64
}

func (p *ocrParser) Parse(context.Context, parsed.Input) (*parsed.File, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	return &parsed.File{
		Format: parsed.FormatPDF,
		Tables: []parsed.Table{{Name: "Página 1", Page: 1, HeaderRow: 0, SourceRows: []int{1, 2, 3},
			Rows: [][]string{{"Data", "Histórico", "Valor"}, {"01/12/2026", "DEPOSITO", "150,00"}, {"02/12/2026", "TARIFA", "-12,50"}}}},
		Pages:    []parsed.Page{{Number: 1, Text: "texto reconhecido"}},
		OCR:      &parsed.OCRInfo{Engine: "dublê", Language: "por", Confidence: p.confidence, PageConfidence: []float64{p.confidence}},
		Warnings: []string{"Texto obtido por OCR: confira os valores."},
		Meta:     map[string]string{"pages": "1"},
	}, nil
}

// BR-014: valor lido por OCR só é promovido com confirmação explícita.
func TestOCRRequiresConfirmation(t *testing.T) {
	parser := &ocrParser{confidence: 0.6}
	e := newEnv(t, parser)
	fx := e.fx
	ing := e.accepted(fx, model.TargetBankStatement, "extrato-digitalizado.pdf", []byte("%PDF-1.4\nconteudo digitalizado "+uuid.NewString()))
	e.mustDrain()
	parsedIng := e.expectStatus(fx, ing.ID, StatusAwaitingMapping)
	if !parsedIng.OCRApplied || parsedIng.OCRConfidence == nil || *parsedIng.OCRConfidence != "0.6000" ||
		len(parsedIng.Warnings) != 1 || parsedIng.Meta["pages"] != "1" {
		t.Fatalf("ingestão lida por OCR: %+v", parsedIng)
	}
	e.mapAndValidate(fx, ing.ID, model.Mapping{
		HeaderRow: 0, AmountMode: model.AmountSigned, DateFormat: "dmy", DecimalStyle: "br",
		Columns: columns(model.FieldOccurredAt, 0, model.FieldDescription, 1, model.FieldAmount, 2),
	})
	e.expectStatus(fx, ing.ID, StatusStaged)
	if _, err := e.svc.Preview(ctxT(t), fx.Scope(), ing.ID); err != nil {
		t.Fatal(err)
	}
	if parser.calls != 1 {
		t.Fatalf("a leitura de PDF deveria ser guardada e não repetida: %d leituras", parser.calls)
	}
	records, _ := e.staging(fx, ing.ID, "")
	if len(records) != 2 || !strings.Contains(string(records[0].Raw), `"page": 1`) && !strings.Contains(string(records[0].Raw), `"page":1`) {
		t.Fatalf("staging do PDF sem a página de origem: %s", records[0].Raw)
	}

	_, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: true})
	if validationCode(err) != model.CodeOCRUnconfirmed {
		t.Fatalf("commit sem confirm_ocr deveria ser recusado com ocr_unconfirmed: %v", err)
	}
	e.expectCoreEmpty(fx.ClientID)
	e.expectStatus(fx, ing.ID, StatusStaged)

	result, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: true, ConfirmOCR: true})
	if err != nil || result.Promoted != 2 || result.Ingestion.OCRConfirmedAt == nil {
		t.Fatalf("commit confirmado: %+v %v", result, err)
	}
	var confirmedBy *uuid.UUID
	var below bool
	if err := e.admin.QueryRow(ctxT(t), `SELECT ocr_confirmed_by FROM ingestions WHERE id = $1`, ing.ID).Scan(&confirmedBy); err != nil {
		t.Fatal(err)
	}
	if err := e.admin.QueryRow(ctxT(t),
		`SELECT (after->>'ocr_below_min_confidence')::bool FROM activity_logs
		 WHERE client_id = $1 AND action = 'ingestion.imported' AND entity_id = $2`, fx.ClientID, ing.ID.String()).Scan(&below); err != nil {
		t.Fatal(err)
	}
	if confirmedBy == nil || *confirmedBy != fx.UserID || !below {
		t.Fatalf("confirmação de OCR não registrada: %v, abaixo do mínimo %v", confirmedBy, below)
	}
	e.expectAllVerified(fx, ing.ID)
}

// Corrida entre importações: outra ingestão promove as mesmas linhas entre a validação e o commit.
func TestCommitRaceBetweenIngestions(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	first := e.accepted(fx, model.TargetTransactions, "a.csv", []byte(decimalCSV()))
	overlap := e.accepted(fx, model.TargetTransactions, "b.csv", []byte(decimalCSV()+"05/12/2026;Linha nova;7,00;;\n"))
	same := e.accepted(fx, model.TargetTransactions, "c.csv", []byte("\ufeff"+decimalCSV()))
	e.mustDrain()
	for _, ing := range []*Ingestion{first, overlap, same} {
		e.mapAndValidate(fx, ing.ID, txMapping)
		if staged := e.expectStatus(fx, ing.ID, StatusStaged); staged.ValidCount < 14 || staged.DuplicateCount != 0 {
			t.Fatalf("as três ingestões deveriam estar validadas sem duplicata: %+v", staged)
		}
	}
	if result := e.mustCommit(fx, first.ID); result.Promoted != 14 {
		t.Fatalf("primeiro commit: %+v", result)
	}

	// Sobreposição parcial: as linhas já promovidas viram duplicata, a nova entra; nada aborta.
	result := e.mustCommit(fx, overlap.ID)
	if result.Promoted != 1 || result.SkippedDuplicates != 14 || result.Ingestion.DuplicateCount != 14 || result.Ingestion.ValidCount != 1 {
		t.Fatalf("commit com sobreposição: %+v", result)
	}
	duplicates, _ := e.staging(fx, overlap.ID, RowDuplicate)
	if len(duplicates) != 14 {
		t.Fatalf("linhas reclassificadas: %d", len(duplicates))
	}
	for _, record := range duplicates {
		if record.DuplicateOf == nil || record.DuplicateOf.Kind != "transaction" || record.DuplicateOf.ID == nil || record.Promoted != nil ||
			!strings.Contains(string(record.Issues), model.CodeDuplicateInLedger) {
			t.Fatalf("duplicata de corrida sem ponteiro: %+v %s", record, record.Issues)
		}
	}
	if tx, raw := e.count("transactions", fx.ClientID), e.count("raw_records", fx.ClientID); tx != 15 || raw != 15 {
		t.Fatalf("a corrida deixou raw_record órfão ou duplicou: %d transações, %d raw_records", tx, raw)
	}

	// Sobreposição total: nada é gravado, a ingestão volta à validação e termina rejeitada.
	if _, err := e.commit(fx, same.ID, CommitInput{IncludeWarnings: true}); !isState(err) {
		t.Fatalf("commit sem nenhuma linha nova deveria ser conflito: %v", err)
	}
	e.expectStatus(fx, same.ID, StatusValidating)
	e.mustDrain()
	e.expectStatus(fx, same.ID, StatusRejected)
	if tx, raw := e.count("transactions", fx.ClientID), e.count("raw_records", fx.ClientID); tx != 15 || raw != 15 {
		t.Fatalf("depois da sobreposição total: %d transações, %d raw_records", tx, raw)
	}
}

// Dois commits simultâneos da mesma ingestão: só um promove.
func TestConcurrentCommits(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	ing := e.accepted(fx, model.TargetBankStatement, "extrato.ofx", ofxFile("55", "", baseEntries...))
	e.mustDrain()
	e.expectStatus(fx, ing.ID, StatusStaged)

	run := func(keys ...string) (results []*CommitResult, failures []error) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		for _, key := range keys {
			wg.Add(1)
			go func(key string) {
				defer wg.Done()
				result, err := e.svc.Commit(context.Background(), fx.Scope(), audit(fx), ing.ID, CommitInput{IncludeWarnings: true, IdempotencyKey: key})
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					failures = append(failures, err)
				} else {
					results = append(results, result)
				}
			}(key)
		}
		wg.Wait()
		return results, failures
	}
	results, failures := run("chave-a", "chave-b", "chave-c")
	if len(results) != 1 || len(failures) != 2 || !isState(failures[0]) || !isState(failures[1]) {
		t.Fatalf("commits concorrentes com chaves diferentes: %d sucessos, falhas %v", len(results), failures)
	}
	if n := e.count("financial_movements", fx.ClientID); n != 3 {
		t.Fatalf("movimentações: %d", n)
	}
	if n := e.count("bank_statements", fx.ClientID); n != 1 {
		t.Fatalf("extratos: %d", n)
	}
	winner := results[0]
	var key string
	for _, candidate := range []string{"chave-a", "chave-b", "chave-c"} {
		if again, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: true, IdempotencyKey: candidate}); err == nil {
			key = candidate
			if again.Promoted != winner.Promoted || *again.BankStatementID != *winner.BankStatementID {
				t.Fatalf("repetição divergente: %+v", again)
			}
		}
	}
	if key == "" {
		t.Fatal("nenhuma chave reproduziu o resultado do commit")
	}
	repeated, failures := run(key, key, key)
	if len(repeated) != 3 || len(failures) != 0 {
		t.Fatalf("repetições simultâneas com a mesma chave: %d sucessos, %v", len(repeated), failures)
	}
	if n := e.count("financial_movements", fx.ClientID); n != 3 {
		t.Fatalf("a repetição duplicou movimentações: %d", n)
	}
}

func TestStateMachineReprocessAndDiscard(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	ctx := ctxT(t)
	ing := e.accepted(fx, model.TargetTransactions, "vendas.csv", []byte(decimalCSV()))

	// Em processamento: nada de prévia, mapeamento, validação ou commit.
	if _, err := e.svc.Preview(ctx, fx.Scope(), ing.ID); !isState(err) {
		t.Fatalf("prévia antes da leitura: %v", err)
	}
	if _, err := e.svc.SaveMapping(ctx, fx.Scope(), audit(fx), ing.ID, txMapping); !isState(err) {
		t.Fatalf("mapeamento antes da leitura: %v", err)
	}
	if _, err := e.svc.Reprocess(ctx, fx.Scope(), audit(fx), ing.ID); !isState(err) {
		t.Fatalf("reprocessar durante a leitura: %v", err)
	}
	e.mustDrain()
	if _, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: true}); !isState(err) {
		t.Fatalf("commit em awaiting_mapping: %v", err)
	}
	if _, err := e.svc.Commit(ctx, fx.Scope(), audit(fx), ing.ID, CommitInput{IncludeWarnings: true}); validationCode(err) == "" {
		t.Fatalf("commit sem Idempotency-Key: %v", err)
	}

	// A tarefa de leitura reexecutada depois de concluída não faz nada.
	job := jobs.Job{Type: TaskParse, ClientID: &fx.ClientID, Attempt: 2, MaxAttempts: 5,
		Payload: []byte(fmt.Sprintf(`{"ingestion_id":%q,"attempt":1}`, ing.ID))}
	if err := e.svc.HandleParse(ctx, job); err != nil {
		t.Fatal(err)
	}
	e.expectStatus(fx, ing.ID, StatusAwaitingMapping)

	e.mapAndValidate(fx, ing.ID, txMapping)
	e.expectStatus(fx, ing.ID, StatusStaged)

	// Novo mapeamento em staged descarta o staging e volta a aguardar validação.
	remapped, err := e.svc.SaveMapping(ctx, fx.Scope(), audit(fx), ing.ID, txMapping)
	if err != nil || remapped.Status != StatusAwaitingMapping || remapped.RowCount != 0 {
		t.Fatalf("mapeamento em staged: %+v %v", remapped, err)
	}
	if _, summary := e.staging(fx, ing.ID, ""); summary.Total != 0 {
		t.Fatalf("o staging anterior deveria ter sido descartado: %+v", summary)
	}
	e.mapAndValidate(fx, ing.ID, txMapping)

	// Só com avisos excluídos e sem linha válida não há o que promover; aqui há linhas válidas.
	// Reprocessar ingestão não importada: mesma ingestão, attempt+1, mapeamento preservado.
	reprocessed, err := e.svc.Reprocess(ctx, fx.Scope(), audit(fx), ing.ID)
	if err != nil || reprocessed.ID != ing.ID || reprocessed.Attempt != 2 || reprocessed.Status != StatusUploaded {
		t.Fatalf("reprocessamento de não importada: %+v %v", reprocessed, err)
	}
	e.mustDrain()
	e.expectStatus(fx, ing.ID, StatusAwaitingMapping)
	preview, err := e.svc.Preview(ctx, fx.Scope(), ing.ID)
	if err != nil || preview.Mapping == nil || preview.Mapping.AmountMode != model.AmountAllInflow {
		t.Fatalf("o mapeamento deveria sobreviver ao reprocessamento: %+v %v", preview, err)
	}
	if _, err := e.svc.RequestValidation(ctx, fx.Scope(), audit(fx), ing.ID); err != nil {
		t.Fatal(err)
	}
	// Segundo pedido enquanto valida é conflito.
	if _, err := e.svc.RequestValidation(ctx, fx.Scope(), audit(fx), ing.ID); !isState(err) {
		t.Fatalf("validação durante a validação: %v", err)
	}
	e.mustDrain()
	staged := e.expectStatus(fx, ing.ID, StatusStaged)
	if staged.ValidCount != 14 {
		t.Fatalf("contadores depois do reprocessamento: %+v", staged)
	}

	// Descarte: apaga o staging, marca discarded e remove o original que ninguém mais usa.
	key := mustKey(t, ing.ChecksumSHA256)
	if err := e.svc.Discard(ctx, fx.Scope(), audit(fx), ing.ID); err != nil {
		t.Fatal(err)
	}
	e.expectStatus(fx, ing.ID, StatusDiscarded)
	if n := e.count("staging_records", fx.ClientID); n != 0 {
		t.Fatalf("staging depois do descarte: %d", n)
	}
	if _, err := e.store.Stat(ctx, key); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("o original descartado e sem outra referência deveria ter sido removido: %v", err)
	}
	if err := e.svc.Discard(ctx, fx.Scope(), audit(fx), ing.ID); err != nil {
		t.Fatalf("descartar de novo deveria ser inócuo: %v", err)
	}
	for name, attempt := range map[string]func() error{
		"commit":      func() error { _, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: true}); return err },
		"validação":   func() error { _, err := e.svc.RequestValidation(ctx, fx.Scope(), audit(fx), ing.ID); return err },
		"mapeamento":  func() error { _, err := e.svc.SaveMapping(ctx, fx.Scope(), audit(fx), ing.ID, txMapping); return err },
		"reprocessar": func() error { _, err := e.svc.Reprocess(ctx, fx.Scope(), audit(fx), ing.ID); return err },
		"prévia":      func() error { _, err := e.svc.Preview(ctx, fx.Scope(), ing.ID); return err },
	} {
		if err := attempt(); !isState(err) {
			t.Fatalf("%s em ingestão descartada deveria ser conflito: %v", name, err)
		}
	}

	// Depois do descarte o mesmo arquivo pode ser enviado de novo, e importado não se descarta.
	again := e.accepted(fx, model.TargetTransactions, "vendas.csv", []byte(decimalCSV()))
	e.mustDrain()
	e.mapAndValidate(fx, again.ID, txMapping)
	withoutWarnings, err := e.commit(fx, again.ID, CommitInput{IncludeWarnings: false})
	if err != nil || withoutWarnings.Promoted != 14 || withoutWarnings.SkippedWarnings != 0 {
		t.Fatalf("commit sem avisos: %+v %v", withoutWarnings, err)
	}
	if err := e.svc.Discard(ctx, fx.Scope(), audit(fx), again.ID); !isState(err) {
		t.Fatalf("descartar ingestão importada deveria ser conflito: %v", err)
	}
	if _, err := e.svc.SaveMapping(ctx, fx.Scope(), audit(fx), again.ID, txMapping); !isState(err) {
		t.Fatalf("mapeamento em ingestão importada: %v", err)
	}
	if n := e.count("transactions", fx.ClientID); n != 14 {
		t.Fatalf("transações: %d", n)
	}

	// OFX não aceita mapeamento.
	ofx := e.accepted(fx, model.TargetBankStatement, "extrato.ofx", ofxFile("77", "", baseEntries...))
	e.mustDrain()
	if _, err := e.svc.SaveMapping(ctx, fx.Scope(), audit(fx), ofx.ID, txMapping); !isState(err) {
		t.Fatalf("mapeamento em OFX: %v", err)
	}
}

// Avisos: linha com aviso só é promovida com include_warnings.
func TestWarningsAndIncludeFlag(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	file := ofxFile("31", "", ofxEntry("CREDIT", "20261201", "10.00", "W1", "NORMAL"), ofxEntry("CREDIT", "20261202", "0.00", "W2", "VALOR ZERO"))
	ing := e.accepted(fx, model.TargetBankStatement, "avisos.ofx", file)
	e.mustDrain()
	staged := e.expectStatus(fx, ing.ID, StatusStaged)
	if staged.ValidCount != 1 || staged.WarningCount != 1 {
		t.Fatalf("contadores: %+v", staged)
	}
	result, err := e.commit(fx, ing.ID, CommitInput{IncludeWarnings: false})
	if err != nil || result.Promoted != 1 || result.SkippedWarnings != 1 {
		t.Fatalf("commit sem avisos: %+v %v", result, err)
	}
	if n := e.count("financial_movements", fx.ClientID); n != 1 {
		t.Fatalf("movimentações: %d", n)
	}

	// Arquivo só com avisos: sem include_warnings não há o que promover e nada muda.
	only := e.accepted(fx, model.TargetBankStatement, "so-avisos.ofx", ofxFile("31", "", ofxEntry("CREDIT", "20261203", "0.00", "W3", "ZERO")))
	e.mustDrain()
	if _, err := e.commit(fx, only.ID, CommitInput{IncludeWarnings: false}); validationCode(err) != "nothing_to_promote" {
		t.Fatalf("commit sem linha promovível: %v", err)
	}
	e.expectStatus(fx, only.ID, StatusStaged)
	if result := e.mustCommit(fx, only.ID); result.Promoted != 1 {
		t.Fatalf("commit com avisos: %+v", result)
	}
}

func TestOFXWithMultipleAccountsIsRejected(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	data := readTestdata(t, "parsers/testdata/ofx/multi_account.ofx")
	ing := e.accepted(fx, model.TargetBankStatement, "multi.ofx", data)
	e.mustDrain()
	rejected := e.expectStatus(fx, ing.ID, StatusRejected)
	if rejected.FailureReason == nil || !strings.Contains(*rejected.FailureReason, "contas diferentes") {
		t.Fatalf("motivo da rejeição: %v", rejected.FailureReason)
	}
	e.expectCoreEmpty(fx.ClientID)
}

func volumeCSV(lines, offset int) []byte {
	var b strings.Builder
	b.WriteString(csvHeader)
	for i := offset; i < offset+lines; i++ {
		fmt.Fprintf(&b, "%02d/11/2026;Venda %d;%d,%02d;;\n", i%28+1, i, i+1, i%100)
	}
	return []byte(b.String())
}

// Volume: mede a validação e o commit de um arquivo grande.
//
// O tempo do commit depende das estatísticas do PostgreSQL para raw_records (ver
// refreshRawRecordStats). O teste mede o regime normal: importa antes um arquivo pequeno e
// atualiza as estatísticas pela conexão administrativa, como o autovacuum faria em produção.
// HERMES_TEST_COLD_STATS=1 pula esse preparo e mede a primeira importação em base vazia.
func TestLargeFileThroughput(t *testing.T) {
	if testing.Short() {
		t.Skip("teste de volume ignorado em -short")
	}
	const lines = 20000
	e := newEnv(t, nil)
	fx := e.fx
	if os.Getenv("HERMES_TEST_COLD_STATS") == "" {
		warm := e.accepted(fx, model.TargetTransactions, "aquecimento.csv", volumeCSV(1500, 1_000_000))
		e.mustDrain()
		e.mapAndValidate(fx, warm.ID, txMapping)
		e.mustCommit(fx, warm.ID)
		for _, table := range []string{"raw_records", "transactions", "staging_records"} {
			if _, err := e.admin.Exec(ctxT(t), `ANALYZE `+table); err != nil {
				t.Fatal(err)
			}
		}
	}
	before := e.count("transactions", fx.ClientID)
	ing := e.accepted(fx, model.TargetTransactions, "volume.csv", volumeCSV(lines, 0))
	e.mustDrain()
	started := time.Now()
	e.mapAndValidate(fx, ing.ID, txMapping)
	validated := time.Since(started)
	staged := e.expectStatus(fx, ing.ID, StatusStaged)
	if staged.ValidCount != lines {
		t.Fatalf("contadores: %+v", staged)
	}
	started = time.Now()
	result := e.mustCommit(fx, ing.ID)
	committed := time.Since(started)
	if result.Promoted != lines || e.count("transactions", fx.ClientID) != before+lines || e.count("raw_records", fx.ClientID) != before+lines {
		t.Fatalf("commit: %+v", result)
	}
	t.Logf("%d linhas: mapeamento+validação em %s, commit em %s", lines, validated.Round(time.Millisecond), committed.Round(time.Millisecond))
	var id uuid.UUID
	if err := e.admin.QueryRow(ctxT(t), `SELECT id FROM transactions WHERE client_id = $1 ORDER BY occurred_at DESC LIMIT 1`, fx.ClientID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	e.expectVerified(fx, "transaction", id)
}
