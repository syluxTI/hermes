package parsers

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// Robustez: nenhum leitor pode entrar em panic nem travar, qualquer que seja a entrada.
// Os leitores convertem panic em ErrCorrupted (para não derrubar o processo), mas aqui um
// panic convertido conta como falha do teste: é defeito a corrigir, não comportamento aceito.

const robustTimeout = 30 * time.Second * orcamentoFator

type seedFile struct {
	name string
	data []byte
}

// robustSeeds reúne todos os fixtures e alguns arquivos gerados.
func robustSeeds(t testing.TB) []seedFile {
	t.Helper()
	var seeds []seedFile
	err := filepath.WalkDir("testdata", func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || strings.HasSuffix(path, ".py") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		seeds = append(seeds, seedFile{name: filepath.ToSlash(path), data: data})
		return nil
	})
	check(t, err)
	if len(seeds) < 30 {
		t.Fatalf("esperava ao menos 30 fixtures, achei %d", len(seeds))
	}

	seeds = append(seeds, seedFile{"gerado/simples.xlsx", sampleXLSX(t)})
	f := excelize.NewFile()
	set(t, f, "Sheet1", "A1", "segredo")
	seeds = append(seeds, seedFile{"gerado/senha.xlsx", xlsxBytes(t, f, excelize.Options{Password: "x"})})
	seeds = append(seeds, seedFile{"gerado/bruto.xlsx", rawXLSX(t, rawParts(rawSheet(
		`<sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" s="1"><v>46357</v></c><c r="C1" t="e"><v>#N/A</v></c></row></sheetData><mergeCells><mergeCell ref="A1:B1"/></mergeCells>`)))})
	seeds = append(seeds, seedFile{"gerado/sintetico.xls", buildBIFF(t, biffBookSpec{
		sst: func(g *biffStream) {
			g.rec(biffSST, u32(1), u32(1), u16(3), ustr("abc", true))
		},
		sheets: []biffSheetSpec{{name: "S", body: func(s *biffStream) {
			s.rec(biffLabelSST, cellHead(0, 0, xfGeneral), u32(0))
			s.rec(biffNumber, cellHead(0, 1, xfDate), f64(46357))
			s.rec(biffMulRK, u16(1), u16(0), u16(xfGeneral), rkInt(1, false), u16(xfGeneral), rkInt(2, true), u16(1))
			s.rec(biffFormula, formulaRec(2, 0, xfGeneral, []byte{0, 0, 0, 0, 0, 0, 0xFF, 0xFF}))
			s.rec(biffString, u16(2), ustr("ok", false))
			s.rec(biffMergedCells, u16(1), u16(0), u16(1), u16(0), u16(1))
		}}},
	})})
	seeds = append(seeds, seedFile{"gerado/biff5.xls", buildBIFF(t, biffBookSpec{version: biffVersion5, sheets: []biffSheetSpec{{name: "S", body: func(s *biffStream) {
		s.rec(biffLabel, cellHead(0, 0, xfGeneral), u16(3), []byte("abc"))
	}}}})})
	return seeds
}

// checkInvariants confere o que todo resultado bem-sucedido precisa respeitar.
func checkInvariants(t testing.TB, label string, file *parsed.File) {
	t.Helper()
	fail := func(format string, args ...any) {
		t.Helper()
		t.Fatalf("%s: %s", label, fmt.Sprintf(format, args...))
	}
	if file == nil {
		fail("resultado nulo sem erro")
	}
	if len(file.Tables) == 0 && len(file.Statements) == 0 {
		fail("sucesso sem tabela nem extrato")
	}
	valid := func(where, s string) {
		if !utf8.ValidString(s) {
			fail("texto fora de UTF-8 em %s: %q", where, s)
		}
	}
	for _, w := range file.Warnings {
		valid("aviso", w)
	}
	for k, v := range file.Meta {
		valid("meta "+k, v)
	}
	for ti, table := range file.Tables {
		if len(table.Rows) == 0 {
			fail("tabela %d vazia", ti)
		}
		if len(table.Rows) != len(table.SourceRows) {
			fail("tabela %d: %d linhas e %d origens", ti, len(table.Rows), len(table.SourceRows))
		}
		if table.HeaderRow < -1 || table.HeaderRow >= len(table.Rows) {
			fail("tabela %d: HeaderRow %d fora da faixa", ti, table.HeaderRow)
		}
		for ri, row := range table.Rows {
			if filledCells(row) == 0 {
				fail("tabela %d: linha %d totalmente vazia", ti, ri)
			}
			if table.SourceRows[ri] < 1 {
				fail("tabela %d: linha de origem %d", ti, table.SourceRows[ri])
			}
			for _, cell := range row {
				valid("célula", cell)
				if cell != cleanCell(cell) {
					fail("tabela %d: célula com espaço nas pontas ou caractere de controle: %q", ti, cell)
				}
			}
		}
	}
	for si, st := range file.Statements {
		if st.Entries == nil {
			fail("extrato %d com Entries nulo", si)
		}
		for ei, entry := range st.Entries {
			if entry.Raw == nil {
				fail("extrato %d, lançamento %d com Raw nulo", si, ei)
			}
			if entry.Amount != "" {
				if _, _, ok := normalizeOFXAmount(entry.Amount); !ok {
					fail("extrato %d, lançamento %d com valor não decimal %q", si, ei, entry.Amount)
				}
			}
			for k, v := range entry.Raw {
				valid("raw "+k, v)
			}
		}
	}
}

// exercise passa a entrada por todos os leitores e pelo despachante, com limite de tempo.
func exercise(t testing.TB, label, name string, data []byte) {
	t.Helper()
	type outcome struct {
		who  string
		file *parsed.File
		err  error
	}
	done := make(chan []outcome, 1)
	go func() {
		ctx := context.Background()
		in := parsed.Input{Name: name, Data: data}
		var results []outcome
		for who, p := range map[string]parsed.Parser{"despachante": New(nil), "OFX": OFX{}, "CSV": CSV{}, "XLSX": XLSX{}, "XLS": XLS{}} {
			file, err := p.Parse(ctx, in)
			results = append(results, outcome{who, file, err})
		}
		_ = Detect(name, data)
		_ = Detect("", data)
		done <- results
	}()
	select {
	case results := <-done:
		for _, r := range results {
			where := label + " / " + r.who
			if r.err != nil {
				if strings.Contains(r.err.Error(), "falha interna") {
					t.Fatalf("%s: panic dentro do leitor: %v", where, r.err)
				}
				if r.file != nil {
					t.Fatalf("%s: erro acompanhado de resultado", where)
				}
				continue
			}
			checkInvariants(t, where, r.file)
		}
	case <-time.After(robustTimeout):
		t.Fatalf("%s: leitor não terminou em %s (%d bytes)", label, robustTimeout, len(data))
	}
}

func TestSeedsParseCleanly(t *testing.T) {
	// Sanidade do próprio teste de robustez: cada fixture passa pelos leitores sem panic.
	for _, seed := range robustSeeds(t) {
		exercise(t, seed.name, seed.name, seed.data)
	}
}

func TestTruncationsNeverPanic(t *testing.T) {
	for _, seed := range robustSeeds(t) {
		step := 1
		if len(seed.data) > 1500 {
			step = len(seed.data) / 200
		}
		for cut := 0; cut < len(seed.data); cut += step {
			exercise(t, fmt.Sprintf("%s cortado em %d", seed.name, cut), seed.name, seed.data[:cut])
		}
	}
}

func TestMutationsNeverPanic(t *testing.T) {
	rounds := 250
	if testing.Short() {
		rounds = 40
	}
	rng := rand.New(rand.NewSource(20261222))
	for _, seed := range robustSeeds(t) {
		if len(seed.data) == 0 {
			continue
		}
		for round := 0; round < rounds; round++ {
			data := append([]byte(nil), seed.data...)
			switch round % 5 {
			case 0, 1: // troca de alguns bytes
				for n := 1 + rng.Intn(8); n > 0; n-- {
					data[rng.Intn(len(data))] = byte(rng.Intn(256))
				}
			case 2: // bytes extremos em sequência (campos de tamanho e contagem)
				at := rng.Intn(len(data))
				for i := at; i < len(data) && i < at+4; i++ {
					data[i] = 0xFF
				}
			case 3: // remoção de um trecho
				at := rng.Intn(len(data))
				end := min(len(data), at+1+rng.Intn(64))
				data = append(data[:at], data[end:]...)
			case 4: // repetição de um trecho
				at := rng.Intn(len(data))
				end := min(len(data), at+1+rng.Intn(64))
				chunk := append([]byte(nil), data[at:end]...)
				data = append(data[:end], append(chunk, data[end:]...)...)
			}
			exercise(t, fmt.Sprintf("%s mutação %d", seed.name, round), seed.name, data)
		}
	}
}

func TestRandomBytesNeverPanic(t *testing.T) {
	rng := rand.New(rand.NewSource(424242))
	prefixes := [][]byte{
		nil,
		ole2Magic,
		zipMagic,
		[]byte("OFXHEADER:100\r\nCHARSET:1252\r\n<OFX>"),
		[]byte("<?xml version=\"1.0\"?><?OFX OFXHEADER=\"200\"?><OFX><STMTRS><STMTTRN>"),
		[]byte("a;b;c\n\""),
		[]byte("<html><table><tr><td>"),
		{0xFF, 0xFE},
		{0xEF, 0xBB, 0xBF},
		[]byte("%PDF-"),
	}
	names := []string{"a.ofx", "a.csv", "a.xlsx", "a.xls", "a.pdf", "a", "a.txt"}
	for round := 0; round < 600; round++ {
		prefix := prefixes[round%len(prefixes)]
		body := make([]byte, rng.Intn(4096))
		rng.Read(body)
		if round%3 == 0 {
			// só caracteres de marcação, para exercitar os analisadores de texto
			const alphabet = "<>/\"';,|\t\r\n&#=[]:.-0123456789OFXSTMTRNabc "
			for i := range body {
				body[i] = alphabet[int(body[i])%len(alphabet)]
			}
		}
		exercise(t, fmt.Sprintf("aleatório %d", round), names[round%len(names)], append(append([]byte(nil), prefix...), body...))
	}
}

// TestPathologicalInputs cobre entradas montadas para estourar tempo ou memória.
func TestPathologicalInputs(t *testing.T) {
	cases := map[string][]byte{
		"csv com 200 mil aspas abertas":   []byte(strings.Repeat("a;\"b\n", 200_000)),
		"csv com um campo de 8 MB":        []byte("a;b\n1;" + strings.Repeat("x", 8<<20) + "\n"),
		"csv só de delimitadores":         []byte(strings.Repeat(";", 1<<20)),
		"csv só de aspas":                 []byte(strings.Repeat("\"", 1<<20)),
		"csv só de quebras de linha":      []byte(strings.Repeat("\r\n", 1<<20)),
		"ofx com 300 mil tags abertas":    []byte("OFXHEADER:100\n<OFX>" + strings.Repeat("<A>", 300_000)),
		"ofx com 300 mil sinais de menor": []byte("OFXHEADER:100\n<OFX><MEMO>" + strings.Repeat("<", 300_000) + "</OFX>"),
		"ofx com 100 mil lançamentos vazios": []byte("OFXHEADER:100\n<OFX><STMTRS><BANKTRANLIST>" +
			strings.Repeat("<STMTTRN>", 100_000) + "</BANKTRANLIST></STMTRS></OFX>"),
		"ofx com 200 mil tags repetidas no mesmo lançamento": []byte("OFXHEADER:100\n<OFX><STMTRS><BANKTRANLIST><STMTTRN>" +
			strings.Repeat("<MEMO>x", 200_000) + "</STMTTRN></BANKTRANLIST></STMTRS></OFX>"),
		"html com 200 mil células":    []byte("<html><table>" + strings.Repeat("<tr><td>1<td>2", 100_000)),
		"html com tags sem fim":       []byte("<html><table><tr><td>" + strings.Repeat("<", 500_000)),
		"html com colspan gigantesco": []byte(`<html><table><tr><td colspan="999999999">x</td></tr></table>`),
	}
	for label, data := range cases {
		start := time.Now()
		exercise(t, label, "entrada.csv", data)
		orcamento := 15 * time.Second * orcamentoFator
		if elapsed := time.Since(start); elapsed > orcamento {
			t.Errorf("%s: levou %s, acima do orçamento de %s", label, elapsed, orcamento)
		}
	}

	// Colspan gigantesco respeita o teto de colunas em vez de alocar um bilhão de células.
	_, err := CSV{}.Parse(context.Background(), parsed.Input{Name: "x.xls", Data: cases["html com colspan gigantesco"]})
	if err != nil && !errors.Is(err, ErrLimitExceeded) {
		t.Errorf("colspan gigantesco: erro inesperado %v", err)
	}
}

// Alvos de fuzzing nativo. Sem -fuzz, rodam só com as sementes.
//
//	go test ./internal/ingestion/parsers -run '^$' -fuzz FuzzDispatcher -fuzztime 30s

func FuzzDispatcher(f *testing.F) {
	for _, seed := range robustSeeds(f) {
		if len(seed.data) <= 8<<10 {
			f.Add(seed.name, seed.data)
		}
	}
	f.Fuzz(func(t *testing.T, name string, data []byte) {
		file, err := New(nil).Parse(context.Background(), parsed.Input{Name: name, Data: data})
		if err != nil {
			if strings.Contains(err.Error(), "falha interna") {
				t.Fatalf("panic dentro do leitor: %v", err)
			}
			return
		}
		checkInvariants(t, "fuzz", file)
	})
}

func FuzzReaders(f *testing.F) {
	for i, seed := range robustSeeds(f) {
		if len(seed.data) <= 8<<10 {
			f.Add(uint8(i), seed.data)
		}
	}
	readers := []parsed.Parser{OFX{}, CSV{}, XLSX{}, XLS{}}
	f.Fuzz(func(t *testing.T, which uint8, data []byte) {
		file, err := readers[int(which)%len(readers)].Parse(context.Background(), parsed.Input{Name: "fuzz", Data: data})
		if err != nil {
			if strings.Contains(err.Error(), "falha interna") {
				t.Fatalf("panic dentro do leitor: %v", err)
			}
			return
		}
		checkInvariants(t, "fuzz", file)
	})
}
