package migrations_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/wandealves/nexora/ai-platform-api/internal/testutil/pgtest"
)

// Sobe todas as migrações, desfaz todas e sobe de novo: garante que cada
// Down desfaz exatamente o seu Up.
func TestMigrationsUpDownUp(t *testing.T) {
	dbURL := pgtest.NewDatabase(t)

	pgtest.Migrate(t, dbURL, "up")
	pgtest.Migrate(t, dbURL, "reset")
	assertNoAppTables(t, dbURL)
	pgtest.Migrate(t, dbURL, "up")
}

// Toda tabela com dados de tenant precisa de RLS habilitado.
func TestTenantTablesHaveRLS(t *testing.T) {
	dbURL := pgtest.NewDatabase(t)
	pgtest.Migrate(t, dbURL, "up")

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	rows, err := conn.Query(ctx, `
		SELECT c.relname
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'organization_id' AND NOT a.attisdropped
		WHERE n.nspname = 'public' AND c.relkind = 'r' AND NOT c.relrowsecurity`)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) > 0 {
		t.Fatalf("tabelas com organization_id sem RLS: %v", missing)
	}
}

func assertNoAppTables(t *testing.T, dbURL string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var n int
	err = conn.QueryRow(ctx, `
		SELECT count(*) FROM pg_tables
		WHERE schemaname = 'public' AND tablename <> 'goose_db_version'`).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("reset deixou %d tabelas para trás", n)
	}
}
