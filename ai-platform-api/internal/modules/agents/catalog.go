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

// Riscos aceitos no catálogo. Desde o Approval Center (fatia 6), todos: o
// engine pede aprovação conforme a autonomia do agente.
var allowedRisks = map[gen.ToolRisk]bool{
	gen.ToolRiskRead: true, gen.ToolRiskDraft: true, gen.ToolRiskWrite: true,
	gen.ToolRiskDestructive: true, gen.ToolRiskExternalIrreversible: true,
}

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
	"fs_list": {
		Name: "fs_list", Version: "1", Risk: gen.ToolRiskRead, Idempotent: true,
		Description: "Lista arquivos e pastas do workspace do agente (/workspace).",
		InputSchema: object(map[string]any{
			"path":      map[string]any{"type": "string", "maxLength": 1024, "description": "Pasta; vazio = raiz"},
			"pattern":   map[string]any{"type": "string", "maxLength": 200, "description": "Filtro, ex.: *.md"},
			"recursive": map[string]any{"type": "boolean"},
		}),
	},
	"fs_read": {
		Name: "fs_read", Version: "1", Risk: gen.ToolRiskRead, Idempotent: true,
		Description: "Lê um arquivo de texto do workspace do agente.",
		InputSchema: object(map[string]any{
			"path":      map[string]any{"type": "string", "minLength": 1, "maxLength": 1024},
			"max_chars": map[string]any{"type": "integer", "minimum": 1, "maximum": 100000},
		}, "path"),
	},
	"fs_write": {
		Name: "fs_write", Version: "1", Risk: gen.ToolRiskWrite, Idempotent: true,
		Description: "Cria ou substitui um arquivo de texto no workspace (a versão anterior é guardada).",
		InputSchema: object(map[string]any{
			"path":    map[string]any{"type": "string", "minLength": 1, "maxLength": 1024},
			"content": map[string]any{"type": "string", "maxLength": 200000},
		}, "path", "content"),
	},
	"fs_edit": {
		Name: "fs_edit", Version: "1", Risk: gen.ToolRiskWrite, Idempotent: false,
		Description: "Substitui um trecho exato (que aparece uma única vez) de um arquivo do workspace.",
		InputSchema: object(map[string]any{
			"path":     map[string]any{"type": "string", "minLength": 1, "maxLength": 1024},
			"old_text": map[string]any{"type": "string", "minLength": 1, "maxLength": 50000},
			"new_text": map[string]any{"type": "string", "maxLength": 50000},
		}, "path", "old_text", "new_text"),
	},
	"fs_delete": {
		Name: "fs_delete", Version: "1", Risk: gen.ToolRiskDestructive, Idempotent: false,
		Description: "Move um arquivo ou pasta do workspace para a lixeira.",
		InputSchema: object(map[string]any{
			"path": map[string]any{"type": "string", "minLength": 1, "maxLength": 1024},
		}, "path"),
	},
	"shell_exec": {
		Name: "shell_exec", Version: "1", Risk: gen.ToolRiskWrite, Idempotent: false,
		Description: "Roda um comando bash num sandbox isolado, na pasta do workspace (sem rede, salvo se configurado).",
		InputSchema: object(map[string]any{
			"command":         map[string]any{"type": "string", "minLength": 1, "maxLength": 4000},
			"timeout_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": 600},
		}, "command"),
		validate: validateShellExec,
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

// validateShellExec: opções do sandbox. Todas opcionais; o padrão é sem
// rede, 60 s e 512 MB.
func validateShellExec(cfg map[string]any) (map[string]any, []httpx.FieldError) {
	out := map[string]any{}
	var errs []httpx.FieldError
	intIn := func(key string, lo, hi int) {
		v, ok := cfg[key]
		if !ok {
			return
		}
		f, ok := v.(float64)
		if !ok || f != float64(int(f)) || int(f) < lo || int(f) > hi {
			errs = append(errs, httpx.FieldError{Field: key, Message: fmt.Sprintf("use um inteiro entre %d e %d", lo, hi)})
			return
		}
		out[key] = int(f)
	}
	for k := range cfg {
		switch k {
		case "network", "timeout_seconds", "memory_mb":
		default:
			errs = append(errs, httpx.FieldError{Field: k, Message: "campo desconhecido"})
		}
	}
	if v, ok := cfg["network"]; ok {
		b, ok := v.(bool)
		if !ok {
			errs = append(errs, httpx.FieldError{Field: "network", Message: "use true ou false"})
		} else if b {
			out["network"] = true
		}
	}
	intIn("timeout_seconds", 1, 600)
	intIn("memory_mb", 128, 4096)
	return out, errs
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
