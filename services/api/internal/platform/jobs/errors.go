package jobs

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

const maxErrorLength = 500

type permanentError struct {
	err error
}

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

// Permanent marca um erro que não adianta repetir: a tarefa vai direto para dead_letter.
// Permanent(nil) devolve nil.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &permanentError{err: err}
}

// IsPermanent informa se o erro (ou algum erro encadeado) foi marcado com Permanent.
func IsPermanent(err error) bool {
	var p *permanentError
	return errors.As(err, &p)
}

var secretPatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	// Credenciais embutidas em URL: postgres://usuario:senha@host
	{regexp.MustCompile(`(?i)([a-z][a-z0-9+.\-]*://)[^\s/@]*@`), `${1}[redigido]@`},
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[a-z0-9._~+/=\-]{8,}`), `${1} [redigido]`},
	{regexp.MustCompile(`(?i)\b(password|passwd|senha|secret|segredo|token|api[_-]?key|apikey|authorization|credential|credencial)("?\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s,;&]+)`), `${1}${2}[redigido]`},
}

// sanitizeError prepara a mensagem que vai para last_error e para o log: remove padrões conhecidos de
// segredo, achata quebras de linha e trunca. É uma rede de proteção por padrão textual, não uma garantia:
// handlers não devem colocar segredo nem dado sensível em mensagem de erro.
func sanitizeError(msg string) string {
	for _, p := range secretPatterns {
		msg = p.re.ReplaceAllString(msg, p.repl)
	}
	msg = strings.Join(strings.Fields(msg), " ")
	if utf8.RuneCountInString(msg) > maxErrorLength {
		runes := []rune(msg)
		msg = string(runes[:maxErrorLength-1]) + "…"
	}
	return msg
}
