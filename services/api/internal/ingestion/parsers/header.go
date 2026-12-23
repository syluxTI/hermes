package parsers

import (
	"regexp"
	"strings"
	"unicode"
)

// A detecção de cabeçalho é a única heurística dos leitores tabulares e não altera o conteúdo:
// só aponta, em Table.HeaderRow, a linha que parece nomear as colunas. O mapeamento pode
// escolher outra.

const (
	// headerScanRows é quantas linhas do início da tabela são candidatas a cabeçalho.
	headerScanRows = 200
	// headerLookahead é quantas linhas depois da candidata são examinadas.
	headerLookahead = 10
)

var dateLikeRe = regexp.MustCompile(
	`^\d{1,4}[/\-.]\d{1,2}(?:[/\-.]\d{1,4})?(?:[ T]\d{1,2}:\d{2}(?::\d{2})?(?:[.,]\d+)?)?(?:Z|[+-]\d{2}:?\d{2})?$`)

var currencyPrefixes = []string{"R$", "US$", "U$", "$", "€", "BRL", "USD", "EUR"}
var signSuffixes = []string{"CR", "DB", "C", "D"}

// numberLike diz se a célula tem cara de valor numérico em qualquer estilo
// ("1.234,56", "-10.00", "R$ 5,00", "(12,30)", "100,00 D", "15%").
func numberLike(cell string) bool {
	s := strings.TrimSpace(cell)
	if s == "" {
		return false
	}
	upper := strings.ToUpper(s)
	for _, prefix := range currencyPrefixes {
		for _, sign := range []string{"", "-", "+", "("} {
			if strings.HasPrefix(upper, sign+prefix) {
				upper = sign + strings.TrimSpace(upper[len(sign)+len(prefix):])
				break
			}
		}
	}
	for _, suffix := range signSuffixes {
		if strings.HasSuffix(upper, suffix) && len(upper) > len(suffix) {
			rest := strings.TrimSpace(upper[:len(upper)-len(suffix)])
			if rest != "" && isDigitByte(rest[len(rest)-1]) {
				upper = rest
				break
			}
		}
	}
	digits := 0
	for _, r := range upper {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case strings.ContainsRune("+-.,()% \u00a0", r):
		default:
			return false
		}
	}
	return digits > 0
}

func isDigitByte(b byte) bool { return b >= '0' && b <= '9' }

// dateLike diz se a célula tem cara de data ("31/12/2026", "2026-12-31", "31.12.26 14:30").
func dateLike(cell string) bool {
	s := strings.TrimSpace(cell)
	if len(s) < 4 || len(s) > 35 {
		return false
	}
	return dateLikeRe.MatchString(s)
}

// textLike diz se a célula é um rótulo: tem letra e não tem cara de número nem de data.
func textLike(cell string) bool {
	if numberLike(cell) || dateLike(cell) {
		return false
	}
	for _, r := range cell {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// rowWidth é a posição da última célula preenchida mais um.
func rowWidth(row []string) int {
	for i := len(row) - 1; i >= 0; i-- {
		if row[i] != "" {
			return i + 1
		}
	}
	return 0
}

func filledCells(row []string) int {
	n := 0
	for _, cell := range row {
		if cell != "" {
			n++
		}
	}
	return n
}

// headerCandidate: ao menos duas células preenchidas e a grande maioria delas é rótulo.
func headerCandidate(row []string) bool {
	filled, labels := 0, 0
	for _, cell := range row {
		if cell == "" {
			continue
		}
		filled++
		if textLike(cell) {
			labels++
		}
	}
	return filled >= 2 && labels*10 >= filled*7
}

// dataRow diz se a linha parece dado da tabela cujo cabeçalho tem a largura dada:
// largura compatível e ao menos uma data ou número.
func dataRow(row []string, headerWidth int) bool {
	width := rowWidth(row)
	if width > headerWidth || width*2 < headerWidth || filledCells(row) < 2 {
		return false
	}
	for _, cell := range row {
		if cell != "" && (numberLike(cell) || dateLike(cell)) {
			return true
		}
	}
	return false
}

// detectHeaderRow devolve o índice da linha de cabeçalho, ou -1.
//
// Candidata é a linha de rótulos seguida de linhas de dados com largura compatível. Entre as
// candidatas vence a que tem mais linhas de dados logo abaixo (um par "Agência;Conta" do
// preâmbulo perde para o cabeçalho real); no empate vence a primeira.
func detectHeaderRow(rows [][]string) int {
	scan := min(len(rows), headerScanRows)
	best, bestScore := -1, 0
	for i := 0; i < scan; i++ {
		if !headerCandidate(rows[i]) {
			continue
		}
		width := rowWidth(rows[i])
		score := 0
		for j := i + 1; j < len(rows) && j <= i+headerLookahead; j++ {
			if dataRow(rows[j], width) {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	if best >= 0 {
		return best
	}
	// Tabela só com cabeçalho: a última linha é de rótulos e nada antes dela é tabela.
	last := len(rows) - 1
	if last < 0 || last >= headerScanRows || !headerCandidate(rows[last]) {
		return -1
	}
	for _, row := range rows[:last] {
		if filledCells(row) > 1 {
			return -1
		}
	}
	return last
}
