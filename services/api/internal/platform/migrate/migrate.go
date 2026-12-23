package migrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

type Migration struct {
	Version string
	Name    string
	UpSQL   string
	DownSQL string
	// Checksum é o SHA-256 do arquivo up com os finais de linha normalizados para LF: o mesmo
	// arquivo tem o mesmo checksum num checkout Windows (CRLF) e num build Linux (LF).
	Checksum string
	// RawChecksum é o SHA-256 dos bytes do arquivo como estão no disco. Só difere de Checksum
	// quando o arquivo tem CRLF.
	RawChecksum string
	// crlfChecksum é o SHA-256 do mesmo conteúdo com todos os finais de linha em CRLF.
	crlfChecksum string
}

// Matches diz se o checksum gravado em schema_migrations corresponde a este arquivo. Além do
// checksum normalizado, aceita o dos bytes brutos e o da variante CRLF: bancos migrados antes da
// normalização gravaram o checksum do arquivo como estava no disco de quem migrou (CRLF num
// checkout Windows, LF num build Linux), e o conteúdo é o mesmo nos três casos.
func (m Migration) Matches(applied string) bool {
	return applied == m.Checksum || applied == m.RawChecksum || applied == m.crlfChecksum
}

var filePattern = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.(up|down)\.sql$`)

func Load(dir string) ([]Migration, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("diretório de migrações inacessível (%s): %w", dir, err)
	}
	byVersion := map[string]*Migration{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		match := filePattern.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		version, name, direction := match[1], match[2], match[3]
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("leitura de %s falhou: %w", entry.Name(), err)
		}
		m, ok := byVersion[version]
		if !ok {
			m = &Migration{Version: version, Name: name}
			byVersion[version] = m
		}
		if direction == "up" {
			m.UpSQL = string(content)
			raw := sha256.Sum256(content)
			m.RawChecksum = hex.EncodeToString(raw[:])
			lf := bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
			canonical := sha256.Sum256(lf)
			m.Checksum = hex.EncodeToString(canonical[:])
			crlf := sha256.Sum256(bytes.ReplaceAll(lf, []byte("\n"), []byte("\r\n")))
			m.crlfChecksum = hex.EncodeToString(crlf[:])
		} else {
			m.DownSQL = string(content)
		}
	}
	out := make([]Migration, 0, len(byVersion))
	for _, m := range byVersion {
		if strings.TrimSpace(m.UpSQL) == "" {
			return nil, fmt.Errorf("migração %s não possui arquivo up", m.Version)
		}
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

func EnsureTable(ctx context.Context, conn *pgx.Conn) error {
	_, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    TEXT PRIMARY KEY,
			name       TEXT NOT NULL,
			checksum   TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`)
	return err
}

func Applied(ctx context.Context, conn *pgx.Conn) (map[string]string, error) {
	rows, err := conn.Query(ctx, "SELECT version, checksum FROM schema_migrations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var version, checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			return nil, err
		}
		out[version] = checksum
	}
	return out, rows.Err()
}

func Up(ctx context.Context, conn *pgx.Conn, dir string) ([]string, error) {
	migrations, err := Load(dir)
	if err != nil {
		return nil, err
	}
	if err := EnsureTable(ctx, conn); err != nil {
		return nil, err
	}
	applied, err := Applied(ctx, conn)
	if err != nil {
		return nil, err
	}

	var executed []string
	for _, m := range migrations {
		if checksum, ok := applied[m.Version]; ok {
			if !m.Matches(checksum) {
				return executed, fmt.Errorf("migração %s foi alterada após aplicada: checksum divergente", m.Version)
			}
			continue
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return executed, err
		}
		if _, err := tx.Exec(ctx, m.UpSQL); err != nil {
			_ = tx.Rollback(ctx)
			return executed, fmt.Errorf("migração %s_%s falhou: %w", m.Version, m.Name, err)
		}
		if _, err := tx.Exec(ctx,
			"INSERT INTO schema_migrations (version, name, checksum) VALUES ($1, $2, $3)",
			m.Version, m.Name, m.Checksum); err != nil {
			_ = tx.Rollback(ctx)
			return executed, err
		}
		if err := tx.Commit(ctx); err != nil {
			return executed, err
		}
		executed = append(executed, m.Version+"_"+m.Name)
	}
	return executed, nil
}

func Down(ctx context.Context, conn *pgx.Conn, dir string, steps int) ([]string, error) {
	migrations, err := Load(dir)
	if err != nil {
		return nil, err
	}
	if err := EnsureTable(ctx, conn); err != nil {
		return nil, err
	}
	applied, err := Applied(ctx, conn)
	if err != nil {
		return nil, err
	}

	var reverted []string
	for i := len(migrations) - 1; i >= 0 && steps > 0; i-- {
		m := migrations[i]
		if _, ok := applied[m.Version]; !ok {
			continue
		}
		if strings.TrimSpace(m.DownSQL) == "" {
			return reverted, fmt.Errorf("migração %s não possui arquivo down", m.Version)
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return reverted, err
		}
		if _, err := tx.Exec(ctx, m.DownSQL); err != nil {
			_ = tx.Rollback(ctx)
			return reverted, fmt.Errorf("reversão de %s falhou: %w", m.Version, err)
		}
		if _, err := tx.Exec(ctx, "DELETE FROM schema_migrations WHERE version = $1", m.Version); err != nil {
			_ = tx.Rollback(ctx)
			return reverted, err
		}
		if err := tx.Commit(ctx); err != nil {
			return reverted, err
		}
		reverted = append(reverted, m.Version+"_"+m.Name)
		steps--
	}
	return reverted, nil
}

func Latest(dir string) (string, error) {
	migrations, err := Load(dir)
	if err != nil {
		return "", err
	}
	if len(migrations) == 0 {
		return "", nil
	}
	return migrations[len(migrations)-1].Version, nil
}
