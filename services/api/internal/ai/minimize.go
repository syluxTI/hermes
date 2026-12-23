package ai

import (
	"fmt"
	"regexp"
	"strings"
)

// Minimização (BR-106): o que sai para o provedor é só o que a finalidade usa, e identificadores de
// pessoa, empresa e conta são mascarados antes do envio.

var identifierPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\d{2}\.?\d{3}\.?\d{3}/?\d{4}-?\d{2}`), // CNPJ
	regexp.MustCompile(`\d{3}\.?\d{3}\.?\d{3}-?\d{2}`),        // CPF
	regexp.MustCompile(`\d{4,}-[0-9xX]`),                      // conta ou agência com dígito verificador
	regexp.MustCompile(`\d{8,}`),                              // sequência longa: conta, cartão, chave, protocolo
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// maskIdentifiers troca por asterisco os dígitos de CPF, CNPJ, números de conta e sequências longas
// de dígitos. O comprimento do texto não muda: a posição de qualquer trecho continua a mesma no
// original, o que permite conferir contra o documento um trecho devolvido pelo modelo.
// É uma heurística por formato: identificador escrito por extenso ou fora desses formatos não é detectado.
func maskIdentifiers(text string) string {
	if text == "" {
		return text
	}
	out := []byte(text)
	for _, pattern := range identifierPatterns {
		for _, loc := range pattern.FindAllIndex(out, -1) {
			// Um trecho colado em outros dígitos é parte de um número maior, tratado pelo último padrão.
			if (loc[0] > 0 && isDigit(out[loc[0]-1])) || (loc[1] < len(out) && isDigit(out[loc[1]])) {
				continue
			}
			for i := loc[0]; i < loc[1]; i++ {
				if isDigit(out[i]) || out[i] == 'x' || out[i] == 'X' {
					out[i] = '*'
				}
			}
		}
	}
	return string(out)
}

// pseudonyms troca nomes de contraparte por rótulos estáveis dentro de uma mesma requisição: o modelo
// consegue ver que dois registros têm a mesma contraparte sem receber o nome dela.
type pseudonyms struct {
	labels map[string]string
}

func newPseudonyms() *pseudonyms { return &pseudonyms{labels: map[string]string{}} }

func (p *pseudonyms) label(name *string) *string {
	if name == nil {
		return nil
	}
	key := strings.ToLower(strings.Join(strings.Fields(*name), " "))
	if key == "" {
		return nil
	}
	label, ok := p.labels[key]
	if !ok {
		label = fmt.Sprintf("CONTRAPARTE-%d", len(p.labels)+1)
		p.labels[key] = label
	}
	return &label
}
