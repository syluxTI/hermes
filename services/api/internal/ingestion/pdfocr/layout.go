package pdfocr

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// segment é um trecho contínuo de texto de uma linha: candidato a célula.
type segment struct {
	x0, x1 float64
	text   string
}

// textLine é uma linha da página, de cima para baixo, com seus trechos da esquerda para a direita.
type textLine struct {
	// top cresce para baixo, na unidade da página (pontos no PDF, pixels no OCR).
	top  float64
	size float64
	segs []segment
}

func (l textLine) text() string {
	parts := make([]string, len(l.segs))
	for i, s := range l.segs {
		parts[i] = s.text
	}
	return strings.Join(parts, " ")
}

func isBlank(s string) bool {
	for _, r := range s {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

const (
	// lineTolerance é a fração do corpo da fonte dentro da qual dois caracteres estão na mesma linha.
	lineTolerance = 0.35
	// defaultSpace é a largura do espaço, em fração do corpo, quando a página não mostra nenhum.
	defaultSpace = 0.278
	// segmentGap é o vão, em larguras de espaço, a partir do qual começa outro trecho (outra coluna).
	segmentGap = 1.6
	// wordGap é o vão, em larguras de espaço, a partir do qual há separação de palavra.
	wordGap = 0.5
)

// linesFromGlyphs agrupa caracteres em linhas pela coordenada vertical e, em cada linha,
// em trechos separados por vãos maiores que um espaço comum.
func linesFromGlyphs(glyphs []glyph) []textLine {
	if len(glyphs) == 0 {
		return nil
	}
	order := make([]int, len(glyphs))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return glyphs[order[a]].y > glyphs[order[b]].y })

	// Razão entre a largura do espaço e o corpo, medida nos espaços que a página traz.
	var ratios []float64
	for i := range glyphs {
		g := &glyphs[i]
		if isBlank(g.text) && g.x1 > g.x0 && g.size > 0 {
			ratios = append(ratios, (g.x1-g.x0)/g.size)
		}
	}
	pageSpace := defaultSpace
	if len(ratios) > 0 {
		pageSpace = median(ratios)
	}

	var lines []textLine
	var current []int
	var sumY, maxSize float64
	flush := func() {
		if len(current) == 0 {
			return
		}
		if line, ok := buildLine(glyphs, current, pageSpace); ok {
			lines = append(lines, line)
		}
		current, sumY, maxSize = nil, 0, 0
	}
	for _, idx := range order {
		g := &glyphs[idx]
		if len(current) > 0 {
			ref := sumY / float64(len(current))
			tol := math.Max(lineTolerance*math.Max(maxSize, g.size), 0.5)
			if math.Abs(g.y-ref) > tol {
				flush()
			}
		}
		current = append(current, idx)
		sumY += g.y
		maxSize = math.Max(maxSize, g.size)
	}
	flush()
	return lines
}

// chunk é um pedaço de texto desenhado de uma vez, sem vão de coluna no meio.
type chunk struct {
	x0, x1                float64
	text                  string
	leadSpace, trailSpace bool
	estimated             bool
}

func buildLine(glyphs []glyph, members []int, pageSpace float64) (textLine, bool) {
	// Ordem de emissão: o texto de uma mesma operação de desenho fica junto mesmo quando
	// outro texto é impresso por cima dele.
	sort.Ints(members)
	var sizes, ys, spaces []float64
	for _, idx := range members {
		g := &glyphs[idx]
		sizes = append(sizes, g.size)
		ys = append(ys, g.y)
		if isBlank(g.text) && g.x1 > g.x0 {
			spaces = append(spaces, g.x1-g.x0)
		}
	}
	size := median(sizes)
	space := pageSpace * size
	if len(spaces) > 0 {
		space = median(spaces)
	}
	if space <= 0 {
		space = defaultSpace * size
	}

	var chunks []chunk
	var cur *chunk
	pendingSpace, leadSpace := false, false
	end := func() {
		if cur != nil && pendingSpace {
			cur.trailSpace = true
		}
		cur, pendingSpace = nil, false
	}
	for _, idx := range members {
		g := &glyphs[idx]
		if g.moved {
			end()
			leadSpace = false
		}
		if isBlank(g.text) {
			if cur != nil {
				pendingSpace = true
			} else {
				leadSpace = true
			}
			continue
		}
		if cur != nil {
			// Vão de coluna, ou recuo dentro da mesma operação: começa outro pedaço.
			if gap := g.x0 - cur.x1; gap > segmentGap*space || gap < -0.5*size {
				leadSpace = pendingSpace
				end()
			}
		}
		if cur == nil {
			chunks = append(chunks, chunk{x0: g.x0, x1: g.x1, text: g.text, estimated: g.estimated, leadSpace: leadSpace})
			cur = &chunks[len(chunks)-1]
			leadSpace = false
			continue
		}
		if pendingSpace || g.x0-cur.x1 > wordGap*space {
			cur.text += " "
		}
		cur.text += g.text
		cur.x1 = math.Max(cur.x1, g.x1)
		cur.estimated = cur.estimated || g.estimated
		pendingSpace = false
	}
	end()
	sort.SliceStable(chunks, func(a, b int) bool { return chunks[a].x0 < chunks[b].x0 })

	line := textLine{top: -median(ys), size: size}
	var prev *chunk
	for i := range chunks {
		c := &chunks[i]
		if prev != nil {
			// Negrito simulado desenha o mesmo texto duas vezes, quase no mesmo lugar.
			if prev.text == c.text && math.Abs(prev.x0-c.x0) < 0.12*size {
				continue
			}
			last := &line.segs[len(line.segs)-1]
			if gap := c.x0 - last.x1; gap <= segmentGap*space {
				// Com largura estimada o fim do pedaço anterior é incerto, e texto impresso
				// sobre outro não tem ordem de leitura: em ambos os casos separa-se por espaço.
				if prev.trailSpace || c.leadSpace || math.Abs(gap) > wordGap*space || prev.estimated || c.estimated {
					last.text += " "
				}
				last.text += c.text
				last.x1 = math.Max(last.x1, c.x1)
				prev = c
				continue
			}
		}
		line.segs = append(line.segs, segment{x0: c.x0, x1: c.x1, text: c.text})
		prev = c
	}
	return line, len(line.segs) > 0
}

// band é a faixa horizontal ocupada por uma coluna.
type band struct{ x0, x1 float64 }

// tableRegion é uma região tabular reconstruída.
type tableRegion struct {
	bands []band
	rows  [][]string
	// lines traz, para cada linha de rows, o índice da linha na página.
	lines  []int
	header int
	// spanning lista as linhas de rows com texto que atravessa mais de uma coluna.
	spanning []int
}

const (
	minColumns = 3
	// maxWeakRun é o número de linhas seguidas sem estrutura de colunas (continuações de
	// histórico) tolerado dentro de uma mesma tabela.
	maxWeakRun = 3
	// minCoherence é a fração mínima de linhas cujas células caem uma em cada coluna.
	minCoherence = 0.6
	// minFill é a ocupação média mínima das colunas nas linhas da tabela.
	minFill = 0.4
)

// unionBands funde os intervalos dos trechos em faixas separadas por corredores vazios.
func unionBands(lines []textLine, idx []int, skip int, minGap float64) []band {
	var iv []band
	for _, i := range idx {
		if i == skip {
			continue
		}
		for _, s := range lines[i].segs {
			iv = append(iv, band{s.x0, s.x1})
		}
	}
	if len(iv) == 0 {
		return nil
	}
	sort.Slice(iv, func(a, b int) bool { return iv[a].x0 < iv[b].x0 })
	out := []band{iv[0]}
	for _, b := range iv[1:] {
		last := &out[len(out)-1]
		if b.x0 <= last.x1+minGap {
			if b.x1 > last.x1 {
				last.x1 = b.x1
			}
			continue
		}
		out = append(out, b)
	}
	return out
}

// bandFor devolve a coluna de um trecho: a de maior sobreposição ou, sem sobreposição
// (hit falso), a mais próxima, com a distância até ela.
func bandFor(s segment, bands []band) (col int, hit bool, dist float64) {
	best, bestOverlap := -1, 0.0
	for i, b := range bands {
		overlap := math.Min(s.x1, b.x1) - math.Max(s.x0, b.x0)
		if s.x1 == s.x0 && s.x0 >= b.x0 && s.x0 <= b.x1 {
			overlap = 1e-9
		}
		if overlap > bestOverlap {
			best, bestOverlap = i, overlap
		}
	}
	if best >= 0 {
		return best, true, 0
	}
	dist = math.Inf(1)
	for i, b := range bands {
		if d := math.Max(b.x0-s.x1, s.x0-b.x1); d < dist {
			best, dist = i, d
		}
	}
	return best, false, dist
}

func lineHasDigit(l textLine) bool {
	for _, s := range l.segs {
		for _, r := range s.text {
			if unicode.IsDigit(r) {
				return true
			}
		}
	}
	return false
}

// robustBands calcula as colunas de um conjunto de linhas. Uma linha de título ou de rodapé
// com trechos em posições alheias às colunas fecha os corredores; retira-se, poucas vezes, a
// linha cuja ausência revela mais colunas. Devolve as colunas e as linhas mantidas.
func robustBands(lines []textLine, idx []int, minGap float64) ([]band, []int) {
	bands := unionBands(lines, idx, -1, minGap)
	n := len(idx)
	if n < 4 || n > 400 {
		return bands, idx
	}
	maxRemovals := n / 6
	if maxRemovals < 1 {
		maxRemovals = 1
	}
	for r := 0; r < maxRemovals && len(idx) > 2; r++ {
		best, bestBands := -1, bands
		for _, i := range idx {
			if b := unionBands(lines, idx, i, minGap); len(b) > len(bestBands) {
				best, bestBands = i, b
			}
		}
		if best < 0 {
			break
		}
		kept := make([]int, 0, len(idx)-1)
		for _, i := range idx {
			if i != best {
				kept = append(kept, i)
			}
		}
		idx, bands = kept, bestBands
	}
	return bands, idx
}

// headerAwareBands calcula as colunas só pelas linhas de dados e depois encaixa o cabeçalho.
// Rótulo de cabeçalho costuma ser centralizado sobre dados alinhados à esquerda ou à direita:
// somado aos dados, abriria colunas que não existem. Cada rótulo vai para a coluna que ele
// sobrepõe ou, não havendo, para a mais próxima ainda sem rótulo; se essa já tem rótulo, ele
// nomeia uma coluna que está vazia em todas as linhas e ganha coluna própria.
func headerAwareBands(lines []textLine, strongIdx []int, minGap float64) ([]band, []int, bool) {
	k := -1
	for i := 0; i < len(strongIdx)-1 && i <= 2; i++ {
		if !lineHasDigit(lines[strongIdx[i]]) && lineHasDigit(lines[strongIdx[i+1]]) {
			k = i
			break
		}
	}
	if k < 0 || len(strongIdx)-(k+1) < 2 {
		return nil, nil, false
	}
	bands, data := robustBands(lines, append([]int(nil), strongIdx[k+1:]...), minGap)
	if len(bands) < 2 {
		return nil, nil, false
	}
	header := lines[strongIdx[k]].segs
	claimed := make([]bool, len(bands))
	type loose struct {
		seg, target int
		dist        float64
	}
	var pending []loose
	for i, s := range header {
		col, hit, dist := bandFor(s, bands)
		if hit {
			claimed[col] = true
			continue
		}
		pending = append(pending, loose{i, col, dist})
	}
	sort.SliceStable(pending, func(a, b int) bool { return pending[a].dist < pending[b].dist })
	for _, p := range pending {
		if !claimed[p.target] {
			claimed[p.target] = true
			continue
		}
		bands = append(bands, band{header[p.seg].x0, header[p.seg].x1})
	}
	sort.Slice(bands, func(a, b int) bool { return bands[a].x0 < bands[b].x0 })
	// Dois rótulos na mesma coluna, ou fora de ordem, indicam que a leitura não se sustenta.
	prev := -1
	for _, s := range header {
		col, _, _ := bandFor(s, bands)
		if col <= prev {
			return nil, nil, false
		}
		prev = col
	}
	kept := append(append([]int(nil), strongIdx[:k+1]...), data...)
	return bands, kept, true
}

// numericLike reconhece célula de data, valor ou número de documento.
func numericLike(s string) bool {
	digits, letters := 0, 0
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			digits++
		case unicode.IsLetter(r):
			letters++
		}
	}
	return digits > 0 && digits >= letters
}

func hasDigit(cells []string) bool {
	for _, c := range cells {
		for _, r := range c {
			if unicode.IsDigit(r) {
				return true
			}
		}
	}
	return false
}

// detectTables procura regiões tabulares nas linhas de uma página. unit é o tamanho de um
// ponto tipográfico na unidade das linhas. rejected conta regiões com aparência de tabela
// cuja estrutura de colunas não se sustentou.
func detectTables(lines []textLine, unit float64) (regions []tableRegion, rejected int) {
	strong := func(i int) bool { return len(lines[i].segs) >= minColumns }
	for i := 0; i < len(lines); {
		if !strong(i) {
			i++
			continue
		}
		last, weak := i, 0
		for j := i + 1; j < len(lines); j++ {
			if strong(j) {
				last, weak = j, 0
				continue
			}
			weak++
			if weak > maxWeakRun {
				break
			}
		}
		region, ok, candidate := buildRegion(lines, i, last, unit)
		switch {
		case ok:
			regions = append(regions, region)
			if n := region.lines[len(region.lines)-1]; n > last {
				last = n
			}
		case candidate:
			rejected++
		}
		i = last + 1
	}
	return regions, rejected
}

func buildRegion(lines []textLine, from, to int, unit float64) (region tableRegion, ok, candidate bool) {
	var strongIdx []int
	for i := from; i <= to; i++ {
		if len(lines[i].segs) >= minColumns {
			strongIdx = append(strongIdx, i)
		}
	}
	if len(strongIdx) < 2 {
		return region, false, false
	}
	candidate = len(strongIdx) >= 3
	minGap := unit
	bands, kept, aware := headerAwareBands(lines, strongIdx, minGap)
	if !aware {
		bands, kept = robustBands(lines, strongIdx, minGap)
	}
	strongIdx = kept
	if len(bands) < minColumns || len(bands) > 64 || len(strongIdx) < 2 {
		return region, false, candidate
	}

	first, end := strongIdx[0], strongIdx[len(strongIdx)-1]

	// Continuação da última linha: fica logo abaixo, no mesmo passo vertical, e cabe nas colunas.
	var pitches []float64
	for i := first + 1; i <= end; i++ {
		pitches = append(pitches, lines[i].top-lines[i-1].top)
	}
	pitch := median(pitches)
	for extra := 0; extra < 2 && end+1 < len(lines); extra++ {
		next := lines[end+1]
		if len(next.segs) >= minColumns || pitch <= 0 || next.top-lines[end].top > 1.3*pitch {
			break
		}
		fits := true
		for _, s := range next.segs {
			if _, hit, _ := bandFor(s, bands); !hit {
				fits = false
			}
		}
		if !fits {
			break
		}
		end++
	}

	isStrong := map[int]bool{}
	for _, i := range strongIdx {
		isStrong[i] = true
	}
	clean, filled := 0, 0
	numeric := make([]int, len(bands))
	nonEmpty := make([]int, len(bands))
	for i := first; i <= end; i++ {
		cells := make([]string, len(bands))
		collided := false
		spans := false
		for _, s := range lines[i].segs {
			col, _, _ := bandFor(s, bands)
			for c, b := range bands {
				if c != col && math.Min(s.x1, b.x1)-math.Max(s.x0, b.x0) > 0 {
					spans = true
				}
			}
			if cells[col] != "" {
				cells[col] += " "
				collided = true
			}
			cells[col] += s.text
		}
		if spans {
			region.spanning = append(region.spanning, len(region.rows))
		}
		region.rows = append(region.rows, cells)
		region.lines = append(region.lines, i)
		if !isStrong[i] {
			continue
		}
		if !collided {
			clean++
		}
		for c, cell := range cells {
			if cell == "" {
				continue
			}
			filled++
			nonEmpty[c]++
			if numericLike(cell) {
				numeric[c]++
			}
		}
	}
	rows := float64(len(strongIdx))
	if float64(clean)/rows < minCoherence || float64(filled)/(rows*float64(len(bands))) < minFill {
		return tableRegion{}, false, candidate
	}
	// Tabela financeira tem ao menos uma coluna de data, valor ou número; colunas só de texto
	// são diagramação em colunas, não tabela.
	hasNumeric := false
	for c := range bands {
		if nonEmpty[c] >= 1 && float64(numeric[c]) >= 0.5*float64(nonEmpty[c]) && numeric[c] >= 1 {
			hasNumeric = true
		}
	}
	if !hasNumeric {
		return tableRegion{}, false, candidate
	}

	region.bands = bands
	region.header = -1
	for r := 0; r < len(region.rows)-1 && r < 3; r++ {
		cells := region.rows[r]
		count := 0
		for _, c := range cells {
			if c != "" {
				count++
			}
		}
		need := (len(bands) + 1) / 2
		if need < 2 {
			need = 2
		}
		if count >= need && !hasDigit(cells) && hasDigit(region.rows[r+1]) {
			region.header = r
			break
		}
	}
	return region, true, candidate
}

// sameStructure diz se duas tabelas têm as mesmas colunas: mesma quantidade e, coluna a
// coluna, a mesma margem esquerda ou direita (a outra varia com o conteúdo).
func sameStructure(a, b tableRegion, tol float64) bool {
	if len(a.bands) != len(b.bands) {
		return false
	}
	for i := range a.bands {
		if math.Abs(a.bands[i].x0-b.bands[i].x0) > tol && math.Abs(a.bands[i].x1-b.bands[i].x1) > tol {
			return false
		}
	}
	if a.header >= 0 && b.header >= 0 {
		ha, hb := a.rows[a.header], b.rows[b.header]
		for i := range ha {
			if ha[i] != hb[i] {
				return false
			}
		}
	}
	return true
}

// linesFromWords monta as linhas de uma página reconhecida por OCR a partir das palavras
// e de suas posições, preservando o agrupamento em linhas feito pelo motor.
func linesFromWords(words []Word) []textLine {
	var lines []textLine
	for start := 0; start < len(words); {
		end := start + 1
		for end < len(words) && words[end].Block == words[start].Block &&
			words[end].Paragraph == words[start].Paragraph && words[end].Line == words[start].Line {
			end++
		}
		group := append([]Word(nil), words[start:end]...)
		start = end
		sort.SliceStable(group, func(a, b int) bool { return group[a].Left < group[b].Left })

		var charWidths, heights, tops []float64
		for _, w := range group {
			if n := len([]rune(w.Text)); n > 0 && w.Width > 0 {
				charWidths = append(charWidths, float64(w.Width)/float64(n))
			}
			heights = append(heights, float64(w.Height))
			tops = append(tops, float64(w.Top))
		}
		charWidth := median(charWidths)
		line := textLine{top: median(tops), size: median(heights)}
		for _, w := range group {
			x0, x1 := float64(w.Left), float64(w.Left+w.Width)
			if n := len(line.segs); n > 0 && (charWidth <= 0 || x0-line.segs[n-1].x1 <= ocrSegmentGap*charWidth) {
				line.segs[n-1].text += " " + w.Text
				if x1 > line.segs[n-1].x1 {
					line.segs[n-1].x1 = x1
				}
				continue
			}
			line.segs = append(line.segs, segment{x0: x0, x1: x1, text: w.Text})
		}
		if len(line.segs) > 0 {
			lines = append(lines, line)
		}
	}
	return lines
}

// ocrSegmentGap é o vão, em larguras médias de caractere, que separa colunas em texto de OCR.
const ocrSegmentGap = 1.8
