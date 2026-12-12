package runs

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Limits segue o formato do snapshot e do contrato do engine.
type Limits struct {
	MaxIterations  int    `json:"max_iterations"`
	MaxToolCalls   int    `json:"max_tool_calls"`
	MaxTotalTokens int    `json:"max_total_tokens"`
	MaxCostUSD     string `json:"max_cost_usd"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

type taskInput struct {
	Kind           string    `json:"kind"`
	ConversationID uuid.UUID `json:"conversation_id"`
	InputMessageID uuid.UUID `json:"input_message_id"`
}

// StartCommand é o run.start da seção 4.2 da spec do engine. command_id é
// novo a cada publicação; o engine deduplica por ele e o lease impede duas
// execuções simultâneas do mesmo Run.
type StartCommand struct {
	Type           string          `json:"type"`
	CommandID      uuid.UUID       `json:"command_id"`
	IdempotencyKey string          `json:"idempotency_key"`
	RunID          uuid.UUID       `json:"run_id"`
	Task           taskInput       `json:"task"`
	AgentVersionID uuid.UUID       `json:"agent_version_id"`
	ContextToken   string          `json:"context_token"`
	Limits         json.RawMessage `json:"limits"`
	Trace          map[string]any  `json:"trace,omitempty"`
}

// RunRef reúne o que é preciso para montar o comando de um Run.
type RunRef struct {
	OrganizationID uuid.UUID
	UserID         uuid.UUID
	RunID          uuid.UUID
	ConversationID uuid.UUID
	InputMessageID uuid.UUID
	AgentVersionID uuid.UUID
	IdempotencyKey string
	Limits         json.RawMessage
	Deadline       *time.Time
	CorrelationID  string
}

func (s *ContextSigner) Command(r RunRef) (StartCommand, error) {
	token, err := s.Sign(r.OrganizationID, r.UserID, r.RunID, r.AgentVersionID, r.Deadline)
	if err != nil {
		return StartCommand{}, err
	}
	return StartCommand{
		Type:           "run.start",
		CommandID:      uuid.New(),
		IdempotencyKey: r.IdempotencyKey,
		RunID:          r.RunID,
		Task: taskInput{
			Kind: "conversation_message", ConversationID: r.ConversationID, InputMessageID: r.InputMessageID,
		},
		AgentVersionID: r.AgentVersionID,
		ContextToken:   token,
		Limits:         r.Limits,
		Trace:          map[string]any{"correlation_id": r.CorrelationID},
	}, nil
}
