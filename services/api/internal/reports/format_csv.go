package reports

import (
	"encoding/csv"
	"io"
	"time"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

// csvWriter grava CSV em UTF-8 com BOM, separador vírgula e quebra de linha CRLF (RFC 4180).
// Decimais saem com ponto e as casas do banco (seis para dinheiro); instantes em ISO 8601 com o
// deslocamento do fuso da instância; valor desconhecido é célula vazia, nunca zero.
type csvWriter struct {
	w   *csv.Writer
	ds  dataset
	loc *time.Location
	buf []string
}

func newCSVWriter(out io.Writer, ds dataset) (*csvWriter, error) {
	if _, err := out.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return nil, err
	}
	w := csv.NewWriter(out)
	w.UseCRLF = true
	header := make([]string, len(ds.Columns))
	for i, col := range ds.Columns {
		header[i] = col.Header
	}
	if err := w.Write(header); err != nil {
		return nil, err
	}
	return &csvWriter{w: w, ds: ds, loc: txfilter.Location(), buf: make([]string, len(ds.Columns))}, nil
}

func (c *csvWriter) WriteRow(rec record) error {
	for i, col := range c.ds.Columns {
		value := rec.Cells[i]
		switch {
		case value.Null:
			c.buf[i] = ""
		case col.Kind == kindTimestamp:
			c.buf[i] = value.At.In(c.loc).Format(time.RFC3339Nano)
		case col.Kind == kindLabel:
			c.buf[i] = labelOf(col, value)
		case col.Kind == kindText:
			c.buf[i] = neutralizeFormula(value.Text)
		default:
			c.buf[i] = value.Text
		}
	}
	return c.w.Write(c.buf)
}

func (c *csvWriter) Finish(metadata) error {
	c.w.Flush()
	return c.w.Error()
}

// neutralizeFormula impede que um texto vindo do dado seja interpretado como fórmula ao abrir o CSV
// numa planilha. Só é aplicado às colunas de texto livre: as numéricas são geradas aqui e um valor
// negativo legítimo não pode ganhar prefixo.
func neutralizeFormula(text string) string {
	if text == "" {
		return text
	}
	switch text[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + text
	}
	return text
}
