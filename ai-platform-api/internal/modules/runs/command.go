package runs

import (
	"encoding/json"
	"fmt"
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
	Kind           string     `json:"kind"`
	ConversationID *uuid.UUID `json:"conversation_id,omitempty"`
	InputMessageID *uuid.UUID `json:"input_message_id,omitempty"`
	TaskID         *uuid.UUID `json:"task_id,omitempty"`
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

// RunRef reúne o que é preciso para montar o comando de um Run: de
// conversa (ConversationID e InputMessageID) ou de tarefa (TaskID).
type RunRef struct {
	OrganizationID uuid.UUID
	UserID         uuid.UUID
	RunID          uuid.UUID
	ConversationID *uuid.UUID
	InputMessageID *uuid.UUID
	TaskID         *uuid.UUID
	AgentVersionID uuid.UUID
	IdempotencyKey string
	Limits         json.RawMessage
	Deadline       *time.Time
	CorrelationID  string
	// Scopes: `tool:<nome>` de cada ferramenta da versão publicada.
	Scopes []string
}

func (s *ContextSigner) Command(r RunRef) (StartCommand, error) {
	token, err := s.Sign(r.OrganizationID, r.UserID, r.RunID, r.AgentVersionID, r.Deadline, r.Scopes)
	if err != nil {
		return StartCommand{}, err
	}
	task := taskInput{Kind: "conversation_message", ConversationID: r.ConversationID, InputMessageID: r.InputMessageID}
	if r.TaskID != nil {
		task = taskInput{Kind: "task", TaskID: r.TaskID}
	}
	return StartCommand{
		Type:           "run.start",
		CommandID:      uuid.New(),
		IdempotencyKey: r.IdempotencyKey,
		RunID:          r.RunID,
		Task:           task,
		AgentVersionID: r.AgentVersionID,
		ContextToken:   token,
		Limits:         r.Limits,
		Trace:          map[string]any{"correlation_id": r.CorrelationID},
	}, nil
}

type snapshotTools struct {
	Tools []struct {
		Name string `json:"name"`
	} `json:"tools"`
}

// ToolScopes devolve `tool:<nome>` para cada ferramenta da versão publicada
// (snapshot v1). O engine só oferece ao modelo ferramentas com o escopo.
func ToolScopes(snapshot []byte) ([]string, error) {
	var s snapshotTools
	if err := json.Unmarshal(snapshot, &s); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(s.Tools))
	for _, t := range s.Tools {
		if t.Name != "" {
			out = append(out, "tool:"+t.Name)
		}
	}
	return out, nil
}

type snapshotOnlyLimits struct {
	Limits Limits `json:"limits"`
}

// SnapshotLimits lê os limites da versão publicada, que viram os limites do
// Run, e o timeout em segundos (padrão 300).
func SnapshotLimits(raw []byte) (json.RawMessage, int, error) {
	var s snapshotOnlyLimits
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, 0, fmt.Errorf("runs: snapshot inválido: %w", err)
	}
	timeout := s.Limits.TimeoutSeconds
	if timeout <= 0 {
		timeout = 300
	}
	limits, err := json.Marshal(s.Limits)
	return limits, timeout, err
}
