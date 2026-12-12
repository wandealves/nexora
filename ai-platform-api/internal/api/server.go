// Package api liga o código gerado do OpenAPI aos handlers da aplicação.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/agentfiles"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/agents"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/approvals"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/billing"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/conversations"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/identity"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/memories"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/organizations"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/providers"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/tasks"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
)

// ErrNotImplemented faz o handler responder 501.
var ErrNotImplemented = errors.New("not implemented")

type Deps struct {
	Log            *slog.Logger
	DB             *pgxpool.Pool
	RedisAddr      string
	RabbitMQAddr   string
	Tokens         TokenVerifier
	Identity       *identity.Handlers
	Providers      *providers.Handlers
	Agents         *agents.Handlers
	Conversations  *conversations.Handlers
	Organizations  *organizations.Handlers
	Tasks          *tasks.Handlers
	Memories       *memories.Handlers
	Billing        *billing.Handlers
	AgentFiles     *agentfiles.Handlers
	Approvals      *approvals.Handlers
	TrustedProxies []netip.Prefix
}

// Server compõe os handlers dos módulos. Cada módulo implementa a sua parte
// da gen.StrictServerInterface; o que falta está em stubs.go (501).
type Server struct {
	*identityHandlers
	*providersHandlers
	*agentsHandlers
	*conversationsHandlers
	*organizationsHandlers
	*tasksHandlers
	*memoriesHandlers
	*billingHandlers
	*agentFilesHandlers
	*approvalsHandlers
	deps Deps
}

// Apelidos dão nomes distintos aos campos embutidos (todos se chamam Handlers).
type (
	identityHandlers      = identity.Handlers
	providersHandlers     = providers.Handlers
	agentsHandlers        = agents.Handlers
	conversationsHandlers = conversations.Handlers
	organizationsHandlers = organizations.Handlers
	tasksHandlers         = tasks.Handlers
	memoriesHandlers      = memories.Handlers
	billingHandlers       = billing.Handlers
	agentFilesHandlers    = agentfiles.Handlers
	approvalsHandlers     = approvals.Handlers
)

var _ gen.StrictServerInterface = (*Server)(nil)

func NewServer(d Deps) *Server {
	return &Server{
		identityHandlers: d.Identity, providersHandlers: d.Providers,
		agentsHandlers: d.Agents, conversationsHandlers: d.Conversations,
		organizationsHandlers: d.Organizations, tasksHandlers: d.Tasks,
		memoriesHandlers: d.Memories, billingHandlers: d.Billing,
		agentFilesHandlers: d.AgentFiles, approvalsHandlers: d.Approvals, deps: d,
	}
}

// Handler monta o http.Handler com rotas geradas e middlewares globais.
func (s *Server) Handler() (http.Handler, error) {
	public, err := publicOperations()
	if err != nil {
		return nil, err
	}
	middlewares := []gen.StrictMiddlewareFunc{authMiddleware(s.deps.Tokens, public)}
	strict := gen.NewStrictHandlerWithOptions(s, middlewares, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.WriteProblem(w, httpx.NewProblem(http.StatusBadRequest, "invalid_request", err.Error()))
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, errUnauthenticated) {
				writeUnauthenticated(w)
				return
			}
			if errors.Is(err, ErrNotImplemented) {
				httpx.WriteProblem(w, httpx.NewProblem(http.StatusNotImplemented, "not_implemented", ""))
				return
			}
			s.deps.Log.ErrorContext(r.Context(), "handler_error", slog.String("error", err.Error()))
			httpx.WriteProblem(w, httpx.NewProblem(http.StatusInternalServerError, "internal_error", ""))
		},
	})
	h := gen.HandlerWithOptions(strict, gen.StdHTTPServerOptions{
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.WriteProblem(w, httpx.NewProblem(http.StatusBadRequest, "invalid_request", err.Error()))
		},
	})
	h = httpx.Meta(s.deps.TrustedProxies)(h)
	return httpx.Recover(s.deps.Log)(httpx.Logging(s.deps.Log)(h)), nil
}

func (s *Server) GetHealth(context.Context, gen.GetHealthRequestObject) (gen.GetHealthResponseObject, error) {
	return gen.GetHealth200JSONResponse{Status: gen.HealthStatusStatusOk}, nil
}

func (s *Server) GetReadiness(ctx context.Context, _ gen.GetReadinessRequestObject) (gen.GetReadinessResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	checks := map[string]gen.ReadinessStatusChecks{
		"postgres": result(s.deps.DB.Ping(ctx)),
		"redis":    result(dial(ctx, s.deps.RedisAddr)),
		"rabbitmq": result(dial(ctx, s.deps.RabbitMQAddr)),
	}
	for _, c := range checks {
		if c != gen.ReadinessStatusChecksOk {
			return gen.GetReadiness503JSONResponse{Status: gen.ReadinessStatusStatusDegraded, Checks: checks}, nil
		}
	}
	return gen.GetReadiness200JSONResponse{Status: gen.ReadinessStatusStatusOk, Checks: checks}, nil
}

// dial verifica só se a porta responde. Os clientes Redis/RabbitMQ entram
// junto com as funcionalidades que os usam.
func dial(ctx context.Context, addr string) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	return conn.Close()
}

func result(err error) gen.ReadinessStatusChecks {
	if err != nil {
		return gen.ReadinessStatusChecksError
	}
	return gen.ReadinessStatusChecksOk
}
