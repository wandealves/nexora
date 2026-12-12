package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type agentEnv struct {
	authEnv
	ana       user
	workspace string
	model     string
	other     string // segundo modelo do mesmo usuário
}

func newAgentEnv(t *testing.T) agentEnv {
	t.Helper()
	e := newEnv(t, false, nil)
	ana := newUser(t, e, "ana@exemplo.com")
	ws := e.do(t, "GET", "/api/v1/workspaces", ana.token, nil, nil)
	expect(t, ws, http.StatusOK)
	items := ws.body["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["is_default"] != true {
		t.Fatalf("workspaces: %v", ws.body)
	}
	prov := createProvider(t, e, ana, map[string]any{"name": "P", "type": "openai_compatible", "base_url": "https://api.exemplo.com"})
	mk := func(name string) string {
		r := e.do(t, "POST", "/api/v1/models", ana.token, nil, modelBody(prov, name))
		expect(t, r, http.StatusCreated)
		return r.body["id"].(string)
	}
	return agentEnv{authEnv: e, ana: ana, workspace: items[0].(map[string]any)["id"].(string), model: mk("gpt-a"), other: mk("gpt-b")}
}

func (e agentEnv) agentBody(extra map[string]any) map[string]any {
	b := map[string]any{"workspace_id": e.workspace, "name": "Atendente", "instructions": "Responda com educação.", "model_id": e.model}
	for k, v := range extra {
		b[k] = v
	}
	return b
}

func (e agentEnv) createAgent(t *testing.T, extra map[string]any) map[string]any {
	t.Helper()
	r := e.do(t, "POST", "/api/v1/agents", e.ana.token, nil, e.agentBody(extra))
	expect(t, r, http.StatusCreated)
	return r.body
}

func rev(a map[string]any) string { return strconv.Itoa(int(a["draft_revision"].(float64))) }

func TestAgentDraftLifecycleAndVersions(t *testing.T) {
	e := newAgentEnv(t)
	a := e.createAgent(t, map[string]any{"objectives": []string{" Resolver dúvidas ", ""}, "limits": map[string]any{"max_iterations": 5}})
	id := a["id"].(string)
	if a["status"] != "draft" || a["published_version"] != nil || a["has_unpublished_changes"] != true ||
		a["autonomy_level"] != "assistant" || fmt.Sprint(a["objectives"]) != "[Resolver dúvidas]" {
		t.Fatalf("criação: %v", a)
	}
	tools := e.do(t, "GET", "/api/v1/agents/"+id+"/tools", e.ana.token, nil, nil)
	if fmt.Sprint(names(tools.body)) != "[current_time memory_search]" {
		t.Fatalf("ferramentas padrão: %v", tools.body)
	}

	// Ativar sem versão publicada não pode.
	expect(t, e.do(t, "POST", "/api/v1/agents/"+id+"/activate", e.ana.token, nil, nil), http.StatusConflict, "agent_not_published")

	v1 := e.do(t, "POST", "/api/v1/agents/"+id+"/publish", e.ana.token, nil, map[string]any{"notes": "primeira"})
	expect(t, v1, http.StatusCreated)
	snap := v1.body["snapshot"].(map[string]any)
	limits := snap["limits"].(map[string]any)
	if v1.body["version"] != float64(1) || snap["schema_version"] != float64(1) || limits["max_iterations"] != float64(5) ||
		limits["max_tool_calls"] != float64(20) || snap["model"].(map[string]any)["name"] != "gpt-a" || len(snap["tools"].([]any)) != 2 {
		t.Fatalf("snapshot v1: %v", v1.body)
	}
	expect(t, e.do(t, "POST", "/api/v1/agents/"+id+"/publish", e.ana.token, nil, nil), http.StatusConflict, "no_unpublished_changes")

	got := e.do(t, "GET", "/api/v1/agents/"+id, e.ana.token, nil, nil)
	if got.body["published_version"] != float64(1) || got.body["has_unpublished_changes"] != false {
		t.Fatalf("depois de publicar: %v", got.body)
	}

	// Editar o rascunho não muda a versão publicada.
	upd := e.do(t, "PUT", "/api/v1/agents/"+id, e.ana.token, nil, e.agentBody(map[string]any{"name": "Atendente 2", "model_id": e.other}), "If-Match", `"`+rev(got.body)+`"`)
	expect(t, upd, http.StatusOK)
	if upd.body["has_unpublished_changes"] != true || upd.body["published_version"] != float64(1) {
		t.Fatalf("edição: %v", upd.body)
	}
	v2 := e.do(t, "POST", "/api/v1/agents/"+id+"/publish", e.ana.token, nil, nil)
	expect(t, v2, http.StatusCreated)
	if v2.body["version"] != float64(2) || v2.body["snapshot"].(map[string]any)["name"] != "Atendente 2" {
		t.Fatalf("v2: %v", v2.body)
	}
	versions := e.do(t, "GET", "/api/v1/agents/"+id+"/versions", e.ana.token, nil, nil)
	if items := versions.body["items"].([]any); len(items) != 2 || items[0].(map[string]any)["version"] != float64(2) {
		t.Fatalf("versões: %v", versions.body)
	}

	// Versões publicadas são imutáveis no banco.
	if _, err := admin(t, e.authEnv).Exec(context.Background(), `UPDATE agent_versions SET notes = 'x'`); err == nil ||
		!strings.Contains(err.Error(), "imutável") {
		t.Fatalf("UPDATE em agent_versions: %v", err)
	}

	// Ciclo de vida.
	for _, step := range []struct{ action, status string }{
		{"activate", "active"}, {"activate", "active"}, {"pause", "paused"}, {"activate", "active"}, {"archive", "archived"},
	} {
		r := e.do(t, "POST", "/api/v1/agents/"+id+"/"+step.action, e.ana.token, nil, nil)
		expect(t, r, http.StatusOK)
		if r.body["status"] != step.status {
			t.Fatalf("%s: %v", step.action, r.body)
		}
	}
	expect(t, e.do(t, "POST", "/api/v1/agents/"+id+"/activate", e.ana.token, nil, nil), http.StatusConflict, "invalid_transition")
	expect(t, e.do(t, "POST", "/api/v1/agents/"+id+"/pause", e.ana.token, nil, nil), http.StatusConflict, "invalid_transition")
	expect(t, e.do(t, "PUT", "/api/v1/agents/"+id, e.ana.token, nil, e.agentBody(nil)), http.StatusConflict, "agent_archived")
	expect(t, e.do(t, "POST", "/api/v1/agents/"+id+"/publish", e.ana.token, nil, nil), http.StatusConflict, "agent_archived")
	expect(t, e.do(t, "DELETE", "/api/v1/agents/"+id, e.ana.token, nil, nil), http.StatusConflict, "agent_published")

	// Pausar um rascunho nunca ativado não é permitido.
	draft := e.createAgent(t, nil)
	expect(t, e.do(t, "POST", "/api/v1/agents/"+draft["id"].(string)+"/pause", e.ana.token, nil, nil), http.StatusConflict, "invalid_transition")
	expect(t, e.do(t, "DELETE", "/api/v1/agents/"+draft["id"].(string), e.ana.token, nil, nil), http.StatusNoContent)
	expect(t, e.do(t, "GET", "/api/v1/agents/"+draft["id"].(string), e.ana.token, nil, nil), http.StatusNotFound, "agent_not_found")

	assertAudit(t, e.authEnv, "agent.created", "agent.updated", "agent.published", "agent.activated", "agent.paused", "agent.archived", "agent.deleted")
}

func names(body map[string]any) []string {
	var out []string
	for _, t := range body["tools"].([]any) {
		out = append(out, t.(map[string]any)["name"].(string))
	}
	return out
}

func TestAgentValidation(t *testing.T) {
	e := newAgentEnv(t)
	caio := colleague(t, e.authEnv, e.ana)
	// Modelo de um colega da mesma organização: a chave estrangeira aceitaria.
	prov := createProvider(t, e.authEnv, caio, map[string]any{"name": "Do Caio", "type": "openai_compatible", "base_url": "https://api.exemplo.com"})
	r := e.do(t, "POST", "/api/v1/models", caio.token, nil, modelBody(prov, "do-caio"))
	expect(t, r, http.StatusCreated)
	caioModel := r.body["id"].(string)

	cases := map[string]map[string]any{
		"model_id":                     {"model_id": caioModel},
		"fallback_model_id":            {"fallback_model_id": e.model},
		"autonomy_level":               {"autonomy_level": "proactive"},
		"name":                         {"name": "  "},
		"instructions":                 {"instructions": ""},
		"limits.max_iterations":        {"limits": map[string]any{"max_iterations": 51}},
		"limits.max_cost_usd":          {"limits": map[string]any{"max_cost_usd": "-1"}},
		"generation.temperature":       {"generation": map[string]any{"temperature": 3}},
		"generation.max_output_tokens": {"generation": map[string]any{"max_output_tokens": 999999}},
		"avatar_url":                   {"avatar_url": "http://exemplo.com/a.png"},
		"workspace_id":                 {"workspace_id": "00000000-0000-7000-8000-000000000000"},
	}
	for field, extra := range cases {
		r := e.do(t, "POST", "/api/v1/agents", e.ana.token, nil, e.agentBody(extra))
		expect(t, r, http.StatusBadRequest, "validation_failed")
		if got := fmt.Sprint(r.body["errors"]); !strings.Contains(got, "field:"+field) {
			t.Errorf("%s: erros %s", field, got)
		}
	}
}

func TestAgentConcurrentEditsAndTools(t *testing.T) {
	e := newAgentEnv(t)
	a := e.createAgent(t, nil)
	id, r0 := a["id"].(string), rev(a)

	// Duas edições a partir da mesma revisão: só uma vence.
	var wg sync.WaitGroup
	statuses := make([]int, 2)
	for i := range statuses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i] = e.do(t, "PUT", "/api/v1/agents/"+id, e.ana.token, nil, e.agentBody(map[string]any{"name": fmt.Sprint("Edição ", i)}), "If-Match", r0).status
		}()
	}
	wg.Wait()
	if !(statuses[0] == 200 && statuses[1] == 409 || statuses[0] == 409 && statuses[1] == 200) {
		t.Fatalf("edições simultâneas: %v", statuses)
	}
	expect(t, e.do(t, "PUT", "/api/v1/agents/"+id, e.ana.token, nil, e.agentBody(nil), "If-Match", "abc"), http.StatusBadRequest)

	cur := e.do(t, "GET", "/api/v1/agents/"+id, e.ana.token, nil, nil)
	body := map[string]any{"tools": []map[string]any{
		{"name": "http_get", "config": map[string]any{"allowed_domains": []string{"API.exemplo.com"}}},
		{"name": "memory_save"},
	}}
	set := e.do(t, "PUT", "/api/v1/agents/"+id+"/tools", e.ana.token, nil, body, "If-Match", rev(cur.body))
	expect(t, set, http.StatusOK)
	if fmt.Sprint(names(set.body)) != "[http_get memory_save]" || set.body["draft_revision"] != cur.body["draft_revision"].(float64)+1 {
		t.Fatalf("ferramentas: %v", set.body)
	}
	// A revisão antiga já não vale para gravar ferramentas.
	expect(t, e.do(t, "PUT", "/api/v1/agents/"+id+"/tools", e.ana.token, nil, body, "If-Match", rev(cur.body)), http.StatusConflict, "stale_revision")

	for name, tools := range map[string][]map[string]any{
		"desconhecida": {{"name": "shell"}},
		"sem domínio":  {{"name": "http_get"}},
		"com IP":       {{"name": "http_get", "config": map[string]any{"allowed_domains": []string{"169.254.169.254"}}}},
	} {
		r := e.do(t, "PUT", "/api/v1/agents/"+id+"/tools", e.ana.token, nil, map[string]any{"tools": tools})
		if r.status != http.StatusBadRequest {
			t.Errorf("%s: %d %v", name, r.status, r.body)
		}
	}

	v := e.do(t, "POST", "/api/v1/agents/"+id+"/publish", e.ana.token, nil, nil)
	expect(t, v, http.StatusCreated)
	snapTools := fmt.Sprint(v.body["snapshot"].(map[string]any)["tools"])
	if !strings.Contains(snapTools, "api.exemplo.com") || !strings.Contains(snapTools, "risk:draft") {
		t.Fatalf("ferramentas no snapshot: %s", snapTools)
	}

	cat := e.do(t, "GET", "/api/v1/tools", e.ana.token, nil, nil)
	if n := len(cat.body["items"].([]any)); n != 5 {
		t.Fatalf("catálogo: %v", cat.body)
	}

	dup := e.do(t, "POST", "/api/v1/agents/"+id+"/duplicate", e.ana.token, nil, nil)
	expect(t, dup, http.StatusCreated)
	dupTools := e.do(t, "GET", "/api/v1/agents/"+dup.body["id"].(string)+"/tools", e.ana.token, nil, nil)
	if !strings.HasPrefix(dup.body["name"].(string), "Cópia de ") || dup.body["status"] != "draft" ||
		dup.body["published_version"] != nil || fmt.Sprint(names(dupTools.body)) != "[http_get memory_save]" {
		t.Fatalf("duplicata: %v %v", dup.body, dupTools.body)
	}
}

func TestPublishedVersionProtectsItsModel(t *testing.T) {
	e := newAgentEnv(t)
	a := e.createAgent(t, nil)
	id := a["id"].(string)
	expect(t, e.do(t, "POST", "/api/v1/agents/"+id+"/publish", e.ana.token, nil, nil), http.StatusCreated)

	// O rascunho passa a usar outro modelo; a versão publicada ainda usa o primeiro.
	cur := e.do(t, "GET", "/api/v1/agents/"+id, e.ana.token, nil, nil)
	expect(t, e.do(t, "PUT", "/api/v1/agents/"+id, e.ana.token, nil, e.agentBody(map[string]any{"model_id": e.other}), "If-Match", rev(cur.body)), http.StatusOK)
	expect(t, e.do(t, "DELETE", "/api/v1/models/"+e.model, e.ana.token, nil, nil), http.StatusConflict, "model_in_use")

	// Publicar com o modelo desativado é recusado.
	m := e.do(t, "GET", "/api/v1/models/"+e.other, e.ana.token, nil, nil)
	upd := modelBody(m.body["provider_id"].(string), "gpt-b")
	upd["enabled"] = false
	expect(t, e.do(t, "PUT", "/api/v1/models/"+e.other, e.ana.token, nil, upd), http.StatusOK)
	expect(t, e.do(t, "POST", "/api/v1/agents/"+id+"/publish", e.ana.token, nil, nil), http.StatusBadRequest, "model_unavailable")
}

func TestAgentsAreIsolated(t *testing.T) {
	e := newAgentEnv(t)
	caio := colleague(t, e.authEnv, e.ana)
	bia := newUser(t, e.authEnv, "bia@exemplo.com")
	a := e.createAgent(t, nil)
	id := a["id"].(string)
	expect(t, e.do(t, "POST", "/api/v1/agents/"+id+"/publish", e.ana.token, nil, nil), http.StatusCreated)

	routes := []struct{ method, path string }{
		{"GET", ""}, {"PUT", ""}, {"DELETE", ""}, {"POST", "/activate"}, {"POST", "/pause"}, {"POST", "/archive"},
		{"POST", "/duplicate"}, {"POST", "/publish"}, {"GET", "/versions"}, {"GET", "/tools"}, {"PUT", "/tools"},
	}
	for _, other := range []user{caio, bia} {
		for _, rt := range routes {
			var body any
			switch {
			case rt.method == "PUT" && rt.path == "":
				body = e.agentBody(nil)
			case rt.path == "/tools":
				body = map[string]any{"tools": []any{}}
			}
			r := e.do(t, rt.method, "/api/v1/agents/"+id+rt.path, other.token, nil, body)
			if r.status != http.StatusNotFound {
				t.Errorf("%s %s por outro usuário: %d %v", rt.method, rt.path, r.status, r.body)
			}
		}
		list := e.do(t, "GET", "/api/v1/agents", other.token, nil, nil)
		if n := len(list.body["items"].([]any)); n != 0 {
			t.Fatalf("lista vazou %d agentes", n)
		}
	}
	// A outra organização não vê o workspace da Ana.
	expect(t, e.do(t, "GET", "/api/v1/workspaces/"+e.workspace, bia.token, nil, nil), http.StatusNotFound, "workspace_not_found")
	// O agente continua intacto.
	got := e.do(t, "GET", "/api/v1/agents/"+id, e.ana.token, nil, nil)
	if got.body["status"] != "draft" || got.body["name"] != "Atendente" {
		t.Fatalf("agente alterado por outro usuário: %v", got.body)
	}
}

func TestAgentListFiltersAndPagination(t *testing.T) {
	e := newAgentEnv(t)
	for i := range 12 {
		a := e.createAgent(t, map[string]any{"name": fmt.Sprintf("A%02d", i)})
		if i%3 == 0 {
			e.do(t, "POST", "/api/v1/agents/"+a["id"].(string)+"/archive", e.ana.token, nil, nil)
		}
	}
	seen, path := 0, "/api/v1/agents?limit=5"
	for {
		r := e.do(t, "GET", path, e.ana.token, nil, nil)
		expect(t, r, http.StatusOK)
		seen += len(r.body["items"].([]any))
		next, _ := r.body["next_cursor"].(string)
		if next == "" {
			break
		}
		path = "/api/v1/agents?limit=5&cursor=" + url.QueryEscape(next)
	}
	archived := e.do(t, "GET", "/api/v1/agents?status=archived", e.ana.token, nil, nil)
	byWorkspace := e.do(t, "GET", "/api/v1/agents?workspace_id="+e.workspace, e.ana.token, nil, nil)
	if seen != 12 || len(archived.body["items"].([]any)) != 4 || len(byWorkspace.body["items"].([]any)) != 12 {
		t.Fatalf("total %d, arquivados %v, por workspace %d", seen, archived.body["items"], len(byWorkspace.body["items"].([]any)))
	}
}
