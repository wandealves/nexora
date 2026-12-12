package agents

import (
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
)

// ToolSpec descreve uma ferramenta do catálogo. A execução fica no engine
// (seção 9.3 da spec do engine); aqui só se decide o que pode ser habilitado
// em cada agente e com qual configuração.
type ToolSpec struct {
	Name        string
	Version     string
	Description string
	Risk        gen.ToolRisk
	Idempotent  bool
	InputSchema map[string]any
	// DefaultOn: habilitada em agentes novos.
	DefaultOn bool
	// validate normaliza e valida a config; nil aceita só config vazia.
	validate func(map[string]any) (map[string]any, []httpx.FieldError)
}

// Riscos permitidos no MVP (sem Approval Center).
var allowedRisks = map[gen.ToolRisk]bool{gen.ToolRiskRead: true, gen.ToolRiskDraft: true}

var catalog = map[string]ToolSpec{
	"current_time": {
		Name: "current_time", Version: "1", Risk: gen.ToolRiskRead, Idempotent: true, DefaultOn: true,
		Description: "Data e hora atuais no fuso horário informado.",
		InputSchema: object(map[string]any{
			"timezone": map[string]any{"type": "string", "description": "Fuso IANA, ex.: America/Sao_Paulo"},
		}),
	},
	"http_get": {
		Name: "http_get", Version: "1", Risk: gen.ToolRiskRead, Idempotent: true,
		Description: "GET em URLs dos domínios permitidos neste agente (texto ou JSON, tamanho limitado, sem redes internas).",
		InputSchema: object(map[string]any{
			"url": map[string]any{"type": "string", "format": "uri"},
		}, "url"),
		validate: validateHTTPGet,
	},
	"memory_search": {
		Name: "memory_search", Version: "1", Risk: gen.ToolRiskRead, Idempotent: true, DefaultOn: true,
		Description: "Busca nas memórias do usuário e do agente.",
		InputSchema: object(map[string]any{
			"query": map[string]any{"type": "string", "maxLength": 1000},
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 20},
		}, "query"),
	},
	"memory_save": {
		Name: "memory_save", Version: "1", Risk: gen.ToolRiskDraft, Idempotent: false,
		Description: "Grava um fato na memória do agente, com a conversa de origem.",
		InputSchema: object(map[string]any{
			"content": map[string]any{"type": "string", "maxLength": 2000},
		}, "content"),
	},
	"kb_search": {
		Name: "kb_search", Version: "1", Risk: gen.ToolRiskRead, Idempotent: true,
		Description: "Busca na base de conhecimento (prévia: ainda sem documentos indexados).",
		InputSchema: object(map[string]any{
			"query": map[string]any{"type": "string", "maxLength": 1000},
		}, "query"),
	},
}

func object(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// Catalog devolve as ferramentas em ordem alfabética.
func Catalog() []ToolSpec {
	out := make([]ToolSpec, 0, len(catalog))
	for _, t := range catalog {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DefaultTools são as habilitadas em agentes novos.
func DefaultTools() []EnabledTool {
	var out []EnabledTool
	for _, t := range Catalog() {
		if t.DefaultOn {
			out = append(out, EnabledTool{Name: t.Name, Config: map[string]any{}})
		}
	}
	return out
}

// EnabledTool é uma ferramenta habilitada num agente, com a config validada.
type EnabledTool struct {
	Name   string
	Config map[string]any
}

// ErrToolRiskNotAllowed indica uma ferramenta de risco acima do permitido.
var ErrToolRiskNotAllowed = errors.New("agents: risco da ferramenta não permitido")

// ValidateTools confere nomes, riscos e configs, e devolve a lista
// normalizada. Erros de campo usam o índice: tools[2].config.allowed_domains.
func ValidateTools(in []gen.AgentTool) ([]EnabledTool, error) {
	var (
		fields []httpx.FieldError
		out    []EnabledTool
		seen   = map[string]bool{}
	)
	if len(in) > 50 {
		return nil, &ValidationError{Fields: []httpx.FieldError{{Field: "tools", Message: "no máximo 50 ferramentas"}}}
	}
	for i, t := range in {
		prefix := fmt.Sprintf("tools[%d]", i)
		spec, ok := catalog[t.Name]
		switch {
		case !ok:
			fields = append(fields, httpx.FieldError{Field: prefix + ".name", Message: "ferramenta desconhecida"})
			continue
		case seen[t.Name]:
			fields = append(fields, httpx.FieldError{Field: prefix + ".name", Message: "ferramenta repetida"})
			continue
		case !allowedRisks[spec.Risk]:
			return nil, ErrToolRiskNotAllowed
		}
		seen[t.Name] = true

		cfg := map[string]any{}
		if t.Config != nil {
			cfg = *t.Config
		}
		if spec.validate == nil {
			if len(cfg) > 0 {
				fields = append(fields, httpx.FieldError{Field: prefix + ".config", Message: "esta ferramenta não tem configuração"})
				continue
			}
		} else {
			norm, errs := spec.validate(cfg)
			for _, e := range errs {
				fields = append(fields, httpx.FieldError{Field: prefix + ".config." + e.Field, Message: e.Message})
			}
			cfg = norm
		}
		out = append(out, EnabledTool{Name: t.Name, Config: cfg})
	}
	if len(fields) > 0 {
		return nil, &ValidationError{Fields: fields}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

const maxAllowedDomains = 50

func validateHTTPGet(cfg map[string]any) (map[string]any, []httpx.FieldError) {
	bad := func(msg string) (map[string]any, []httpx.FieldError) {
		return nil, []httpx.FieldError{{Field: "allowed_domains", Message: msg}}
	}
	for k := range cfg {
		if k != "allowed_domains" {
			return nil, []httpx.FieldError{{Field: k, Message: "campo desconhecido"}}
		}
	}
	raw, ok := cfg["allowed_domains"].([]any)
	if !ok || len(raw) == 0 {
		return bad("informe pelo menos um domínio")
	}
	if len(raw) > maxAllowedDomains {
		return bad(fmt.Sprintf("no máximo %d domínios", maxAllowedDomains))
	}
	seen := map[string]bool{}
	domains := make([]any, 0, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			return bad("use uma lista de textos")
		}
		d, err := normalizeDomain(s)
		if err != nil {
			return bad(fmt.Sprintf("%q: %s", s, err.Error()))
		}
		if !seen[d] {
			seen[d] = true
			domains = append(domains, d)
		}
	}
	return map[string]any{"allowed_domains": domains}, nil
}

// normalizeDomain aceita "api.exemplo.com" ou "*.exemplo.com": só nomes
// públicos, sem IP, porta, esquema ou caminho.
func normalizeDomain(s string) (string, error) {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	host := strings.TrimPrefix(d, "*.")
	switch {
	case host == "" || len(d) > 253:
		return "", errors.New("domínio inválido")
	case strings.ContainsAny(host, "*:/?#@[] "):
		return "", errors.New("use só o nome do host, sem esquema, porta ou caminho")
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", errors.New("endereços IP não são permitidos")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".local") {
		return "", errors.New("domínios internos não são permitidos")
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return "", errors.New("use um domínio completo, como api.exemplo.com")
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return "", errors.New("domínio inválido")
		}
		for _, r := range l {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return "", errors.New("domínio inválido")
			}
		}
	}
	return d, nil
}
