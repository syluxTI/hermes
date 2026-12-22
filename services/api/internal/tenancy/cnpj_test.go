package tenancy

import (
	"crypto/rand"
	"testing"
)

// cnpjDigits recalcula os dígitos verificadores com as tabelas de pesos explícitas da Receita Federal,
// de propósito por um caminho diferente do código de produção.
func cnpjDigits(base string) string {
	first := []int{5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
	second := []int{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
	digit := func(text string, weights []int) string {
		sum := 0
		for i, weight := range weights {
			sum += (int(text[i]) - 48) * weight
		}
		rest := sum % 11
		if rest < 2 {
			return "0"
		}
		return string(rune('0' + 11 - rest))
	}
	d1 := digit(base, first)
	return d1 + digit(base+d1, second)
}

// randomCNPJ gera um CNPJ válido e praticamente único, numérico ou alfanumérico.
func randomCNPJ(t testing.TB, alphanumeric bool) string {
	t.Helper()
	alphabet := "0123456789"
	if alphanumeric {
		alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	}
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("aleatoriedade indisponível: %v", err)
	}
	base := make([]byte, 12)
	for i, b := range raw {
		base[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(base) + cnpjDigits(string(base))
}

func TestValidCNPJ(t *testing.T) {
	valid := []string{
		"00.000.000/0001-91", // Banco do Brasil
		"33.000.167/0001-01", // Petrobras
		"00000000000191",
		"12.ABC.345/01DE-35", // exemplo oficial do CNPJ alfanumérico
		"12abc34501de35",
		" 12ABC34501DE35 ",
	}
	for _, value := range valid {
		if !ValidCNPJ(value) {
			t.Errorf("CNPJ válido recusado: %q", value)
		}
	}
	invalid := []string{
		"",
		"00.000.000/0001-90", // dígito verificador errado
		"33.000.167/0001-10", // dígitos trocados
		"12.ABC.345/01DE-36", // alfanumérico com dígito errado
		"12ABC34501DE3A",     // letra em posição de dígito verificador
		"12ABC34501DEA5",
		"0000000000019",   // 13 posições
		"000000000001910", // 15 posições
		"00000000000000",  // sequência repetida
		"11111111111111",
		"12.ÁBC.345/01DE-35", // caractere fora de A–Z
		"12_ABC34501DE35",
	}
	for _, value := range invalid {
		if ValidCNPJ(value) {
			t.Errorf("CNPJ inválido aceito: %q", value)
		}
	}
}

func TestValidCNPJMatchesIndependentCalculation(t *testing.T) {
	for i := 0; i < 400; i++ {
		id := randomCNPJ(t, i%2 == 1)
		if !ValidCNPJ(id) {
			t.Fatalf("CNPJ com dígitos calculados à parte foi recusado: %s", id)
		}
		// Alterar um dígito verificador sempre invalida.
		wrong := []byte(id)
		wrong[13] = '0' + (wrong[13]-'0'+1)%10
		if ValidCNPJ(string(wrong)) {
			t.Fatalf("CNPJ com dígito verificador adulterado foi aceito: %s", wrong)
		}
	}
}

func TestNormalizeTaxID(t *testing.T) {
	cases := map[string]string{
		"12.abc.345/01de-35":   "12ABC34501DE35",
		" 00.000.000/0001-91 ": "00000000000191",
		"00000000000191":       "00000000000191",
		"12_345":               "12_345",
	}
	for input, want := range cases {
		if got := NormalizeTaxID(input); got != want {
			t.Errorf("NormalizeTaxID(%q) = %q, esperado %q", input, got, want)
		}
	}
}
