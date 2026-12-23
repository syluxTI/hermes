// Package pdfocr lê PDF para a ingestão: extrai o texto com posição, reconstrói tabelas
// (o caso principal é extrato bancário) e, para página digitalizada, recorre a um motor de
// OCR atrás de parsed.OCREngine (ADR-009).
//
// O leitor não interpreta significado financeiro nem converte número ou data: entrega as
// células como estão no documento. Todo arquivo que dependeu de OCR sai com File.OCR
// preenchido, que é o que aciona a conferência humana obrigatória (BR-014).
package pdfocr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/ledongthuc/pdf"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// Options configura o leitor de PDF.
type Options struct {
	// MaxPages é o teto de páginas do documento. Padrão: 500.
	MaxPages int
	// MaxTextBytes é o teto do texto extraído, somadas todas as páginas. Padrão: 16 MiB.
	MaxTextBytes int
	// MinPageChars é o mínimo de letras e dígitos para uma página ser tratada como página
	// com camada de texto. Abaixo disso, havendo imagem ou desenho, ela é digitalizada. Padrão: 12.
	MinPageChars int
}

// ErrLimit indica PDF acima dos tetos de leitura.
var ErrLimit = errors.New("PDF acima do limite de leitura")

// EmbeddedLayerEngine identifica, em File.OCR.Engine, texto vindo da camada invisível que um
// digitalizador gravou sobre a imagem: é resultado de OCR de terceiros, de confiança desconhecida.
const EmbeddedLayerEngine = "camada de texto embutida"

var (
	errUnreadablePage = errors.New("conteúdo de página ilegível")
	errPageTooLarge   = errors.New("página com conteúdo demais")
)

// PDF implementa parsed.Parser para arquivos PDF.
type PDF struct {
	ocr  parsed.OCREngine
	opts Options
}

// NewPDF cria o leitor. ocr pode ser nil: nesse caso documento digitalizado resulta em
// parsed.ErrOCRUnavailable.
func NewPDF(ocr parsed.OCREngine, opts Options) *PDF {
	if opts.MaxPages <= 0 {
		opts.MaxPages = 500
	}
	if opts.MaxTextBytes <= 0 {
		opts.MaxTextBytes = 16 << 20
	}
	if opts.MinPageChars <= 0 {
		opts.MinPageChars = 12
	}
	return &PDF{ocr: ocr, opts: opts}
}

// Parse lê o PDF. Os erros embrulham as sentinelas de parsed (ErrCorrupted, ErrEncrypted,
// ErrEmpty, ErrOCRUnavailable), ErrLimit, ou o erro do contexto quando cancelado.
func (p *PDF) Parse(ctx context.Context, in parsed.Input) (*parsed.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type result struct {
		file *parsed.File
		err  error
	}
	// A biblioteca de PDF não conhece contexto e pode entrar em panic com arquivo malformado.
	// A leitura roda à parte: o cancelamento devolve o controle na hora e o panic vira erro.
	done := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- result{err: fmt.Errorf("%w: estrutura interna do PDF inválida", parsed.ErrCorrupted)}
			}
		}()
		file, err := p.parse(ctx, in.Data)
		done <- result{file: file, err: err}
	}()
	select {
	case r := <-done:
		return r.file, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// pageKind classifica a origem do texto de uma página.
type pageKind int

const (
	kindText pageKind = iota
	// kindBlank é página sem texto nem imagem.
	kindBlank
	// kindScanned é página sem camada de texto aproveitável.
	kindScanned
	// kindEmbedded é página digitalizada com camada de texto invisível de OCR de terceiros.
	kindEmbedded
)

type pageState struct {
	number  int
	kind    pageKind
	content *pageContent
	area    float64
	lines   []textLine
	// unit é o tamanho de um ponto tipográfico na unidade de lines.
	unit float64
	// positioned indica linhas com posição confiável para reconstruir tabela.
	positioned bool
	text       []string
}

func (p *PDF) parse(ctx context.Context, data []byte) (*parsed.File, error) {
	data = trimEnvelope(data)
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, parsed.ErrEmpty
	}
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, classifyOpenError(err)
	}
	total := reader.NumPage()
	if total <= 0 {
		return nil, fmt.Errorf("%w: o PDF não tem páginas", parsed.ErrEmpty)
	}
	if total > p.opts.MaxPages {
		return nil, fmt.Errorf("%w: o documento declara %d páginas e o teto é %d", ErrLimit, total, p.opts.MaxPages)
	}

	file := &parsed.File{Format: parsed.FormatPDF, Meta: map[string]string{}}
	warn := func(format string, args ...any) {
		file.Warnings = append(file.Warnings, fmt.Sprintf(format, args...))
	}

	pages := make([]*pageState, 0, total)
	textBytes := 0
	var scanned, embedded []int
	for n := 1; n <= total; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page := reader.Page(n)
		if page.V.IsNull() {
			return nil, fmt.Errorf("%w: a página %d não existe na árvore de páginas", parsed.ErrCorrupted, n)
		}
		content, area, err := extractPage(page.V)
		switch {
		case errors.Is(err, errPageTooLarge):
			return nil, fmt.Errorf("%w: a página %d tem conteúdo demais para ser interpretada", ErrLimit, n)
		case err != nil:
			return nil, fmt.Errorf("%w: conteúdo da página %d ilegível", parsed.ErrCorrupted, n)
		}
		textBytes += content.textBytes
		if textBytes > p.opts.MaxTextBytes {
			return nil, fmt.Errorf("%w: o texto extraído passa de %d bytes", ErrLimit, p.opts.MaxTextBytes)
		}

		state := &pageState{number: n, content: content, area: area, unit: 1, positioned: true}
		state.kind = p.classify(content, area)
		pages = append(pages, state)
	}

	// Documento sem texto em página alguma, mas com imagens pequenas: elas são todo o conteúdo
	// e não foram lidas. Não é documento vazio; depende de OCR.
	readable := false
	for _, state := range pages {
		if state.kind == kindText || state.kind == kindEmbedded {
			readable = true
		}
	}
	for _, state := range pages {
		if !readable && state.kind == kindBlank && state.content.images > 0 {
			state.kind = kindScanned
		}
		switch state.kind {
		case kindScanned:
			scanned = append(scanned, state.number)
		case kindEmbedded:
			embedded = append(embedded, state.number)
		}
		if state.kind != kindScanned {
			state.lines = linesFromGlyphs(state.content.glyphs)
		}
		p.pageWarnings(state, warn)
	}

	engineReady := p.ocr != nil && p.ocr.Available()
	if len(scanned) > 0 && !engineReady {
		return nil, fmt.Errorf("%d de %d página(s) não têm camada de texto e dependem de OCR: %w",
			len(scanned), total, parsed.ErrOCRUnavailable)
	}
	var recognized []int
	switch {
	case engineReady && len(scanned)+len(embedded) > 0:
		// Havendo motor, a camada embutida por terceiros é refeita: assim toda página de OCR
		// tem confiança medida pelo mesmo motor.
		recognized = mergeSorted(scanned, embedded)
		info, err := p.recognize(ctx, data, pages, recognized, warn)
		if err != nil {
			return nil, err
		}
		file.OCR = info
	case len(embedded) > 0:
		file.OCR = &parsed.OCRInfo{Engine: EmbeddedLayerEngine}
		file.Meta["pdf.embedded_ocr_pages"] = joinInts(embedded)
		warn("O texto da(s) página(s) %s vem de uma camada de OCR gravada por terceiros sobre a imagem digitalizada. "+
			"A confiança é desconhecida (registrada como zero) e os valores exigem conferência.", joinInts(embedded))
	}
	if len(recognized) > 0 {
		file.Meta["pdf.ocr_pages"] = joinInts(recognized)
	}

	var regions []tableRegion
	var regionUnit []float64
	rejected, withText := 0, 0
	for _, state := range pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lines := state.text
		if state.lines != nil {
			lines = make([]string, len(state.lines))
			for i, l := range state.lines {
				lines[i] = l.text()
			}
		}
		if lines == nil {
			lines = []string{}
		}
		if len(lines) > 0 {
			withText++
		}
		file.Pages = append(file.Pages, parsed.Page{Number: state.number, Text: strings.Join(lines, "\n"), Lines: lines})

		if !state.positioned || len(state.lines) == 0 {
			continue
		}
		found, bad := detectTables(state.lines, state.unit)
		rejected += bad
		for i, region := range found {
			sourceRows := make([]int, len(region.lines))
			for j, l := range region.lines {
				sourceRows[j] = l + 1
			}
			index := len(file.Tables)
			file.Tables = append(file.Tables, parsed.Table{
				Name:       fmt.Sprintf("Página %d · tabela %d", state.number, i+1),
				Page:       state.number,
				HeaderRow:  region.header,
				Rows:       region.rows,
				SourceRows: sourceRows,
			})
			regions = append(regions, region)
			regionUnit = append(regionUnit, state.unit)
			file.Meta[fmt.Sprintf("pdf.table.%d.columns", index)] = strconv.Itoa(len(region.bands))
			if len(region.spanning) > 0 {
				numbers := make([]int, len(region.spanning))
				for j, r := range region.spanning {
					numbers[j] = sourceRows[r]
				}
				warn("Página %d, tabela %d: o texto da(s) linha(s) %s da página atravessa mais de uma coluna e ficou "+
					"inteiro na coluna em que mais se apoia; confira essas linhas.", state.number, i+1, joinLimited(numbers, 20))
			}
		}
	}
	if withText == 0 {
		if len(recognized) > 0 {
			return nil, fmt.Errorf("%w: o OCR não reconheceu texto em nenhuma página", parsed.ErrEmpty)
		}
		return nil, fmt.Errorf("%w: o PDF não tem texto nem imagem em nenhuma página", parsed.ErrEmpty)
	}

	file.Meta["pdf.pages"] = strconv.Itoa(total)
	file.Meta["pdf.tables"] = strconv.Itoa(len(file.Tables))
	if groups := structureGroups(regions, regionUnit); groups != "" {
		// Índices de File.Tables, separados por vírgula; grupos separados por ponto e vírgula.
		file.Meta["pdf.same_structure"] = groups
	}
	if rejected > 0 {
		warn("%d região(ões) com aparência de tabela não tinham colunas estáveis e não foram reconstruídas; "+
			"o texto delas está disponível por página.", rejected)
	}
	if len(file.Tables) == 0 {
		warn("O documento não tem estrutura tabular reconhecível: apenas o texto por página foi extraído.")
	}
	return file, nil
}

// classify decide a origem do texto da página.
func (p *PDF) classify(c *pageContent, area float64) pageKind {
	useful := c.useful()
	coverage := 0.0
	if area > 0 {
		coverage = c.imageArea / area
	}
	// Logotipo ou selo pequeno não faz de uma página quase sem texto uma página digitalizada.
	drawn := c.inlineImage || c.pathOps >= 500 || (c.images > 0 && (area <= 0 || coverage >= 0.1))
	total := len(c.glyphs)
	switch {
	case useful < p.opts.MinPageChars && drawn:
		return kindScanned
	case useful == 0:
		return kindBlank
	// Fonte sem correspondência Unicode: há camada de texto, mas ela não é legível.
	case total > 0 && c.undecodable*10 >= total*3:
		return kindScanned
	case total > 0 && c.invisible*10 >= total*8 && (coverage >= 0.5 || c.inlineImage):
		return kindEmbedded
	}
	return kindText
}

func (p *PDF) pageWarnings(s *pageState, warn func(string, ...any)) {
	c, area := s.content, s.area
	if s.kind == kindScanned {
		return
	}
	if c.inlineImage {
		warn("Página %d: há imagem embutida no fluxo de conteúdo; o texto desenhado depois dela não foi lido.", s.number)
	}
	if c.rotated > 0 {
		warn("Página %d: %d caractere(s) em ângulo em relação à página foram ignorados.", s.number, c.rotated)
	}
	if c.undecodable > 0 {
		warn("Página %d: %d caractere(s) sem correspondência Unicode na fonte aparecem como \uFFFD.", s.number, c.undecodable)
	}
	if c.estimated > 0 {
		warn("Página %d: a fonte não declara larguras; a posição das colunas foi estimada.", s.number)
	}
	if c.images > 0 && c.useful() < p.opts.MinPageChars {
		warn("Página %d: quase não há texto e a imagem pequena que ela contém não foi lida.", s.number)
	}
	if s.kind == kindText && area > 0 && c.imageArea/area >= 0.5 && c.useful() < 200 {
		warn("Página %d: uma imagem ocupa a maior parte da página e há pouco texto; o conteúdo da imagem não foi lido.", s.number)
	}
}

// recognize aplica o OCR às páginas indicadas e devolve o resumo do reconhecimento.
func (p *PDF) recognize(ctx context.Context, data []byte, pages []*pageState, targets []int, warn func(string, ...any)) (*parsed.OCRInfo, error) {
	byNumber := map[int]RecognizedPage{}
	positional := false
	if wr, ok := p.ocr.(WordRecognizer); ok {
		positional = true
		got, err := wr.RecognizePages(ctx, data, targets)
		if err != nil {
			return nil, ocrError(ctx, err)
		}
		for _, page := range got {
			byNumber[page.Number] = page
		}
	} else {
		got, err := p.ocr.RecognizePDF(ctx, data)
		if err != nil {
			return nil, ocrError(ctx, err)
		}
		for _, page := range got {
			byNumber[page.Number] = RecognizedPage{OCRPage: page}
		}
	}

	info := &parsed.OCRInfo{Engine: p.ocr.Name(), Language: p.ocr.Language()}
	var weighted, weight, plain float64
	for _, n := range targets {
		page, ok := byNumber[n]
		if !ok {
			return nil, fmt.Errorf("o motor de OCR não devolveu a página %d", n)
		}
		confidence := page.Confidence
		if math.IsNaN(confidence) || confidence < 0 {
			confidence = 0
		}
		if confidence > 1 {
			confidence = 1
		}
		state := pages[n-1]
		state.lines, state.text, state.positioned = nil, nil, false
		if len(page.Words) > 0 {
			state.lines = linesFromWords(page.Words)
			state.positioned = true
			state.unit = 300.0 / 72
			if page.DPI > 0 {
				state.unit = float64(page.DPI) / 72
			}
		} else {
			state.text = ocrLines(page.OCRPage)
		}

		chars := 0.0
		for _, r := range page.Text {
			if !unicode.IsSpace(r) {
				chars++
			}
		}
		if chars == 0 {
			warn("Página %d: o OCR não reconheceu texto.", n)
		}
		info.PageConfidence = append(info.PageConfidence, confidence)
		weighted += confidence * chars
		weight += chars
		plain += confidence
	}
	// Média ponderada pelo volume de texto de cada página: uma página quase vazia não
	// pesa o mesmo que uma página cheia de lançamentos.
	switch {
	case weight > 0:
		info.Confidence = weighted / weight
	case len(targets) > 0:
		info.Confidence = plain / float64(len(targets))
	}
	if !positional {
		warn("O motor de OCR não informa a posição das palavras; as tabelas das páginas digitalizadas não foram reconstruídas.")
	}
	return info, nil
}

func ocrLines(page parsed.OCRPage) []string {
	source := page.Lines
	if len(source) == 0 && strings.TrimSpace(page.Text) != "" {
		source = strings.Split(page.Text, "\n")
	}
	lines := []string{}
	for _, l := range source {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

func ocrError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return fmt.Errorf("reconhecimento óptico (OCR): %w", err)
}

// structureGroups agrupa as tabelas de mesma estrutura de colunas (tabela que continua em
// outra página com o cabeçalho repetido).
func structureGroups(regions []tableRegion, units []float64) string {
	const tolerancePoints = 6
	assigned := make([]bool, len(regions))
	var groups []string
	for i := range regions {
		if assigned[i] {
			continue
		}
		members := []int{i}
		for j := i + 1; j < len(regions); j++ {
			if !assigned[j] && units[i] == units[j] && sameStructure(regions[i], regions[j], tolerancePoints*units[i]) {
				assigned[j] = true
				members = append(members, j)
			}
		}
		if len(members) > 1 {
			groups = append(groups, joinInts(members))
		}
	}
	return strings.Join(groups, ";")
}

func joinInts(v []int) string {
	parts := make([]string, len(v))
	for i, n := range v {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ",")
}

// joinLimited lista até max números e indica quantos ficaram de fora.
func joinLimited(v []int, max int) string {
	if len(v) <= max {
		return joinInts(v)
	}
	return fmt.Sprintf("%s e outras %d", joinInts(v[:max]), len(v)-max)
}

func mergeSorted(a, b []int) []int {
	out := append(append([]int(nil), a...), b...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// trimEnvelope descarta bytes alheios antes do cabeçalho e depois do fim do PDF, que alguns
// sistemas acrescentam e a biblioteca de leitura não tolera.
func trimEnvelope(data []byte) []byte {
	head := data
	if len(head) > 1024 {
		head = head[:1024]
	}
	if i := bytes.Index(head, []byte("%PDF-")); i > 0 {
		data = data[i:]
	}
	const eof = "%%EOF"
	tail := data
	if len(tail) > 4096 {
		tail = tail[len(tail)-4096:]
	}
	if i := bytes.LastIndex(tail, []byte(eof)); i >= 0 {
		end := len(data) - len(tail) + i + len(eof)
		if rest := data[end:]; len(bytes.TrimSpace(rest)) > 0 {
			data = data[:end]
		}
	}
	return data
}

// classifyOpenError traduz a falha de abertura nas sentinelas do contrato.
func classifyOpenError(err error) error {
	msg := strings.ToLower(err.Error())
	if errors.Is(err, pdf.ErrInvalidPassword) || strings.Contains(msg, "encrypt") || strings.Contains(msg, "password") {
		return fmt.Errorf("%w: o PDF exige senha para abrir ou usa criptografia não suportada", parsed.ErrEncrypted)
	}
	return fmt.Errorf("%w: não foi possível ler a estrutura do PDF", parsed.ErrCorrupted)
}
