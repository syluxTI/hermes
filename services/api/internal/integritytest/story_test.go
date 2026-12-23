package integritytest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-pdf/fpdf"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/accounts"
	"github.com/sylux/hermes/services/api/internal/audits"
	"github.com/sylux/hermes/services/api/internal/audits/engine"
	"github.com/sylux/hermes/services/api/internal/contracts"
	"github.com/sylux/hermes/services/api/internal/dashboard"
	"github.com/sylux/hermes/services/api/internal/disputes"
	"github.com/sylux/hermes/services/api/internal/documents"
	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/leakage"
	"github.com/sylux/hermes/services/api/internal/ledger"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/reconciliation"
	"github.com/sylux/hermes/services/api/internal/reports"
)

const (
	periodStart = "2026-03-01"
	periodEnd   = "2026-03-31"
	// O provedor das taxas que chegam por arquivo é "file" (ingestion/commit.go): o contrato da
	// história é com essa contraparte para que a auditoria tenha valor esperado com fonte.
	feeProvider = "file"
)

// sale é uma linha do arquivo de vendas. Os valores estão em decimal com ponto; o arquivo os
// carrega no formato brasileiro. Vazio significa não informado.
type sale struct {
	day, description, gross, fee, net, currency string
	valid                                       bool
}

// As vendas da história: duas moedas, valores de borda (um milionésimo, seis casas, o maior valor
// que NUMERIC(20,6) guarda), linhas idênticas sem identificador e uma linha inválida (sete casas),
// que não pode entrar no núcleo nem ser arredondada.
var sales = []sale{
	{"02/03/2026", "Venda A", "1000.00", "35.00", "965.00", "BRL", true},
	{"03/03/2026", "Venda B", "1000.00", "40.00", "960.00", "BRL", true},
	{"04/03/2026", "Venda C", "1000.00", "20.00", "980.00", "BRL", true},
	{"05/03/2026", "Menor valor", "0.000001", "", "", "BRL", true},
	{"05/03/2026", "Seis casas", "1234567.891234", "", "", "BRL", true},
	{"06/03/2026", "Dez centavos", "0.10", "", "", "BRL", true},
	{"06/03/2026", "Dez centavos", "0.10", "", "", "BRL", true},
	{"06/03/2026", "Dez centavos", "0.10", "", "", "BRL", true},
	{"02/03/2026", "Sale A", "500.00", "25.00", "475.00", "USD", true},
	{"04/03/2026", "Maior valor", "99999999999999.999999", "", "", "USD", true},
	{"04/03/2026", "Um centavo", "0.01", "", "", "USD", true},
	{"07/03/2026", "Sete casas", "0.1234567", "", "", "BRL", false},
}

// entry é um lançamento de extrato, com sinal (negativo é saída).
type entry struct {
	day, description, amount, currency string
}

var statementBRL = []entry{
	{"20260303", "REPASSE ADQUIRENTE VENDA A", "965.00", "BRL"},
	{"20260304", "REPASSE ADQUIRENTE VENDA B", "960.00", "BRL"},
	{"20260305", "REPASSE ADQUIRENTE VENDA C", "980.00", "BRL"},
	{"20260310", "TARIFA PACOTE SERVICOS", "-15.90", "BRL"},
	{"20260312", "TED RECEBIDA", "500.00", "BRL"},
	{"20260320", "ESTORNO TARIFA ADQUIRENTE", "15.00", "BRL"},
}

var statementUSD = []entry{
	{"2026-03-03", "Settlement sale A", "475.00", "USD"},
	{"2026-03-09", "Wire fee", "-0.10", "USD"},
}

func text(value *string) string {
	if value == nil {
		return "desconhecido"
	}
	return *value
}

func br(value string) string { return strings.ReplaceAll(value, ".", ",") }

func salesCSV() []byte {
	var b strings.Builder
	b.WriteString("Data;Descrição;Valor bruto;Taxa;Valor líquido;Moeda\n")
	for _, s := range sales {
		b.WriteString(strings.Join([]string{s.day, s.description, br(s.gross), br(s.fee), br(s.net), s.currency}, ";") + "\n")
	}
	return []byte(b.String())
}

func statementOFX() []byte {
	var b strings.Builder
	b.WriteString("OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\n" +
		"COMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n<OFX>\n" +
		"<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20260401120000[-3:BRT]<LANGUAGE>POR</SONRS></SIGNONMSGSRSV1>\n" +
		"<BANKMSGSRSV1><STMTTRNRS><TRNUID>1<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n<STMTRS><CURDEF>BRL\n" +
		"<BANKACCTFROM><BANKID>0341<BRANCHID>1234<ACCTID>556677<ACCTTYPE>CHECKING</BANKACCTFROM>\n" +
		"<BANKTRANLIST><DTSTART>20260301000000[-3:BRT]<DTEND>20260331000000[-3:BRT]\n")
	for i, e := range statementBRL {
		kind := "CREDIT"
		if strings.HasPrefix(e.amount, "-") {
			kind = "DEBIT"
		}
		b.WriteString("<STMTTRN><TRNTYPE>" + kind + "<DTPOSTED>" + e.day + "100000[-3:BRT]<TRNAMT>" + e.amount +
			"<FITID>INTEG" + string(rune('A'+i)) + "<MEMO>" + e.description + "</STMTTRN>\n")
	}
	b.WriteString("</BANKTRANLIST>\n</STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\n")
	return []byte(b.String())
}

func statementCSV() []byte {
	var b strings.Builder
	b.WriteString("Date,Description,Amount\n")
	for _, e := range statementUSD {
		b.WriteString(e.day + "," + e.description + "," + e.amount + "\n")
	}
	return []byte(b.String())
}

func columns(pairs ...any) map[model.Field]int {
	out := map[model.Field]int{}
	for i := 0; i+1 < len(pairs); i += 2 {
		out[pairs[i].(model.Field)] = pairs[i+1].(int)
	}
	return out
}

// today é a data civil de hoje no fuso da instância, como os serviços a calculam.
func today() string { return time.Now().In(txfilter.Location()).Format(time.DateOnly) }

// TestFinancialIntegrityEndToEnd é a história única: importa → concilia → audita → detecta vazamento
// → abre contestação → registra recuperação → exporta.
func TestFinancialIntegrityEndToEnd(t *testing.T) {
	w := newWorld(t)
	s := &story{world: w}
	s.importFiles()
	s.checkLedger()
	s.checkRawRecords()
	s.checkDashboard("após a importação")
	s.reconcile()
	s.audit()
	s.detectLeakage()
	s.dispute()
	s.recover()
	s.checkStages()
	s.checkDashboard("ao fim da história")
	s.checkLedger()
	s.checkRawRecords()
	s.export()
}

type story struct {
	*world
	usdAccount uuid.UUID
	want       struct {
		gross, fee, net, movIn, movOut money
	}
	auditID                   uuid.UUID
	findingA, findingB, findU uuid.UUID // achados com impacto: Venda A (15,00 BRL), Venda B (20,00 BRL), Sale A (15,00 USD)
	disputeID                 uuid.UUID
	refundMovement            uuid.UUID // crédito de 15,00 BRL no extrato: comprovação da recuperação
}

func (s *story) clientQuery(pairs ...string) url.Values {
	q := url.Values{"client_id": {s.fx.ClientID.String()}}
	for i := 0; i+1 < len(pairs); i += 2 {
		q.Set(pairs[i], pairs[i+1])
	}
	return q
}

// ---------------------------------------------------------------------------------------------
// 1. Importação
// ---------------------------------------------------------------------------------------------

func (s *story) importFiles() {
	t := s.t
	// Totais esperados, em decimal, a partir das linhas de entrada.
	s.want.gross, s.want.fee, s.want.net, s.want.movIn, s.want.movOut = money{}, money{}, money{}, money{}, money{}
	validSales := 0
	for _, row := range sales {
		if !row.valid {
			continue
		}
		validSales++
		s.want.gross.add(row.currency, row.gross)
		if row.fee != "" {
			s.want.fee.add(row.currency, row.fee)
		}
		if row.net != "" {
			s.want.net.add(row.currency, row.net)
		}
	}
	for _, e := range append(append([]entry{}, statementBRL...), statementUSD...) {
		if strings.HasPrefix(e.amount, "-") {
			s.want.movOut.add(e.currency, strings.TrimPrefix(e.amount, "-"))
		} else {
			s.want.movIn.add(e.currency, e.amount)
		}
	}

	// Conta em dólar, criada pelo repositório real de contas (a da fixture é em real).
	user := s.fx.UserID
	account, err := s.accounts.Create(s.ctx(), s.scope(), accounts.Account{CompanyID: s.fx.CompanyID, Kind: "bank_account",
		DisplayName: "Conta USD " + uuid.NewString()[:6], InstitutionName: "Banco Teste", Currency: "USD", Status: "active"},
		nil, accounts.Actor{UserID: &user, RequestID: "integridade"})
	if err != nil {
		t.Fatalf("conta em dólar: %v", err)
	}
	s.usdAccount = account.ID

	result := s.importFile(model.TargetTransactions, nil, "vendas.csv", salesCSV(), &model.Mapping{
		Table: 0, HeaderRow: 0, AmountMode: model.AmountAllInflow, DateFormat: "dmy", DecimalStyle: "br", DefaultKind: "sale",
		Columns: columns(model.FieldOccurredAt, 0, model.FieldDescription, 1, model.FieldGrossAmount, 2,
			model.FieldFeeAmount, 3, model.FieldNetAmount, 4, model.FieldCurrency, 5)})
	if result.Promoted != validSales || result.SkippedInvalid != 1 {
		t.Fatalf("vendas: promovidas %d (esperado %d), inválidas %d (esperado 1)", result.Promoted, validSales, result.SkippedInvalid)
	}
	// A linha de sete casas não entra no núcleo, nem arredondada.
	if n := s.count(`SELECT count(*) FROM transactions WHERE client_id = $1 AND description = 'Sete casas'`, s.fx.ClientID); n != 0 {
		t.Fatalf("a linha inválida contaminou o núcleo: %d transação(ões)", n)
	}

	result = s.importFile(model.TargetBankStatement, &s.fx.AccountID, "extrato-brl.ofx", statementOFX(), nil)
	if result.Promoted != len(statementBRL) {
		t.Fatalf("extrato em real: promovidas %d, esperado %d", result.Promoted, len(statementBRL))
	}
	result = s.importFile(model.TargetBankStatement, &s.usdAccount, "statement-usd.csv", statementCSV(), &model.Mapping{
		HeaderRow: 0, AmountMode: model.AmountSigned, DateFormat: "ymd", DecimalStyle: "us", DefaultCurrency: "USD",
		Columns: columns(model.FieldOccurredAt, 0, model.FieldDescription, 1, model.FieldAmount, 2)})
	if result.Promoted != len(statementUSD) {
		t.Fatalf("extrato em dólar: promovidas %d, esperado %d", result.Promoted, len(statementUSD))
	}

	// Importar de novo o mesmo arquivo não duplica nada: o arquivo é reconhecido.
	again, err := s.ing.Upload(s.ctx(), s.scope(), s.entry(), ingestionUpload(s.fx.CompanyID, "vendas.csv", salesCSV()))
	if err != nil || len(again) != 1 || again[0].Outcome == "accepted" {
		t.Fatalf("reimportação do mesmo arquivo deveria ser reconhecida como duplicada: %v %+v", err, again)
	}

	if err := s.admin.QueryRow(context.Background(), `SELECT id FROM financial_movements WHERE client_id = $1
		AND description = 'ESTORNO TARIFA ADQUIRENTE'`, s.fx.ClientID).Scan(&s.refundMovement); err != nil {
		t.Fatalf("movimentação de estorno: %v", err)
	}
}

// ---------------------------------------------------------------------------------------------
// Razão: resumo × arquivo de entrada × SUM NUMERIC × drilldown
// ---------------------------------------------------------------------------------------------

func (s *story) checkLedger() {
	t := s.t
	client := s.fx.ClientID

	// (a) SUM NUMERIC do banco fecha com o arquivo de entrada.
	same(t, "bruto no banco", s.sqlMoney(`SELECT currency::text, sum(gross_amount)::text FROM transactions
		WHERE client_id = $1 AND deleted_at IS NULL GROUP BY 1`, client), s.want.gross)
	same(t, "taxa no banco", s.sqlMoney(`SELECT currency::text, sum(fee_amount)::text FROM transactions
		WHERE client_id = $1 AND deleted_at IS NULL GROUP BY 1 HAVING count(fee_amount) > 0`, client), s.want.fee)
	same(t, "líquido no banco", s.sqlMoney(`SELECT currency::text, sum(net_amount)::text FROM transactions
		WHERE client_id = $1 AND deleted_at IS NULL GROUP BY 1 HAVING count(net_amount) > 0`, client), s.want.net)
	same(t, "taxas (payment_fees) no banco", s.sqlMoney(`SELECT currency::text, sum(charged_amount)::text FROM payment_fees
		WHERE client_id = $1 GROUP BY 1`, client), s.want.fee)
	same(t, "entradas do extrato no banco", s.sqlMoney(`SELECT currency::text, sum(amount)::text FROM financial_movements
		WHERE client_id = $1 AND direction = 'inflow' GROUP BY 1`, client), s.want.movIn)
	same(t, "saídas do extrato no banco", s.sqlMoney(`SELECT currency::text, sum(amount)::text FROM financial_movements
		WHERE client_id = $1 AND direction = 'outflow' GROUP BY 1`, client), s.want.movOut)

	// (a)+(b) resumo de transações fecha com o arquivo e é reproduzido pela listagem filtrada por moeda.
	filter, errs := txfilter.FromQuery(s.clientQuery())
	if len(errs) > 0 {
		t.Fatalf("filtro: %+v", errs)
	}
	summary, err := s.ledger.SummarizeTransactions(s.ctx(), s.scope(), filter)
	if err != nil {
		t.Fatal(err)
	}
	gross, fee, net := money{}, money{}, money{}
	var total int64
	for _, c := range summary.Totals {
		if c.Outflow != nil || c.Inflow == nil {
			t.Fatalf("todas as vendas são entradas: %+v", c)
		}
		gross.add(c.Currency, c.Inflow.GrossAmount)
		fee.addPtr(c.Currency, c.Inflow.FeeAmount)
		net.addPtr(c.Currency, c.Inflow.NetAmount)
		total += c.Count

		listed := s.transactions(s.clientQuery("currency", c.Currency, "direction", "inflow"))
		lg, lf, ln := money{}, money{}, money{}
		var feeKnown, netKnown int64
		for _, tx := range listed {
			if tx.Currency != c.Currency {
				t.Fatalf("listagem filtrada por %s devolveu %s", c.Currency, tx.Currency)
			}
			lg.add(tx.Currency, tx.GrossAmount)
			lf.addPtr(tx.Currency, tx.FeeAmount)
			ln.addPtr(tx.Currency, tx.NetAmount)
			if tx.FeeAmount != nil {
				feeKnown++
			}
			if tx.NetAmount != nil {
				netKnown++
			}
		}
		if int64(len(listed)) != c.Inflow.Count || feeKnown != c.Inflow.FeeAmountKnown || netKnown != c.Inflow.NetAmountKnown {
			t.Fatalf("contagens do resumo em %s não fecham com a listagem: %d/%d/%d × %+v", c.Currency, len(listed), feeKnown, netKnown, c.Inflow)
		}
		eq(t, "drilldown do bruto em "+c.Currency, lg[c.Currency].String(), c.Inflow.GrossAmount)
		if c.Inflow.FeeAmount != nil {
			eq(t, "drilldown da taxa em "+c.Currency, lf[c.Currency].String(), *c.Inflow.FeeAmount)
		}
		if c.Inflow.NetAmount != nil {
			eq(t, "drilldown do líquido em "+c.Currency, ln[c.Currency].String(), *c.Inflow.NetAmount)
		}
		// Taxa e líquido desconhecidos continuam desconhecidos: nunca viram zero na soma.
		if c.Inflow.FeeAmountKnown == c.Inflow.Count {
			t.Fatalf("em %s há vendas sem taxa informada; o resumo as contou como conhecidas", c.Currency)
		}
	}
	same(t, "resumo: bruto", gross, s.want.gross)
	same(t, "resumo: taxa", fee, s.want.fee)
	same(t, "resumo: líquido", net, s.want.net)
	if total != summary.Count {
		t.Fatalf("contagem do resumo: %d ≠ %d", total, summary.Count)
	}

	// Movimentações.
	movFilter, movErrs := ledger.MovementFilterFromQuery(s.clientQuery())
	if len(movErrs) > 0 {
		t.Fatalf("filtro: %+v", movErrs)
	}
	movSummary, err := s.ledger.SummarizeMovements(s.ctx(), s.scope(), movFilter)
	if err != nil {
		t.Fatal(err)
	}
	in, out := money{}, money{}
	for _, c := range movSummary.Totals {
		for direction, totals := range map[string]*ledger.MovementDirectionTotals{"inflow": c.Inflow, "outflow": c.Outflow} {
			if totals == nil {
				continue
			}
			if direction == "inflow" {
				in.add(c.Currency, totals.Amount)
			} else {
				out.add(c.Currency, totals.Amount)
			}
			listed := money{}
			rows := s.movements(s.clientQuery("currency", c.Currency, "direction", direction))
			for _, m := range rows {
				if m.Currency != c.Currency || m.Direction != direction {
					t.Fatalf("listagem de movimentações vazou %s/%s", m.Currency, m.Direction)
				}
				listed.add(m.Currency, m.Amount)
			}
			if int64(len(rows)) != totals.Count {
				t.Fatalf("contagem de movimentações %s/%s: %d ≠ %d", c.Currency, direction, len(rows), totals.Count)
			}
			eq(t, "drilldown de movimentações "+c.Currency+"/"+direction, listed[c.Currency].String(), totals.Amount)
		}
	}
	same(t, "resumo: entradas do extrato", in, s.want.movIn)
	same(t, "resumo: saídas do extrato", out, s.want.movOut)

	// Taxas.
	feeFilter, feeErrs := ledger.FeeFilterFromQuery(s.clientQuery())
	if len(feeErrs) > 0 {
		t.Fatalf("filtro: %+v", feeErrs)
	}
	feeSummary, err := s.ledger.SummarizePaymentFees(s.ctx(), s.scope(), feeFilter)
	if err != nil {
		t.Fatal(err)
	}
	charged, listedFees := money{}, money{}
	for _, f := range feeSummary.Totals {
		charged.add(f.Currency, f.ChargedAmount)
	}
	for _, f := range s.fees(s.clientQuery()) {
		listedFees.add(f.Currency, f.ChargedAmount)
	}
	same(t, "resumo de taxas", charged, s.want.fee)
	same(t, "drilldown de taxas", listedFees, s.want.fee)
}

// ---------------------------------------------------------------------------------------------
// (d) Todo registro financeiro aponta para um raw_record íntegro e imutável
// ---------------------------------------------------------------------------------------------

func (s *story) checkRawRecords() {
	t := s.t
	client := s.fx.ClientID
	for _, table := range []string{"transactions", "financial_movements", "payment_fees"} {
		if n := s.count(`SELECT count(*) FROM `+table+` x WHERE x.client_id = $1 AND NOT EXISTS (
			SELECT 1 FROM raw_records r WHERE r.id = x.raw_record_id AND r.client_id = x.client_id)`, client); n != 0 {
			t.Fatalf("%d registro(s) de %s sem raw_record do mesmo cliente", n, table)
		}
	}
	txs := s.transactions(s.clientQuery())
	if len(txs) == 0 {
		t.Fatal("nenhuma transação para conferir")
	}
	rawOfTx := map[uuid.UUID]uuid.UUID{}
	for _, tx := range txs {
		source, err := s.ledger.TransactionSource(s.ctx(), s.scope(), tx.ID)
		if err != nil {
			t.Fatalf("origem da transação %s: %v", tx.ID, err)
		}
		if source.Integrity != ledger.IntegrityVerified || source.RawRecord.ID != tx.RawRecordID ||
			source.Ingestion == nil || source.Ingestion.RowNumber == nil {
			t.Fatalf("transação %s (%s): integridade %s, ingestão %+v", tx.ID, tx.Description, source.Integrity, source.Ingestion)
		}
		// O payload preservado traz o valor como veio no arquivo, sem normalização.
		if tx.Description == "Seis casas" && !strings.Contains(string(source.RawRecord.Payload), "1234567,891234") {
			t.Fatalf("o registro bruto não preserva o texto original do valor: %s", source.RawRecord.Payload)
		}
		rawOfTx[tx.ID] = tx.RawRecordID
	}
	for _, m := range s.movements(s.clientQuery()) {
		source, err := s.ledger.MovementSource(s.ctx(), s.scope(), m.ID)
		if err != nil {
			t.Fatalf("origem da movimentação %s: %v", m.ID, err)
		}
		if source.Integrity != ledger.IntegrityVerified || source.RawRecord.ID != m.RawRecordID || source.Ingestion == nil {
			t.Fatalf("movimentação %s (%s): integridade %s", m.ID, m.Description, source.Integrity)
		}
	}
	// A taxa importada nasce da mesma linha da venda: aponta para o mesmo registro bruto, já verificado acima.
	fees := s.fees(s.clientQuery())
	if len(fees) == 0 {
		t.Fatal("nenhuma taxa para conferir")
	}
	for _, f := range fees {
		if raw, ok := rawOfTx[f.TransactionID]; !ok || raw != f.RawRecordID {
			t.Fatalf("taxa %s não aponta para o registro bruto da sua transação", f.ID)
		}
	}
	// Imutável para o papel da aplicação: nem UPDATE nem DELETE.
	raw := txs[0].RawRecordID
	if err := s.appExec(`UPDATE raw_records SET payload = '{"adulterado":true}'::jsonb WHERE id = $1`, raw); err == nil {
		t.Fatal("o papel da aplicação conseguiu alterar um raw_record")
	}
	if err := s.appExec(`UPDATE raw_records SET payload_hash = repeat('0', 64) WHERE id = $1`, raw); err == nil {
		t.Fatal("o papel da aplicação conseguiu alterar o hash de um raw_record")
	}
	if err := s.appExec(`DELETE FROM raw_records WHERE id = $1`, raw); err == nil {
		t.Fatal("o papel da aplicação conseguiu apagar um raw_record")
	}
	if err := s.appExec(`DELETE FROM transactions WHERE id = $1`, txs[0].ID); err == nil {
		t.Fatal("o papel da aplicação conseguiu apagar uma transação")
	}
}

// ---------------------------------------------------------------------------------------------
// 2. Conciliação
// ---------------------------------------------------------------------------------------------

func (s *story) reconcile() {
	t := s.t
	run, fields, err := s.recon.CreateRun(s.ctx(), s.scope(), reconciliation.CreateRunRequest{ClientID: s.fx.ClientID.String(),
		PeriodStart: periodStart, PeriodEnd: periodEnd}, reconciliation.RequestInfo{RequestID: "integridade"})
	if err != nil || len(fields) > 0 {
		t.Fatalf("pedido de conciliação: %v %+v", err, fields)
	}
	s.drain()
	done, err := s.recon.GetRun(s.ctx(), s.scope(), run.ID)
	if err != nil || done.Status != reconciliation.RunCompleted || done.Counts == nil {
		t.Fatalf("conciliação não concluiu: %v %+v", err, done)
	}
	validSales := 0
	for _, row := range sales {
		if row.valid {
			validSales++
		}
	}
	if done.Counts.Transactions != validSales || done.Counts.Movements != len(statementBRL)+len(statementUSD) {
		t.Fatalf("a conciliação não alcançou todos os registros: %+v", done.Counts)
	}

	// Cada resultado é de uma moeda só, e a diferença é exatamente transação − movimentação.
	active := true
	items := s.reconItems(reconciliation.ItemFilter{RunID: &run.ID, Active: &active})
	if len(items) != done.Counts.Items {
		t.Fatalf("resultados listados %d ≠ contagem da execução %d", len(items), done.Counts.Items)
	}
	matchedTx := map[string]bool{}
	matchedGross, matchedMovements := money{}, money{}
	for _, item := range items {
		for _, r := range append(append([]reconciliation.RecordRef{}, item.Transactions...), item.Movements...) {
			if r.Currency != item.Currency {
				t.Fatalf("resultado %s em %s reúne registro em %s", item.ID, item.Currency, r.Currency)
			}
		}
		if item.TransactionAmount != nil && item.MovementAmount != nil {
			if item.AmountDifference == nil {
				t.Fatalf("resultado %s tem os dois lados e nenhuma diferença apurada", item.ID)
			}
			eq(t, "diferença do resultado "+item.ID.String(), *item.AmountDifference,
				dec(*item.TransactionAmount).Sub(dec(*item.MovementAmount)).String())
		}
		if len(item.Transactions) > 0 && len(item.Movements) > 0 {
			for _, r := range item.Transactions {
				matchedTx[r.Description] = true
				matchedGross.add(r.Currency, r.Amount)
			}
			for _, r := range item.Movements {
				matchedMovements.add(r.Currency, r.Amount)
			}
		}
	}
	// (a) o que foi associado fecha com o arquivo: as vendas com repasse somam o bruto delas, e os
	// repasses associados somam exatamente o líquido informado no arquivo de vendas, por moeda.
	same(t, "conciliação: bruto das vendas associadas", matchedGross, money{"BRL": dec("3000.00"), "USD": dec("500.00")})
	same(t, "conciliação: repasses associados = líquido do arquivo", matchedMovements, s.want.net)
	// As três vendas em real e a venda em dólar têm o repasse líquido no extrato.
	for _, description := range []string{"Venda A", "Venda B", "Venda C", "Sale A"} {
		if !matchedTx[description] {
			t.Fatalf("%s deveria ter sido associada ao repasse do extrato", description)
		}
	}

	// Resumo por estado: (c) por moeda, sem total geral; (a) a soma dos estados fecha com o razão;
	// (b) cada linha é reproduzida pela listagem de transações filtrada por estado e moeda.
	summary, err := s.recon.Summary(s.ctx(), s.scope(), reconciliation.SummaryFilter{ClientID: &s.fx.ClientID})
	if err != nil {
		t.Fatal(err)
	}
	txTotal := money{}
	seen := map[[2]string]bool{}
	for _, st := range summary.Transactions {
		key := [2]string{st.Status, st.Currency}
		if seen[key] {
			t.Fatalf("estado e moeda repetidos no resumo: %v", key)
		}
		seen[key] = true
		txTotal.add(st.Currency, st.Amount)
		t.Logf("conciliação · transações %s em %s: %d registro(s), %s", st.Status, st.Currency, st.Count, st.Amount)
		listed := money{}
		rows := s.transactions(s.clientQuery("reconciliation_status", st.Status, "currency", st.Currency))
		for _, tx := range rows {
			listed.add(tx.Currency, tx.GrossAmount)
		}
		if len(rows) != st.Count {
			t.Fatalf("conciliação %s/%s: %d transações listadas ≠ %d", st.Status, st.Currency, len(rows), st.Count)
		}
		eq(t, "drilldown da conciliação "+st.Status+"/"+st.Currency, listed[st.Currency].String(), st.Amount)
	}
	same(t, "conciliação: soma dos estados das transações", txTotal, s.want.gross)

	movTotal, accountTotal := money{}, money{}
	for _, st := range summary.Movements {
		movTotal.add(st.Currency, st.Amount)
		t.Logf("conciliação · movimentações %s em %s: %d registro(s), %s", st.Status, st.Currency, st.Count, st.Amount)
		if st.Status == "unreconciled" {
			continue
		}
		// Drilldown pelos resultados vigentes naquele estado e moeda.
		listed := decimal.Zero
		n := 0
		for _, item := range s.reconItems(reconciliation.ItemFilter{ClientID: &s.fx.ClientID, Statuses: []string{st.Status},
			Currency: st.Currency, Active: &active}) {
			for _, m := range item.Movements {
				listed = listed.Add(dec(m.Amount))
				n++
			}
		}
		if n != st.Count {
			t.Fatalf("conciliação de movimentações %s/%s: %d listadas ≠ %d", st.Status, st.Currency, n, st.Count)
		}
		eq(t, "drilldown da conciliação de movimentações "+st.Status+"/"+st.Currency, listed.String(), st.Amount)
	}
	all := money{}
	for c, v := range s.want.movIn {
		all[c] = all[c].Add(v)
	}
	for c, v := range s.want.movOut {
		all[c] = all[c].Add(v)
	}
	same(t, "conciliação: soma dos estados das movimentações", movTotal, all)
	for _, a := range summary.Accounts {
		accountTotal.add(a.Currency, a.Amount)
		// Uma conta é de uma moeda: o total da conta em dólar nunca aparece em real.
		if (a.FinancialAccountID == s.usdAccount) != (a.Currency == "USD") {
			t.Fatalf("total por conta mistura moedas: %+v", a)
		}
	}
	same(t, "conciliação: soma por conta", accountTotal, all)
}

// ---------------------------------------------------------------------------------------------
// 3. Auditoria
// ---------------------------------------------------------------------------------------------

func contractPDF(t *testing.T) []byte {
	t.Helper()
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetCompression(false)
	pdf.AddPage()
	pdf.SetFont("Helvetica", "", 12)
	pdf.Cell(0, 10, "Contrato de credenciamento - teste de integridade "+uuid.NewString())
	pdf.Ln(12)
	pdf.Cell(0, 10, "Clausula 4.2 - A taxa de desconto sera de 2,00% sobre o valor bruto de cada venda.")
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func opt[T any](v T) contracts.Opt[T] { return contracts.Opt[T]{Set: true, Value: v} }

func (s *story) audit() {
	t := s.t
	info := audits.RequestInfo{RequestID: "integridade"}
	user := s.fx.UserID
	actor := contracts.Actor{UserID: &user, RequestID: "integridade"}

	// Pré-requisitos montados pelos serviços reais: o contrato (documento na biblioteca), a cláusula
	// de 2% com página e trecho, validada por uma pessoa.
	doc, err := s.docs.Create(s.ctx(), s.scope(), s.entry(), documents.Metadata{CompanyID: &s.fx.CompanyID, DocType: "contract",
		Title: "Contrato de credenciamento"}, documents.Upload{Name: "contrato.pdf", MimeType: "application/pdf",
		Content: bytes.NewReader(contractPDF(t))})
	if err != nil {
		t.Fatalf("documento do contrato: %v", err)
	}
	s.drain()
	contract, err := s.contracts.Create(s.ctx(), s.scope(), contracts.ContractInput{CompanyID: s.fx.CompanyID,
		Title: "Credenciamento", CounterpartyName: feeProvider, CounterpartyKind: "acquirer", EffectiveFrom: "2025-01-01"}, actor)
	if err != nil {
		t.Fatalf("contrato: %v", err)
	}
	clause, err := s.contracts.CreateClause(s.ctx(), s.scope(), contract.ID, contracts.ClauseInput{
		ClauseType: opt("fee_rate"), Label: opt("Taxa de desconto"), ValidFrom: opt("2025-01-01"), Unit: opt("percent"),
		ValueRate: opt(contracts.Decimal("2.00")), DocumentID: opt(doc.ID), PageNumber: opt(1),
		TextExcerpt: opt("A taxa de desconto sera de 2,00% sobre o valor bruto de cada venda.")}, actor)
	if err != nil {
		t.Fatalf("cláusula: %v", err)
	}
	if _, err := s.contracts.ValidateClause(s.ctx(), s.scope(), clause.ID, "validate", "conferido com o contrato", actor); err != nil {
		t.Fatalf("validação da cláusula: %v", err)
	}

	created, fields, err := s.audits.CreateAudit(s.ctx(), s.scope(), audits.CreateAuditRequest{ClientID: s.fx.ClientID.String(),
		PeriodStart: periodStart, PeriodEnd: periodEnd, Run: true}, info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("criação da auditoria: %v %+v", err, fields)
	}
	s.auditID = created.ID
	s.drain()
	audit, err := s.audits.GetAudit(s.ctx(), s.scope(), s.auditID)
	if err != nil || audit.Status != audits.StatusInReview {
		t.Fatalf("auditoria não ficou em revisão: %v %+v", err, audit)
	}

	// Esperado, em decimal, a partir do arquivo: 2% do bruto de cada venda com taxa informada.
	wantExpected, wantDifference := money{}, money{}
	rate := dec("0.02")
	for _, row := range sales {
		if !row.valid || row.fee == "" {
			continue
		}
		exp := dec(row.gross).Mul(rate)
		wantExpected[row.currency] = wantExpected[row.currency].Add(exp)
		wantDifference[row.currency] = wantDifference[row.currency].Add(dec(row.fee).Sub(exp))
	}

	// Totais da auditoria: por moeda; analisado = taxas do arquivo; cobrado − esperado = diferença;
	// cada total é reproduzido pela listagem de achados filtrada por auditoria e moeda.
	analyzed, expectedTotal, difference := money{}, money{}, money{}
	for _, c := range audit.Totals {
		analyzed.add(c.Currency, c.AnalyzedAmount)
		t.Logf("auditoria em %s: %d achado(s), analisado %s, esperado %v, diferença %v, impacto %v", c.Currency, c.FindingCount,
			c.AnalyzedAmount, text(c.ExpectedAmount), text(c.DifferenceAmount), text(c.FinancialImpact))
		expectedTotal.addPtr(c.Currency, c.ExpectedAmount)
		difference.addPtr(c.Currency, c.DifferenceAmount)
		if c.ComparedChargedAmount == nil || c.ExpectedAmount == nil || c.DifferenceAmount == nil {
			t.Fatalf("auditoria em %s sem valores comparados: %+v", c.Currency, c)
		}
		eq(t, "cobrado − esperado em "+c.Currency, *c.DifferenceAmount,
			dec(*c.ComparedChargedAmount).Sub(dec(*c.ExpectedAmount)).String())

		list := s.auditFindings(audits.FindingFilter{AuditID: &s.auditID, Currency: c.Currency})
		charged, exp, diff, impact := decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero
		hasImpact := false
		for _, f := range list {
			if f.Currency != c.Currency {
				t.Fatalf("achados filtrados por %s devolveram %s", c.Currency, f.Currency)
			}
			charged = charged.Add(dec(f.ChargedValue))
			if f.ExpectedValue != nil {
				exp = exp.Add(dec(*f.ExpectedValue))
				diff = diff.Add(dec(*f.DifferenceValue))
				// (b) o número do achado é reproduzível: cobrado − esperado = diferença.
				eq(t, "diferença do achado", *f.DifferenceValue, dec(f.ChargedValue).Sub(dec(*f.ExpectedValue)).String())
				if f.ExpectedSource == engine.SourceNone {
					t.Fatalf("achado %s com valor esperado e sem fonte", f.ID)
				}
			}
			if f.FinancialImpact != nil {
				impact = impact.Add(dec(*f.FinancialImpact))
				hasImpact = true
			}
			// (d) o achado aponta para o registro bruto da taxa auditada.
			if n := s.count(`SELECT count(*) FROM payment_fees pf WHERE pf.id = $1 AND pf.raw_record_id = $2 AND pf.client_id = $3`,
				f.PaymentFeeID, f.RawRecordID, s.fx.ClientID); n != 1 {
				t.Fatalf("achado %s não aponta para o registro bruto da taxa", f.ID)
			}
		}
		if int64(len(list)) != c.FindingCount {
			t.Fatalf("achados em %s: %d listados ≠ %d", c.Currency, len(list), c.FindingCount)
		}
		eq(t, "drilldown do analisado em "+c.Currency, charged.String(), c.AnalyzedAmount)
		eq(t, "drilldown do esperado em "+c.Currency, exp.String(), *c.ExpectedAmount)
		eq(t, "drilldown da diferença em "+c.Currency, diff.String(), *c.DifferenceAmount)
		if (c.FinancialImpact != nil) != hasImpact {
			t.Fatalf("impacto em %s: total %v × achados com impacto %v", c.Currency, c.FinancialImpact, hasImpact)
		}
		if hasImpact {
			eq(t, "drilldown do impacto em "+c.Currency, impact.String(), *c.FinancialImpact)
		}
	}
	same(t, "auditoria: analisado = taxas do arquivo", analyzed, s.want.fee)
	same(t, "auditoria: esperado = 2% do bruto", expectedTotal, wantExpected)
	same(t, "auditoria: diferença", difference, wantDifference)

	// Os três achados com cobrança acima do contrato: Venda A (15,00), Venda B (20,00), Sale A (15,00 USD).
	impactOf := map[string]*uuid.UUID{"Venda A": &s.findingA, "Venda B": &s.findingB, "Sale A": &s.findU}
	wantImpact := map[string]string{"Venda A": "15.00", "Venda B": "20.00", "Sale A": "15.00"}
	descriptions := map[uuid.UUID]string{}
	for _, tx := range s.transactions(s.clientQuery()) {
		descriptions[tx.ID] = tx.Description
	}
	approver := s.otherUser()
	for _, f := range s.auditFindings(audits.FindingFilter{AuditID: &s.auditID}) {
		description := descriptions[f.TransactionID]
		target, flagged := impactOf[description]
		if !flagged {
			if f.FinancialImpact != nil && dec(*f.FinancialImpact).IsPositive() {
				t.Fatalf("achado inesperado com impacto em %s: %s", description, *f.FinancialImpact)
			}
			continue
		}
		if f.FinancialImpact == nil {
			t.Fatalf("%s deveria ter impacto apurado (%s)", description, f.Classification)
		}
		eq(t, "impacto de "+description, *f.FinancialImpact, wantImpact[description])
		*target = f.ID
		if _, err := s.audits.Classify(s.ctx(), s.scope(), f.ID, audits.ClassifyRequest{Classification: engine.ClassAboveContract,
			Rationale: "Taxa cobrada acima dos 2,00% da cláusula 4.2 do contrato vigente na data da venda."}, false, info); err != nil {
			t.Fatalf("classificação de %s: %v", description, err)
		}
		if _, err := s.audits.ApproveFinding(s.ctx(), approver, f.ID, "Aprovado após conferência com o contrato.", info); err != nil {
			t.Fatalf("aprovação de %s: %v", description, err)
		}
	}
	if s.findingA == uuid.Nil || s.findingB == uuid.Nil || s.findU == uuid.Nil {
		t.Fatalf("achados com impacto não localizados: %s %s %s", s.findingA, s.findingB, s.findU)
	}
	if _, err := s.audits.ApproveAudit(s.ctx(), s.otherUser(), s.auditID, "Auditoria conferida.", info); err != nil {
		t.Fatalf("aprovação da auditoria: %v", err)
	}
}

// ---------------------------------------------------------------------------------------------
// 4. Vazamento
// ---------------------------------------------------------------------------------------------

func (s *story) detectLeakage() {
	t := s.t
	info := leakage.RequestInfo{RequestID: "integridade"}
	run, fields, err := s.leak.CreateRun(s.ctx(), s.scope(), leakage.CreateRunRequest{ClientID: s.fx.ClientID.String(),
		PeriodStart: periodStart, PeriodEnd: periodEnd}, info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("pedido de detecção: %v %+v", err, fields)
	}
	s.drain()
	done, err := s.leak.GetRun(s.ctx(), s.scope(), run.ID)
	if err != nil || done.Status != leakage.RunCompleted {
		t.Fatalf("detecção não concluiu: %v %+v", err, done)
	}

	// Cada achado de auditoria com impacto gerou um achado de vazamento de mesmo valor e moeda.
	for finding, want := range map[uuid.UUID][2]string{s.findingA: {"15.00", "BRL"}, s.findingB: {"20.00", "BRL"}, s.findU: {"15.00", "USD"}} {
		list := s.leakFindings(leakage.Filter{AuditFindingID: &finding})
		if len(list) != 1 || list[0].Amount == nil || list[0].Currency != want[1] || list[0].AmountIsEstimate {
			t.Fatalf("vazamento do achado %s: %+v", finding, list)
		}
		eq(t, "valor do vazamento", *list[0].Amount, want[0])
	}
	// A perda em dólar é confirmada por revisão humana e fica "validada" (potencialmente recuperável):
	// não entra em contestação nesta história.
	usd := s.leakFindings(leakage.Filter{AuditFindingID: &s.findU})[0]
	if usd.Stage != leakage.StageValidated {
		if _, fields, err := s.leak.Promote(s.ctx(), s.scope(), usd.ID, leakage.PromoteRequest{TargetStage: leakage.StageValidated,
			Justification: "Perda confirmada com o contrato e o achado de auditoria aprovado."}, info); err != nil || len(fields) > 0 {
			t.Fatalf("validação do vazamento em dólar: %v %+v", err, fields)
		}
	}
}

// ---------------------------------------------------------------------------------------------
// 5. Contestação e 6. recuperação
// ---------------------------------------------------------------------------------------------

func (s *story) dispute() {
	t := s.t
	info := disputes.RequestInfo{RequestID: "integridade"}
	d, fields, err := s.disputes.Create(s.ctx(), s.scope(), disputes.CreateRequest{AuditID: s.auditID.String(),
		FindingIDs: []string{s.findingA.String(), s.findingB.String()}, Counterparty: "Adquirente Teste S.A.",
		Grounds: "Taxa cobrada acima do percentual da cláusula 4.2 do contrato."}, info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("criação da contestação: %v %+v", err, fields)
	}
	s.disputeID = d.ID
	// O valor reclamado é exatamente a soma dos impactos dos achados, em uma moeda só.
	eq(t, "valor reclamado", d.ClaimedAmount, "35.00")
	if d.Currency != "BRL" {
		t.Fatalf("moeda da contestação: %s", d.Currency)
	}
	// Achado em outra moeda não entra na mesma contestação: nada é somado entre moedas.
	if _, _, err := s.disputes.Update(s.ctx(), s.scope(), d.ID, disputes.UpdateRequest{AddFindingIDs: []string{s.findU.String()}}, info); err == nil {
		t.Fatal("a contestação em real aceitou um achado em dólar")
	}
	if _, err := s.disputes.RequestAuthorization(s.ctx(), s.scope(), d.ID, "Pronta para autorização.", info); err != nil {
		t.Fatalf("pedido de autorização: %v", err)
	}
	authorized, err := s.disputes.Authorize(s.ctx(), s.otherUser(), d.ID, "Dossiê conferido.", true, info)
	if err != nil {
		t.Fatalf("autorização: %v", err)
	}
	if authorized.DossierIntact == nil || !*authorized.DossierIntact {
		t.Fatal("o dossiê congelado na autorização não está íntegro")
	}
	sent, fields, err := s.disputes.Submit(s.ctx(), s.scope(), d.ID, disputes.SubmitRequest{Channel: disputes.ChannelManual,
		ChannelDetail: "E-mail ao gerente de contas", SentOn: today(), Protocol: "PROT-INTEGRIDADE-001"}, info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("registro de envio: %v %+v", err, fields)
	}
	eq(t, "valor reclamado após o envio", sent.ClaimedAmount, "35.00")
	eq(t, "recuperado antes de qualquer registro", sent.RecoveredAmount, "0")
}

func (s *story) recover() {
	t := s.t
	info := disputes.RequestInfo{RequestID: "integridade"}
	key := "recuperacao-" + uuid.NewString()
	req := disputes.RecoveryRequest{Amount: "15.00", ReceivedOn: today(), CreditMovementID: s.refundMovement.String(),
		Allocations: []disputes.AllocationRequest{{AuditFindingID: s.findingA.String(), Amount: "15.00"}},
		Note:        "Estorno creditado em conta pela adquirente."}
	// Sem comprovação não há recuperação.
	if _, fields, err := s.disputes.RecordRecovery(s.ctx(), s.scope(), s.disputeID, disputes.RecoveryRequest{Amount: "15.00",
		ReceivedOn: today()}, "sem-prova-"+uuid.NewString(), info); err == nil && len(fields) == 0 {
		t.Fatal("recuperação sem comprovação foi aceita")
	}
	for attempt := 1; attempt <= 2; attempt++ {
		// A repetição com a mesma chave de idempotência não registra de novo.
		detail, fields, err := s.disputes.RecordRecovery(s.ctx(), s.scope(), s.disputeID, req, key, info)
		if err != nil || len(fields) > 0 {
			t.Fatalf("registro da recuperação (tentativa %d): %v %+v", attempt, err, fields)
		}
		eq(t, "recuperado na contestação", detail.RecoveredAmount, "15.00")
		eq(t, "reclamado na contestação", detail.ClaimedAmount, "35.00")
		if len(detail.Recoveries) != 1 || detail.Status != disputes.StatusPartiallyRecovered {
			t.Fatalf("contestação após a recuperação: %d registro(s), estado %s", len(detail.Recoveries), detail.Status)
		}
	}
	// Recuperar mais do que o saldo reclamado é recusado.
	if _, fields, err := s.disputes.RecordRecovery(s.ctx(), s.scope(), s.disputeID, disputes.RecoveryRequest{Amount: "100.00",
		ReceivedOn: today(), CreditMovementID: s.refundMovement.String()}, "excesso-"+uuid.NewString(), info); err == nil && len(fields) == 0 {
		t.Fatal("recuperação acima do valor reclamado foi aceita")
	}
}

// checkStages confere que potencial, contestado e recuperado ficam separados em todas as visões.
func (s *story) checkStages() {
	t := s.t
	detail, err := s.disputes.Get(s.ctx(), s.scope(), s.disputeID)
	if err != nil {
		t.Fatal(err)
	}
	// Contestação: reclamado e recuperado fecham com as linhas (achados e recuperações).
	claimed, recovered, allocated := decimal.Zero, decimal.Zero, decimal.Zero
	for _, f := range detail.Findings {
		if f.Currency != detail.Currency {
			t.Fatalf("achado em %s dentro de contestação em %s", f.Currency, detail.Currency)
		}
		claimed = claimed.Add(dec(f.ClaimedAmount))
		recovered = recovered.Add(dec(f.RecoveredAmount))
	}
	for _, r := range detail.Recoveries {
		if r.ReversedAt != nil {
			continue
		}
		for _, a := range r.Allocations {
			allocated = allocated.Add(dec(a.Amount))
		}
		eq(t, "moeda/valor da recuperação", r.Amount, "15.00")
	}
	eq(t, "reclamado = soma dos achados", claimed.String(), detail.ClaimedAmount)
	eq(t, "recuperado = soma dos achados", recovered.String(), detail.RecoveredAmount)
	eq(t, "recuperado = soma das alocações", allocated.String(), detail.RecoveredAmount)
	same(t, "recuperações no banco", s.sqlMoney(`SELECT currency::text, sum(amount)::text FROM dispute_recoveries
		WHERE client_id = $1 AND reversed_at IS NULL GROUP BY 1`, s.fx.ClientID), money{"BRL": dec("15.00")})

	// Achados de auditoria: o recuperado fica no achado certo e só nele.
	for finding, want := range map[uuid.UUID]string{s.findingA: "15.00", s.findingB: "0", s.findU: "0"} {
		f, err := s.audits.GetFinding(s.ctx(), s.scope(), finding)
		if err != nil {
			t.Fatal(err)
		}
		eq(t, "recuperado no achado de auditoria", f.RecoveredAmount, want)
	}

	// Vazamento: um estágio por achado; recuperado (15,00 BRL), em contestação (20,00 BRL), validado (15,00 USD).
	wantStage := map[uuid.UUID]string{s.findingA: leakage.StageRecovered, s.findingB: leakage.StageDisputed, s.findU: leakage.StageValidated}
	for finding, stage := range wantStage {
		list := s.leakFindings(leakage.Filter{AuditFindingID: &finding})
		if len(list) != 1 || list[0].Stage != stage {
			t.Fatalf("estágio do vazamento do achado %s: %+v (esperado %s)", finding, list, stage)
		}
	}
	summary, err := s.leak.Summary(s.ctx(), s.scope(), leakage.Filter{ClientID: &s.fx.ClientID})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(summary)
	var top map[string]json.RawMessage
	_ = json.Unmarshal(raw, &top)
	if len(top) != 3 || strings.Contains(string(raw), `"total`) || strings.Contains(string(raw), `"grand`) {
		t.Fatalf("o resumo de vazamento não pode ter total geral: %s", raw)
	}
	var stageCount int64
	for _, stage := range summary.Stages {
		var count int64
		keys := map[string]bool{}
		for _, v := range stage.Values {
			key := v.Currency + "/" + map[bool]string{true: "estimado", false: "apurado"}[v.Estimated]
			if keys[key] {
				t.Fatalf("moeda e natureza repetidas no estágio %s: %s", stage.Stage, key)
			}
			keys[key] = true
			count += v.Count
			t.Logf("vazamento · %s em %s: %d achado(s), %s (base %s)", stage.Stage, key, v.Count, text(v.Amount), v.AmountBasis)
			// (b) cada total é reproduzido pela listagem filtrada por estágio, moeda e natureza.
			estimated := v.Estimated
			list := s.leakFindings(leakage.Filter{ClientID: &s.fx.ClientID, Stages: []string{stage.Stage}, Currency: v.Currency, Estimated: &estimated})
			sum, known := decimal.Zero, int64(0)
			for _, f := range list {
				amount := f.Amount
				if v.AmountBasis == "recovered_amount" {
					amount = f.RecoveredAmount
				}
				if amount != nil {
					sum = sum.Add(dec(*amount))
					known++
				}
			}
			if int64(len(list)) != v.Count || int64(len(list))-known != v.UnknownCount {
				t.Fatalf("vazamento %s/%s: %d listados (%d sem valor) ≠ %d (%d sem valor)", stage.Stage, key, len(list),
					int64(len(list))-known, v.Count, v.UnknownCount)
			}
			if (v.Amount != nil) != (known > 0) {
				t.Fatalf("vazamento %s/%s: total %v com %d valor(es) conhecido(s)", stage.Stage, key, v.Amount, known)
			}
			if v.Amount != nil {
				eq(t, "drilldown do vazamento "+stage.Stage+"/"+key, sum.String(), *v.Amount)
			}
		}
		if count != stage.Count {
			t.Fatalf("contagem do estágio %s: %d ≠ %d", stage.Stage, count, stage.Count)
		}
		stageCount += stage.Count
	}
	if all := s.leakFindings(leakage.Filter{ClientID: &s.fx.ClientID}); int64(len(all)) != stageCount {
		t.Fatalf("achados de vazamento vigentes %d ≠ soma das contagens por estágio %d: algum achado está em dois estágios ou em nenhum", len(all), stageCount)
	}
	stageValue := func(stage, currency string) string {
		for _, st := range summary.Stages {
			if st.Stage != stage {
				continue
			}
			for _, v := range st.Values {
				if v.Currency == currency && !v.Estimated && v.Amount != nil {
					return *v.Amount
				}
			}
		}
		return "ausente"
	}
	// (c) valores exatos por estágio e moeda: nenhum é a soma de dois estágios nem de duas moedas.
	if got := stageValue(leakage.StageRecovered, "BRL"); got == "ausente" || !dec(got).Equal(dec("15.00")) {
		t.Fatalf("recuperado em real: %s", got)
	}
	if got := stageValue(leakage.StageDisputed, "BRL"); got == "ausente" || !dec(got).Equal(dec("20.00")) {
		t.Fatalf("em contestação em real: %s", got)
	}
	if got := stageValue(leakage.StageValidated, "USD"); got == "ausente" || !dec(got).Equal(dec("15.00")) {
		t.Fatalf("validado em dólar: %s", got)
	}
	for _, absent := range [][2]string{{leakage.StageRecovered, "USD"}, {leakage.StageDisputed, "USD"}, {leakage.StageValidated, "BRL"}} {
		if got := stageValue(absent[0], absent[1]); got != "ausente" {
			t.Fatalf("total indevido em %s/%s: %s", absent[0], absent[1], got)
		}
	}
}

// ---------------------------------------------------------------------------------------------
// Dashboard: cada número é reproduzido pelo seu drilldown
// ---------------------------------------------------------------------------------------------

// reproduce aplica os filtros do drilldown na listagem do recurso e soma o campo indicado, por moeda.
func (s *story) reproduce(d *dashboard.Drilldown) map[string]dashboard.Value {
	t := s.t
	q := queryOf(d.Filters)
	out := map[string]dashboard.Value{}
	add := func(currency string, amount *string) {
		v := out[currency]
		v.Currency = currency
		v.RecordCount++
		if amount != nil {
			v.KnownCount++
			sum := dec(*amount)
			if v.Amount != nil {
				sum = sum.Add(dec(*v.Amount))
			}
			text := sum.String()
			v.Amount = &text
		}
		out[currency] = v
	}
	p := func(v string) *string { return &v }
	switch d.Resource {
	case "transactions":
		for _, tx := range s.transactions(q) {
			amount := map[string]*string{"gross_amount": p(tx.GrossAmount), "net_amount": tx.NetAmount, "fee_amount": tx.FeeAmount,
				"tax_amount": tx.TaxAmount, "discount_amount": tx.DiscountAmount}
			value, ok := amount[d.AmountField]
			if !ok {
				t.Fatalf("campo de drilldown desconhecido em transações: %s", d.AmountField)
			}
			add(tx.Currency, value)
		}
	case "financial_movements":
		for _, m := range s.movements(q) {
			add(m.Currency, p(m.Amount))
		}
	case "findings":
		for _, f := range s.auditFindings(audits.FindingFilter{ClientID: id(t, q, "client_id"), CompanyID: id(t, q, "company_id"),
			AuditStatuses: list(q, "audit_status"), Currency: q.Get("currency"), DateFrom: day(q, "date_from"), DateTo: day(q, "date_to")}) {
			add(f.Currency, p(f.ChargedValue))
		}
	case "disputes":
		filter := disputes.Filter{ClientID: id(t, q, "client_id"), CompanyID: id(t, q, "company_id"), Statuses: list(q, "status"),
			Currency: q.Get("currency"), SentFrom: day(q, "sent_from"), SentTo: day(q, "sent_to"),
			RecoveredFrom: day(q, "recovered_from"), RecoveredTo: day(q, "recovered_to")}
		if q.Get("has_recovery") != "" {
			has := q.Get("has_recovery") == "true"
			filter.HasRecovery = &has
		}
		for _, item := range s.disputeList(filter) {
			amount := map[string]string{"claimed_amount": item.ClaimedAmount, "recovered_amount": item.RecoveredAmount}
			value, ok := amount[d.AmountField]
			if !ok {
				t.Fatalf("campo de drilldown desconhecido em contestações: %s", d.AmountField)
			}
			add(item.Currency, p(value))
		}
	case "leakage/findings":
		for _, f := range s.leakFindings(leakage.Filter{ClientID: id(t, q, "client_id"), CompanyID: id(t, q, "company_id"),
			Stages: list(q, "stage"), Currency: q.Get("currency"), DateFrom: day(q, "date_from"), DateTo: day(q, "date_to")}) {
			add(f.Currency, f.Amount)
		}
	default:
		t.Fatalf("recurso de drilldown desconhecido: %s", d.Resource)
	}
	return out
}

func (s *story) sameValues(what string, values []dashboard.Value, d *dashboard.Drilldown) {
	t := s.t
	if len(values) == 0 {
		return
	}
	if d == nil {
		t.Fatalf("%s: número exibido sem drilldown", what)
	}
	got := s.reproduce(d)
	if len(got) != len(values) {
		t.Fatalf("%s: o drilldown devolve %d moeda(s), o indicador %d", what, len(got), len(values))
	}
	seen := map[string]bool{}
	for _, v := range values {
		if seen[v.Currency] {
			t.Fatalf("%s: moeda %s repetida", what, v.Currency)
		}
		seen[v.Currency] = true
		g, ok := got[v.Currency]
		// O drilldown que restringe a "tem taxa informada" lista só os registros com valor conhecido:
		// são eles que compõem a soma; os demais contam em record_count como desconhecidos.
		records := v.RecordCount
		if _, narrowed := d.Filters["has_fee"]; narrowed {
			records = v.KnownCount
		}
		if !ok || g.RecordCount != records || g.KnownCount != v.KnownCount || (g.Amount == nil) != (v.Amount == nil) {
			t.Fatalf("%s em %s: indicador %+v × drilldown %+v", what, v.Currency, v, g)
		}
		if v.Amount != nil {
			eq(t, what+" em "+v.Currency, *g.Amount, *v.Amount)
		}
	}
}

func (s *story) checkDashboard(moment string) {
	t := s.t
	filter, errs := txfilter.FromQuery(s.clientQuery())
	if len(errs) > 0 {
		t.Fatalf("filtro: %+v", errs)
	}
	summary, err := s.dash.Summary(s.ctx(), s.scope(), filter, time.Now())
	if err != nil {
		t.Fatalf("dashboard %s: %v", moment, err)
	}
	byKey := map[string]dashboard.Indicator{}
	for _, ind := range summary.Indicators {
		what := "dashboard " + moment + " · " + ind.Key
		byKey[ind.Key] = ind
		for _, v := range ind.Values {
			t.Logf("%s em %s: %s (%d registro(s), %d com valor)", what, v.Currency, text(v.Amount), v.RecordCount, v.KnownCount)
		}
		if !ind.Available {
			// Indisponível tem motivo e nenhum número — nunca zero decorativo.
			if ind.Reason == nil || len(ind.Values) != 0 {
				t.Fatalf("%s: indisponível sem motivo ou com valor: %+v", what, ind)
			}
			continue
		}
		if len(ind.Components) == 0 {
			s.sameValues(what, ind.Values, ind.Drilldown)
			continue
		}
		// Indicador composto: cada parcela é reproduzível e o total é a soma das parcelas, por moeda.
		sum := map[string]decimal.Decimal{}
		for _, part := range ind.Components {
			s.sameValues(what+"/"+part.Key, part.Values, part.Drilldown)
			for _, v := range part.Values {
				if v.Amount != nil {
					sum[v.Currency] = sum[v.Currency].Add(dec(*v.Amount))
				}
			}
		}
		for _, v := range ind.Values {
			if v.Amount != nil {
				eq(t, what+": total = soma das parcelas em "+v.Currency, *v.Amount, sum[v.Currency].String())
			}
		}
	}
	values := func(key string) money {
		out := money{}
		ind, ok := byKey[key]
		if !ok {
			t.Fatalf("indicador %s ausente do dashboard", key)
		}
		for _, v := range ind.Values {
			out.addPtr(v.Currency, v.Amount)
		}
		return out
	}
	// (a) os números do dashboard fecham com o arquivo de entrada.
	same(t, moment+": volume financeiro", values("financial_volume"), s.want.gross)
	same(t, moment+": receita bruta", values("gross_revenue"), s.want.gross)
	same(t, moment+": receita líquida", values("net_revenue"), s.want.net)
	same(t, moment+": taxas", values("fees"), s.want.fee)
	same(t, moment+": entradas bancárias", values("bank_inflows"), s.want.movIn)
	same(t, moment+": saídas bancárias", values("bank_outflows"), s.want.movOut)
	if s.disputeID == uuid.Nil {
		// Antes da auditoria não há número da Fase 7: estado vazio, nunca zero.
		for _, key := range []string{"audited_amounts", "disputed_amounts", "potentially_recoverable_amounts", "recovered_amounts"} {
			if len(byKey[key].Values) != 0 {
				t.Fatalf("%s: %s deveria estar vazio: %+v", moment, key, byKey[key].Values)
			}
		}
		return
	}
	// (c) auditado, contestado, potencialmente recuperável e recuperado: quatro números separados,
	// cada um na sua moeda; nenhum é a soma de outro.
	same(t, "auditado", values("audited_amounts"), s.want.fee)
	same(t, "em contestação", values("disputed_amounts"), money{"BRL": dec("35.00")})
	same(t, "potencialmente recuperável", values("potentially_recoverable_amounts"), money{"USD": dec("15.00")})
	same(t, "recuperado", values("recovered_amounts"), money{"BRL": dec("15.00")})
}

// ---------------------------------------------------------------------------------------------
// 7. Exportação
// ---------------------------------------------------------------------------------------------

// exportCSV pede o relatório, gera pela fila e devolve as linhas lidas do arquivo, por cabeçalho.
func (s *story) exportCSV(reportType string, filters map[string]any) (*reports.Report, []map[string]string) {
	t := s.t
	info := reports.RequestInfo{RequestID: "integridade"}
	report, fields, err := s.reports.Create(s.ctx(), s.scope(), reports.CreateRequest{Type: reportType, Format: reports.FormatCSV, Filters: filters}, info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("pedido de exportação de %s: %v %+v", reportType, err, fields)
	}
	s.drain()
	download, err := s.reports.Open(s.ctx(), s.scope(), report.ID, info)
	if err != nil {
		t.Fatalf("download de %s: %v", reportType, err)
	}
	defer download.Content.Close()
	data, err := io.ReadAll(download.Content)
	if err != nil {
		t.Fatal(err)
	}
	// O arquivo entregue é o que foi registrado: mesmo tamanho e mesmo SHA-256.
	sum := sha256.Sum256(data)
	if download.Report.ChecksumSHA256 == nil || *download.Report.ChecksumSHA256 != hex.EncodeToString(sum[:]) ||
		download.Report.FileSize == nil || *download.Report.FileSize != int64(len(data)) {
		t.Fatalf("o arquivo de %s não confere com o checksum/tamanho registrados", reportType)
	}
	records, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))).ReadAll()
	if err != nil || len(records) == 0 {
		t.Fatalf("CSV de %s ilegível: %v", reportType, err)
	}
	header := records[0]
	rows := make([]map[string]string, 0, len(records)-1)
	for _, record := range records[1:] {
		row := map[string]string{}
		for i, name := range header {
			row[name] = record[i]
		}
		rows = append(rows, row)
	}
	if download.Report.RowCount == nil || *download.Report.RowCount != len(rows) {
		t.Fatalf("contagem de linhas de %s: registrada %v, lidas %d", reportType, download.Report.RowCount, len(rows))
	}
	t.Logf("exportação de %s %v: %d linha(s), %d bytes", reportType, filters, len(rows), len(data))
	return download.Report, rows
}

func sumColumn(t *testing.T, rows []map[string]string, column string, keep func(map[string]string) bool) money {
	t.Helper()
	out := money{}
	for _, row := range rows {
		value, ok := row[column]
		if !ok {
			t.Fatalf("coluna %q ausente do arquivo exportado", column)
		}
		if value == "" || (keep != nil && !keep(row)) {
			continue
		}
		out.add(row["Moeda"], value)
	}
	return out
}

func (s *story) export() {
	t := s.t
	client := map[string]any{"client_id": s.fx.ClientID.String()}
	inflow := func(row map[string]string) bool { return row["Sentido"] == "Entrada" }
	outflow := func(row map[string]string) bool { return row["Sentido"] == "Saída" }

	// (e) transações: os totais do arquivo são os do razão e os do arquivo de entrada.
	_, txRows := s.exportCSV(reports.TypeTransactions, client)
	same(t, "exportação: bruto", sumColumn(t, txRows, "Valor bruto", inflow), s.want.gross)
	same(t, "exportação: taxa", sumColumn(t, txRows, "Taxa", inflow), s.want.fee)
	same(t, "exportação: líquido", sumColumn(t, txRows, "Valor líquido", inflow), s.want.net)
	if len(sumColumn(t, txRows, "Valor bruto", outflow)) != 0 {
		t.Fatal("a exportação trouxe saída que não existe no razão")
	}
	// Cada linha exportada carrega o registro bruto e a ingestão de origem.
	listed := map[string]ledger.Transaction{}
	for _, tx := range s.transactions(s.clientQuery()) {
		listed[tx.ID.String()] = tx
	}
	if len(txRows) != len(listed) {
		t.Fatalf("exportação com %d linha(s), razão com %d", len(txRows), len(listed))
	}
	for _, row := range txRows {
		tx, ok := listed[row["Identificador"]]
		if !ok || row["Registro bruto"] != tx.RawRecordID.String() || row["Ingestão"] == "" {
			t.Fatalf("linha exportada sem correspondência ou sem origem: %v", row)
		}
		// O valor exportado é o do razão, texto por texto: sem arredondamento.
		if row["Valor bruto"] != tx.GrossAmount || row["Moeda"] != tx.Currency {
			t.Fatalf("valor exportado %s %s ≠ razão %s %s", row["Valor bruto"], row["Moeda"], tx.GrossAmount, tx.Currency)
		}
		// Desconhecido sai vazio, nunca zero.
		if (tx.FeeAmount == nil) != (row["Taxa"] == "") || (tx.NetAmount == nil) != (row["Valor líquido"] == "") {
			t.Fatalf("taxa/líquido desconhecidos exportados como valor: %v", row)
		}
	}

	// A exportação reflete exatamente o filtro: só dólar.
	usdReport, usdRows := s.exportCSV(reports.TypeTransactions, map[string]any{"client_id": s.fx.ClientID.String(), "currency": "USD"})
	same(t, "exportação filtrada por dólar", sumColumn(t, usdRows, "Valor bruto", nil), money{"USD": s.want.gross["USD"]})
	if usdReport.Filters["currency"] != "USD" {
		t.Fatalf("o relatório não registra o filtro aplicado: %+v", usdReport.Filters)
	}

	_, movRows := s.exportCSV(reports.TypeFinancialMovements, client)
	same(t, "exportação: entradas do extrato", sumColumn(t, movRows, "Valor", inflow), s.want.movIn)
	same(t, "exportação: saídas do extrato", sumColumn(t, movRows, "Valor", outflow), s.want.movOut)

	_, feeRows := s.exportCSV(reports.TypePaymentFees, client)
	same(t, "exportação: taxas cobradas", sumColumn(t, feeRows, "Valor cobrado", nil), s.want.fee)
	for _, row := range feeRows {
		if row["Registro bruto"] == "" {
			t.Fatalf("taxa exportada sem registro bruto: %v", row)
		}
	}
}
