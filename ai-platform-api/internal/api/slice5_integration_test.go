package api_test

import (
	"context"
	"hash/fnv"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/wandealves/nexora/ai-platform-api/internal/platform/embeddings"
)

// fakeEmbedder imita o bge-m3: bag of words com hash em 1024 dimensões,
// normalizado. Textos com palavras em comum ficam próximos.
type fakeEmbedder struct{ down atomic.Bool }

func (f *fakeEmbedder) Model() string { return "fake-embed" }

func (f *fakeEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	if f.down.Load() {
		return nil, embeddings.ErrUnavailable
	}
	vec := make([]float32, embeddings.Dimensions)
	for _, w := range strings.Fields(strings.ToLower(text)) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(strings.Trim(w, ".,;:!?")))
		vec[h.Sum32()%embeddings.Dimensions]++
	}
	var norm float64
	for _, v := range vec {
		norm += float64(v * v)
	}
	if norm == 0 {
		vec[0], norm = 1, 1
	}
	for i := range vec {
		vec[i] /= float32(math.Sqrt(norm))
	}
	return vec, nil
}

// ================================================================ tarefas

func TestTaskLifecycleIdempotencyAndCommand(t *testing.T) {
	e := newConvEnv(t)
	ctx := context.Background()

	draft := e.createAgent(t, nil)
	expect(t, e.do(t, "POST", "/api/v1/tasks", e.ana.token, nil, map[string]any{"agent_id": draft["id"], "input": "Resuma"}),
		http.StatusConflict, "agent_not_active")
	expect(t, e.do(t, "POST", "/api/v1/tasks", e.ana.token, nil, map[string]any{"agent_id": e.agent, "input": "  "}),
		http.StatusBadRequest, "validation_failed")

	body := map[string]any{"agent_id": e.agent, "title": "Relatório", "input": "Que horas são em Lisboa?"}
	created := e.do(t, "POST", "/api/v1/tasks", e.ana.token, nil, body, "Idempotency-Key", "tarefa-1")
	expect(t, created, http.StatusAccepted)
	task := created.body
	id := task["id"].(string)
	latest := task["latest_run"].(map[string]any)
	if task["status"] != "queued" || task["agent_name"] != "Atendente" || task["result"] != nil ||
		latest["task_id"] != id || latest["conversation_id"] != nil {
		t.Fatalf("tarefa: %v", task)
	}

	// Mesma chave: mesma tarefa, nada publicado de novo.
	again := e.do(t, "POST", "/api/v1/tasks", e.ana.token, nil, body, "Idempotency-Key", "tarefa-1")
	expect(t, again, http.StatusAccepted)
	if again.body["id"] != id {
		t.Fatalf("idempotência: %v", again.body)
	}
	cmds := e.pub.sent()
	if len(cmds) != 1 {
		t.Fatalf("comandos: %d", len(cmds))
	}
	cmd := cmds[0]
	if cmd.Task.Kind != "task" || cmd.Task.TaskID == nil || cmd.Task.TaskID.String() != id ||
		cmd.Task.ConversationID != nil || cmd.RunID.String() != latest["id"] {
		t.Fatalf("comando: %+v", cmd.Task)
	}
	// O token carrega um escopo por ferramenta da versão publicada.
	claims := jwt.MapClaims{}
	if _, err := jwt.ParseWithClaims(cmd.ContextToken, claims, func(*jwt.Token) (any, error) { return e.ctxPub, nil },
		jwt.WithValidMethods([]string{"EdDSA"})); err != nil {
		t.Fatal(err)
	}
	var scopes []string
	for _, s := range claims["scopes"].([]any) {
		scopes = append(scopes, s.(string))
	}
	if !slices.Contains(scopes, "tool:current_time") || !slices.Contains(scopes, "tool:memory_search") ||
		slices.Contains(scopes, "tool:memory_save") {
		t.Fatalf("escopos: %v", scopes)
	}

	list := e.do(t, "GET", "/api/v1/tasks?status=queued&agent_id="+e.agent, e.ana.token, nil, nil)
	expect(t, list, http.StatusOK)
	if items := list.body["items"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != id {
		t.Fatalf("lista: %v", list.body)
	}
	if items := e.do(t, "GET", "/api/v1/tasks?status=succeeded", e.ana.token, nil, nil).body["items"].([]any); len(items) != 0 {
		t.Fatalf("filtro por status: %v", items)
	}

	// Cancelar na fila: o Go encerra o Run.
	cancel := e.do(t, "POST", "/api/v1/tasks/"+id+"/cancel", e.ana.token, nil, nil)
	expect(t, cancel, http.StatusAccepted)
	if cancel.body["status"] != "cancelled" {
		t.Fatalf("cancelar: %v", cancel.body)
	}
	expect(t, e.do(t, "POST", "/api/v1/tasks/"+id+"/cancel", e.ana.token, nil, nil), http.StatusConflict, "no_active_run")
	if v, _ := e.rdb.Get(ctx, "cancel:"+latest["id"].(string)).Result(); v != "1" {
		t.Fatal("sem flag de cancelamento")
	}

	execs := e.do(t, "GET", "/api/v1/tasks/"+id+"/executions", e.ana.token, nil, nil)
	expect(t, execs, http.StatusOK)
	if items := execs.body["items"].([]any); len(items) != 1 || items[0].(map[string]any)["status"] != "cancelled" {
		t.Fatalf("execuções: %v", execs.body)
	}

	// O engine grava o resultado; a API devolve.
	other := e.do(t, "POST", "/api/v1/tasks", e.ana.token, nil, map[string]any{"agent_id": e.agent, "input": "Outra"})
	expect(t, other, http.StatusAccepted)
	oid := other.body["id"].(string)
	conn := admin(t, e.authEnv)
	if _, err := conn.Exec(ctx, `UPDATE tasks SET result = 'Pronto.' WHERE id = $1`, oid); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `UPDATE task_executions SET status = 'succeeded', finished_at = now() WHERE task_id = $1`, oid); err != nil {
		t.Fatal(err)
	}
	got := e.do(t, "GET", "/api/v1/tasks/"+oid, e.ana.token, nil, nil)
	expect(t, got, http.StatusOK)
	if got.body["status"] != "succeeded" || got.body["result"] != "Pronto." {
		t.Fatalf("tarefa concluída: %v", got.body)
	}
	assertAudit(t, e.authEnv, "task.created", "run.created", "run.stop_requested")
}

func TestDispatcherRepublishesTaskRun(t *testing.T) {
	e := newConvEnv(t)
	ctx := context.Background()
	created := e.do(t, "POST", "/api/v1/tasks", e.ana.token, nil, map[string]any{"agent_id": e.agent, "input": "Oi"})
	expect(t, created, http.StatusAccepted)
	id := created.body["id"].(string)
	run := created.body["latest_run"].(map[string]any)["id"].(string)
	if _, err := admin(t, e.authEnv).Exec(ctx,
		`UPDATE task_executions SET last_published_at = now() - interval '20 seconds' WHERE id = $1`, run); err != nil {
		t.Fatal(err)
	}
	before := len(e.pub.sent())
	if err := e.runs.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	cmds := e.pub.sent()[before:]
	if len(cmds) != 1 || cmds[0].Task.Kind != "task" || cmds[0].Task.TaskID.String() != id || cmds[0].RunID.String() != run {
		t.Fatalf("republicado: %+v", cmds)
	}

	// Prazo vencido: o dispatcher encerra sem tentar o stream de conversa.
	if _, err := admin(t, e.authEnv).Exec(ctx,
		`UPDATE task_executions SET deadline = now() - interval '1 second' WHERE id = $1`, run); err != nil {
		t.Fatal(err)
	}
	if err := e.runs.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	got := e.do(t, "GET", "/api/v1/tasks/"+id, e.ana.token, nil, nil)
	if got.body["status"] != "timed_out" {
		t.Fatalf("tarefa vencida: %v", got.body)
	}
}

func TestTasksAreIsolated(t *testing.T) {
	e := newConvEnv(t)
	created := e.do(t, "POST", "/api/v1/tasks", e.ana.token, nil, map[string]any{"agent_id": e.agent, "input": "Oi"})
	expect(t, created, http.StatusAccepted)
	id := created.body["id"].(string)

	caio := colleague(t, e.authEnv, e.ana)
	bia := newUser(t, e.authEnv, "bia@exemplo.com")
	for _, u := range []user{caio, bia} {
		expect(t, e.do(t, "GET", "/api/v1/tasks/"+id, u.token, nil, nil), http.StatusNotFound, "task_not_found")
		expect(t, e.do(t, "POST", "/api/v1/tasks/"+id+"/cancel", u.token, nil, nil), http.StatusNotFound)
		expect(t, e.do(t, "GET", "/api/v1/tasks/"+id+"/executions", u.token, nil, nil), http.StatusNotFound)
		if items := e.do(t, "GET", "/api/v1/tasks", u.token, nil, nil).body["items"].([]any); len(items) != 0 {
			t.Fatalf("lista de outro usuário: %v", items)
		}
		// O agente da Ana não serve para os outros.
		expect(t, e.do(t, "POST", "/api/v1/tasks", u.token, nil, map[string]any{"agent_id": e.agent, "input": "Oi"}),
			http.StatusBadRequest, "agent_not_found")
	}
}

// =============================================================== memórias

func TestMemoriesCreateSearchDeleteAndIsolation(t *testing.T) {
	e := newConvEnv(t)
	ctx := context.Background()

	mine := e.do(t, "POST", "/api/v1/memories", e.ana.token, nil, map[string]any{
		"content": "Prefiro relatórios em PDF toda segunda-feira",
	})
	expect(t, mine, http.StatusCreated)
	if mine.body["source"] != "user" || mine.body["agent_id"] != nil || mine.body["sensitivity"] != "internal" {
		t.Fatalf("memória: %v", mine.body)
	}
	agentMem := e.do(t, "POST", "/api/v1/memories", e.ana.token, nil, map[string]any{
		"content": "O cliente Acme usa o plano anual", "agent_id": e.agent, "sensitivity": "confidential",
	})
	expect(t, agentMem, http.StatusCreated)

	// Mesmo conteúdo com outra caixa e espaços: duplicada.
	expect(t, e.do(t, "POST", "/api/v1/memories", e.ana.token, nil, map[string]any{
		"content": "  prefiro RELATÓRIOS em pdf   toda segunda-feira ",
	}), http.StatusConflict, "memory_exists")
	expect(t, e.do(t, "POST", "/api/v1/memories", e.ana.token, nil, map[string]any{"content": ""}),
		http.StatusBadRequest, "validation_failed")
	expect(t, e.do(t, "POST", "/api/v1/memories", e.ana.token, nil, map[string]any{
		"content": "x", "expires_at": time.Now().Add(-time.Hour).Format(time.RFC3339),
	}), http.StatusBadRequest, "validation_failed")

	list := e.do(t, "GET", "/api/v1/memories", e.ana.token, nil, nil)
	expect(t, list, http.StatusOK)
	if items := list.body["items"].([]any); len(items) != 2 {
		t.Fatalf("lista: %v", list.body)
	}
	byAgent := e.do(t, "GET", "/api/v1/memories?agent_id="+e.agent, e.ana.token, nil, nil)
	if items := byAgent.body["items"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != agentMem.body["id"] {
		t.Fatalf("filtro por agente: %v", byAgent.body)
	}

	search := e.do(t, "GET", "/api/v1/memories?q=relatórios+em+PDF", e.ana.token, nil, nil)
	expect(t, search, http.StatusOK)
	items := search.body["items"].([]any)
	if len(items) == 0 || items[0].(map[string]any)["id"] != mine.body["id"] || items[0].(map[string]any)["score"] == nil {
		t.Fatalf("busca: %v", search.body)
	}

	// Colega da mesma organização e outra organização não veem nada.
	caio := colleague(t, e.authEnv, e.ana)
	bia := newUser(t, e.authEnv, "bia@exemplo.com")
	for _, u := range []user{caio, bia} {
		for _, path := range []string{"/api/v1/memories", "/api/v1/memories?q=relatórios"} {
			r := e.do(t, "GET", path, u.token, nil, nil)
			if r.status != 200 || len(r.body["items"].([]any)) != 0 {
				t.Fatalf("%s de outro usuário: %v", path, r.body)
			}
		}
		expect(t, e.do(t, "DELETE", "/api/v1/memories/"+mine.body["id"].(string), u.token, nil, nil), http.StatusNotFound)
		expect(t, e.do(t, "POST", "/api/v1/memories", u.token, nil, map[string]any{"content": "oi", "agent_id": e.agent}),
			http.StatusBadRequest, "agent_not_found")
	}

	// Sem embeddings: criar e buscar falham com 503; listar continua.
	e.emb.down.Store(true)
	expect(t, e.do(t, "POST", "/api/v1/memories", e.ana.token, nil, map[string]any{"content": "nova"}),
		http.StatusServiceUnavailable, "embeddings_unavailable")
	expect(t, e.do(t, "GET", "/api/v1/memories?q=pdf", e.ana.token, nil, nil), http.StatusServiceUnavailable, "embeddings_unavailable")
	expect(t, e.do(t, "GET", "/api/v1/memories", e.ana.token, nil, nil), http.StatusOK)
	e.emb.down.Store(false)

	expect(t, e.do(t, "DELETE", "/api/v1/memories/"+mine.body["id"].(string), e.ana.token, nil, nil), http.StatusNoContent)
	expect(t, e.do(t, "DELETE", "/api/v1/memories/"+mine.body["id"].(string), e.ana.token, nil, nil), http.StatusNotFound)
	assertAudit(t, e.authEnv, "memory.created", "memory.deleted")

	// A auditoria não guarda o conteúdo da memória.
	var leaked int
	if err := admin(t, e.authEnv).QueryRow(ctx,
		`SELECT count(*) FROM audit_logs WHERE metadata::text ILIKE '%Acme%' OR metadata::text ILIKE '%PDF%'`).Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Fatal("conteúdo de memória na auditoria")
	}
}

// ======================================================= consumo e limite

func TestUsageReportAndOrganizationBudget(t *testing.T) {
	e := newConvEnv(t)
	ctx := context.Background()
	conn := admin(t, e.authEnv)
	caio := colleague(t, e.authEnv, e.ana)

	created := e.do(t, "POST", "/api/v1/tasks", e.ana.token, nil, map[string]any{"agent_id": e.agent, "input": "Oi"})
	expect(t, created, http.StatusAccepted)
	run := created.body["latest_run"].(map[string]any)["id"].(string)
	var provider string
	if err := conn.QueryRow(ctx, `SELECT provider_id FROM ai_models LIMIT 1`).Scan(&provider); err != nil {
		t.Fatal(err)
	}
	insert := func(owner, model, cost string, in, out int, at time.Time) {
		t.Helper()
		if _, err := conn.Exec(ctx, `
			INSERT INTO usage_records (organization_id, owner_user_id, run_id, agent_id, provider_id, model,
			                           input_tokens, output_tokens, cost_usd, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::numeric, $10)`,
			e.ana.p.OrganizationID, owner, run, e.agent, provider, model, in, out, cost, at); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	today := now.Format(time.DateOnly)
	insert(e.ana.p.UserID.String(), "gpt-a", "0.250000", 100, 50, now)
	insert(e.ana.p.UserID.String(), "gpt-b", "0.100000", 10, 5, now)
	insert(caio.p.UserID.String(), "gpt-a", "1.000000", 1000, 500, now)

	r := e.do(t, "GET", "/api/v1/usage?from="+today+"&to="+today, e.ana.token, nil, nil)
	expect(t, r, http.StatusOK)
	items := r.body["items"].([]any)
	totals := r.body["totals"].(map[string]any)
	if r.body["group_by"] != "agent" || len(items) != 1 || items[0].(map[string]any)["label"] != "Atendente" ||
		totals["cost_usd"] != "0.350000" || totals["input_tokens"] != float64(110) || totals["runs"] != float64(1) {
		t.Fatalf("consumo por agente: %v", r.body)
	}
	byModel := e.do(t, "GET", "/api/v1/usage?from="+today+"&to="+today+"&group_by=model", e.ana.token, nil, nil)
	models := byModel.body["items"].([]any)
	if len(models) != 2 || models[0].(map[string]any)["key"] != "gpt-a" || models[0].(map[string]any)["cost_usd"] != "0.250000" {
		t.Fatalf("consumo por modelo: %v", byModel.body)
	}
	byDay := e.do(t, "GET", "/api/v1/usage?from="+today+"&to="+today+"&group_by=day", e.ana.token, nil, nil)
	if days := byDay.body["items"].([]any); len(days) != 1 || days[0].(map[string]any)["key"] != today {
		t.Fatalf("consumo por dia: %v", byDay.body)
	}
	// O colega vê só o próprio consumo.
	if c := e.do(t, "GET", "/api/v1/usage?from="+today+"&to="+today, caio.token, nil, nil); c.body["totals"].(map[string]any)["cost_usd"] != "1.000000" {
		t.Fatalf("consumo do colega: %v", c.body)
	}
	expect(t, e.do(t, "GET", "/api/v1/usage?from=2026-02-01&to=2026-01-01", e.ana.token, nil, nil), http.StatusBadRequest, "invalid_range")
	expect(t, e.do(t, "GET", "/api/v1/usage?from=2024-01-01&to=2026-01-01", e.ana.token, nil, nil), http.StatusBadRequest, "invalid_range")

	// Gasto do mês é da organização inteira; sem limite, o campo some.
	org := e.do(t, "GET", "/api/v1/organization", e.ana.token, nil, nil)
	expect(t, org, http.StatusOK)
	if org.body["month_spend_usd"] != "1.350000" {
		t.Fatalf("organização: %v", org.body)
	}
	if _, ok := org.body["monthly_budget_usd"]; ok {
		t.Fatalf("limite deveria estar ausente: %v", org.body)
	}

	expect(t, e.do(t, "PATCH", "/api/v1/organization", caio.token, nil, map[string]any{"monthly_budget_usd": "1"}),
		http.StatusForbidden, "forbidden")
	expect(t, e.do(t, "PATCH", "/api/v1/organization", e.ana.token, nil, map[string]any{"monthly_budget_usd": "abc"}),
		http.StatusBadRequest, "validation_failed")
	set := e.do(t, "PATCH", "/api/v1/organization", e.ana.token, nil, map[string]any{"monthly_budget_usd": "50"})
	expect(t, set, http.StatusOK)
	if set.body["monthly_budget_usd"] != "50.00" {
		t.Fatalf("limite: %v", set.body)
	}
	cleared := e.do(t, "PATCH", "/api/v1/organization", e.ana.token, nil, map[string]any{"monthly_budget_usd": nil})
	expect(t, cleared, http.StatusOK)
	if _, ok := cleared.body["monthly_budget_usd"]; ok {
		t.Fatalf("limite removido: %v", cleared.body)
	}
	assertAudit(t, e.authEnv, "organization.budget_updated")
}
