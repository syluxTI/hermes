// Package dbtest reúne o apoio compartilhado dos testes que tocam o PostgreSQL real.
//
// O papel de aplicação não pode apagar dado financeiro nem alterar raw_records, por desenho.
// Por isso a criação e a limpeza de massa de teste usam a conexão administrativa, enquanto o
// código sob teste usa sempre a conexão do papel de aplicação, sujeita a RLS.
package dbtest

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// App abre a conexão do papel de aplicação (HERMES_TEST_DATABASE_URL). Sem a variável, o teste é ignorado.
func App(t *testing.T) *db.DB {
	t.Helper()
	url := os.Getenv("HERMES_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("HERMES_TEST_DATABASE_URL não definida: teste de banco ignorado")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	database, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("banco de teste indisponível: %v", err)
	}
	t.Cleanup(database.Close)
	return database
}

// Admin abre a conexão administrativa (HERMES_TEST_ADMIN_URL ou HERMES_MIGRATION_URL).
// Serve apenas para montar e remover massa de teste; nunca para exercitar o código sob teste.
func Admin(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("HERMES_TEST_ADMIN_URL")
	if url == "" {
		url = os.Getenv("HERMES_MIGRATION_URL")
	}
	if url == "" {
		t.Skip("HERMES_TEST_ADMIN_URL/HERMES_MIGRATION_URL não definidas: teste de banco ignorado")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("conexão administrativa indisponível: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping administrativo falhou: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// Fixture é um cliente isolado com empresa, conta bancária e usuário próprios.
type Fixture struct {
	ClientID  uuid.UUID
	CompanyID uuid.UUID
	AccountID uuid.UUID
	UserID    uuid.UUID
}

// Scope devolve o escopo restrito à carteira deste cliente, com o usuário da fixture.
func (f Fixture) Scope() db.Scope {
	user := f.UserID
	return db.Scope{UserID: &user, ClientIDs: []uuid.UUID{f.ClientID}}
}

// Unrestricted devolve o escopo sem restrição de carteira, com o usuário da fixture.
func (f Fixture) Unrestricted() db.Scope {
	user := f.UserID
	return db.UnrestrictedScope(&user)
}

// NewFixture cria cliente, empresa, conta bancária e usuário, e agenda a remoção ao fim do teste.
func NewFixture(t *testing.T, admin *pgxpool.Pool) Fixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var f Fixture
	suffix := uuid.NewString()[:8]
	err := pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`INSERT INTO users (email, full_name, password_hash, status)
			 VALUES ($1, $2, 'x', 'active') RETURNING id`,
			"teste-"+suffix+"@hermes.test", "Teste "+suffix).Scan(&f.UserID); err != nil {
			return fmt.Errorf("usuário: %w", err)
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO clients (legal_name, tax_id, status, created_by)
			 VALUES ($1, $2, 'active', $3) RETURNING id`,
			"Cliente Teste "+suffix, UniqueTaxID(), f.UserID).Scan(&f.ClientID); err != nil {
			return fmt.Errorf("cliente: %w", err)
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO companies (client_id, legal_name, tax_id)
			 VALUES ($1, $2, $3) RETURNING id`,
			f.ClientID, "Empresa Teste "+suffix, UniqueTaxID()).Scan(&f.CompanyID); err != nil {
			return fmt.Errorf("empresa: %w", err)
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO financial_accounts (client_id, company_id, kind, display_name, institution_name)
			 VALUES ($1, $2, 'bank_account', $3, 'Banco Teste') RETURNING id`,
			f.ClientID, f.CompanyID, "Conta Teste "+suffix).Scan(&f.AccountID); err != nil {
			return fmt.Errorf("conta: %w", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("criação de fixture falhou: %v", err)
	}
	t.Cleanup(func() {
		Purge(t, admin, f.ClientID)
		PurgeUser(t, admin, f.UserID)
	})
	return f
}

// Purge remove fisicamente tudo que pertence aos clientes informados, inclusive registros imutáveis.
// Só funciona com a conexão administrativa: desliga gatilhos e chaves estrangeiras na transação.
func Purge(t *testing.T, admin *pgxpool.Pool, clientIDs ...uuid.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	err := pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx,
			`SELECT table_name FROM information_schema.columns
			 WHERE table_schema = 'public' AND column_name = 'client_id' AND table_name <> 'clients'`)
		if err != nil {
			return err
		}
		tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, table := range tables {
			if _, err := tx.Exec(ctx,
				`DELETE FROM `+pgx.Identifier{table}.Sanitize()+` WHERE client_id = ANY($1)`, clientIDs); err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM user_roles WHERE scope_client_id = ANY($1)`, clientIDs); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM clients WHERE id = ANY($1)`, clientIDs)
		return err
	})
	if err != nil {
		t.Logf("limpeza de clientes não concluída: %v", err)
	}
}

// PurgeUser remove um usuário de teste e o que ele gerou fora do escopo de cliente.
func PurgeUser(t *testing.T, admin *pgxpool.Pool, userIDs ...uuid.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	err := pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		statements := []string{
			`DELETE FROM reports WHERE generated_by = ANY($1)`,
			`DELETE FROM notifications WHERE user_id = ANY($1)`,
			`DELETE FROM tasks WHERE assigned_to_user_id = ANY($1)`,
			`DELETE FROM activity_logs WHERE actor_user_id = ANY($1)`,
			`DELETE FROM sessions WHERE user_id = ANY($1)`,
			// Com session_replication_role = replica o ON DELETE CASCADE não dispara: sem esta linha os
			// códigos ficam órfãos e o banco deixa de ser restaurável (a FK falha no pg_restore).
			`DELETE FROM mfa_recovery_codes WHERE user_id = ANY($1)`,
			`DELETE FROM legal_acceptances WHERE user_id = ANY($1)`,
			`DELETE FROM cookie_consents WHERE user_id = ANY($1)`,
			`DELETE FROM user_roles WHERE user_id = ANY($1)`,
			`DELETE FROM users WHERE id = ANY($1)`,
		}
		for _, statement := range statements {
			if _, err := tx.Exec(ctx, statement, userIDs); err != nil {
				return fmt.Errorf("%s: %w", statement, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Logf("limpeza de usuários não concluída: %v", err)
	}
}

// UniqueTaxID devolve 14 dígitos aleatórios, sem colisão prática entre testes paralelos.
func UniqueTaxID() string {
	limit := new(big.Int).Exp(big.NewInt(10), big.NewInt(14), nil)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return fmt.Sprintf("%014d", time.Now().UnixNano()%1e14)
	}
	return fmt.Sprintf("%014d", n)
}
