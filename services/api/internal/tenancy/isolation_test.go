package tenancy

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

func testDB(t *testing.T) *db.DB {
	t.Helper()
	url := os.Getenv("HERMES_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("HERMES_TEST_DATABASE_URL não definida: teste de isolamento ignorado")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	database, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("banco de teste indisponível: %v", err)
	}
	t.Cleanup(database.Close)
	return database
}

func uniqueTaxID() string {
	return fmt.Sprintf("%014d", time.Now().UnixNano()%1e14)
}

func TestRowLevelSecurityIsolatesClients(t *testing.T) {
	database := testDB(t)
	repo := NewRepository(database)
	ctx := context.Background()
	admin := db.UnrestrictedScope(nil)

	first, err := repo.Create(ctx, admin, "Isolamento Cliente Um", "Um", uniqueTaxID(), uuid.Nil)
	if err != nil {
		t.Fatalf("criação do primeiro cliente falhou: %v", err)
	}
	second, err := repo.Create(ctx, admin, "Isolamento Cliente Dois", "Dois", uniqueTaxID(), uuid.Nil)
	if err != nil {
		t.Fatalf("criação do segundo cliente falhou: %v", err)
	}
	t.Cleanup(func() { cleanup(t, database, first.ID, second.ID) })

	restricted := db.Scope{ClientIDs: []uuid.UUID{first.ID}}

	visible, err := repo.List(ctx, restricted, 100)
	if err != nil {
		t.Fatalf("listagem restrita falhou: %v", err)
	}
	for _, client := range visible {
		if client.ID == second.ID {
			t.Fatal("escopo restrito enxergou cliente de outra carteira")
		}
	}

	if _, err := repo.Get(ctx, restricted, second.ID); err == nil {
		t.Fatal("escopo restrito leu cliente fora da carteira")
	}
	if _, err := repo.Get(ctx, restricted, first.ID); err != nil {
		t.Fatalf("escopo restrito não leu o próprio cliente: %v", err)
	}
}

func TestEmptyScopeSeesNothing(t *testing.T) {
	database := testDB(t)
	repo := NewRepository(database)
	ctx := context.Background()

	created, err := repo.Create(ctx, db.UnrestrictedScope(nil), "Escopo Vazio LTDA", "", uniqueTaxID(), uuid.Nil)
	if err != nil {
		t.Fatalf("criação falhou: %v", err)
	}
	t.Cleanup(func() { cleanup(t, database, created.ID) })

	visible, err := repo.List(ctx, db.Scope{}, 100)
	if err != nil {
		t.Fatalf("listagem com escopo vazio falhou: %v", err)
	}
	if len(visible) != 0 {
		t.Fatalf("escopo vazio retornou %d clientes", len(visible))
	}
}

func TestRestrictedScopeCannotCreateClient(t *testing.T) {
	database := testDB(t)
	repo := NewRepository(database)
	ctx := context.Background()

	existing, err := repo.Create(ctx, db.UnrestrictedScope(nil), "Carteira Restrita LTDA", "", uniqueTaxID(), uuid.Nil)
	if err != nil {
		t.Fatalf("criação inicial falhou: %v", err)
	}
	t.Cleanup(func() { cleanup(t, database, existing.ID) })

	restricted := db.Scope{ClientIDs: []uuid.UUID{existing.ID}}
	if _, err := repo.Create(ctx, restricted, "Cliente Nao Autorizado", "", uniqueTaxID(), uuid.Nil); err == nil {
		t.Fatal("escopo restrito conseguiu criar cliente")
	}
}

func cleanup(t *testing.T, database *db.DB, ids ...uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	err := database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		for _, id := range ids {
			if _, err := tx.Exec(ctx, `DELETE FROM clients WHERE id = $1`, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Logf("limpeza não concluída: %v", err)
	}
}
