package api_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/wandealves/nexora/ai-platform-api/internal/platform/runner"
)

// ============================================================ runner falso

type fakeFiles struct {
	mu    sync.Mutex
	files map[string][]byte // org/agent/caminho
	down  bool
}

func newFakeFiles() *fakeFiles { return &fakeFiles{files: map[string][]byte{}} }

func key(org, agent uuid.UUID, p string) string { return org.String() + "/" + agent.String() + "/" + p }

func (f *fakeFiles) check(p string) error {
	if f.down {
		return runner.ErrUnavailable
	}
	if strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
		return runner.ErrInvalidPath
	}
	return nil
}

func (f *fakeFiles) List(_ context.Context, org, agent uuid.UUID, dir string, _, _ bool) ([]runner.Entry, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(dir); err != nil {
		return nil, false, err
	}
	prefix := key(org, agent, "")
	var out []runner.Entry
	for k, v := range f.files {
		if strings.HasPrefix(k, prefix) {
			out = append(out, runner.Entry{Path: strings.TrimPrefix(k, prefix), Type: "file", Size: int64(len(v)), Modified: time.Now()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, false, nil
}

func (f *fakeFiles) Read(_ context.Context, org, agent uuid.UUID, p string) (io.ReadCloser, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(p); err != nil {
		return nil, 0, err
	}
	data, ok := f.files[key(org, agent, p)]
	if !ok {
		return nil, 0, runner.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
}

func (f *fakeFiles) Write(_ context.Context, org, agent uuid.UUID, p string, data []byte) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(p); err != nil {
		return false, err
	}
	if len(data) > runner.MaxFileBytes {
		return false, runner.ErrTooLarge
	}
	_, existed := f.files[key(org, agent, p)]
	f.files[key(org, agent, p)] = append([]byte(nil), data...)
	return existed, nil
}

func (f *fakeFiles) Delete(_ context.Context, org, agent uuid.UUID, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(p); err != nil {
		return err
	}
	if _, ok := f.files[key(org, agent, p)]; !ok {
		return runner.ErrNotFound
	}
	delete(f.files, key(org, agent, p))
	return nil
}

func (f *fakeFiles) setDown(v bool) {
	f.mu.Lock()
	f.down = v
	f.mu.Unlock()
}

// ============================================================ arquivos

func (e authEnv) raw(t *testing.T, method, path, bearer string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func TestAgentFilesUploadListDownloadDeleteAndIsolation(t *testing.T) {
	e := newConvEnv(t)
	base := "/api/v1/agents/" + e.agent + "/files"

	status, body := e.raw(t, "PUT", base+"/content?path=docs/notas.md", e.ana.token, []byte("olá\n"))
	if status != http.StatusOK || !strings.Contains(string(body), `"existed":false`) {
		t.Fatalf("upload: %d %s", status, body)
	}
	list := e.do(t, "GET", base, e.ana.token, nil, nil)
	expect(t, list, http.StatusOK)
	entries := list.body["entries"].([]any)
	if len(entries) != 1 || entries[0].(map[string]any)["path"] != "docs/notas.md" {
		t.Fatalf("lista: %v", list.body)
	}
	status, body = e.raw(t, "GET", base+"/content?path=docs/notas.md", e.ana.token, nil)
	if status != http.StatusOK || string(body) != "olá\n" {
		t.Fatalf("download: %d %q", status, body)
	}
	// A pasta é a da organização e do agente da Ana.
	if _, ok := e.files.files[key(e.ana.p.OrganizationID, uuid.MustParse(e.agent), "docs/notas.md")]; !ok {
		t.Fatalf("arquivo fora da pasta do agente: %v", e.files.files)
	}

	expect(t, e.do(t, "GET", base+"/content?path=../x", e.ana.token, nil, nil), http.StatusBadRequest)
	expect(t, e.do(t, "GET", base+"/content?path=nao.md", e.ana.token, nil, nil), http.StatusNotFound)

	// Outro usuário (mesma organização ou outra) não alcança o agente.
	caio := colleague(t, e.authEnv, e.ana)
	bia := newUser(t, e.authEnv, "bia@exemplo.com")
	for _, u := range []user{caio, bia} {
		expect(t, e.do(t, "GET", base, u.token, nil, nil), http.StatusNotFound, "agent_not_found")
		if s, _ := e.raw(t, "PUT", base+"/content?path=x.md", u.token, []byte("x")); s != http.StatusNotFound {
			t.Fatalf("upload de outro usuário: %d", s)
		}
		expect(t, e.do(t, "DELETE", base+"?path=docs/notas.md", u.token, nil, nil), http.StatusNotFound)
	}

	expect(t, e.do(t, "DELETE", base+"?path=docs/notas.md", e.ana.token, nil, nil), http.StatusNoContent)
	e.files.setDown(true)
	expect(t, e.do(t, "GET", base, e.ana.token, nil, nil), http.StatusServiceUnavailable, "sandbox_unavailable")
	assertAudit(t, e.authEnv, "agent_file.uploaded", "agent_file.deleted")
}

// =========================================================== aprovações

// pending põe o Run de uma mensagem em espera, como o engine faria, com um
// pedido de aprovação; o Run parou há waited.
func pending(t *testing.T, e convEnv, conv string, waited, ttl time.Duration) (run, approval string) {
	t.Helper()
	run = runOf(e.send(t, conv, "Crie notas.md"))["id"].(string)
	ctx := context.Background()
	conn := admin(t, e.authEnv)
	if _, err := conn.Exec(ctx, `UPDATE task_executions SET status = 'waiting_for_approval',
		waiting_since = now() - $2::interval WHERE id = $1`, run, waited.String()); err != nil {
		t.Fatal(err)
	}
	err := conn.QueryRow(ctx, `
		INSERT INTO approvals (organization_id, owner_user_id, run_id, agent_id, conversation_id,
		  tool_call_id, tool_name, tool_version, risk, arguments_preview, payload_hash, expires_at)
		SELECT organization_id, owner_user_id, id, $2, conversation_id, 'call_1', 'fs_write', '1',
		  'write', '{"path":"notas.md","content":"oi"}', repeat('a', 64), now() + $3::interval
		FROM task_executions WHERE id = $1 RETURNING id`, run, e.agent, ttl.String()).Scan(&approval)
	if err != nil {
		t.Fatal(err)
	}
	return run, approval
}

func runRow(t *testing.T, e convEnv, run string) (status string, deadline time.Time, waiting bool) {
	t.Helper()
	err := admin(t, e.authEnv).QueryRow(context.Background(),
		`SELECT status, deadline, waiting_since IS NOT NULL FROM task_executions WHERE id = $1`, run).
		Scan(&status, &deadline, &waiting)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func TestApproveRequeuesRunPublishesAndExtendsDeadline(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)
	run, id := pending(t, e, conv, 10*time.Minute, time.Hour)
	_, before, _ := runRow(t, e, run)
	sentBefore := len(e.pub.sent())

	list := e.do(t, "GET", "/api/v1/approvals", e.ana.token, nil, nil)
	expect(t, list, http.StatusOK)
	items := list.body["items"].([]any)
	if list.body["pending_count"] != float64(1) || len(items) != 1 {
		t.Fatalf("lista: %v", list.body)
	}
	item := items[0].(map[string]any)
	if item["agent_name"] == "" || item["tool_name"] != "fs_write" || item["arguments"].(map[string]any)["content"] != "oi" {
		t.Fatalf("pedido: %v", item)
	}

	ok := e.do(t, "POST", "/api/v1/approvals/"+id+"/approve", e.ana.token, nil, nil)
	expect(t, ok, http.StatusOK)
	if ok.body["status"] != "approved" || ok.body["decided_at"] == nil {
		t.Fatalf("aprovação: %v", ok.body)
	}
	status, after, waiting := runRow(t, e, run)
	if status != "queued" || waiting {
		t.Fatalf("run: %s waiting=%v", status, waiting)
	}
	// O tempo parado (10 min) não conta no prazo.
	if d := after.Sub(before); d < 9*time.Minute || d > 11*time.Minute {
		t.Fatalf("prazo empurrado em %v", d)
	}
	sent := e.pub.sent()
	if len(sent) != sentBefore+1 || sent[len(sent)-1].RunID.String() != run {
		t.Fatalf("comandos: %d → %d", sentBefore, len(sent))
	}
	evs := streamEvents(t, e, conv)
	last := evs[len(evs)-1]
	if last.Type != "approval.decided" || last.Data["decision"] != "approved" || last.Data["approval_id"] != id {
		t.Fatalf("eventos: %+v", evs)
	}

	// Decidir de novo: 409.
	expect(t, e.do(t, "POST", "/api/v1/approvals/"+id+"/approve", e.ana.token, nil, nil), http.StatusConflict, "approval_not_pending")
	expect(t, e.do(t, "POST", "/api/v1/approvals/"+id+"/reject", e.ana.token, nil, map[string]any{}), http.StatusConflict, "approval_not_pending")
	if n := e.do(t, "GET", "/api/v1/approvals", e.ana.token, nil, nil).body["pending_count"]; n != float64(0) {
		t.Fatalf("pendentes: %v", n)
	}
	assertAudit(t, e.authEnv, "approval.approved")
}

func TestRejectKeepsReasonAndValidatesIt(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)
	run, id := pending(t, e, conv, time.Minute, time.Hour)

	expect(t, e.do(t, "POST", "/api/v1/approvals/"+id+"/reject", e.ana.token, nil,
		map[string]any{"reason": strings.Repeat("x", 1001)}), http.StatusBadRequest)
	r := e.do(t, "POST", "/api/v1/approvals/"+id+"/reject", e.ana.token, nil, map[string]any{"reason": "  não mexa  "})
	expect(t, r, http.StatusOK)
	if r.body["status"] != "rejected" || r.body["reason"] != "não mexa" {
		t.Fatalf("recusa: %v", r.body)
	}
	if status, _, _ := runRow(t, e, run); status != "queued" {
		t.Fatalf("run: %s", status)
	}
	got := e.do(t, "GET", "/api/v1/approvals?status=rejected", e.ana.token, nil, nil)
	if items := got.body["items"].([]any); len(items) != 1 {
		t.Fatalf("filtro: %v", got.body)
	}
	assertAudit(t, e.authEnv, "approval.rejected")
}

func TestExpiredApprovalIsRefusedAndExpirerRequeuesRun(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)
	run, id := pending(t, e, conv, time.Minute, -time.Second)

	expect(t, e.do(t, "POST", "/api/v1/approvals/"+id+"/approve", e.ana.token, nil, nil), http.StatusConflict, "approval_expired")
	if err := e.approvals.ExpireDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := e.do(t, "GET", "/api/v1/approvals/"+id, e.ana.token, nil, nil)
	if got.body["status"] != "expired" {
		t.Fatalf("pedido: %v", got.body)
	}
	// O Run volta à fila; o engine o encerra com approval_expired.
	if status, _, _ := runRow(t, e, run); status != "queued" {
		t.Fatalf("run: %s", status)
	}
	evs := streamEvents(t, e, conv)
	if last := evs[len(evs)-1]; last.Type != "approval.decided" || last.Data["decision"] != "expired" {
		t.Fatalf("eventos: %+v", evs)
	}
}

func TestStopWhileWaitingCancelsRunAndApproval(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)
	run, id := pending(t, e, conv, time.Minute, time.Hour)

	stop := e.do(t, "POST", "/api/v1/conversations/"+conv+"/stop", e.ana.token, nil, nil)
	expect(t, stop, http.StatusAccepted)
	if stop.body["status"] != "cancelled" {
		t.Fatalf("stop: %v", stop.body)
	}
	if status, _, _ := runRow(t, e, run); status != "cancelled" {
		t.Fatalf("run: %s", status)
	}
	if got := e.do(t, "GET", "/api/v1/approvals/"+id, e.ana.token, nil, nil); got.body["status"] != "cancelled" {
		t.Fatalf("pedido: %v", got.body)
	}
	expect(t, e.do(t, "POST", "/api/v1/approvals/"+id+"/approve", e.ana.token, nil, nil), http.StatusConflict, "approval_not_pending")
}

func TestApprovalsAreIsolated(t *testing.T) {
	e := newConvEnv(t)
	conv := e.newConversation(t, e.ana)
	run, id := pending(t, e, conv, time.Minute, time.Hour)

	caio := colleague(t, e.authEnv, e.ana)
	bia := newUser(t, e.authEnv, "bia@exemplo.com")
	for _, u := range []user{caio, bia} {
		list := e.do(t, "GET", "/api/v1/approvals", u.token, nil, nil)
		if items := list.body["items"].([]any); len(items) != 0 || list.body["pending_count"] != float64(0) {
			t.Fatalf("lista de outro usuário: %v", list.body)
		}
		expect(t, e.do(t, "GET", "/api/v1/approvals/"+id, u.token, nil, nil), http.StatusNotFound, "approval_not_found")
		expect(t, e.do(t, "POST", "/api/v1/approvals/"+id+"/approve", u.token, nil, nil), http.StatusNotFound)
		expect(t, e.do(t, "POST", "/api/v1/approvals/"+id+"/reject", u.token, nil, map[string]any{}), http.StatusNotFound)
	}
	if status, _, _ := runRow(t, e, run); status != "waiting_for_approval" {
		t.Fatalf("run mexido por outro usuário: %s", status)
	}
}
