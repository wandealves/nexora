package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/testutil/pgtest"
)

// fixture: duas organizações; A tem dois usuários (a1, a2), B tem um (b1).
// Cada usuário tem um agente próprio.
type fixture struct {
	orgA, orgB                uuid.UUID
	a1, a2, b1                uuid.UUID
	agentA1, agentA2, agentB1 uuid.UUID
	wsA, wsB                  uuid.UUID
}

func setup(t *testing.T) (*pgxpool.Pool, fixture) {
	t.Helper()
	adminURL := pgtest.NewDatabase(t)
	pgtest.Migrate(t, adminURL, "up")
	f := seed(t, adminURL)

	ctx := context.Background()
	pool, err := db.NewPool(ctx, pgtest.RoleURL(t, adminURL, "nexora_api"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	var role string
	var superuser bool
	if err := pool.QueryRow(ctx, `SELECT current_user, rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&role, &superuser); err != nil {
		t.Fatal(err)
	}
	if role != "nexora_api" || superuser {
		t.Fatalf("pool deveria rodar como nexora_api sem superusuário; veio %s (superuser=%v)", role, superuser)
	}
	return pool, f
}

func TestWithTenantIsolatesOrganizationsAndOwners(t *testing.T) {
	pool, f := setup(t)
	ctx := context.Background()
	a1 := tenancy.Principal{OrganizationID: f.orgA, UserID: f.a1}

	err := db.WithTenant(ctx, pool, a1, func(tx pgx.Tx) error {
		// Só o agente do próprio usuário: nem o do colega (a2) nem o da org B.
		ids := queryIDs(t, tx, `SELECT id FROM agents ORDER BY id`)
		if len(ids) != 1 || ids[0] != f.agentA1 {
			t.Errorf("agents visíveis para a1 = %v, esperado só %v", ids, f.agentA1)
		}

		// Filtro explícito por outra org não fura o RLS.
		ids = queryIDs(t, tx, `SELECT id FROM agents WHERE organization_id = $1`, f.orgB)
		if len(ids) != 0 {
			t.Errorf("a1 enxergou agentes da org B: %v", ids)
		}

		// Workspaces são da organização: a1 vê os da org A, nunca os da B.
		ids = queryIDs(t, tx, `SELECT id FROM workspaces`)
		if len(ids) != 1 || ids[0] != f.wsA {
			t.Errorf("workspaces visíveis para a1 = %v, esperado só %v", ids, f.wsA)
		}

		// Usuários: a1 vê a si e ao colega da mesma org, não b1.
		ids = queryIDs(t, tx, `SELECT id FROM users`)
		if len(ids) != 2 || contains(ids, f.b1) {
			t.Errorf("users visíveis para a1 = %v", ids)
		}

		// UPDATE/DELETE em linhas de terceiros não afetam nada.
		for _, id := range []uuid.UUID{f.agentA2, f.agentB1} {
			tag, err := tx.Exec(ctx, `UPDATE agents SET name = 'invadido' WHERE id = $1`, id)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 0 {
				t.Errorf("a1 alterou o agente %v", id)
			}
			tag, err = tx.Exec(ctx, `DELETE FROM agents WHERE id = $1`, id)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 0 {
				t.Errorf("a1 excluiu o agente %v", id)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWithTenantRejectsWritesIntoAnotherTenant(t *testing.T) {
	pool, f := setup(t)
	ctx := context.Background()
	a1 := tenancy.Principal{OrganizationID: f.orgA, UserID: f.a1}

	cases := map[string][]any{
		"outra organização": {f.orgB, f.a1},
		"outro dono":        {f.orgA, f.a2},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			err := db.WithTenant(ctx, pool, a1, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx,
					`INSERT INTO credentials (organization_id, owner_user_id, kind, key_id, nonce, ciphertext)
					 VALUES ($1, $2, 'api_key', 'k1', '\x00', '\x00')`, args...)
				return err
			})
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Fatalf("esperado erro de RLS (42501), veio %v", err)
			}
		})
	}
}

func TestNoTenantSeesNothing(t *testing.T) {
	pool, _ := setup(t)
	ctx := context.Background()

	for _, table := range []string{"agents", "workspaces", "organizations", "users", "memberships"} {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&n); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if n != 0 {
			t.Errorf("sem tenant na sessão, %s retornou %d linhas", table, n)
		}
	}
}

func TestTenantDoesNotLeakAcrossPooledConnections(t *testing.T) {
	pool, f := setup(t)
	ctx := context.Background()

	err := db.WithTenant(ctx, pool, tenancy.Principal{OrganizationID: f.orgA, UserID: f.a1}, func(pgx.Tx) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	// Mesma conexão física (pool de 1 seria o ideal; aqui basta repetir várias vezes).
	for range 5 {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM agents`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("tenant da transação anterior vazou para fora dela (%d linhas)", n)
		}
	}
}

func TestWithTenantRequiresPrincipal(t *testing.T) {
	err := db.WithTenant(context.Background(), nil, tenancy.Principal{}, func(pgx.Tx) error { return nil })
	if !errors.Is(err, tenancy.ErrNoPrincipal) {
		t.Fatalf("esperado ErrNoPrincipal, veio %v", err)
	}
}

// ------------------------------------------------------------- helpers

func seed(t *testing.T, adminURL string) fixture {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	var f fixture
	one := func(dst *uuid.UUID, q string, args ...any) {
		t.Helper()
		if err := conn.QueryRow(ctx, q, args...).Scan(dst); err != nil {
			t.Fatalf("seed: %v\n%s", err, q)
		}
	}
	one(&f.orgA, `INSERT INTO organizations (name, slug) VALUES ('A', 'org-a') RETURNING id`)
	one(&f.orgB, `INSERT INTO organizations (name, slug) VALUES ('B', 'org-b') RETURNING id`)
	one(&f.a1, `INSERT INTO users (name, email, password_hash) VALUES ('a1', 'a1@a.test', 'x') RETURNING id`)
	one(&f.a2, `INSERT INTO users (name, email, password_hash) VALUES ('a2', 'a2@a.test', 'x') RETURNING id`)
	one(&f.b1, `INSERT INTO users (name, email, password_hash) VALUES ('b1', 'b1@b.test', 'x') RETURNING id`)
	for _, m := range [][2]uuid.UUID{{f.orgA, f.a1}, {f.orgA, f.a2}, {f.orgB, f.b1}} {
		if _, err := conn.Exec(ctx, `INSERT INTO memberships (organization_id, user_id) VALUES ($1, $2)`, m[0], m[1]); err != nil {
			t.Fatal(err)
		}
	}
	one(&f.wsA, `INSERT INTO workspaces (organization_id, owner_user_id, name, is_default) VALUES ($1, $2, 'ws', true) RETURNING id`, f.orgA, f.a1)
	one(&f.wsB, `INSERT INTO workspaces (organization_id, owner_user_id, name, is_default) VALUES ($1, $2, 'ws', true) RETURNING id`, f.orgB, f.b1)

	agent := func(dst *uuid.UUID, org, user, ws uuid.UUID) {
		t.Helper()
		var provider, model uuid.UUID
		one(&provider, `INSERT INTO ai_providers (organization_id, owner_user_id, name, type, base_url)
		                VALUES ($1, $2, 'p', 'ollama', 'http://ollama:11434') RETURNING id`, org, user)
		one(&model, `INSERT INTO ai_models (organization_id, owner_user_id, provider_id, name, capabilities)
		             VALUES ($1, $2, $3, 'llama', '{}') RETURNING id`, org, user, provider)
		one(dst, `INSERT INTO agents (organization_id, owner_user_id, workspace_id, name, instructions, model_id)
		          VALUES ($1, $2, $3, 'agente', 'seja útil', $4) RETURNING id`, org, user, ws, model)
	}
	agent(&f.agentA1, f.orgA, f.a1, f.wsA)
	agent(&f.agentA2, f.orgA, f.a2, f.wsA)
	agent(&f.agentB1, f.orgB, f.b1, f.wsB)
	return f
}

func queryIDs(t *testing.T, tx pgx.Tx, q string, args ...any) []uuid.UUID {
	t.Helper()
	rows, err := tx.Query(context.Background(), q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return ids
}

func contains(ids []uuid.UUID, id uuid.UUID) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}
