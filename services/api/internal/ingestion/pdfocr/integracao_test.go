package pdfocr

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

var linhasDigitalizadas = [][]string{
	{"Data", "Histórico", "Documento", "Valor", "Saldo"},
	{"01/12/2026", "PIX RECEBIDO JOÃO DA SILVA", "000123", "1.234,56", "11.234,56"},
	{"02/12/2026", "TARIFA MANUTENÇÃO DE CONTA", "000124", "-45,90", "11.188,66"},
	{"03/12/2026", "PAGAMENTO DE BOLETO", "987654", "-2.500,00", "8.688,66"},
	{"04/12/2026", "TED ENVIADA PADARIA", "000125", "-688,66", "8.000,00"},
	{"05/12/2026", "CRÉDITO DE CARTÕES", "000126", "12.345,67", "20.345,67"},
}

// extratoDigitalizado produz um PDF só de imagem: desenha o extrato em PDF de texto,
// renderiza a página com pdftoppm e monta outro PDF contendo apenas o PNG resultante.
func extratoDigitalizado(t *testing.T, pdftoppm string, comPaginaDeTexto bool) []byte {
	t.Helper()
	origem := novoPDF(t, "Helvetica", 10)
	origem.pagina()
	origem.texto("Banco de Teste S.A.")
	origem.texto("Extrato de conta corrente")
	for _, l := range linhasDigitalizadas {
		origem.linha(colunasExtrato, l)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "origem.pdf"), origem.bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(pdftoppm, "-r", "200", "-gray", "-png", "-singlefile", "origem.pdf", "pagina")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("pdftoppm: %v: %s", err, out)
	}
	imagem, err := os.ReadFile(filepath.Join(dir, "pagina.png"))
	if err != nil {
		t.Fatal(err)
	}
	d := novoPDF(t, "Helvetica", 10)
	if comPaginaDeTexto {
		d.pagina()
		d.texto("Folha de rosto com camada de texto")
		d.texto("Cliente: Empresa Exemplo Ltda")
	}
	d.paginaImagem("digitalizada", imagem)
	return d.bytes()
}

// TestIntegracaoTesseractReal exercita os binários de verdade. É pulado onde eles não existem.
func TestIntegracaoTesseractReal(t *testing.T) {
	motor := NewTesseract(TesseractOptions{})
	if ok, motivo := motor.Status(); !ok {
		t.Skipf("OCR real não verificado neste ambiente: %s", motivo)
	}
	pdftoppm, err := exec.LookPath("pdftoppm")
	if err != nil {
		t.Skip("pdftoppm ausente")
	}
	t.Logf("motor: %s, idioma %s", motor.Name(), motor.Language())

	data := extratoDigitalizado(t, pdftoppm, true)
	if dir := os.Getenv("PDFOCR_DUMP_DIR"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "extrato-digitalizado.pdf"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Sem motor, o mesmo documento tem de ser recusado.
	if _, err := NewPDF(nil, Options{}).Parse(ctx, parsed.Input{Data: data}); err == nil {
		t.Fatal("documento digitalizado lido sem motor de OCR")
	}

	file, err := NewPDF(motor, Options{}).Parse(ctx, parsed.Input{Name: "extrato.pdf", Data: data})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if file.OCR == nil {
		t.Fatal("File.OCR não preenchido")
	}
	t.Logf("confiança %.4f, por página %v, avisos %q", file.OCR.Confidence, file.OCR.PageConfidence, file.Warnings)
	if !strings.HasPrefix(file.OCR.Engine, "tesseract") || file.OCR.Language != "por" {
		t.Errorf("OCR: %+v", file.OCR)
	}
	if file.OCR.Confidence < 0.7 || file.OCR.Confidence > 1 || len(file.OCR.PageConfidence) != 1 {
		t.Errorf("confiança fora do esperado para imagem limpa: %+v", file.OCR)
	}
	if file.Meta["pdf.ocr_pages"] != "2" {
		t.Errorf("pdf.ocr_pages = %q", file.Meta["pdf.ocr_pages"])
	}
	if len(file.Pages) != 2 || !strings.Contains(file.Pages[0].Text, "Folha de rosto com camada de texto") {
		t.Fatalf("páginas: %+v", file.Pages)
	}
	texto := file.Pages[1].Text
	t.Logf("texto reconhecido:\n%s", texto)
	for _, trecho := range []string{"Extrato de conta corrente", "PIX RECEBIDO", "1.234,56", "11.234,56", "-2.500,00", "TARIFA", "05/12/2026"} {
		if !strings.Contains(texto, trecho) {
			t.Errorf("texto reconhecido sem %q", trecho)
		}
	}

	if len(file.Tables) != 1 {
		t.Fatalf("tabelas reconstruídas a partir do OCR: %d", len(file.Tables))
	}
	tabela := file.Tables[0]
	t.Logf("tabela (cabeçalho na linha %d):", tabela.HeaderRow)
	for _, l := range tabela.Rows {
		t.Logf("  %q", l)
	}
	if tabela.Page != 2 || len(tabela.Rows) != len(linhasDigitalizadas) {
		t.Fatalf("tabela: página %d, %d linhas", tabela.Page, len(tabela.Rows))
	}
	// Datas e valores são o que importa financeiramente: têm de sair exatos e na coluna certa.
	for i, esperado := range linhasDigitalizadas {
		if len(tabela.Rows[i]) != 5 {
			t.Fatalf("linha %d com %d colunas: %q", i, len(tabela.Rows[i]), tabela.Rows[i])
		}
		for _, col := range []int{0, 2, 3, 4} {
			if tabela.Rows[i][col] != esperado[col] {
				t.Errorf("célula [%d][%d]: obtido %q, esperado %q", i, col, tabela.Rows[i][col], esperado[col])
			}
		}
	}

	// A interface básica devolve todas as páginas, inclusive a que tem camada de texto.
	paginas, err := motor.RecognizePDF(ctx, data)
	if err != nil {
		t.Fatalf("RecognizePDF: %v", err)
	}
	if len(paginas) != 2 || paginas[0].Number != 1 || paginas[1].Number != 2 {
		t.Fatalf("RecognizePDF: %d páginas", len(paginas))
	}
	if !strings.Contains(paginas[0].Text, "Folha de rosto") || paginas[0].Confidence <= 0 {
		t.Errorf("página 1 pelo OCR: %+v", paginas[0])
	}

	// PDF ilegível tem de falhar com erro, sem deixar resíduo.
	if _, err := motor.RecognizePDF(ctx, bytes.Repeat([]byte("lixo"), 100)); err == nil {
		t.Error("PDF inválido reconhecido sem erro")
	}
}
