package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
)

const secretKey = "sk-segredo-de-teste-123"

// fakeProvider simula /models (OpenAI) e /api/tags (Ollama); só aceita secretKey.
func fakeProvider(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer "+secretKey {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"chave inválida: ` + r.Header.Get("Authorization") + `"}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-teste"},{"id":"outro-modelo"}]}`))
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3.2:1b"}]}`))
		case "/v1-quebrado/models":
			_, _ = w.Write([]byte(`<html>não é json</html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return srv, u.Host
}

type user struct {
	token string
	p     tenancy.Principal
}

func newUser(t *testing.T, e authEnv, email string) user {
	t.Helper()
	r := register(t, e, email)
	return user{
		token: r.body["access_token"].(string),
		p: tenancy.Principal{
			OrganizationID: uuid.MustParse(r.body["organization"].(map[string]any)["id"].(string)),
			UserID:         uuid.MustParse(r.body["user"].(map[string]any)["id"].(string)),
		},
	}
}

// colleague cria outro usuário na mesma organização de u.
func colleague(t *testing.T, e authEnv, u user) user {
	t.Helper()
	ctx := context.Background()
	conn := admin(t, e)
	var id uuid.UUID
	err := conn.QueryRow(ctx, `INSERT INTO users (name, email, password_hash) VALUES ('Caio', $1, 'x') RETURNING id`,
		"caio-"+randomHex()+"@exemplo.com").Scan(&id)
	if err == nil {
		_, err = conn.Exec(ctx, `INSERT INTO memberships (organization_id, user_id) VALUES ($1, $2)`, u.p.OrganizationID, id)
	}
	if err != nil {
		t.Fatal(err)
	}
	p := tenancy.Principal{OrganizationID: u.p.OrganizationID, UserID: id, Role: "member"}
	tok, err := e.tokens.Issue(p)
	if err != nil {
		t.Fatal(err)
	}
	return user{token: tok, p: p}
}

func admin(t *testing.T, e authEnv) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), e.adminURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

func expect(t *testing.T, r result, status int, code ...string) {
	t.Helper()
	if r.status != status || (len(code) > 0 && r.body["code"] != code[0]) {
		t.Fatalf("status = %d %v; esperado %d %v", r.status, r.body, status, code)
	}
}

func createProvider(t *testing.T, e authEnv, u user, body map[string]any) string {
	t.Helper()
	r := e.do(t, "POST", "/api/v1/providers", u.token, nil, body)
	expect(t, r, http.StatusCreated)
	return r.body["id"].(string)
}

func modelBody(providerID, name string) map[string]any {
	return map[string]any{
		"provider_id": providerID, "name": name,
		"capabilities": map[string]any{"context_window": 8192, "max_output_tokens": 1024, "supports_tools": true, "supports_streaming": true},
		"pricing":      map[string]any{"input_per_million_usd": "0.50", "output_per_million_usd": "1.5"},
	}
}

func TestProviderCRUDNeverExposesAPIKey(t *testing.T) {
	e := newEnv(t, false, nil)
	ana := newUser(t, e, "ana@exemplo.com")

	r := e.do(t, "POST", "/api/v1/providers", ana.token, nil, map[string]any{
		"name": "OpenAI", "type": "openai_compatible", "base_url": "https://api.exemplo.com/v1/", "api_key": secretKey,
	})
	expect(t, r, http.StatusCreated)
	id := r.body["id"].(string)
	if r.body["has_api_key"] != true || r.body["base_url"] != "https://api.exemplo.com/v1" || r.body["timeout_seconds"] != float64(60) {
		t.Fatalf("criação: %v", r.body)
	}
	for _, path := range []string{"/api/v1/providers/" + id, "/api/v1/providers"} {
		got := e.do(t, "GET", path, ana.token, nil, nil)
		expect(t, got, http.StatusOK)
		if strings.Contains(fmt.Sprint(got.body), secretKey) || got.body["api_key"] != nil {
			t.Fatalf("API key exposta em %s: %v", path, got.body)
		}
	}

	conn := admin(t, e)
	var stored int
	if err := conn.QueryRow(context.Background(),
		`SELECT count(*) FROM credentials WHERE position($1::bytea in ciphertext) > 0`, []byte(secretKey)).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("chave em claro no banco: %d %v", stored, err)
	}

	// Omitir api_key mantém; "" remove e apaga o texto cifrado.
	r = e.do(t, "PUT", "/api/v1/providers/"+id, ana.token, nil, map[string]any{
		"name": "OpenAI 2", "type": "openai_compatible", "base_url": "https://api.exemplo.com/v1",
	})
	expect(t, r, http.StatusOK)
	if r.body["has_api_key"] != true || r.body["name"] != "OpenAI 2" {
		t.Fatalf("update sem api_key: %v", r.body)
	}
	r = e.do(t, "PUT", "/api/v1/providers/"+id, ana.token, nil, map[string]any{
		"name": "OpenAI 2", "type": "openai_compatible", "base_url": "https://api.exemplo.com/v1", "api_key": "",
	})
	expect(t, r, http.StatusOK)
	var creds int
	_ = conn.QueryRow(context.Background(), `SELECT count(*) FROM credentials`).Scan(&creds)
	if r.body["has_api_key"] != false || creds != 0 {
		t.Fatalf("remover api_key: %v, credenciais restantes %d", r.body, creds)
	}

	expect(t, e.do(t, "DELETE", "/api/v1/providers/"+id, ana.token, nil, nil), http.StatusNoContent)
	expect(t, e.do(t, "GET", "/api/v1/providers/"+id, ana.token, nil, nil), http.StatusNotFound, "provider_not_found")
	assertAudit(t, e, "provider.created", "provider.updated", "provider.deleted")
}

func TestProviderValidationBlocksInternalAndInsecureURLs(t *testing.T) {
	e := newEnv(t, false, []string{"ollama:11434"})
	ana := newUser(t, e, "ana@exemplo.com")
	cases := map[string]map[string]any{
		"base_url": {"name": "x", "type": "openai_compatible", "base_url": "http://api.exemplo.com"},
		"name":     {"name": " ", "type": "ollama", "base_url": "http://ollama:11434"},
		"type":     {"name": "x", "type": "outro", "base_url": "https://api.exemplo.com"},
	}
	for _, url := range []string{"https://169.254.169.254", "https://localhost:8443", "http://postgres:5432", "https://[::1]/", "https://user:x@api.exemplo.com"} {
		cases[url] = map[string]any{"name": "x", "type": "openai_compatible", "base_url": url}
	}
	for name, body := range cases {
		r := e.do(t, "POST", "/api/v1/providers", ana.token, nil, body)
		if r.status != http.StatusBadRequest {
			t.Errorf("%s: status %d %v", name, r.status, r.body)
		}
	}
	// O host liberado pelo administrador aceita http.
	createProvider(t, e, ana, map[string]any{"name": "Ollama", "type": "ollama", "base_url": "http://ollama:11434"})
}

func TestProviderConnectionTest(t *testing.T) {
	_, host := fakeProvider(t)
	e := newEnv(t, false, []string{host})
	ana := newUser(t, e, "ana@exemplo.com")

	test := func(id string) map[string]any {
		t.Helper()
		r := e.do(t, "POST", "/api/v1/providers/"+id+"/test", ana.token, nil, nil)
		expect(t, r, http.StatusOK)
		return r.body
	}

	openai := createProvider(t, e, ana, map[string]any{"name": "Fake", "type": "openai_compatible", "base_url": "http://" + host + "/v1", "api_key": secretKey})
	if r := test(openai); r["ok"] != true || fmt.Sprint(r["available_models"]) != "[gpt-teste outro-modelo]" || r["latency_ms"] == nil {
		t.Fatalf("teste OpenAI: %v", r)
	}
	ollama := createProvider(t, e, ana, map[string]any{"name": "Ollama", "type": "ollama", "base_url": "http://" + host})
	if r := test(ollama); r["ok"] != true || fmt.Sprint(r["available_models"]) != "[llama3.2:1b]" {
		t.Fatalf("teste Ollama: %v", r)
	}

	wrong := createProvider(t, e, ana, map[string]any{"name": "Errada", "type": "openai_compatible", "base_url": "http://" + host + "/v1", "api_key": "sk-errada"})
	r := test(wrong)
	if r["ok"] != false || r["error_code"] != "auth_failed" || strings.Contains(fmt.Sprint(r), "sk-errada") {
		t.Fatalf("credencial recusada: %v", r)
	}
	broken := createProvider(t, e, ana, map[string]any{"name": "Quebrado", "type": "openai_compatible", "base_url": "http://" + host + "/v1-quebrado"})
	if r := test(broken); r["error_code"] != "invalid_response" || strings.Contains(fmt.Sprint(r), "html") {
		t.Fatalf("resposta inválida: %v", r)
	}

	// Um nome público que resolve para IP interno é barrado na conexão.
	// Simulado trocando a URL direto no banco, já que a validação recusaria.
	blocked := createProvider(t, e, ana, map[string]any{"name": "Interno", "type": "openai_compatible", "base_url": "https://api.exemplo.com"})
	if _, err := admin(t, e).Exec(context.Background(), `UPDATE ai_providers SET base_url = 'https://127.0.0.1:9' WHERE id = $1`, blocked); err != nil {
		t.Fatal(err)
	}
	if r := test(blocked); r["error_code"] != "blocked_destination" {
		t.Fatalf("destino interno: %v", r)
	}

	got := e.do(t, "GET", "/api/v1/providers/"+wrong, ana.token, nil, nil)
	if lt, _ := got.body["last_test"].(map[string]any); lt == nil || lt["error_code"] != "auth_failed" {
		t.Fatalf("last_test não gravado: %v", got.body)
	}
	assertAudit(t, e, "credential.decrypt", "provider.tested")

	var leaked int
	_ = admin(t, e).QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%sk-%'`).Scan(&leaked)
	if leaked != 0 {
		t.Fatal("API key na auditoria")
	}
}

func TestProvidersAreIsolatedFromColleaguesAndOtherOrganizations(t *testing.T) {
	_, host := fakeProvider(t)
	e := newEnv(t, false, []string{host})
	ana := newUser(t, e, "ana@exemplo.com")
	caio := colleague(t, e, ana)
	bia := newUser(t, e, "bia@exemplo.com")

	id := createProvider(t, e, ana, map[string]any{"name": "Da Ana", "type": "openai_compatible", "base_url": "http://" + host + "/v1", "api_key": secretKey})
	model := e.do(t, "POST", "/api/v1/models", ana.token, nil, modelBody(id, "gpt-teste"))
	expect(t, model, http.StatusCreated)
	modelID := model.body["id"].(string)

	for _, other := range []user{caio, bia} {
		expect(t, e.do(t, "GET", "/api/v1/providers/"+id, other.token, nil, nil), http.StatusNotFound)
		expect(t, e.do(t, "POST", "/api/v1/providers/"+id+"/test", other.token, nil, nil), http.StatusNotFound)
		expect(t, e.do(t, "PUT", "/api/v1/providers/"+id, other.token, nil, map[string]any{"name": "x", "type": "ollama", "base_url": "http://" + host}), http.StatusNotFound)
		expect(t, e.do(t, "DELETE", "/api/v1/providers/"+id, other.token, nil, nil), http.StatusNotFound)
		expect(t, e.do(t, "GET", "/api/v1/models/"+modelID, other.token, nil, nil), http.StatusNotFound)
		expect(t, e.do(t, "DELETE", "/api/v1/models/"+modelID, other.token, nil, nil), http.StatusNotFound)
		// Não dá para pendurar um modelo no provedor (e na chave) de outro.
		r := e.do(t, "POST", "/api/v1/models", other.token, nil, modelBody(id, "intruso"))
		expect(t, r, http.StatusBadRequest, "validation_failed")
		for _, path := range []string{"/api/v1/providers", "/api/v1/models"} {
			list := e.do(t, "GET", path, other.token, nil, nil)
			if items := list.body["items"].([]any); len(items) != 0 {
				t.Fatalf("%s vazou %d itens", path, len(items))
			}
		}
	}
}

func TestModelCRUDAndInUseProtection(t *testing.T) {
	e := newEnv(t, false, nil)
	ana := newUser(t, e, "ana@exemplo.com")
	prov := createProvider(t, e, ana, map[string]any{"name": "P", "type": "openai_compatible", "base_url": "https://api.exemplo.com"})
	other := createProvider(t, e, ana, map[string]any{"name": "Q", "type": "openai_compatible", "base_url": "https://api.exemplo.com"})

	r := e.do(t, "POST", "/api/v1/models", ana.token, nil, modelBody(prov, "gpt-teste"))
	expect(t, r, http.StatusCreated)
	id := r.body["id"].(string)
	if p := r.body["pricing"].(map[string]any); p["input_per_million_usd"] != "0.5" || r.body["enabled"] != true {
		t.Fatalf("modelo criado: %v", r.body)
	}
	expect(t, e.do(t, "POST", "/api/v1/models", ana.token, nil, modelBody(prov, "gpt-teste")), http.StatusConflict, "model_exists")

	bad := modelBody(prov, "x")
	bad["pricing"] = map[string]any{"input_per_million_usd": "-1", "output_per_million_usd": "0.1234567"}
	bad["capabilities"].(map[string]any)["max_output_tokens"] = 99999
	r = e.do(t, "POST", "/api/v1/models", ana.token, nil, bad)
	expect(t, r, http.StatusBadRequest, "validation_failed")
	if n := len(r.body["errors"].([]any)); n != 3 {
		t.Fatalf("esperava 3 erros de campo: %v", r.body["errors"])
	}

	upd := modelBody(prov, "gpt-teste")
	upd["enabled"] = false
	upd["display_name"] = "GPT de teste"
	r = e.do(t, "PUT", "/api/v1/models/"+id, ana.token, nil, upd)
	expect(t, r, http.StatusOK)
	if r.body["enabled"] != false || r.body["display_name"] != "GPT de teste" {
		t.Fatalf("update: %v", r.body)
	}
	expect(t, e.do(t, "PUT", "/api/v1/models/"+id, ana.token, nil, modelBody(other, "gpt-teste")), http.StatusBadRequest)

	e.do(t, "POST", "/api/v1/models", ana.token, nil, modelBody(other, "outro"))
	list := e.do(t, "GET", "/api/v1/models?provider_id="+prov, ana.token, nil, nil)
	if items := list.body["items"].([]any); len(items) != 1 {
		t.Fatalf("filtro por provedor: %v", list.body)
	}

	// Um agente usando o modelo impede excluir o modelo e o provedor.
	ctx := context.Background()
	conn := admin(t, e)
	var agent uuid.UUID
	err := conn.QueryRow(ctx, `
		INSERT INTO agents (organization_id, owner_user_id, workspace_id, name, instructions, model_id)
		SELECT $1, $2, w.id, 'Agente', 'Ajude.', $3 FROM workspaces w WHERE w.organization_id = $1 LIMIT 1
		RETURNING id`, ana.p.OrganizationID, ana.p.UserID, id).Scan(&agent)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, e.do(t, "DELETE", "/api/v1/models/"+id, ana.token, nil, nil), http.StatusConflict, "model_in_use")
	expect(t, e.do(t, "DELETE", "/api/v1/providers/"+prov, ana.token, nil, nil), http.StatusConflict, "provider_in_use")

	if _, err := conn.Exec(ctx, `DELETE FROM agents WHERE id = $1`, agent); err != nil {
		t.Fatal(err)
	}
	expect(t, e.do(t, "DELETE", "/api/v1/providers/"+prov, ana.token, nil, nil), http.StatusNoContent)
	expect(t, e.do(t, "GET", "/api/v1/models/"+id, ana.token, nil, nil), http.StatusNotFound, "model_not_found")
	assertAudit(t, e, "model.created", "model.updated")
}

func TestProviderListPagination(t *testing.T) {
	e := newEnv(t, false, nil)
	ana := newUser(t, e, "ana@exemplo.com")
	for i := range 25 {
		createProvider(t, e, ana, map[string]any{"name": fmt.Sprintf("P%02d", i), "type": "openai_compatible", "base_url": "https://api.exemplo.com"})
	}
	seen := map[string]bool{}
	var sizes []int
	path := "/api/v1/providers?limit=10"
	for {
		r := e.do(t, "GET", path, ana.token, nil, nil)
		expect(t, r, http.StatusOK)
		items := r.body["items"].([]any)
		sizes = append(sizes, len(items))
		for _, it := range items {
			seen[it.(map[string]any)["id"].(string)] = true
		}
		next, _ := r.body["next_cursor"].(string)
		if next == "" {
			break
		}
		path = "/api/v1/providers?limit=10&cursor=" + url.QueryEscape(next)
	}
	if fmt.Sprint(sizes) != "[10 10 5]" || len(seen) != 25 {
		t.Fatalf("páginas %v, %d itens distintos", sizes, len(seen))
	}
	first := e.do(t, "GET", "/api/v1/providers?limit=1", ana.token, nil, nil)
	if first.body["items"].([]any)[0].(map[string]any)["name"] != "P24" {
		t.Fatalf("mais recente primeiro: %v", first.body)
	}
	expect(t, e.do(t, "GET", "/api/v1/providers?cursor=xyz", ana.token, nil, nil), http.StatusBadRequest, "invalid_cursor")
	expect(t, e.do(t, "GET", "/api/v1/providers?limit=0", ana.token, nil, nil), http.StatusBadRequest, "invalid_limit")
}
