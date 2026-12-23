package engine

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// fold devolve o texto em maiúsculas, sem acentos, com tudo que não é letra ou dígito virando espaço.
func fold(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToUpper(r))
		default:
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// tokens devolve as palavras distintas do texto normalizado, em ordem alfabética.
func tokens(s string, minLen int) []string {
	seen := map[string]bool{}
	var out []string
	for _, word := range strings.Fields(fold(s)) {
		if len(word) < minLen || seen[word] {
			continue
		}
		seen[word] = true
		out = append(out, word)
	}
	sort.Strings(out)
	return out
}

// jaccard mede a sobreposição de dois conjuntos ordenados de palavras: interseção sobre união.
func jaccard(a, b []string) (intersection, union int) {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			intersection++
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return intersection, len(a) + len(b) - intersection
}

// identifier normaliza um identificador externo: só letras e dígitos, em maiúsculas.
func identifier(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToUpper(r))
		}
	}
	return b.String()
}

const (
	// minIdentifierLength: identificador mais curto que isso coincide por acaso com facilidade.
	minIdentifierLength = 3
	// minEmbeddedIdentifierLength vale para identificador procurado dentro de texto livre.
	minEmbeddedIdentifierLength = 5
)

func hasDigit(s string) bool {
	return strings.IndexFunc(s, unicode.IsDigit) >= 0
}

// embeddedIdentifiers extrai de um texto livre os trechos que podem ser um identificador: cada
// palavra separada por espaço, sem a pontuação interna, e cada pedaço alfanumérico dela.
func embeddedIdentifiers(text string) []string {
	var out []string
	add := func(candidate string) {
		if len(candidate) >= minEmbeddedIdentifierLength && hasDigit(candidate) {
			out = append(out, candidate)
		}
	}
	for _, word := range strings.Fields(text) {
		add(identifier(word))
		for _, piece := range strings.Fields(fold(word)) {
			add(piece)
		}
	}
	return out
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Só o padrão com a palavra "parcela" conta: "10/03" solto em um histórico bancário costuma ser data.
var installmentWord = regexp.MustCompile(`PARC(?:ELA)?\.?\s*(\d{1,3})(?:\s*(?:DE|/)\s*(\d{1,3}))?`)

// parseInstallment procura "PARC 3/12" ou "PARCELA 3 DE 12" em um texto livre.
func parseInstallment(text string) *installmentRef {
	upper := strings.ToUpper(norm.NFC.String(text))
	m := installmentWord.FindStringSubmatch(upper)
	if m == nil {
		return nil
	}
	number, _ := strconv.Atoi(m[1])
	total := 0
	if m[2] != "" {
		total, _ = strconv.Atoi(m[2])
	}
	if number < 1 || (total != 0 && total < number) {
		return nil
	}
	return &installmentRef{number: number, total: total}
}
