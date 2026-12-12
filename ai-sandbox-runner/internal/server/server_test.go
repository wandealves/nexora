package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wandealves/nexora/ai-sandbox-runner/internal/docker"
	"github.com/wandealves/nexora/ai-sandbox-runner/internal/workspace"
)

const (
	token = "token-de-teste-com-mais-de-32-caracteres"
	org   = "01a26841-149b-71e0-b213-320ddc7250aa"
	agent = "01a26841-14d7-7d71-a492-0f167a9ae637"
	other = "01a26841-14d7-7d71-a492-0f167a9ae638"
)

type fakeExec struct{ last docker.ExecRequest }

func (f *fakeExec) Exec(_ context.Context, req docker.ExecRequest) (docker.ExecResult, error) {
	f.last = req
	return docker.ExecResult{ExitCode: 0, Stdout: "ok\n", Runtime: "fake"}, nil
}
func (f *fakeExec) RuntimeName() string { return "fake" }

func newServer(t *testing.T) (*httptest.Server, *fakeExec) {
	t.Helper()
	fe := &fakeExec{}
	s := New(token, workspace.NewStore(t.TempDir()), fe, 2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, fe
}

func call(t *testing.T, ts *httptest.Server, method, path string, body []byte, auth bool) (int, map[string]any, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
	if auth {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m, raw
}

func TestRequiresToken(t *testing.T) {
	ts, _ := newServer(t)
	if code, _, _ := call(t, ts, "GET", "/v1/info", nil, false); code != http.StatusUnauthorized {
		t.Fatalf("sem token: %d", code)
	}
	if code, _, _ := call(t, ts, "GET", "/health", nil, false); code != http.StatusOK {
		t.Fatalf("health: %d", code)
	}
}

func TestFilesRoundTripAndIsolationBetweenAgents(t *testing.T) {
	ts, _ := newServer(t)
	base := "/v1/workspaces/" + org + "/" + agent
	code, m, _ := call(t, ts, "PUT", base+"/files/content?path=docs/a.md&history=1", []byte("olá"), true)
	if code != 200 || m["existed"] != false {
		t.Fatalf("write = %d %v", code, m)
	}
	code, _, raw := call(t, ts, "GET", base+"/files/content?path=/workspace/docs/a.md", nil, true)
	if code != 200 || string(raw) != "olá" {
		t.Fatalf("read = %d %q", code, raw)
	}
	body, _ := json.Marshal(map[string]string{"path": "docs/a.md", "old": "olá", "new": "oi"})
	if code, m, _ := call(t, ts, "POST", base+"/files/edit", body, true); code != 200 {
		t.Fatalf("edit = %d %v", code, m)
	}
	// Outro agente da mesma organização não vê o arquivo.
	code, m, _ = call(t, ts, "GET", "/v1/workspaces/"+org+"/"+other+"/files/content?path=docs/a.md", nil, true)
	if code != http.StatusNotFound || m["code"] != "not_found" {
		t.Fatalf("outro agente leu: %d %v", code, m)
	}
	code, m, _ = call(t, ts, "GET", base+"/files?recursive=1", nil, true)
	if code != 200 || len(m["entries"].([]any)) != 2 {
		t.Fatalf("list = %d %v", code, m)
	}
	code, m, _ = call(t, ts, "DELETE", base+"/files?path=docs/a.md", nil, true)
	if code != 200 || !strings.HasPrefix(m["trash_path"].(string), ".nexora/trash/") {
		t.Fatalf("delete = %d %v", code, m)
	}
}

func TestRejectsBadIDsPathsAndInternalWrites(t *testing.T) {
	ts, _ := newServer(t)
	if code, m, _ := call(t, ts, "GET", "/v1/workspaces/..%2F..%2Fetc/"+agent+"/files", nil, true); code != http.StatusBadRequest {
		t.Fatalf("org inválida: %d %v", code, m)
	}
	base := "/v1/workspaces/" + org + "/" + agent
	if code, m, _ := call(t, ts, "GET", base+"/files/content?path=../../etc/passwd", nil, true); code == 200 {
		t.Fatalf("leu fora do workspace: %v", m)
	}
	if code, m, _ := call(t, ts, "PUT", base+"/files/content?path=.nexora/history/x", []byte("x"), true); code != http.StatusForbidden || m["code"] != "internal_reserved" {
		t.Fatalf("escreveu na pasta interna: %d %v", code, m)
	}
}

func TestExecPassesLimitsAndValidatesCommand(t *testing.T) {
	ts, fe := newServer(t)
	base := "/v1/workspaces/" + org + "/" + agent
	body, _ := json.Marshal(map[string]any{"command": "ls -la", "run_id": "r1", "timeout_seconds": 30, "memory_mb": 256})
	code, m, _ := call(t, ts, "POST", base+"/exec", body, true)
	if code != 200 || m["stdout"] != "ok\n" {
		t.Fatalf("exec = %d %v", code, m)
	}
	if fe.last.Org != org || fe.last.Agent != agent || fe.last.Network || fe.last.MemoryMB != 256 {
		t.Fatalf("pedido repassado errado: %+v", fe.last)
	}
	empty, _ := json.Marshal(map[string]any{"command": "  "})
	if code, _, _ := call(t, ts, "POST", base+"/exec", empty, true); code != http.StatusBadRequest {
		t.Fatalf("comando vazio aceito: %d", code)
	}
}

func TestSandboxSpecIsHardened(t *testing.T) {
	sb := docker.NewSandbox(nil, docker.Config{Image: "img", Mount: docker.WorkspaceMount{Volume: "vol"}}, slog.Default())
	spec := sb.Spec(docker.ExecRequest{Org: org, Agent: agent, Command: "id", MemoryMB: 99999, CPUs: 64})
	h := spec.HostConfig
	switch {
	case spec.User != docker.SandboxUser:
		t.Fatalf("usuário: %q", spec.User)
	case !spec.NetworkDisabled || h.NetworkMode != "none":
		t.Fatal("rede ligada por padrão")
	case !h.ReadonlyRootfs || len(h.CapDrop) != 1 || h.CapDrop[0] != "ALL":
		t.Fatal("rootfs gravável ou capabilities mantidas")
	case h.SecurityOpt[0] != "no-new-privileges:true":
		t.Fatal("sem no-new-privileges")
	case h.Memory != int64(docker.MaxMemoryMB)<<20 || h.MemorySwap != h.Memory:
		t.Fatalf("memória acima do teto: %d", h.Memory)
	case h.NanoCPUs != int64(docker.MaxCPUs*1e9):
		t.Fatalf("CPU acima do teto: %d", h.NanoCPUs)
	case h.PidsLimit != docker.PidsLimit:
		t.Fatal("sem limite de processos")
	case len(h.Mounts) != 1 || h.Mounts[0].VolumeOptions.Subpath != org+"/"+agent || h.Mounts[0].Target != "/workspace":
		t.Fatalf("mount errado: %+v", h.Mounts)
	}
	withNet := sb.Spec(docker.ExecRequest{Org: org, Agent: agent, Command: "id", Network: true})
	if withNet.NetworkDisabled || withNet.HostConfig.NetworkMode != "bridge" {
		t.Fatal("rede pedida não foi ligada")
	}
}

func TestDemuxSeparatesStreamsAndTruncates(t *testing.T) {
	var buf bytes.Buffer
	frame := func(kind byte, s string) {
		h := []byte{kind, 0, 0, 0, 0, 0, 0, byte(len(s))}
		buf.Write(h)
		buf.WriteString(s)
	}
	frame(1, "saida ")
	frame(2, "erro")
	frame(1, "longa-demais")
	out, errb, truncated, err := docker.Demux(&buf, 10)
	if err != nil || string(out) != "saida long" || string(errb) != "erro" || !truncated {
		t.Fatalf("demux = %q %q %v %v", out, errb, truncated, err)
	}
}
