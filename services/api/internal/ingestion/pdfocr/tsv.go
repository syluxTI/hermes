package pdfocr

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// Word é uma palavra reconhecida, com posição em pixels na imagem renderizada da página.
type Word struct {
	Text                   string
	Left, Top              int
	Width, Height          int
	Block, Paragraph, Line int
	// Confidence vai de 0 a 1. Scored é falso quando o motor não atribuiu confiança (conf −1).
	Confidence float64
	Scored     bool
}

// RecognizedPage é uma página reconhecida, com as palavras posicionadas.
type RecognizedPage struct {
	parsed.OCRPage
	// Width e Height são as dimensões da imagem reconhecida, em pixels.
	Width, Height int
	// DPI é a resolução da renderização.
	DPI   int
	Words []Word
}

// WordRecognizer é o que um motor oferece além de parsed.OCREngine para permitir a
// reconstrução de tabelas: palavras posicionadas e reconhecimento só das páginas pedidas.
type WordRecognizer interface {
	// RecognizePages reconhece as páginas indicadas (numeradas a partir de 1); nil significa todas.
	RecognizePages(ctx context.Context, pdf []byte, pages []int) ([]RecognizedPage, error)
}

var errUnexpectedTSV = errors.New("saída do Tesseract em formato inesperado")

// tsvColumns é o número de colunas do TSV do Tesseract:
// level page_num block_num par_num line_num word_num left top width height conf text.
const tsvColumns = 12

// parseTSV lê a saída TSV do Tesseract. Só as linhas de nível 5 são palavras; a de nível 1
// traz as dimensões da página.
func parseTSV(data []byte) (words []Word, width, height int, err error) {
	rows := 0
	for _, raw := range strings.Split(string(data), "\n") {
		raw = strings.TrimRight(raw, "\r")
		if raw == "" {
			continue
		}
		// O texto é a última coluna e é o único campo livre.
		fields := strings.SplitN(raw, "\t", tsvColumns)
		if len(fields) < tsvColumns-1 {
			return nil, 0, 0, errUnexpectedTSV
		}
		if fields[0] == "level" {
			continue
		}
		var n [10]int
		for i := range n {
			v, convErr := strconv.Atoi(strings.TrimSpace(fields[i]))
			if convErr != nil {
				return nil, 0, 0, errUnexpectedTSV
			}
			n[i] = v
		}
		rows++
		switch n[0] {
		case 1:
			width, height = n[8], n[9]
		case 5:
			if len(fields) < tsvColumns {
				continue
			}
			text := strings.TrimSpace(fields[11])
			if text == "" {
				continue
			}
			w := Word{
				Text: text, Left: n[6], Top: n[7], Width: n[8], Height: n[9],
				Block: n[2], Paragraph: n[3], Line: n[4],
			}
			if conf, convErr := strconv.ParseFloat(strings.TrimSpace(fields[10]), 64); convErr == nil && conf >= 0 {
				if conf > 100 {
					conf = 100
				}
				w.Confidence, w.Scored = conf/100, true
			}
			words = append(words, w)
		}
	}
	if rows == 0 && len(strings.TrimSpace(string(data))) > 0 && !strings.HasPrefix(string(data), "level\t") {
		return nil, 0, 0, errUnexpectedTSV
	}
	return words, width, height, nil
}

// assemblePage monta texto, linhas e confiança de uma página a partir das palavras.
// A confiança é a média das confianças das palavras pontuadas.
func assemblePage(number int, words []Word, width, height, dpi int) RecognizedPage {
	page := RecognizedPage{Width: width, Height: height, DPI: dpi, Words: words}
	page.Number = number
	page.Lines = []string{}
	var sum float64
	scored := 0
	for start := 0; start < len(words); {
		end := start + 1
		for end < len(words) && words[end].Block == words[start].Block &&
			words[end].Paragraph == words[start].Paragraph && words[end].Line == words[start].Line {
			end++
		}
		parts := make([]string, 0, end-start)
		for _, w := range words[start:end] {
			parts = append(parts, w.Text)
			if w.Scored {
				sum += w.Confidence
				scored++
			}
		}
		page.Lines = append(page.Lines, strings.Join(parts, " "))
		start = end
	}
	page.Text = strings.Join(page.Lines, "\n")
	if scored > 0 {
		page.Confidence = sum / float64(scored)
	}
	return page
}
