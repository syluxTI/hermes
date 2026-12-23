package ingestion

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ledger"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

var balanceMapping = model.Mapping{
	Table: 0, HeaderRow: 0, AmountMode: model.AmountSigned, DateFormat: "dmy", DecimalStyle: "br",
	Columns: columns(model.FieldOccurredAt, 0, model.FieldDescription, 1, model.FieldAmount, 2, model.FieldBalanceAfter, 3),
}

// sameDayStatement monta um extrato tabular em que todas as linhas têm a mesma data, sem hora.
func sameDayStatement(lines ...string) []byte {
	return []byte("Data;Histórico;Valor;Saldo\n" + strings.Join(lines, "\n") + "\n")
}

func (e *env) importStatement(fx dbtest.Fixture, name string, data []byte) *CommitResult {
	e.t.Helper()
	ing := e.accepted(fx, model.TargetBankStatement, name, data)
	e.mustDrain()
	e.mapAndValidate(fx, ing.ID, balanceMapping)
	e.expectStatus(fx, ing.ID, StatusStaged)
	return e.mustCommit(fx, ing.ID)
}

// listedBalances percorre a listagem de movimentações em páginas pequenas e devolve os saldos na ordem entregue.
func (e *env) listedBalances(fx dbtest.Fixture, pageSize int) []string {
	e.t.Helper()
	var out []string
	seen := map[string]bool{}
	cursor := ""
	for {
		items, page, err := e.ledger.ListMovements(ctxT(e.t), fx.Scope(), ledger.MovementFilter{}, pageSize, cursor)
		if err != nil {
			e.t.Fatalf("listagem de movimentações: %v", err)
		}
		for _, item := range items {
			if seen[item.ID.String()] {
				e.t.Fatalf("a paginação repetiu a movimentação %s", item.ID)
			}
			seen[item.ID.String()] = true
			balance := ""
			if item.BalanceAfter != nil {
				balance = *item.BalanceAfter
			}
			out = append(out, balance)
		}
		if !page.HasMore {
			return out
		}
		cursor = page.NextCursor
	}
}

func (e *env) dayBalance(fx dbtest.Fixture, day string) (*ledger.BalancePoint, *ledger.BalanceHistory) {
	e.t.Helper()
	history, err := e.ledger.BalanceHistory(ctxT(e.t), fx.Scope(), fx.AccountID, ledger.BalanceHistoryParams{Granularity: "day"})
	if err != nil {
		e.t.Fatalf("histórico de saldo: %v", err)
	}
	for i := range history.Data {
		if history.Data[i].Date == day {
			return &history.Data[i], history
		}
	}
	return nil, history
}

// A1: extrato com data sem hora grava todos os lançamentos do dia no mesmo instante. O saldo de
// fim de dia tem de ser o do último lançamento do arquivo, e a listagem tem de seguir a ordem do
// arquivo, estável entre páginas.
func TestSameDayOrderFollowsTheFile(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	var lines, want []string
	for i := 1; i <= 8; i++ {
		lines = append(lines, fmt.Sprintf("05/12/2026;Depósito %d;10,00;%d,00", i, 100+10*i))
		want = append([]string{fmt.Sprintf("%d.000000", 100+10*i)}, want...)
	}
	result := e.importStatement(fx, "mesmo-dia.csv", sameDayStatement(lines...))
	if result.Promoted != 8 {
		t.Fatalf("commit: %+v", result)
	}
	point, history := e.dayBalance(fx, "2026-12-05")
	if point == nil || point.Balance != "180.000000" {
		t.Fatalf("saldo de fim de dia: %+v (série %+v)", point, history.Data)
	}
	for _, pageSize := range []int{3, 50} {
		if got := e.listedBalances(fx, pageSize); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("ordem dentro do dia (página de %d): %v, esperado %v", pageSize, got, want)
		}
	}
}

// A1: banco que exporta do mais recente para o mais antigo. A coerência do saldo comprova a ordem
// decrescente: o último lançamento do dia é a primeira linha do arquivo.
func TestSameDayOrderDescendingFile(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	var lines, want []string
	for i := 8; i >= 1; i-- {
		lines = append(lines, fmt.Sprintf("05/12/2026;Depósito %d;10,00;%d,00", i, 100+10*i))
		want = append(want, fmt.Sprintf("%d.000000", 100+10*i))
	}
	result := e.importStatement(fx, "decrescente.csv", sameDayStatement(lines...))
	point, history := e.dayBalance(fx, "2026-12-05")
	if point == nil || point.Balance != "180.000000" {
		t.Fatalf("saldo de fim de dia em arquivo decrescente: %+v (série %+v)", point, history.Data)
	}
	if got := e.listedBalances(fx, 3); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ordem dentro do dia: %v, esperado %v", got, want)
	}
	var order *string
	if err := e.admin.QueryRow(ctxT(t), `SELECT entry_order FROM bank_statements WHERE id = $1`,
		*result.BankStatementID).Scan(&order); err != nil {
		t.Fatal(err)
	}
	if order == nil || *order != orderDescending {
		t.Fatalf("entry_order do extrato: %v", order)
	}
}

// A1: sem evidência de ordem (saldos que não fecham com os valores e uma única data), o saldo do
// dia não é presumido: o ponto não aparece e a data é declarada como não confiável.
func TestSameDayBalanceIsNotPresumedWithoutEvidence(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	e.importStatement(fx, "sem-ordem.csv", sameDayStatement(
		"05/12/2026;Lançamento A;10,00;500,00",
		"05/12/2026;Lançamento B;10,00;130,00",
		"05/12/2026;Lançamento C;10,00;275,00"))
	point, history := e.dayBalance(fx, "2026-12-05")
	if point != nil {
		t.Fatalf("saldo presumido sem evidência de ordem: %+v", point)
	}
	if history.Meta.DataCompleteness.Status != "unavailable" ||
		len(history.Meta.UnreliableDates) != 1 || history.Meta.UnreliableDates[0] != "2026-12-05" {
		t.Fatalf("o dia deveria constar como não confiável: %+v", history.Meta)
	}
	// A listagem continua estável, na ordem do arquivo (posição maior primeiro).
	want := "275.000000,130.000000,500.000000"
	if got := e.listedBalances(fx, 2); strings.Join(got, ",") != want {
		t.Fatalf("ordem dentro do dia: %v, esperado %s", got, want)
	}
}

// A1: transações do mesmo instante saem na ordem do arquivo em todas as páginas e nos dois sentidos.
func TestSameInstantTransactionsFollowTheFile(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	var b strings.Builder
	b.WriteString(csvHeader)
	for i := 1; i <= 7; i++ {
		fmt.Fprintf(&b, "01/12/2026;Venda %d;%d,00;;\n", i, i)
	}
	// A segunda data comprova que o arquivo está em ordem cronológica.
	b.WriteString("02/12/2026;Venda 8;8,00;;\n")
	ing := e.accepted(fx, model.TargetTransactions, "vendas-mesmo-dia.csv", []byte(b.String()))
	e.mustDrain()
	e.mapAndValidate(fx, ing.ID, txMapping)
	if result := e.mustCommit(fx, ing.ID); result.Promoted != 8 {
		t.Fatalf("commit: %+v", result)
	}
	for sort, want := range map[string]string{
		"occurred_at":  "Venda 1,Venda 2,Venda 3,Venda 4,Venda 5,Venda 6,Venda 7,Venda 8",
		"-occurred_at": "Venda 8,Venda 7,Venda 6,Venda 5,Venda 4,Venda 3,Venda 2,Venda 1",
	} {
		var got []string
		cursor := ""
		for {
			filter, errs := txfilter.FromQuery(url.Values{})
			if len(errs) > 0 {
				t.Fatalf("filtro vazio: %v", errs)
			}
			items, page, err := e.ledger.ListTransactions(ctxT(t), fx.Scope(), filter, sort, 3, cursor)
			if err != nil {
				t.Fatalf("listagem (%s): %v", sort, err)
			}
			for _, item := range items {
				got = append(got, item.Description)
			}
			if !page.HasMore {
				break
			}
			cursor = page.NextCursor
		}
		if strings.Join(got, ",") != want {
			t.Fatalf("ordem (%s): %v, esperado %s", sort, got, want)
		}
	}
}

var idMapping = model.Mapping{
	Table: 0, HeaderRow: 0, AmountMode: model.AmountAllInflow, DateFormat: "dmy", DecimalStyle: "br",
	Columns: columns(model.FieldExternalID, 0, model.FieldOccurredAt, 1, model.FieldDescription, 2, model.FieldGrossAmount, 3),
}

func (e *env) stageWithIDs(fx dbtest.Fixture, name, body string) *Ingestion {
	e.t.Helper()
	ing := e.accepted(fx, model.TargetTransactions, name, []byte("NSU;Data;Descrição;Valor\n"+body))
	e.mustDrain()
	e.mapAndValidate(fx, ing.ID, idMapping)
	return e.get(fx, ing.ID)
}

// M1: duas origens da mesma empresa que numeram os registros do mesmo jeito. O arquivo da segunda
// não pode ser descartado em silêncio como "duplicado": o conflito de identificador é explícito.
// Reimportar o mesmo conteúdo continua sendo duplicata.
func TestExternalIDReusedByAnotherSourceIsAConflict(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	first := e.stageWithIDs(fx, "adquirente.csv", "1;01/12/2026;Venda cartão;100,00\n2;02/12/2026;Venda cartão;200,00\n")
	if first.Status != StatusStaged {
		t.Fatalf("primeiro arquivo: %s", first.Status)
	}
	if result := e.mustCommit(fx, first.ID); result.Promoted != 2 {
		t.Fatalf("commit: %+v", result)
	}
	if n := e.expectAllVerified(fx, first.ID); n != 2 {
		t.Fatalf("registros conferidos: %d", n)
	}

	// Outro sistema de origem: mesmos identificadores, datas e valores diferentes, mais um pedido novo.
	second := e.stageWithIDs(fx, "gateway.csv",
		"1;10/12/2026;Pedido loja;35,90\n2;11/12/2026;Pedido loja;48,00\n3;12/12/2026;Pedido loja;15,00\n")
	if second.Status != StatusStaged || second.ValidCount != 1 || second.ErrorCount != 2 || second.DuplicateCount != 0 {
		t.Fatalf("o conflito de identificador não pode virar duplicata: %+v", second)
	}
	bad, _ := e.staging(fx, second.ID, RowInvalid)
	if len(bad) != 2 {
		t.Fatalf("linhas em conflito: %d", len(bad))
	}
	for _, row := range bad {
		if !strings.Contains(string(row.Issues), model.CodeExternalIDConflict) ||
			!strings.Contains(string(row.Issues), "outro conteúdo") ||
			row.DuplicateOf == nil || row.DuplicateOf.Kind != "transaction" || row.DuplicateOf.ID == nil {
			t.Fatalf("linha em conflito sem o motivo ou sem apontar o registro existente: %s %+v", row.Issues, row.DuplicateOf)
		}
	}
	if result := e.mustCommit(fx, second.ID); result.Promoted != 1 || result.SkippedInvalid != 2 {
		t.Fatalf("commit do segundo arquivo: %+v", result)
	}

	// Arquivo só com identificadores em conflito: rejeitado com o motivo certo, não como "já consta na base".
	third := e.stageWithIDs(fx, "gateway-2.csv", "1;10/12/2026;Pedido loja;35,90\n2;11/12/2026;Pedido loja;48,00\n")
	if third.Status != StatusRejected || third.FailureReason == nil || !strings.Contains(*third.FailureReason, "identificador") {
		t.Fatalf("arquivo só com conflitos: %s %v", third.Status, third.FailureReason)
	}

	// Reimportação do conteúdo original (em outro arquivo): duplicata, como antes.
	again := e.stageWithIDs(fx, "adquirente-de-novo.csv",
		"1;01/12/2026;Venda cartão;100,00\n2;02/12/2026;Venda cartão;200,00\n4;03/12/2026;Venda cartão;300,00\n")
	if again.Status != StatusStaged || again.DuplicateCount != 2 || again.ValidCount != 1 || again.ErrorCount != 0 {
		t.Fatalf("reimportação do mesmo conteúdo deveria ser duplicata: %+v", again)
	}
	// Mesmo identificador, mesma data e mesmo valor, só a descrição mudou: continua duplicata.
	cosmetic := e.stageWithIDs(fx, "adquirente-descricao.csv", "1;01/12/2026;VENDA CARTAO CREDITO;100,00\n")
	if cosmetic.Status != StatusRejected || cosmetic.DuplicateCount != 1 || cosmetic.ErrorCount != 0 {
		t.Fatalf("mudança cosmética não é conflito: %+v", cosmetic)
	}
	if n := e.count("transactions", fx.ClientID); n != 3 {
		t.Fatalf("transações: %d", n)
	}
}

// B1: Content-Type da parte multipart com byte inválido em UTF-8 não pode derrubar o upload.
func TestUploadWithInvalidUTF8MimeType(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	file := memFile("extrato.ofx", ofxFile("123456789", "", baseEntries...))
	file.MimeType = "application/x-ofx\xff\xfe"
	results, err := e.svc.Upload(ctxT(t), fx.Scope(), audit(fx), UploadInput{CompanyID: fx.CompanyID,
		FinancialAccountID: &fx.AccountID, Target: model.TargetBankStatement, Files: []UploadFile{file}})
	if err != nil {
		t.Fatalf("upload com Content-Type inválido: %v", err)
	}
	if len(results) != 1 || results[0].Outcome != OutcomeAccepted || results[0].Ingestion.MimeType != "application/octet-stream" {
		t.Fatalf("resultado: %+v", results)
	}
}

// vanishingStorage simula o descarte concorrente do mesmo conteúdo entre o Put e a leitura.
type vanishingStorage struct {
	Storage
	remaining int
}

func (v *vanishingStorage) Verify(ctx context.Context, key string) error {
	if v.remaining > 0 {
		v.remaining--
		return storage.ErrNotFound
	}
	return v.Storage.Verify(ctx, key)
}

// B2: objeto removido por descarte concorrente logo depois do Put cai na repetição do upload.
func TestUploadRetriesWhenObjectVanishesAfterPut(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	e.svc.storage = &vanishingStorage{Storage: e.svc.storage, remaining: 1}
	ing := e.accepted(fx, model.TargetBankStatement, "extrato.ofx", ofxFile("123456789", "", baseEntries...))
	e.mustDrain()
	e.expectStatus(fx, ing.ID, StatusStaged)
}
