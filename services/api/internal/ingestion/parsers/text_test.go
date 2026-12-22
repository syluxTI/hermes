package parsers

import (
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

func utf16Bytes(s string, bigEndian, bom bool) []byte {
	var out []byte
	if bom {
		if bigEndian {
			out = append(out, 0xFE, 0xFF)
		} else {
			out = append(out, 0xFF, 0xFE)
		}
	}
	for _, u := range utf16.Encode([]rune(s)) {
		if bigEndian {
			out = append(out, byte(u>>8), byte(u))
		} else {
			out = append(out, byte(u), byte(u>>8))
		}
	}
	return out
}

func TestDecodeText(t *testing.T) {
	const text = "Data;Descrição;Valor\nação – João;€ 1,00\n"
	cases := []struct {
		name     string
		data     []byte
		encoding string
		bom      bool
		want     string
		warnings int
	}{
		{"utf-8", []byte(text), encUTF8, false, text, 0},
		{"utf-8 com BOM", append([]byte{0xEF, 0xBB, 0xBF}, text...), encUTF8, true, text, 0},
		{"utf-16le com BOM", utf16Bytes(text, false, true), encUTF16LE, true, text, 0},
		{"utf-16be com BOM", utf16Bytes(text, true, true), encUTF16BE, true, text, 0},
		{"utf-16le sem BOM", utf16Bytes("Data;Valor\n01/12/2026;1,00\n", false, false), encUTF16LE, false, "Data;Valor\n01/12/2026;1,00\n", 1},
		{"utf-16 com byte solto", append(utf16Bytes("abc", false, true), 'x'), encUTF16LE, true, "abc", 1},
		{"windows-1252", []byte("a\xE7\xE3o \x96 Jo\xE3o \x80"), encWin1252, false, "ação – João €", 0},
		{"ascii", []byte("abc;def"), encUTF8, false, "abc;def", 0},
		// UTF-8 com um byte estragado no meio de muito texto acentuado continua UTF-8
		{"utf-8 com byte inválido", []byte(strings.Repeat("ação é útil; ", 10) + "\xFF fim"), encUTF8, false,
			strings.Repeat("ação é útil; ", 10) + "\uFFFD fim", 1},
	}
	for _, tc := range cases {
		got := decodeText(tc.data)
		if got.text != tc.want || got.encoding != tc.encoding || got.bom != tc.bom || len(got.warnings) != tc.warnings {
			t.Errorf("%s: veio (%q, %s, bom=%v, avisos=%q)", tc.name, got.text, got.encoding, got.bom, got.warnings)
		}
	}
}

func TestOFXUTF16(t *testing.T) {
	body := "OFXHEADER:100\r\nDATA:OFXSGML\r\nVERSION:102\r\nENCODING:UNICODE\r\nCHARSET:NONE\r\n\r\n" +
		"<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>BRL<BANKTRANLIST>" +
		"<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20261201[-3:BRT]<TRNAMT>1.00<FITID>1<MEMO>Ação – João</STMTTRN>" +
		"</BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
	data := utf16Bytes(body, false, true)
	if got := Detect("extrato.ofx", data); got != parsed.FormatOFX {
		t.Fatalf("Detect = %q", got)
	}
	file := mustParse(t, New(nil), "extrato.ofx", data)
	wantMeta(t, file, "encoding", "utf-16le")
	wantMeta(t, file, "ofx_version", "102")
	if got := file.Statements[0].Entries[0].Memo; got != "Ação – João" {
		t.Errorf("memo: %q", got)
	}
}
