// Package extract é o extrator determinístico de documentos: reconhece, por expressões e padrões em
// português, valores em dinheiro, percentuais, prazos, datas e as condições de multa, juros, reajuste,
// cancelamento e encerramento.
//
// Não há IA nem estatística: a mesma entrada com a mesma versão produz sempre a mesma saída (BR-015).
// O extrator é honesto sobre o que não reconhece — não interpreta obrigações, não resolve referências
// entre cláusulas ("conforme o item 3.2"), não lê números por extenso sem algarismo e não entende
// tabelas; o que ele devolve é sempre uma SUGESTÃO com o trecho literal de onde veio, e só vale como
// fato depois da validação humana.
package extract

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

// Version identifica as regras deste extrator. Muda sempre que um padrão ou critério muda.
const Version = "regras-pt-1.0.0"

// Tipos de extração (document_extractions.kind).
const (
	KindMonetaryValue = "monetary_value"
	KindPercentage    = "percentage"
	KindPenalty       = "penalty"
	KindInterest      = "interest"
	KindDeadline      = "deadline"
	KindDate          = "date"
	KindCancellation  = "cancellation"
	KindAdjustment    = "adjustment"
	KindTermination   = "termination"
	KindObligation    = "obligation"
)

// Unidades (document_extractions.unit).
const (
	UnitCurrency        = "currency"
	UnitPercent         = "percent"
	UnitPercentPerDay   = "percent_per_day"
	UnitPercentPerMonth = "percent_per_month"
	UnitPercentPerYear  = "percent_per_year"
	UnitDays            = "days"
	UnitBusinessDays    = "business_days"
	UnitMonths          = "months"
	UnitYears           = "years"
	UnitDate            = "date"
	UnitText            = "text"
)

// Finding é uma sugestão de extração. Start e End delimitam o termo reconhecido e ExcerptStart e
// ExcerptEnd o trecho (frase) que o contém; todos contam caracteres Unicode no texto da página.
type Finding struct {
	Kind         string
	Unit         string
	Start        int
	End          int
	Matched      string
	ExcerptStart int
	ExcerptEnd   int
	Excerpt      string
	Amount       *decimal.Decimal
	Currency     string
	// Rate é o percentual em pontos percentuais: 2,49% é 2.49.
	Rate     *decimal.Decimal
	Quantity *int
	Date     *time.Time
	// Confidence é a confiança da regra que reconheceu o termo (0 a 1): mede quão específico é o
	// padrão e o contexto, não a probabilidade de o documento estar certo.
	Confidence decimal.Decimal
	// Rule nomeia o padrão que produziu a sugestão, para explicar a origem.
	Rule string
}

const (
	maxExcerptRunes = 420
	maxPerPage      = 400
	// minConditionWords é o mínimo de palavras para uma frase sem número ser sugerida como condição.
	minConditionWords = 6
)

var (
	confSpecific = decimal.RequireFromString("0.90")
	confGeneric  = decimal.RequireFromString("0.75")
	confDate     = decimal.RequireFromString("0.70")
	confText     = decimal.RequireFromString("0.50")
)

var (
	moneyPattern = regexp.MustCompile(
		`(?i)(R\$|US\$|€)\s?(\d{1,3}(?:\.\d{3})+|\d+)(?:,(\d{1,6}))?|\b(\d{1,3}(?:\.\d{3})+|\d+)(?:,(\d{1,6}))?\s+rea(?:l|is)\b`)
	percentPattern = regexp.MustCompile(
		`(?i)(\d{1,3}(?:\.\d{3})*|\d+)(?:([.,])(\d{1,8}))?\s?(?:%|(?:\([^)\n]{1,60}\)\s*)?por\s+cento)`)
	durationPattern = regexp.MustCompile(
		`(?i)\b(\d{1,4})\s*(?:\([^)\n]{1,60}\)\s*)?(dias\s+úteis|dia\s+útil|dias\s+corridos|dias|dia|meses|mês|anos|ano)\b`)
	settlementPattern = regexp.MustCompile(`\bD\s?\+\s?(\d{1,3})\b`)
	numericDate       = regexp.MustCompile(`\b(\d{2})/(\d{2})/(\d{4})\b`)
	writtenDate       = regexp.MustCompile(
		`(?i)\b(\d{1,2})(?:º|°)?\s+de\s+(janeiro|fevereiro|março|abril|maio|junho|julho|agosto|setembro|outubro|novembro|dezembro)\s+de\s+(\d{4})\b`)
	perMonth = regexp.MustCompile(`(?i)^\s*(?:\([^)\n]{1,60}\)\s*)?(?:ao\s+mês|a\.\s?m\.|mensal|mensais|por\s+mês)`)
	perDay   = regexp.MustCompile(`(?i)^\s*(?:\([^)\n]{1,60}\)\s*)?(?:ao\s+dia|a\.\s?d\.|diári[oa]s?|por\s+dia)`)
	perYear  = regexp.MustCompile(`(?i)^\s*(?:\([^)\n]{1,60}\)\s*)?(?:ao\s+ano|a\.\s?a\.|anual|anuais|por\s+ano)`)
)

var months = map[string]time.Month{
	"janeiro": time.January, "fevereiro": time.February, "março": time.March, "abril": time.April,
	"maio": time.May, "junho": time.June, "julho": time.July, "agosto": time.August,
	"setembro": time.September, "outubro": time.October, "novembro": time.November, "dezembro": time.December,
}

// keyword liga um termo de contexto a um tipo. A ordem define a prioridade no empate de distância.
type keyword struct {
	kind    string
	pattern *regexp.Regexp
}

var keywords = []keyword{
	{KindPenalty, regexp.MustCompile(`(?i)\bmultas?\b|\bpenalidades?\b|cláusula\s+penal`)},
	{KindInterest, regexp.MustCompile(`(?i)\bjuros\b|\bmora\b|\bmoratóri[oa]s?\b`)},
	{KindAdjustment, regexp.MustCompile(
		`(?i)\breajust\p{L}*|correção\s+monetária|atualização\s+monetária|\bIPCA\b|\bIGP-?M\b|\bINPC\b|\bSELIC\b`)},
	{KindCancellation, regexp.MustCompile(`(?i)\bcancelament\p{L}*|\bcancelar\p{L}*|\bcancelad[oa]s?\b`)},
	{KindTermination, regexp.MustCompile(
		`(?i)\brescis\p{L}*|\brescind\p{L}*|\bresiliç\p{L}*|\bresilir\b|\bencerrament\p{L}*|\bdenúncia\b|aviso\s+prévio|\btérmino\b|\bextinção\b`)},
}

// conditionKinds são os tipos que, sem número na frase, ainda rendem uma sugestão textual.
var conditionKinds = map[string]bool{KindCancellation: true, KindAdjustment: true, KindTermination: true}

// Page devolve as sugestões de uma página, ordenadas pela posição no texto.
func Page(text string) []Finding {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	idx := newIndex(text)
	var found []Finding
	taken := []span{}
	free := func(s span) bool {
		for _, t := range taken {
			if s.start < t.end && t.start < s.end {
				return false
			}
		}
		return true
	}
	add := func(s span, f Finding) {
		taken = append(taken, s)
		found = append(found, idx.finish(s, f))
	}

	for _, m := range percentPattern.FindAllStringSubmatchIndex(text, -1) {
		s := span{m[0], m[1]}
		rate, ok := parsePercent(group(text, m, 1), group(text, m, 2), group(text, m, 3))
		if !ok || !free(s) {
			continue
		}
		unit := UnitPercent
		rest := text[s.end:]
		for _, period := range []struct {
			pattern *regexp.Regexp
			unit    string
		}{{perMonth, UnitPercentPerMonth}, {perDay, UnitPercentPerDay}, {perYear, UnitPercentPerYear}} {
			if loc := period.pattern.FindStringIndex(rest); loc != nil {
				unit = period.unit
				s.end += loc[1]
				break
			}
		}
		add(s, Finding{Kind: KindPercentage, Unit: unit, Rate: &rate, Rule: "percentual"})
	}
	for _, m := range moneyPattern.FindAllStringSubmatchIndex(text, -1) {
		s := span{m[0], m[1]}
		if !free(s) {
			continue
		}
		symbol, whole, cents := group(text, m, 1), group(text, m, 2), group(text, m, 3)
		currency := "BRL"
		if symbol == "" {
			whole, cents = group(text, m, 4), group(text, m, 5)
		} else if strings.EqualFold(symbol, "US$") {
			currency = "USD"
		} else if symbol == "€" {
			currency = "EUR"
		}
		amount, ok := parseAmount(whole, cents)
		if !ok {
			continue
		}
		add(s, Finding{Kind: KindMonetaryValue, Unit: UnitCurrency, Amount: &amount, Currency: currency, Rule: "valor monetário"})
	}
	for _, m := range numericDate.FindAllStringSubmatchIndex(text, -1) {
		s := span{m[0], m[1]}
		day, _ := strconv.Atoi(group(text, m, 1))
		month, _ := strconv.Atoi(group(text, m, 2))
		year, _ := strconv.Atoi(group(text, m, 3))
		if date, ok := civilDate(year, time.Month(month), day); ok && free(s) {
			add(s, Finding{Kind: KindDate, Unit: UnitDate, Date: &date, Rule: "data numérica"})
		}
	}
	for _, m := range writtenDate.FindAllStringSubmatchIndex(text, -1) {
		s := span{m[0], m[1]}
		day, _ := strconv.Atoi(group(text, m, 1))
		year, _ := strconv.Atoi(group(text, m, 3))
		month := months[strings.ToLower(group(text, m, 2))]
		if date, ok := civilDate(year, month, day); ok && free(s) {
			add(s, Finding{Kind: KindDate, Unit: UnitDate, Date: &date, Rule: "data por extenso"})
		}
	}
	for _, m := range durationPattern.FindAllStringSubmatchIndex(text, -1) {
		s := span{m[0], m[1]}
		quantity, err := strconv.Atoi(group(text, m, 1))
		if err != nil || !free(s) {
			continue
		}
		add(s, Finding{Kind: KindDeadline, Unit: durationUnit(group(text, m, 2)), Quantity: &quantity, Rule: "prazo"})
	}
	for _, m := range settlementPattern.FindAllStringSubmatchIndex(text, -1) {
		s := span{m[0], m[1]}
		quantity, err := strconv.Atoi(group(text, m, 1))
		if err != nil || !free(s) {
			continue
		}
		add(s, Finding{Kind: KindDeadline, Unit: UnitDays, Quantity: &quantity, Rule: "prazo de liquidação (D+n)"})
	}

	// O contexto da frase especializa o tipo: um percentual junto de "multa" é multa, e assim por diante.
	covered := map[[2]int]map[string]bool{}
	for i := range found {
		f := &found[i]
		excerptKey := [2]int{f.ExcerptStart, f.ExcerptEnd}
		if covered[excerptKey] == nil {
			covered[excerptKey] = map[string]bool{}
		}
		f.Confidence = confGeneric
		if f.Kind == KindDate {
			f.Confidence = confDate
			continue
		}
		if kind, ok := nearestKeyword(f.Excerpt, f.Start-f.ExcerptStart, f.End-f.ExcerptStart); ok {
			f.Kind = kind
			f.Confidence = confSpecific
			f.Rule += " em contexto de " + kindContext[kind]
			covered[excerptKey][kind] = true
		}
	}

	// Condições sem número: a frase que fala de cancelamento, reajuste ou encerramento é sugerida
	// como texto, para o humano ler e decidir.
	for _, k := range keywords {
		if !conditionKinds[k.kind] {
			continue
		}
		for _, loc := range k.pattern.FindAllStringIndex(text, -1) {
			s := span{loc[0], loc[1]}
			f := idx.finish(s, Finding{Kind: k.kind, Unit: UnitText, Confidence: confText,
				Rule: "condição textual de " + kindContext[k.kind]})
			key := [2]int{f.ExcerptStart, f.ExcerptEnd}
			if covered[key] == nil {
				covered[key] = map[string]bool{}
			}
			// Título de cláusula ("DO REAJUSTE.") não é condição: só frases com conteúdo são sugeridas.
			if covered[key][k.kind] || len(strings.Fields(f.Excerpt)) < minConditionWords {
				continue
			}
			covered[key][k.kind] = true
			found = append(found, f)
		}
	}

	sort.SliceStable(found, func(i, j int) bool {
		if found[i].Start != found[j].Start {
			return found[i].Start < found[j].Start
		}
		return found[i].Kind < found[j].Kind
	})
	if len(found) > maxPerPage {
		found = found[:maxPerPage]
	}
	return found
}

var kindContext = map[string]string{
	KindPenalty: "multa", KindInterest: "juros", KindAdjustment: "reajuste",
	KindCancellation: "cancelamento", KindTermination: "encerramento",
}

// nearestKeyword devolve o tipo do termo de contexto mais próximo do valor dentro do trecho.
// start e end são a posição do valor no trecho, em caracteres.
func nearestKeyword(excerpt string, start, end int) (string, bool) {
	best, bestDistance := "", -1
	for _, k := range keywords {
		for _, loc := range k.pattern.FindAllStringIndex(excerpt, -1) {
			ks := utf8.RuneCountInString(excerpt[:loc[0]])
			ke := utf8.RuneCountInString(excerpt[:loc[1]])
			distance := 0
			switch {
			case ke <= start:
				distance = start - ke
			case ks >= end:
				distance = ks - end
			}
			if bestDistance < 0 || distance < bestDistance {
				best, bestDistance = k.kind, distance
			}
		}
	}
	return best, bestDistance >= 0
}

func durationUnit(word string) string {
	word = strings.ToLower(strings.Join(strings.Fields(word), " "))
	switch {
	case strings.Contains(word, "útil"), strings.Contains(word, "úteis"):
		return UnitBusinessDays
	case strings.HasPrefix(word, "dia"):
		return UnitDays
	case strings.HasPrefix(word, "m"):
		return UnitMonths
	default:
		return UnitYears
	}
}

// parseAmount lê um valor no formato brasileiro ("1.234,56") sem passar por ponto flutuante.
func parseAmount(whole, fraction string) (decimal.Decimal, bool) {
	whole = strings.ReplaceAll(whole, ".", "")
	if whole == "" || len(whole) > 14 {
		return decimal.Decimal{}, false
	}
	text := whole
	if fraction != "" {
		text += "." + fraction
	}
	value, err := decimal.NewFromString(text)
	if err != nil {
		return decimal.Decimal{}, false
	}
	return value, true
}

// parsePercent aceita vírgula ou ponto como separador decimal ("2,49%" e "2.49%"). Um ponto seguido
// de exatamente três dígitos, sem vírgula, é ambíguo ("1.000%" pode ser mil ou um): nada é sugerido.
func parsePercent(whole, separator, fraction string) (decimal.Decimal, bool) {
	if strings.Contains(whole, ".") {
		if separator != "," {
			return decimal.Decimal{}, false
		}
		whole = strings.ReplaceAll(whole, ".", "")
	} else if separator == "." && len(fraction) == 3 {
		return decimal.Decimal{}, false
	}
	if len(whole) > 6 {
		return decimal.Decimal{}, false
	}
	text := whole
	if fraction != "" {
		text += "." + fraction
	}
	value, err := decimal.NewFromString(text)
	if err != nil || value.GreaterThan(decimal.NewFromInt(1000)) {
		return decimal.Decimal{}, false
	}
	return value, true
}

func civilDate(year int, month time.Month, day int) (time.Time, bool) {
	if year < 1900 || year > 2200 || month < time.January || month > time.December || day < 1 {
		return time.Time{}, false
	}
	date := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	if date.Day() != day || date.Month() != month {
		return time.Time{}, false
	}
	return date, true
}

func group(text string, match []int, n int) string {
	if 2*n+1 >= len(match) || match[2*n] < 0 {
		return ""
	}
	return text[match[2*n]:match[2*n+1]]
}

// span é um intervalo em bytes no texto da página.
type span struct{ start, end int }

// index converte posições em bytes para posições em caracteres e recorta a frase em torno de um termo.
type index struct {
	text   string
	runeAt []int // runeAt[b] = quantos caracteres há antes do byte b (definido nos inícios de caractere)
}

func newIndex(text string) *index {
	runeAt := make([]int, len(text)+1)
	n := 0
	for b := range text {
		runeAt[b] = n
		n++
	}
	runeAt[len(text)] = n
	return &index{text: text, runeAt: runeAt}
}

func (x *index) finish(s span, f Finding) Finding {
	es, ee := x.sentence(s)
	f.Start, f.End = x.runeAt[s.start], x.runeAt[s.end]
	f.Matched = x.text[s.start:s.end]
	f.ExcerptStart, f.ExcerptEnd = x.runeAt[es], x.runeAt[ee]
	f.Excerpt = x.text[es:ee]
	return f
}

// sentence devolve, em bytes, a frase que contém o termo: do fim da frase anterior ao fim desta,
// sem cortar números ("1.234,56") nem abreviações ("a.m.", "art. 5º"), limitada a maxExcerptRunes.
func (x *index) sentence(s span) (int, int) {
	text := x.text
	start := s.start
	for start > 0 {
		_, size := utf8.DecodeLastRuneInString(text[:start])
		if x.boundaryBefore(start) || x.runeAt[s.start]-x.runeAt[start-size] > maxExcerptRunes/2 {
			break
		}
		start -= size
	}
	end := s.end
	for end < len(text) {
		r, size := utf8.DecodeRuneInString(text[end:])
		if x.runeAt[end]-x.runeAt[s.end] > maxExcerptRunes/2 {
			break
		}
		if r == '\n' && strings.HasPrefix(text[end+size:], "\n") {
			break
		}
		end += size
		if isTerminator(r) && x.sentenceEndsAt(end) {
			break
		}
	}
	for start < s.start {
		r, size := utf8.DecodeRuneInString(text[start:])
		if !unicode.IsSpace(r) {
			break
		}
		start += size
	}
	for end > s.end {
		r, size := utf8.DecodeLastRuneInString(text[:end])
		if !unicode.IsSpace(r) {
			break
		}
		end -= size
	}
	return start, end
}

func isTerminator(r rune) bool {
	return r == '.' || r == ';' || r == '!' || r == '?'
}

// abbreviations são palavras cujo ponto final não encerra frase mesmo seguido de número ou maiúscula.
var abbreviations = map[string]bool{
	"art": true, "arts": true, "n": true, "nº": true, "inc": true, "cl": true, "fl": true, "fls": true,
	"p": true, "pág": true, "ltda": true, "cia": true, "sr": true, "sra": true, "dr": true, "dra": true,
}

// sentenceEndsAt diz se a pontuação final que termina em pos (em bytes) encerra uma frase: precisa
// ser seguida de espaço e de maiúscula, dígito ou abertura de trecho, ou do fim do texto. Pontuação
// colada no caractere seguinte ("1.234", "a.m.") não encerra.
func (x *index) sentenceEndsAt(pos int) bool {
	rest := x.text[pos:]
	if rest == "" {
		return true
	}
	if first, _ := utf8.DecodeRuneInString(rest); !unicode.IsSpace(first) {
		return false
	}
	rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
	if rest == "" {
		return true
	}
	before := x.text[:pos]
	last, size := utf8.DecodeLastRuneInString(before)
	if last == ';' || last == '!' || last == '?' {
		return true
	}
	word := before[:len(before)-size]
	if at := strings.LastIndexFunc(word, func(r rune) bool { return !unicode.IsLetter(r) && r != 'º' }); at >= 0 {
		_, skip := utf8.DecodeRuneInString(word[at:])
		word = word[at+skip:]
	}
	if abbreviations[strings.ToLower(word)] {
		return false
	}
	next, _ := utf8.DecodeRuneInString(rest)
	return unicode.IsUpper(next) || unicode.IsDigit(next) || next == '§' || next == '(' || next == '"' || next == '“'
}

// boundaryBefore diz se a posição pos (em bytes) é início de frase: o começo do texto, logo depois
// de um parágrafo em branco, ou depois de uma pontuação que encerra frase.
func (x *index) boundaryBefore(pos int) bool {
	if pos == 0 {
		return true
	}
	before := x.text[:pos]
	trimmed := strings.TrimRightFunc(before, unicode.IsSpace)
	gap := before[len(trimmed):]
	if trimmed == "" || strings.Count(gap, "\n") >= 2 {
		return true
	}
	if gap == "" {
		return false
	}
	last, _ := utf8.DecodeLastRuneInString(trimmed)
	return isTerminator(last) && x.sentenceEndsAt(len(trimmed))
}
