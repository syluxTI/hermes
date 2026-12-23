package migrate

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// O mesmo arquivo de migração tem de valer num checkout Windows (CRLF) e num build Linux (LF):
// sem isso, um banco migrado a partir de uma máquina recusa o binário construído na outra.
func TestChecksumIgnoresLineEndings(t *testing.T) {
	lf := t.TempDir()
	writeMigration(t, lf, "0001_teste.up.sql", "CREATE TABLE a (\n  id INT\n);\n")
	crlf := t.TempDir()
	writeMigration(t, crlf, "0001_teste.up.sql", "CREATE TABLE a (\r\n  id INT\r\n);\r\n")

	a, err := Load(lf)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Load(crlf)
	if err != nil {
		t.Fatal(err)
	}
	if a[0].Checksum != b[0].Checksum {
		t.Error("o checksum mudou só por causa do final de linha")
	}
	if a[0].Checksum != a[0].RawChecksum {
		t.Error("em arquivo LF o checksum bruto e o normalizado devem coincidir")
	}
	if b[0].Checksum == b[0].RawChecksum {
		t.Error("em arquivo CRLF o checksum bruto deve diferir do normalizado")
	}
	// Um CR solto no meio de um literal faz parte do conteúdo: não é final de linha.
	other := t.TempDir()
	writeMigration(t, other, "0001_teste.up.sql", "CREATE TABLE a (\n  id INT\r);\n")
	c, err := Load(other)
	if err != nil {
		t.Fatal(err)
	}
	if c[0].Checksum == a[0].Checksum {
		t.Error("conteúdo diferente não pode ter o mesmo checksum")
	}
}

// Contra o banco real, em esquema próprio e descartável: um banco migrado com arquivos CRLF aceita
// os mesmos arquivos em LF (e o inverso), mas continua recusando conteúdo alterado.
func TestUpAcceptsSameMigrationAcrossLineEndings(t *testing.T) {
	url := os.Getenv("HERMES_MIGRATION_URL")
	if url == "" {
		t.Skip("HERMES_MIGRATION_URL não definido")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("conexão administrativa falhou: %v", err)
	}
	defer conn.Close(ctx)

	schema := "migrate_eol_teste"
	if _, err := conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE; CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE") }()
	// schema_migrations e a tabela da migração nascem no esquema descartável, não em public.
	if _, err := conn.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatal(err)
	}

	body := "CREATE TABLE eol_teste (\n  id INT\n);\n"
	crlf := t.TempDir()
	writeMigration(t, crlf, "0001_teste.up.sql", strings.ReplaceAll(body, "\n", "\r\n"))
	lf := t.TempDir()
	writeMigration(t, lf, "0001_teste.up.sql", body)
	changed := t.TempDir()
	writeMigration(t, changed, "0001_teste.up.sql", strings.Replace(body, "INT", "BIGINT", 1))

	if executed, err := Up(ctx, conn, crlf); err != nil || len(executed) != 1 {
		t.Fatalf("aplicação a partir de CRLF: %v %v", executed, err)
	}
	if executed, err := Up(ctx, conn, lf); err != nil || len(executed) != 0 {
		t.Fatalf("o mesmo arquivo em LF deveria ser reconhecido como já aplicado: %v %v", executed, err)
	}
	if _, err := Up(ctx, conn, changed); err == nil || !strings.Contains(err.Error(), "checksum divergente") {
		t.Fatalf("conteúdo alterado deveria ser recusado, veio: %v", err)
	}

	// Banco migrado antes da normalização: guarda o checksum bruto do arquivo CRLF.
	loaded, err := Load(crlf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "UPDATE schema_migrations SET checksum = $1 WHERE version = '0001'", loaded[0].RawChecksum); err != nil {
		t.Fatal(err)
	}
	if _, err := Up(ctx, conn, crlf); err != nil {
		t.Fatalf("banco com checksum bruto antigo deveria aceitar o mesmo arquivo: %v", err)
	}
	// E o caso que quebraria um deploy: banco migrado de um checkout Windows (checksum bruto CRLF),
	// binário construído no Linux (arquivo LF).
	if _, err := Up(ctx, conn, lf); err != nil {
		t.Fatalf("banco migrado com CRLF deveria aceitar o mesmo arquivo em LF: %v", err)
	}
	if _, err := Up(ctx, conn, changed); err == nil {
		t.Fatal("conteúdo alterado deveria continuar recusado")
	}
}
