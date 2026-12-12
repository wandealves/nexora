package agents

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

func cfg(m map[string]any) *map[string]any { return &m }

func TestValidateTools(t *testing.T) {
	ok, err := ValidateTools([]gen.AgentTool{
		{Name: "memory_save"},
		{Name: "http_get", Config: cfg(map[string]any{"allowed_domains": []any{"API.Exemplo.com.", "*.exemplo.org", "api.exemplo.com"}})},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ok) != 2 || ok[0].Name != "http_get" || len(ok[0].Config["allowed_domains"].([]any)) != 2 ||
		ok[0].Config["allowed_domains"].([]any)[0] != "api.exemplo.com" {
		t.Fatalf("normalização: %+v", ok)
	}

	bad := map[string][]gen.AgentTool{
		"desconhecida":       {{Name: "shell_exec"}},
		"repetida":           {{Name: "current_time"}, {Name: "current_time"}},
		"config sobrando":    {{Name: "current_time", Config: cfg(map[string]any{"x": 1})}},
		"http_get sem lista": {{Name: "http_get"}},
		"http_get vazio":     {{Name: "http_get", Config: cfg(map[string]any{"allowed_domains": []any{}})}},
		"campo extra":        {{Name: "http_get", Config: cfg(map[string]any{"allowed_domains": []any{"a.com"}, "x": 1})}},
	}
	for _, d := range []string{"10.0.0.1", "localhost", "api.localhost", "https://a.com", "a.com:8080", "a.com/x", "com", "*.*.a.com", "x.internal", "[::1]", "-a.com", "á.com"} {
		bad["domínio "+d] = []gen.AgentTool{{Name: "http_get", Config: cfg(map[string]any{"allowed_domains": []any{d}})}}
	}
	for name, in := range bad {
		var verr *ValidationError
		if _, err := ValidateTools(in); !errors.As(err, &verr) {
			t.Errorf("%s: erro = %v; esperado ValidationError", name, err)
		}
	}
}

func TestRiskAboveDraftIsRefused(t *testing.T) {
	catalog["teste_write"] = ToolSpec{Name: "teste_write", Version: "1", Risk: gen.ToolRiskWrite}
	defer delete(catalog, "teste_write")
	if _, err := ValidateTools([]gen.AgentTool{{Name: "teste_write"}}); !errors.Is(err, ErrToolRiskNotAllowed) {
		t.Fatalf("erro = %v", err)
	}
}

func TestDefaultToolsKeepMemorySaveOff(t *testing.T) {
	got := map[string]bool{}
	for _, tl := range DefaultTools() {
		got[tl.Name] = true
	}
	if !got["current_time"] || !got["memory_search"] || got["memory_save"] || got["http_get"] || len(got) != 2 {
		t.Fatalf("padrão: %v", got)
	}
}

func TestBuildSnapshotAppliesDefaults(t *testing.T) {
	five := 5
	a := store.GetAgentRow{
		ID: uuid.New(), Name: "Agente", Instructions: "Ajude.", DraftRevision: 3,
		AutonomyLevel: store.AutonomyLevelAssistant,
		Objectives:    []byte(`["a"]`),
		Generation:    []byte(`{"temperature":0.2,"max_output_tokens":999999}`),
		Limits:        []byte(`{"max_iterations":5}`),
	}
	model := SnapshotModel{ID: uuid.New(), Name: "m", Capabilities: gen.ModelCapabilities{ContextWindow: 128000, MaxOutputTokens: 4096}}
	s, err := BuildSnapshot(a, 2, model, nil, []EnabledTool{{Name: "http_get", Config: map[string]any{"allowed_domains": []any{"a.com"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if s.SchemaVersion != 1 || s.Version != 2 || s.DraftRevision != 3 || s.Limits.MaxIterations != five ||
		s.Limits.MaxToolCalls != 20 || s.Limits.MaxTotalTokens != 200000 || s.Limits.MaxCostUSD != "0.50" ||
		s.Limits.TimeoutSeconds != 300 || s.Generation.MaxOutputTokens != 4096 || *s.Generation.Temperature != 0.2 ||
		s.Tools[0].Risk != "read" || s.Tools[0].Version != "1" || len(s.Objectives) != 1 || s.FallbackModel != nil {
		t.Fatalf("snapshot: %+v", s)
	}
}
