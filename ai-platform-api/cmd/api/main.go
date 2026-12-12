// Command api é o backend Go da Nexora (control plane).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/wandealves/nexora/ai-platform-api/internal/api"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/agentfiles"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/agents"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/approvals"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/billing"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/conversations"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/identity"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/memories"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/organizations"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/providers"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/runs"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/tasks"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/broker"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/config"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/egress"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/embeddings"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/runner"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/secrets"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/telemetry"
)

func main() {
	// "api healthcheck" é usado pelo healthcheck do container (a imagem
	// distroless não tem curl nem shell).
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	if err := run(); err != nil {
		slog.Error("api encerrada com erro", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func healthcheck() int {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "localhost" + addr
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + "/health")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := telemetry.NewLogger(cfg.Env)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	priv, err := identity.ParsePrivateKeyPEM(cfg.JWTPrivateKeyPEM)
	if err != nil {
		return err
	}
	tokens, err := identity.NewTokens(cfg.JWTKeyID, priv, cfg.AccessTokenTTL)
	if err != nil {
		return err
	}
	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr})
	defer rdb.Close()

	idSvc := identity.NewService(pool, tokens, identity.NewRedisLimiter(rdb, "ratelimit:"),
		identity.Config{RefreshTTL: cfg.RefreshTokenTTL}, log)

	keyring, err := secrets.NewKeyring(cfg.CredentialsKeyID, cfg.CredentialsKeys)
	if err != nil {
		return err
	}
	policy, err := egress.NewPolicy(cfg.ProviderAllowedHosts)
	if err != nil {
		return err
	}
	provSvc := providers.NewService(pool, keyring, policy, log)

	ctxKey, err := identity.ParsePrivateKeyPEM(cfg.EngineContextKeyPEM)
	if err != nil {
		return err
	}
	signer, err := runs.NewContextSigner(ctxKey)
	if err != nil {
		return err
	}
	pub := broker.NewPublisher(cfg.RabbitMQURL)
	defer pub.Close()
	runSvc := runs.NewService(pool, rdb, pub, signer, log)
	convSvc := conversations.NewService(pool, rdb, runSvc, log)
	go runSvc.RunDispatcher(ctx, cfg.DispatchInterval)
	approvalSvc := approvals.NewService(pool, runSvc, log)
	go approvalSvc.RunExpirer(ctx, cfg.DispatchInterval)

	handler, err := api.NewServer(api.Deps{
		Log:           log,
		DB:            pool,
		RedisAddr:     cfg.RedisAddr,
		RabbitMQAddr:  cfg.RabbitMQAddr,
		Tokens:        tokens,
		Identity:      identity.NewHandlers(idSvc, cfg.CookieSecure, cfg.AllowedOrigins),
		Providers:     providers.NewHandlers(provSvc),
		Agents:        agents.NewHandlers(agents.NewService(pool, log)),
		Conversations: conversations.NewHandlers(convSvc, runSvc),
		Organizations: organizations.NewHandlers(pool),
		Tasks:         tasks.NewHandlers(tasks.NewService(pool, rdb, runSvc, log)),
		Memories: memories.NewHandlers(memories.NewService(pool,
			embeddings.New(cfg.EmbeddingsURL, cfg.EmbeddingsModel, nil), log)),
		Billing: billing.NewHandlers(billing.NewService(pool)),
		AgentFiles: agentfiles.NewHandlers(pool,
			runner.New(cfg.RunnerURL, cfg.RunnerToken, nil), log),
		Approvals:      approvals.NewHandlers(approvalSvc),
		TrustedProxies: cfg.TrustedProxies,
	}).Handler()
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// Sem WriteTimeout global: o endpoint SSE mantém a conexão aberta.
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("api ouvindo", slog.String("addr", cfg.HTTPAddr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	log.Info("encerrando")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
