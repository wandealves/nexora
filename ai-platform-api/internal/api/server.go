// Package api liga o código gerado do OpenAPI aos handlers da aplicação.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
)

// ErrNotImplemented faz o handler responder 501.
var ErrNotImplemented = errors.New("not implemented")

type Deps struct {
	Log          *slog.Logger
	DB           *pgxpool.Pool
	RedisAddr    string
	RabbitMQAddr string
}

type Server struct {
	deps Deps
}

var _ gen.StrictServerInterface = (*Server)(nil)

func NewServer(d Deps) *Server { return &Server{deps: d} }

// Handler monta o http.Handler com rotas geradas e middlewares globais.
func (s *Server) Handler() http.Handler {
	strict := gen.NewStrictHandlerWithOptions(s, nil, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.WriteProblem(w, httpx.NewProblem(http.StatusBadRequest, "invalid_request", err.Error()))
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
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
	return httpx.Recover(s.deps.Log)(httpx.Logging(s.deps.Log)(h))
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
