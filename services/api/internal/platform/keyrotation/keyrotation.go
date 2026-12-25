package keyrotation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/crypto"
)

type sealedColumn struct {
	Table         string
	IDColumn      string
	ValueColumn   string
	VersionColumn string
}

var sealedColumns = []sealedColumn{
	{Table: "users", IDColumn: "id", ValueColumn: "mfa_secret", VersionColumn: "mfa_key_version"},
	{Table: "instance_credentials", IDColumn: "id", ValueColumn: "encrypted_value", VersionColumn: "key_version"},
	{Table: "integration_credentials", IDColumn: "id", ValueColumn: "encrypted_payload", VersionColumn: "key_version"},
	{Table: "financial_accounts", IDColumn: "id", ValueColumn: "account_number_encrypted",
		VersionColumn: "account_number_key_version"},
}

type Options struct {
	FromVersion int
	ToVersion   int
	Batch       int
	Actor       string
	DryRun      bool
	Progress    func(format string, args ...any)
}

type Result struct {
	Pending  map[string]int
	Rotated  map[string]int
	Verified map[string]int
	Elapsed  time.Duration
	DryRun   bool
}

func Run(ctx context.Context, conn *pgx.Conn, cipher *crypto.Cipher, opts Options) (Result, error) {
	report := func(format string, args ...any) {
		if opts.Progress != nil {
			opts.Progress(format, args...)
		}
	}
	if opts.Batch < 1 || opts.Batch > 5000 {
		return Result{}, errors.New("o lote deve estar entre 1 e 5000 linhas")
	}
	if opts.ToVersion <= opts.FromVersion {
		return Result{}, fmt.Errorf("a versão nova (%d) precisa ser maior que a atual (%d)",
			opts.ToVersion, opts.FromVersion)
	}
	if cipher.Version() != opts.ToVersion {
		return Result{}, fmt.Errorf("a chave vigente é da versão %d, mas a rotação pede %d",
			cipher.Version(), opts.ToVersion)
	}
	if _, err := cipher.OpenVersion(nil, opts.FromVersion); errors.Is(err, crypto.ErrNoKeyForVersion) {
		return Result{}, fmt.Errorf("nenhuma chave configurada para a versão %d: sem ela nada pode ser decifrado",
			opts.FromVersion)
	}

	started := time.Now()
	result := Result{Rotated: map[string]int{}, Verified: map[string]int{}, DryRun: opts.DryRun}

	pending, err := CountPending(ctx, conn, opts.FromVersion)
	if err != nil {
		return result, err
	}
	result.Pending = pending
	total := 0
	for _, count := range pending {
		total += count
	}
	for _, column := range sealedColumns {
		report("  %-24s %6d linha(s) na versão %d", column.Table, pending[column.Table], opts.FromVersion)
	}
	if total == 0 {
		result.Elapsed = time.Since(started)
		return result, nil
	}
	if opts.DryRun {
		verified, err := Verify(ctx, conn, cipher, report)
		result.Verified = verified
		result.Elapsed = time.Since(started)
		return result, err
	}

	actor := strings.TrimSpace(opts.Actor)
	if actor == "" {
		actor = "desconhecido"
	}
	rotationID, err := begin(ctx, conn, opts.FromVersion, opts.ToVersion, actor)
	if err != nil {
		return result, err
	}

	for _, column := range sealedColumns {
		moved, err := rotateColumn(ctx, conn, cipher, column, opts.FromVersion, opts.ToVersion, opts.Batch)
		result.Rotated[column.Table] = moved
		if err != nil {
			_ = fail(ctx, conn, rotationID, result.Rotated, err)
			return result, fmt.Errorf("%s: %w", column.Table, err)
		}
		report("  %-24s %6d linha(s) recifradas", column.Table, moved)
	}

	verified, err := Verify(ctx, conn, cipher, report)
	result.Verified = verified
	if err != nil {
		_ = fail(ctx, conn, rotationID, result.Rotated, err)
		return result, err
	}
	remaining, err := CountPending(ctx, conn, opts.FromVersion)
	if err != nil {
		_ = fail(ctx, conn, rotationID, result.Rotated, err)
		return result, err
	}
	for table, count := range remaining {
		if count > 0 {
			err := fmt.Errorf("%s ainda tem %d linha(s) na versão %d", table, count, opts.FromVersion)
			_ = fail(ctx, conn, rotationID, result.Rotated, err)
			return result, err
		}
	}
	if err := finish(ctx, conn, rotationID, result.Rotated); err != nil {
		return result, err
	}
	result.Elapsed = time.Since(started)
	return result, nil
}

func CountPending(ctx context.Context, conn *pgx.Conn, source int) (map[string]int, error) {
	counts := map[string]int{}
	for _, column := range sealedColumns {
		var count int
		query := fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s IS NOT NULL AND %s = $1`,
			pgx.Identifier{column.Table}.Sanitize(),
			pgx.Identifier{column.ValueColumn}.Sanitize(),
			pgx.Identifier{column.VersionColumn}.Sanitize())
		if err := conn.QueryRow(ctx, query, source).Scan(&count); err != nil {
			return nil, fmt.Errorf("contagem de %s falhou: %w", column.Table, err)
		}
		counts[column.Table] = count
	}
	return counts, nil
}

func rotateColumn(ctx context.Context, conn *pgx.Conn, cipher *crypto.Cipher, column sealedColumn,
	source, target, batch int) (int, error) {
	moved := 0
	for {
		rotated, err := rotateBatch(ctx, conn, cipher, column, source, target, batch)
		moved += rotated
		if err != nil {
			return moved, err
		}
		if rotated == 0 {
			return moved, nil
		}
	}
}

func rotateBatch(ctx context.Context, conn *pgx.Conn, cipher *crypto.Cipher, column sealedColumn,
	source, target, batch int) (int, error) {
	table := pgx.Identifier{column.Table}.Sanitize()
	id := pgx.Identifier{column.IDColumn}.Sanitize()
	value := pgx.Identifier{column.ValueColumn}.Sanitize()
	version := pgx.Identifier{column.VersionColumn}.Sanitize()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("início de transação falhou: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, fmt.Sprintf(
		`SELECT %s, %s FROM %s WHERE %s IS NOT NULL AND %s = $1 ORDER BY %s LIMIT $2 FOR UPDATE`,
		id, value, table, value, version, id), source, batch)
	if err != nil {
		return 0, fmt.Errorf("leitura falhou: %w", err)
	}
	type row struct {
		id      uuid.UUID
		payload []byte
	}
	var pending []row
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.id, &item.payload); err != nil {
			rows.Close()
			return 0, fmt.Errorf("leitura da linha falhou: %w", err)
		}
		pending = append(pending, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("leitura falhou: %w", err)
	}
	if len(pending) == 0 {
		return 0, nil
	}

	for _, item := range pending {
		plaintext, err := cipher.OpenVersion(item.payload, source)
		if err != nil {
			return 0, fmt.Errorf("decifragem de %s falhou: a chave anterior não abre este registro: %w",
				item.id, err)
		}
		resealed, err := cipher.Seal(plaintext)
		if err != nil {
			return 0, fmt.Errorf("recifragem de %s falhou: %w", item.id, err)
		}
		confirmed, err := cipher.OpenVersion(resealed, target)
		if err != nil {
			return 0, fmt.Errorf("conferência de %s falhou: a chave nova não abre o que acabou de cifrar: %w",
				item.id, err)
		}
		if string(confirmed) != string(plaintext) {
			return 0, fmt.Errorf("conferência de %s falhou: o conteúdo recifrado difere do original", item.id)
		}
		if _, err := tx.Exec(ctx, fmt.Sprintf(
			`UPDATE %s SET %s = $1, %s = $2 WHERE %s = $3 AND %s = $4`,
			table, value, version, id, version), resealed, target, item.id, source); err != nil {
			return 0, fmt.Errorf("gravação de %s falhou: %w", item.id, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("confirmação da transação falhou: %w", err)
	}
	return len(pending), nil
}

func Verify(ctx context.Context, conn *pgx.Conn, cipher *crypto.Cipher, report func(string, ...any)) (map[string]int, error) {
	counts := map[string]int{}
	for _, column := range sealedColumns {
		table := pgx.Identifier{column.Table}.Sanitize()
		value := pgx.Identifier{column.ValueColumn}.Sanitize()
		version := pgx.Identifier{column.VersionColumn}.Sanitize()
		id := pgx.Identifier{column.IDColumn}.Sanitize()

		rows, err := conn.Query(ctx, fmt.Sprintf(
			`SELECT %s, %s, %s FROM %s WHERE %s IS NOT NULL`, id, value, version, table, value))
		if err != nil {
			return counts, fmt.Errorf("conferência de %s falhou: %w", column.Table, err)
		}
		checked := 0
		for rows.Next() {
			var rowID uuid.UUID
			var payload []byte
			var rowVersion int
			if err := rows.Scan(&rowID, &payload, &rowVersion); err != nil {
				rows.Close()
				return counts, fmt.Errorf("conferência de %s falhou: %w", column.Table, err)
			}
			if _, err := cipher.OpenVersion(payload, rowVersion); err != nil {
				rows.Close()
				return counts, fmt.Errorf("conferência de %s.%s falhou em %s (versão %d): %w",
					column.Table, column.ValueColumn, rowID, rowVersion, err)
			}
			checked++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return counts, fmt.Errorf("conferência de %s falhou: %w", column.Table, err)
		}
		counts[column.Table] = checked
		if report != nil {
			report("  %-24s %6d linha(s) conferidas e legíveis", column.Table, checked)
		}
	}
	return counts, nil
}

func begin(ctx context.Context, conn *pgx.Conn, source, target int, actor string) (uuid.UUID, error) {
	var id uuid.UUID
	err := conn.QueryRow(ctx,
		`INSERT INTO encryption_key_rotations (from_version, to_version, actor)
		 VALUES ($1, $2, $3) RETURNING id`, source, target, actor).Scan(&id)
	if err != nil {
		if strings.Contains(err.Error(), "encryption_key_rotations_single_running") {
			return uuid.Nil, errors.New("já existe uma rotação em andamento: conclua ou marque como falha antes")
		}
		return uuid.Nil, fmt.Errorf("abertura da rotação falhou: %w", err)
	}
	return id, nil
}

func finish(ctx context.Context, conn *pgx.Conn, id uuid.UUID, counts map[string]int) error {
	payload, err := json.Marshal(counts)
	if err != nil {
		return err
	}
	_, err = conn.Exec(ctx,
		`UPDATE encryption_key_rotations SET status = 'completed', finished_at = now(), counts = $2
		  WHERE id = $1`, id, payload)
	if err != nil {
		return fmt.Errorf("encerramento da rotação falhou: %w", err)
	}
	return nil
}

func fail(ctx context.Context, conn *pgx.Conn, id uuid.UUID, counts map[string]int, cause error) error {
	payload, _ := json.Marshal(counts)
	_, err := conn.Exec(ctx,
		`UPDATE encryption_key_rotations SET status = 'failed', finished_at = now(), counts = $2, failure = $3
		  WHERE id = $1`, id, payload, cause.Error())
	return err
}
