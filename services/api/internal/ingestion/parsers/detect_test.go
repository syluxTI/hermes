package parsers

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

func sampleXLSX(t testing.TB) []byte {
	t.Helper()
	f := excelize.NewFile()
	set(t, f, "Sheet1", "A1", "Data")
	set(t, f, "Sheet1", "B1", "Valor")
	set(t, f, "Sheet1", "A2", "01/12/2026")
	set(t, f, "Sheet1", "B2", 10.5)
	return xlsxBytes(t, f)
}

func TestDetect(t *testing.T) {
	xlsx := sampleXLSX(t)
	xls := load(t, "xls/extrato.xls")
	docx := rawXLSX(t, map[string]string{"[Content_Types].xml": rawContentTypes, "word/document.xml": "<w:document/>"})
	plainZip := rawXLSX(t, map[string]string{"leia-me.txt": "olá", "dados/planilha.csv": "a;b\n1;2\n"})
	wordDoc := wrapOLE2(t, "WordDocument", make([]byte, 6000))
	binary := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 0x0D, 'I', 'H', 'D', 'R', 0, 1, 2, 3, 0xFF, 0xFE, 0x80, 0x00, 0x01, 0x02, 0x03, 0x04}
	pdf := []byte("%PDF-1.7\n%\xE2\xE3\xCF\xD3\n1 0 obj\n<< /Type /Catalog >>\nendobj\n")
	// Começo de um pacote OOXML em que só a entrada [Content_Types].xml está visível: o
	// conteúdo não diz se é planilha, documento ou apresentação.
	ooxmlHead := rawXLSX(t, map[string]string{"[Content_Types].xml": rawContentTypes})[:60]

	cases := []struct {
		label, name string
		data        []byte
		want        parsed.Format
	}{
		// cada formato com a extensão certa
		{"ofx sgml", "extrato.ofx", load(t, "ofx/sgml_1252.ofx"), parsed.FormatOFX},
		{"ofx em uma linha", "extrato.ofx", load(t, "ofx/sgml_single_line.ofx"), parsed.FormatOFX},
		{"ofx xml", "extrato.ofx", load(t, "ofx/xml_211.ofx"), parsed.FormatOFX},
		{"ofx com BOM e espaços", "extrato.ofx", load(t, "ofx/bom_spaces.ofx"), parsed.FormatOFX},
		{"ofx sem cabeçalho", "extrato.ofx", load(t, "ofx/no_header.ofx"), parsed.FormatOFX},
		{"ofx minúsculo", "x.ofx", []byte("ofxheader:100\ndata:ofxsgml\n<ofx></ofx>"), parsed.FormatOFX},
		{"csv ponto e vírgula", "a.csv", load(t, "csv/semicolon_decimal_comma.csv"), parsed.FormatCSV},
		{"csv vírgula", "a.csv", load(t, "csv/comma_quoted.csv"), parsed.FormatCSV},
		{"tsv", "a.tsv", load(t, "csv/tab.tsv"), parsed.FormatCSV},
		{"pipe", "a.txt", load(t, "csv/pipe.txt"), parsed.FormatCSV},
		{"csv utf-16 com BOM", "a.csv", load(t, "csv/utf16le.csv"), parsed.FormatCSV},
		{"csv utf-16 sem BOM", "a.csv", load(t, "csv/utf16be_nobom.csv"), parsed.FormatCSV},
		{"csv windows-1252", "a.csv", load(t, "csv/win1252.csv"), parsed.FormatCSV},
		{"csv com preâmbulo", "a.csv", load(t, "csv/preamble_footer.csv"), parsed.FormatCSV},
		{"xlsx", "a.xlsx", xlsx, parsed.FormatXLSX},
		{"xls", "a.xls", xls, parsed.FormatXLS},
		{"pdf", "a.pdf", pdf, parsed.FormatPDF},
		{"pdf com BOM", "a.pdf", append([]byte{0xEF, 0xBB, 0xBF}, pdf...), parsed.FormatPDF},
		{"pdf com lixo binário antes", "a.pdf", append([]byte{0x00, 0x01, 0x02, 0xFF, 0x00, 0x00, 0x10, 0x11}, pdf...), parsed.FormatPDF},

		// o conteúdo manda sobre a extensão
		{"sem extensão: ofx", "extrato", load(t, "ofx/sgml_1252.ofx"), parsed.FormatOFX},
		{"sem extensão: csv", "extrato", load(t, "csv/semicolon_decimal_comma.csv"), parsed.FormatCSV},
		{"sem extensão: xlsx", "planilha", xlsx, parsed.FormatXLSX},
		{"sem extensão: xls", "planilha", xls, parsed.FormatXLS},
		{".xls que é CSV", "extrato.xls", load(t, "mismatch/csv_content.xls"), parsed.FormatCSV},
		{".xls que é HTML com tabela", "extrato.xls", load(t, "mismatch/html_table.xls"), parsed.FormatCSV},
		{".xls que é HTML sem tabela", "extrato.xls", load(t, "mismatch/html_no_table.xls"), parsed.FormatUnknown},
		{".xls que é planilha XML 2003", "extrato.xls", load(t, "mismatch/spreadsheetml.xls"), parsed.FormatUnknown},
		{".csv que é XLSX", "extrato.csv", xlsx, parsed.FormatXLSX},
		{".csv que é XLS", "extrato.csv", xls, parsed.FormatXLS},
		{".xlsx que é XLS", "extrato.xlsx", xls, parsed.FormatXLS},
		{".xls que é XLSX", "extrato.xls", xlsx, parsed.FormatXLSX},
		{".pdf que é OFX", "extrato.pdf", load(t, "ofx/xml_211.ofx"), parsed.FormatOFX},
		{".ofx que é CSV", "extrato.ofx", load(t, "csv/pipe.txt"), parsed.FormatCSV},
		{".csv que é PDF", "extrato.csv", pdf, parsed.FormatPDF},

		// o que não é planilha nem extrato
		{"docx", "contrato.docx", docx, parsed.FormatUnknown},
		{"docx renomeado para xlsx", "contrato.xlsx", docx, parsed.FormatUnknown},
		{"zip qualquer", "arquivos.zip", plainZip, parsed.FormatUnknown},
		{"zip qualquer renomeado para xlsx", "arquivos.xlsx", plainZip, parsed.FormatUnknown},
		{"doc do Word", "carta.doc", wordDoc, parsed.FormatUnknown},
		{"doc do Word renomeado para xls", "carta.xls", wordDoc, parsed.FormatUnknown},
		{"binário", "foto.png", binary, parsed.FormatUnknown},
		{"binário com extensão csv", "foto.csv", binary, parsed.FormatUnknown},
		{"xml que não é OFX", "nota.xml", []byte(`<?xml version="1.0"?><nfeProc><NFe><infNFe Id="NFe1"/></NFe></nfeProc>`), parsed.FormatUnknown},
		{"vazio", "a.csv", nil, parsed.FormatUnknown},
		{"só espaços", "a.csv", []byte(" \r\n \t"), parsed.FormatUnknown},

		// texto sem colunas: a extensão desempata
		{"texto corrido .txt", "notas.txt", load(t, "csv/no_delimiter.txt"), parsed.FormatCSV},
		{"texto corrido sem extensão", "notas", load(t, "csv/no_delimiter.txt"), parsed.FormatUnknown},
		{"texto corrido .ofx", "notas.ofx", load(t, "csv/no_delimiter.txt"), parsed.FormatUnknown},

		// só o começo do arquivo: a extensão desempata o que o conteúdo não decide
		{"começo de xls, extensão xls", "a.xls", xls[:512], parsed.FormatXLS},
		{"começo de xls, sem extensão", "a", xls[:512], parsed.FormatUnknown},
		{"começo de xlsx, extensão xlsx", "a.xlsx", xlsx[:64], parsed.FormatXLSX},
		{"começo de pacote OOXML, extensão xlsx", "a.xlsx", ooxmlHead, parsed.FormatXLSX},
		{"começo de pacote OOXML, extensão zip", "a.zip", ooxmlHead, parsed.FormatUnknown},
		{"começo de docx, extensão xlsx", "a.xlsx", docx[:len(docx)-30], parsed.FormatUnknown},
		{"começo de ofx", "a.ofx", load(t, "ofx/sgml_1252.ofx")[:200], parsed.FormatOFX},
		{"começo de csv", "a.csv", load(t, "csv/preamble_footer.csv")[:150], parsed.FormatCSV},
	}
	for _, tc := range cases {
		if got := Detect(tc.name, tc.data); got != tc.want {
			t.Errorf("%s (%s): veio %q, esperado %q", tc.label, tc.name, got, tc.want)
		}
	}
}

func TestDetectXLSXLocalHeaders(t *testing.T) {
	// ZIP cortado antes do diretório central: os nomes dos cabeçalhos locais decidem.
	withXL := rawXLSX(t, map[string]string{"xl/workbook.xml": strings.Repeat("<a/>", 50)})
	if got := Detect("sem_extensao", withXL[:len(withXL)-40]); got != parsed.FormatXLSX {
		t.Errorf("nome xl/ visível: veio %q", got)
	}
}

type fakeParser struct {
	called bool
	panics bool
}

func (p *fakeParser) Parse(context.Context, parsed.Input) (*parsed.File, error) {
	p.called = true
	if p.panics {
		var m map[string]int
		m["x"] = 1 // panic de propósito
	}
	return &parsed.File{Format: parsed.FormatPDF}, nil
}

func TestDispatcher(t *testing.T) {
	ctx := context.Background()
	pdf := []byte("%PDF-1.7\nconteúdo")

	t.Run("despacha cada formato", func(t *testing.T) {
		d := New(nil)
		for name, want := range map[string]parsed.Format{
			"ofx/sgml_1252.ofx":               parsed.FormatOFX,
			"csv/semicolon_decimal_comma.csv": parsed.FormatCSV,
			"xls/extrato.xls":                 parsed.FormatXLS,
		} {
			file, err := d.Parse(ctx, parsed.Input{Name: name, Data: load(t, name)})
			if err != nil || file.Format != want {
				t.Errorf("%s: formato %v, erro %v", name, file, err)
			}
		}
		file, err := d.Parse(ctx, parsed.Input{Name: "a.xlsx", Data: sampleXLSX(t)})
		if err != nil || file.Format != parsed.FormatXLSX {
			t.Errorf("xlsx: %v, %v", file, err)
		}
	})
	t.Run("pdf sem leitor injetado", func(t *testing.T) {
		_, err := New(nil).Parse(ctx, parsed.Input{Name: "a.pdf", Data: pdf})
		if !errors.Is(err, parsed.ErrUnsupportedFormat) {
			t.Errorf("erro: %v", err)
		}
		var zero *Dispatcher
		if _, err := zero.Parse(ctx, parsed.Input{Name: "a.pdf", Data: pdf}); !errors.Is(err, parsed.ErrUnsupportedFormat) {
			t.Errorf("despachante nulo: %v", err)
		}
	})
	t.Run("pdf com leitor injetado", func(t *testing.T) {
		fake := &fakeParser{}
		file, err := New(fake).Parse(ctx, parsed.Input{Name: "qualquer.csv", Data: pdf})
		if err != nil || !fake.called || file.Format != parsed.FormatPDF {
			t.Errorf("file %v, erro %v, chamado %v", file, err, fake.called)
		}
		// extensão .csv com conteúdo PDF: o aviso de divergência é anexado ao resultado
		wantMeta(t, file, "declared_extension", ".csv")
		wantWarning(t, file, "não corresponde ao conteúdo, que foi lido como PDF")
	})
	t.Run("panic do leitor injetado vira ErrCorrupted", func(t *testing.T) {
		_, err := New(&fakeParser{panics: true}).Parse(ctx, parsed.Input{Name: "a.pdf", Data: pdf})
		if !errors.Is(err, parsed.ErrCorrupted) {
			t.Errorf("erro: %v", err)
		}
	})
	t.Run("vazio", func(t *testing.T) {
		for _, data := range [][]byte{nil, {}, []byte("  \r\n"), {0xEF, 0xBB, 0xBF}} {
			if _, err := New(nil).Parse(ctx, parsed.Input{Name: "a.csv", Data: data}); !errors.Is(err, parsed.ErrEmpty) {
				t.Errorf("%q: erro %v", data, err)
			}
		}
	})
	t.Run("formato desconhecido explica o motivo", func(t *testing.T) {
		cases := map[string]struct {
			name string
			data []byte
		}{
			"documento do Word":   {"carta.xls", wrapOLE2(t, "WordDocument", make([]byte, 6000))},
			"não é uma planilha":  {"a.xlsx", rawXLSX(t, map[string]string{"word/document.xml": "<a/>"})},
			"SpreadsheetML":       {"a.xls", load(t, "mismatch/spreadsheetml.xls")},
			"HTML sem tabela":     {"a.xls", load(t, "mismatch/html_no_table.xls")},
			"binário não reconhe": {"a.bin", bytes.Repeat([]byte{0x00, 0x01, 0xFE, 0x10}, 64)},
			"sem delimitador":     {"notas", load(t, "csv/no_delimiter.txt")},
		}
		for fragment, tc := range cases {
			_, err := New(nil).Parse(ctx, parsed.Input{Name: tc.name, Data: tc.data})
			if !errors.Is(err, parsed.ErrUnsupportedFormat) || !strings.Contains(err.Error(), fragment) {
				t.Errorf("%s: erro %v (esperava menção a %q)", tc.name, err, fragment)
			}
		}
	})
	t.Run("extensão divergente gera aviso", func(t *testing.T) {
		file, err := New(nil).Parse(ctx, parsed.Input{Name: `C:\tmp\Extrato Dez.XLS`, Data: load(t, "mismatch/html_table.xls")})
		if err != nil {
			t.Fatal(err)
		}
		wantMeta(t, file, "declared_extension", ".xls")
		wantWarning(t, file, "A extensão do arquivo (.xls) não corresponde ao conteúdo, que foi lido como CSV")

		file, err = New(nil).Parse(ctx, parsed.Input{Name: "ok.csv", Data: load(t, "csv/pipe.txt")})
		if err != nil {
			t.Fatal(err)
		}
		if _, has := file.Meta["declared_extension"]; has || len(file.Warnings) != 0 {
			t.Errorf("sem divergência não deveria haver aviso: %v %q", file.Meta, file.Warnings)
		}
	})
}
