package pdfocr

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"sync"
	"testing"

	"github.com/go-pdf/fpdf"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// coluna descreve uma coluna do extrato de teste: largura em milímetros e alinhamento.
type coluna struct {
	largura float64
	alinha  string
}

var colunasExtrato = []coluna{{22, "L"}, {78, "L"}, {25, "L"}, {30, "R"}, {30, "R"}}

var cabecalhoExtrato = []string{"Data", "Histórico", "Documento", "Valor", "Saldo"}

type docPDF struct {
	t  *testing.T
	f  *fpdf.Fpdf
	tr func(string) string
}

func novoPDF(t *testing.T, fonte string, corpo float64) *docPDF {
	t.Helper()
	f := fpdf.New("P", "mm", "A4", "")
	f.SetFont(fonte, "", corpo)
	return &docPDF{t: t, f: f, tr: f.UnicodeTranslatorFromDescriptor("")}
}

func (d *docPDF) pagina() { d.f.AddPage() }

func (d *docPDF) texto(s string) {
	d.f.CellFormat(0, 5, d.tr(s), "", 1, "L", false, 0, "")
}

func (d *docPDF) linha(cols []coluna, celulas []string) {
	for i, c := range celulas {
		ln := 0
		if i == len(celulas)-1 {
			ln = 1
		}
		d.f.CellFormat(cols[i].largura, 5, d.tr(c), "", ln, cols[i].alinha, false, 0, "")
	}
}

func (d *docPDF) bytes() []byte {
	d.t.Helper()
	var buf bytes.Buffer
	if err := d.f.Output(&buf); err != nil {
		d.t.Fatalf("gerar PDF de teste: %v", err)
	}
	return buf.Bytes()
}

// imagemDigitalizada devolve um PNG com manchas escuras, no lugar de uma página digitalizada.
func imagemDigitalizada(t *testing.T) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 210, 297))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	for y := 20; y < 260; y += 14 {
		draw.Draw(img, image.Rect(15, y, 190, y+5), image.NewUniform(color.Gray{Y: 40}), image.Point{}, draw.Src)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("gerar PNG de teste: %v", err)
	}
	return buf.Bytes()
}

// paginaImagem acrescenta uma página ocupada inteiramente por uma imagem.
func (d *docPDF) paginaImagem(nome string, png []byte) {
	d.f.AddPage()
	opt := fpdf.ImageOptions{ImageType: "PNG"}
	d.f.RegisterImageOptionsReader(nome, opt, bytes.NewReader(png))
	d.f.ImageOptions(nome, 0, 0, 210, 297, false, opt, 0, "")
}

// motorFalso é um dublê de parsed.OCREngine sem posição de palavras.
type motorFalso struct {
	disponivel bool
	paginas    []parsed.OCRPage
	erro       error
	bloqueia   chan struct{}

	mu       sync.Mutex
	chamadas int
}

func (m *motorFalso) Name() string     { return "motor-falso" }
func (m *motorFalso) Language() string { return "por" }
func (m *motorFalso) Available() bool  { return m.disponivel }

func (m *motorFalso) RecognizePDF(ctx context.Context, _ []byte) ([]parsed.OCRPage, error) {
	m.mu.Lock()
	m.chamadas++
	m.mu.Unlock()
	if m.bloqueia != nil {
		select {
		case <-m.bloqueia:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return m.paginas, m.erro
}

// motorPosicional é um dublê que também devolve palavras posicionadas.
type motorPosicional struct {
	motorFalso
	reconhecidas []RecognizedPage
	pedidas      []int
}

func (m *motorPosicional) RecognizePages(_ context.Context, _ []byte, pages []int) ([]RecognizedPage, error) {
	m.pedidas = append([]int(nil), pages...)
	return m.reconhecidas, m.erro
}

func ler(t *testing.T, p *PDF, data []byte) *parsed.File {
	t.Helper()
	file, err := p.Parse(context.Background(), parsed.Input{Name: "teste.pdf", Data: data})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return file
}

func igual(t *testing.T, obtido, esperado [][]string) {
	t.Helper()
	if len(obtido) != len(esperado) {
		t.Fatalf("linhas: obtido %d, esperado %d\nobtido: %q", len(obtido), len(esperado), obtido)
	}
	for i := range esperado {
		if len(obtido[i]) != len(esperado[i]) {
			t.Fatalf("linha %d: obtido %d células, esperado %d\nobtido: %q", i, len(obtido[i]), len(esperado[i]), obtido[i])
		}
		for j := range esperado[i] {
			if obtido[i][j] != esperado[i][j] {
				t.Errorf("célula [%d][%d]: obtido %q, esperado %q", i, j, obtido[i][j], esperado[i][j])
			}
		}
	}
}

var fpdfImagem = fpdf.ImageOptions{ImageType: "PNG"}

func bytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }
