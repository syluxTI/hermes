package pdfocr

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

const tsvReal = "testdata/tesseract-5.3.0-extrato.tsv"

func TestParseTSVReal(t *testing.T) {
	data, err := os.ReadFile(tsvReal)
	if err != nil {
		t.Fatal(err)
	}
	words, largura, altura, err := parseTSV(data)
	if err != nil {
		t.Fatalf("parseTSV: %v", err)
	}
	if largura != 2481 || altura != 3508 {
		t.Errorf("dimensões da página: %dx%d", largura, altura)
	}
	if len(words) != 51 {
		t.Fatalf("palavras: %d, esperado 51", len(words))
	}
	primeira := words[0]
	if primeira.Text != "Banco" || primeira.Left != 133 || primeira.Top != 127 || primeira.Width != 111 || primeira.Height != 31 ||
		primeira.Block != 1 || primeira.Paragraph != 1 || primeira.Line != 1 || !primeira.Scored ||
		math.Abs(primeira.Confidence-0.96324516) > 1e-9 {
		t.Errorf("primeira palavra: %+v", primeira)
	}

	pagina := assemblePage(2, words, largura, altura, 300)
	esperado := []string{
		"Banco de Teste S.A.",
		"Extrato de conta corrente",
		"Data Histórico Documento Valor Saldo",
		"01/12/2026 PIX RECEBIDO JOÃO DA SILVA 000123 1.234,56 11.234,56",
		"02/12/2026 TARIFA MANUTENÇÃO DE CONTA 000124 -45,90 11.188,66",
		"03/12/2026 PAGAMENTO DE BOLETO 987654 -2.500,00 8.688,66",
		"04/12/2026 TED ENVIADA PADARIA 000125 -688,66 8.000,00",
		"05/12/2026 CRÉDITO DE CARTÕES 000126 12.345,67 20.345,67",
	}
	if len(pagina.Lines) != len(esperado) {
		t.Fatalf("linhas: %q", pagina.Lines)
	}
	for i := range esperado {
		if pagina.Lines[i] != esperado[i] {
			t.Errorf("linha %d: obtido %q, esperado %q", i, pagina.Lines[i], esperado[i])
		}
	}
	if pagina.Text != strings.Join(esperado, "\n") || pagina.Number != 2 || pagina.DPI != 300 {
		t.Errorf("página montada: %+v", pagina.OCRPage)
	}
	// Média das 51 confianças de palavra do arquivo, calculada à parte: 0,899604.
	if math.Abs(pagina.Confidence-0.899604) > 5e-7 {
		t.Errorf("confiança: %.6f, esperado 0.899604", pagina.Confidence)
	}

	// As posições reais das palavras têm de bastar para reconstruir a tabela.
	regioes, rejeitadas := detectTables(linesFromWords(words), 300.0/72)
	if len(regioes) != 1 || rejeitadas != 0 {
		t.Fatalf("regiões: %d, rejeitadas: %d", len(regioes), rejeitadas)
	}
	igual(t, regioes[0].rows, linhasDigitalizadas)
	if regioes[0].header != 0 {
		t.Errorf("cabeçalho: %d", regioes[0].header)
	}
}

func TestParseTSVCasosDeBorda(t *testing.T) {
	cabecalho := "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n"
	t.Run("página sem texto", func(t *testing.T) {
		words, w, h, err := parseTSV([]byte(cabecalho + "1\t1\t0\t0\t0\t0\t0\t0\t100\t200\t-1\t\n"))
		if err != nil || len(words) != 0 || w != 100 || h != 200 {
			t.Fatalf("words=%v w=%d h=%d err=%v", words, w, h, err)
		}
		p := assemblePage(1, words, w, h, 300)
		if p.Confidence != 0 || p.Text != "" || p.Lines == nil || len(p.Lines) != 0 {
			t.Errorf("página vazia: %+v", p.OCRPage)
		}
	})
	t.Run("saída vazia", func(t *testing.T) {
		if words, _, _, err := parseTSV(nil); err != nil || len(words) != 0 {
			t.Fatalf("words=%v err=%v", words, err)
		}
	})
	t.Run("conf -1 fica fora da média, texto com tabulação e CRLF", func(t *testing.T) {
		data := cabecalho +
			"5\t1\t1\t1\t1\t1\t10\t10\t50\t20\t90\tA\r\n" +
			"5\t1\t1\t1\t1\t2\t70\t10\t50\t20\t-1\tB\tC\r\n" +
			"5\t1\t1\t1\t1\t3\t130\t10\t50\t20\t50.5\t \r\n" +
			"5\t1\t1\t1\t2\t1\t10\t40\t50\t20\t70\tD\r\n"
		words, _, _, err := parseTSV([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		if len(words) != 3 || words[1].Text != "B\tC" || words[1].Scored {
			t.Fatalf("palavras: %+v", words)
		}
		p := assemblePage(1, words, 0, 0, 300)
		if math.Abs(p.Confidence-0.80) > 1e-9 {
			t.Errorf("confiança %.4f, esperado 0.80 (média de 90 e 70)", p.Confidence)
		}
		if len(p.Lines) != 2 || p.Lines[0] != "A B\tC" || p.Lines[1] != "D" {
			t.Errorf("linhas: %q", p.Lines)
		}
	})
	t.Run("lixo", func(t *testing.T) {
		for _, data := range []string{"isto não é TSV\n", cabecalho + "5\t1\tx\t1\t1\t1\t10\t10\t50\t20\t90\tA\n", "\x00\x01\x02\tfoo"} {
			if _, _, _, err := parseTSV([]byte(data)); err == nil {
				t.Errorf("entrada %q aceita", data)
			}
		}
	})
}

// motorDeTeste devolve um Tesseract cujos dois executáveis são o próprio binário de teste.
func motorDeTeste(t *testing.T, modo string, opts TesseractOptions) (*Tesseract, string) {
	t.Helper()
	tsv, err := filepath.Abs(tsvReal)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PDFOCR_BINARIO_FALSO", modo)
	t.Setenv("PDFOCR_TSV", tsv)
	opts.TesseractPath, opts.PdftoppmPath = os.Args[0], os.Args[0]
	opts.TempDir = t.TempDir()
	return NewTesseract(opts), opts.TempDir
}

func semResiduo(t *testing.T, dir string) {
	t.Helper()
	// O processo morto pode levar um instante para soltar o diretório no Windows.
	var entradas []os.DirEntry
	for i := 0; i < 50; i++ {
		entradas, _ = os.ReadDir(dir)
		if len(entradas) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("o diretório de trabalho do OCR não foi removido: %d entrada(s)", len(entradas))
}

func TestTesseractExecucao(t *testing.T) {
	motor, dir := motorDeTeste(t, "ok", TesseractOptions{})
	if motor.Name() != "tesseract" {
		t.Errorf("nome antes da verificação: %q", motor.Name())
	}
	if ok, motivo := motor.Status(); !ok {
		t.Fatalf("indisponível: %s", motivo)
	}
	if !motor.Available() || motor.Name() != "tesseract 5.3.0" || motor.Language() != "por" {
		t.Errorf("motor: %q %q", motor.Name(), motor.Language())
	}
	var _ parsed.OCREngine = motor
	var _ WordRecognizer = motor

	data := extratoSimples(t, 3)
	paginas, err := motor.RecognizePDF(context.Background(), data)
	if err != nil {
		t.Fatalf("RecognizePDF: %v", err)
	}
	if len(paginas) != 3 {
		t.Fatalf("páginas: %d", len(paginas))
	}
	for i, p := range paginas {
		if p.Number != i+1 || len(p.Lines) != 8 || p.Lines[0] != "Banco de Teste S.A." || math.Abs(p.Confidence-0.899604) > 5e-7 {
			t.Errorf("página %d: %+v", i+1, p)
		}
	}
	semResiduo(t, dir)

	so, err := motor.RecognizePages(context.Background(), data, []int{3, 2})
	if err != nil {
		t.Fatalf("RecognizePages: %v", err)
	}
	if len(so) != 2 || so[0].Number != 2 || so[1].Number != 3 || len(so[0].Words) != 51 || so[0].Width != 2481 || so[0].DPI != 300 {
		t.Fatalf("RecognizePages: %d páginas", len(so))
	}
	semResiduo(t, dir)
}

func TestTesseractIndisponivel(t *testing.T) {
	t.Run("idioma ausente", func(t *testing.T) {
		motor, _ := motorDeTeste(t, "semidioma", TesseractOptions{})
		ok, motivo := motor.Status()
		if ok || !strings.Contains(motivo, `"por"`) {
			t.Fatalf("ok=%v motivo=%q", ok, motivo)
		}
		if _, err := motor.RecognizePDF(context.Background(), extratoSimples(t, 1)); !errors.Is(err, parsed.ErrOCRUnavailable) {
			t.Errorf("esperado ErrOCRUnavailable, obtido %v", err)
		}
	})
	t.Run("idioma combinado", func(t *testing.T) {
		motor, _ := motorDeTeste(t, "ok", TesseractOptions{Language: "por+eng"})
		if !motor.Available() {
			t.Error("por+eng deveria estar disponível")
		}
		outro, _ := motorDeTeste(t, "ok", TesseractOptions{Language: "por+spa"})
		if outro.Available() {
			t.Error("por+spa não deveria estar disponível")
		}
	})
	t.Run("binário ausente", func(t *testing.T) {
		motor := NewTesseract(TesseractOptions{TesseractPath: "hermes-tesseract-inexistente", PdftoppmPath: os.Args[0]})
		if ok, motivo := motor.Status(); ok || !strings.Contains(motivo, "Tesseract") {
			t.Errorf("ok=%v motivo=%q", ok, motivo)
		}
		outro := NewTesseract(TesseractOptions{TesseractPath: os.Args[0], PdftoppmPath: "hermes-pdftoppm-inexistente"})
		if ok, motivo := outro.Status(); ok || !strings.Contains(motivo, "pdftoppm") {
			t.Errorf("ok=%v motivo=%q", ok, motivo)
		}
	})
	t.Run("pdftoppm -v com código de saída diferente de zero", func(t *testing.T) {
		motor, _ := motorDeTeste(t, "versao99", TesseractOptions{})
		if !motor.Available() {
			t.Error("o código de saída de pdftoppm -v não deveria importar")
		}
	})
}

func TestTesseractFalhasDosProgramas(t *testing.T) {
	data := extratoSimples(t, 2)
	for modo, trecho := range map[string]string{
		"renderfalha": "renderização da página",
		"semimagem":   "não produziu imagem",
		"ocrfalha":    "reconhecimento da página",
		"tsvinvalido": "formato inesperado",
	} {
		t.Run(modo, func(t *testing.T) {
			motor, dir := motorDeTeste(t, modo, TesseractOptions{})
			_, err := motor.RecognizePDF(context.Background(), data)
			if err == nil || !strings.Contains(err.Error(), trecho) {
				t.Fatalf("erro: %v", err)
			}
			// A mensagem resume a saída de erro do programa sem expor caminho do sistema de arquivos.
			for _, proibido := range []string{dir, filepath.ToSlash(dir), "hermes-ocr-", "tessdata/"} {
				if strings.Contains(err.Error(), proibido) {
					t.Errorf("a mensagem vaza caminho (%q): %v", proibido, err)
				}
			}
			if modo == "ocrfalha" && !strings.Contains(err.Error(), "Error opening data file <caminho>") {
				t.Errorf("a mensagem deveria resumir a saída de erro: %v", err)
			}
			semResiduo(t, dir)
		})
	}
}

func TestTesseractTempoLimiteECancelamento(t *testing.T) {
	data := extratoSimples(t, 2)
	t.Run("tempo limite por página", func(t *testing.T) {
		motor, dir := motorDeTeste(t, "lento", TesseractOptions{PageTimeout: 400 * time.Millisecond})
		inicio := time.Now()
		_, err := motor.RecognizePDF(context.Background(), data)
		if err == nil || !strings.Contains(err.Error(), "tempo limite") {
			t.Fatalf("erro: %v", err)
		}
		if d := time.Since(inicio); d > 20*time.Second {
			t.Errorf("demorou %s para desistir", d)
		}
		semResiduo(t, dir)
	})
	t.Run("cancelamento", func(t *testing.T) {
		motor, dir := motorDeTeste(t, "lento", TesseractOptions{})
		if !motor.Available() {
			t.Fatal("indisponível")
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(300 * time.Millisecond)
			cancel()
		}()
		inicio := time.Now()
		_, err := motor.RecognizePDF(ctx, data)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("esperado context.Canceled, obtido %v", err)
		}
		if d := time.Since(inicio); d > 20*time.Second {
			t.Errorf("demorou %s para interromper", d)
		}
		semResiduo(t, dir)
	})
}

func TestTesseractEntradasInvalidasETetos(t *testing.T) {
	motor, dir := motorDeTeste(t, "ok", TesseractOptions{MaxPages: 2})
	ctx := context.Background()
	if _, err := motor.RecognizePDF(ctx, nil); !errors.Is(err, parsed.ErrEmpty) {
		t.Errorf("vazio: %v", err)
	}
	if _, err := motor.RecognizePDF(ctx, []byte("isto não é um PDF, nem de longe")); !errors.Is(err, parsed.ErrCorrupted) {
		t.Errorf("lixo: %v", err)
	}
	if _, err := motor.RecognizePDF(ctx, extratoSimples(t, 3)); !errors.Is(err, ErrOCRLimit) {
		t.Errorf("teto de páginas: %v", err)
	}
	if _, err := motor.RecognizePages(ctx, extratoSimples(t, 3), []int{0}); err == nil {
		t.Error("página 0 aceita")
	}
	if _, err := motor.RecognizePDF(ctx, extratoSimples(t, 2)); err != nil {
		t.Errorf("no limite exato: %v", err)
	}
	semResiduo(t, dir)
}

func TestSummarizeStderr(t *testing.T) {
	dir := filepath.Join(os.TempDir(), "hermes-ocr-123")
	entrada := "Error in pixReadStream:\n  failed for " + dir + string(filepath.Separator) + "pagina-00001.png\n" +
		"read_params_file: Can't open /usr/share/tesseract-ocr/5/tessdata/configs/tsv e C:\\Users\\fulano\\docs\\extrato.pdf\n" +
		strings.Repeat("ruído ", 200)
	s := summarizeStderr([]byte(entrada), dir)
	for _, proibido := range []string{dir, "/usr/share", "fulano", "tessdata", "\n"} {
		if strings.Contains(s, proibido) {
			t.Errorf("resumo contém %q: %s", proibido, s)
		}
	}
	if !strings.HasPrefix(s, "Error in pixReadStream: failed for") || len([]rune(s)) > 241 {
		t.Errorf("resumo: %q", s)
	}
}
