package parsers

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"strings"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// Detect identifica o formato de um arquivo pelo conteúdo; a extensão do nome só desempata
// quando o conteúdo não decide (por exemplo, quando head traz só o começo do arquivo).
//
// head pode ser o arquivo inteiro ou o seu início. Com o arquivo inteiro a detecção de XLSX e
// XLS é exata (confere xl/workbook.xml no ZIP e o fluxo Workbook no contêiner OLE2); com um
// trecho, ela usa o que estiver visível e recorre à extensão.
//
// Enganos tratados: ".xls" que é texto delimitado ou HTML com tabela devolve FormatCSV (o
// leitor CSV extrai a tabela do HTML); XLSX protegido por senha devolve FormatXLSX (o leitor
// responde ErrEncrypted); ZIP ou OLE2 que não é planilha devolve FormatUnknown.
func Detect(name string, head []byte) parsed.Format {
	if len(head) == 0 {
		return parsed.FormatUnknown
	}
	byExt := extensionFormat(name)

	switch {
	case hasOLE2Magic(head):
		return detectOLE2(head, byExt)
	case hasZipMagic(head):
		return detectZip(head, byExt)
	}

	start := trimBOMSpace(head)
	if bytes.HasPrefix(start, []byte("%PDF-")) {
		return parsed.FormatPDF
	}
	// O padrão PDF admite lixo antes da assinatura, desde que ela esteja no primeiro kB.
	if at := bytes.Index(head[:min(len(head), 1024)], []byte("%PDF-")); at > 0 {
		if _, isText := sniffText(head[:at]); !isText {
			return parsed.FormatPDF
		}
	}

	text, isText := sniffText(head)
	if !isText {
		return parsed.FormatUnknown
	}
	switch {
	case looksLikeOFX(text):
		return parsed.FormatOFX
	case looksLikeHTML(text):
		// A tabela pode estar além do trecho recebido: nesse caso a extensão decide.
		if hasHTMLTable(text) || (len(head) >= 256<<10 && byExt != parsed.FormatUnknown) {
			return parsed.FormatCSV
		}
		return parsed.FormatUnknown
	case looksLikeXML(text):
		// XML que não é OFX (nota fiscal, planilha XML do Excel 2003) não é tabela de texto.
		return parsed.FormatUnknown
	case delimitedConfidence(text):
		return parsed.FormatCSV
	case byExt == parsed.FormatCSV:
		// Texto sem colunas reconhecíveis, mas declarado como CSV/TXT: uma coluna por linha.
		return parsed.FormatCSV
	}
	return parsed.FormatUnknown
}

// looksLikeOFX reconhece o cabeçalho OFX 1.x ("OFXHEADER:"), a instrução de processamento do
// OFX 2.x ("<?OFX") ou a tag raiz, tolerando BOM, espaços e XML antes dela.
func looksLikeOFX(text string) bool {
	head := strings.ToUpper(text[:min(len(text), 16<<10)])
	trimmed := strings.TrimLeft(strings.TrimPrefix(head, "\uFEFF"), " \t\r\n")
	if strings.HasPrefix(trimmed, "OFXHEADER") {
		return true
	}
	return strings.Contains(head, "<?OFX") || ofxBodyRe.MatchString(head)
}

func looksLikeXML(text string) bool {
	head := strings.TrimLeft(strings.TrimPrefix(text, "\uFEFF"), " \t\r\n")
	return strings.HasPrefix(head, "<?xml") || strings.HasPrefix(head, "<?XML")
}

// detectOLE2 distingue XLS de XLSX cifrado e de outros documentos OLE2 (DOC, MSG, PPT).
func detectOLE2(head []byte, byExt parsed.Format) parsed.Format {
	workbook, encrypted, err := isWorkbookContainer(head)
	switch {
	case err != nil:
		// Diretório ilegível: trecho parcial do arquivo ou contêiner danificado. Com extensão
		// de planilha, o leitor correspondente dirá que o arquivo está corrompido.
		if byExt == parsed.FormatXLS || byExt == parsed.FormatXLSX {
			return byExt
		}
		return parsed.FormatUnknown
	case workbook:
		return parsed.FormatXLS
	case encrypted:
		return parsed.FormatXLSX
	}
	return parsed.FormatUnknown
}

// detectZip distingue XLSX de outros ZIP (DOCX, PPTX, arquivo compactado qualquer).
func detectZip(head []byte, byExt parsed.Format) parsed.Format {
	if reader, err := zip.NewReader(bytes.NewReader(head), int64(len(head))); err == nil {
		for _, f := range reader.File {
			switch zipName(f.Name) {
			case "xl/workbook.xml":
				return parsed.FormatXLSX
			}
		}
		for _, f := range reader.File {
			// Pasta de trabalho em caminho fora do padrão, apontada pelos relacionamentos.
			name := zipName(f.Name)
			if strings.HasPrefix(name, "xl/") && strings.HasSuffix(name, ".xml") && strings.Contains(name, "workbook") {
				return parsed.FormatXLSX
			}
		}
		return parsed.FormatUnknown
	}
	// Sem o diretório central (trecho parcial ou ZIP truncado), valem os nomes dos cabeçalhos
	// locais que estiverem visíveis. Eles são achados pela assinatura, porque o tamanho de
	// cada entrada pode estar só no descritor que vem depois dos dados.
	sawOther := false
	for pos, seen := 0, 0; pos+30 <= len(head) && seen < 4096; seen++ {
		next := bytes.Index(head[pos:], zipMagic)
		if next < 0 {
			break
		}
		pos += next
		if pos+30 > len(head) {
			break
		}
		nameLen := int(binary.LittleEndian.Uint16(head[pos+26:]))
		if pos+30+nameLen > len(head) {
			break
		}
		name := zipName(string(head[pos+30 : pos+30+nameLen]))
		switch {
		case strings.HasPrefix(name, "xl/"):
			return parsed.FormatXLSX
		case strings.HasPrefix(name, "word/") || strings.HasPrefix(name, "ppt/"):
			return parsed.FormatUnknown
		case name != "[content_types].xml" && !strings.HasPrefix(name, "_rels/") && !strings.HasPrefix(name, "docprops/"):
			sawOther = true
		}
		pos += 30 + nameLen
	}
	if byExt == parsed.FormatXLSX && !sawOther {
		return parsed.FormatXLSX
	}
	return parsed.FormatUnknown
}
