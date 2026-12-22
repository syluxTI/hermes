package reports

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

// cell é um valor lido do banco. Dinheiro chega como texto decimal e nunca passa por float
// antes de ser gravado; a única conversão para float acontece na célula numérica do XLSX,
// e só quando a representação em double é exata.
type cell struct {
	Null bool
	Text string
	At   time.Time // preenchido em kindTimestamp e kindDate
}

type record struct {
	Cells     []cell
	Currency  string
	Direction string
}

// metadata é o cabeçalho de proveniência exigido de todo relatório (BR-114).
type metadata struct {
	Title       string
	ReportID    string
	Period      string
	Client      string
	Company     string
	Filters     []string
	Sources     []string
	Methodology string
	Limitations string
	Evidence    string
	GeneratedAt time.Time
	Responsible string
	Notes       string
	RowCount    int
}

// rowWriter grava um formato. Finish recebe os metadados já com as contagens finais.
type rowWriter interface {
	WriteRow(rec record) error
	Finish(meta metadata) error
}

// permanentError marca falha que repetir o job não resolve (filtro gravado inválido, PDF grande demais).
type permanentError struct{ reason string }

func (e *permanentError) Error() string { return e.reason }

func permanent(format string, args ...any) error {
	return &permanentError{reason: fmt.Sprintf(format, args...)}
}

func isPermanent(err error) (string, bool) {
	var p *permanentError
	if errors.As(err, &p) {
		return p.reason, true
	}
	return "", false
}

func newRowWriter(format string, out io.Writer, ds dataset) (rowWriter, error) {
	switch format {
	case FormatCSV:
		return newCSVWriter(out, ds)
	case FormatXLSX:
		return newXLSXWriter(out, ds)
	case FormatPDF:
		return newPDFWriter(out, ds), nil
	}
	return nil, permanent("Formato de relatório desconhecido: %s", format)
}

// display devolve o texto de uma célula para leitura humana em CSV e XLSX (rótulos traduzidos).
func labelOf(col column, c cell) string {
	if label, ok := col.Labels[c.Text]; ok {
		return label
	}
	return c.Text
}

const localTimestampNote = "Datas e horas no fuso " + txfilter.InstanceTimezone + "."

// totals acumula, por moeda e sentido, as colunas monetárias marcadas. Moedas nunca se misturam,
// e valor desconhecido não entra na soma: fica registrado quantos registros tinham o valor.
type totals struct {
	columns []int
	groups  map[totalKey]*totalGroup
}

type totalKey struct{ Currency, Direction string }

type totalGroup struct {
	Records int
	Sums    []decimal.Decimal
	Known   []int
}

func newTotals(ds dataset) *totals {
	t := &totals{groups: map[totalKey]*totalGroup{}}
	for i, col := range ds.Columns {
		if col.Total {
			t.columns = append(t.columns, i)
		}
	}
	return t
}

func (t *totals) add(rec record) error {
	if len(t.columns) == 0 || rec.Currency == "" {
		return nil
	}
	key := totalKey{Currency: rec.Currency, Direction: rec.Direction}
	group := t.groups[key]
	if group == nil {
		group = &totalGroup{Sums: make([]decimal.Decimal, len(t.columns)), Known: make([]int, len(t.columns))}
		t.groups[key] = group
	}
	group.Records++
	for i, index := range t.columns {
		c := rec.Cells[index]
		if c.Null {
			continue
		}
		value, err := decimal.NewFromString(c.Text)
		if err != nil {
			return fmt.Errorf("valor monetário ilegível na coluna %d: %w", index+1, err)
		}
		group.Sums[i] = group.Sums[i].Add(value)
		group.Known[i]++
	}
	return nil
}

func (t *totals) keys() []totalKey {
	keys := make([]totalKey, 0, len(t.groups))
	for key := range t.groups {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Currency != keys[j].Currency {
			return keys[i].Currency < keys[j].Currency
		}
		return keys[i].Direction < keys[j].Direction
	})
	return keys
}

// formatMoneyDisplay arredonda para duas casas só para exibição (BR-003). O modo é meio para longe
// do zero (decimal.Round), que para as magnitudes não negativas do núcleo equivale a meio-para-cima.
// O separador decimal é vírgula e o de milhar é ponto, no padrão brasileiro.
func formatMoneyDisplay(raw string) string {
	value, err := decimal.NewFromString(raw)
	if err != nil {
		return raw
	}
	fixed := value.StringFixed(2)
	negative := strings.HasPrefix(fixed, "-")
	fixed = strings.TrimPrefix(fixed, "-")
	whole, frac, _ := strings.Cut(fixed, ".")
	var b strings.Builder
	for i, digit := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(digit)
	}
	out := b.String() + "," + frac
	if negative {
		out = "-" + out
	}
	return out
}

// significantDigits conta os dígitos significativos de um decimal em texto.
// Até 15, o valor tem representação exata de ida e volta em double (IEEE 754, DBL_DIG).
func significantDigits(raw string) int {
	digits := strings.TrimLeft(raw, "+-")
	digits = strings.Replace(digits, ".", "", 1)
	digits = strings.TrimLeft(digits, "0")
	digits = strings.TrimRight(digits, "0")
	return len(digits)
}
