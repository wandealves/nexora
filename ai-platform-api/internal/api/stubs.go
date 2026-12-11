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

func (*Server) ActivateAgent(context.Context, gen.ActivateAgentRequestObject) (gen.ActivateAgentResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ArchiveConversation(context.Context, gen.ArchiveConversationRequestObject) (gen.ArchiveConversationResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CancelTask(context.Context, gen.CancelTaskRequestObject) (gen.CancelTaskResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CreateAgent(context.Context, gen.CreateAgentRequestObject) (gen.CreateAgentResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CreateConversation(context.Context, gen.CreateConversationRequestObject) (gen.CreateConversationResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CreateMemory(context.Context, gen.CreateMemoryRequestObject) (gen.CreateMemoryResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CreateModel(context.Context, gen.CreateModelRequestObject) (gen.CreateModelResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CreateProvider(context.Context, gen.CreateProviderRequestObject) (gen.CreateProviderResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CreateTask(context.Context, gen.CreateTaskRequestObject) (gen.CreateTaskResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CreateWorkspace(context.Context, gen.CreateWorkspaceRequestObject) (gen.CreateWorkspaceResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) DeleteAgent(context.Context, gen.DeleteAgentRequestObject) (gen.DeleteAgentResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) DeleteMemory(context.Context, gen.DeleteMemoryRequestObject) (gen.DeleteMemoryResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) DeleteProvider(context.Context, gen.DeleteProviderRequestObject) (gen.DeleteProviderResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) DeleteWorkspace(context.Context, gen.DeleteWorkspaceRequestObject) (gen.DeleteWorkspaceResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) DuplicateAgent(context.Context, gen.DuplicateAgentRequestObject) (gen.DuplicateAgentResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetAgent(context.Context, gen.GetAgentRequestObject) (gen.GetAgentResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetAgentTools(context.Context, gen.GetAgentToolsRequestObject) (gen.GetAgentToolsResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetConversation(context.Context, gen.GetConversationRequestObject) (gen.GetConversationResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetMe(context.Context, gen.GetMeRequestObject) (gen.GetMeResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetOrganization(context.Context, gen.GetOrganizationRequestObject) (gen.GetOrganizationResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetProvider(context.Context, gen.GetProviderRequestObject) (gen.GetProviderResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetTask(context.Context, gen.GetTaskRequestObject) (gen.GetTaskResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetUsage(context.Context, gen.GetUsageRequestObject) (gen.GetUsageResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetWorkspace(context.Context, gen.GetWorkspaceRequestObject) (gen.GetWorkspaceResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListAgents(context.Context, gen.ListAgentsRequestObject) (gen.ListAgentsResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListAgentVersions(context.Context, gen.ListAgentVersionsRequestObject) (gen.ListAgentVersionsResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListConversations(context.Context, gen.ListConversationsRequestObject) (gen.ListConversationsResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListMemories(context.Context, gen.ListMemoriesRequestObject) (gen.ListMemoriesResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListMessages(context.Context, gen.ListMessagesRequestObject) (gen.ListMessagesResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListModels(context.Context, gen.ListModelsRequestObject) (gen.ListModelsResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListProviders(context.Context, gen.ListProvidersRequestObject) (gen.ListProvidersResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListTaskExecutions(context.Context, gen.ListTaskExecutionsRequestObject) (gen.ListTaskExecutionsResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListTasks(context.Context, gen.ListTasksRequestObject) (gen.ListTasksResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListTools(context.Context, gen.ListToolsRequestObject) (gen.ListToolsResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListWorkspaces(context.Context, gen.ListWorkspacesRequestObject) (gen.ListWorkspacesResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) Login(context.Context, gen.LoginRequestObject) (gen.LoginResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) Logout(context.Context, gen.LogoutRequestObject) (gen.LogoutResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) PauseAgent(context.Context, gen.PauseAgentRequestObject) (gen.PauseAgentResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) PublishAgent(context.Context, gen.PublishAgentRequestObject) (gen.PublishAgentResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) RefreshToken(context.Context, gen.RefreshTokenRequestObject) (gen.RefreshTokenResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) Register(context.Context, gen.RegisterRequestObject) (gen.RegisterResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) SendMessage(context.Context, gen.SendMessageRequestObject) (gen.SendMessageResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) SetAgentTools(context.Context, gen.SetAgentToolsRequestObject) (gen.SetAgentToolsResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) StopConversation(context.Context, gen.StopConversationRequestObject) (gen.StopConversationResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) StreamConversationEvents(context.Context, gen.StreamConversationEventsRequestObject) (gen.StreamConversationEventsResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) TestProvider(context.Context, gen.TestProviderRequestObject) (gen.TestProviderResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) UpdateAgent(context.Context, gen.UpdateAgentRequestObject) (gen.UpdateAgentResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) UpdateProvider(context.Context, gen.UpdateProviderRequestObject) (gen.UpdateProviderResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) UpdateWorkspace(context.Context, gen.UpdateWorkspaceRequestObject) (gen.UpdateWorkspaceResponseObject, error) {
	return nil, ErrNotImplemented
}
