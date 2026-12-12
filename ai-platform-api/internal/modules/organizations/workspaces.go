// Package organizations expõe organizações e workspaces. Nesta etapa só a
// leitura de workspaces: o cadastro de agentes precisa escolher um.
package organizations

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/api/problem"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

type Handlers struct{ pool *pgxpool.Pool }

func NewHandlers(pool *pgxpool.Pool) *Handlers { return &Handlers{pool: pool} }

func (h *Handlers) ListWorkspaces(ctx context.Context, req gen.ListWorkspacesRequestObject) (gen.ListWorkspacesResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, prob := problem.Page(req.Params.Limit, req.Params.Cursor)
	if prob != nil {
		return gen.ListWorkspacesdefaultApplicationProblemPlusJSONResponse{Body: *prob, StatusCode: prob.Status}, nil
	}
	var rows []store.ListWorkspacesRow
	err = db.WithTenant(ctx, h.pool, p, func(tx pgx.Tx) error {
		var err error
		rows, err = store.New(tx).ListWorkspaces(ctx, store.ListWorkspacesParams{
			OrganizationID: p.OrganizationID, AfterID: page.Before, RowLimit: page.FetchLimit(),
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	rows, next := httpx.Next(page, rows, func(r store.ListWorkspacesRow) uuid.UUID { return r.ID })
	items := make([]gen.Workspace, len(rows))
	for i, r := range rows {
		items[i] = workspace(store.GetWorkspaceRow(r))
	}
	return gen.ListWorkspaces200JSONResponse{Items: items, NextCursor: next}, nil
}

func (h *Handlers) GetWorkspace(ctx context.Context, req gen.GetWorkspaceRequestObject) (gen.GetWorkspaceResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	var row store.GetWorkspaceRow
	err = db.WithTenant(ctx, h.pool, p, func(tx pgx.Tx) error {
		var err error
		row, err = store.New(tx).GetWorkspace(ctx, store.GetWorkspaceParams{OrganizationID: p.OrganizationID, ID: req.Id})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.GetWorkspace404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: problem.NotFound("workspace_not_found")}, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetWorkspace200JSONResponse(workspace(row)), nil
}

func workspace(r store.GetWorkspaceRow) gen.Workspace {
	w := gen.Workspace{Id: r.ID, Name: r.Name, IsDefault: r.IsDefault, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	if r.Description != "" {
		w.Description = &r.Description
	}
	return w
}
