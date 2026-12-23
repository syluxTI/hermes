package reports

import (
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

const (
	sheetData     = "Dados"
	sheetMetadata = "Metadados"

	// maxExactDigits é o limite de dígitos significativos com representação exata em double.
	maxExactDigits = 15
)

// xlsxWriter grava a planilha em streaming: as linhas vão para o disco conforme chegam.
type xlsxWriter struct {
	out  io.Writer
	file *excelize.File
	sw   *excelize.StreamWriter
	ds   dataset
	loc  *time.Location
	row  int
	buf  []interface{}

	moneyStyle, rateStyle, timestampStyle, dateStyle, headerStyle int
	moneyAsText                                                   int
}

func newXLSXWriter(out io.Writer, ds dataset) (*xlsxWriter, error) {
	file := excelize.NewFile()
	if err := file.SetSheetName("Sheet1", sheetData); err != nil {
		return nil, err
	}
	x := &xlsxWriter{out: out, file: file, ds: ds, loc: txfilter.Location(), row: 1,
		buf: make([]interface{}, len(ds.Columns))}

	style := func(format string) (int, error) {
		return file.NewStyle(&excelize.Style{CustomNumFmt: &format})
	}
	var err error
	if x.moneyStyle, err = style("#,##0.00####"); err != nil {
		return nil, err
	}
	if x.rateStyle, err = style("0.00######"); err != nil {
		return nil, err
	}
	if x.timestampStyle, err = style("dd/mm/yyyy hh:mm:ss"); err != nil {
		return nil, err
	}
	if x.dateStyle, err = style("dd/mm/yyyy"); err != nil {
		return nil, err
	}
	if x.headerStyle, err = file.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}}); err != nil {
		return nil, err
	}

	if x.sw, err = file.NewStreamWriter(sheetData); err != nil {
		return nil, err
	}
	for i, col := range ds.Columns {
		width := col.Width
		if width <= 0 {
			width = 18
		}
		if err := x.sw.SetColWidth(i+1, i+1, width); err != nil {
			return nil, err
		}
	}
	if err := x.sw.SetPanes(&excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"}); err != nil {
		return nil, err
	}
	header := make([]interface{}, len(ds.Columns))
	for i, col := range ds.Columns {
		header[i] = excelize.Cell{StyleID: x.headerStyle, Value: col.Header}
	}
	if err := x.sw.SetRow("A1", header); err != nil {
		return nil, err
	}
	return x, nil
}

func (x *xlsxWriter) WriteRow(rec record) error {
	for i, col := range x.ds.Columns {
		value := rec.Cells[i]
		switch {
		case value.Null:
			x.buf[i] = nil
		case col.Kind == kindMoney || col.Kind == kindRate:
			x.buf[i] = x.numberCell(col, value.Text)
		case col.Kind == kindInt:
			if n, err := strconv.ParseInt(value.Text, 10, 64); err == nil {
				x.buf[i] = n
			} else {
				x.buf[i] = value.Text
			}
		case col.Kind == kindTimestamp:
			// O Excel não tem fuso: grava-se o horário de parede do fuso da instância.
			x.buf[i] = excelize.Cell{StyleID: x.timestampStyle, Value: wallClock(value.At.In(x.loc))}
		case col.Kind == kindDate:
			x.buf[i] = excelize.Cell{StyleID: x.dateStyle, Value: value.At}
		case col.Kind == kindLabel:
			x.buf[i] = labelOf(col, value)
		default:
			x.buf[i] = value.Text
		}
	}
	x.row++
	return x.sw.SetRow("A"+strconv.Itoa(x.row), x.buf)
}

// numberCell grava o decimal como número só quando o double o representa exatamente; acima de
// 15 dígitos significativos vai como texto, para não perder precisão em silêncio.
func (x *xlsxWriter) numberCell(col column, raw string) interface{} {
	if significantDigits(raw) <= maxExactDigits {
		if number, err := strconv.ParseFloat(raw, 64); err == nil {
			style := x.moneyStyle
			if col.Kind == kindRate {
				style = x.rateStyle
			}
			return excelize.Cell{StyleID: style, Value: number}
		}
	}
	x.moneyAsText++
	return raw
}

func wallClock(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}

func (x *xlsxWriter) Finish(meta metadata) error {
	defer x.file.Close()
	if err := x.sw.Flush(); err != nil {
		return err
	}
	if _, err := x.file.NewSheet(sheetMetadata); err != nil {
		return err
	}
	sw, err := x.file.NewStreamWriter(sheetMetadata)
	if err != nil {
		return err
	}
	if err := sw.SetColWidth(1, 1, 26); err != nil {
		return err
	}
	if err := sw.SetColWidth(2, 2, 120); err != nil {
		return err
	}
	line := 0
	put := func(label, value string) error {
		line++
		return sw.SetRow("A"+strconv.Itoa(line), []interface{}{
			excelize.Cell{StyleID: x.headerStyle, Value: label}, value})
	}
	for _, entry := range metadataLines(meta) {
		if err := put(entry[0], entry[1]); err != nil {
			return err
		}
	}
	if err := put("Datas e horas", localTimestampNote+" A planilha grava o horário local, sem deslocamento."); err != nil {
		return err
	}
	precision := "Todos os valores monetários estão em células numéricas com representação exata."
	if x.moneyAsText > 0 {
		precision = fmt.Sprintf("%d célula(s) de valor estão gravadas como texto para preservar a precisão: "+
			"têm mais de %d dígitos significativos e não cabem exatamente em número de planilha. "+
			"As demais são numéricas.", x.moneyAsText, maxExactDigits)
	}
	if err := put("Precisão dos valores", precision); err != nil {
		return err
	}
	if err := sw.Flush(); err != nil {
		return err
	}
	x.file.SetActiveSheet(0)
	return x.file.Write(x.out)
}

// metadataLines devolve os metadados do relatório como pares rótulo/valor, na ordem de exibição.
func metadataLines(meta metadata) [][2]string {
	lines := [][2]string{
		{"Relatório", meta.Title},
		{"Identificador", meta.ReportID},
		{"Período", meta.Period},
		{"Cliente", meta.Client},
	}
	if meta.Company != "" {
		lines = append(lines, [2]string{"Empresa", meta.Company})
	}
	for i, filter := range meta.Filters {
		label := ""
		if i == 0 {
			label = "Filtros aplicados"
		}
		lines = append(lines, [2]string{label, filter})
	}
	for i, source := range meta.Sources {
		label := ""
		if i == 0 {
			label = "Fontes"
		}
		lines = append(lines, [2]string{label, source})
	}
	notes := meta.Notes
	if notes == "" {
		notes = "Nenhuma observação informada."
	}
	return append(lines,
		[2]string{"Metodologia", meta.Methodology},
		[2]string{"Limitações", meta.Limitations},
		[2]string{"Evidências", meta.Evidence},
		[2]string{"Data de geração", meta.GeneratedAt.In(txfilter.Location()).Format("02/01/2006 15:04:05") + " (" + txfilter.InstanceTimezone + ")"},
		[2]string{"Responsável", meta.Responsible},
		[2]string{"Total de linhas", strconv.Itoa(meta.RowCount)},
		[2]string{"Observações", notes},
	)
}
