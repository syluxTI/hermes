package parsers

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/extrame/ole2"
	extxls "github.com/extrame/xls"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// Os arquivos de testdata/xls são BIFF8 reais, gravados com xlwt (Python) por
// testdata/gen_fixtures.py. Os casos que o xlwt não produz (fórmula com valor calculado,
// erro, senha, BIFF5, tabela de textos partida em pontos escolhidos) são montados aqui,
// registro a registro, e embrulhados em OLE2 pelo gravador de github.com/extrame/ole2.

func TestXLSRealFile(t *testing.T) {
	file := mustParse(t, XLS{}, "extrato.xls", load(t, "xls/extrato.xls"))
	if file.Format != parsed.FormatXLS {
		t.Fatalf("formato %q", file.Format)
	}
	wantMeta(t, file, "biff_version", "8")
	wantMeta(t, file, "date_system", "1900")
	wantMeta(t, file, "sheet_count", "4")
	wantMeta(t, file, "hidden_sheets", "Oculta")
	wantWarning(t, file, "1 planilha(s) oculta(s) foram ignoradas: Oculta")
	// O xlwt não calcula fórmulas: as três do arquivo estão sem valor.
	wantWarning(t, file, `Planilha "Extrato": as 3 fórmula(s) estão sem valor calculado`)

	// A planilha "Vazia" não vira tabela.
	if len(file.Tables) != 2 {
		t.Fatalf("tabelas: %d", len(file.Tables))
	}
	extrato := file.Tables[0]
	if extrato.Name != "Extrato" || extrato.HeaderRow != 2 {
		t.Errorf("nome %q, HeaderRow %d", extrato.Name, extrato.HeaderRow)
	}
	wantRows(t, extrato.Rows, [][]string{
		{"Banco Fictício S.A. – Extrato de conta"}, // mesclada A1:E1
		{"Período", "dezembro de 2026"},
		{"Data", "Histórico", "Valor", "Saldo", "Conferido"},
		// data pura; número com formato "#,##0.00" sai bruto; booleano
		{"2026-12-01", "PIX RECEBIDO JOSÉ", "1234.56", "", "true"},
		{"2026-12-02T14:30:00", "TARIFA", "-0.01", "1234.55", "false"},
		// -99999999999999.99 tem 16 dígitos: o double não os guarda; 0.1+0.2 sai sem ruído
		{"2026-12-31", "VALOR GRANDE", "-100000000000000", "0.3"},
		{"2026-12-31", "SEIS CASAS", "12.345678", "100", "1234567.89"},
		{"", "TEXTO DE FÓRMULA", "", "", "09:15:00"},
		{"Total", "", "3"},
	})
	wantInts(t, "SourceRows", extrato.SourceRows, []int{1, 2, 4, 5, 6, 7, 8, 9, 13})

	taxas := file.Tables[1]
	wantRows(t, taxas.Rows, [][]string{{"Bandeira", "Taxa"}, {"VISA", "0.0249"}, {"ELO", "0.0149"}})
	if taxas.Name != "Taxas" || taxas.HeaderRow != 0 {
		t.Errorf("nome %q, HeaderRow %d", taxas.Name, taxas.HeaderRow)
	}
}

func TestXLSRealFile1904(t *testing.T) {
	file := mustParse(t, XLS{}, "1904.xls", load(t, "xls/datas_1904.xls"))
	wantMeta(t, file, "date_system", "1904")
	wantRows(t, oneTable(t, file).Rows, [][]string{{"Data", "Valor"}, {"2026-12-31", "10.5"}})
	wantNoWarnings(t, file)
}

// TestXLSSharedStringsAcrossContinue lê 600 textos que alternam ASCII e UTF-16, o que faz a
// tabela de textos atravessar registros CONTINUE, e confere cada um com a biblioteca
// github.com/extrame/xls, que serve de referência independente.
func TestXLSSharedStringsAcrossContinue(t *testing.T) {
	data := load(t, "xls/textos_longos.xls")
	table := oneTable(t, mustParse(t, XLS{}, "textos.xls", data))
	if len(table.Rows) != 601 {
		t.Fatalf("linhas: %d", len(table.Rows))
	}
	for i := 1; i <= 600; i++ {
		base := fmt.Sprintf("Lancamento numero %04d ", i)
		if i%2 == 1 {
			base = fmt.Sprintf("Lançamento número %04d ", i)
		}
		end := " fim"
		if i%3 == 0 {
			end = " ção"
		}
		want := []string{fmt.Sprint(i), base + strings.Repeat("x", i%50) + end}
		if got := table.Rows[i]; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
			t.Fatalf("linha %d: veio %q, esperado %q", i, got, want)
		}
	}

	book, err := extxls.OpenReader(bytes.NewReader(data), "utf-8")
	if err != nil {
		t.Fatalf("biblioteca de referência: %v", err)
	}
	sheet := book.GetSheet(0)
	for i := 0; i <= 600; i++ {
		if ref := sheet.Row(i).Col(1); ref != table.Rows[i][1] {
			t.Fatalf("linha %d difere da referência: %q x %q", i, table.Rows[i][1], ref)
		}
	}
}

// --------------------------------------------------------------- montagem de BIFF sintético

type biffStream struct{ bytes.Buffer }

func (b *biffStream) rec(id uint16, data ...[]byte) {
	body := bytes.Join(data, nil)
	binary.Write(&b.Buffer, binary.LittleEndian, id)
	binary.Write(&b.Buffer, binary.LittleEndian, uint16(len(body)))
	b.Write(body)
}

func u16(v int) []byte { return binary.LittleEndian.AppendUint16(nil, uint16(v)) }
func u32(v int) []byte { return binary.LittleEndian.AppendUint32(nil, uint32(v)) }
func f64(v float64) []byte {
	return binary.LittleEndian.AppendUint64(nil, math.Float64bits(v))
}

// ustr devolve os caracteres de um texto BIFF8 com o byte de opções: comprimido (um byte
// por caractere) quando wide é falso, UTF-16 quando verdadeiro.
func ustr(s string, wide bool) []byte {
	if !wide {
		out := []byte{0}
		for _, r := range s {
			out = append(out, byte(r)) // Latin-1: os testes só usam caracteres abaixo de U+0100
		}
		return out
	}
	out := []byte{1}
	for _, u := range utf16.Encode([]rune(s)) {
		out = binary.LittleEndian.AppendUint16(out, u)
	}
	return out
}

func ulen(s string) int { return len(utf16.Encode([]rune(s))) }

func cellHead(row, col, xf int) []byte { return bytes.Join([][]byte{u16(row), u16(col), u16(xf)}, nil) }

type biffSheetSpec struct {
	name       string
	visibility byte
	kind       byte
	body       func(b *biffStream)
}

type biffBookSpec struct {
	version  int // 0x0600 ou 0x0500
	date1904 bool
	filePass bool
	sst      func(b *biffStream)
	sheets   []biffSheetSpec
	noEOF    bool
}

// Estilos (XF) gravados por buildBIFF, pelo índice.
const (
	xfGeneral  = 0
	xfDate     = 1 // formato embutido 14
	xfCustom   = 2 // formato 164, "dd/mm/yyyy hh:mm"
	xfMoney    = 3 // formato embutido 4
	xfDuration = 4 // formato embutido 46, "[h]:mm:ss"
	xfLiteral  = 5 // formato 165, só texto literal com letras de data entre aspas
)

func buildBIFF(t testing.TB, spec biffBookSpec) []byte {
	t.Helper()
	if spec.version == 0 {
		spec.version = biffVersion8
	}
	biff8 := spec.version == biffVersion8
	text := func(s string, lenBytes int) []byte {
		var out []byte
		if lenBytes == 1 {
			out = []byte{byte(ulen(s))}
		} else {
			out = u16(ulen(s))
		}
		if biff8 {
			return append(out, ustr(s, true)...)
		}
		// BIFF5: texto de 8 bits na página de código (os testes usam Windows-1252).
		raw, err := codepageEncoding(1252).NewEncoder().Bytes([]byte(s))
		check(t, err)
		if lenBytes == 1 {
			return append([]byte{byte(len(raw))}, raw...)
		}
		return append(u16(len(raw)), raw...)
	}

	sheets := make([][]byte, len(spec.sheets))
	for i, sheet := range spec.sheets {
		var s biffStream
		s.rec(biffBOF, u16(spec.version), u16(biffSubWorksheet), make([]byte, 12))
		if sheet.body != nil {
			sheet.body(&s)
		}
		s.rec(biffEOF)
		sheets[i] = s.Bytes()
	}

	globals := func(offsets []int) []byte {
		var g biffStream
		g.rec(biffBOF, u16(spec.version), u16(0x0005), make([]byte, 12))
		if spec.filePass {
			g.rec(biffFilePass, make([]byte, 6))
		}
		g.rec(biffCodepage, u16(1252))
		if spec.date1904 {
			g.rec(biffDateMode, u16(1))
		}
		g.rec(biffFormat, u16(164), text("dd/mm/yyyy hh:mm", 2-btoi(!biff8)))
		g.rec(biffFormat, u16(165), text(`"dias úteis"`, 2-btoi(!biff8)))
		for _, format := range []int{0, 14, 164, 4, 46, 165} {
			g.rec(biffXF, u16(0), u16(format), make([]byte, 16))
		}
		for i, sheet := range spec.sheets {
			g.rec(biffBoundSheet, u32(offsets[i]), []byte{sheet.visibility, sheet.kind}, text(sheet.name, 1))
		}
		if spec.sst != nil {
			spec.sst(&g)
		}
		g.rec(biffEOF)
		return g.Bytes()
	}
	// Os deslocamentos das planilhas dependem do tamanho do trecho global, que não muda
	// com o valor deles: monta duas vezes.
	offsets := make([]int, len(sheets))
	size := len(globals(offsets))
	for i := range sheets {
		offsets[i] = size
		size += len(sheets[i])
	}
	stream := globals(offsets)
	for _, sheet := range sheets {
		stream = append(stream, sheet...)
	}
	if spec.noEOF {
		stream = stream[:len(stream)-4]
	}
	return wrapOLE2(t, map[bool]string{true: "Workbook", false: "Book"}[biff8], stream)
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func wrapOLE2(t testing.TB, name string, stream []byte) []byte {
	t.Helper()
	w := ole2.NewWriter()
	check(t, w.CreateStream(name, stream))
	var buf bytes.Buffer
	_, err := w.WriteTo(&buf)
	check(t, err)
	return buf.Bytes()
}

// rkInt e rkFloat montam valores RK; div100 liga a divisão por 100.
func rkInt(v int, div100 bool) []byte {
	return u32(int(uint32(int32(v))<<2) | 2 | btoi(div100))
}

func rkFloat(v float64, div100 bool) []byte {
	return u32(int(uint32(math.Float64bits(v)>>32)&0xFFFFFFFC) | btoi(div100))
}

func formulaRec(row, col, xf int, result []byte) []byte {
	return bytes.Join([][]byte{cellHead(row, col, xf), result, u16(0), u32(0), {0x03, 0x00, 0x1E, 0x01, 0x00}}, nil)
}

func TestXLSSyntheticCellKinds(t *testing.T) {
	sst := []string{"Data", "Histórico", "Valor", "ASCII puro"}
	spec := biffBookSpec{
		sst: func(g *biffStream) {
			var body bytes.Buffer
			body.Write(u32(len(sst)))
			body.Write(u32(len(sst)))
			for i, s := range sst {
				// alterna texto comprimido e UTF-16; "Histórico" cabe nos dois (Latin-1)
				body.Write(u16(ulen(s)))
				body.Write(ustr(s, i%2 == 0))
			}
			g.rec(biffSST, body.Bytes())
		},
		sheets: []biffSheetSpec{{name: "Movimento", body: func(s *biffStream) {
			// linha 0: cabeçalho pela tabela de textos
			for col := 0; col < 3; col++ {
				s.rec(biffLabelSST, cellHead(0, col, xfGeneral), u32(col))
			}
			// linha 1: data (formato embutido), LABEL direto, NUMBER com formato de milhar
			s.rec(biffNumber, cellHead(1, 0, xfDate), f64(46357))
			s.rec(biffLabel, cellHead(1, 1, xfGeneral), u16(ulen("Ação direta")), ustr("Ação direta", true))
			s.rec(biffNumber, cellHead(1, 2, xfMoney), f64(1234.5600000000001))
			// linha 2: data e hora (formato personalizado), texto ASCII, RK inteiro/100
			s.rec(biffNumber, cellHead(2, 0, xfCustom), f64(46358.604166666664))
			s.rec(biffLabelSST, cellHead(2, 1, xfGeneral), u32(3))
			s.rec(biffRK, cellHead(2, 2, xfGeneral), rkInt(-123456, true))
			// linha 3: MULRK com três valores (inteiro, double, double/100) e data em RK
			s.rec(biffMulRK, u16(3), u16(0), u16(xfDate), rkInt(46387, false), u16(xfGeneral), rkInt(-7, false),
				u16(xfGeneral), rkFloat(0.5, false), u16(xfGeneral), rkFloat(1999, true), u16(3))
			// linha 4: fórmulas com valor calculado: número, texto (registro STRING), booleano, erro
			s.rec(biffFormula, formulaRec(4, 0, xfGeneral, f64(0.1+0.2)))
			s.rec(biffFormula, formulaRec(4, 1, xfGeneral, []byte{0, 0, 0, 0, 0, 0, 0xFF, 0xFF}))
			s.rec(biffString, u16(ulen("resultado – texto")), ustr("resultado – texto", true))
			s.rec(biffFormula, formulaRec(4, 2, xfGeneral, []byte{1, 0, 1, 0, 0, 0, 0xFF, 0xFF}))
			s.rec(biffFormula, formulaRec(4, 3, xfGeneral, []byte{2, 0, 0x2A, 0, 0, 0, 0xFF, 0xFF}))
			s.rec(biffFormula, formulaRec(4, 4, xfDate, f64(46387)))
			// linha 5: BOOLERR, duração (não é data), série 60, formato só com texto literal
			s.rec(biffBoolErr, cellHead(5, 0, xfGeneral), []byte{0, 0})
			s.rec(biffBoolErr, cellHead(5, 1, xfGeneral), []byte{0x07, 1})
			s.rec(biffNumber, cellHead(5, 2, xfDuration), f64(1.5))
			s.rec(biffNumber, cellHead(5, 3, xfDate), f64(60))
			s.rec(biffNumber, cellHead(5, 4, xfLiteral), f64(12))
			// linha 9: células mescladas A10:C10 com valor também em B10 (deve sumir) e além
			s.rec(biffLabel, cellHead(9, 0, xfGeneral), u16(5), ustr("Total", false))
			s.rec(biffLabel, cellHead(9, 1, xfGeneral), u16(4), ustr("lixo", false))
			s.rec(biffRK, cellHead(9, 3, xfGeneral), rkInt(3, false))
			s.rec(biffMergedCells, u16(1), u16(9), u16(9), u16(0), u16(2))
			// gráfico embutido: subfluxo próprio, cujas células não pertencem à planilha
			s.rec(biffBOF, u16(biffVersion8), u16(0x0020), make([]byte, 12))
			s.rec(biffNumber, cellHead(0, 0, xfGeneral), f64(999))
			s.rec(biffEOF)
			s.rec(biffRK, cellHead(10, 0, xfGeneral), rkInt(42, false))
		}}},
	}
	file := mustParse(t, XLS{}, "sintetico.xls", buildBIFF(t, spec))
	table := oneTable(t, file)
	wantRows(t, table.Rows, [][]string{
		{"Data", "Histórico", "Valor"},
		{"2026-12-01", "Ação direta", "1234.56"},
		{"2026-12-02T14:30:00", "ASCII puro", "-1234.56"},
		{"2026-12-31", "-7", "0.5", "19.99"},
		{"0.3", "resultado – texto", "true", "#N/A", "2026-12-31"},
		{"false", "#DIV/0!", "1.5", "60", "12"},
		{"Total", "", "", "3"},
		{"42"},
	})
	wantInts(t, "SourceRows", table.SourceRows, []int{1, 2, 3, 4, 5, 6, 10, 11})
	if table.HeaderRow != 0 || table.Name != "Movimento" {
		t.Errorf("HeaderRow %d, nome %q", table.HeaderRow, table.Name)
	}
	wantWarning(t, file, "2 célula(s) com erro de fórmula")
	wantWarning(t, file, "1 célula(s) formatada(s) como data com valor fora da faixa")
	if len(file.Warnings) != 2 {
		t.Errorf("avisos: %q", file.Warnings)
	}
}

func TestXLSSheetVisibilityAndKinds(t *testing.T) {
	cell := func(text string) func(*biffStream) {
		return func(s *biffStream) {
			s.rec(biffLabel, cellHead(0, 0, xfGeneral), u16(ulen(text)), ustr(text, true))
		}
	}
	file := mustParse(t, XLS{}, "v.xls", buildBIFF(t, biffBookSpec{date1904: true, sheets: []biffSheetSpec{
		{name: "Visível", body: cell("a")},
		{name: "Oculta", visibility: 1, body: cell("b")},
		{name: "Muito oculta", visibility: 2, body: cell("c")},
		{name: "Gráfico", kind: 2},
		{name: "Sem conteúdo"},
		{name: "Outra", body: func(s *biffStream) {
			s.rec(biffNumber, cellHead(0, 0, xfDate), f64(44925))
		}},
	}}))
	wantMeta(t, file, "sheet_count", "6")
	wantMeta(t, file, "hidden_sheets", "Oculta; Muito oculta")
	wantMeta(t, file, "skipped_sheets", "Gráfico")
	wantMeta(t, file, "date_system", "1904")
	if len(file.Tables) != 2 || file.Tables[0].Name != "Visível" || file.Tables[1].Name != "Outra" {
		t.Fatalf("tabelas: %+v", file.Tables)
	}
	wantRows(t, file.Tables[1].Rows, [][]string{{"2026-12-31"}})
}

func TestXLSSSTSplitAcrossContinue(t *testing.T) {
	// A tabela de textos é partida em três registros: no meio de um texto comprimido (que
	// continua em UTF-16 no registro seguinte), no meio de um texto UTF-16 e entre textos.
	first, second, third := "abcdefghij", "çãõáéíóúâê", "fim"
	var a, b, c bytes.Buffer
	a.Write(u32(3))
	a.Write(u32(3))
	a.Write(u16(ulen(first)))
	a.Write(ustr(first[:4], false)) // "abcd" comprimido
	b.Write(ustr(first[4:], true))  // o restante em UTF-16, com novo byte de opções
	b.Write(u16(ulen(second)))
	b.Write(ustr(string([]rune(second)[:3]), true))
	c.Write(ustr(string([]rune(second)[3:]), true))
	// texto com formatação (2 trechos de 4 bytes) depois dos caracteres
	c.Write(u16(ulen(third)))
	c.Write([]byte{0x08})
	c.Write(u16(2))
	c.Write([]byte(third))
	c.Write(make([]byte, 8))

	spec := biffBookSpec{
		sst: func(g *biffStream) {
			g.rec(biffSST, a.Bytes())
			g.rec(biffContinue, b.Bytes())
			g.rec(biffContinue, c.Bytes())
		},
		sheets: []biffSheetSpec{{name: "S", body: func(s *biffStream) {
			for col := 0; col < 3; col++ {
				s.rec(biffLabelSST, cellHead(0, col, xfGeneral), u32(col))
			}
			s.rec(biffLabelSST, cellHead(0, 3, xfGeneral), u32(77)) // índice inexistente
		}}},
	}
	file := mustParse(t, XLS{}, "sst.xls", buildBIFF(t, spec))
	wantRows(t, oneTable(t, file).Rows, [][]string{{first, second, third}})
	wantWarning(t, file, "1 célula(s) apontam para texto inexistente")
}

func TestXLSBIFF5(t *testing.T) {
	spec := biffBookSpec{version: biffVersion5, sheets: []biffSheetSpec{{name: "Plan1", body: func(s *biffStream) {
		label := func(row, col int, text string) {
			raw, _ := codepageEncoding(1252).NewEncoder().Bytes([]byte(text))
			s.rec(biffLabel, cellHead(row, col, xfGeneral), u16(len(raw)), raw)
		}
		label(0, 0, "Data")
		label(0, 1, "Descrição")
		s.rec(biffNumber, cellHead(1, 0, xfCustom), f64(46357))
		label(1, 1, "Ação – João")
		s.rec(biffFormula, formulaRec(2, 0, xfGeneral, []byte{0, 0, 0, 0, 0, 0, 0xFF, 0xFF}))
		raw, _ := codepageEncoding(1252).NewEncoder().Bytes([]byte("fórmula"))
		s.rec(biffString, u16(len(raw)), raw)
	}}}}
	file := mustParse(t, XLS{}, "antigo.xls", buildBIFF(t, spec))
	wantMeta(t, file, "biff_version", "5")
	wantWarning(t, file, "BIFF5")
	table := oneTable(t, file)
	wantRows(t, table.Rows, [][]string{{"Data", "Descrição"}, {"2026-12-01", "Ação – João"}, {"fórmula"}})
	if table.Name != "Plan1" {
		t.Errorf("nome %q", table.Name)
	}
}

func TestXLSErrors(t *testing.T) {
	realFile := load(t, "xls/extrato.xls")
	one := []biffSheetSpec{{name: "S", body: func(s *biffStream) {
		s.rec(biffNumber, cellHead(0, 0, xfGeneral), f64(1))
	}}}

	t.Run("vazio", func(t *testing.T) { mustFail(t, XLS{}, "v.xls", nil, parsed.ErrEmpty) })
	t.Run("não é OLE2", func(t *testing.T) {
		mustFail(t, XLS{}, "n.xls", []byte("Data;Valor\n1;2\n"), parsed.ErrUnsupportedFormat)
	})
	t.Run("protegido por senha", func(t *testing.T) {
		mustFail(t, XLS{}, "s.xls", buildBIFF(t, biffBookSpec{filePass: true, sheets: one}), parsed.ErrEncrypted)
	})
	t.Run("sem planilha com conteúdo", func(t *testing.T) {
		mustFail(t, XLS{}, "e.xls", buildBIFF(t, biffBookSpec{sheets: []biffSheetSpec{{name: "S"}}}), parsed.ErrEmpty)
	})
	t.Run("planilha sem fim", func(t *testing.T) {
		mustFail(t, XLS{}, "t.xls", buildBIFF(t, biffBookSpec{sheets: one, noEOF: true}), parsed.ErrCorrupted)
	})
	t.Run("arquivo real truncado", func(t *testing.T) {
		for _, cut := range []int{100, 512, 600, 2000, len(realFile) / 2, len(realFile) - 700} {
			mustFail(t, XLS{}, "t.xls", realFile[:cut], parsed.ErrCorrupted)
		}
	})
	t.Run("OLE2 sem pasta de trabalho", func(t *testing.T) {
		err := mustFail(t, XLS{}, "d.xls", wrapOLE2(t, "WordDocument", make([]byte, 5000)), parsed.ErrUnsupportedFormat)
		if !strings.Contains(err.Error(), "Workbook ausente") {
			t.Errorf("mensagem: %v", err)
		}
	})
	t.Run("fluxo sem BOF", func(t *testing.T) {
		mustFail(t, XLS{}, "b.xls", wrapOLE2(t, "Workbook", bytes.Repeat([]byte{0xAB}, 5000)), parsed.ErrCorrupted)
	})
	t.Run("BIFF4", func(t *testing.T) {
		var s biffStream
		s.rec(0x0409, u16(0), u16(0x10))
		mustFail(t, XLS{}, "4.xls", wrapOLE2(t, "Book", s.Bytes()), parsed.ErrUnsupportedFormat)
	})
	t.Run("cadeia de setores circular", func(t *testing.T) {
		// Aponta o primeiro setor da FAT para si mesmo em toda a tabela.
		broken := append([]byte(nil), realFile...)
		fatSector := int(binary.LittleEndian.Uint32(broken[76:]))
		off := (fatSector + 1) * 512
		for i := 0; i < 128; i++ {
			binary.LittleEndian.PutUint32(broken[off+4*i:], uint32(i))
		}
		mustFail(t, XLS{}, "c.xls", broken, parsed.ErrCorrupted)
	})
}

func TestXLSOverlappingSheets(t *testing.T) {
	body := func(s *biffStream) { s.rec(biffNumber, cellHead(0, 0, xfGeneral), f64(1)) }
	data := buildBIFF(t, biffBookSpec{sheets: []biffSheetSpec{{name: "A", body: body}, {name: "B", body: body}}})
	container, err := openCFB(data)
	check(t, err)
	stream, err := container.read(container.rootStream("Workbook"))
	check(t, err)
	// Faz o segundo BOUNDSHEET apontar para a planilha do primeiro.
	var offsets []int
	for pos := 0; ; {
		id, _, next, ok := biffNext(stream, pos)
		if !ok || id == biffEOF {
			break
		}
		if id == biffBoundSheet {
			offsets = append(offsets, pos+4)
		}
		pos = next
	}
	if len(offsets) != 2 {
		t.Fatalf("BOUNDSHEET encontrados: %d", len(offsets))
	}
	copy(stream[offsets[1]:offsets[1]+4], stream[offsets[0]:offsets[0]+4])
	mustFail(t, XLS{}, "sobrepostas.xls", wrapOLE2(t, "Workbook", stream), parsed.ErrCorrupted)

	withLimits(t, func(l *limitSet) { l.maxSheets = 1 })
	mustFail(t, XLS{}, "muitas.xls", data, ErrLimitExceeded)
}

// TestXLSLargeFileUsesDIFAT lê uma pasta de mais de 7 MB: acima desse tamanho a lista de
// setores da FAT não cabe no cabeçalho do contêiner e continua na cadeia DIFAT.
func TestXLSLargeFileUsesDIFAT(t *testing.T) {
	const rows, cols = 60000, 8
	data := buildBIFF(t, biffBookSpec{sheets: []biffSheetSpec{{name: "Grande", body: func(s *biffStream) {
		for row := 0; row < rows; row++ {
			for col := 0; col < cols; col++ {
				s.rec(biffNumber, cellHead(row, col, xfGeneral), f64(float64(row)+float64(col)/100))
			}
		}
	}}}})
	if len(data) < 8<<20 {
		t.Fatalf("o arquivo deveria passar de 8 MB, ficou com %d bytes", len(data))
	}
	if difat := binary.LittleEndian.Uint32(data[68:]); difat >= cfbEndOfChain {
		t.Fatalf("o arquivo gerado não usa a cadeia DIFAT; o teste não exercita o que promete")
	}
	table := oneTable(t, mustParse(t, XLS{}, "grande.xls", data))
	if len(table.Rows) != rows {
		t.Fatalf("linhas: %d", len(table.Rows))
	}
	for _, row := range []int{0, 1, 31999, rows - 1} {
		for col := 0; col < cols; col++ {
			want := plainDecimal(roundSignificant(decimalFromInts(row, col)))
			if got := table.Rows[row][col]; got != want {
				t.Fatalf("célula (%d,%d): veio %q, esperado %q", row, col, got, want)
			}
		}
	}
}

func TestXLSCellLimit(t *testing.T) {
	spec := biffBookSpec{sheets: []biffSheetSpec{{name: "S", body: func(s *biffStream) {
		for row := 0; row < 60; row++ {
			for col := 0; col < 4; col++ {
				s.rec(biffRK, cellHead(row, col, xfGeneral), rkInt(row+col+1, false))
			}
		}
	}}}}
	data := buildBIFF(t, spec)
	if table := oneTable(t, mustParse(t, XLS{}, "ok.xls", data)); len(table.Rows) != 60 {
		t.Fatalf("linhas: %d", len(table.Rows))
	}
	withLimits(t, func(l *limitSet) { l.maxCells = 100 })
	mustFail(t, XLS{}, "limite.xls", data, ErrLimitExceeded)
}

func TestRKDecoding(t *testing.T) {
	cases := []struct {
		raw  []byte
		want string
	}{
		{rkInt(0, false), "0"},
		{rkInt(123456, true), "1234.56"},
		{rkInt(-1, true), "-0.01"},
		{rkInt(536870911, false), "536870911"},
		{rkInt(-536870912, false), "-536870912"},
		{rkFloat(0.25, false), "0.25"},
		{rkFloat(-65536.5, false), "-65536.5"},
		{rkFloat(4350, true), "43.5"},
	}
	for _, tc := range cases {
		d, ok := rkDecimal(binary.LittleEndian.Uint32(tc.raw))
		if !ok || plainDecimal(d) != tc.want {
			t.Errorf("RK %x = %q, esperado %q", tc.raw, plainDecimal(d), tc.want)
		}
	}
}

// decimalFromInts devolve row + col/100 em decimal exato.
func decimalFromInts(row, col int) decimal.Decimal {
	return decimal.NewFromInt(int64(row)).Add(decimal.New(int64(col), -2))
}
