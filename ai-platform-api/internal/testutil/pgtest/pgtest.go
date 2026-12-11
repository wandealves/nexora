// Package pgtest cria bancos temporários migrados para testes de integração.
//
// Requer TEST_DATABASE_URL apontando para uma role com permissão de criar
// bancos e roles (ex.: o superusuário do container de desenvolvimento). Sem
// a variável, os testes que usam este pacote são pulados.
package pgtest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/wandealves/nexora/ai-platform-api/migrations"
)

// AdminURL devolve TEST_DATABASE_URL ou pula o teste.
func AdminURL(t testing.TB) string {
	t.Helper()
	u := os.Getenv("TEST_DATABASE_URL")
	if u == "" {
		t.Skip("TEST_DATABASE_URL não definido; teste de integração pulado")
	}
	return u
}

// NewDatabase cria um banco vazio e o remove ao fim do teste. Devolve a URL
// de conexão com a role administrativa.
func NewDatabase(t testing.TB) string {
	t.Helper()
	admin := AdminURL(t)
	ctx := context.Background()

	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	name := "nexora_test_" + hex.EncodeToString(buf)

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("conectar como admin: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("criar banco: %v", err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), admin)
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		_, _ = c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	})
	return withDatabase(t, admin, name)
}

// Migrate executa um comando do goose ("up", "reset", ...) no banco.
func Migrate(t testing.TB, dbURL, cmd string) {
	t.Helper()
	conn, err := sql.Open("pgx", dbURL)
	if err != nil {
		t.Fatalf("abrir banco: %v", err)
	}
	defer conn.Close()
	goose.SetBaseFS(migrations.FS)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.RunContext(context.Background(), cmd, conn, "."); err != nil {
		t.Fatalf("goose %s: %v", cmd, err)
	}
}

// RoleURL habilita LOGIN para uma role da aplicação com uma senha de teste e
// devolve a URL de conexão com ela no mesmo banco.
func RoleURL(t testing.TB, dbURL, role string) string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("conectar: %v", err)
	}
	defer conn.Close(ctx)
	const pass = "test-only-password"
	if _, err := conn.Exec(ctx, "ALTER ROLE "+pgx.Identifier{role}.Sanitize()+" LOGIN PASSWORD '"+pass+"'"); err != nil {
		t.Fatalf("habilitar role %s: %v", role, err)
	}
	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(role, pass)
	return u.String()
}

func withDatabase(t testing.TB, base, name string) string {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("TEST_DATABASE_URL inválida: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}
