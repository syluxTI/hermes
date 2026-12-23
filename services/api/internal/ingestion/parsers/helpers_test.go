package parsers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// Todos os dados dos arquivos em testdata/ e dos gerados nos testes são fictícios.

func load(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return data
}

func mustParse(t testing.TB, p parsed.Parser, name string, data []byte) *parsed.File {
	t.Helper()
	file, err := p.Parse(context.Background(), parsed.Input{Name: name, Data: data})
	if err != nil {
		t.Fatalf("%s: erro inesperado: %v", name, err)
	}
	if file == nil {
		t.Fatalf("%s: leitor devolveu nil sem erro", name)
	}
	return file
}

func mustFail(t testing.TB, p parsed.Parser, name string, data []byte, want error) error {
	t.Helper()
	file, err := p.Parse(context.Background(), parsed.Input{Name: name, Data: data})
	if err == nil {
		t.Fatalf("%s: esperava erro %v, veio sucesso (%d tabelas, %d extratos)", name, want, len(file.Tables), len(file.Statements))
	}
	if !errors.Is(err, want) {
		t.Fatalf("%s: esperava erro %v, veio %v", name, want, err)
	}
	return err
}

func wantRows(t testing.TB, got, want [][]string) {
	t.Helper()
	if reflect.DeepEqual(got, want) {
		return
	}
	for i := 0; i < len(got) || i < len(want); i++ {
		var g, w []string
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if !reflect.DeepEqual(g, w) {
			t.Errorf("linha %d:\n  veio     %q\n  esperado %q", i, g, w)
		}
	}
	t.FailNow()
}

func wantInts(t testing.TB, label string, got, want []int) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: veio %v, esperado %v", label, got, want)
	}
}

func wantMeta(t testing.TB, file *parsed.File, key, want string) {
	t.Helper()
	if got := file.Meta[key]; got != want {
		t.Errorf("Meta[%q] = %q, esperado %q (meta: %v)", key, got, want, file.Meta)
	}
}

func wantWarning(t testing.TB, file *parsed.File, fragment string) {
	t.Helper()
	for _, w := range file.Warnings {
		if strings.Contains(w, fragment) {
			return
		}
	}
	t.Errorf("faltou aviso contendo %q; avisos: %q", fragment, file.Warnings)
}

func wantNoWarnings(t testing.TB, file *parsed.File) {
	t.Helper()
	if len(file.Warnings) != 0 {
		t.Errorf("não esperava avisos, vieram: %q", file.Warnings)
	}
}

// oneTable devolve a única tabela do arquivo.
func oneTable(t testing.TB, file *parsed.File) parsed.Table {
	t.Helper()
	if len(file.Tables) != 1 {
		t.Fatalf("esperava 1 tabela, vieram %d", len(file.Tables))
	}
	table := file.Tables[0]
	if len(table.Rows) != len(table.SourceRows) {
		t.Fatalf("Rows (%d) e SourceRows (%d) com tamanhos diferentes", len(table.Rows), len(table.SourceRows))
	}
	return table
}

// withLimits troca os tetos durante um teste.
func withLimits(t testing.TB, change func(*limitSet)) {
	t.Helper()
	saved := limits
	change(&limits)
	t.Cleanup(func() { limits = saved })
}
