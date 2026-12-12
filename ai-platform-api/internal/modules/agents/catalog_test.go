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
		"desconhecida":        {{Name: "rm_rf"}},
		"repetida":            {{Name: "current_time"}, {Name: "current_time"}},
		"config sobrando":     {{Name: "current_time", Config: cfg(map[string]any{"x": 1})}},
		"http_get sem lista":  {{Name: "http_get"}},
		"http_get vazio":      {{Name: "http_get", Config: cfg(map[string]any{"allowed_domains": []any{}})}},
		"campo extra":         {{Name: "http_get", Config: cfg(map[string]any{"allowed_domains": []any{"a.com"}, "x": 1})}},
		"shell rede texto":    {{Name: "shell_exec", Config: cfg(map[string]any{"network": "sim"})}},
		"shell tempo alto":    {{Name: "shell_exec", Config: cfg(map[string]any{"timeout_seconds": float64(601)})}},
		"shell memória baixa": {{Name: "shell_exec", Config: cfg(map[string]any{"memory_mb": float64(64)})}},
		"shell campo extra":   {{Name: "shell_exec", Config: cfg(map[string]any{"privileged": true})}},
		"fs_read com config":  {{Name: "fs_read", Config: cfg(map[string]any{"x": 1})}},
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

func TestWorkspaceToolsAndShellConfig(t *testing.T) {
	got, err := ValidateTools([]gen.AgentTool{
		{Name: "fs_list"}, {Name: "fs_read"}, {Name: "fs_write"}, {Name: "fs_edit"}, {Name: "fs_delete"},
		{Name: "shell_exec", Config: cfg(map[string]any{"network": true, "timeout_seconds": float64(120), "memory_mb": float64(1024)})},
	})
	if err != nil {
		t.Fatal(err)
	}
	risks := map[string]gen.ToolRisk{}
	var shell map[string]any
	for _, tl := range got {
		risks[tl.Name] = catalog[tl.Name].Risk
		if tl.Name == "shell_exec" {
			shell = tl.Config
		}
	}
	if risks["fs_read"] != gen.ToolRiskRead || risks["fs_write"] != gen.ToolRiskWrite ||
		risks["fs_delete"] != gen.ToolRiskDestructive || risks["shell_exec"] != gen.ToolRiskWrite {
		t.Fatalf("riscos: %v", risks)
	}
	if shell["network"] != true || shell["timeout_seconds"] != 120 || shell["memory_mb"] != 1024 {
		t.Fatalf("config do shell: %v", shell)
	}
	// network false não é gravado: o padrão já é sem rede.
	got, err = ValidateTools([]gen.AgentTool{{Name: "shell_exec", Config: cfg(map[string]any{"network": false})}})
	if err != nil || len(got[0].Config) != 0 {
		t.Fatalf("network false: %v %v", got, err)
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
