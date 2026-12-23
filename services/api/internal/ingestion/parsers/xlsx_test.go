package parsers

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// xlsxBytes grava a pasta de trabalho da excelize em memória.
func xlsxBytes(t testing.TB, f *excelize.File, opts ...excelize.Options) []byte {
	t.Helper()
	var buf bytes.Buffer
	if _, err := f.WriteTo(&buf, opts...); err != nil {
		t.Fatalf("gravar XLSX: %v", err)
	}
	return buf.Bytes()
}

func set(t testing.TB, f *excelize.File, sheet, cell string, value any) {
	t.Helper()
	if err := f.SetCellValue(sheet, cell, value); err != nil {
		t.Fatalf("SetCellValue %s!%s: %v", sheet, cell, err)
	}
}

func style(t testing.TB, f *excelize.File, sheet, cell string, s *excelize.Style) {
	t.Helper()
	id, err := f.NewStyle(s)
	if err != nil {
		t.Fatalf("NewStyle: %v", err)
	}
	if err := f.SetCellStyle(sheet, cell, cell, id); err != nil {
		t.Fatalf("SetCellStyle: %v", err)
	}
}

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func strPtr(s string) *string { return &s }

func TestXLSXCellTypes(t *testing.T) {
	f := excelize.NewFile()
	const sh = "Sheet1"
	check(t, f.SetSheetName(sh, "Extrato"))
	const s = "Extrato"

	set(t, f, s, "A1", "Banco Fictício S.A. – Extrato")
	check(t, f.MergeCell(s, "A1", "E1"))
	for i, h := range []string{"Data", "Histórico", "Valor", "Saldo", "Conferido"} {
		cell, _ := excelize.CoordinatesToCellName(i+1, 3)
		set(t, f, s, cell, h)
	}

	// Linha 4: data pura por formato embutido (id 14), número com formato de milhar, booleano.
	set(t, f, s, "A4", 46357) // 01/12/2026
	style(t, f, s, "A4", &excelize.Style{NumFmt: 14})
	set(t, f, s, "B4", "  PIX RECEBIDO JOSÉ  ")
	set(t, f, s, "C4", 1234.56)
	style(t, f, s, "C4", &excelize.Style{NumFmt: 4})
	set(t, f, s, "D4", 1234.5600000000001) // ruído de ponto flutuante
	check(t, f.SetCellBool(s, "E4", true))

	// Linha 5: data com hora por formato personalizado; valor mínimo; booleano falso.
	set(t, f, s, "A5", 46358.604166666664) // 02/12/2026 14:30
	style(t, f, s, "A5", &excelize.Style{CustomNumFmt: strPtr("dd/mm/yyyy hh:mm:ss")})
	set(t, f, s, "B5", "TARIFA")
	set(t, f, s, "C5", -0.01)
	check(t, f.SetCellDefault(s, "D5", "0.30000000000000004"))
	check(t, f.SetCellBool(s, "E5", false))

	// Linha 6: time.Time (a excelize aplica formato de data), 15 dígitos significativos,
	// literal inteiro longo, percentual (sai o valor bruto, não "15%").
	set(t, f, s, "A6", time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC))
	set(t, f, s, "B6", "QUINZE DÍGITOS")
	check(t, f.SetCellDefault(s, "C6", "123456789012.345"))
	check(t, f.SetCellDefault(s, "D6", "1234567890123.45"))
	set(t, f, s, "E6", 0.15)
	style(t, f, s, "E6", &excelize.Style{NumFmt: 9})

	// Linha 7: fórmula sem valor em cache, notação científica, duração (não é data), hora.
	check(t, f.SetCellFormula(s, "A7", "=C4*2"))
	set(t, f, s, "B7", "DIVERSOS")
	check(t, f.SetCellDefault(s, "C7", "1.2E-05"))
	set(t, f, s, "D7", 1.5)
	style(t, f, s, "D7", &excelize.Style{CustomNumFmt: strPtr("[h]:mm:ss")})
	set(t, f, s, "E7", 0.385416666666667)
	style(t, f, s, "E7", &excelize.Style{CustomNumFmt: strPtr("hh:mm")})

	// Linha 9 (a 8 fica vazia): mesclagem no meio dos dados e célula distante.
	set(t, f, s, "A9", "Total")
	check(t, f.MergeCell(s, "A9", "B9"))
	set(t, f, s, "C9", 3)
	set(t, f, s, "H9", "longe")

	file := mustParse(t, XLSX{}, "tipos.xlsx", xlsxBytes(t, f))
	if file.Format != parsed.FormatXLSX {
		t.Fatalf("formato %q", file.Format)
	}
	wantMeta(t, file, "date_system", "1900")
	wantMeta(t, file, "sheet_count", "1")
	table := oneTable(t, file)
	if table.Name != "Extrato" {
		t.Errorf("nome %q", table.Name)
	}
	wantRows(t, table.Rows, [][]string{
		{"Banco Fictício S.A. – Extrato"},
		{"Data", "Histórico", "Valor", "Saldo", "Conferido"},
		{"2026-12-01", "PIX RECEBIDO JOSÉ", "1234.56", "1234.56", "true"},
		{"2026-12-02T14:30:00", "TARIFA", "-0.01", "0.3", "false"},
		{"2026-12-31", "QUINZE DÍGITOS", "123456789012.345", "1234567890123.45", "0.15"},
		{"", "DIVERSOS", "0.000012", "1.5", "09:15:00"},
		{"Total", "", "3", "", "", "", "", "longe"},
	})
	wantInts(t, "SourceRows", table.SourceRows, []int{1, 3, 4, 5, 6, 7, 9})
	if table.HeaderRow != 1 {
		t.Errorf("HeaderRow = %d", table.HeaderRow)
	}
	wantWarning(t, file, `Planilha "Extrato": 1 fórmula(s) sem valor calculado`)
	if len(file.Warnings) != 1 {
		t.Errorf("avisos: %q", file.Warnings)
	}
}

func TestXLSXSheetsHiddenAndEmpty(t *testing.T) {
	f := excelize.NewFile()
	check(t, f.SetSheetName("Sheet1", "Vendas"))
	set(t, f, "Vendas", "A1", "NSU")
	set(t, f, "Vendas", "B1", "Bruto")
	set(t, f, "Vendas", "A2", "000111")
	set(t, f, "Vendas", "B2", 100)

	for _, name := range []string{"Oculta", "Taxas", "Vazia", "Muito oculta"} {
		if _, err := f.NewSheet(name); err != nil {
			t.Fatal(err)
		}
	}
	set(t, f, "Oculta", "A1", "não deve aparecer")
	set(t, f, "Muito oculta", "A1", "também não")
	set(t, f, "Taxas", "A1", "Bandeira")
	set(t, f, "Taxas", "B1", "Taxa")
	set(t, f, "Taxas", "A2", "VISA")
	set(t, f, "Taxas", "B2", 0.0249)
	check(t, f.SetSheetVisible("Oculta", false))
	check(t, f.SetSheetVisible("Muito oculta", false, true))

	file := mustParse(t, XLSX{}, "varias.xlsx", xlsxBytes(t, f))
	wantMeta(t, file, "sheet_count", "5")
	wantMeta(t, file, "hidden_sheets", "Oculta; Muito oculta")
	wantWarning(t, file, "2 planilha(s) oculta(s) foram ignoradas: Oculta; Muito oculta")
	if len(file.Tables) != 2 {
		t.Fatalf("tabelas: %d", len(file.Tables))
	}
	// "000111" é texto e mantém os zeros; 100 é número.
	wantRows(t, file.Tables[0].Rows, [][]string{{"NSU", "Bruto"}, {"000111", "100"}})
	wantRows(t, file.Tables[1].Rows, [][]string{{"Bandeira", "Taxa"}, {"VISA", "0.0249"}})
	if file.Tables[0].Name != "Vendas" || file.Tables[1].Name != "Taxas" || file.Tables[0].HeaderRow != 0 {
		t.Errorf("nomes %q %q, HeaderRow %d", file.Tables[0].Name, file.Tables[1].Name, file.Tables[0].HeaderRow)
	}
}

func TestXLSXDate1904(t *testing.T) {
	f := excelize.NewFile()
	yes := true
	check(t, f.SetWorkbookProps(&excelize.WorkbookPropsOptions{Date1904: &yes}))
	set(t, f, "Sheet1", "A1", "Data")
	set(t, f, "Sheet1", "B1", "Valor")
	check(t, f.SetCellDefault("Sheet1", "A2", "44925"))
	style(t, f, "Sheet1", "A2", &excelize.Style{NumFmt: 14})
	set(t, f, "Sheet1", "B2", 10.5)
	file := mustParse(t, XLSX{}, "1904.xlsx", xlsxBytes(t, f))
	wantMeta(t, file, "date_system", "1904")
	wantRows(t, oneTable(t, file).Rows, [][]string{{"Data", "Valor"}, {"2026-12-31", "10.5"}})
}

func TestXLSXAgainstExcelize(t *testing.T) {
	// Referência independente: para células de texto e números inteiros, a grade lida aqui
	// precisa ser igual à que a excelize devolve.
	f := excelize.NewFile()
	for r := 1; r <= 300; r++ {
		set(t, f, "Sheet1", fmt.Sprintf("A%d", r), fmt.Sprintf("Lançamento nº %04d – ação & reação <%d>", r, r))
		set(t, f, "Sheet1", fmt.Sprintf("B%d", r), r*7)
		if r%3 == 0 {
			set(t, f, "Sheet1", fmt.Sprintf("D%d", r), "coluna esparsa")
		}
	}
	data := xlsxBytes(t, f)
	want, err := f.GetRows("Sheet1")
	check(t, err)
	table := oneTable(t, mustParse(t, XLSX{}, "ref.xlsx", data))
	wantRows(t, table.Rows, want)
}

func TestXLSXEncrypted(t *testing.T) {
	f := excelize.NewFile()
	set(t, f, "Sheet1", "A1", "segredo")
	data := xlsxBytes(t, f, excelize.Options{Password: "senha-de-teste"})
	if !hasOLE2Magic(data) {
		t.Fatalf("a excelize deveria gerar um contêiner OLE2 para arquivo com senha")
	}
	mustFail(t, XLSX{}, "senha.xlsx", data, parsed.ErrEncrypted)
	if got := Detect("senha.xlsx", data); got != parsed.FormatXLSX {
		t.Errorf("Detect de XLSX com senha = %q", got)
	}
	mustFail(t, New(nil), "senha.xlsx", data, parsed.ErrEncrypted)
}

// rawXLSX monta um XLSX mínimo, parte por parte, para casos que a excelize não gera.
func rawXLSX(t testing.TB, parts map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range parts {
		part, err := w.Create(name)
		check(t, err)
		_, err = part.Write([]byte(content))
		check(t, err)
	}
	check(t, w.Close())
	return buf.Bytes()
}

const (
	rawContentTypes = `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`
	rawRootRels     = `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`
	rawWorkbook     = `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Dados" sheetId="1" r:id="rId1"/></sheets></workbook>`
	// Destino absoluto, como alguns geradores escrevem.
	rawWorkbookRels = `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="/xl/worksheets/sheet1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/><Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`
	rawStyles       = `<?xml version="1.0" encoding="UTF-8"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><numFmts count="1"><numFmt numFmtId="164" formatCode="dd/mm/yyyy"/></numFmts><cellStyleXfs count="1"><xf numFmtId="14"/></cellStyleXfs><cellXfs count="3"><xf numFmtId="0"/><xf numFmtId="164"/><xf numFmtId="2"/></cellXfs></styleSheet>`
	rawShared       = `<?xml version="1.0" encoding="UTF-8"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>Data</t></si><si><r><t>Hist</t></r><r><rPr><b/></rPr><t xml:space="preserve">órico </t></r><rPh><t>FONETICO</t></rPh></si><si><t>Valor</t></si><si><t>linha_x000D__x000A_quebrada</t></si></sst>`
)

func rawParts(sheet string) map[string]string {
	return map[string]string{
		"[Content_Types].xml":        rawContentTypes,
		"_rels/.rels":                rawRootRels,
		"xl/workbook.xml":            rawWorkbook,
		"xl/_rels/workbook.xml.rels": rawWorkbookRels,
		"xl/styles.xml":              rawStyles,
		"xl/sharedStrings.xml":       rawShared,
		"xl/worksheets/sheet1.xml":   sheet,
	}
}

func rawSheet(body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` + body + `</worksheet>`
}

func TestXLSXRawCellKinds(t *testing.T) {
	sheet := rawSheet(`<sheetData>
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="s"><v>2</v></c></row>
<row r="2"><c r="A2" s="1"><v>46357</v></c><c r="B2" t="inlineStr"><is><t>texto embutido</t></is></c><c r="C2" s="2"><v>10.5</v></c></row>
<row r="3"><c r="A3" t="d"><v>2026-12-03T00:00:00Z</v></c><c r="B3" t="e"><v>#N/A</v></c><c r="C3" t="e"><f>1/0</f><v>#DIV/0!</v></c></row>
<row r="4"><c r="A4" t="d"><v>2026-12-04T08:15:30</v></c><c r="B4" t="str"><f>"a"&amp;"b"</f><v>ab</v></c><c r="C4"><f>SUM(C2:C2)</f><v>10.5</v></c></row>
<row r="5"><c r="A5" t="b"><v>1</v></c><c r="B5" t="s"><v>3</v></c><c r="C5" t="s"><v>99</v></c></row>
<row r="6"><c r="A6"><f>NOW()</f></c><c r="B6" t="n"><v>texto em célula numérica</v></c><c r="C6" s="1"><v>-5</v></c></row>
<row r="7"><c r="A7" s="1"><v>60</v></c><c r="B7" t="str"><f>""</f><v></v></c><c r="C7"><v>  7  </v></c></row>
<row><c><v>1</v></c><c><v>2</v></c></row>
<row r="20"><c r="C20"><v>3</v></c><c><v>4</v></c></row>
<row r="21"/>
</sheetData><mergeCells count="1"><mergeCell ref="A20:C20"/></mergeCells>`)
	file := mustParse(t, XLSX{}, "bruto.xlsx", rawXLSX(t, rawParts(sheet)))
	table := oneTable(t, file)
	wantRows(t, table.Rows, [][]string{
		{"Data", "Histórico", "Valor"},
		{"2026-12-01", "texto embutido", "10.5"},
		{"2026-12-03", "#N/A", "#DIV/0!"},
		{"2026-12-04T08:15:30", "ab", "10.5"},
		{"true", "linha\nquebrada"},
		{"", "texto em célula numérica", "-5"},
		{"60", "", "7"},
		{"1", "2"},        // linha e células sem atributo r: posição pela ordem
		{"", "", "", "4"}, // C20 está no intervalo mesclado A20:C20 e não é a primeira: fica vazia
	})
	wantInts(t, "SourceRows", table.SourceRows, []int{1, 2, 3, 4, 5, 6, 7, 8, 20})
	wantWarning(t, file, "2 célula(s) com erro de fórmula")
	wantWarning(t, file, "1 fórmula(s) sem valor calculado")
	wantWarning(t, file, "1 célula(s) numérica(s) com conteúdo que não é número")
	wantWarning(t, file, "2 célula(s) formatada(s) como data com valor fora da faixa de datas")
	wantWarning(t, file, "1 célula(s) apontam para texto inexistente")
}

func TestXLSXPrefixedNamespaceAndStrict(t *testing.T) {
	parts := rawParts(`<?xml version="1.0" encoding="UTF-8"?><x:worksheet xmlns:x="http://purl.oclc.org/ooxml/spreadsheetml/main"><x:sheetData><x:row r="1"><x:c r="A1" t="s"><x:v>0</x:v></x:c><x:c r="B1" t="s"><x:v>2</x:v></x:c></x:row><x:row r="2"><x:c r="A2" s="1"><x:v>46357</x:v></x:c><x:c r="B2"><x:v>1.5</x:v></x:c></x:row></x:sheetData></x:worksheet>`)
	parts["xl/_rels/workbook.xml.rels"] = strings.ReplaceAll(rawWorkbookRels, "http://schemas.openxmlformats.org/officeDocument/2006/relationships/", "http://purl.oclc.org/ooxml/officeDocument/relationships/")
	table := oneTable(t, mustParse(t, XLSX{}, "strict.xlsx", rawXLSX(t, parts)))
	wantRows(t, table.Rows, [][]string{{"Data", "Valor"}, {"2026-12-01", "1.5"}})
}

func TestXLSXErrors(t *testing.T) {
	valid := rawXLSX(t, rawParts(rawSheet(`<sheetData><row r="1"><c r="A1"><v>1</v></c></row></sheetData>`)))

	t.Run("vazio", func(t *testing.T) { mustFail(t, XLSX{}, "v.xlsx", nil, parsed.ErrEmpty) })
	t.Run("não é zip", func(t *testing.T) {
		mustFail(t, XLSX{}, "n.xlsx", []byte("isto não é um zip"), parsed.ErrCorrupted)
	})
	t.Run("zip truncado", func(t *testing.T) {
		mustFail(t, XLSX{}, "t.xlsx", valid[:len(valid)/2], parsed.ErrCorrupted)
	})
	t.Run("zip sem pasta de trabalho", func(t *testing.T) {
		mustFail(t, XLSX{}, "d.xlsx", rawXLSX(t, map[string]string{"word/document.xml": "<a/>", "[Content_Types].xml": rawContentTypes}), parsed.ErrUnsupportedFormat)
	})
	t.Run("xlsb", func(t *testing.T) {
		err := mustFail(t, XLSX{}, "b.xlsb", rawXLSX(t, map[string]string{"xl/workbook.bin": "bin", "[Content_Types].xml": rawContentTypes}), parsed.ErrUnsupportedFormat)
		if !strings.Contains(err.Error(), "XLSB") {
			t.Errorf("mensagem: %v", err)
		}
	})
	t.Run("planilha sem conteúdo", func(t *testing.T) {
		mustFail(t, XLSX{}, "e.xlsx", rawXLSX(t, rawParts(rawSheet(`<sheetData><row r="1"/></sheetData>`))), parsed.ErrEmpty)
	})
	t.Run("xml da planilha cortado", func(t *testing.T) {
		mustFail(t, XLSX{}, "c.xlsx", rawXLSX(t, rawParts(`<?xml version="1.0"?><worksheet><sheetData><row r="1"><c r="A1"><v>1</v>`)), parsed.ErrCorrupted)
	})
	t.Run("parte da planilha ausente", func(t *testing.T) {
		parts := rawParts("")
		delete(parts, "xl/worksheets/sheet1.xml")
		mustFail(t, XLSX{}, "a.xlsx", rawXLSX(t, parts), parsed.ErrCorrupted)
	})
	t.Run("xls binário com extensão xlsx", func(t *testing.T) {
		mustFail(t, XLSX{}, "x.xlsx", load(t, "xls/extrato.xls"), parsed.ErrUnsupportedFormat)
	})
	t.Run("sem estilos nem textos compartilhados", func(t *testing.T) {
		parts := rawParts(rawSheet(`<sheetData><row r="1"><c r="A1" s="1"><v>46357</v></c><c r="B1" t="s"><v>0</v></c></row></sheetData>`))
		delete(parts, "xl/styles.xml")
		delete(parts, "xl/sharedStrings.xml")
		file := mustParse(t, XLSX{}, "s.xlsx", rawXLSX(t, parts))
		// Sem estilos não há como saber que a célula é data: sai o número.
		wantRows(t, oneTable(t, file).Rows, [][]string{{"46357"}})
		wantWarning(t, file, "texto inexistente")
	})
}

func TestXLSXLimits(t *testing.T) {
	big := excelize.NewFile()
	for r := 1; r <= 2000; r++ {
		set(t, big, "Sheet1", fmt.Sprintf("A%d", r), strings.Repeat("texto repetido ", 20))
		set(t, big, "Sheet1", fmt.Sprintf("B%d", r), r)
	}
	data := xlsxBytes(t, big)

	t.Run("bytes descompactados (bomba de ZIP)", func(t *testing.T) {
		withLimits(t, func(l *limitSet) { l.maxUnzipped = 64 << 10 })
		err := mustFail(t, XLSX{}, "bomba.xlsx", data, ErrLimitExceeded)
		if !strings.Contains(err.Error(), "descompactado") {
			t.Errorf("mensagem: %v", err)
		}
	})
	t.Run("linhas", func(t *testing.T) {
		withLimits(t, func(l *limitSet) { l.maxRows = 1000 })
		mustFail(t, XLSX{}, "linhas.xlsx", data, ErrLimitExceeded)
	})
	t.Run("células", func(t *testing.T) {
		withLimits(t, func(l *limitSet) { l.maxCells = 3000 })
		mustFail(t, XLSX{}, "celulas.xlsx", data, ErrLimitExceeded)
	})
	t.Run("textos compartilhados", func(t *testing.T) {
		withLimits(t, func(l *limitSet) { l.maxSharedStrings = 16 })
		mustFail(t, XLSX{}, "textos.xlsx", rawXLSX(t, rawParts(rawSheet(`<sheetData/>`))), ErrLimitExceeded)
	})
	t.Run("coluna além do teto", func(t *testing.T) {
		sheet := rawSheet(`<sheetData><row r="1"><c r="ZZZZZ1"><v>1</v></c></row></sheetData>`)
		mustFail(t, XLSX{}, "colunas.xlsx", rawXLSX(t, rawParts(sheet)), ErrLimitExceeded)
	})
	t.Run("nó de texto gigante", func(t *testing.T) {
		withLimits(t, func(l *limitSet) { l.maxXMLRun = 1 << 20 })
		sheet := rawSheet(`<sheetData><row r="1"><c r="A1" t="str"><v>` + strings.Repeat("A", 4<<20) + `</v></c></row></sheetData>`)
		data := rawXLSX(t, rawParts(sheet))
		if len(data) > 64<<10 {
			t.Fatalf("o fixture deveria comprimir bem, ficou com %d bytes", len(data))
		}
		mustFail(t, XLSX{}, "no.xlsx", data, ErrLimitExceeded)
	})
	t.Run("entradas do zip", func(t *testing.T) {
		withLimits(t, func(l *limitSet) { l.maxZipEntries = 3 })
		mustFail(t, XLSX{}, "entradas.xlsx", data, ErrLimitExceeded)
	})
	t.Run("intervalo mesclado da planilha inteira não trava", func(t *testing.T) {
		sheet := rawSheet(`<sheetData><row r="1"><c r="A1"><v>1</v></c><c r="B1"><v>2</v></c></row><row r="2"><c r="A2"><v>3</v></c></row></sheetData><mergeCells><mergeCell ref="A1:XFD1048576"/></mergeCells>`)
		table := oneTable(t, mustParse(t, XLSX{}, "m.xlsx", rawXLSX(t, rawParts(sheet))))
		wantRows(t, table.Rows, [][]string{{"1"}})
	})
}
