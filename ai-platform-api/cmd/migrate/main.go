// Command migrate aplica as migrações do banco (goose, SQL embutido).
//
// Uso: migrate [up|down|reset|status|version]   (padrão: up)
//
// Conecta com MIGRATION_DATABASE_URL, uma role dona do schema, diferente
// das roles da aplicação (nexora_api, nexora_engine), que ficam sujeitas a RLS.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/wandealves/nexora/ai-platform-api/migrations"
)

func main() {
	if err := run(); err != nil {
		slog.Error("migração falhou", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run() error {
	url := os.Getenv("MIGRATION_DATABASE_URL")
	if url == "" {
		return errors.New("MIGRATION_DATABASE_URL é obrigatório")
	}
	cmd := "up"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	conn, err := sql.Open("pgx", url)
	if err != nil {
		return err
	}
	defer conn.Close()

	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}

	ctx := context.Background()
	switch cmd {
	case "up", "down", "reset", "status", "version":
		return goose.RunContext(ctx, cmd, conn, ".")
	default:
		return fmt.Errorf("comando desconhecido %q (use up, down, reset, status ou version)", cmd)
	}
}
