package migrate

import (
	"os"
	"path/filepath"
	"testing"
)

func writeMigration(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatalf("escrita de %s falhou: %v", name, err)
	}
}

func TestLoadOrdersByVersion(t *testing.T) {
	dir := t.TempDir()
	writeMigration(t, dir, "0002_segunda.up.sql", "SELECT 2;")
	writeMigration(t, dir, "0002_segunda.down.sql", "SELECT -2;")
	writeMigration(t, dir, "0001_primeira.up.sql", "SELECT 1;")
	writeMigration(t, dir, "0001_primeira.down.sql", "SELECT -1;")
	writeMigration(t, dir, "leiame.txt", "ignorar")

	migrations, err := Load(dir)
	if err != nil {
		t.Fatalf("carga falhou: %v", err)
	}
	if len(migrations) != 2 {
		t.Fatalf("esperadas 2 migrações, obtidas %d", len(migrations))
	}
	if migrations[0].Version != "0001" || migrations[1].Version != "0002" {
		t.Fatalf("ordem incorreta: %s, %s", migrations[0].Version, migrations[1].Version)
	}
	if migrations[0].Name != "primeira" {
		t.Fatalf("nome incorreto: %s", migrations[0].Name)
	}
	if migrations[0].DownSQL == "" {
		t.Fatal("arquivo down não foi carregado")
	}
}

func TestLoadRequiresUpFile(t *testing.T) {
	dir := t.TempDir()
	writeMigration(t, dir, "0001_somente_down.down.sql", "SELECT 1;")
	if _, err := Load(dir); err == nil {
		t.Fatal("migração sem arquivo up deveria falhar")
	}
}

func TestChecksumChangesWithContent(t *testing.T) {
	first := t.TempDir()
	writeMigration(t, first, "0001_teste.up.sql", "SELECT 1;")
	second := t.TempDir()
	writeMigration(t, second, "0001_teste.up.sql", "SELECT 2;")

	a, err := Load(first)
	if err != nil {
		t.Fatalf("carga falhou: %v", err)
	}
	b, err := Load(second)
	if err != nil {
		t.Fatalf("carga falhou: %v", err)
	}
	if a[0].Checksum == b[0].Checksum {
		t.Fatal("conteúdos diferentes produziram o mesmo checksum")
	}
}

func TestLatestReturnsHighestVersion(t *testing.T) {
	dir := t.TempDir()
	writeMigration(t, dir, "0001_a.up.sql", "SELECT 1;")
	writeMigration(t, dir, "0007_b.up.sql", "SELECT 7;")
	writeMigration(t, dir, "0003_c.up.sql", "SELECT 3;")

	latest, err := Latest(dir)
	if err != nil {
		t.Fatalf("consulta falhou: %v", err)
	}
	if latest != "0007" {
		t.Fatalf("versão mais recente incorreta: %s", latest)
	}
}

func TestLoadFailsOnMissingDirectory(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "inexistente")); err == nil {
		t.Fatal("diretório inexistente deveria falhar")
	}
}
