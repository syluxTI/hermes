package tenancy

import (
	"strings"
	"unicode"
)

// NormalizeTaxID remove a pontuação usual do CNPJ (ponto, barra, hífen e espaços) e converte
// para maiúsculas. Qualquer outro caractere é preservado para que a validação o recuse.
func NormalizeTaxID(value string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(value) {
		if r == '.' || r == '/' || r == '-' || unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ValidCNPJ confere formato e dígitos verificadores do CNPJ numérico e do alfanumérico
// (vigente desde julho de 2026): 12 posições A–Z/0–9 seguidas de 2 dígitos verificadores.
func ValidCNPJ(value string) bool {
	id := NormalizeTaxID(value)
	if len(id) != 14 {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		digit := ch >= '0' && ch <= '9'
		letter := ch >= 'A' && ch <= 'Z'
		if !digit && !(letter && i < 12) {
			return false
		}
	}
	if strings.Count(id, id[:1]) == len(id) {
		return false
	}
	return cnpjCheckDigit(id[:12]) == id[12] && cnpjCheckDigit(id[:13]) == id[13]
}

// cnpjCheckDigit aplica o módulo 11 com pesos de 2 a 9 da direita para a esquerda.
// O valor de cada caractere é o código ASCII menos 48, o que mantém os dígitos como estão
// e dá às letras os valores 17 (A) a 42 (Z).
func cnpjCheckDigit(base string) byte {
	sum, weight := 0, 2
	for i := len(base) - 1; i >= 0; i-- {
		sum += int(base[i]-'0') * weight
		weight++
		if weight > 9 {
			weight = 2
		}
	}
	if rest := sum % 11; rest >= 2 {
		return byte('0' + 11 - rest)
	}
	return '0'
}
