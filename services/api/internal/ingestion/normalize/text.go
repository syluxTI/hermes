package normalize

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Limites de tamanho dos campos de texto do registro canônico, em caracteres.
const (
	MaxDescriptionLength = 500
	MaxNameLength        = 200
	MaxIdentifierLength  = 200
	MaxMovementTypeLen   = 60
)

// fold devolve o texto sem acento, em minúsculas e com espaços colapsados, para comparação.
// "Nº Doc." e "no doc" passam a ser iguais depois de keyOf.
func fold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range norm.NFKD.String(strings.ToValidUTF8(s, "")) {
		switch {
		case unicode.Is(unicode.Mn, r), unicode.Is(unicode.Cf, r):
			continue
		case unicode.IsSpace(r), unicode.IsControl(r):
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// keyOf reduz um rótulo a palavras de letras e dígitos separadas por um espaço:
// "Valor (R$)" → "valor", "CPF/CNPJ" → "cpf cnpj", "D/C" → "d c".
func keyOf(s string) string {
	folded := strings.NewReplacer("r$", " ", "us$", " ").Replace(fold(s))
	var b strings.Builder
	space := false
	for _, r := range folded {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
			continue
		}
		space = true
	}
	return b.String()
}

// cleanText normaliza texto livre: UTF-8 válido em NFC, sem caracteres de controle ou de
// formatação invisíveis, espaços colapsados e no máximo limit caracteres (corte por caractere,
// nunca no meio de uma sequência UTF-8).
func cleanText(s string, limit int) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	count := 0
	for _, r := range norm.NFC.String(strings.ToValidUTF8(s, "")) {
		switch {
		case unicode.Is(unicode.Cf, r):
			continue
		case unicode.IsSpace(r), unicode.IsControl(r):
			space = true
			continue
		}
		if space && count > 0 {
			if count+1 >= limit {
				break
			}
			b.WriteByte(' ')
			count++
		}
		space = false
		if count >= limit {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

// optionalText devolve ponteiro para o texto limpo, ou nil quando ele é vazio ou só um marcador de ausência.
func optionalText(s string, limit int) *string {
	text := cleanText(s, limit)
	switch text {
	case "", "-", "--", "---":
		return nil
	}
	return &text
}

func CleanText(s string, limit int) string {
	return cleanText(s, limit)
}

func Key(s string) string {
	return keyOf(s)
}
