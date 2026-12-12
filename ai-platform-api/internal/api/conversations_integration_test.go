package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/wandealves/nexora/ai-platform-api/internal/modules/runs"
)

// fakePublisher guarda os comandos que iriam para o RabbitMQ.
type fakePublisher struct {
	mu   sync.Mutex
	msgs []runs.StartCommand
	fail bool
}

func (f *fakePublisher) Publish(_ context.Context, _, _ string, body []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("broker fora do ar")
	}
	var cmd runs.StartCommand
	if err := json.Unmarshal(body, &cmd); err != nil {
		return err
	}
	f.msgs = append(f.msgs, cmd)
	return nil
}

func (f *fakePublisher) sent() []runs.StartCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runs.StartCommand(nil), f.msgs...)
}

func (f *fakePublisher) setFail(v bool) {
	f.mu.Lock()
	f.fail = v
	f.mu.Unlock()
}

type convEnv struct {
	agentEnv
	agent string
}

// newConvEnv cria Ana com um agente publicado e ativo. Precisa de Redis.
func newConvEnv(t *testing.T) convEnv {
	t.Helper()
	e := newAgentEnv(t)
	if e.rdb == nil {
		t.Skip("TEST_REDIS_ADDR não definido; teste de conversa pulado")
	}
	a := e.createAgent(t, map[string]any{"limits": map[string]any{"timeout_seconds": 60}})
	id := a["id"].(string)
	expect(t, e.do(t, "POST", "/api/v1/agents/"+id+"/publish", e.ana.token, nil, nil), http.StatusCreated)
	expect(t, e.do(t, "POST", "/api/v1/agents/"+id+"/activate", e.ana.token, nil, nil), http.StatusOK)
	return convEnv{agentEnv: e, agent: id}
}

func (e convEnv) newConversation(t *testing.T, u user) string {
	t.Helper()
	r := e.do(t, "POST", "/api/v1/conversations", u.token, nil, map[string]any{"agent_id": e.agent, "title": "Dúvida"})
	expect(t, r, http.StatusCreated)
	return r.body["id"].(string)
}

func (e convEnv) send(t *testing.T, conv, text string, headers ...string) result {
	t.Helper()
	return e.do(t, "POST", "/api/v1/conversations/"+conv+"/messages", e.ana.token, nil, map[string]any{"content": text}, headers...)
}

func runOf(r result) map[string]any { return r.body["run"].(map[string]any) }

// --------------------------------------------------------------- jornada

func TestConversationSendCreatesRunAndPublishesSignedCommand(t *testing.T) {
	e := newConvEnv(t)

	draft := e.createAgent(t, nil)
	expect(t, e.do(t, "POST", "/api/v1/conversations", e.ana.token, nil, map[string]any{"agent_id": draft["id"]}),
		http.StatusConflict, "agent_not_active")

	conv := e.newConversation(t, e.ana)
	got := e.do(t, "GET", "/api/v1/conversations/"+conv, e.ana.token, nil, nil)
	expect(t, got, http.StatusOK)
	if got.body["agent_name"] != "Atendente" || got.body["active_run_id"] != nil {
		t.Fatalf("conversa: %v", got.body)
	}

	sent := e.send(t, conv, "Qual o horário de atendimento?")
	expect(t, sent, http.StatusAccepted)
	run, msg := runOf(sent), sent.body["message"].(map[string]any)
	if run["status"] != "queued" || msg["role"] != "user" || msg["run_id"] != run["id"] {
		t.Fatalf("envio: %v", sent.body)
	}

	cmds := e.pub.sent()
	if len(cmds) != 1 {
		t.Fatalf("comandos publicados: %d", len(cmds))
	}
	cmd := cmds[0]
	if cmd.Type != "run.start" || cmd.RunID.String() != run["id"] || cmd.Task.InputMessageID.String() != msg["id"] ||
		cmd.Task.ConversationID.String() != conv || cmd.AgentVersionID.String() != run["agent_version_id"] {
		t.Fatalf("comando: %+v", cmd)
	}
	var limits runs.Limits
	if err := json.Unmarshal(cmd.Limits, &limits); err != nil || limits.TimeoutSeconds != 60 {
		t.Fatalf("limits: %s", cmd.Limits)
	}

	// O context token é verificável só com a chave pública do engine e
	// carrega o tenant e o Run certos.
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(cmd.ContextToken, claims, func(*jwt.Token) (any, error) { return e.ctxPub, nil },
		jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithAudience("nexora-engine"), jwt.WithIssuer("nexora-api"))
	if err != nil {
		t.Fatal(err)
	}
	if claims["org"] != e.ana.p.OrganizationID.String() || claims["sub"] != e.ana.p.UserID.String() ||
		claims["run"] != run["id"] || claims["agv"] != run["agent_version_id"] {
		t.Fatalf("claims: %v", claims)
	}

	// Uma execução por vez na conversa.
	expect(t, e.send(t, conv, "Outra pergunta"), http.StatusConflict, "run_in_progress")
	got = e.do(t, "GET", "/api/v1/conversations/"+conv, e.ana.token, nil, nil)
	if got.body["active_run_id"] != run["id"] || got.body["last_message_at"] == nil {
		t.Fatalf("conversa: %v", got.body)
	}
	r := e.do(t, "GET", "/api/v1/runs/"+run["id"].(string), e.ana.token, nil, nil)
	expect(t, r, http.StatusOK)
	if r.body["status"] != "queued" || r.body["conversation_id"] != conv {
		t.Fatalf("run: %v", r.body)
	}
	msgs := e.do(t, "GET", "/api/v1/conversations/"+conv+"/messages", e.ana.token, nil, nil)
	if items := msgs.body["items"].([]any); len(items) != 1 {
		t.Fatalf("mensagens: %v", msgs.body)
	}
	assertAudit(t, e.authEnv, "conversation.created", "run.created")
}

func TestStopCancelsQueuedRunAndFlagsRunningRun(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)
	expect(t, e.do(t, "POST", "/api/v1/conversations/"+conv+"/stop", e.ana.token, nil, nil), http.StatusConflict, "no_active_run")

	// Na fila: o Go cancela direto e avisa pelo stream.
	first := runOf(e.send(t, conv, "Oi"))["id"].(string)
	stop := e.do(t, "POST", "/api/v1/conversations/"+conv+"/stop", e.ana.token, nil, nil)
	expect(t, stop, http.StatusAccepted)
	if stop.body["status"] != "cancelled" || stop.body["error_code"] != "cancelled" {
		t.Fatalf("stop: %v", stop.body)
	}
	events := streamEvents(t, e, conv)
	if len(events) != 1 || events[0].Type != "run.status_changed" || events[0].Data["status"] != "cancelled" {
		t.Fatalf("eventos: %+v", events)
	}

	// Em execução: só a flag; quem muda o status é o engine.
	second := runOf(e.send(t, conv, "De novo"))["id"].(string)
	if _, err := admin(t, e.authEnv).Exec(context.Background(),
		`UPDATE task_executions SET status = 'running' WHERE id = $1`, second); err != nil {
		t.Fatal(err)
	}
	stop = e.do(t, "POST", "/api/v1/conversations/"+conv+"/stop", e.ana.token, nil, nil)
	expect(t, stop, http.StatusAccepted)
	if stop.body["status"] != "running" {
		t.Fatalf("stop: %v", stop.body)
	}
	for _, id := range []string{first, second} {
		if v, err := e.rdb.Get(context.Background(), "cancel:"+id).Result(); err != nil || v != "1" {
			t.Fatalf("flag de cancelamento de %s: %q %v", id, v, err)
		}
	}
	assertAudit(t, e.authEnv, "run.stop_requested")
}

func TestSendMessageIdempotencyAndValidation(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)

	expect(t, e.send(t, conv, "   "), http.StatusBadRequest, "validation_failed")
	expect(t, e.send(t, conv, strings.Repeat("a", 32001)), http.StatusBadRequest, "validation_failed")

	a := e.send(t, conv, "Oi", "Idempotency-Key", "envio-1")
	b := e.send(t, conv, "Oi", "Idempotency-Key", "envio-1")
	expect(t, a, http.StatusAccepted)
	expect(t, b, http.StatusAccepted)
	if runOf(a)["id"] != runOf(b)["id"] || a.body["message"].(map[string]any)["id"] != b.body["message"].(map[string]any)["id"] {
		t.Fatalf("repetição criou outro Run: %v / %v", a.body, b.body)
	}
	if n := len(e.pub.sent()); n != 1 {
		t.Fatalf("publicações: %d", n)
	}
	msgs := e.do(t, "GET", "/api/v1/conversations/"+conv+"/messages", e.ana.token, nil, nil)
	if items := msgs.body["items"].([]any); len(items) != 1 {
		t.Fatalf("mensagens: %d", len(items))
	}
	other := e.newConversation(t, e.ana)
	expect(t, e.send(t, other, "Oi", "Idempotency-Key", "envio-1"), http.StatusConflict, "idempotency_key_reused")
}

func TestConcurrentSendsCreateOneRun(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)
	var wg sync.WaitGroup
	statuses := make([]int, 6)
	for i := range statuses {
		wg.Go(func() { statuses[i] = e.send(t, conv, "Oi").status })
	}
	wg.Wait()
	accepted := 0
	for _, s := range statuses {
		switch s {
		case http.StatusAccepted:
			accepted++
		case http.StatusConflict:
		default:
			t.Fatalf("status inesperado: %v", statuses)
		}
	}
	if accepted != 1 {
		t.Fatalf("aceitos = %d (%v)", accepted, statuses)
	}
}

func TestSendStillAcceptedWhenBrokerIsDown(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)
	e.pub.setFail(true)
	r := e.send(t, conv, "Oi")
	expect(t, r, http.StatusAccepted)
	if runOf(r)["status"] != "queued" {
		t.Fatalf("run: %v", r.body)
	}
}

func TestArchivedConversationRefusesMessages(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)
	arch := e.do(t, "POST", "/api/v1/conversations/"+conv+"/archive", e.ana.token, nil, nil)
	expect(t, arch, http.StatusOK)
	if arch.body["status"] != "archived" {
		t.Fatalf("archive: %v", arch.body)
	}
	expect(t, e.send(t, conv, "Oi"), http.StatusConflict, "conversation_archived")
	list := e.do(t, "GET", "/api/v1/conversations?status=active", e.ana.token, nil, nil)
	if items := list.body["items"].([]any); len(items) != 0 {
		t.Fatalf("lista ativa: %v", items)
	}
	assertAudit(t, e.authEnv, "conversation.archived")
}

// ------------------------------------------------------------------- SSE

type sseEvent struct {
	ID   string
	Type string
	Data map[string]any
}

// openStream abre o SSE e devolve um leitor de eventos (ignora comentários).
func openStream(t *testing.T, e authEnv, token, conv, lastID string) (*http.Response, func() (sseEvent, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", e.srv.URL+"/api/v1/conversations/"+conv+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	sc := bufio.NewScanner(resp.Body)
	next := func() (sseEvent, error) {
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if ev.Type != "" {
					return ev, nil
				}
			case strings.HasPrefix(line, "id: "):
				ev.ID = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				ev.Type = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				var env struct {
					Data map[string]any `json:"data"`
				}
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &env); err != nil {
					return ev, err
				}
				ev.Data = env.Data
			}
		}
		if err := sc.Err(); err != nil {
			return ev, err
		}
		return ev, errors.New("stream encerrado")
	}
	return resp, next
}

// streamEvents lê do início do stream (Last-Event-ID 0-0) o que já existe.
func streamEvents(t *testing.T, e convEnv, conv string) []sseEvent {
	t.Helper()
	n, err := e.rdb.XLen(context.Background(), runs.StreamKey(uuid.MustParse(conv))).Result()
	if err != nil {
		t.Fatal(err)
	}
	_, next := openStream(t, e.authEnv, e.ana.token, conv, "0-0")
	var out []sseEvent
	for range n {
		ev, err := next()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
	}
	return out
}

func TestSSEDeliversInOrderAndResumesFromLastEventID(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)
	convID, run := uuid.MustParse(conv), uuid.New()

	resp, next := openStream(t, e.authEnv, e.ana.token, conv, "")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	ev := e.runs.Events()
	ctx := context.Background()
	for _, text := range []string{"Olá", ", tudo", " bem?"} {
		if err := ev.Publish(ctx, convID, run, "message.delta", map[string]any{"text": text}); err != nil {
			t.Fatal(err)
		}
	}
	var got []sseEvent
	for range 3 {
		e, err := next()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, e)
	}
	if got[0].Data["text"] != "Olá" || got[2].Data["text"] != " bem?" || got[0].Type != "message.delta" {
		t.Fatalf("eventos: %+v", got)
	}

	// Reconexão: só o que veio depois do último ID recebido.
	_, again := openStream(t, e.authEnv, e.ana.token, conv, got[0].ID)
	for _, want := range []string{", tudo", " bem?"} {
		e, err := again()
		if err != nil || e.Data["text"] != want {
			t.Fatalf("retomada: %+v %v", e, err)
		}
	}
}

// ------------------------------------------------------------ isolamento

func TestConversationsAreIsolated(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)
	run := runOf(e.send(t, conv, "Oi"))["id"].(string)

	stranger := newUser(t, e.authEnv, "bia@exemplo.com")
	mate := colleague(t, e.authEnv, e.ana)
	for _, u := range []user{stranger, mate} {
		for _, path := range []string{"/api/v1/conversations/" + conv, "/api/v1/conversations/" + conv + "/messages", "/api/v1/runs/" + run} {
			expect(t, e.do(t, "GET", path, u.token, nil, nil), http.StatusNotFound)
		}
		expect(t, e.do(t, "POST", "/api/v1/conversations/"+conv+"/messages", u.token, nil, map[string]any{"content": "x"}), http.StatusNotFound)
		expect(t, e.do(t, "POST", "/api/v1/conversations/"+conv+"/stop", u.token, nil, nil), http.StatusNotFound)
		expect(t, e.do(t, "POST", "/api/v1/conversations/"+conv+"/archive", u.token, nil, nil), http.StatusNotFound)
		resp, _ := openStream(t, e.authEnv, u.token, conv, "0-0")
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("stream de outro usuário: %d", resp.StatusCode)
		}
		list := e.do(t, "GET", "/api/v1/conversations", u.token, nil, nil)
		if items := list.body["items"].([]any); len(items) != 0 {
			t.Fatalf("lista de outro usuário: %v", items)
		}
		// O agente de Ana não serve para abrir conversa de outra pessoa.
		expect(t, e.do(t, "POST", "/api/v1/conversations", u.token, nil, map[string]any{"agent_id": e.agent}),
			http.StatusBadRequest, "agent_not_found")
	}
}

// ------------------------------------------------------------ dispatcher

func TestDispatcherRepublishesExpiresAndGivesUp(t *testing.T) {
	e := newConvEnv(t)
	ctx := context.Background()
	conn := admin(t, e.authEnv)
	newRun := func() (string, string) {
		conv := e.newConversation(t, e.ana)
		return conv, runOf(e.send(t, conv, "Oi"))["id"].(string)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	_, fresh := newRun() // publicado agora: o dispatcher não mexe
	_, lost := newRun()  // publicação "perdida" há 20 s
	exec(`UPDATE task_executions SET last_published_at = now() - interval '20 seconds' WHERE id = $1`, lost)
	convLate, late := newRun() // prazo vencido
	exec(`UPDATE task_executions SET deadline = now() - interval '1 second' WHERE id = $1`, late)
	_, dead := newRun() // worker morto duas vezes
	exec(`UPDATE task_executions SET status = 'running', resume_count = 2, lease_until = now() - interval '1 second',
	      last_published_at = now() - interval '20 seconds' WHERE id = $1`, dead)
	_, stuck := newRun() // nunca foi aceito pelo broker
	exec(`UPDATE task_executions SET publish_attempts = 5, last_published_at = now() - interval '20 seconds' WHERE id = $1`, stuck)

	before := len(e.pub.sent())
	if err := e.runs.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	cmds := e.pub.sent()[before:]
	if len(cmds) != 1 || cmds[0].RunID.String() != lost {
		t.Fatalf("republicados: %+v", cmds)
	}
	status := func(id string) (s string, code *string, attempts int) {
		t.Helper()
		if err := conn.QueryRow(ctx, `SELECT status, error_code, publish_attempts FROM task_executions WHERE id = $1`, id).
			Scan(&s, &code, &attempts); err != nil {
			t.Fatal(err)
		}
		return
	}
	for id, want := range map[string][2]string{
		fresh: {"queued", ""}, lost: {"queued", ""}, late: {"timed_out", "timed_out"},
		dead: {"failed", "resume_limit"}, stuck: {"failed", "dispatch_failed"},
	} {
		s, code, _ := status(id)
		if s != want[0] || (want[1] != "" && (code == nil || *code != want[1])) {
			t.Fatalf("run %s: %s %v; esperado %v", id, s, code, want)
		}
	}
	if _, _, n := status(lost); n != 1 {
		t.Fatalf("publish_attempts = %d", n)
	}
	if v, _ := e.rdb.Get(ctx, "cancel:"+late).Result(); v != "1" {
		t.Fatal("Run vencido sem flag de cancelamento")
	}
	evs := streamEvents(t, e, convLate)
	if len(evs) != 2 || evs[0].Type != "run.error" || evs[1].Data["status"] != "timed_out" {
		t.Fatalf("eventos do Run vencido: %+v", evs)
	}
	assertAudit(t, e.authEnv, "run.timed_out", "run.failed")

	// Republicado de novo só depois de mais 15 s.
	if err := e.runs.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(e.pub.sent()); n != before+1 {
		t.Fatalf("republicou cedo demais: %d", n-before)
	}
}
