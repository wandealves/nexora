package runs

import (
	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

// ToAPI converte um Run para o contrato (GET /runs/{id}, conversas e tarefas).
func ToAPI(r Run) gen.Run {
	out := gen.Run{
		Id: r.ID, TaskId: r.TaskID, ConversationId: r.ConversationID, AgentVersionId: r.AgentVersionID,
		Status: gen.RunStatus(r.Status), ErrorCode: r.ErrorCode, ErrorMessage: r.ErrorMessage,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
	}
	if r.InputTokens > 0 || r.OutputTokens > 0 || r.Status != store.RunStatusQueued {
		out.Usage = &gen.RunUsage{
			InputTokens: int(r.InputTokens), OutputTokens: int(r.OutputTokens), CostUsd: gen.Decimal(r.CostUsd),
		}
	}
	return out
}
