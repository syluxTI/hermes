package parsers

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// Bancos e adquirentes brasileiros exportam com frequência uma página HTML com extensão ".xls".
// O leitor extrai as tabelas dessa página como grade de texto, do mesmo jeito que um CSV:
// sem interpretar número nem data.

// looksLikeHTML diz se o texto é uma página HTML (e não um CSV que cita uma tag).
func looksLikeHTML(text string) bool {
	head := strings.TrimLeft(strings.TrimPrefix(text, "\uFEFF"), " \t\r\n")
	if !strings.HasPrefix(head, "<") {
		return false
	}
	lower := strings.ToLower(head[:min(len(head), 64<<10)])
	if strings.Contains(lower, "urn:schemas-microsoft-com:office:spreadsheet") && !strings.Contains(lower, "<html") {
		// Planilha XML do Excel 2003: tem <Table>, mas não é HTML.
		return false
	}
	return strings.Contains(lower, "<table") || strings.Contains(lower, "<html") ||
		strings.HasPrefix(lower, "<!doctype html")
}

// hasHTMLTable diz se a página tem ao menos uma tabela.
func hasHTMLTable(text string) bool {
	return strings.Contains(strings.ToLower(text), "<table")
}

type htmlTableBuilder struct {
	tables []parsed.Table
	spent  budget

	depth   int
	current *parsed.Table
	trCount int

	inRow  bool
	row    []string
	inCell bool
	cell   strings.Builder
	span   int
}

func (b *htmlTableBuilder) endCell() {
	if !b.inCell {
		return
	}
	b.inCell = false
	b.row = append(b.row, cleanCell(collapseHTMLSpace(html.UnescapeString(b.cell.String()))))
	// Célula com colspan ocupa várias colunas: o valor fica na primeira, as demais vazias.
	for i := 1; i < b.span && len(b.row) <= limits.maxCols; i++ {
		b.row = append(b.row, "")
	}
	b.cell.Reset()
}

func (b *htmlTableBuilder) endRow() error {
	b.endCell()
	if !b.inRow {
		return nil
	}
	b.inRow = false
	row := b.row
	b.row = nil
	if b.current == nil || filledCells(row) == 0 {
		return nil
	}
	if err := b.spent.row(len(b.current.Rows), len(row)); err != nil {
		return err
	}
	b.current.Rows = append(b.current.Rows, row)
	b.current.SourceRows = append(b.current.SourceRows, b.trCount)
	return nil
}

func (b *htmlTableBuilder) endTable() error {
	if err := b.endRow(); err != nil {
		return err
	}
	if b.current != nil && len(b.current.Rows) > 0 {
		b.current.Name = fmt.Sprintf("Tabela %d", len(b.tables)+1)
		b.current.HeaderRow = detectHeaderRow(b.current.Rows)
		b.tables = append(b.tables, *b.current)
	}
	b.current = nil
	return nil
}

// collapseHTMLSpace aplica a regra do HTML: sequências de espaço viram um espaço só.
// As quebras vindas de <br> (marcadas com \x01) viram quebra de linha.
func collapseHTMLSpace(s string) string {
	lines := strings.Split(s, "\x01")
	for i, line := range lines {
		lines[i] = strings.Join(strings.FieldsFunc(line, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f'
		}), " ")
	}
	return strings.Join(lines, "\n")
}

// parseHTMLTables extrai as tabelas de uma página HTML. Tabelas aninhadas são achatadas
// na tabela externa. SourceRows traz a posição do <tr> dentro da tabela, começando em 1.
func parseHTMLTables(ctx context.Context, text string, file *parsed.File) (*parsed.File, error) {
	if !hasHTMLTable(text) {
		return nil, fmt.Errorf("página HTML sem tabela: %w", parsed.ErrUnsupportedFormat)
	}
	b := &htmlTableBuilder{}
	lower := asciiLower(text)
	steps := 0
	for i := 0; i < len(text); {
		if steps++; steps%8192 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		lt := strings.IndexByte(text[i:], '<')
		if lt < 0 {
			if b.inCell {
				b.cell.WriteString(text[i:])
			}
			break
		}
		if b.inCell {
			b.cell.WriteString(text[i : i+lt])
		}
		i += lt
		if strings.HasPrefix(text[i:], "<!--") {
			end := strings.Index(text[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		gt := strings.IndexByte(text[i:], '>')
		if gt < 0 {
			break
		}
		tag := lower[i+1 : i+gt]
		i += gt + 1

		closing := strings.HasPrefix(tag, "/")
		tag = strings.TrimPrefix(tag, "/")
		name := tag
		if cut := strings.IndexAny(name, " \t\r\n/"); cut >= 0 {
			name = name[:cut]
		}
		var err error
		switch name {
		case "script", "style":
			if !closing {
				end := strings.Index(lower[i:], "</"+name)
				if end < 0 {
					i = len(text)
				} else {
					i += end
				}
			}
		case "table":
			if closing {
				if b.depth > 0 {
					b.depth--
				}
				if b.depth == 0 {
					err = b.endTable()
				}
			} else {
				if b.depth == 0 {
					b.current = &parsed.Table{}
					b.trCount = 0
				}
				b.depth++
			}
		case "tr":
			err = b.endRow()
			if !closing && b.depth > 0 {
				b.inRow = true
				b.trCount++
			}
		case "td", "th":
			b.endCell()
			if !closing && b.depth > 0 {
				if !b.inRow {
					b.inRow = true
					b.trCount++
				}
				b.inCell = true
				b.span = htmlColspan(tag)
			}
		case "br":
			if b.inCell {
				b.cell.WriteByte('\x01')
			}
		case "p", "div", "li":
			if b.inCell && b.cell.Len() > 0 {
				b.cell.WriteByte(' ')
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if err := b.endTable(); err != nil {
		return nil, err
	}
	if len(b.tables) == 0 {
		return nil, fmt.Errorf("página HTML com tabela vazia: %w", parsed.ErrEmpty)
	}
	file.Tables = b.tables
	file.Meta["container"] = "html"
	file.Meta["tables"] = strconv.Itoa(len(b.tables))
	file.Warnings = append(file.Warnings,
		"O arquivo é uma página HTML; as tabelas foram extraídas como texto, sem a formatação da página.")
	return file, nil
}

// asciiLower põe em minúsculas só as letras ASCII, preservando o comprimento em bytes
// (strings.ToLower pode mudá-lo, e os índices de text e lower precisam coincidir).
func asciiLower(s string) string {
	out := []byte(s)
	for i, c := range out {
		if c >= 'A' && c <= 'Z' {
			out[i] = c + 'a' - 'A'
		}
	}
	return string(out)
}

// htmlColspan lê o atributo colspan de uma tag já em minúsculas.
func htmlColspan(tag string) int {
	at := strings.Index(tag, "colspan")
	if at < 0 {
		return 1
	}
	rest := strings.TrimLeft(tag[at+len("colspan"):], " \t=\"'")
	end := 0
	for end < len(rest) && isDigitByte(rest[end]) {
		end++
	}
	n, err := strconv.Atoi(rest[:end])
	if err != nil || n < 1 {
		return 1
	}
	return min(n, limits.maxCols)
}
