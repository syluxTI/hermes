package parsers

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// Nomes de codificação registrados em Meta["encoding"].
const (
	encUTF8    = "utf-8"
	encUTF16LE = "utf-16le"
	encUTF16BE = "utf-16be"
	encWin1252 = "windows-1252"
)

var (
	bomUTF8    = []byte{0xEF, 0xBB, 0xBF}
	bomUTF16LE = []byte{0xFF, 0xFE}
	bomUTF16BE = []byte{0xFE, 0xFF}
)

// decoded é o resultado da decodificação de um arquivo de texto para UTF-8.
type decoded struct {
	text     string
	encoding string
	bom      bool
	warnings []string
}

// decodeText converte os bytes de um arquivo de texto em UTF-8.
// BOM manda; sem BOM, UTF-8 válido é UTF-8, UTF-16 é reconhecido pelo padrão de bytes nulos
// e o restante é lido como Windows-1252 (que cobre o Latin-1 imprimível).
func decodeText(data []byte) decoded {
	switch {
	case bytes.HasPrefix(data, bomUTF8):
		out := decodeUTF8OrFallback(data[len(bomUTF8):])
		out.bom = true
		return out
	case bytes.HasPrefix(data, bomUTF16LE):
		out := decodeUTF16(data[2:], false)
		out.bom = true
		return out
	case bytes.HasPrefix(data, bomUTF16BE):
		out := decodeUTF16(data[2:], true)
		out.bom = true
		return out
	}
	if bigEndian, ok := guessUTF16(data); ok {
		out := decodeUTF16(data, bigEndian)
		out.warnings = append(out.warnings,
			"O arquivo não tem marca de ordem de bytes; a codificação UTF-16 foi deduzida pelo conteúdo.")
		return out
	}
	return decodeUTF8OrFallback(data)
}

func decodeUTF8OrFallback(data []byte) decoded {
	if utf8.Valid(data) {
		return decoded{text: string(data), encoding: encUTF8}
	}
	// Um arquivo UTF-8 com poucos bytes estragados não deve virar texto ilegível inteiro:
	// quando as sequências multibyte válidas dominam, mantém UTF-8 e marca o que se perdeu.
	valid, invalid := utf8Stats(data)
	if valid > 0 && valid >= invalid*8 {
		return decoded{
			text:     strings.ToValidUTF8(string(data), "\uFFFD"),
			encoding: encUTF8,
			warnings: []string{"O arquivo é UTF-8 com bytes inválidos; eles foram substituídos pelo caractere \uFFFD."},
		}
	}
	return decoded{
		text:     decodeWin1252(data),
		encoding: encWin1252,
		warnings: nil,
	}
}

// utf8Stats conta sequências multibyte válidas e bytes inválidos.
func utf8Stats(data []byte) (valid, invalid int) {
	for i := 0; i < len(data); {
		if data[i] < utf8.RuneSelf {
			i++
			continue
		}
		r, size := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && size <= 1 {
			invalid++
			i++
			continue
		}
		valid++
		i += size
	}
	return valid, invalid
}

func decodeWin1252(data []byte) string {
	out, err := charmap.Windows1252.NewDecoder().Bytes(data)
	if err != nil {
		// O decodificador de página de código de um byte não falha; a conversão direta
		// byte a byte (Latin-1) é só a rede de segurança.
		runes := make([]rune, len(data))
		for i, b := range data {
			runes[i] = rune(b)
		}
		return string(runes)
	}
	return string(out)
}

func decodeUTF16(data []byte, bigEndian bool) decoded {
	out := decoded{encoding: encUTF16LE}
	if bigEndian {
		out.encoding = encUTF16BE
	}
	if len(data)%2 == 1 {
		data = data[:len(data)-1]
		out.warnings = append(out.warnings, "O arquivo UTF-16 termina com um byte solto, que foi descartado.")
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		if bigEndian {
			units[i] = uint16(data[2*i])<<8 | uint16(data[2*i+1])
		} else {
			units[i] = uint16(data[2*i]) | uint16(data[2*i+1])<<8
		}
	}
	out.text = string(utf16.Decode(units))
	return out
}

// guessUTF16 reconhece UTF-16 sem BOM: em texto ocidental, um dos bytes de cada par é zero.
func guessUTF16(data []byte) (bigEndian, ok bool) {
	sample := data[:min(len(data), 4096)]
	if len(sample) < 8 {
		return false, false
	}
	pairs := len(sample) / 2
	var zeroEven, zeroOdd int
	for i := 0; i < pairs; i++ {
		if sample[2*i] == 0 {
			zeroEven++
		}
		if sample[2*i+1] == 0 {
			zeroOdd++
		}
	}
	switch {
	case zeroOdd*10 >= pairs*7 && zeroEven*20 <= pairs:
		return false, true
	case zeroEven*10 >= pairs*7 && zeroOdd*20 <= pairs:
		return true, true
	}
	return false, false
}

// looksBinary diz se um texto já decodificado tem cara de conteúdo binário: proporção alta
// de caracteres de controle (inclusive nulos) e de substituição.
func looksBinary(text string) bool {
	sample := text[:min(len(text), 64<<10)]
	if sample == "" {
		return false
	}
	var total, bad int
	for _, r := range sample {
		total++
		switch {
		case r == '\t' || r == '\n' || r == '\r' || r == '\f':
		case r == utf8.RuneError || unicode.IsControl(r):
			bad++
		}
	}
	return bad*20 > total
}

// sniffText decodifica uma amostra do arquivo e diz se ela é texto.
func sniffText(data []byte) (string, bool) {
	sample := data[:min(len(data), 256<<10)]
	if len(bytes.TrimSpace(sample)) == 0 {
		return "", false
	}
	text := decodeText(sample).text
	if looksBinary(text) {
		return "", false
	}
	return text, true
}

// cleanCell remove espaços das pontas, a marca de ordem de bytes e os caracteres de controle
// (exceto quebra de linha e tabulação internas). O restante do texto fica como veio.
func cleanCell(s string) string {
	clean := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf || c == 0x7F || (c < 0x20 && c != '\n' && c != '\t') {
			clean = false
			break
		}
	}
	if !clean {
		s = strings.Map(func(r rune) rune {
			switch {
			case r == '\n' || r == '\t':
				return r
			case r == '\uFEFF' || unicode.IsControl(r):
				return -1
			}
			return r
		}, s)
	}
	return strings.TrimSpace(s)
}

// trimBOMSpace descarta BOM UTF-8 e espaços iniciais, para testar assinaturas de formato.
func trimBOMSpace(data []byte) []byte {
	data = bytes.TrimPrefix(data, bomUTF8)
	return bytes.TrimLeft(data, " \t\r\n\f\x00")
}
