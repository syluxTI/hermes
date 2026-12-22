package parsers

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/shopspring/decimal"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// XLS lê planilhas do Excel 97-2003 (BIFF8) e, com suporte parcial, do Excel 5/95 (BIFF5/7).
//
// A leitura é feita diretamente sobre os registros BIFF, e não por github.com/extrame/xls:
// a API pública daquela biblioteca só devolve o texto já formatado para exibição ("1,234.57"
// para 1234.567; data no padrão regional da célula), o que perderia casas decimais e
// contrariaria o contrato de parsed.Table. A biblioteca é usada nos testes como referência
// independente.
type XLS struct{}

// Parse implementa parsed.Parser.
func (XLS) Parse(ctx context.Context, in parsed.Input) (*parsed.File, error) {
	return guard("XLS", func() (*parsed.File, error) { return parseXLS(ctx, in) })
}

// Identificadores de registro BIFF usados pelo leitor.
const (
	biffBOF         = 0x0809
	biffEOF         = 0x000A
	biffFilePass    = 0x002F
	biffCodepage    = 0x0042
	biffDateMode    = 0x0022
	biffFormat      = 0x041E
	biffXF          = 0x00E0
	biffBoundSheet  = 0x0085
	biffSST         = 0x00FC
	biffContinue    = 0x003C
	biffNumber      = 0x0203
	biffRK          = 0x027E
	biffMulRK       = 0x00BD
	biffLabelSST    = 0x00FD
	biffLabel       = 0x0204
	biffRString     = 0x00D6
	biffFormula     = 0x0006
	biffString      = 0x0207
	biffBoolErr     = 0x0205
	biffMergedCells = 0x00E5

	biffVersion8 = 0x0600
	biffVersion5 = 0x0500

	biffSheetWorksheet = 0x00
	biffSubWorksheet   = 0x0010
)

type biffSheet struct {
	offset     uint32
	visibility byte
	kind       byte
	name       string
}

type biffBook struct {
	stream   []byte
	biff8    bool
	codepage uint16
	date1904 bool
	formats  map[uint16]string
	xfFormat []uint16
	sheets   []biffSheet
	sst      []string
	// sstTruncated indica tabela de textos que terminou antes do anunciado.
	sstTruncated bool
	// readSpans guarda os trechos do fluxo já lidos como planilha.
	readSpans [][2]int
}

type biffCell struct {
	row, col int
	value    string
}

// biffNext devolve o registro que começa em pos. ok falso indica fim do fluxo ou registro cortado.
func biffNext(stream []byte, pos int) (id uint16, data []byte, next int, ok bool) {
	if pos+4 > len(stream) {
		return 0, nil, pos, false
	}
	id = binary.LittleEndian.Uint16(stream[pos:])
	size := int(binary.LittleEndian.Uint16(stream[pos+2:]))
	if pos+4+size > len(stream) {
		return 0, nil, pos, false
	}
	return id, stream[pos+4 : pos+4+size], pos + 4 + size, true
}

func parseXLS(ctx context.Context, in parsed.Input) (*parsed.File, error) {
	if len(in.Data) == 0 {
		return nil, fmt.Errorf("arquivo de zero byte: %w", parsed.ErrEmpty)
	}
	if !hasOLE2Magic(in.Data) {
		return nil, fmt.Errorf("o arquivo não é um XLS binário (assinatura OLE2 ausente): %w", parsed.ErrUnsupportedFormat)
	}
	container, err := openCFB(in.Data)
	if err != nil {
		return nil, fmt.Errorf("XLS ilegível (%v): %w", err, parsed.ErrCorrupted)
	}
	entry := container.rootStream("Workbook", "Book")
	if entry == nil {
		if container.rootStream("EncryptedPackage") != nil {
			return nil, fmt.Errorf("planilha protegida por senha: %w", parsed.ErrEncrypted)
		}
		return nil, fmt.Errorf("o contêiner OLE2 não tem planilha (fluxo Workbook ausente): %w", parsed.ErrUnsupportedFormat)
	}
	stream, err := container.read(entry)
	if err != nil {
		return nil, fmt.Errorf("XLS ilegível (%v): %w", err, parsed.ErrCorrupted)
	}

	book := &biffBook{stream: stream, formats: map[uint16]string{}}
	if err := book.readGlobals(); err != nil {
		return nil, err
	}

	file := &parsed.File{Format: parsed.FormatXLS, Meta: map[string]string{}}
	file.Meta["biff_version"] = "8"
	if !book.biff8 {
		file.Meta["biff_version"] = "5"
		file.Warnings = append(file.Warnings,
			"Planilha no formato antigo do Excel 5/95 (BIFF5): o suporte é parcial; confira o conteúdo lido.")
	}
	file.Meta["date_system"] = "1900"
	if book.date1904 {
		file.Meta["date_system"] = "1904"
	}
	if book.codepage != 0 {
		file.Meta["codepage"] = strconv.Itoa(int(book.codepage))
	}
	if book.sstTruncated {
		file.Warnings = append(file.Warnings,
			"A tabela de textos da planilha termina antes do anunciado; células de texto podem ter ficado vazias.")
	}
	file.Meta["sheet_count"] = strconv.Itoa(len(book.sheets))

	if len(book.sheets) > limits.maxSheets {
		return nil, fmt.Errorf("%w: pasta de trabalho com %d planilhas (teto de %d)", ErrLimitExceeded, len(book.sheets), limits.maxSheets)
	}
	var spent budget
	var hidden, skipped []string
	for _, sheet := range book.sheets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if sheet.kind != biffSheetWorksheet {
			skipped = append(skipped, sheet.name)
			continue
		}
		if sheet.visibility != 0 {
			hidden = append(hidden, sheet.name)
			continue
		}
		table, stats, err := book.readSheet(ctx, sheet, &spent)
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
			"%d folha(s) que não são planilha (gráfico ou macro) foram ignoradas: %s.", len(skipped), strings.Join(skipped, "; ")))
	}
	if len(file.Tables) == 0 {
		return nil, fmt.Errorf("nenhuma planilha visível tem conteúdo: %w", parsed.ErrEmpty)
	}
	return file, nil
}

// readGlobals lê o trecho inicial do fluxo: formatos, estilos, nomes das planilhas e textos.
func (b *biffBook) readGlobals() error {
	id, data, pos, ok := biffNext(b.stream, 0)
	if !ok {
		return fmt.Errorf("XLS sem registro inicial: %w", parsed.ErrCorrupted)
	}
	if id != biffBOF {
		if id == 0x0009 || id == 0x0209 || id == 0x0409 {
			return fmt.Errorf("planilha de versão anterior ao Excel 5 (BIFF2 a BIFF4): %w", parsed.ErrUnsupportedFormat)
		}
		return fmt.Errorf("XLS sem registro inicial BOF: %w", parsed.ErrCorrupted)
	}
	if len(data) < 4 {
		return fmt.Errorf("XLS com registro BOF incompleto: %w", parsed.ErrCorrupted)
	}
	switch version := binary.LittleEndian.Uint16(data); {
	case version >= biffVersion8:
		b.biff8 = true
	case version == biffVersion5:
	default:
		return fmt.Errorf("versão de XLS não suportada (BIFF 0x%04X): %w", version, parsed.ErrUnsupportedFormat)
	}

	for {
		var id uint16
		var data []byte
		id, data, pos, ok = biffNext(b.stream, pos)
		if !ok {
			return fmt.Errorf("XLS truncado antes do fim do cabeçalho da pasta de trabalho: %w", parsed.ErrCorrupted)
		}
		switch id {
		case biffEOF:
			return nil
		case biffFilePass:
			return fmt.Errorf("planilha XLS protegida por senha: %w", parsed.ErrEncrypted)
		case biffCodepage:
			if len(data) >= 2 {
				b.codepage = binary.LittleEndian.Uint16(data)
			}
		case biffDateMode:
			b.date1904 = len(data) >= 2 && binary.LittleEndian.Uint16(data) == 1
		case biffFormat:
			if len(data) < 3 {
				continue
			}
			index := binary.LittleEndian.Uint16(data)
			var code string
			if b.biff8 {
				code, _, _ = biffUnicode(data, 4, int(binary.LittleEndian.Uint16(data[2:])))
			} else {
				code = b.byteString(data[3:], int(data[2]))
			}
			b.formats[index] = code
		case biffXF:
			if len(data) >= 4 {
				b.xfFormat = append(b.xfFormat, binary.LittleEndian.Uint16(data[2:]))
			}
		case biffBoundSheet:
			if len(data) < 7 {
				continue
			}
			sheet := biffSheet{
				offset:     binary.LittleEndian.Uint32(data),
				visibility: data[4] & 0x03,
				kind:       data[5],
			}
			if b.biff8 {
				sheet.name, _, _ = biffUnicode(data, 7, int(data[6]))
			} else {
				sheet.name = b.byteString(data[7:], int(data[6]))
			}
			b.sheets = append(b.sheets, sheet)
		case biffSST:
			segments := [][]byte{data}
			for {
				nextID, nextData, nextPos, ok := biffNext(b.stream, pos)
				if !ok || nextID != biffContinue {
					break
				}
				segments = append(segments, nextData)
				pos = nextPos
			}
			b.sst, b.sstTruncated = readSST(segments)
		}
	}
}

// byteString decodifica um texto de 8 bits do BIFF5 pela página de código da pasta.
func (b *biffBook) byteString(data []byte, n int) string {
	if n > len(data) {
		n = len(data)
	}
	if n <= 0 {
		return ""
	}
	out, err := codepageEncoding(b.codepage).NewDecoder().Bytes(data[:n])
	if err != nil {
		return decodeWin1252(data[:n])
	}
	return string(out)
}

func codepageEncoding(codepage uint16) encoding.Encoding {
	switch codepage {
	case 437:
		return charmap.CodePage437
	case 850:
		return charmap.CodePage850
	case 860:
		return charmap.CodePage860
	case 1250:
		return charmap.Windows1250
	case 1251:
		return charmap.Windows1251
	case 10000, 32768:
		return charmap.Macintosh
	}
	return charmap.Windows1252
}

// biffUnicode lê um texto BIFF8 de cch caracteres cujo byte de opções está em data[off].
// Devolve o texto e a posição seguinte; ok falso quando o registro termina antes.
func biffUnicode(data []byte, off, cch int) (text string, next int, ok bool) {
	if off >= len(data) {
		return "", off, cch == 0
	}
	flags := data[off]
	off++
	runs, ext := 0, 0
	if flags&0x08 != 0 {
		if off+2 > len(data) {
			return "", off, false
		}
		runs = int(binary.LittleEndian.Uint16(data[off:]))
		off += 2
	}
	if flags&0x04 != 0 {
		if off+4 > len(data) {
			return "", off, false
		}
		ext = int(binary.LittleEndian.Uint32(data[off:]))
		off += 4
	}
	if flags&0x01 != 0 {
		if off+2*cch > len(data) {
			cch = (len(data) - off) / 2
			ok = false
		} else {
			ok = true
		}
		units := make([]uint16, cch)
		for i := range units {
			units[i] = binary.LittleEndian.Uint16(data[off+2*i:])
		}
		text = string(utf16.Decode(units))
		off += 2 * cch
	} else {
		if off+cch > len(data) {
			cch = len(data) - off
			ok = false
		} else {
			ok = true
		}
		text = latin1(data[off : off+cch])
		off += cch
	}
	return text, off + 4*runs + ext, ok
}

// latin1 converte o texto "comprimido" do BIFF8: cada byte é o code point de mesmo valor.
func latin1(data []byte) string {
	runes := make([]rune, len(data))
	for i, c := range data {
		runes[i] = rune(c)
	}
	return string(runes)
}

// sstReader percorre a tabela de textos compartilhados, que se estende por registros CONTINUE.
type sstReader struct {
	segments [][]byte
	seg, off int
}

func (r *sstReader) remaining() int { return len(r.segments[r.seg]) - r.off }

// advance passa ao segmento seguinte. Devolve falso quando não há mais dados.
func (r *sstReader) advance() bool {
	for r.seg+1 < len(r.segments) {
		r.seg++
		r.off = 0
		if len(r.segments[r.seg]) > 0 {
			return true
		}
	}
	return false
}

// bytes lê n bytes que podem atravessar segmentos (cabeçalhos, formatação, dados fonéticos).
func (r *sstReader) bytes(n int) ([]byte, bool) {
	out := make([]byte, 0, min(n, 64))
	for n > 0 {
		if r.remaining() == 0 && !r.advance() {
			return out, false
		}
		take := min(n, r.remaining())
		out = append(out, r.segments[r.seg][r.off:r.off+take]...)
		r.off += take
		n -= take
	}
	return out, true
}

func (r *sstReader) skip(n int) bool {
	for n > 0 {
		if r.remaining() == 0 && !r.advance() {
			return false
		}
		take := min(n, r.remaining())
		r.off += take
		n -= take
	}
	return true
}

// chars lê cch caracteres. Quando o texto atravessa um CONTINUE, o novo segmento começa com
// um byte de opções que pode trocar a largura dos caracteres dali em diante.
func (r *sstReader) chars(cch int, wide bool) (string, bool) {
	units := make([]uint16, 0, min(cch, 1024))
	for cch > 0 {
		if r.remaining() == 0 {
			if !r.advance() {
				return string(utf16.Decode(units)), false
			}
			wide = r.segments[r.seg][0]&0x01 != 0
			r.off = 1
			continue
		}
		if wide {
			if r.remaining() < 2 {
				// Um caractere de dois bytes não é partido entre registros: sobra é lixo.
				r.off = len(r.segments[r.seg])
				continue
			}
			take := min(cch, r.remaining()/2)
			segment := r.segments[r.seg]
			for i := 0; i < take; i++ {
				units = append(units, binary.LittleEndian.Uint16(segment[r.off+2*i:]))
			}
			r.off += 2 * take
			cch -= take
		} else {
			take := min(cch, r.remaining())
			for _, c := range r.segments[r.seg][r.off : r.off+take] {
				units = append(units, uint16(c))
			}
			r.off += take
			cch -= take
		}
	}
	return string(utf16.Decode(units)), true
}

// readSST lê a tabela de textos compartilhados. truncated indica que os dados acabaram antes
// da quantidade anunciada; os textos lidos até ali são devolvidos.
func readSST(segments [][]byte) (strs []string, truncated bool) {
	r := &sstReader{segments: segments}
	head, ok := r.bytes(8)
	if !ok {
		return nil, true
	}
	unique := int(binary.LittleEndian.Uint32(head[4:]))
	total := 0
	for _, segment := range segments {
		total += len(segment)
	}
	// Cada texto ocupa ao menos três bytes: a contagem não pode passar do que cabe nos dados.
	if unique > total/3 {
		unique = total / 3
		truncated = true
	}
	strs = make([]string, 0, unique)
	for i := 0; i < unique; i++ {
		// O cabeçalho de um texto nunca é partido: se não cabe, começa no próximo segmento.
		if r.remaining() < 3 && !r.advance() {
			return strs, true
		}
		head, ok := r.bytes(3)
		if !ok {
			return strs, true
		}
		cch := int(binary.LittleEndian.Uint16(head))
		flags := head[2]
		runs, ext := 0, 0
		if flags&0x08 != 0 {
			raw, ok := r.bytes(2)
			if !ok {
				return strs, true
			}
			runs = int(binary.LittleEndian.Uint16(raw))
		}
		if flags&0x04 != 0 {
			raw, ok := r.bytes(4)
			if !ok {
				return strs, true
			}
			ext = int(binary.LittleEndian.Uint32(raw))
		}
		text, ok := r.chars(cch, flags&0x01 != 0)
		strs = append(strs, text)
		if !ok || !r.skip(4*runs) || !r.skip(ext) {
			return strs, i+1 < unique
		}
	}
	return strs, truncated
}

// isDateXF diz se o estilo de índice xf formata a célula como data ou hora.
func (b *biffBook) isDateXF(xf int) bool {
	if xf < 0 || xf >= len(b.xfFormat) {
		return false
	}
	format := b.xfFormat[xf]
	if code, custom := b.formats[format]; custom {
		return dateFormatCode(code)
	}
	return builtinDateFormat(int(format))
}

func (b *biffBook) number(value decimal.Decimal, xf int, stats *sheetStats) string {
	return numericCell(value, b.isDateXF(xf), b.date1904, stats)
}

// rkDecimal decodifica um número RK: inteiro de 30 bits ou os 30 bits altos de um double,
// opcionalmente dividido por 100. A divisão é feita em decimal, sem erro de ponto flutuante.
func rkDecimal(rk uint32) (decimal.Decimal, bool) {
	var value decimal.Decimal
	if rk&0x02 != 0 {
		value = decimal.NewFromInt(int64(int32(rk) >> 2))
	} else {
		f := math.Float64frombits(uint64(rk&0xFFFFFFFC) << 32)
		var ok bool
		if value, ok = numberFromFloat(f); !ok {
			return value, false
		}
	}
	if rk&0x01 != 0 {
		value = roundSignificant(value.Shift(-2))
	}
	return value, true
}

// readSheet lê as células de uma planilha a partir da posição registrada em BOUNDSHEET.
func (b *biffBook) readSheet(ctx context.Context, sheet biffSheet, spent *budget) (parsed.Table, sheetStats, error) {
	table := parsed.Table{Name: sheet.name, HeaderRow: -1}
	var stats sheetStats
	truncated := func() error {
		return fmt.Errorf("XLS truncado no meio da planilha %q: %w", sheet.name, parsed.ErrCorrupted)
	}

	// Duas planilhas não ocupam o mesmo trecho do fluxo. Sem esta checagem, um arquivo
	// montado com milhares de nomes apontando para a mesma planilha a faria ser relida
	// a cada nome.
	for _, span := range b.readSpans {
		if int(sheet.offset) >= span[0] && int(sheet.offset) < span[1] {
			return table, stats, fmt.Errorf("XLS com planilhas sobrepostas (%q): %w", sheet.name, parsed.ErrCorrupted)
		}
	}
	id, data, pos, ok := biffNext(b.stream, int(sheet.offset))
	if !ok || id != biffBOF {
		return table, stats, truncated()
	}
	defer func() { b.readSpans = append(b.readSpans, [2]int{int(sheet.offset), pos}) }()
	if len(data) >= 4 && binary.LittleEndian.Uint16(data[2:]) != biffSubWorksheet {
		// Folha de gráfico ou de macro registrada como planilha: não tem células.
		return table, stats, nil
	}

	var cells []biffCell
	var merges mergeIndex
	put := func(row, col int, value string) {
		if value = cleanCell(value); value != "" {
			cells = append(cells, biffCell{row: row, col: col, value: value})
		}
	}
	// pending é a célula de fórmula cujo resultado em texto vem no registro STRING seguinte.
	pending := -1
	var pendingRow, pendingCol int
	le := binary.LittleEndian
	depth := 1
	for records := 0; depth > 0; records++ {
		if records%8192 == 0 {
			if err := ctx.Err(); err != nil {
				return table, stats, err
			}
		}
		id, data, pos, ok = biffNext(b.stream, pos)
		if !ok {
			return table, stats, truncated()
		}
		switch id {
		case biffBOF:
			depth++ // gráfico embutido: subfluxo próprio
			continue
		case biffEOF:
			depth--
			continue
		}
		if depth > 1 {
			continue
		}
		if len(cells) > limits.maxCells {
			return table, stats, fmt.Errorf("%w: mais de %d células no arquivo", ErrLimitExceeded, limits.maxCells)
		}
		var row, col, xf int
		if len(data) >= 6 {
			row, col, xf = int(le.Uint16(data)), int(le.Uint16(data[2:])), int(le.Uint16(data[4:]))
		}
		switch id {
		case biffNumber:
			if len(data) < 14 {
				continue
			}
			if value, ok := numberFromFloat(math.Float64frombits(le.Uint64(data[6:]))); ok {
				put(row, col, b.number(value, xf, &stats))
			} else {
				stats.badNumbers++
			}
		case biffRK:
			if len(data) < 10 {
				continue
			}
			if value, ok := rkDecimal(le.Uint32(data[6:])); ok {
				put(row, col, b.number(value, xf, &stats))
			}
		case biffMulRK:
			// linha, primeira coluna, pares (xf, rk), última coluna
			for off := 4; off+6 <= len(data)-2; off += 6 {
				if value, ok := rkDecimal(le.Uint32(data[off+2:])); ok {
					put(row, col, b.number(value, int(le.Uint16(data[off:])), &stats))
				}
				col++
			}
		case biffLabelSST:
			if len(data) < 10 {
				continue
			}
			if index := int(le.Uint32(data[6:])); index < len(b.sst) {
				put(row, col, b.sst[index])
			} else {
				stats.badStrings++
			}
		case biffLabel, biffRString:
			if len(data) < 8 {
				continue
			}
			n := int(le.Uint16(data[6:]))
			if b.biff8 {
				text, _, _ := biffUnicode(data, 8, n)
				put(row, col, text)
			} else {
				put(row, col, b.byteString(data[8:], n))
			}
		case biffBoolErr:
			if len(data) < 8 {
				continue
			}
			put(row, col, boolErrText(data[6], data[7] != 0, &stats))
		case biffFormula:
			if len(data) < 14 {
				continue
			}
			pending = -1
			stats.formulas++
			result := data[6:14]
			if result[6] != 0xFF || result[7] != 0xFF {
				if value, ok := numberFromFloat(math.Float64frombits(le.Uint64(result))); ok {
					put(row, col, b.number(value, xf, &stats))
				} else {
					stats.badNumbers++
				}
				continue
			}
			switch result[0] {
			case 0: // texto: vem no registro STRING a seguir
				pending, pendingRow, pendingCol = len(cells), row, col
			case 1:
				put(row, col, boolErrText(result[2], false, &stats))
			case 2:
				put(row, col, boolErrText(result[2], true, &stats))
			default:
				stats.emptyFormulas++
			}
		case biffString:
			if pending < 0 || len(data) < 2 {
				continue
			}
			n := int(le.Uint16(data))
			if b.biff8 {
				text, _, _ := biffUnicode(data, 2, n)
				put(pendingRow, pendingCol, text)
			} else {
				put(pendingRow, pendingCol, b.byteString(data[2:], n))
			}
			pending = -1
		case biffMergedCells:
			if len(data) < 2 {
				continue
			}
			count := int(le.Uint16(data))
			for i := 0; i < count && 2+8*i+8 <= len(data); i++ {
				r := data[2+8*i:]
				merges.add(int(le.Uint16(r)), int(le.Uint16(r[2:])), int(le.Uint16(r[4:])), int(le.Uint16(r[6:])))
			}
		}
	}

	rows, sources, err := buildGrid(cells, &merges, spent)
	if err != nil {
		return table, stats, err
	}
	stats.droppedMerges = merges.dropped
	table.Rows, table.SourceRows = rows, sources
	return table, stats, nil
}

// boolErrText devolve o texto de uma célula booleana ou de erro.
func boolErrText(value byte, isError bool, stats *sheetStats) string {
	if isError {
		stats.errorCells++
		if text, ok := excelErrors[value]; ok {
			return text
		}
		return "#ERR"
	}
	if value != 0 {
		return "true"
	}
	return "false"
}

// buildGrid monta as linhas a partir das células esparsas (linha e coluna começando em zero).
// Em intervalo mesclado só a primeira célula mantém valor. Linhas sem célula preenchida não
// são criadas; SourceRows traz o número da linha na planilha, começando em 1.
func buildGrid(cells []biffCell, merges *mergeIndex, spent *budget) ([][]string, []int, error) {
	if len(cells) == 0 {
		return nil, nil, nil
	}
	if merges.count > 0 {
		kept := cells[:0]
		for _, cell := range cells {
			if !merges.covered(cell.row, cell.col) {
				kept = append(kept, cell)
			}
		}
		cells = kept
	}
	sort.SliceStable(cells, func(i, j int) bool {
		if cells[i].row != cells[j].row {
			return cells[i].row < cells[j].row
		}
		return cells[i].col < cells[j].col
	})
	var rows [][]string
	var sources []int
	for start := 0; start < len(cells); {
		end := start
		for end < len(cells) && cells[end].row == cells[start].row {
			end++
		}
		width := cells[end-1].col + 1
		if err := spent.row(len(rows), width); err != nil {
			return nil, nil, err
		}
		row := make([]string, width)
		for _, cell := range cells[start:end] {
			row[cell.col] = cell.value
		}
		rows = append(rows, row)
		sources = append(sources, cells[start].row+1)
		start = end
	}
	return rows, sources, nil
}

// isWorkbookContainer diz se o contêiner OLE2 guarda uma pasta de trabalho do Excel.
func isWorkbookContainer(data []byte) (workbook, encryptedPackage bool, err error) {
	container, err := openCFB(data)
	if err != nil {
		return false, false, err
	}
	return container.rootStream("Workbook", "Book") != nil, container.rootStream("EncryptedPackage") != nil, nil
}
