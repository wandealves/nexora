// Package db abre o pool do PostgreSQL e executa operações dentro do escopo
// de um tenant.
package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
)

func NewPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("db: configuração inválida: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: abrir pool: %w", err)
	}
	return pool, nil
}

// WithTenant executa fn em uma transação com app.organization_id e app.user_id
// definidos via set_config(..., true), equivalente a SET LOCAL. As políticas de
// RLS usam esses valores, que somem ao fim da transação, então uma conexão
// devolvida ao pool nunca carrega o tenant de outra requisição.
func WithTenant(ctx context.Context, pool *pgxpool.Pool, p tenancy.Principal, fn func(pgx.Tx) error) (err error) {
	if !p.Valid() {
		return tenancy.ErrNoPrincipal
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("db: iniciar transação: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, rollback(ctx, tx))
		}
	}()

	if _, err = tx.Exec(ctx,
		`SELECT set_config('app.organization_id', $1, true), set_config('app.user_id', $2, true)`,
		p.OrganizationID.String(), p.UserID.String(),
	); err != nil {
		return fmt.Errorf("db: definir tenant: %w", err)
	}
	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("db: commit: %w", err)
	}
	return nil
}

func rollback(ctx context.Context, tx pgx.Tx) error {
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		return fmt.Errorf("db: rollback: %w", err)
	}
	return nil
}
