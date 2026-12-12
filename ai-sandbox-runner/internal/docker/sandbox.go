package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"
)

// Rótulo de todo contêiner de sandbox (limpeza de órfãos).
const (
	LabelSandbox = "nexora.sandbox"
	LabelOrg     = "nexora.organization"
	LabelAgent   = "nexora.agent"
	LabelRun     = "nexora.run"
	SandboxUser  = "1000:1000"
)

// Limites máximos aceitos de quem chama; o padrão vale quando vem zero.
const (
	MaxTimeout     = 600 * time.Second
	DefaultTimeout = 60 * time.Second
	MaxMemoryMB    = 4096
	DefaultMemMB   = 512
	MaxCPUs        = 4.0
	DefaultCPUs    = 1.0
	PidsLimit      = 256
	OutputLimit    = 64 << 10 // por fluxo (stdout, stderr)
)

var ErrImageMissing = errors.New("imagem do sandbox não encontrada")

// WorkspaceMount diz como montar a pasta do agente em /workspace.
type WorkspaceMount struct {
	// Volume nomeado com a raiz dos workspaces (modo padrão)...
	Volume string
	// ...ou caminho no host da raiz (modo bind, para ver os arquivos no PC).
	HostPath string
}

// Config do sandbox.
type Config struct {
	Image   string
	Runtime string // vazio = padrão do daemon (runc)
	Mount   WorkspaceMount
}

// ExecRequest é um comando a rodar na pasta do agente.
type ExecRequest struct {
	Org, Agent, Run string
	Command         string
	Timeout         time.Duration
	Network         bool
	CPUs            float64
	MemoryMB        int
}

// ExecResult é o resultado de um comando.
type ExecResult struct {
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	Truncated  bool   `json:"truncated"`
	TimedOut   bool   `json:"timed_out"`
	DurationMS int64  `json:"duration_ms"`
	Runtime    string `json:"runtime"`
}

// Sandbox roda comandos em contêineres descartáveis.
type Sandbox struct {
	docker *Client
	cfg    Config
	log    *slog.Logger
}

func NewSandbox(c *Client, cfg Config, log *slog.Logger) *Sandbox {
	return &Sandbox{docker: c, cfg: cfg, log: log}
}

// RuntimeName é o runtime em uso, para mostrar na tela.
func (s *Sandbox) RuntimeName() string {
	if s.cfg.Runtime == "" {
		return "runc"
	}
	return s.cfg.Runtime
}

// PickRuntime escolhe runsc (gVisor) se o daemon tiver, senão o padrão.
func PickRuntime(ctx context.Context, c *Client, preferred string) string {
	names, err := c.Runtimes(ctx)
	if err != nil {
		return ""
	}
	if preferred != "" && slices.Contains(names, preferred) {
		return preferred
	}
	if slices.Contains(names, "runsc") {
		return "runsc"
	}
	return ""
}

// Spec monta a configuração do contêiner. Exportada para os testes
// conferirem o endurecimento sem precisar de Docker.
func (s *Sandbox) Spec(req ExecRequest) ContainerConfig {
	cpus := req.CPUs
	if cpus <= 0 {
		cpus = DefaultCPUs
	}
	cpus = min(cpus, MaxCPUs)
	mem := req.MemoryMB
	if mem <= 0 {
		mem = DefaultMemMB
	}
	mem = min(mem, MaxMemoryMB)
	memBytes := int64(mem) << 20

	mount := Mount{Type: "volume", Source: s.cfg.Mount.Volume, Target: "/workspace",
		VolumeOptions: &VolumeOptions{NoCopy: true, Subpath: req.Org + "/" + req.Agent}}
	if s.cfg.Mount.HostPath != "" {
		mount = Mount{Type: "bind", Source: s.cfg.Mount.HostPath + "/" + req.Org + "/" + req.Agent, Target: "/workspace"}
	}
	network := "none"
	if req.Network {
		network = "bridge"
	}
	return ContainerConfig{
		Image:      s.cfg.Image,
		Entrypoint: []string{"/bin/bash", "-lc"},
		Cmd:        []string{req.Command},
		WorkingDir: "/workspace",
		User:       SandboxUser,
		Env:        []string{"HOME=/tmp", "LANG=C.UTF-8", "PYTHONDONTWRITEBYTECODE=1"},
		Labels: map[string]string{
			LabelSandbox: "1", LabelOrg: req.Org, LabelAgent: req.Agent, LabelRun: req.Run,
		},
		NetworkDisabled: !req.Network,
		StopTimeout:     1,
		HostConfig: HostConfig{
			NetworkMode:    network,
			ReadonlyRootfs: true,
			CapDrop:        []string{"ALL"},
			SecurityOpt:    []string{"no-new-privileges:true"},
			PidsLimit:      PidsLimit,
			Memory:         memBytes,
			MemorySwap:     memBytes, // sem swap
			NanoCPUs:       int64(cpus * 1e9),
			Tmpfs:          map[string]string{"/tmp": "rw,nosuid,nodev,size=128m"},
			Mounts:         []Mount{mount},
			Runtime:        s.cfg.Runtime,
			Init:           true,
			Ulimits:        []Ulimit{{Name: "nofile", Soft: 1024, Hard: 1024}, {Name: "fsize", Soft: 256 << 20, Hard: 256 << 20}},
			LogConfig:      map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "1m"}},
		},
	}
}

// Exec cria o contêiner, espera o fim (ou o tempo limite), lê a saída e
// remove o contêiner.
func (s *Sandbox) Exec(ctx context.Context, req ExecRequest) (ExecResult, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	timeout = min(timeout, MaxTimeout)
	ok, err := s.docker.ImageExists(ctx, s.cfg.Image)
	if err != nil {
		return ExecResult{}, fmt.Errorf("consultar imagem: %w", err)
	}
	if !ok {
		return ExecResult{}, ErrImageMissing
	}
	name := "nexora-sbx-" + randomHex(6)
	id, err := s.docker.Create(ctx, name, s.Spec(req))
	if err != nil {
		return ExecResult{}, fmt.Errorf("criar contêiner: %s", Message(err))
	}
	// Remove sempre, mesmo se quem chamou desistir (contexto próprio).
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := s.docker.Remove(rctx, id); err != nil {
			s.log.Warn("falha ao remover contêiner do sandbox", "id", id, "error", err)
		}
	}()
	started := time.Now()
	if err := s.docker.Start(ctx, id); err != nil {
		return ExecResult{}, fmt.Errorf("iniciar contêiner: %s", Message(err))
	}
	wctx, cancel := context.WithTimeout(ctx, timeout)
	code, werr := s.docker.Wait(wctx, id)
	cancel()
	res := ExecResult{ExitCode: code, Runtime: s.RuntimeName()}
	if werr != nil {
		if ctx.Err() != nil {
			return ExecResult{}, ctx.Err()
		}
		// Passou do tempo: mata e lê o que saiu até ali.
		res.TimedOut = true
		res.ExitCode = -1
		kctx, kcancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = s.docker.Kill(kctx, id)
		_, _ = s.docker.Wait(kctx, id)
		kcancel()
	}
	res.DurationMS = time.Since(started).Milliseconds()
	lctx, lcancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer lcancel()
	stdout, stderr, truncated, err := s.docker.Logs(lctx, id, OutputLimit)
	if err != nil {
		return res, fmt.Errorf("ler saída: %w", err)
	}
	res.Stdout, res.Stderr, res.Truncated = string(stdout), string(stderr), truncated
	return res, nil
}

// Sweep remove contêineres de sandbox mais antigos que maxAge (órfãos de um
// runner que caiu no meio de um comando).
func (s *Sandbox) Sweep(ctx context.Context, maxAge time.Duration) (int, error) {
	list, err := s.docker.ListByLabel(ctx, LabelSandbox+"=1")
	if err != nil {
		return 0, err
	}
	removed := 0
	cutoff := time.Now().Add(-maxAge).Unix()
	for _, c := range list {
		if c.Created > cutoff {
			continue
		}
		if err := s.docker.Remove(ctx, c.ID); err != nil {
			s.log.Warn("falha ao remover órfão", "id", c.ID, "error", err)
			continue
		}
		removed++
	}
	return removed, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
