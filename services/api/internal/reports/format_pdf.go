package reports

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"
	"golang.org/x/text/encoding/charmap"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

const (
	pdfBrand        = "Hermes · LF Gestão Financeira"
	pdfMargin       = 10.0
	pdfBottomMargin = 12.0
	pdfRowHeight    = 4.6
	pdfUnknown      = "—"
)

// pdfWriter monta o PDF em paisagem A4. As linhas ficam em memória até o fim porque o cabeçalho
// traz fontes e total de linhas, só conhecidos depois da leitura; por isso existe o teto PDFMaxRows.
//
// Limitação registrada: o PDF usa as fontes padrão (Helvetica) na codificação cp1252. Acentuação do
// português sai correta; caractere fora de cp1252 (emoji, alfabetos não latinos) é trocado por "?".
// Valores aparecem com duas casas (arredondamento só de exibição); a precisão integral está no CSV e no XLSX.
type pdfWriter struct {
	out     io.Writer
	ds      dataset
	loc     *time.Location
	columns []int
	rows    [][]string
	totals  *totals
}

func newPDFWriter(out io.Writer, ds dataset) *pdfWriter {
	p := &pdfWriter{out: out, ds: ds, loc: txfilter.Location(), totals: newTotals(ds)}
	for i, col := range ds.Columns {
		if col.PDFWidth > 0 {
			p.columns = append(p.columns, i)
		}
	}
	return p
}

func (p *pdfWriter) WriteRow(rec record) error {
	if len(p.rows) >= PDFMaxRows {
		return permanent("O relatório tem mais de %d linhas e não pode ser gerado em PDF. "+
			"Refine os filtros ou exporte em CSV ou XLSX, que não têm esse limite.", PDFMaxRows)
	}
	if err := p.totals.add(rec); err != nil {
		return err
	}
	line := make([]string, len(p.columns))
	for i, index := range p.columns {
		col, value := p.ds.Columns[index], rec.Cells[index]
		switch {
		case value.Null:
			line[i] = pdfUnknown
		case col.Kind == kindMoney:
			line[i] = formatMoneyDisplay(value.Text)
		case col.Kind == kindTimestamp:
			line[i] = value.At.In(p.loc).Format("02/01/2006 15:04")
		case col.Kind == kindDate:
			line[i] = value.At.Format("02/01/2006")
		case col.Kind == kindLabel:
			line[i] = labelOf(col, value)
		default:
			line[i] = strings.Join(strings.Fields(value.Text), " ")
		}
	}
	p.rows = append(p.rows, line)
	return nil
}

// cp1252 converte o texto para a codificação das fontes padrão do PDF.
func cp1252(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if encoded, ok := charmap.Windows1252.EncodeRune(r); ok && (r >= 0x20 || r == '\n') {
			b.WriteByte(encoded)
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}

func (p *pdfWriter) Finish(meta metadata) error {
	pdf := fpdf.New("L", "mm", "A4", "")
	pdf.SetMargins(pdfMargin, pdfMargin, pdfMargin)
	pdf.SetAutoPageBreak(true, pdfBottomMargin)
	pdf.AliasNbPages("{nb}")
	pdf.SetTitle(cp1252(meta.Title), false)
	pdf.SetAuthor(cp1252(pdfBrand), false)
	pdf.SetCreator("Hermes", false)
	// Data de criação fixada na data de geração: o arquivo não depende do relógio no instante da escrita.
	pdf.SetCreationDate(meta.GeneratedAt)
	pdf.SetModificationDate(meta.GeneratedAt)

	pageWidth, pageHeight := pdf.GetPageSize()
	usable := pageWidth - 2*pdfMargin

	pdf.SetHeaderFunc(func() {
		pdf.SetFont("Helvetica", "B", 9)
		pdf.SetTextColor(30, 30, 30)
		pdf.CellFormat(usable/2, 5, cp1252(pdfBrand), "", 0, "L", false, 0, "")
		pdf.SetFont("Helvetica", "", 9)
		pdf.CellFormat(usable/2, 5, cp1252(meta.Title), "", 1, "R", false, 0, "")
		pdf.SetDrawColor(120, 120, 120)
		pdf.Line(pdfMargin, pdf.GetY()+0.5, pageWidth-pdfMargin, pdf.GetY()+0.5)
		pdf.Ln(2.5)
	})
	pdf.SetFooterFunc(func() {
		pdf.SetY(-9)
		pdf.SetFont("Helvetica", "", 7)
		pdf.SetTextColor(90, 90, 90)
		pdf.CellFormat(usable/2, 4, cp1252("Relatório "+meta.ReportID), "", 0, "L", false, 0, "")
		pdf.CellFormat(usable/2, 4, cp1252(fmt.Sprintf("Página %d de {nb}", pdf.PageNo())), "", 0, "R", false, 0, "")
	})

	pdf.AddPage()
	pdf.SetTextColor(20, 20, 20)
	pdf.SetFont("Helvetica", "B", 13)
	pdf.CellFormat(usable, 7, cp1252(meta.Title), "", 1, "L", false, 0, "")
	pdf.Ln(1)

	const labelWidth = 36.0
	for _, entry := range metadataLines(meta)[1:] {
		pdf.SetFont("Helvetica", "B", 7.5)
		pdf.CellFormat(labelWidth, 3.8, cp1252(entry[0]), "", 0, "L", false, 0, "")
		pdf.SetFont("Helvetica", "", 7.5)
		pdf.MultiCell(usable-labelWidth, 3.8, cp1252(entry[1]), "", "L", false)
	}
	pdf.SetFont("Helvetica", "B", 7.5)
	pdf.CellFormat(labelWidth, 3.8, cp1252("Leitura"), "", 0, "L", false, 0, "")
	pdf.SetFont("Helvetica", "", 7.5)
	pdf.MultiCell(usable-labelWidth, 3.8, cp1252("Valores com duas casas decimais apenas na exibição "+
		"(arredondamento meio para longe do zero); a precisão integral de seis casas está nas exportações CSV e XLSX. "+
		"\""+pdfUnknown+"\" indica valor desconhecido ou não informado, nunca zero. "+localTimestampNote), "", "L", false)
	pdf.Ln(3)

	widths := p.columnWidths(usable)
	tableHeader := func() {
		pdf.SetFont("Helvetica", "B", 6.5)
		pdf.SetFillColor(228, 228, 228)
		pdf.SetDrawColor(170, 170, 170)
		for i, index := range p.columns {
			col := p.ds.Columns[index]
			title := col.PDFTitle
			if title == "" {
				title = col.Header
			}
			pdf.CellFormat(widths[i], pdfRowHeight+0.6, fitText(pdf, cp1252(title), widths[i]), "1", 0,
				p.align(col), true, 0, "")
		}
		pdf.Ln(-1)
		pdf.SetFont("Helvetica", "", 6.5)
	}
	newPageIfNeeded := func(height float64, repeatHeader bool) {
		if pdf.GetY()+height > pageHeight-pdfBottomMargin {
			pdf.AddPage()
			if repeatHeader {
				tableHeader()
			}
		}
	}

	newPageIfNeeded(3*pdfRowHeight, false)
	tableHeader()
	for _, line := range p.rows {
		newPageIfNeeded(pdfRowHeight, true)
		for i, index := range p.columns {
			pdf.CellFormat(widths[i], pdfRowHeight, fitText(pdf, cp1252(line[i]), widths[i]), "1", 0,
				p.align(p.ds.Columns[index]), false, 0, "")
		}
		pdf.Ln(-1)
	}
	if len(p.rows) == 0 {
		pdf.SetFont("Helvetica", "I", 7.5)
		pdf.CellFormat(usable, 6, cp1252("Nenhum registro encontrado para os filtros aplicados."), "1", 1, "C", false, 0, "")
	}

	pdf.Ln(3)
	newPageIfNeeded(12, false)
	pdf.SetFont("Helvetica", "B", 8)
	pdf.CellFormat(usable, 5, cp1252(fmt.Sprintf("Total de registros: %d", meta.RowCount)), "", 1, "L", false, 0, "")
	p.writeTotals(pdf, usable, newPageIfNeeded)

	if err := pdf.Error(); err != nil {
		return fmt.Errorf("montagem do PDF falhou: %w", err)
	}
	return pdf.Output(p.out)
}

// writeTotals lista os totais por moeda e por sentido. Moedas nunca são somadas entre si, e cada
// total diz quantos registros tinham o valor conhecido.
func (p *pdfWriter) writeTotals(pdf *fpdf.Fpdf, usable float64, newPageIfNeeded func(float64, bool)) {
	keys := p.totals.keys()
	if len(keys) == 0 {
		return
	}
	pdf.SetFont("Helvetica", "B", 8)
	pdf.CellFormat(usable, 5, cp1252("Totais por moeda e sentido (moedas diferentes não são somadas)"), "", 1, "L", false, 0, "")
	for _, key := range keys {
		group := p.totals.groups[key]
		direction := directionLabels[key.Direction]
		if direction == "" {
			direction = "Sem sentido"
		}
		parts := make([]string, 0, len(p.totals.columns))
		for i, index := range p.totals.columns {
			header := p.ds.Columns[index].Header
			if group.Known[i] == 0 {
				parts = append(parts, fmt.Sprintf("%s: desconhecido (0 de %d registros com valor conhecido)",
					header, group.Records))
				continue
			}
			parts = append(parts, fmt.Sprintf("%s: %s %s (%d de %d registros com valor conhecido)",
				header, key.Currency, formatMoneyDisplay(group.Sums[i].String()), group.Known[i], group.Records))
		}
		newPageIfNeeded(10, false)
		pdf.SetFont("Helvetica", "B", 7.5)
		pdf.CellFormat(usable, 4.2, cp1252(fmt.Sprintf("%s · %s · %d registro(s)", key.Currency, direction, group.Records)),
			"", 1, "L", false, 0, "")
		pdf.SetFont("Helvetica", "", 7.5)
		pdf.MultiCell(usable, 3.8, cp1252(strings.Join(parts, "; ")+"."), "", "L", false)
	}
}

func (p *pdfWriter) columnWidths(usable float64) []float64 {
	var sum float64
	for _, index := range p.columns {
		sum += p.ds.Columns[index].PDFWidth
	}
	widths := make([]float64, len(p.columns))
	for i, index := range p.columns {
		widths[i] = p.ds.Columns[index].PDFWidth / sum * usable
	}
	return widths
}

func (p *pdfWriter) align(col column) string {
	if col.Kind == kindMoney || col.Kind == kindRate || col.Kind == kindInt {
		return "R"
	}
	return "L"
}

// fitText corta o texto (já em cp1252, um byte por caractere) para caber na largura da célula.
func fitText(pdf *fpdf.Fpdf, text string, width float64) string {
	available := width - 2
	if pdf.GetStringWidth(text) <= available {
		return text
	}
	const ellipsis = "\x85"
	for len(text) > 0 {
		text = text[:len(text)-1]
		if pdf.GetStringWidth(text+ellipsis) <= available {
			return text + ellipsis
		}
	}
	return ""
}
