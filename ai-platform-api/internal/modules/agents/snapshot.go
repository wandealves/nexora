package agents

import (
	"encoding/json"

	"github.com/google/uuid"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

// SnapshotSchemaVersion muda quando o formato do snapshot mudar de forma
// incompatível; o engine recusa versões que não conhece.
const SnapshotSchemaVersion = 1

// Padrões dos limites (os mesmos de Limits em ai-agent-engine/app/contracts.py).
const (
	defaultMaxIterations  = 10
	defaultMaxToolCalls   = 20
	defaultMaxTotalTokens = 200_000
	defaultMaxCostUSD     = "0.50"
	defaultTimeoutSeconds = 300
)

// Snapshot é a configuração imutável que o engine executa. Os padrões já vêm
// aplicados e não há segredos: credenciais são resolvidas pelo engine na hora.
type Snapshot struct {
	SchemaVersion int              `json:"schema_version"`
	AgentID       uuid.UUID        `json:"agent_id"`
	Version       int              `json:"version"`
	DraftRevision int              `json:"draft_revision"`
	Name          string           `json:"name"`
	Description   string           `json:"description"`
	Role          string           `json:"role"`
	Personality   string           `json:"personality"`
	Instructions  string           `json:"instructions"`
	Objectives    []string         `json:"objectives"`
	AutonomyLevel string           `json:"autonomy_level"`
	Model         SnapshotModel    `json:"model"`
	FallbackModel *SnapshotModel   `json:"fallback_model"`
	Generation    SnapshotGenParam `json:"generation"`
	Limits        SnapshotLimits   `json:"limits"`
	Tools         []SnapshotTool   `json:"tools"`
}

type SnapshotModel struct {
	ID           uuid.UUID             `json:"id"`
	ProviderID   uuid.UUID             `json:"provider_id"`
	Name         string                `json:"name"`
	Capabilities gen.ModelCapabilities `json:"capabilities"`
}

type SnapshotGenParam struct {
	Temperature     *float32 `json:"temperature"`
	TopP            *float32 `json:"top_p"`
	MaxOutputTokens int      `json:"max_output_tokens"`
}

type SnapshotLimits struct {
	MaxIterations  int    `json:"max_iterations"`
	MaxToolCalls   int    `json:"max_tool_calls"`
	MaxTotalTokens int    `json:"max_total_tokens"`
	MaxCostUSD     string `json:"max_cost_usd"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

type SnapshotTool struct {
	Name    string         `json:"name"`
	Version string         `json:"version"`
	Risk    string         `json:"risk"`
	Config  map[string]any `json:"config"`
}

func snapshotModel(m store.GetModelRow) (SnapshotModel, error) {
	var caps gen.ModelCapabilities
	if err := json.Unmarshal(m.Capabilities, &caps); err != nil {
		return SnapshotModel{}, err
	}
	return SnapshotModel{ID: m.ID, ProviderID: m.ProviderID, Name: m.Name, Capabilities: caps}, nil
}

// BuildSnapshot monta o snapshot a partir do rascunho, aplicando padrões.
func BuildSnapshot(a store.GetAgentRow, version int, model SnapshotModel, fallback *SnapshotModel, tools []EnabledTool) (Snapshot, error) {
	d, err := decodeDraft(a)
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{
		SchemaVersion: SnapshotSchemaVersion,
		AgentID:       a.ID,
		Version:       version,
		DraftRevision: int(a.DraftRevision),
		Name:          a.Name,
		Description:   a.Description,
		Role:          a.Role,
		Personality:   a.Personality,
		Instructions:  a.Instructions,
		Objectives:    d.objectives,
		AutonomyLevel: string(a.AutonomyLevel),
		Model:         model,
		FallbackModel: fallback,
		Generation: SnapshotGenParam{
			Temperature:     d.generation.Temperature,
			TopP:            d.generation.TopP,
			MaxOutputTokens: model.Capabilities.MaxOutputTokens,
		},
		Limits: SnapshotLimits{
			MaxIterations:  valueOr(d.limits.MaxIterations, defaultMaxIterations),
			MaxToolCalls:   valueOr(d.limits.MaxToolCalls, defaultMaxToolCalls),
			MaxTotalTokens: valueOr(d.limits.MaxTotalTokens, defaultMaxTotalTokens),
			MaxCostUSD:     valueOr(d.limits.MaxCostUsd, defaultMaxCostUSD),
			TimeoutSeconds: valueOr(d.limits.TimeoutSeconds, defaultTimeoutSeconds),
		},
		Tools: make([]SnapshotTool, 0, len(tools)),
	}
	if d.generation.MaxOutputTokens != nil {
		s.Generation.MaxOutputTokens = min(*d.generation.MaxOutputTokens, model.Capabilities.MaxOutputTokens)
	}
	for _, t := range tools {
		spec := catalog[t.Name]
		s.Tools = append(s.Tools, SnapshotTool{Name: t.Name, Version: spec.Version, Risk: string(spec.Risk), Config: t.Config})
	}
	return s, nil
}

func valueOr[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}

type decodedDraft struct {
	objectives []string
	generation gen.GenerationParams
	limits     gen.AgentLimits
}

func decodeDraft(a store.GetAgentRow) (decodedDraft, error) {
	var d decodedDraft
	if err := json.Unmarshal(a.Objectives, &d.objectives); err != nil {
		return d, err
	}
	if err := json.Unmarshal(a.Generation, &d.generation); err != nil {
		return d, err
	}
	if err := json.Unmarshal(a.Limits, &d.limits); err != nil {
		return d, err
	}
	if d.objectives == nil {
		d.objectives = []string{}
	}
	return d, nil
}
