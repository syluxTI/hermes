package pdfocr

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// O próprio binário de teste faz as vezes de tesseract e de pdftoppm quando
// PDFOCR_BINARIO_FALSO está definido: assim a execução de processos, os tempos limite e a
// limpeza do diretório de trabalho são testados em qualquer sistema, sem os programas reais.
func TestMain(m *testing.M) {
	if modo := os.Getenv("PDFOCR_BINARIO_FALSO"); modo != "" {
		os.Exit(binarioFalso(modo, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func binarioFalso(modo string, args []string) int {
	tem := func(alvo string) bool {
		for _, a := range args {
			if a == alvo {
				return true
			}
		}
		return false
	}
	cwd, _ := os.Getwd()
	switch {
	case tem("--list-langs"):
		fmt.Println(`List of available languages in "/usr/share/tesseract-ocr/5/tessdata/" (3):`)
		fmt.Println("eng")
		fmt.Println("osd")
		if modo != "semidioma" {
			fmt.Println("por")
		}
		return 0
	case tem("--version"):
		fmt.Println("tesseract 5.3.0")
		fmt.Println(" leptonica-1.82.0")
		return 0
	case tem("-png"):
		if os.Getenv("OMP_THREAD_LIMIT") != "1" || !strings.Contains(cwd, "hermes-ocr-") {
			fmt.Fprintln(os.Stderr, "ambiente de execução inesperado")
			return 3
		}
		if _, err := os.Stat("entrada.pdf"); err != nil {
			fmt.Fprintln(os.Stderr, "entrada ausente")
			return 3
		}
		switch modo {
		case "renderfalha":
			fmt.Fprintf(os.Stderr, "Syntax Error: Couldn't read xref table\nI/O Error: Couldn't open file '%s/entrada.pdf'\n", cwd)
			return 1
		case "semimagem":
			return 0
		}
		if err := os.WriteFile(args[len(args)-1]+".png", []byte("png"), 0o600); err != nil {
			return 3
		}
		return 0
	case tem("stdout"):
		switch modo {
		case "lento":
			time.Sleep(time.Minute)
			return 0
		case "ocrfalha":
			fmt.Fprintf(os.Stderr, "Error opening data file %s/tessdata/por.traineddata\nPlease make sure the TESSDATA_PREFIX environment variable is set\n", cwd)
			return 1
		case "tsvinvalido":
			fmt.Println("isto não é TSV")
			return 0
		}
		if _, err := os.Stat(args[0]); err != nil {
			fmt.Fprintln(os.Stderr, "imagem ausente")
			return 3
		}
		data, err := os.ReadFile(os.Getenv("PDFOCR_TSV"))
		if err != nil {
			return 3
		}
		os.Stdout.Write(data)
		return 0
	case tem("-v"):
		fmt.Fprintln(os.Stderr, "pdftoppm version 22.12.0")
		if modo == "versao99" {
			return 99
		}
		return 0
	}
	return 2
}
