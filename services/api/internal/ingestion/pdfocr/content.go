package pdfocr

import (
	"math"
	"strings"
	"unicode"

	"github.com/ledongthuc/pdf"
)

// glyph é um caractere desenhado na página, já em coordenadas de exibição
// (x cresce para a direita, y cresce para cima, em pontos).
type glyph struct {
	text   string
	x0, x1 float64
	y      float64
	size   float64
	// moved marca o primeiro caractere depois de um reposicionamento explícito do texto.
	moved bool
	// estimated marca largura estimada, por fonte sem métrica declarada nem padrão.
	estimated bool
}

// pageContent é o que a interpretação do fluxo de conteúdo de uma página encontrou.
type pageContent struct {
	glyphs []glyph
	// rotated conta caracteres descartados por estarem em ângulo em relação à página.
	rotated int
	// invisible conta caracteres em modo de renderização invisível (camada de OCR embutida).
	invisible int
	// undecodable conta caracteres sem correspondência Unicode na fonte.
	undecodable int
	// estimated conta caracteres cuja largura foi estimada.
	estimated int
	images    int
	// imageArea soma a área desenhada por imagens, em pontos quadrados.
	imageArea float64
	// inlineImage indica imagem embutida no próprio fluxo; a leitura da página para nela.
	inlineImage bool
	pathOps     int
	textBytes   int
}

// useful conta letras e dígitos extraídos.
func (c *pageContent) useful() int {
	n := 0
	for i := range c.glyphs {
		for _, r := range c.glyphs[i].text {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				n++
			}
		}
	}
	return n
}

type matrix [3][3]float64

var identity = matrix{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}

func (x matrix) mul(y matrix) matrix {
	var z matrix
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			for k := 0; k < 3; k++ {
				z[i][j] += x[i][k] * y[k][j]
			}
		}
	}
	return z
}

func translation(tx, ty float64) matrix {
	return matrix{{1, 0, 0}, {0, 1, 0}, {tx, ty, 1}}
}

func matrixFromArgs(args []pdf.Value) matrix {
	var m matrix
	for i := 0; i < 6; i++ {
		m[i/2][i%2] = finite(args[i].Float64())
	}
	m[2][2] = 1
	return m
}

func finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// rotationMatrix leva o espaço do usuário ao de exibição conforme /Rotate da página,
// para que texto escrito para ser lido na página girada saia na horizontal.
func rotationMatrix(rotate int) matrix {
	switch ((rotate % 360) + 360) % 360 {
	case 90:
		return matrix{{0, -1, 0}, {1, 0, 0}, {0, 0, 1}}
	case 180:
		return matrix{{-1, 0, 0}, {0, -1, 0}, {0, 0, 1}}
	case 270:
		return matrix{{0, 1, 0}, {-1, 0, 0}, {0, 0, 1}}
	}
	return identity
}

type rawEncoding struct{}

func (rawEncoding) Decode(raw string) string {
	r := make([]rune, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		r = append(r, rune(raw[i]))
	}
	return string(r)
}

// fontInfo reúne decodificação e larguras de uma fonte da página.
type fontInfo struct {
	enc     pdf.TextEncoding
	twoByte bool

	first   int
	widths  []float64
	missing float64
	std     stdMetrics

	cid map[int]float64
	dw  float64
}

const (
	maxWidthEntries = 1 << 16
	maxFormDepth    = 6
	// maxPageGlyphs limita os caracteres de uma única página.
	maxPageGlyphs = 2_000_000
	// maxPageOperators limita os operadores interpretados por página: um fluxo comprimido
	// pequeno pode expandir para bilhões de operadores de desenho.
	maxPageOperators = 20_000_000
)

func newFontInfo(v pdf.Value) *fontInfo {
	f := &fontInfo{}
	pf := pdf.Font{V: v}
	f.enc = pf.Encoder()
	if f.enc == nil {
		f.enc = rawEncoding{}
	}
	if v.Key("Subtype").Name() == "Type0" {
		f.twoByte = true
		f.dw = 1000
		desc := v.Key("DescendantFonts").Index(0)
		if dw := desc.Key("DW"); dw.Kind() == pdf.Integer || dw.Kind() == pdf.Real {
			f.dw = finite(dw.Float64())
		}
		f.cid = cidWidths(desc.Key("W"))
		return f
	}
	f.first = int(v.Key("FirstChar").Int64())
	w := v.Key("Widths")
	n := w.Len()
	if n > 1024 {
		n = 1024
	}
	for i := 0; i < n; i++ {
		f.widths = append(f.widths, finite(w.Index(i).Float64()))
	}
	f.missing = finite(v.Key("FontDescriptor").Key("MissingWidth").Float64())
	f.std = metricsFor(v.Key("BaseFont").Name())
	return f
}

// cidWidths lê o vetor /W de uma fonte composta: "c [w1 w2 ...]" ou "primeiro último w".
func cidWidths(w pdf.Value) map[int]float64 {
	out := map[int]float64{}
	n := w.Len()
	for i := 0; i < n && len(out) < maxWidthEntries; {
		first := int(w.Index(i).Int64())
		if i+1 >= n {
			break
		}
		next := w.Index(i + 1)
		if next.Kind() == pdf.Array {
			for j := 0; j < next.Len() && len(out) < maxWidthEntries; j++ {
				out[first+j] = finite(next.Index(j).Float64())
			}
			i += 2
			continue
		}
		if i+2 >= n {
			break
		}
		last := int(next.Int64())
		width := finite(w.Index(i + 2).Float64())
		for c := first; c <= last && len(out) < maxWidthEntries; c++ {
			out[c] = width
		}
		i += 3
	}
	return out
}

// width devolve a largura de avanço em milésimos do corpo e se ela foi estimada.
func (f *fontInfo) width(code int, decoded string) (float64, bool) {
	if f.twoByte {
		if w, ok := f.cid[code]; ok {
			return w, false
		}
		return f.dw, false
	}
	if i := code - f.first; i >= 0 && i < len(f.widths) && f.widths[i] > 0 {
		return f.widths[i], false
	}
	if f.missing > 0 {
		return f.missing, false
	}
	r := rune(code)
	for _, d := range decoded {
		r = d
		break
	}
	return f.std.width(r), !f.std.known
}

type gstate struct {
	tc, tw, th, tl, tfs, trise float64
	tmode                      int
	font                       *fontInfo
	tm, tlm, ctm               matrix
}

// stopPage interrompe a interpretação da página sem caracterizar arquivo corrompido.
type stopPage struct{}

// limitExceeded sinaliza estouro do teto de caracteres ou de operadores da página.
type limitExceeded struct{}

type interpreter struct {
	out       *pageContent
	objects   int
	operators int
}

// run interpreta um fluxo de conteúdo (da página ou de um formulário embutido).
func (it *interpreter) run(strm, resources pdf.Value, ctm matrix, depth int) {
	if k := strm.Kind(); k != pdf.Stream && k != pdf.Array {
		return
	}
	fonts := map[string]*fontInfo{}
	g := gstate{th: 1, ctm: ctm, tm: identity, tlm: identity}
	var saved []gstate
	moved := true

	show := func(raw string) {
		if g.font == nil {
			return
		}
		step := 1
		if g.font.twoByte && len(raw)%2 == 0 {
			step = 2
		}
		for i := 0; i+step <= len(raw); i += step {
			chunk := raw[i : i+step]
			code := int(chunk[0])
			if step == 2 {
				code = code<<8 | int(chunk[1])
			}
			decoded := g.font.enc.Decode(chunk)
			w0, estimated := g.font.width(code, decoded)

			base := g.tm.mul(g.ctm)
			trm := matrix{{g.tfs * g.th, 0, 0}, {0, g.tfs, 0}, {0, g.trise, 1}}.mul(base)
			advance := w0 / 1000 * g.tfs * g.th
			text := cleanText(decoded)
			if text != "" {
				it.emit(glyph{
					text:      text,
					x0:        trm[2][0],
					x1:        trm[2][0] + advance*base[0][0],
					y:         trm[2][1],
					size:      math.Hypot(trm[1][0], trm[1][1]),
					moved:     moved,
					estimated: estimated,
				}, trm, g.tmode == 3)
				moved = false
			}

			tx := w0/1000*g.tfs + g.tc
			if step == 1 && code == 32 {
				tx += g.tw
			}
			g.tm = translation(tx*g.th, 0).mul(g.tm)
		}
	}

	nextLine := func() {
		g.tlm = translation(0, -g.tl).mul(g.tlm)
		g.tm = g.tlm
		moved = true
	}

	pdf.Interpret(strm, func(stk *pdf.Stack, op string) {
		if it.operators++; it.operators > maxPageOperators {
			panic(limitExceeded{})
		}
		n := stk.Len()
		args := make([]pdf.Value, n)
		for i := n - 1; i >= 0; i-- {
			args[i] = stk.Pop()
		}
		// Operandos a mais são lixo anterior; valem os últimos.
		last := func(k int) []pdf.Value {
			if len(args) < k {
				return nil
			}
			return args[len(args)-k:]
		}

		switch op {
		case "cm":
			if a := last(6); a != nil {
				g.ctm = matrixFromArgs(a).mul(g.ctm)
			}
		case "q":
			if len(saved) < 256 {
				saved = append(saved, g)
			}
		case "Q":
			if n := len(saved) - 1; n >= 0 {
				g = saved[n]
				saved = saved[:n]
			}
		case "BT":
			g.tm, g.tlm = identity, identity
			moved = true
		case "T*":
			nextLine()
		case "Tc":
			if a := last(1); a != nil {
				g.tc = finite(a[0].Float64())
			}
		case "Tw":
			if a := last(1); a != nil {
				g.tw = finite(a[0].Float64())
			}
		case "Tz":
			if a := last(1); a != nil {
				g.th = finite(a[0].Float64()) / 100
			}
		case "TL":
			if a := last(1); a != nil {
				g.tl = finite(a[0].Float64())
			}
		case "Ts":
			if a := last(1); a != nil {
				g.trise = finite(a[0].Float64())
			}
		case "Tr":
			if a := last(1); a != nil {
				g.tmode = int(a[0].Int64())
			}
		case "Td", "TD":
			if a := last(2); a != nil {
				tx, ty := finite(a[0].Float64()), finite(a[1].Float64())
				if op == "TD" {
					g.tl = -ty
				}
				g.tlm = translation(tx, ty).mul(g.tlm)
				g.tm = g.tlm
				moved = true
			}
		case "Tm":
			if a := last(6); a != nil {
				g.tm = matrixFromArgs(a)
				g.tlm = g.tm
				moved = true
			}
		case "Tf":
			if a := last(2); a != nil {
				name := a[0].Name()
				font, ok := fonts[name]
				if !ok {
					font = newFontInfo(resources.Key("Font").Key(name))
					fonts[name] = font
				}
				g.font = font
				g.tfs = finite(a[1].Float64())
			}
		case "Tj":
			if a := last(1); a != nil {
				show(a[0].RawString())
			}
		case "'":
			if a := last(1); a != nil {
				nextLine()
				show(a[0].RawString())
			}
		case "\"":
			if a := last(3); a != nil {
				g.tw = finite(a[0].Float64())
				g.tc = finite(a[1].Float64())
				nextLine()
				show(a[2].RawString())
			}
		case "TJ":
			if a := last(1); a != nil {
				v := a[0]
				for i := 0; i < v.Len(); i++ {
					x := v.Index(i)
					if x.Kind() == pdf.String {
						show(x.RawString())
						continue
					}
					tx := -finite(x.Float64()) / 1000 * g.tfs * g.th
					g.tm = translation(tx, 0).mul(g.tm)
				}
			}
		case "m", "l", "c", "v", "y", "re", "h":
			it.out.pathOps++
		case "BI":
			// Os bytes da imagem vêm em seguida, no próprio fluxo, e não são sintaxe PDF.
			it.out.images++
			it.out.inlineImage = true
			panic(stopPage{})
		case "Do":
			a := last(1)
			if a == nil {
				return
			}
			it.objects++
			if it.objects > 5000 {
				return
			}
			x := resources.Key("XObject").Key(a[0].Name())
			switch x.Key("Subtype").Name() {
			case "Image":
				it.out.images++
				it.out.imageArea += math.Abs(g.ctm[0][0]*g.ctm[1][1] - g.ctm[0][1]*g.ctm[1][0])
			case "Form":
				if depth >= maxFormDepth {
					return
				}
				inner := g.ctm
				if m := x.Key("Matrix"); m.Kind() == pdf.Array && m.Len() == 6 {
					vals := make([]pdf.Value, 6)
					for i := range vals {
						vals[i] = m.Index(i)
					}
					inner = matrixFromArgs(vals).mul(g.ctm)
				}
				res := x.Key("Resources")
				if res.Kind() != pdf.Dict {
					res = resources
				}
				it.run(x, res, inner, depth+1)
			}
		}
	})
}

func (it *interpreter) emit(g glyph, trm matrix, invisible bool) {
	if len(it.out.glyphs) >= maxPageGlyphs {
		panic(limitExceeded{})
	}
	if math.IsNaN(g.x0+g.x1+g.y+g.size) || math.IsInf(g.x0+g.x1+g.y+g.size, 0) {
		return
	}
	// Texto em ângulo (marca-d'água, anotação lateral) não pertence às linhas da página.
	if trm[0][0] <= 0 || math.Abs(trm[0][1]) > 0.2*math.Abs(trm[0][0]) {
		it.out.rotated++
		return
	}
	if g.size <= 0 {
		return
	}
	if g.x1 < g.x0 {
		g.x1 = g.x0
	}
	if invisible {
		it.out.invisible++
	}
	if strings.ContainsRune(g.text, unicode.ReplacementChar) {
		it.out.undecodable++
	}
	if g.estimated {
		it.out.estimated++
	}
	it.out.textBytes += len(g.text)
	it.out.glyphs = append(it.out.glyphs, g)
}

// cleanText remove caracteres de controle, que não são conteúdo do documento.
func cleanText(s string) string {
	clean := true
	for _, r := range s {
		if r == 0 || unicode.IsControl(r) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	return strings.Map(func(r rune) rune {
		if r == 0 || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// inherited procura um atributo na página e, na falta, nos nós ancestrais da árvore de páginas.
func inherited(page pdf.Value, key string) pdf.Value {
	v := page
	for depth := 0; !v.IsNull() && depth < 64; depth++ {
		if r := v.Key(key); !r.IsNull() {
			return r
		}
		v = v.Key("Parent")
	}
	return pdf.Value{}
}

// pageArea devolve a área da página em pontos quadrados; zero quando não declarada.
func pageArea(page pdf.Value) float64 {
	box := inherited(page, "MediaBox")
	if box.Kind() != pdf.Array || box.Len() != 4 {
		return 0
	}
	w := math.Abs(finite(box.Index(2).Float64()) - finite(box.Index(0).Float64()))
	h := math.Abs(finite(box.Index(3).Float64()) - finite(box.Index(1).Float64()))
	return w * h
}

// extractPage interpreta a página. Devolve erro quando o conteúdo é ilegível.
func extractPage(page pdf.Value) (content *pageContent, area float64, err error) {
	content = &pageContent{}
	defer func() {
		if r := recover(); r != nil {
			switch r.(type) {
			case stopPage:
			case limitExceeded:
				err = errPageTooLarge
			default:
				err = errUnreadablePage
			}
		}
	}()
	area = pageArea(page)
	rotate := int(inherited(page, "Rotate").Int64())
	it := &interpreter{out: content}
	it.run(page.Key("Contents"), inherited(page, "Resources"), rotationMatrix(rotate), 0)
	return content, area, nil
}
