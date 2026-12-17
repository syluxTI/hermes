package db

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const ScopeAll = "all"

type DB struct {
	pool *pgxpool.Pool
}

type Scope struct {
	UserID    *uuid.UUID
	ClientIDs []uuid.UUID
	All       bool
}

func UnrestrictedScope(userID *uuid.UUID) Scope {
	return Scope{UserID: userID, All: true}
}

func (s Scope) value() string {
	if s.All {
		return ScopeAll
	}
	if len(s.ClientIDs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(s.ClientIDs))
	for _, id := range s.ClientIDs {
		parts = append(parts, id.String())
	}
	return strings.Join(parts, ",")
}

func Open(ctx context.Context, url string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("url de banco inválida: %w", err)
	}
	cfg.MaxConns = 20
	cfg.MinConns = 2
	cfg.MaxConnLifetime = time.Hour
	cfg.MaxConnIdleTime = 15 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("conexão com PostgreSQL falhou: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping no PostgreSQL falhou: %w", err)
	}
	return &DB{pool: pool}, nil
}

func (d *DB) Close() {
	d.pool.Close()
}

func (d *DB) Pool() *pgxpool.Pool {
	return d.pool
}

func (d *DB) Ping(ctx context.Context) error {
	return d.pool.Ping(ctx)
}

func (d *DB) InScope(ctx context.Context, scope Scope, fn func(ctx context.Context, tx pgx.Tx) error) error {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("início de transação falhou: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if _, err := tx.Exec(ctx, "SELECT set_config('app.client_scope', $1, true)", scope.value()); err != nil {
		return fmt.Errorf("definição de escopo falhou: %w", err)
	}
	userValue := ""
	if scope.UserID != nil {
		userValue = scope.UserID.String()
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.user_id', $1, true)", userValue); err != nil {
		return fmt.Errorf("definição de usuário falhou: %w", err)
	}
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (d *DB) SchemaVersion(ctx context.Context) (string, error) {
	var version string
	err := d.pool.QueryRow(ctx, "SELECT version FROM schema_migrations ORDER BY version DESC LIMIT 1").Scan(&version)
	if err != nil {
		return "", err
	}
	return version, nil
}
