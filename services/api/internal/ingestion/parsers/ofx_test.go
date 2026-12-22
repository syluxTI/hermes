package parsers

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

func rfc(t *testing.T, value time.Time) string {
	t.Helper()
	return value.Format(time.RFC3339Nano)
}

func TestOFXSGMLBrazilian1252(t *testing.T) {
	file := mustParse(t, OFX{}, "sgml_1252.ofx", load(t, "ofx/sgml_1252.ofx"))

	if file.Format != parsed.FormatOFX || len(file.Tables) != 0 {
		t.Fatalf("formato %q com %d tabelas", file.Format, len(file.Tables))
	}
	wantMeta(t, file, "ofx_flavor", "sgml")
	wantMeta(t, file, "ofx_version", "102")
	wantMeta(t, file, "encoding", "windows-1252")
	wantMeta(t, file, "charset_declared", "windows-1252")
	wantMeta(t, file, "institution_org", "Banco Fictício S.A.")
	wantMeta(t, file, "institution_fid", "999")
	wantMeta(t, file, "statements", "1")
	// O segundo lançamento tem data sem fuso.
	wantMeta(t, file, "timezone_assumed", "America/Sao_Paulo")
	wantWarning(t, file, "sem fuso horário")
	if len(file.Warnings) != 1 {
		t.Errorf("esperava só o aviso de fuso, vieram: %q", file.Warnings)
	}

	if len(file.Statements) != 1 {
		t.Fatalf("esperava 1 extrato, vieram %d", len(file.Statements))
	}
	st := file.Statements[0]
	if st.BankID != "0999" || st.BranchID != "0001-9" || st.AccountID != "0012345-6" ||
		st.AccountType != "CHECKING" || st.Currency != "BRL" || st.CreditCard {
		t.Errorf("conta lida errada: %+v", st)
	}
	if st.LedgerBalance != "-98765.43" {
		t.Errorf("LedgerBalance = %q", st.LedgerBalance)
	}
	if st.PeriodStart == nil || rfc(t, *st.PeriodStart) != "2026-12-01T00:00:00-03:00" ||
		st.PeriodEnd == nil || rfc(t, *st.PeriodEnd) != "2026-12-31T00:00:00-03:00" ||
		st.BalanceAt == nil || rfc(t, *st.BalanceAt) != "2026-12-31T00:00:00-03:00" {
		t.Errorf("período/saldo: %v %v %v", st.PeriodStart, st.PeriodEnd, st.BalanceAt)
	}

	type want struct {
		fitid, kind, posted, amount, name, memo, check, ref string
	}
	wants := []want{
		{"202612010001", "CREDIT", "2026-12-01T12:00:00-03:00", "1500.00", "Padaria São João", "PIX RECEBIDO - JOSÉ CONCEIÇÃO & FILHOS", "000123", "REF-77"},
		// valor de borda 0.01, com espaços ao redor; entidade &amp; decodificada
		{"202612020001", "DEBIT", "2026-12-02T00:00:00-03:00", "-0.01", "", "TARIFA MANUTENÇÃO C&A", "", ""},
		// tags com fechamento, milissegundos, valor de borda de 16 dígitos
		{"202612150001", "XFER", "2026-12-15T09:30:45.123-03:00", "-99999999999999.99", "", "TED ENVIADA – AÇÃO JUDICIAL", "", ""},
		// fuso [0:GMT], seis casas decimais, MEMO vazio e sem fechamento seguido de NAME
		{"202612200001", "FEE", "2026-12-20T00:00:00Z", "-12.345678", "IOF", "", "", ""},
	}
	if len(st.Entries) != len(wants) {
		t.Fatalf("esperava %d lançamentos, vieram %d", len(wants), len(st.Entries))
	}
	for i, w := range wants {
		e := st.Entries[i]
		got := want{e.FITID, e.Type, rfc(t, e.PostedAt), e.Amount, e.Name, e.Memo, e.CheckNum, e.RefNum}
		if got != w {
			t.Errorf("lançamento %d:\n  veio     %+v\n  esperado %+v", i, got, w)
		}
	}
	// Raw leva todas as tags folha, com o texto original (já em UTF-8).
	wantRaw := map[string]string{
		"TRNTYPE": "CREDIT", "DTPOSTED": "20261201120000[-3:BRT]", "TRNAMT": "1500.00",
		"FITID": "202612010001", "CHECKNUM": "000123", "REFNUM": "REF-77",
		"NAME": "Padaria São João", "MEMO": "PIX RECEBIDO - JOSÉ CONCEIÇÃO & FILHOS",
	}
	if !reflect.DeepEqual(st.Entries[0].Raw, wantRaw) {
		t.Errorf("Raw do primeiro lançamento:\n  veio     %v\n  esperado %v", st.Entries[0].Raw, wantRaw)
	}
	if _, zone := st.Entries[0].PostedAt.Zone(); zone != -3*3600 {
		t.Errorf("deslocamento do arquivo não preservado: %d", zone)
	}
}

func TestOFXSingleLine(t *testing.T) {
	file := mustParse(t, OFX{}, "single.ofx", load(t, "ofx/sgml_single_line.ofx"))
	wantMeta(t, file, "ofx_version", "102")
	wantMeta(t, file, "charset_declared", "windows-1252")
	wantMeta(t, file, "timezone_assumed", "America/Sao_Paulo")
	st := file.Statements[0]
	if st.BankID != "341" || st.AccountID != "98765" || st.AccountType != "SAVINGS" || st.BranchID != "" {
		t.Errorf("conta: %+v", st)
	}
	if st.LedgerBalance != "49.90" || rfc(t, *st.BalanceAt) != "2026-12-10T00:00:00-03:00" {
		t.Errorf("saldo: %q %v", st.LedgerBalance, st.BalanceAt)
	}
	if len(st.Entries) != 2 {
		t.Fatalf("lançamentos: %d", len(st.Entries))
	}
	if e := st.Entries[0]; e.FITID != "A1" || e.Amount != "-250.10" || e.Memo != "COMPRA CARTAO" || rfc(t, e.PostedAt) != "2026-12-05T00:00:00-03:00" {
		t.Errorf("lançamento 0: %+v", e)
	}
	// "+300" vira "300"; o original fica em Raw.
	if e := st.Entries[1]; e.Amount != "300" || e.Raw["TRNAMT"] != "+300" || rfc(t, e.PostedAt) != "2026-12-06T10:30:00-03:00" {
		t.Errorf("lançamento 1: %+v", e)
	}
}

func TestOFXXML2(t *testing.T) {
	file := mustParse(t, OFX{}, "xml.ofx", load(t, "ofx/xml_211.ofx"))
	wantMeta(t, file, "ofx_flavor", "xml")
	wantMeta(t, file, "ofx_version", "211")
	wantMeta(t, file, "encoding", "utf-8")
	wantMeta(t, file, "institution_org", "Cooperativa Fictícia")
	st := file.Statements[0]
	if st.BankID != "756" || st.BranchID != "4321" || st.AccountID != "556677-8" {
		t.Errorf("conta: %+v", st)
	}
	// O saldo é o de LEDGERBAL, não o de AVAILBAL.
	if st.LedgerBalance != "2419.50" || rfc(t, *st.PeriodEnd) != "2026-12-31T23:59:59-03:00" {
		t.Errorf("saldo/período: %q %v", st.LedgerBalance, st.PeriodEnd)
	}
	if len(st.Entries) != 2 {
		t.Fatalf("lançamentos: %d", len(st.Entries))
	}
	first := st.Entries[0]
	// Sem NAME direto, vale o do PAYEE; BANKID do BANKACCTTO não contamina a conta do extrato.
	if first.Name != "Comércio de Móveis Ltda" || first.Memo != "Liquidação <boleto> & juros" ||
		first.Raw["PAYEE.CITY"] != "São Paulo" || first.Raw["BANKACCTTO.BANKID"] != "001" || first.Raw["BANKACCTTO.ACCTID"] != "111" {
		t.Errorf("lançamento 0: %+v", first)
	}
	if rfc(t, first.PostedAt) != "2026-12-03T10:15:00-03:00" {
		t.Errorf("data com fuso [-03:00]: %s", rfc(t, first.PostedAt))
	}
	second := st.Entries[1]
	if second.Name != "Posto <Avenida>" || second.Amount != "-80.5" || second.Memo != "" {
		t.Errorf("lançamento 1: %+v", second)
	}
	if _, ok := second.Raw["MEMO"]; !ok {
		t.Errorf("tag MEMO vazia deveria constar em Raw: %v", second.Raw)
	}
}

func TestOFXMultipleAccountsAndCard(t *testing.T) {
	file := mustParse(t, OFX{}, "multi.ofx", load(t, "ofx/multi_account.ofx"))
	wantMeta(t, file, "statements", "3")
	wantNoWarnings(t, file)
	if _, assumed := file.Meta["timezone_assumed"]; assumed {
		t.Errorf("todas as datas têm fuso; não deveria haver timezone_assumed")
	}
	if len(file.Statements) != 3 {
		t.Fatalf("extratos: %d", len(file.Statements))
	}
	type summary struct {
		account, currency, balance string
		card                       bool
		entries                    int
	}
	wants := []summary{
		{"10001", "BRL", "100.00", false, 1},
		{"10002", "USD", "-50.00", false, 2},
		{"4111********1111", "BRL", "-10.00", true, 3},
	}
	for i, w := range wants {
		st := file.Statements[i]
		got := summary{st.AccountID, st.Currency, st.LedgerBalance, st.CreditCard, len(st.Entries)}
		if got != w {
			t.Errorf("extrato %d: veio %+v, esperado %+v", i, got, w)
		}
	}
	card := file.Statements[2]
	if card.BankID != "" || card.Entries[0].Amount != "-459.90" || card.Entries[1].Type != "CREDIT" || card.Entries[2].FITID != "CC-3" {
		t.Errorf("cartão: %+v", card)
	}
}

func TestOFXQuirks(t *testing.T) {
	file := mustParse(t, OFX{}, "quirks.ofx", load(t, "ofx/quirks.ofx"))
	st := file.Statements[0]
	if len(st.Entries) != 5 {
		t.Fatalf("lançamentos: %d", len(st.Entries))
	}

	// Vírgula decimal inequívoca: convertida, com aviso; o original fica em Raw.
	if e := st.Entries[0]; e.Amount != "-1234.56" || e.Raw["TRNAMT"] != "-1234,56" {
		t.Errorf("vírgula decimal: %+v", e)
	}
	wantWarning(t, file, "2 valor(es) usam vírgula como separador decimal")

	// Ponto de milhar com vírgula não é inequívoco: valor vazio, original preservado.
	if e := st.Entries[1]; e.Amount != "" || e.Raw["TRNAMT"] != "-1.234,56" {
		t.Errorf("milhar com vírgula: %+v", e)
	}
	// Data inexistente: lançamento mantido com PostedAt zero.
	if e := st.Entries[2]; !e.PostedAt.IsZero() || e.Raw["DTPOSTED"] != "20261332" || e.Amount != "10.00" || e.FITID != "" {
		t.Errorf("data inválida: %+v", e)
	}
	if e := st.Entries[3]; !e.PostedAt.IsZero() || e.Amount != "" || e.Raw["TRNAMT"] != "abc" || e.Memo != "VALOR NAO NUMERICO" {
		t.Errorf("valor não numérico: %+v", e)
	}
	// Lançamento sem </STMTTRN> é encerrado pelo seguinte; MEMO repetido fica em Raw.
	if e := st.Entries[4]; e.FITID != "OK-5" || e.Amount != "5.5" || e.Memo != "PRIMEIRO MEMO" || e.Raw["MEMO#2"] != "SEGUNDO MEMO" {
		t.Errorf("último lançamento: %+v", e)
	}
	// Saldo com milhar e vírgula: não é lido.
	if st.LedgerBalance != "" {
		t.Errorf("LedgerBalance deveria ficar vazio, veio %q", st.LedgerBalance)
	}

	wantWarning(t, file, "3 valor(es) não numérico(s)")
	wantWarning(t, file, `TRNAMT "abc"`)
	wantWarning(t, file, "2 data(s) inválida(s)")
	wantWarning(t, file, `DTPOSTED "20261332"`)
	wantWarning(t, file, "2 lançamento(s) não têm identificador FITID")
	wantWarning(t, file, "FITID aparecem mais de uma vez no mesmo extrato: DUP-1")
	wantWarning(t, file, "sem tag de fechamento")
	wantWarning(t, file, "repetidas no mesmo lançamento")
	// Os FITID repetidos são mantidos como vieram.
	if st.Entries[0].FITID != "DUP-1" || st.Entries[1].FITID != "DUP-1" {
		t.Errorf("FITID duplicado deveria ser mantido")
	}
}

func TestOFXEncodingValidation(t *testing.T) {
	const memo = "PIX RECEBIDO - JOSÉ CONCEIÇÃO & FILHOS"
	cases := []struct {
		fixture, encoding, declared, warning string
	}{
		{"ofx/declares_utf8_is_1252.ofx", "windows-1252", "utf-8", "não é UTF-8 válido; foi lido como Windows-1252"},
		{"ofx/declares_1252_is_utf8.ofx", "utf-8", "windows-1252", "o conteúdo é UTF-8 válido; foi lido como UTF-8"},
		{"ofx/bom_spaces.ofx", "utf-8", "utf-8", ""},
		{"ofx/no_header.ofx", "windows-1252", "", "não tem cabeçalho OFX"},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			file := mustParse(t, OFX{}, tc.fixture, load(t, tc.fixture))
			wantMeta(t, file, "encoding", tc.encoding)
			wantMeta(t, file, "charset_declared", tc.declared)
			if tc.warning != "" {
				wantWarning(t, file, tc.warning)
			}
			if got := file.Statements[0].Entries[0].Memo; got != memo {
				t.Errorf("memo decodificado errado: %q", got)
			}
			if got := file.Statements[0].Entries[2].Memo; got != "TED ENVIADA – AÇÃO JUDICIAL" {
				t.Errorf("travessão (0x96 em Windows-1252) decodificado errado: %q", got)
			}
		})
	}
	if file := mustParse(t, OFX{}, "no_header", load(t, "ofx/no_header.ofx")); file.Meta["header"] != "missing" {
		t.Errorf("Meta[header] deveria ser missing: %v", file.Meta)
	}
}

func TestOFXErrors(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want error
		text string
	}{
		{"truncado no meio", load(t, "ofx/truncated.ofx"), parsed.ErrCorrupted, "truncado"},
		{"investimento", load(t, "ofx/investment.ofx"), parsed.ErrUnsupportedFormat, "investimento"},
		{"sem extrato", load(t, "ofx/no_statement.ofx"), parsed.ErrEmpty, "sem extrato"},
		{"vazio", nil, parsed.ErrEmpty, ""},
		{"só espaços", []byte(" \r\n\t"), parsed.ErrEmpty, ""},
		{"cabeçalho sem corpo", []byte("OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n"), parsed.ErrCorrupted, "sem o corpo"},
		{"não é OFX", []byte("Data;Valor\n01/12/2026;10,00\n"), parsed.ErrUnsupportedFormat, ""},
		{"aninhamento absurdo", []byte("<OFX>" + strings.Repeat("<A><B>", 100) + "</OFX>"), parsed.ErrCorrupted, "aninhamento"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := mustFail(t, OFX{}, tc.name, tc.data, tc.want)
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Errorf("mensagem %q deveria conter %q", err, tc.text)
			}
		})
	}
}

func TestOFXEntryLimit(t *testing.T) {
	withLimits(t, func(l *limitSet) { l.maxEntries = 3 })
	var sb strings.Builder
	sb.WriteString("OFXHEADER:100\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><BANKTRANLIST>")
	for i := 0; i < 4; i++ {
		fmt.Fprintf(&sb, "<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20261201<TRNAMT>-1.00<FITID>%d</STMTTRN>", i)
	}
	sb.WriteString("</BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>")
	mustFail(t, OFX{}, "limite", []byte(sb.String()), ErrLimitExceeded)
}

func TestOFXStatementWithoutEntries(t *testing.T) {
	data := []byte("OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nENCODING:USASCII\nCHARSET:1252\n" +
		"<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>BRL<BANKACCTFROM><BANKID>1<ACCTID>2</BANKACCTFROM>" +
		"<BANKTRANLIST><DTSTART>20261201[-3:BRT]<DTEND>20261231[-3:BRT]</BANKTRANLIST>" +
		"<LEDGERBAL><BALAMT>0.00<DTASOF>20261231[-3:BRT]</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>")
	file := mustParse(t, OFX{}, "sem_lancamentos.ofx", data)
	st := file.Statements[0]
	if st.Entries == nil || len(st.Entries) != 0 || st.LedgerBalance != "0.00" {
		t.Errorf("extrato sem lançamentos: %+v", st)
	}
	wantNoWarnings(t, file)
}

func TestOFXStatusWarning(t *testing.T) {
	data := []byte("OFXHEADER:100\n<OFX><SIGNONMSGSRSV1><SONRS><STATUS><CODE>2000<SEVERITY>ERROR<MESSAGE>Falha geral</STATUS></SONRS></SIGNONMSGSRSV1>" +
		"<BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>BRL<BANKTRANLIST></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>")
	file := mustParse(t, OFX{}, "status.ofx", data)
	wantWarning(t, file, "status 2000 (ERROR: Falha geral)")
}

func TestParseOFXDate(t *testing.T) {
	sp, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		in      string
		want    string
		assumed bool
	}{
		{"20261231", "2026-12-31T00:00:00-03:00", true},
		{"202612311430", "2026-12-31T14:30:00-03:00", true},
		{"20261231143015", "2026-12-31T14:30:15-03:00", true},
		{"20261231143015.5", "2026-12-31T14:30:15.5-03:00", true},
		{"20261231143015.123", "2026-12-31T14:30:15.123-03:00", true},
		{"20261231143015.123[-3:BRT]", "2026-12-31T14:30:15.123-03:00", false},
		{"20261231[-3:BRT]", "2026-12-31T00:00:00-03:00", false},
		{"20261231120000[-03:00]", "2026-12-31T12:00:00-03:00", false},
		{"20261231120000[0:GMT]", "2026-12-31T12:00:00Z", false},
		{"20261231120000[+1]", "2026-12-31T12:00:00+01:00", false},
		{"20261231120000[5.5:IST]", "2026-12-31T12:00:00+05:30", false},
		{"20261231120000[-3.5]", "2026-12-31T12:00:00-03:30", false},
		{"20261231120000 [-3:BRT]", "2026-12-31T12:00:00-03:00", false},
		// horário de verão histórico de São Paulo é respeitado quando o fuso é assumido
		{"20181231120000", "2018-12-31T12:00:00-02:00", true},
		{"20240229", "2024-02-29T00:00:00-03:00", true},
	}
	for _, tc := range cases {
		got, assumed, ok := parseOFXDate(tc.in, sp)
		if !ok {
			t.Errorf("%q: deveria ser válida", tc.in)
			continue
		}
		if got.Format(time.RFC3339Nano) != tc.want || assumed != tc.assumed {
			t.Errorf("%q: veio %s (assumido=%v), esperado %s (assumido=%v)", tc.in, got.Format(time.RFC3339Nano), assumed, tc.want, tc.assumed)
		}
	}
	for _, bad := range []string{"", "2026", "20261301", "20260230", "20250229", "00000000", "20261231250000", "20261231126000",
		"2026-12-31", "31/12/2026", "20261231[-30:XX]", "20261231120000[BRT]", "2026123112000a"} {
		if _, _, ok := parseOFXDate(bad, sp); ok {
			t.Errorf("%q: deveria ser inválida", bad)
		}
	}
}

func TestNormalizeOFXAmount(t *testing.T) {
	cases := []struct {
		in, want string
		comma    bool
	}{
		{"0.01", "0.01", false},
		{"-99999999999999.99", "-99999999999999.99", false},
		{"12.345678", "12.345678", false},
		{"-0.123456", "-0.123456", false},
		{"+10", "10", false},
		{"  -7.50 ", "-7.50", false},
		{"000123.4500", "123.4500", false},
		{".5", "0.5", false},
		{"5.", "5", false},
		{"-0.00", "-0.00", false},
		{"-1234,56", "-1234.56", true},
		{",5", "0.5", true},
	}
	for _, tc := range cases {
		got, comma, ok := normalizeOFXAmount(tc.in)
		if !ok || got != tc.want || comma != tc.comma {
			t.Errorf("%q: veio (%q, vírgula=%v, ok=%v), esperado (%q, vírgula=%v)", tc.in, got, comma, ok, tc.want, tc.comma)
		}
	}
	for _, bad := range []string{"", " ", "abc", "1.234,56", "1,234.56", "1,2,3", "1.2.3", "--5", "5-", "1e5", "R$ 5,00", "-", ".", ","} {
		if got, _, ok := normalizeOFXAmount(bad); ok {
			t.Errorf("%q: deveria ser inválido, veio %q", bad, got)
		}
	}
}

func TestOFXHeaderParsing(t *testing.T) {
	glued := parseOFXHeader("OFXHEADER:100DATA:OFXSGMLVERSION:102SECURITY:NONEENCODING:USASCIICHARSET:1252COMPRESSION:NONE")
	if glued.fields["VERSION"] != "102" || glued.fields["CHARSET"] != "1252" || glued.declaredCharset() != "windows-1252" || glued.flavor != "sgml" {
		t.Errorf("cabeçalho colado: %+v", glued)
	}
	iso := parseOFXHeader("OFXHEADER:100\r\nENCODING:USASCII\r\nCHARSET:ISO-8859-1\r\n")
	if iso.declaredCharset() != "iso-8859-1" {
		t.Errorf("ISO-8859-1: %q", iso.declaredCharset())
	}
	unicode := parseOFXHeader("OFXHEADER:100\nENCODING:UNICODE\nCHARSET:NONE\n")
	if unicode.declaredCharset() != "utf-8" {
		t.Errorf("UNICODE: %q", unicode.declaredCharset())
	}
	x := parseOFXHeader(`<?xml version="1.0" encoding="windows-1252"?><?OFX OFXHEADER="200" VERSION="220"?>`)
	if x.flavor != "xml" || x.fields["VERSION"] != "220" || x.declaredCharset() != "windows-1252" {
		t.Errorf("cabeçalho XML: %+v", x)
	}
}

func TestOFXISO88591AndStrayAngle(t *testing.T) {
	body := "OFXHEADER:100\r\nENCODING:USASCII\r\nCHARSET:ISO-8859-1\r\n\r\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><BANKTRANLIST>" +
		"<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20261201[-3:BRT]<TRNAMT>-1.00<FITID>1<MEMO>SAQUE < 100 E > 50 CAF\xc9" +
		"</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
	file := mustParse(t, OFX{}, "iso.ofx", []byte(body))
	wantMeta(t, file, "charset_declared", "iso-8859-1")
	wantMeta(t, file, "encoding", "windows-1252")
	if got := file.Statements[0].Entries[0].Memo; got != "SAQUE < 100 E > 50 CAFÉ" {
		t.Errorf("memo com sinal de menor solto: %q", got)
	}
}
