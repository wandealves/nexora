package docker

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Testes com o Docker de verdade. Rodam só com TEST_SANDBOX_IMAGE definido
// (ex.: nexora-sandbox:local, construída por make sandbox-image) e usam um
// volume temporário próprio.
func sandboxForTest(t *testing.T) (*Sandbox, string) {
	t.Helper()
	image := os.Getenv("TEST_SANDBOX_IMAGE")
	if image == "" {
		t.Skip("defina TEST_SANDBOX_IMAGE para rodar os testes com Docker")
	}
	socket := os.Getenv("DOCKER_SOCKET")
	if socket == "" {
		socket = "/var/run/docker.sock"
	}
	volume := "nexora-test-ws-" + randomHex(4)
	// Cria o volume com a pasta do agente, dono 1000 (como o runner faz).
	prep := exec.Command("docker", "run", "--rm", "--user", "0", "-v", volume+":/w", "--entrypoint", "bash", image,
		"-c", "mkdir -p /w/o/a && echo 'conteudo' > /w/o/a/arquivo.txt && chown -R 1000:1000 /w")
	if out, err := prep.CombinedOutput(); err != nil {
		t.Fatalf("preparar volume: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "volume", "rm", "-f", volume).Run() })
	sb := NewSandbox(New(socket), Config{Image: image, Mount: WorkspaceMount{Volume: volume}},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	return sb, volume
}

func execIn(t *testing.T, sb *Sandbox, cmd string, net bool, timeout time.Duration) ExecResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := sb.Exec(ctx, ExecRequest{Org: "o", Agent: "a", Run: "r", Command: cmd, Network: net, Timeout: timeout})
	if err != nil {
		t.Fatalf("exec %q: %v", cmd, err)
	}
	return res
}

func TestSandboxIsolation(t *testing.T) {
	sb, _ := sandboxForTest(t)

	res := execIn(t, sb, "cat arquivo.txt && echo novo > criado.txt && cat criado.txt && id -u && pwd", false, 0)
	if res.ExitCode != 0 || res.Stdout != "conteudo\nnovo\n1000\n/workspace\n" {
		t.Fatalf("workspace/usuário: %+v", res)
	}
	res = execIn(t, sb, "touch /etc/x 2>&1; echo $?", false, 0)
	if !strings.HasSuffix(strings.TrimSpace(res.Stdout), "1") {
		t.Fatalf("rootfs gravável: %+v", res)
	}
	res = execIn(t, sb, "curl -sS -m 5 https://example.com >/dev/null 2>&1; echo $?", false, 0)
	if strings.TrimSpace(res.Stdout) == "0" {
		t.Fatalf("rede funcionando sem pedir: %+v", res)
	}
	res = execIn(t, sb, "ls /workspaces 2>&1; ls / | tr '\\n' ' '", false, 0)
	if strings.Contains(res.Stdout, "o/a") || !strings.Contains(res.Stdout, "No such file") {
		t.Fatalf("vê a raiz dos workspaces: %+v", res)
	}
	res = execIn(t, sb, "grep CapEff /proc/self/status", false, 0)
	if !strings.Contains(res.Stdout, "0000000000000000") {
		t.Fatalf("capabilities efetivas: %+v", res)
	}
}

func TestSandboxTimeoutKillsAndCleansUp(t *testing.T) {
	sb, _ := sandboxForTest(t)
	start := time.Now()
	res := execIn(t, sb, "echo antes; sleep 30; echo depois", false, 2*time.Second)
	if !res.TimedOut || res.ExitCode != -1 || res.Stdout != "antes\n" {
		t.Fatalf("timeout: %+v", res)
	}
	if time.Since(start) > 20*time.Second {
		t.Fatalf("demorou demais para matar: %v", time.Since(start))
	}
	list, err := sb.docker.ListByLabel(context.Background(), LabelRun+"=r")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("contêiner ficou para trás: %+v", list)
	}
}
