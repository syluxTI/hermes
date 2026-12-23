package parsers

import (
	"context"
	"strings"
	"testing"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

func TestCSVSemicolonWithDecimalComma(t *testing.T) {
	file := mustParse(t, CSV{}, "a.csv", load(t, "csv/semicolon_decimal_comma.csv"))
	if file.Format != parsed.FormatCSV {
		t.Fatalf("formato %q", file.Format)
	}
	wantMeta(t, file, "delimiter", ";")
	wantMeta(t, file, "delimiter_source", "detected")
	wantMeta(t, file, "encoding", "utf-8")
	wantNoWarnings(t, file)
	table := oneTable(t, file)
	if table.HeaderRow != 0 {
		t.Errorf("HeaderRow = %d", table.HeaderRow)
	}
	// As células preservam o texto: nada de converter "1.500,00" em número.
	wantRows(t, table.Rows, [][]string{
		{"Data", "Histórico", "Documento", "Valor", "Saldo"},
		{"01/12/2026", "PIX RECEBIDO JOAO", "000123", "1.500,00", "1.500,00"},
		{"02/12/2026", "TARIFA PACOTE", "", "-35,90", "1.464,10"},
		{"03/12/2026", "COMPRA CARTAO, LOJA 12", "778899", "-0,01", "1.464,09"},
		{"04/12/2026", "TED ENVIADA", "A-1", "-99.999.999.999.999,99", "-99.999.999.998.535,90"},
	})
	wantInts(t, "SourceRows", table.SourceRows, []int{1, 2, 3, 4, 5})
}

func TestCSVDelimiterDetection(t *testing.T) {
	cases := []struct {
		fixture, delimiter string
		header             int
		rows               [][]string
	}{
		{"csv/semicolon_no_header.csv", ";", -1, [][]string{
			{"01/12/2026", "PIX", "10,50"}, {"02/12/2026", "TED", "20,75"}, {"03/12/2026", "DOC", "30,00"},
		}},
		{"csv/comma_quoted.csv", ",", 0, [][]string{
			{"date", "description", "amount", "balance, after"},
			{"2026-12-01", `Supermercado "Bom Preço", filial 3`, "-152.30", "847.70"},
			{"2026-12-02", "Salary", "3500.00", "4347.70"},
			{"2026-12-03", "Transfer; ref 99", "-100", "4247.70"},
		}},
		{"csv/tab.tsv", "tab", 0, [][]string{
			{"Data", "Descrição", "Valor"},
			{"01/12/2026", "Venda 1; à vista", "10,00"},
			{"02/12/2026", "Venda 2, parcelada", "20,00"},
		}},
		{"csv/pipe.txt", "|", 0, [][]string{
			{"NSU", "Data", "Bandeira", "Bruto", "Taxa", "Líquido"},
			{"000111", "01/12/2026", "VISA", "100,00", "2,49", "97,51"},
			{"000112", "01/12/2026", "ELO", "59,90", "1,49", "58,41"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			file := mustParse(t, CSV{}, tc.fixture, load(t, tc.fixture))
			wantMeta(t, file, "delimiter", tc.delimiter)
			table := oneTable(t, file)
			wantRows(t, table.Rows, tc.rows)
			if table.HeaderRow != tc.header {
				t.Errorf("HeaderRow = %d, esperado %d", table.HeaderRow, tc.header)
			}
			wantNoWarnings(t, file)
		})
	}
}

func TestDetectDelimiterInline(t *testing.T) {
	cases := []struct {
		name, text string
		want       byte
	}{
		{"vírgula decimal sem cabeçalho", "01/12/2026;A;1,50\n02/12/2026;B;2,75\n", ';'},
		{"duas vírgulas decimais por linha", "Data;Valor;Saldo\n01/12;1,50;2,50\n02/12;3,00;5,50\n03/12;1,00;6,50\n", ';'},
		{"vírgula com números puros", "1,2,3\n4,5,6\n7,8,9\n", ','},
		{"vírgula com datas ISO e inteiros", "data,valor,saldo\n2026-12-01,100,200\n2026-12-02,300,500\n", ','},
		{"vírgula com ponto e vírgula solto em uma linha", "data,descricao,valor\n2026-12-01,a;b,100\n2026-12-02,c,300\n2026-12-03,d,500\n", ','},
		{"tab com vírgulas e ponto e vírgula no texto", "a\tb\tc\n1,5\tx;y\t2\n2,5\tz;w\t3\n", '\t'},
		{"pipe", "a|b|c\n1|2|3\n", '|'},
		{"delimitador dentro de aspas não conta", "a;b\n\"x,y,z,w\";1\n\"p,q,r,s\";2\n", ';'},
		{"uma linha só", "Data;Valor", ';'},
		{"texto corrido", "isto é uma frase\noutra frase\n", 0},
		{"preâmbulo longo e poucos dados", strings.Repeat("linha de preâmbulo\n", 12) + "Data;Valor\n01/12/2026;1,00\n02/12/2026;2,00\n", ';'},
	}
	for _, tc := range cases {
		if got, _ := detectDelimiter(tc.text); got != tc.want {
			t.Errorf("%s: veio %q, esperado %q", tc.name, got, tc.want)
		}
	}
}

func TestCSVEncodings(t *testing.T) {
	cases := []struct {
		fixture, encoding string
		bom               bool
		warning           string
		rows              [][]string
	}{
		{"csv/utf8_bom.csv", "utf-8", true, "", [][]string{
			{"Data", "Descrição", "Valor"}, {"01/12/2026", "Pão de Açúcar", "-10,00"},
		}},
		{"csv/win1252.csv", "windows-1252", false, "foi lido como Windows-1252", [][]string{
			{"Data", "Histórico", "Valor"},
			{"01/12/2026", "Liquidação de título – João", "-10,00"},
			{"02/12/2026", "Crédito “especial” €", "5,00"},
		}},
		{"csv/utf16le.csv", "utf-16le", true, "", [][]string{
			{"Data", "Descrição", "Valor"}, {"01/12/2026", "Ação", "1,00"},
		}},
		{"csv/utf16be_nobom.csv", "utf-16be", false, "UTF-16 foi deduzida", [][]string{
			{"Data", "Descricao", "Valor"}, {"01/12/2026", "Teste", "1,00"}, {"02/12/2026", "Outro", "2,00"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			file := mustParse(t, CSV{}, tc.fixture, load(t, tc.fixture))
			wantMeta(t, file, "encoding", tc.encoding)
			if tc.bom {
				wantMeta(t, file, "bom", "true")
			} else if _, has := file.Meta["bom"]; has {
				t.Errorf("Meta[bom] não deveria existir")
			}
			if tc.warning == "" {
				wantNoWarnings(t, file)
			} else {
				wantWarning(t, file, tc.warning)
			}
			table := oneTable(t, file)
			wantRows(t, table.Rows, tc.rows)
			if table.HeaderRow != 0 {
				t.Errorf("HeaderRow = %d", table.HeaderRow)
			}
		})
	}
}

func TestCSVPreambleAndFooter(t *testing.T) {
	file := mustParse(t, CSV{}, "extrato.csv", load(t, "csv/preamble_footer.csv"))
	table := oneTable(t, file)
	// Todas as linhas são mantidas, inclusive preâmbulo e rodapé; só as vazias somem.
	wantRows(t, table.Rows, [][]string{
		{"Banco Fictício S.A."},
		{"Extrato de conta corrente"},
		{"Agência", "Conta"},
		{"0001", "12345-6"},
		{"Período: 01/12/2026 a 31/12/2026"},
		{"Data", "Histórico", "Docto.", "Crédito (R$)", "Débito (R$)", "Saldo (R$)"},
		{"01/12/2026", "SALDO ANTERIOR", "", "", "", "1.000,00"},
		{"02/12/2026", "PIX RECEBIDO", "998877", "250,00", "", "1.250,00"},
		{"03/12/2026", "PAGAMENTO BOLETO", "112233", "", "100,00", "1.150,00"},
		{"Total de créditos", "", "", "250,00", "", ""},
		{"Total de débitos", "", "", "", "100,00", ""},
		{"Saldo final em 31/12/2026", "", "", "", "", "1.150,00"},
	})
	wantInts(t, "SourceRows", table.SourceRows, []int{1, 2, 3, 4, 5, 7, 8, 9, 10, 12, 13, 14})
	// O par "Agência;Conta" do preâmbulo não é confundido com o cabeçalho.
	if table.HeaderRow != 5 {
		t.Errorf("HeaderRow = %d, esperado 5", table.HeaderRow)
	}
	wantNoWarnings(t, file)
}

func TestCSVMultilineField(t *testing.T) {
	file := mustParse(t, CSV{}, "m.csv", load(t, "csv/multiline.csv"))
	table := oneTable(t, file)
	wantRows(t, table.Rows, [][]string{
		{"Data", "Descrição", "Valor"},
		{"01/12/2026", "Linha um\nlinha dois\nlinha três", "10,00"},
		{"02/12/2026", "Normal", "20,00"},
	})
	// A linha seguinte ao campo multilinha continua com o número físico correto.
	wantInts(t, "SourceRows", table.SourceRows, []int{1, 2, 5})
	wantNoWarnings(t, file)
}

func TestCSVMalformedQuotes(t *testing.T) {
	file := mustParse(t, CSV{}, "q.csv", load(t, "csv/bad_quotes.csv"))
	table := oneTable(t, file)
	wantRows(t, table.Rows, [][]string{
		{"Data", "Descrição", "Valor"},
		{"01/12/2026", `JOAO "ZE" SILVA`, "10,00"},
		{"02/12/2026", `Tubo 5" PVC`, "20,00"},
		// aspa que nunca fecha: o campo é lido literalmente e não engole o resto do arquivo
		{"03/12/2026", `"aspas que nunca fecham`, "30,00"},
		{"04/12/2026", "Normal", "40,00"},
	})
	wantMeta(t, file, "malformed_quotes", "2")
	wantWarning(t, file, "Aspas malformadas em 2 linha(s) (linhas 2, 4)")
}

func TestCSVUnterminatedQuoteDoesNotSwallowFile(t *testing.T) {
	withLimits(t, func(l *limitSet) { l.maxQuotedLines = 5 })
	var sb strings.Builder
	sb.WriteString("Data;Descrição;Valor\n01/12/2026;\"abre e não fecha;1,00\n")
	for i := 0; i < 50; i++ {
		sb.WriteString("02/12/2026;linha normal;2,00\n")
	}
	table := oneTable(t, mustParse(t, CSV{}, "u.csv", []byte(sb.String())))
	if len(table.Rows) != 52 {
		t.Fatalf("esperava 52 linhas, vieram %d", len(table.Rows))
	}
	if got := table.Rows[1]; len(got) != 3 || got[1] != `"abre e não fecha` {
		t.Errorf("linha com aspa aberta: %q", got)
	}
}

func TestCSVIrregularRows(t *testing.T) {
	file := mustParse(t, CSV{}, "i.csv", load(t, "csv/irregular.csv"))
	table := oneTable(t, file)
	// Linha curta não é preenchida, linha longa não é truncada; a linha ";;" e a linha em
	// branco (5 e 6) são omitidas.
	wantRows(t, table.Rows, [][]string{
		{"Data", "Descrição", "Valor"},
		{"01/12/2026", "A", "1,00"},
		{"02/12/2026", "B"},
		{"03/12/2026", "C", "3,00", "extra", "mais"},
		{"04/12/2026", "D", "4,00"},
	})
	wantInts(t, "SourceRows", table.SourceRows, []int{1, 2, 3, 4, 7})
	wantMeta(t, file, "irregular_rows", "2")
	wantWarning(t, file, "2 linha(s) têm número de colunas diferente do cabeçalho (3): linhas 3, 4")
}

func TestCSVHeaderOnlyAndEmpty(t *testing.T) {
	file := mustParse(t, CSV{}, "h.csv", load(t, "csv/header_only.csv"))
	table := oneTable(t, file)
	wantRows(t, table.Rows, [][]string{{"Data", "Descrição", "Valor"}})
	if table.HeaderRow != 0 {
		t.Errorf("arquivo só com cabeçalho: HeaderRow = %d", table.HeaderRow)
	}

	mustFail(t, CSV{}, "empty.csv", load(t, "csv/empty.csv"), parsed.ErrEmpty)
	mustFail(t, CSV{}, "blank.csv", load(t, "csv/blank.csv"), parsed.ErrEmpty)
	mustFail(t, CSV{}, "binario.csv", []byte("\x00\x01\x02\x03\x04\x05\x06\x07\x08\x0e\x0f\x10\x11\x12"), parsed.ErrUnsupportedFormat)
}

func TestCSVNoDelimiterSepHintAndControlChars(t *testing.T) {
	file := mustParse(t, CSV{}, "n.txt", load(t, "csv/no_delimiter.txt"))
	wantMeta(t, file, "delimiter", "none")
	wantWarning(t, file, "Nenhum delimitador")
	table := oneTable(t, file)
	wantRows(t, table.Rows, [][]string{{"primeira linha de texto"}, {"segunda linha"}, {"terceira"}})
	if table.HeaderRow != -1 {
		t.Errorf("HeaderRow = %d", table.HeaderRow)
	}

	file = mustParse(t, CSV{}, "s.csv", load(t, "csv/sep_hint.csv"))
	wantMeta(t, file, "delimiter", ",")
	wantMeta(t, file, "delimiter_source", "sep")
	table = oneTable(t, file)
	wantRows(t, table.Rows, [][]string{{"sep=,"}, {"Data", "Valor"}, {"01/12/2026", "10"}, {"02/12/2026", "20"}})
	if table.HeaderRow != 1 {
		t.Errorf("HeaderRow = %d", table.HeaderRow)
	}

	// Caracteres de controle e espaços das pontas (inclusive o não separável) são removidos;
	// o restante do texto fica intacto.
	file = mustParse(t, CSV{}, "c.csv", load(t, "csv/control_chars.csv"))
	table = oneTable(t, file)
	wantRows(t, table.Rows, [][]string{{"Data", "Descrição", "Valor"}, {"01/12/2026", "com controle", "1,00"}})
}

func TestCSVLineEndings(t *testing.T) {
	for name, text := range map[string]string{
		"LF":           "a;b\n1;2\n3;4\n",
		"CRLF":         "a;b\r\n1;2\r\n3;4\r\n",
		"CR":           "a;b\r1;2\r3;4\r",
		"sem final":    "a;b\n1;2\n3;4",
		"mistura":      "a;b\r\n1;2\n3;4\r",
		"vazio no fim": "a;b\n1;2\n3;4\n\n\n",
	} {
		table := oneTable(t, mustParse(t, CSV{}, name, []byte(text)))
		wantRows(t, table.Rows, [][]string{{"a", "b"}, {"1", "2"}, {"3", "4"}})
		wantInts(t, name, table.SourceRows, []int{1, 2, 3})
	}
	// Delimitador no fim da linha gera célula vazia; ela é mantida.
	table := oneTable(t, mustParse(t, CSV{}, "fim", []byte("a;b;\n1;2;")))
	wantRows(t, table.Rows, [][]string{{"a", "b", ""}, {"1", "2", ""}})
}

func TestCSVLimits(t *testing.T) {
	t.Run("linhas", func(t *testing.T) {
		withLimits(t, func(l *limitSet) { l.maxRows = 10 })
		mustFail(t, CSV{}, "r.csv", []byte(strings.Repeat("a;b\n", 11)), ErrLimitExceeded)
	})
	t.Run("colunas", func(t *testing.T) {
		withLimits(t, func(l *limitSet) { l.maxCols = 50 })
		mustFail(t, CSV{}, "c.csv", []byte("a;b\n"+strings.Repeat("x;", 60)+"\n"), ErrLimitExceeded)
	})
	t.Run("células", func(t *testing.T) {
		withLimits(t, func(l *limitSet) { l.maxCells = 100 })
		mustFail(t, CSV{}, "k.csv", []byte(strings.Repeat("a;b;c;d\n", 30)), ErrLimitExceeded)
	})
	t.Run("contexto cancelado", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := (CSV{}).Parse(ctx, parsed.Input{Name: "x.csv", Data: []byte("a;b\n1;2\n")}); err == nil {
			t.Fatal("esperava erro de contexto cancelado")
		}
	})
}

func TestHTMLTableSavedAsXLS(t *testing.T) {
	file := mustParse(t, CSV{}, "extrato.xls", load(t, "mismatch/html_table.xls"))
	if file.Format != parsed.FormatCSV {
		t.Fatalf("formato %q", file.Format)
	}
	wantMeta(t, file, "container", "html")
	wantMeta(t, file, "tables", "1")
	wantMeta(t, file, "encoding", "windows-1252")
	wantWarning(t, file, "página HTML")
	table := oneTable(t, file)
	if table.Name != "Tabela 1" || table.HeaderRow != 1 {
		t.Errorf("nome %q, HeaderRow %d", table.Name, table.HeaderRow)
	}
	wantRows(t, table.Rows, [][]string{
		{"Extrato de Movimentação", "", "", ""}, // colspan=4: valor na primeira, vazias nas demais
		{"Data", "Histórico", "Valor\u00a0(R$)", "Saldo"},
		{"01/12/2026", "Crédito de salário\nref. 11/2026", "3.500,00", "3.500,00"},
		{"02/12/2026", "Compra no cartão & saque", "-120,50", "3.379,50"},
		{"03/12/2026", "Linha sem fechamento", "-1,00", "3.378,50"},
	})
	// A linha 5 da tabela é toda vazia e é omitida; o conteúdo do <script> não vira tabela.
	wantInts(t, "SourceRows", table.SourceRows, []int{1, 2, 3, 4, 6})

	mustFail(t, CSV{}, "sem_tabela.xls", load(t, "mismatch/html_no_table.xls"), parsed.ErrUnsupportedFormat)
	mustFail(t, CSV{}, "tabela_vazia.xls", []byte("<html><table><tr><td></td></tr></table></html>"), parsed.ErrEmpty)
}

func TestHTMLMultipleAndNestedTables(t *testing.T) {
	page := `<HTML><BODY>
<TABLE><TR><TH>Conta</TH><TH>Saldo</TH></TR><TR><TD>123</TD><TD>10,00</TD></TR></TABLE>
<p>texto fora de tabela</p>
<table><tr><td>Data</td><td>Valor</td></tr>
<tr><td>01/12/2026</td><td><table><tr><td>aninhada</td></tr></table></td></tr>
<tr><td>02/12/2026</td><td>5,00</td></tr></table>
</BODY></HTML>`
	file := mustParse(t, CSV{}, "p.html", []byte(page))
	if len(file.Tables) != 2 {
		t.Fatalf("tabelas: %d", len(file.Tables))
	}
	wantRows(t, file.Tables[0].Rows, [][]string{{"Conta", "Saldo"}, {"123", "10,00"}})
	if file.Tables[0].HeaderRow != 0 || file.Tables[1].Name != "Tabela 2" {
		t.Errorf("tabela 0 HeaderRow %d; tabela 1 nome %q", file.Tables[0].HeaderRow, file.Tables[1].Name)
	}
	if got := file.Tables[1].Rows[len(file.Tables[1].Rows)-1]; len(got) != 2 || got[0] != "02/12/2026" || got[1] != "5,00" {
		t.Errorf("última linha da segunda tabela: %q", got)
	}
}
