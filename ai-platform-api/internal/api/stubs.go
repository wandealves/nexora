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

func (*Server) ArchiveConversation(context.Context, gen.ArchiveConversationRequestObject) (gen.ArchiveConversationResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CancelTask(context.Context, gen.CancelTaskRequestObject) (gen.CancelTaskResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CreateConversation(context.Context, gen.CreateConversationRequestObject) (gen.CreateConversationResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CreateMemory(context.Context, gen.CreateMemoryRequestObject) (gen.CreateMemoryResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CreateTask(context.Context, gen.CreateTaskRequestObject) (gen.CreateTaskResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) CreateWorkspace(context.Context, gen.CreateWorkspaceRequestObject) (gen.CreateWorkspaceResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) DeleteMemory(context.Context, gen.DeleteMemoryRequestObject) (gen.DeleteMemoryResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) DeleteWorkspace(context.Context, gen.DeleteWorkspaceRequestObject) (gen.DeleteWorkspaceResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetConversation(context.Context, gen.GetConversationRequestObject) (gen.GetConversationResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetOrganization(context.Context, gen.GetOrganizationRequestObject) (gen.GetOrganizationResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetTask(context.Context, gen.GetTaskRequestObject) (gen.GetTaskResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetUsage(context.Context, gen.GetUsageRequestObject) (gen.GetUsageResponseObject, error) {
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

func (*Server) ListTaskExecutions(context.Context, gen.ListTaskExecutionsRequestObject) (gen.ListTaskExecutionsResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) ListTasks(context.Context, gen.ListTasksRequestObject) (gen.ListTasksResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) SendMessage(context.Context, gen.SendMessageRequestObject) (gen.SendMessageResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) StopConversation(context.Context, gen.StopConversationRequestObject) (gen.StopConversationResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) StreamConversationEvents(context.Context, gen.StreamConversationEventsRequestObject) (gen.StreamConversationEventsResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) UpdateWorkspace(context.Context, gen.UpdateWorkspaceRequestObject) (gen.UpdateWorkspaceResponseObject, error) {
	return nil, ErrNotImplemented
}

func (*Server) GetRun(context.Context, gen.GetRunRequestObject) (gen.GetRunResponseObject, error) {
	return nil, ErrNotImplemented
}
