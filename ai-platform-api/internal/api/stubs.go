package api

// Stubs das operações do MVP ainda não implementadas: todas respondem
// 501 problem+json (code "not_implemented"). Ao implementar uma operação,
// remova o stub correspondente daqui e escreva o handler no módulo dono.
//
// Arquivo mantido à mão. Uma operação nova no openapi.yaml sem handler faz
// o build falhar (Server deixa de satisfazer gen.StrictServerInterface).

import (
	"context"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
)

func (*Server) CreateWorkspace(context.Context, gen.CreateWorkspaceRequestObject) (gen.CreateWorkspaceResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) DeleteWorkspace(context.Context, gen.DeleteWorkspaceRequestObject) (gen.DeleteWorkspaceResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) UpdateWorkspace(context.Context, gen.UpdateWorkspaceRequestObject) (gen.UpdateWorkspaceResponseObject, error) {
	return nil, ErrNotImplemented
}
