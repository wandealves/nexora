// Comando runner: serviço interno que roda os comandos dos agentes em
// contêineres isolados e guarda os arquivos de cada agente.
//
// É o único serviço com acesso ao socket do Docker. O engine e a API falam
// com ele por HTTP numa rede interna, com o token RUNNER_TOKEN.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/wandealves/nexora/ai-sandbox-runner/internal/docker"
	"github.com/wandealves/nexora/ai-sandbox-runner/internal/server"
	"github.com/wandealves/nexora/ai-sandbox-runner/internal/workspace"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", "ai-sandbox-runner")
	if err := run(log); err != nil {
		log.Error("runner parou", "error", err)
		os.Exit(1)
	}
}

type config struct {
	addr, token, root, volume, hostPath, image, runtime, socket string
	maxConcurrent                                               int
}

func load() (config, error) {
	c := config{
		addr:     env("HTTP_ADDR", ":8100"),
		token:    os.Getenv("RUNNER_TOKEN"),
		root:     env("WORKSPACES_ROOT", "/workspaces"),
		volume:   env("WORKSPACES_VOLUME", "nexora_workspaces"),
		hostPath: os.Getenv("WORKSPACES_HOST_PATH"),
		image:    env("SANDBOX_IMAGE", "nexora-sandbox:local"),
		runtime:  os.Getenv("SANDBOX_RUNTIME"),
		socket:   env("DOCKER_SOCKET", "/var/run/docker.sock"),
	}
	n, err := strconv.Atoi(env("MAX_CONCURRENT_EXEC", "4"))
	if err != nil || n < 1 {
		return c, errors.New("MAX_CONCURRENT_EXEC inválido")
	}
	c.maxConcurrent = n
	if len(c.token) < 32 {
		return c, errors.New("RUNNER_TOKEN precisa de ao menos 32 caracteres (rode make env)")
	}
	return c, nil
}

func run(log *slog.Logger) error {
	cfg, err := load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	dc := docker.New(cfg.socket)
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	if err := dc.Ping(pctx); err != nil {
		cancel()
		return fmt.Errorf("sem acesso ao Docker em %s: %w", cfg.socket, err)
	}
	runtime := docker.PickRuntime(pctx, dc, cfg.runtime)
	if ok, _ := dc.ImageExists(pctx, cfg.image); !ok {
		log.Warn("imagem do sandbox ausente: rode make sandbox-image", "image", cfg.image)
	}
	cancel()
	sb := docker.NewSandbox(dc, docker.Config{
		Image: cfg.image, Runtime: runtime,
		Mount: docker.WorkspaceMount{Volume: cfg.volume, HostPath: cfg.hostPath},
	}, log)
	log.Info("sandbox pronto", "runtime", sb.RuntimeName(), "image", cfg.image)

	go sweep(ctx, sb, log)

	srv := &http.Server{
		Addr:              cfg.addr,
		Handler:           server.New(cfg.token, workspace.NewStore(cfg.root), sb, cfg.maxConcurrent, log).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		// Sem WriteTimeout: um comando pode levar até docker.MaxTimeout.
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, scancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer scancel()
	return srv.Shutdown(sctx)
}

// sweep remove contêineres de sandbox esquecidos (runner caiu no meio).
func sweep(ctx context.Context, sb *docker.Sandbox, log *slog.Logger) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		n, err := sb.Sweep(ctx, docker.MaxTimeout+2*time.Minute)
		if err != nil && ctx.Err() == nil {
			log.Warn("limpeza de órfãos falhou", "error", err)
		} else if n > 0 {
			log.Info("contêineres órfãos removidos", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func healthcheck() int {
	addr := env("HTTP_ADDR", ":8100")
	if addr[0] == ':' {
		addr = "127.0.0.1" + addr
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/health")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
