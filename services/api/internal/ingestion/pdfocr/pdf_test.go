package pdfocr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-pdf/fpdf"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

func TestExtratoDeUmaPagina(t *testing.T) {
	linhas := [][]string{
		{"01/12/2026", "SALDO ANTERIOR", "", "", "10.000,00"},
		{"02/12/2026", "PIX RECEBIDO JOÃO DA SILVA", "000123", "1.234,56", "11.234,56"},
		{"02/12/2026", "TARIFA MANUTENÇÃO DE CONTA", "", "-1.234,56", "10.000,00"},
		{"03/12/2026", "PAGAMENTO DE BOLETO", "987654321", "1.234,56 D", "8.765,44"},
		{"04/12/2026", "TED ENVIADA AÇÃO & CIA LTDA", "55", "-0,01", "8.765,43"},
		{"05/12/2026", "CRÉDITO DE CARTÕES", "A-17/3", "12.345.678,90 C", "12.354.444,33"},
	}
	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	d.texto("Banco de Teste S.A.")
	d.texto("Extrato de conta corrente")
	d.texto("Agência 0001 Conta 12345-6")
	d.linha(colunasExtrato, cabecalhoExtrato)
	for _, l := range linhas {
		d.linha(colunasExtrato, l)
	}

	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if file.Format != parsed.FormatPDF {
		t.Errorf("formato: %q", file.Format)
	}
	if file.OCR != nil {
		t.Errorf("PDF com camada de texto não pode sair com OCR preenchido")
	}
	if len(file.Tables) != 1 {
		t.Fatalf("tabelas: %d (avisos: %q)", len(file.Tables), file.Warnings)
	}
	tabela := file.Tables[0]
	if tabela.Page != 1 || tabela.HeaderRow != 0 {
		t.Errorf("página %d, cabeçalho %d", tabela.Page, tabela.HeaderRow)
	}
	igual(t, tabela.Rows, append([][]string{cabecalhoExtrato}, linhas...))

	if len(file.Pages) != 1 || file.Pages[0].Number != 1 {
		t.Fatalf("páginas: %+v", file.Pages)
	}
	pagina := file.Pages[0]
	for _, esperado := range []string{"Banco de Teste S.A.", "Extrato de conta corrente", "Agência 0001 Conta 12345-6"} {
		if !strings.Contains(pagina.Text, esperado) {
			t.Errorf("texto da página sem %q", esperado)
		}
	}
	if len(tabela.SourceRows) != len(tabela.Rows) {
		t.Fatalf("SourceRows: %d para %d linhas", len(tabela.SourceRows), len(tabela.Rows))
	}
	for i, n := range tabela.SourceRows {
		if n < 1 || n > len(pagina.Lines) {
			t.Fatalf("SourceRows[%d] = %d fora da página", i, n)
		}
		for _, celula := range tabela.Rows[i] {
			if !strings.Contains(pagina.Lines[n-1], celula) {
				t.Errorf("linha %d da página (%q) não contém a célula %q", n, pagina.Lines[n-1], celula)
			}
		}
	}
	if tabela.SourceRows[0] != 4 {
		t.Errorf("o cabeçalho é a 4ª linha da página, obtido %d", tabela.SourceRows[0])
	}
	if file.Meta["pdf.pages"] != "1" || file.Meta["pdf.tables"] != "1" || file.Meta["pdf.table.0.columns"] != "5" {
		t.Errorf("meta: %v", file.Meta)
	}
	if len(file.Warnings) != 0 {
		t.Errorf("avisos inesperados: %q", file.Warnings)
	}
}

func TestExtratoDeVariasPaginasComCabecalhoRepetido(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	esperado := map[int][][]string{}
	n := 0
	for pagina := 1; pagina <= 3; pagina++ {
		d.pagina()
		d.texto(fmt.Sprintf("Extrato de conta corrente - folha %d", pagina))
		d.linha(colunasExtrato, cabecalhoExtrato)
		linhas := [][]string{cabecalhoExtrato}
		for i := 0; i < 40; i++ {
			n++
			l := []string{
				fmt.Sprintf("%02d/12/2026", n%28+1),
				strings.TrimSpace(fmt.Sprintf("LANÇAMENTO NÚMERO %d %s", n, strings.Repeat("X", n%13))),
				fmt.Sprintf("%06d", n*37),
				fmt.Sprintf("-%d.%03d,%02d", n, n*7%1000, n%100),
				fmt.Sprintf("%d.%03d,%02d", 100+n, n*13%1000, n*3%100),
			}
			d.linha(colunasExtrato, l)
			linhas = append(linhas, l)
		}
		esperado[pagina] = linhas
	}

	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Pages) != 3 || len(file.Tables) != 3 {
		t.Fatalf("páginas %d, tabelas %d (avisos: %q)", len(file.Pages), len(file.Tables), file.Warnings)
	}
	for i, tabela := range file.Tables {
		if tabela.Page != i+1 || tabela.HeaderRow != 0 {
			t.Errorf("tabela %d: página %d, cabeçalho %d", i, tabela.Page, tabela.HeaderRow)
		}
		igual(t, tabela.Rows, esperado[i+1])
	}
	if got := file.Meta["pdf.same_structure"]; got != "0,1,2" {
		t.Errorf("pdf.same_structure = %q, esperado %q", got, "0,1,2")
	}
}

func TestHistoricoComLinhaDeContinuacao(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	d.texto("Extrato")
	d.linha(colunasExtrato, cabecalhoExtrato)
	d.linha(colunasExtrato, []string{"02/12/2026", "PIX RECEBIDO", "000123", "1.234,56", "11.234,56"})
	d.linha(colunasExtrato, []string{"", "JOÃO DA SILVA CPF ***.123.456-**", "", "", ""})
	d.linha(colunasExtrato, []string{"03/12/2026", "PAGAMENTO DE BOLETO", "000124", "-200,00", "11.034,56"})
	d.linha(colunasExtrato, []string{"04/12/2026", "TED ENVIADA", "000125", "-34,56", "11.000,00"})
	d.linha(colunasExtrato, []string{"", "FAVORECIDO: PADARIA PÃO QUENTE", "", "", ""})
	d.linha(colunasExtrato, []string{"", "FINALIDADE: PAGAMENTO A FORNECEDOR", "", "", ""})

	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Tables) != 1 {
		t.Fatalf("tabelas: %d (avisos: %q)", len(file.Tables), file.Warnings)
	}
	igual(t, file.Tables[0].Rows, [][]string{
		cabecalhoExtrato,
		{"02/12/2026", "PIX RECEBIDO", "000123", "1.234,56", "11.234,56"},
		{"", "JOÃO DA SILVA CPF ***.123.456-**", "", "", ""},
		{"03/12/2026", "PAGAMENTO DE BOLETO", "000124", "-200,00", "11.034,56"},
		{"04/12/2026", "TED ENVIADA", "000125", "-34,56", "11.000,00"},
		{"", "FAVORECIDO: PADARIA PÃO QUENTE", "", "", ""},
		{"", "FINALIDADE: PAGAMENTO A FORNECEDOR", "", "", ""},
	})
}

// Valores de comprimentos muito diferentes, alinhados à direita, têm de cair na mesma coluna.
func TestValoresAlinhadosADireitaEmFormatoBrasileiro(t *testing.T) {
	valores := []string{"1.234,56", "-1.234,56", "1.234,56 D", "0,01", "-0,01", "999.999.999,99", "1.234,56 C", "12,00-", "(1.234,56)", "R$ 1.234,56"}
	for _, fonte := range []string{"Helvetica", "Times", "Courier"} {
		t.Run(fonte, func(t *testing.T) {
			d := novoPDF(t, fonte, 8)
			d.pagina()
			d.linha(colunasExtrato, cabecalhoExtrato)
			var esperado [][]string
			esperado = append(esperado, cabecalhoExtrato)
			for i, v := range valores {
				l := []string{fmt.Sprintf("%02d/12/2026", i+1), "LANÇAMENTO" + strings.Repeat(" Mi", i), fmt.Sprint(1000 + i), v, valores[len(valores)-1-i]}
				d.linha(colunasExtrato, l)
				esperado = append(esperado, l)
			}
			file := ler(t, NewPDF(nil, Options{}), d.bytes())
			if len(file.Tables) != 1 {
				t.Fatalf("tabelas: %d (avisos: %q)", len(file.Tables), file.Warnings)
			}
			igual(t, file.Tables[0].Rows, esperado)
		})
	}
}

// Relatório de texto monoespaçado, com as colunas alinhadas por espaços dentro de uma só linha.
func TestExtratoMonoespacadoAlinhadoPorEspacos(t *testing.T) {
	d := novoPDF(t, "Courier", 8)
	d.pagina()
	formato := "%-12s%-34s%-10s%14s%16s"
	linhas := [][]string{
		{"Data", "Histórico", "Docto", "Valor", "Saldo"},
		{"01/12/2026", "PIX RECEBIDO MARIA", "0001", "1.234,56", "11.234,56"},
		{"02/12/2026", "TARIFA", "0002", "-12,00", "11.222,56"},
		{"03/12/2026", "COMPRA CARTÃO DÉBITO LOJA 12", "0003", "-1.000.000,00", "-988.777,44"},
	}
	for _, l := range linhas {
		d.texto(fmt.Sprintf(formato, l[0], l[1], l[2], l[3], l[4]))
	}
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Tables) != 1 {
		t.Fatalf("tabelas: %d (avisos: %q; linhas: %q)", len(file.Tables), file.Warnings, file.Pages[0].Lines)
	}
	igual(t, file.Tables[0].Rows, linhas)
	if file.Tables[0].HeaderRow != 0 {
		t.Errorf("cabeçalho: %d", file.Tables[0].HeaderRow)
	}
}

func TestTextoCorridoNaoGeraTabela(t *testing.T) {
	paragrafo := "Declaramos para os devidos fins que a empresa mantém conta corrente nesta instituição desde 2019, " +
		"com movimentação regular, e que em 30/11/2026 o saldo disponível era de R$ 1.234,56, conforme registros internos. " +
		"Esta declaração não substitui o extrato oficial e é emitida a pedido do interessado, sem rasuras."
	for _, alinhamento := range []string{"L", "J"} {
		t.Run(alinhamento, func(t *testing.T) {
			d := novoPDF(t, "Times", 11)
			d.pagina()
			d.texto("DECLARAÇÃO")
			for i := 0; i < 6; i++ {
				d.f.MultiCell(0, 5.5, d.tr(paragrafo), "", alinhamento, false)
				d.f.Ln(3)
			}
			file := ler(t, NewPDF(nil, Options{}), d.bytes())
			if len(file.Tables) != 0 {
				t.Fatalf("texto corrido gerou %d tabela(s): %q", len(file.Tables), file.Tables[0].Rows)
			}
			if !strings.Contains(strings.Join(file.Warnings, "\n"), "não tem estrutura tabular reconhecível") {
				t.Errorf("faltou o aviso de ausência de tabela: %q", file.Warnings)
			}
			texto := strings.Join(strings.Fields(file.Pages[0].Text), " ")
			for _, trecho := range []string{"DECLARAÇÃO", "conta corrente nesta instituição desde 2019", "R$ 1.234,56", "sem rasuras."} {
				if !strings.Contains(texto, trecho) {
					t.Errorf("texto da página sem %q", trecho)
				}
			}
		})
	}
}

// Linha de título com três trechos fora das colunas e marca-d'água em ângulo não podem
// destruir a tabela.
func TestTituloEmTresPartesEMarcaDagua(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	d.f.TransformBegin()
	d.f.TransformRotate(45, 100, 150)
	d.f.Text(60, 150, "CONFIDENCIAL")
	d.f.TransformEnd()
	d.linha([]coluna{{60, "L"}, {70, "C"}, {55, "R"}}, []string{"Banco de Teste", "Período 01/12/2026 a 31/12/2026", "Folha 1"})
	d.texto("Cliente: Empresa Exemplo Ltda")
	d.linha(colunasExtrato, cabecalhoExtrato)
	var esperado [][]string
	esperado = append(esperado, cabecalhoExtrato)
	for i := 0; i < 8; i++ {
		l := []string{fmt.Sprintf("%02d/12/2026", i+1), fmt.Sprintf("LANÇAMENTO %d", i), fmt.Sprint(100 + i), fmt.Sprintf("-%d,00", i+1), fmt.Sprintf("%d.000,00", 9-i)}
		d.linha(colunasExtrato, l)
		esperado = append(esperado, l)
	}
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Tables) != 1 {
		t.Fatalf("tabelas: %d (avisos: %q)", len(file.Tables), file.Warnings)
	}
	// As linhas anteriores ao cabeçalho permanecem na tabela, antes de HeaderRow: nada é descartado.
	tabela := file.Tables[0]
	if tabela.HeaderRow != 2 {
		t.Fatalf("cabeçalho na linha %d: %q", tabela.HeaderRow, tabela.Rows)
	}
	igual(t, tabela.Rows[2:], esperado)
	if got := strings.Join(tabela.Rows[0], "|") + "/" + strings.Join(tabela.Rows[1], "|"); !strings.Contains(got, "Banco de Teste") || !strings.Contains(got, "Cliente: Empresa Exemplo Ltda") {
		t.Errorf("linhas anteriores ao cabeçalho: %q", got)
	}
	if strings.Contains(file.Pages[0].Text, "CONFIDENCIAL") {
		t.Errorf("a marca-d'água em ângulo entrou no texto da página")
	}
	if !strings.Contains(strings.Join(file.Warnings, "\n"), "em ângulo") {
		t.Errorf("faltou o aviso de texto em ângulo: %q", file.Warnings)
	}
}

func TestTextoDentroDeFormularioEmbutido(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	modelo := d.f.CreateTemplate(func(tpl *fpdf.Tpl) {
		tpl.SetFont("Helvetica", "", 9)
		tpl.SetXY(10, 10)
		for _, l := range [][]string{cabecalhoExtrato, {"01/12/2026", "PIX", "1", "10,00", "10,00"}, {"02/12/2026", "TED", "2", "-5,00", "5,00"}} {
			for i, c := range l {
				ln := 0
				if i == len(l)-1 {
					ln = 1
				}
				tpl.CellFormat(colunasExtrato[i].largura, 5, d.tr(c), "", ln, colunasExtrato[i].alinha, false, 0, "")
			}
		}
	})
	d.pagina()
	d.f.UseTemplate(modelo)
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Tables) != 1 {
		t.Fatalf("tabelas: %d (avisos: %q, linhas: %q)", len(file.Tables), file.Warnings, file.Pages[0].Lines)
	}
	igual(t, file.Tables[0].Rows, [][]string{cabecalhoExtrato, {"01/12/2026", "PIX", "1", "10,00", "10,00"}, {"02/12/2026", "TED", "2", "-5,00", "5,00"}})
}

// Fonte TrueType incorporada com codificação de dois bytes (o caso da maioria dos PDFs atuais).
func TestFonteCompostaIncorporada(t *testing.T) {
	var fonte []byte
	for _, caminho := range []string{`C:\Windows\Fonts\arial.ttf`, "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf"} {
		if b, err := os.ReadFile(caminho); err == nil {
			fonte = b
			break
		}
	}
	if fonte == nil {
		t.Skip("nenhuma fonte TrueType do sistema disponível para o teste")
	}
	d := novoPDF(t, "Helvetica", 9)
	d.f.AddUTF8FontFromBytes("sistema", "", fonte)
	d.f.SetFont("sistema", "", 9)
	d.tr = func(s string) string { return s }
	d.pagina()
	linhas := [][]string{
		cabecalhoExtrato,
		{"01/12/2026", "PIX RECEBIDO JOÃO DA SILVA", "000123", "1.234,56", "11.234,56"},
		{"02/12/2026", "TARIFA MANUTENÇÃO", "000124", "-1.234,56", "10.000,00"},
		{"03/12/2026", "CRÉDITO", "5", "999.999,99 C", "1.009.999,99"},
	}
	for _, l := range linhas {
		d.linha(colunasExtrato, l)
	}
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Tables) != 1 {
		t.Fatalf("tabelas: %d (avisos: %q, linhas: %q)", len(file.Tables), file.Warnings, file.Pages[0].Lines)
	}
	igual(t, file.Tables[0].Rows, linhas)
}

func TestPDFVazio(t *testing.T) {
	p := NewPDF(nil, Options{})
	for nome, data := range map[string][]byte{
		"zero bytes":       nil,
		"só espaços":       []byte("  \n\n "),
		"página em branco": func() []byte { d := novoPDF(t, "Helvetica", 9); d.pagina(); return d.bytes() }(),
		"sem páginas":      func() []byte { d := novoPDF(t, "Helvetica", 9); return d.bytes() }(),
	} {
		t.Run(nome, func(t *testing.T) {
			file, err := p.Parse(context.Background(), parsed.Input{Data: data})
			if !errors.Is(err, parsed.ErrEmpty) {
				t.Fatalf("esperado ErrEmpty, obtido %v (arquivo %+v)", err, file)
			}
			if file != nil {
				t.Errorf("erro acompanhado de conteúdo")
			}
		})
	}
}

func extratoSimples(t *testing.T, paginas int) []byte {
	d := novoPDF(t, "Helvetica", 9)
	for p := 0; p < paginas; p++ {
		d.pagina()
		d.linha(colunasExtrato, cabecalhoExtrato)
		for i := 0; i < 12; i++ {
			d.linha(colunasExtrato, []string{fmt.Sprintf("%02d/12/2026", i+1), "LANÇAMENTO", fmt.Sprint(i), "-1,00", "9,00"})
		}
	}
	return d.bytes()
}

// erroDoContrato diz se o erro é um dos previstos para arquivo que não pôde ser lido.
func erroDoContrato(err error) bool {
	for _, alvo := range []error{parsed.ErrCorrupted, parsed.ErrEmpty, parsed.ErrEncrypted, parsed.ErrOCRUnavailable, ErrLimit} {
		if errors.Is(err, alvo) {
			return true
		}
	}
	return false
}

func parseComPrazo(t *testing.T, data []byte) (*parsed.File, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	file, err := NewPDF(nil, Options{}).Parse(ctx, parsed.Input{Data: data})
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a leitura não terminou em 30 s com entrada de %d bytes", len(data))
	}
	return file, err
}

func TestBytesTruncados(t *testing.T) {
	inteiro := extratoSimples(t, 2)
	for corte := 0; corte < len(inteiro)-8; corte += len(inteiro)/97 + 1 {
		file, err := parseComPrazo(t, inteiro[:corte])
		if err == nil {
			t.Fatalf("truncado em %d de %d bytes foi lido sem erro (%d páginas)", corte, len(inteiro), len(file.Pages))
		}
		if corte > 0 && !errors.Is(err, parsed.ErrCorrupted) {
			t.Fatalf("truncado em %d: esperado ErrCorrupted, obtido %v", corte, err)
		}
	}
}

func TestBytesAleatorios(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261222))
	for i := 0; i < 300; i++ {
		data := make([]byte, 1+rnd.Intn(8192))
		rnd.Read(data)
		switch i % 3 {
		case 1:
			copy(data, "%PDF-1.4\n")
		case 2:
			data = append(append([]byte("%PDF-1.7\n"), data...), []byte("\nstartxref\n12\n%%EOF\n")...)
		}
		if _, err := parseComPrazo(t, data); !errors.Is(err, parsed.ErrCorrupted) {
			t.Fatalf("caso %d: esperado ErrCorrupted, obtido %v", i, err)
		}
	}
}

// Um PDF válido com bytes alterados ao acaso nunca pode derrubar o processo: ou é lido, ou
// devolve um erro do contrato.
func TestPDFComBytesAlterados(t *testing.T) {
	inteiro := extratoSimples(t, 2)
	rnd := rand.New(rand.NewSource(7))
	lidos := 0
	variacoes := 600
	if n, err := strconv.Atoi(os.Getenv("PDFOCR_VARIACOES")); err == nil && n > 0 {
		variacoes = n
	}
	for i := 0; i < variacoes; i++ {
		data := append([]byte(nil), inteiro...)
		for k := 0; k < 1+i%6; k++ {
			data[rnd.Intn(len(data))] = byte(rnd.Intn(256))
		}
		file, err := parseComPrazo(t, data)
		switch {
		case err == nil:
			lidos++
			if file == nil || len(file.Pages) == 0 {
				t.Fatalf("caso %d: sucesso sem conteúdo", i)
			}
		case !erroDoContrato(err):
			t.Fatalf("caso %d: erro fora do contrato: %v", i, err)
		}
	}
	t.Logf("%d de %d variações ainda legíveis", lidos, variacoes)
}

func TestPDFProtegidoPorSenha(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	d.f.SetProtection(0, "segredo", "dono")
	d.pagina()
	d.linha(colunasExtrato, cabecalhoExtrato)
	_, err := NewPDF(nil, Options{}).Parse(context.Background(), parsed.Input{Data: d.bytes()})
	if !errors.Is(err, parsed.ErrEncrypted) {
		t.Fatalf("esperado ErrEncrypted, obtido %v", err)
	}
}

// Restrição de permissões com senha de abertura vazia não impede a leitura.
func TestPDFComRestricaoSemSenhaDeAbertura(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	d.f.SetProtection(0, "", "dono")
	d.pagina()
	d.linha(colunasExtrato, cabecalhoExtrato)
	d.linha(colunasExtrato, []string{"01/12/2026", "PIX RECEBIDO", "1", "10,00", "10,00"})
	d.linha(colunasExtrato, []string{"02/12/2026", "TARIFA", "2", "-1,00", "9,00"})
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Tables) != 1 || file.Tables[0].Rows[1][1] != "PIX RECEBIDO" {
		t.Fatalf("conteúdo: %+v", file.Tables)
	}
}

func TestTetos(t *testing.T) {
	data := extratoSimples(t, 3)
	if _, err := NewPDF(nil, Options{MaxPages: 2}).Parse(context.Background(), parsed.Input{Data: data}); !errors.Is(err, ErrLimit) {
		t.Errorf("teto de páginas: obtido %v", err)
	}
	if _, err := NewPDF(nil, Options{MaxTextBytes: 200}).Parse(context.Background(), parsed.Input{Data: data}); !errors.Is(err, ErrLimit) {
		t.Errorf("teto de texto: obtido %v", err)
	}
	if _, err := NewPDF(nil, Options{MaxPages: 3}).Parse(context.Background(), parsed.Input{Data: data}); err != nil {
		t.Errorf("no limite exato não pode falhar: %v", err)
	}
}

func TestContextoCancelado(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewPDF(nil, Options{}).Parse(ctx, parsed.Input{Data: extratoSimples(t, 1)}); !errors.Is(err, context.Canceled) {
		t.Fatalf("esperado context.Canceled, obtido %v", err)
	}
}

func TestBytesAlheiosAntesEDepoisDoPDF(t *testing.T) {
	data := append([]byte("\r\n\xef\xbb\xbf"), extratoSimples(t, 1)...)
	data = append(data, []byte("\r\n--fim-do-anexo--\r\n")...)
	file := ler(t, NewPDF(nil, Options{}), data)
	if len(file.Tables) != 1 {
		t.Fatalf("tabelas: %d", len(file.Tables))
	}
}

// Rótulos centralizados sobre dados alinhados à esquerda e à direita, com colunas de débito
// e crédito preenchidas alternadamente.
func TestDebitoECreditoEsparsosComCabecalhoCentralizado(t *testing.T) {
	cols := []coluna{{22, "L"}, {70, "L"}, {20, "C"}, {26, "R"}, {26, "R"}, {26, "R"}}
	centro := []coluna{{22, "C"}, {70, "C"}, {20, "C"}, {26, "C"}, {26, "C"}, {26, "C"}}
	linhas := [][]string{
		{"Data", "Histórico", "Docto.", "Débito", "Crédito", "Saldo"},
		{"", "SALDO ANTERIOR", "", "", "", "1.000,00"},
		{"01/12", "PIX RECEBIDO", "123", "", "500,00", "1.500,00"},
		{"02/12", "TARIFA", "", "12,00", "", "1.488,00"},
		{"03/12", "BOLETO", "77", "88,00", "", "1.400,00"},
		{"04/12", "TED RECEBIDA", "9", "", "600,00", "2.000,00"},
		{"", "SALDO FINAL", "", "", "", "2.000,00"},
	}
	d := novoPDF(t, "Helvetica", 8)
	d.pagina()
	d.linha(centro, linhas[0])
	for _, l := range linhas[1:] {
		d.linha(cols, l)
	}
	d.f.Ln(20)
	d.texto("Página 1 de 1 - Emitido em 22/12/2026 às 10:00")
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Tables) != 1 {
		t.Fatalf("tabelas: %d (avisos: %q)", len(file.Tables), file.Warnings)
	}
	igual(t, file.Tables[0].Rows, linhas)
	if file.Tables[0].HeaderRow != 0 {
		t.Errorf("cabeçalho: %d", file.Tables[0].HeaderRow)
	}
}

// Coluna que o cabeçalho nomeia e nenhuma linha preenche continua existindo, vazia.
func TestColunaNomeadaNoCabecalhoESemDados(t *testing.T) {
	centro := []coluna{{22, "C"}, {78, "C"}, {25, "C"}, {30, "C"}, {30, "C"}}
	linhas := [][]string{
		cabecalhoExtrato,
		{"01/12/2026", "PIX RECEBIDO", "", "10,00", "10,00"},
		{"02/12/2026", "TARIFA", "", "-1,00", "9,00"},
		{"03/12/2026", "TED", "", "-4,00", "5,00"},
	}
	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	d.linha(centro, linhas[0])
	for _, l := range linhas[1:] {
		d.linha(colunasExtrato, l)
	}
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Tables) != 1 {
		t.Fatalf("tabelas: %d (avisos: %q)", len(file.Tables), file.Warnings)
	}
	igual(t, file.Tables[0].Rows, linhas)
}

func TestDuasTabelasNaMesmaPagina(t *testing.T) {
	tres := []coluna{{40, "L"}, {40, "R"}, {40, "R"}}
	vendas := [][]string{{"Bandeira", "Bruto", "Líquido"}, {"Visa", "1.000,00", "980,00"}, {"Master", "2.000,00", "1.950,00"}}
	extrato := [][]string{cabecalhoExtrato}
	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	d.texto("Vendas por bandeira")
	for _, l := range vendas {
		d.linha(tres, l)
	}
	d.f.Ln(6)
	for _, frase := range []string{"Observações gerais sobre o período, em texto corrido.", "Outra frase para separar as tabelas.", "Mais uma.", "E outra ainda."} {
		d.texto(frase)
	}
	d.linha(colunasExtrato, cabecalhoExtrato)
	for i := 0; i < 4; i++ {
		l := []string{fmt.Sprintf("%02d/12/2026", i+1), "LANÇAMENTO", fmt.Sprint(i), "-1,00", "9,00"}
		d.linha(colunasExtrato, l)
		extrato = append(extrato, l)
	}
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Tables) != 2 {
		t.Fatalf("tabelas: %d (avisos: %q)", len(file.Tables), file.Warnings)
	}
	igual(t, file.Tables[0].Rows, vendas)
	igual(t, file.Tables[1].Rows, extrato)
	if file.Tables[0].Name == file.Tables[1].Name || file.Tables[1].SourceRows[0] != 9 {
		t.Errorf("nomes %q/%q, primeira linha da segunda tabela %d", file.Tables[0].Name, file.Tables[1].Name, file.Tables[1].SourceRows[0])
	}
	if _, ok := file.Meta["pdf.same_structure"]; ok {
		t.Errorf("tabelas de estruturas diferentes marcadas como iguais: %v", file.Meta)
	}
}

// Limite declarado: o leitor só reconstrói tabela com três colunas ou mais.
func TestTabelaDeDuasColunasNaoEReconstruida(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	for i := 0; i < 6; i++ {
		d.linha([]coluna{{60, "L"}, {40, "R"}}, []string{fmt.Sprintf("%02d/12/2026", i+1), fmt.Sprintf("%d.000,00", i+1)})
	}
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Tables) != 0 {
		t.Fatalf("tabelas: %+v", file.Tables)
	}
	if file.Pages[0].Lines[2] != "03/12/2026 3.000,00" {
		t.Errorf("linhas: %q", file.Pages[0].Lines)
	}
}

func TestTresColunasDeTextoNaoSaoTabela(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	for i := 0; i < 8; i++ {
		d.linha([]coluna{{60, "L"}, {60, "L"}, {60, "L"}}, []string{"texto em coluna um", "texto em coluna dois", "texto em coluna três"})
	}
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if len(file.Tables) != 0 {
		t.Fatalf("diagramação em colunas virou tabela: %+v", file.Tables)
	}
	if !strings.Contains(strings.Join(file.Warnings, "\n"), "não foram reconstruídas") {
		t.Errorf("avisos: %q", file.Warnings)
	}
}

// Histórico impresso por cima da coluna vizinha: as células não são separáveis.
func TestHistoricoQueInvadeAColunaVizinha(t *testing.T) {
	gerar := func(aCada int) []byte {
		d := novoPDF(t, "Helvetica", 9)
		d.pagina()
		d.linha(colunasExtrato, cabecalhoExtrato)
		for i := 0; i < 12; i++ {
			h := "LANÇAMENTO"
			if i%aCada == 1 {
				h = "LANÇAMENTO COM HISTÓRICO MUITO COMPRIDO QUE INVADE A COLUNA SEGUINTE XXXXX"
			}
			d.linha(colunasExtrato, []string{fmt.Sprintf("%02d/12/2026", i+1), h, fmt.Sprint(i), "-1,00", "9,00"})
		}
		return d.bytes()
	}

	t.Run("muitas linhas: sem tabela", func(t *testing.T) {
		file := ler(t, NewPDF(nil, Options{}), gerar(3))
		if len(file.Tables) != 0 {
			t.Fatalf("tabela inventada: %q", file.Tables[0].Rows)
		}
		avisos := strings.Join(file.Warnings, "\n")
		if !strings.Contains(avisos, "não tinham colunas estáveis") || !strings.Contains(avisos, "não tem estrutura tabular reconhecível") {
			t.Errorf("avisos: %q", file.Warnings)
		}
		if got := file.Pages[0].Lines[2]; got != "02/12/2026 LANÇAMENTO COM HISTÓRICO MUITO COMPRIDO QUE INVADE A COLUNA SEGUINTE XXXXX 1 -1,00 9,00" {
			t.Errorf("o texto da página tem de continuar legível: %q", got)
		}
	})
	t.Run("uma linha: tabela com aviso", func(t *testing.T) {
		file := ler(t, NewPDF(nil, Options{}), gerar(100))
		if len(file.Tables) != 1 {
			t.Fatalf("tabelas: %d (avisos: %q)", len(file.Tables), file.Warnings)
		}
		linhas := file.Tables[0].Rows
		if len(linhas) != 13 || len(linhas[2]) != 5 {
			t.Fatalf("linhas: %q", linhas)
		}
		igual(t, linhas[1:2], [][]string{{"01/12/2026", "LANÇAMENTO", "0", "-1,00", "9,00"}})
		// A linha problemática não perde texto: fica inteira numa célula e é apontada no aviso.
		// O histórico cobre o documento e o valor: os três saem juntos, na ordem em que foram impressos.
		if linhas[2][1] != "LANÇAMENTO COM HISTÓRICO MUITO COMPRIDO QUE INVADE A COLUNA SEGUINTE XXXXX 1 -1,00" ||
			linhas[2][0] != "02/12/2026" || linhas[2][2] != "" || linhas[2][3] != "" || linhas[2][4] != "9,00" {
			t.Errorf("linha com invasão: %q", linhas[2])
		}
		if !strings.Contains(strings.Join(file.Warnings, "\n"), "linha(s) 3 da página atravessa mais de uma coluna") {
			t.Errorf("avisos: %q", file.Warnings)
		}
	})
}

// FuzzParse alimenta o fuzzing nativo do Go; em execução normal só percorre as sementes.
func FuzzParse(f *testing.F) {
	d := novoPDF(&testing.T{}, "Helvetica", 9)
	d.pagina()
	d.linha(colunasExtrato, cabecalhoExtrato)
	d.linha(colunasExtrato, []string{"01/12/2026", "PIX", "1", "10,00", "10,00"})
	d.linha(colunasExtrato, []string{"02/12/2026", "TED", "2", "-5,00", "5,00"})
	var buf bytes.Buffer
	if err := d.f.Output(&buf); err != nil {
		f.Fatal(err)
	}
	f.Add(buf.Bytes())
	f.Add([]byte("%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\ntrailer<</Root 1 0 R>>\nstartxref\n9\n%%EOF"))
	f.Add([]byte{})
	p := NewPDF(nil, Options{MaxPages: 20})
	f.Fuzz(func(t *testing.T, data []byte) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		file, err := p.Parse(ctx, parsed.Input{Data: data})
		switch {
		case err == nil:
			if file == nil || len(file.Pages) == 0 {
				t.Fatal("sucesso sem conteúdo")
			}
			for _, tabela := range file.Tables {
				if len(tabela.Rows) != len(tabela.SourceRows) || tabela.HeaderRow >= len(tabela.Rows) {
					t.Fatalf("tabela inconsistente: %+v", tabela)
				}
			}
		case errors.Is(err, context.DeadlineExceeded):
			t.Skip("entrada lenta demais")
		case !erroDoContrato(err):
			t.Fatalf("erro fora do contrato: %v", err)
		}
	})
}
