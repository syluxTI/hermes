package pdfocr

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

func pdfSoImagem(t *testing.T, paginas int) []byte {
	d := novoPDF(t, "Helvetica", 9)
	img := imagemDigitalizada(t)
	for i := 0; i < paginas; i++ {
		d.paginaImagem("digitalizada", img)
	}
	return d.bytes()
}

func TestDigitalizadoSemMotorDisponivel(t *testing.T) {
	data := pdfSoImagem(t, 2)
	indisponivel := &motorFalso{disponivel: false, paginas: []parsed.OCRPage{{Number: 1, Text: "x"}}}
	for nome, p := range map[string]*PDF{
		"sem motor":          NewPDF(nil, Options{}),
		"motor indisponível": NewPDF(indisponivel, Options{}),
	} {
		t.Run(nome, func(t *testing.T) {
			file, err := p.Parse(context.Background(), parsed.Input{Data: data})
			if !errors.Is(err, parsed.ErrOCRUnavailable) {
				t.Fatalf("esperado ErrOCRUnavailable, obtido %v", err)
			}
			if file != nil {
				t.Error("erro acompanhado de conteúdo")
			}
			if !strings.Contains(err.Error(), "2 de 2 página(s)") {
				t.Errorf("a mensagem deveria dizer quantas páginas dependem de OCR: %v", err)
			}
		})
	}
	if indisponivel.chamadas != 0 {
		t.Error("motor indisponível foi chamado")
	}
}

func TestDigitalizadoComMotorSemPosicao(t *testing.T) {
	linhas := []string{"EXTRATO DIGITALIZADO", "01/12/2026 PIX RECEBIDO 1.234,56", "02/12/2026 TARIFA -12,00"}
	motor := &motorFalso{disponivel: true, paginas: []parsed.OCRPage{
		{Number: 1, Text: strings.Join(linhas, "\n"), Lines: linhas, Confidence: 0.83},
	}}
	file := ler(t, NewPDF(motor, Options{}), pdfSoImagem(t, 1))
	if file.OCR == nil {
		t.Fatal("File.OCR não preenchido")
	}
	if file.OCR.Engine != "motor-falso" || file.OCR.Language != "por" || file.OCR.Confidence != 0.83 ||
		len(file.OCR.PageConfidence) != 1 || file.OCR.PageConfidence[0] != 0.83 {
		t.Errorf("OCR: %+v", file.OCR)
	}
	if len(file.Pages) != 1 || file.Pages[0].Text != strings.Join(linhas, "\n") || len(file.Pages[0].Lines) != 3 {
		t.Errorf("página: %+v", file.Pages)
	}
	if len(file.Tables) != 0 {
		t.Errorf("sem posição de palavras não há como reconstruir tabela: %+v", file.Tables)
	}
	avisos := strings.Join(file.Warnings, "\n")
	if !strings.Contains(avisos, "não informa a posição das palavras") || !strings.Contains(avisos, "não tem estrutura tabular reconhecível") {
		t.Errorf("avisos: %q", file.Warnings)
	}
	if file.Meta["pdf.ocr_pages"] != "1" {
		t.Errorf("meta: %v", file.Meta)
	}
}

func TestDocumentoMisto(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	d.texto("Folha com camada de texto")
	d.linha(colunasExtrato, cabecalhoExtrato)
	d.linha(colunasExtrato, []string{"01/12/2026", "PIX RECEBIDO", "1", "10,00", "10,00"})
	d.linha(colunasExtrato, []string{"02/12/2026", "TARIFA", "2", "-1,00", "9,00"})
	img := imagemDigitalizada(t)
	d.paginaImagem("digitalizada", img)
	d.paginaImagem("digitalizada", img)

	// O motor reconhece o documento inteiro; o leitor só pode usar o OCR das páginas sem texto.
	motor := &motorFalso{disponivel: true, paginas: []parsed.OCRPage{
		{Number: 1, Text: "OCR DA PAGINA 1", Lines: []string{"OCR DA PAGINA 1"}, Confidence: 0.10},
		{Number: 2, Text: strings.Repeat("a", 100), Lines: []string{strings.Repeat("a", 100)}, Confidence: 0.90},
		{Number: 3, Text: strings.Repeat("b", 300), Lines: []string{strings.Repeat("b", 300)}, Confidence: 0.50},
	}}
	file := ler(t, NewPDF(motor, Options{}), d.bytes())
	if file.OCR == nil {
		t.Fatal("documento com qualquer página de OCR tem de sair com File.OCR preenchido")
	}
	// Ponderada pelo texto: (0,90×100 + 0,50×300) / 400 = 0,60.
	if math.Abs(file.OCR.Confidence-0.60) > 1e-9 {
		t.Errorf("confiança ponderada: %v", file.OCR.Confidence)
	}
	if len(file.OCR.PageConfidence) != 2 || file.OCR.PageConfidence[0] != 0.90 || file.OCR.PageConfidence[1] != 0.50 {
		t.Errorf("confiança por página: %v", file.OCR.PageConfidence)
	}
	if file.Meta["pdf.ocr_pages"] != "2,3" {
		t.Errorf("pdf.ocr_pages = %q", file.Meta["pdf.ocr_pages"])
	}
	if len(file.Pages) != 3 {
		t.Fatalf("páginas: %d", len(file.Pages))
	}
	if !strings.Contains(file.Pages[0].Text, "Folha com camada de texto") || strings.Contains(file.Pages[0].Text, "OCR DA PAGINA 1") {
		t.Errorf("a página 1 tem de vir da camada de texto: %q", file.Pages[0].Text)
	}
	if file.Pages[1].Text != strings.Repeat("a", 100) || file.Pages[2].Text != strings.Repeat("b", 300) {
		t.Errorf("páginas digitalizadas: %q / %q", file.Pages[1].Text, file.Pages[2].Text)
	}
	if len(file.Tables) != 1 || file.Tables[0].Page != 1 || file.Tables[0].Rows[1][1] != "PIX RECEBIDO" {
		t.Errorf("tabela da página com texto: %+v", file.Tables)
	}
}

func TestPDFComTextoNaoAcionaOCR(t *testing.T) {
	motor := &motorFalso{disponivel: true, paginas: []parsed.OCRPage{{Number: 1, Text: "x", Confidence: 1}}}
	file := ler(t, NewPDF(motor, Options{}), extratoSimples(t, 2))
	if file.OCR != nil || motor.chamadas != 0 {
		t.Errorf("OCR=%+v chamadas=%d", file.OCR, motor.chamadas)
	}
	if _, ok := file.Meta["pdf.ocr_pages"]; ok {
		t.Errorf("meta: %v", file.Meta)
	}
}

// palavrasDeTabela posiciona as células como um digitalizador a 300 dpi as mostraria:
// caracteres de 20 px, palavras separadas por 12 px, colunas à esquerda ou à direita.
func palavrasDeTabela(linhas [][]string, esquerda []int, direita []int) []Word {
	var words []Word
	for i, l := range linhas {
		for c, celula := range l {
			if celula == "" {
				continue
			}
			partes := strings.Fields(celula)
			total := -12
			for _, p := range partes {
				total += len([]rune(p))*20 + 12
			}
			x := esquerda[c]
			if direita[c] > 0 {
				x = direita[c] - total
			}
			for _, p := range partes {
				w := len([]rune(p)) * 20
				words = append(words, Word{
					Text: p, Left: x, Top: 200 + i*60, Width: w, Height: 30,
					Block: 1, Paragraph: 1, Line: i + 1, Confidence: 0.9, Scored: true,
				})
				x += w + 12
			}
		}
	}
	return words
}

func TestDigitalizadoComPosicaoReconstroiTabela(t *testing.T) {
	linhas := [][]string{
		{"Data", "Histórico", "Documento", "Valor", "Saldo"},
		{"01/12/2026", "PIX RECEBIDO JOÃO DA SILVA", "000123", "1.234,56", "11.234,56"},
		{"", "CPF ***.123.456-**", "", "", ""},
		{"02/12/2026", "TARIFA", "", "-45,90", "11.188,66"},
		{"03/12/2026", "PAGAMENTO DE BOLETO", "987654", "-2.500,00 D", "8.688,66"},
	}
	words := palavrasDeTabela(linhas, []int{130, 400, 1300, 0, 0}, []int{0, 0, 0, 1950, 2300})
	pagina := assemblePage(2, words, 2481, 3508, 300)

	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	d.texto("Folha de rosto com camada de texto suficiente")
	d.paginaImagem("digitalizada", imagemDigitalizada(t))

	motor := &motorPosicional{reconhecidas: []RecognizedPage{pagina}}
	motor.disponivel = true
	file := ler(t, NewPDF(motor, Options{}), d.bytes())
	if len(motor.pedidas) != 1 || motor.pedidas[0] != 2 {
		t.Errorf("só a página digitalizada deveria ser pedida ao motor: %v", motor.pedidas)
	}
	if motor.chamadas != 0 {
		t.Error("havendo posição de palavras, RecognizePDF não deveria ser chamado")
	}
	if file.OCR == nil || math.Abs(file.OCR.Confidence-0.9) > 1e-9 {
		t.Fatalf("OCR: %+v", file.OCR)
	}
	if len(file.Tables) != 1 {
		t.Fatalf("tabelas: %d (avisos: %q)", len(file.Tables), file.Warnings)
	}
	tabela := file.Tables[0]
	if tabela.Page != 2 || tabela.HeaderRow != 0 {
		t.Errorf("página %d, cabeçalho %d", tabela.Page, tabela.HeaderRow)
	}
	igual(t, tabela.Rows, linhas)
	for i, n := range tabela.SourceRows {
		if n != i+1 || file.Pages[1].Lines[n-1] != strings.Join(strings.Fields(strings.Join(linhas[i], " ")), " ") {
			t.Errorf("SourceRows[%d] = %d, linha %q", i, n, file.Pages[1].Lines[n-1])
		}
	}
}

func TestFalhasDoMotor(t *testing.T) {
	data := pdfSoImagem(t, 2)
	t.Run("erro do motor", func(t *testing.T) {
		falha := errors.New("falha simulada do motor")
		_, err := NewPDF(&motorFalso{disponivel: true, erro: falha}, Options{}).Parse(context.Background(), parsed.Input{Data: data})
		if !errors.Is(err, falha) {
			t.Fatalf("obtido %v", err)
		}
	})
	t.Run("página não devolvida", func(t *testing.T) {
		motor := &motorFalso{disponivel: true, paginas: []parsed.OCRPage{{Number: 1, Text: "só a primeira", Confidence: 0.9}}}
		file, err := NewPDF(motor, Options{}).Parse(context.Background(), parsed.Input{Data: data})
		if err == nil || !strings.Contains(err.Error(), "página 2") || file != nil {
			t.Fatalf("página faltante tem de ser erro, nunca conteúdo parcial: %v", err)
		}
	})
	t.Run("nada reconhecido", func(t *testing.T) {
		motor := &motorFalso{disponivel: true, paginas: []parsed.OCRPage{{Number: 1}, {Number: 2, Text: "  \n "}}}
		_, err := NewPDF(motor, Options{}).Parse(context.Background(), parsed.Input{Data: data})
		if !errors.Is(err, parsed.ErrEmpty) {
			t.Fatalf("esperado ErrEmpty, obtido %v", err)
		}
	})
	t.Run("confiança fora da faixa", func(t *testing.T) {
		motor := &motorFalso{disponivel: true, paginas: []parsed.OCRPage{
			{Number: 1, Text: "aaaa", Confidence: math.NaN()}, {Number: 2, Text: "bbbb", Confidence: 7},
		}}
		file := ler(t, NewPDF(motor, Options{}), data)
		if file.OCR.PageConfidence[0] != 0 || file.OCR.PageConfidence[1] != 1 || file.OCR.Confidence != 0.5 {
			t.Errorf("OCR: %+v", file.OCR)
		}
	})
	t.Run("cancelamento durante o OCR", func(t *testing.T) {
		motor := &motorFalso{disponivel: true, bloqueia: make(chan struct{})}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(100 * time.Millisecond)
			cancel()
		}()
		inicio := time.Now()
		_, err := NewPDF(motor, Options{}).Parse(ctx, parsed.Input{Data: data})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("esperado context.Canceled, obtido %v", err)
		}
		if time.Since(inicio) > 5*time.Second {
			t.Error("o cancelamento não interrompeu a leitura")
		}
	})
}

// Digitalizador que grava texto invisível sobre a imagem: o texto é OCR de terceiros.
func pdfComCamadaEmbutida(t *testing.T) ([]byte, [][]string) {
	linhas := [][]string{
		cabecalhoExtrato,
		{"01/12/2026", "PIX RECEBIDO", "000123", "1.234,56", "11.234,56"},
		{"02/12/2026", "TARIFA", "000124", "-45,90", "11.188,66"},
	}
	d := novoPDF(t, "Helvetica", 9)
	d.paginaImagem("digitalizada", imagemDigitalizada(t))
	d.f.SetTextRenderingMode(3)
	d.f.SetXY(10, 10)
	for _, l := range linhas {
		d.linha(colunasExtrato, l)
	}
	return d.bytes(), linhas
}

func TestCamadaDeOCREmbutidaSemMotor(t *testing.T) {
	data, linhas := pdfComCamadaEmbutida(t)
	file := ler(t, NewPDF(nil, Options{}), data)
	if file.OCR == nil || file.OCR.Engine != EmbeddedLayerEngine || file.OCR.Confidence != 0 {
		t.Fatalf("texto de OCR de terceiros tem de sair marcado como OCR, com confiança zero: %+v", file.OCR)
	}
	if file.Meta["pdf.embedded_ocr_pages"] != "1" {
		t.Errorf("meta: %v", file.Meta)
	}
	if !strings.Contains(strings.Join(file.Warnings, "\n"), "camada de OCR gravada por terceiros") {
		t.Errorf("avisos: %q", file.Warnings)
	}
	if len(file.Tables) != 1 {
		t.Fatalf("tabelas: %d", len(file.Tables))
	}
	igual(t, file.Tables[0].Rows, linhas)
}

func TestCamadaDeOCREmbutidaComMotorERefeita(t *testing.T) {
	data, _ := pdfComCamadaEmbutida(t)
	motor := &motorFalso{disponivel: true, paginas: []parsed.OCRPage{{Number: 1, Text: "RECONHECIDO DE NOVO", Confidence: 0.77}}}
	file := ler(t, NewPDF(motor, Options{}), data)
	if file.OCR == nil || file.OCR.Engine != "motor-falso" || file.OCR.Confidence != 0.77 {
		t.Fatalf("OCR: %+v", file.OCR)
	}
	if file.Pages[0].Text != "RECONHECIDO DE NOVO" {
		t.Errorf("página: %q", file.Pages[0].Text)
	}
}

// Página com texto de verdade e um logotipo pequeno não é digitalizada.
func TestPaginaComTextoEImagemPequenaNaoEDigitalizada(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	opt := fpdfImagem
	d.f.RegisterImageOptionsReader("logo", opt, bytesReader(imagemDigitalizada(t)))
	d.f.ImageOptions("logo", 170, 5, 25, 0, false, opt, 0, "")
	d.linha(colunasExtrato, cabecalhoExtrato)
	d.linha(colunasExtrato, []string{"01/12/2026", "PIX RECEBIDO", "1", "10,00", "10,00"})
	d.linha(colunasExtrato, []string{"02/12/2026", "TARIFA", "2", "-1,00", "9,00"})
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if file.OCR != nil || len(file.Tables) != 1 || len(file.Warnings) != 0 {
		t.Errorf("OCR=%+v tabelas=%d avisos=%q", file.OCR, len(file.Tables), file.Warnings)
	}
}

// Última folha só com logotipo e poucas palavras não pode exigir OCR do documento inteiro.
func TestPaginaQuaseVaziaComLogotipo(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	d.linha(colunasExtrato, cabecalhoExtrato)
	d.linha(colunasExtrato, []string{"01/12/2026", "PIX RECEBIDO", "1", "10,00", "10,00"})
	d.linha(colunasExtrato, []string{"02/12/2026", "TARIFA", "2", "-1,00", "9,00"})
	d.pagina()
	d.f.RegisterImageOptionsReader("logo", fpdfImagem, bytesReader(imagemDigitalizada(t)))
	d.f.ImageOptions("logo", 170, 5, 25, 0, false, fpdfImagem, 0, "")
	d.texto("Fim")
	d.pagina()
	d.f.ImageOptions("logo", 170, 5, 25, 0, false, fpdfImagem, 0, "")
	file := ler(t, NewPDF(nil, Options{}), d.bytes())
	if file.OCR != nil || len(file.Pages) != 3 || file.Pages[1].Text != "Fim" || len(file.Pages[2].Lines) != 0 {
		t.Fatalf("OCR=%+v páginas=%+v", file.OCR, file.Pages)
	}
	avisos := strings.Join(file.Warnings, "\n")
	if !strings.Contains(avisos, "Página 2: quase não há texto") || !strings.Contains(avisos, "Página 3: quase não há texto") {
		t.Errorf("avisos: %q", file.Warnings)
	}
}

// Imagem pequena numa página sem texto algum, quando é tudo o que o documento tem, é conteúdo
// que não foi lido: o documento não pode passar por vazio nem por lido.
func TestDocumentoSoComImagemPequena(t *testing.T) {
	d := novoPDF(t, "Helvetica", 9)
	d.pagina()
	d.f.RegisterImageOptionsReader("recibo", fpdfImagem, bytesReader(imagemDigitalizada(t)))
	d.f.ImageOptions("recibo", 20, 20, 30, 0, false, fpdfImagem, 0, "")
	_, err := NewPDF(nil, Options{}).Parse(context.Background(), parsed.Input{Data: d.bytes()})
	if !errors.Is(err, parsed.ErrOCRUnavailable) {
		t.Fatalf("esperado ErrOCRUnavailable, obtido %v", err)
	}
}
