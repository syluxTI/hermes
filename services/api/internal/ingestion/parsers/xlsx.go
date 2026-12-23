package parsers

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/encoding/htmlindex"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// XLSX lê planilhas Office Open XML (.xlsx e .xlsm).
//
// As planilhas são lidas em fluxo, direto do XML dentro do ZIP, e não por excelize: a leitura
// em fluxo daquela biblioteca (Rows) não expõe o tipo nem o estilo da célula, sem os quais não
// dá para distinguir data de número nem booleano de 1, e a leitura com tipo (GetCellType,
// GetCellStyle) carrega a planilha inteira na memória. A excelize é usada nos testes para
// gerar os arquivos e como referência independente.
type XLSX struct{}

// Parse implementa parsed.Parser.
func (XLSX) Parse(ctx context.Context, in parsed.Input) (*parsed.File, error) {
	return guard("XLSX", func() (*parsed.File, error) { return parseXLSX(ctx, in) })
}

var zipMagic = []byte("PK\x03\x04")

func hasZipMagic(data []byte) bool {
	return bytes.HasPrefix(data, zipMagic) || bytes.HasPrefix(data, []byte("PK\x05\x06"))
}

// xlsxPackage é o ZIP aberto, com o saldo de bytes descompactados que ainda podem ser lidos.
type xlsxPackage struct {
	files map[string]*zip.File
	left  int64
}

func zipName(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	return strings.ToLower(strings.TrimPrefix(path.Clean("/"+name), "/"))
}

func openXLSXPackage(data []byte) (*xlsxPackage, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("XLSX ilegível (%v): %w", err, parsed.ErrCorrupted)
	}
	if len(reader.File) > limits.maxZipEntries {
		return nil, fmt.Errorf("%w: ZIP com %d entradas (teto de %d)", ErrLimitExceeded, len(reader.File), limits.maxZipEntries)
	}
	pkg := &xlsxPackage{files: make(map[string]*zip.File, len(reader.File)), left: limits.maxUnzipped}
	for _, f := range reader.File {
		pkg.files[zipName(f.Name)] = f
	}
	return pkg, nil
}

func (p *xlsxPackage) has(name string) bool {
	_, ok := p.files[zipName(name)]
	return ok
}

// limitedReader desconta do saldo do pacote cada byte descompactado e recusa trecho longo
// demais sem nenhuma tag: o decodificador de XML acumula um nó de texto inteiro na memória,
// e um nó de centenas de megabytes só existe em arquivo feito para esgotá-la.
type limitedReader struct {
	src io.ReadCloser
	pkg *xlsxPackage
	run int
}

func (r *limitedReader) Read(buf []byte) (int, error) {
	if r.pkg.left <= 0 {
		return 0, fmt.Errorf("%w: o XLSX descompactado passa de %d bytes", ErrLimitExceeded, limits.maxUnzipped)
	}
	if int64(len(buf)) > r.pkg.left {
		buf = buf[:r.pkg.left]
	}
	n, err := r.src.Read(buf)
	r.pkg.left -= int64(n)
	if last := bytes.LastIndexByte(buf[:n], '<'); last >= 0 {
		r.run = n - last
	} else if r.run += n; r.run > limits.maxXMLRun {
		return n, fmt.Errorf("%w: trecho de XML com mais de %d bytes sem nenhuma tag", ErrLimitExceeded, limits.maxXMLRun)
	}
	return n, err
}

func (r *limitedReader) Close() error { return r.src.Close() }

// open abre uma parte do pacote. Devolve nil, nil quando a parte não existe.
func (p *xlsxPackage) open(name string) (io.ReadCloser, error) {
	f, ok := p.files[zipName(name)]
	if !ok {
		return nil, nil
	}
	src, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("XLSX ilegível (%s: %v): %w", name, err, parsed.ErrCorrupted)
	}
	return &limitedReader{src: src, pkg: p}, nil
}

func newXMLDecoder(r io.Reader) *xml.Decoder {
	dec := xml.NewDecoder(r)
	dec.CharsetReader = func(label string, input io.Reader) (io.Reader, error) {
		enc, err := htmlindex.Get(label)
		if err != nil {
			return nil, err
		}
		return enc.NewDecoder().Reader(input), nil
	}
	return dec
}

// xmlFailure classifica o erro de leitura de uma parte XML.
func xmlFailure(part string, err error) error {
	if errors.Is(err, ErrLimitExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("XLSX ilegível (%s: %v): %w", part, err, parsed.ErrCorrupted)
}

func attr(el xml.StartElement, local string) string {
	for _, a := range el.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

type xlsxRel struct {
	kind   string
	target string
}

// rels lê os relacionamentos de uma parte, com os destinos já resolvidos para caminho no pacote.
func (p *xlsxPackage) rels(part string) (map[string]xlsxRel, error) {
	dir, base := path.Split(part)
	name := dir + "_rels/" + base + ".rels"
	rc, err := p.open(name)
	if err != nil || rc == nil {
		return nil, err
	}
	defer rc.Close()
	out := map[string]xlsxRel{}
	dec := newXMLDecoder(rc)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, xmlFailure(name, err)
		}
		el, ok := tok.(xml.StartElement)
		if !ok || el.Name.Local != "Relationship" || strings.EqualFold(attr(el, "TargetMode"), "External") {
			continue
		}
		target := attr(el, "Target")
		if strings.HasPrefix(target, "/") {
			target = strings.TrimPrefix(target, "/")
		} else {
			target = path.Join(dir, target)
		}
		kind := attr(el, "Type")
		if cut := strings.LastIndexByte(kind, '/'); cut >= 0 {
			kind = kind[cut+1:]
		}
		out[attr(el, "Id")] = xlsxRel{kind: kind, target: target}
	}
}

type xlsxSheet struct {
	name   string
	state  string
	relID  string
	target string
	kind   string
}

type xlsxBook struct {
	date1904  bool
	sheets    []xlsxSheet
	shared    []string
	dateStyle []bool
}

func (b *xlsxBook) isDateStyle(style int) bool {
	return style >= 0 && style < len(b.dateStyle) && b.dateStyle[style]
}

func xmlBool(value string) bool {
	return value == "1" || strings.EqualFold(value, "true") || strings.EqualFold(value, "on")
}

func parseXLSX(ctx context.Context, in parsed.Input) (*parsed.File, error) {
	if len(in.Data) == 0 {
		return nil, fmt.Errorf("arquivo de zero byte: %w", parsed.ErrEmpty)
	}
	if hasOLE2Magic(in.Data) {
		// XLSX com senha é um contêiner OLE2 com o pacote cifrado dentro.
		workbook, encrypted, err := isWorkbookContainer(in.Data)
		switch {
		case err != nil:
			return nil, fmt.Errorf("arquivo ilegível (%v): %w", err, parsed.ErrCorrupted)
		case encrypted:
			return nil, fmt.Errorf("planilha XLSX protegida por senha: %w", parsed.ErrEncrypted)
		case workbook:
			return nil, fmt.Errorf("o arquivo é um XLS binário, não um XLSX: %w", parsed.ErrUnsupportedFormat)
		}
		return nil, fmt.Errorf("contêiner OLE2 sem planilha: %w", parsed.ErrUnsupportedFormat)
	}
	pkg, err := openXLSXPackage(in.Data)
	if err != nil {
		return nil, err
	}

	workbookPart := "xl/workbook.xml"
	if !pkg.has(workbookPart) {
		rootRels, err := pkg.rels("")
		if err != nil {
			return nil, err
		}
		workbookPart = ""
		for _, rel := range rootRels {
			if rel.kind == "officeDocument" {
				workbookPart = rel.target
			}
		}
		switch {
		case strings.HasSuffix(strings.ToLower(workbookPart), ".bin") || pkg.has("xl/workbook.bin"):
			return nil, fmt.Errorf("planilha binária XLSB não é suportada; salve como XLSX: %w", parsed.ErrUnsupportedFormat)
		case workbookPart == "" || !pkg.has(workbookPart):
			return nil, fmt.Errorf("o ZIP não é uma planilha XLSX (xl/workbook.xml ausente): %w", parsed.ErrUnsupportedFormat)
		}
	}

	book, err := pkg.readWorkbook(workbookPart)
	if err != nil {
		return nil, err
	}
	rels, err := pkg.rels(workbookPart)
	if err != nil {
		return nil, err
	}
	sharedPart, stylesPart := path.Join(path.Dir(workbookPart), "sharedStrings.xml"), path.Join(path.Dir(workbookPart), "styles.xml")
	for _, rel := range rels {
		switch rel.kind {
		case "sharedStrings":
			sharedPart = rel.target
		case "styles":
			stylesPart = rel.target
		}
	}
	for i := range book.sheets {
		if rel, ok := rels[book.sheets[i].relID]; ok {
			book.sheets[i].target, book.sheets[i].kind = rel.target, rel.kind
		}
	}
	if err := pkg.readStyles(stylesPart, book); err != nil {
		return nil, err
	}
	if err := pkg.readSharedStrings(ctx, sharedPart, book); err != nil {
		return nil, err
	}

	file := &parsed.File{Format: parsed.FormatXLSX, Meta: map[string]string{}}
	file.Meta["sheet_count"] = strconv.Itoa(len(book.sheets))
	file.Meta["date_system"] = "1900"
	if book.date1904 {
		file.Meta["date_system"] = "1904"
	}

	if len(book.sheets) > limits.maxSheets {
		return nil, fmt.Errorf("%w: pasta de trabalho com %d planilhas (teto de %d)", ErrLimitExceeded, len(book.sheets), limits.maxSheets)
	}
	var spent budget
	var hidden, skipped []string
	read := map[string]bool{}
	for _, sheet := range book.sheets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if sheet.kind != "worksheet" || sheet.target == "" {
			skipped = append(skipped, sheet.name)
			continue
		}
		if sheet.state == "hidden" || sheet.state == "veryhidden" {
			hidden = append(hidden, sheet.name)
			continue
		}
		if read[zipName(sheet.target)] {
			return nil, fmt.Errorf("XLSX com duas planilhas apontando para a mesma parte (%s): %w", sheet.target, parsed.ErrCorrupted)
		}
		read[zipName(sheet.target)] = true
		table, stats, err := pkg.readSheet(ctx, sheet, book, &spent)
		if err != nil {
			return nil, err
		}
		file.Warnings = append(file.Warnings, stats.warnings(sheet.name)...)
		if len(table.Rows) == 0 {
			continue
		}
		table.HeaderRow = detectHeaderRow(table.Rows)
		file.Tables = append(file.Tables, table)
	}
	if len(hidden) > 0 {
		file.Meta["hidden_sheets"] = strings.Join(hidden, "; ")
		file.Warnings = append(file.Warnings, fmt.Sprintf(
			"%d planilha(s) oculta(s) foram ignoradas: %s.", len(hidden), strings.Join(hidden, "; ")))
	}
	if len(skipped) > 0 {
		file.Meta["skipped_sheets"] = strings.Join(skipped, "; ")
		file.Warnings = append(file.Warnings, fmt.Sprintf(
			"%d folha(s) que não são planilha (gráfico, diálogo ou macro) foram ignoradas: %s.", len(skipped), strings.Join(skipped, "; ")))
	}
	if len(file.Tables) == 0 {
		return nil, fmt.Errorf("nenhuma planilha visível tem conteúdo: %w", parsed.ErrEmpty)
	}
	return file, nil
}

func (p *xlsxPackage) readWorkbook(part string) (*xlsxBook, error) {
	rc, err := p.open(part)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	book := &xlsxBook{}
	dec := newXMLDecoder(rc)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, xmlFailure(part, err)
		}
		el, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch el.Name.Local {
		case "workbookPr":
			book.date1904 = xmlBool(attr(el, "date1904"))
		case "sheet":
			sheet := xlsxSheet{name: attr(el, "name"), state: strings.ToLower(attr(el, "state"))}
			for _, a := range el.Attr {
				// r:id: o atributo "id" com namespace de relacionamentos.
				if a.Name.Local == "id" && a.Name.Space != "" {
					sheet.relID = a.Value
				}
			}
			book.sheets = append(book.sheets, sheet)
		}
	}
	if len(book.sheets) == 0 {
		return nil, fmt.Errorf("XLSX sem nenhuma planilha declarada: %w", parsed.ErrCorrupted)
	}
	return book, nil
}

// readStyles descobre quais estilos de célula formatam data ou hora.
func (p *xlsxPackage) readStyles(part string, book *xlsxBook) error {
	rc, err := p.open(part)
	if err != nil || rc == nil {
		return err
	}
	defer rc.Close()
	custom := map[int]string{}
	var styleFormats []int
	inCellXfs := false
	dec := newXMLDecoder(rc)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return xmlFailure(part, err)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "numFmt":
				if id, err := strconv.Atoi(attr(el, "numFmtId")); err == nil {
					custom[id] = attr(el, "formatCode")
				}
			case "cellXfs":
				inCellXfs = true
			case "xf":
				if inCellXfs && len(styleFormats) < 1<<20 {
					id, _ := strconv.Atoi(attr(el, "numFmtId"))
					styleFormats = append(styleFormats, id)
				}
			}
		case xml.EndElement:
			if el.Name.Local == "cellXfs" {
				inCellXfs = false
			}
		}
	}
	book.dateStyle = make([]bool, len(styleFormats))
	for i, id := range styleFormats {
		if code, ok := custom[id]; ok {
			book.dateStyle[i] = dateFormatCode(code)
		} else {
			book.dateStyle[i] = builtinDateFormat(id)
		}
	}
	return nil
}

var xlsxEscapeRe = regexp.MustCompile(`_x([0-9A-Fa-f]{4})_`)

// xlsxUnescape desfaz o escape _xHHHH_ que o formato usa para caracteres de controle.
func xlsxUnescape(s string) string {
	if !strings.Contains(s, "_x") {
		return s
	}
	return xlsxEscapeRe.ReplaceAllStringFunc(s, func(m string) string {
		code, err := strconv.ParseUint(m[2:6], 16, 32)
		if err != nil {
			return m
		}
		return string(rune(code))
	})
}

// richText junta o texto de um item de texto (<si> ou <is>) até o fechamento de end.
// O texto fonético (<rPh>) não faz parte do valor.
func richText(dec *xml.Decoder, end string) (string, error) {
	var sb strings.Builder
	inText, phonetic := false, 0
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return "", err
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "rPh":
				phonetic++
			case "t":
				inText = phonetic == 0
			}
		case xml.EndElement:
			switch el.Name.Local {
			case end:
				return sb.String(), nil
			case "rPh":
				phonetic--
			case "t":
				inText = false
			}
		case xml.CharData:
			if inText {
				sb.Write(el)
			}
		}
	}
}

// elementText devolve o texto de um elemento simples (<v>) até o fechamento dele.
func elementText(dec *xml.Decoder, end string) (string, error) {
	var sb strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return "", err
		}
		switch el := tok.(type) {
		case xml.EndElement:
			if el.Name.Local == end {
				return sb.String(), nil
			}
		case xml.CharData:
			sb.Write(el)
		}
	}
}

func (p *xlsxPackage) readSharedStrings(ctx context.Context, part string, book *xlsxBook) error {
	rc, err := p.open(part)
	if err != nil || rc == nil {
		return err
	}
	defer rc.Close()
	var size int64
	dec := newXMLDecoder(rc)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return xmlFailure(part, err)
		}
		el, ok := tok.(xml.StartElement)
		if !ok || el.Name.Local != "si" {
			continue
		}
		text, err := richText(dec, "si")
		if err != nil {
			return xmlFailure(part, err)
		}
		text = cleanCell(xlsxUnescape(text))
		size += int64(len(text)) + 16
		if size > limits.maxSharedStrings || len(book.shared) >= limits.maxCells {
			return fmt.Errorf("%w: tabela de textos do XLSX grande demais", ErrLimitExceeded)
		}
		book.shared = append(book.shared, text)
		if len(book.shared)%8192 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
	}
}

// columnNumber extrai o número da coluna (a partir de 1) de uma referência como "BC12".
func columnNumber(ref string) (int, bool) {
	col := 0
	i := 0
	for ; i < len(ref); i++ {
		c := ref[i]
		switch {
		case c >= 'A' && c <= 'Z':
			col = col*26 + int(c-'A') + 1
		case c >= 'a' && c <= 'z':
			col = col*26 + int(c-'a') + 1
		case c == '$':
			continue
		default:
			return col, col > 0
		}
		if col > 1<<24 {
			return col, true
		}
	}
	return col, col > 0
}

// cellRef extrai linha e coluna (a partir de 1) de uma referência como "$BC$12".
func cellRef(ref string) (row, col int, ok bool) {
	col, ok = columnNumber(ref)
	if !ok {
		return 0, 0, false
	}
	digits := strings.TrimLeft(ref, "$ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
	row, err := strconv.Atoi(digits)
	return row, col, err == nil && row > 0
}

func (p *xlsxPackage) readSheet(ctx context.Context, sheet xlsxSheet, book *xlsxBook, spent *budget) (parsed.Table, sheetStats, error) {
	table := parsed.Table{Name: sheet.name, HeaderRow: -1}
	var stats sheetStats
	rc, err := p.open(sheet.target)
	if err != nil {
		return table, stats, err
	}
	if rc == nil {
		return table, stats, fmt.Errorf("XLSX sem a parte %s da planilha %q: %w", sheet.target, sheet.name, parsed.ErrCorrupted)
	}
	defer rc.Close()

	var rows [][]string
	var sources []int
	var merges mergeIndex
	var current []string
	inData, inRow := false, false
	rowNum, colNum := 0, 0
	dec := newXMLDecoder(rc)
	for tokens := 0; ; tokens++ {
		if tokens%16384 == 0 {
			if err := ctx.Err(); err != nil {
				return table, stats, err
			}
		}
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return table, stats, xmlFailure(sheet.target, err)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "sheetData":
				inData = true
			case "row":
				if !inData {
					continue
				}
				inRow = true
				current = current[:0]
				colNum = 0
				if n, err := strconv.Atoi(attr(el, "r")); err == nil && n > 0 {
					rowNum = n
				} else {
					rowNum++
				}
			case "c":
				if !inRow {
					continue
				}
				if col, ok := columnNumber(attr(el, "r")); ok {
					colNum = col
				} else {
					colNum++
				}
				if colNum > limits.maxCols {
					return table, stats, fmt.Errorf("%w: planilha %q com célula além da coluna %d", ErrLimitExceeded, sheet.name, limits.maxCols)
				}
				style, _ := strconv.Atoi(attr(el, "s"))
				value, err := readXLSXCell(dec, attr(el, "t"), style, book, &stats)
				if err != nil {
					return table, stats, xmlFailure(sheet.target, err)
				}
				if value != "" {
					for len(current) < colNum {
						current = append(current, "")
					}
					current[colNum-1] = value
				}
			case "mergeCell":
				first, last, found := strings.Cut(attr(el, "ref"), ":")
				r1, c1, ok1 := cellRef(first)
				r2, c2, ok2 := cellRef(last)
				if found && ok1 && ok2 {
					merges.add(r1, r2, c1, c2)
				}
			}
		case xml.EndElement:
			switch el.Name.Local {
			case "sheetData":
				inData = false
			case "row":
				if !inRow {
					continue
				}
				inRow = false
				if len(current) == 0 {
					continue
				}
				if err := spent.row(len(rows), len(current)); err != nil {
					return table, stats, err
				}
				rows = append(rows, append([]string(nil), current...))
				sources = append(sources, rowNum)
			}
		}
	}

	// As células mescladas são declaradas depois dos dados: só a primeira de cada intervalo
	// mantém o valor.
	for i, row := range rows {
		if merges.count > 0 {
			for j, cell := range row {
				if cell != "" && merges.covered(sources[i], j+1) {
					row[j] = ""
				}
			}
		}
		if row = trimRow(row); len(row) > 0 {
			table.Rows = append(table.Rows, row)
			table.SourceRows = append(table.SourceRows, sources[i])
		}
	}
	stats.droppedMerges = merges.dropped
	return table, stats, nil
}

// readXLSXCell lê o conteúdo de um elemento <c> e devolve o texto da célula conforme o tipo.
func readXLSXCell(dec *xml.Decoder, kind string, style int, book *xlsxBook, stats *sheetStats) (string, error) {
	var value, inline string
	hasValue, hasFormula := false, false
	for done := false; !done; {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return "", err
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "v":
				if value, err = elementText(dec, "v"); err != nil {
					return "", err
				}
				hasValue = true
			case "is":
				if inline, err = richText(dec, "is"); err != nil {
					return "", err
				}
				hasValue = true
			case "f":
				hasFormula = true
				if err := dec.Skip(); err != nil {
					return "", err
				}
			default:
				if err := dec.Skip(); err != nil {
					return "", err
				}
			}
		case xml.EndElement:
			done = el.Name.Local == "c"
		}
	}
	if hasFormula && !hasValue {
		stats.uncachedFormula++
		return "", nil
	}

	switch kind {
	case "s":
		raw := strings.TrimSpace(value)
		if raw == "" {
			return "", nil
		}
		index, err := strconv.Atoi(raw)
		if err != nil || index < 0 || index >= len(book.shared) {
			stats.badStrings++
			return "", nil
		}
		return book.shared[index], nil
	case "str":
		return cleanCell(xlsxUnescape(value)), nil
	case "inlineStr":
		if inline == "" {
			inline = value
		}
		return cleanCell(xlsxUnescape(inline)), nil
	case "b":
		switch strings.TrimSpace(value) {
		case "1", "true", "TRUE":
			return "true", nil
		case "0", "false", "FALSE":
			return "false", nil
		}
		return cleanCell(value), nil
	case "e":
		if text := cleanCell(value); text != "" {
			stats.errorCells++
			return text, nil
		}
		return "", nil
	case "d":
		return isoCellDate(cleanCell(value)), nil
	}

	raw := strings.TrimSpace(value)
	if raw == "" {
		return "", nil
	}
	number, ok := numberFromText(raw)
	if !ok {
		stats.badNumbers++
		return cleanCell(value), nil
	}
	return numericCell(number, book.isDateStyle(style), book.date1904, stats), nil
}

// isoCellDate normaliza o valor de uma célula do tipo data ISO (t="d"): sem fuso, sem fração
// zerada e sem hora quando a hora é meia-noite. Texto fora do padrão é devolvido como veio.
func isoCellDate(value string) string {
	for _, layout := range []string{"2006-01-02T15:04:05.999999999Z07:00", "2006-01-02T15:04:05.999999999", "2006-01-02T15:04Z07:00", "2006-01-02T15:04", "2006-01-02"} {
		t, err := time.Parse(layout, value)
		if err != nil {
			continue
		}
		switch {
		case t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0:
			return t.Format("2006-01-02")
		case t.Nanosecond() == 0:
			return t.Format("2006-01-02T15:04:05")
		}
		return t.Format("2006-01-02T15:04:05.000")
	}
	return value
}
