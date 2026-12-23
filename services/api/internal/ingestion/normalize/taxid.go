package normalize

import "strings"

type taxIDResult int

const (
	taxIDAbsent  taxIDResult = iota // vazio ou mascarado: fica nulo, sem aviso
	taxIDValid                      // dígitos verificadores conferem
	taxIDInvalid                    // não é CPF nem CNPJ válido: fica nulo, com aviso
)

// normalizeTaxID limpa a pontuação e confere os dígitos verificadores de CPF (11 dígitos) e de
// CNPJ (14 posições, numérico ou alfanumérico).
//
// Documento mascarado, como "***.123.456-**" ou "XXX.123.456-XX", é comum em extrato e não é
// erro: o resultado é taxIDAbsent.
func normalizeTaxID(raw string) (string, taxIDResult) {
	var b strings.Builder
	masked := false
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		switch {
		case r >= '0' && r <= '9', r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r == '*' || r == '•' || r == '#' || r == '?' || r == '●':
			masked = true
		case r == '.' || r == '-' || r == '/' || r == ' ' || r == '\u00a0':
		default:
			return "", taxIDInvalid
		}
	}
	id := b.String()
	if id == "" || masked {
		return "", taxIDAbsent
	}
	if validCPF(id) || validCNPJ(id) {
		return id, taxIDValid
	}
	// "XXX.123.456-XX": letras que são só X em documento que não fecha são máscara, não documento.
	if strings.Contains(id, "X") && strings.Trim(id, "X0123456789") == "" {
		return "", taxIDAbsent
	}
	return "", taxIDInvalid
}

func sameChar(s string) bool {
	for i := 1; i < len(s); i++ {
		if s[i] != s[0] {
			return false
		}
	}
	return true
}

func validCPF(id string) bool {
	if len(id) != 11 || !allDigits(id) || sameChar(id) {
		return false
	}
	for check := 9; check <= 10; check++ {
		sum := 0
		for i := 0; i < check; i++ {
			sum += int(id[i]-'0') * (check + 1 - i)
		}
		digit := (sum * 10) % 11
		if digit == 10 {
			digit = 0
		}
		if digit != int(id[check]-'0') {
			return false
		}
	}
	return true
}

// cnpjCheckDigits calcula os dois dígitos verificadores das 12 primeiras posições de um CNPJ.
// Vale para o CNPJ numérico e para o alfanumérico: o valor de cada caractere é o código ASCII
// menos 48 ('0' → 0, 'A' → 17), com pesos de 2 a 9 da direita para a esquerda e módulo 11.
func cnpjCheckDigits(base string) (int, int) {
	digit := func(s string) int {
		sum, weight := 0, 2
		for i := len(s) - 1; i >= 0; i-- {
			sum += int(s[i]-'0') * weight
			weight++
			if weight > 9 {
				weight = 2
			}
		}
		if rest := sum % 11; rest >= 2 {
			return 11 - rest
		}
		return 0
	}
	first := digit(base)
	second := digit(base + string(rune('0'+first)))
	return first, second
}

func validCNPJ(id string) bool {
	if len(id) != 14 || sameChar(id) || !isDigit(id[12]) || !isDigit(id[13]) {
		return false
	}
	for i := 0; i < 12; i++ {
		if !isDigit(id[i]) && !isUpper(id[i]) {
			return false
		}
	}
	first, second := cnpjCheckDigits(id[:12])
	return first == int(id[12]-'0') && second == int(id[13]-'0')
}

type TaxIDStatus int

const (
	TaxIDAbsent TaxIDStatus = iota
	TaxIDValid
	TaxIDInvalid
)

func TaxID(raw string) (string, TaxIDStatus) {
	id, result := normalizeTaxID(raw)
	switch result {
	case taxIDValid:
		return id, TaxIDValid
	case taxIDInvalid:
		return id, TaxIDInvalid
	}
	return id, TaxIDAbsent
}
