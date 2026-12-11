package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
)

// TokenVerifier valida um access token e devolve a identidade dele.
type TokenVerifier interface {
	Verify(raw string) (tenancy.Principal, error)
}

// errUnauthenticated vira 401 problem+json com WWW-Authenticate.
var errUnauthenticated = errors.New("unauthenticated")

// publicOperations lê do spec embutido as operações com `security: []`.
// Assim a lista de rotas públicas nunca diverge do contrato.
func publicOperations() (map[string]bool, error) {
	spec, err := gen.GetSwagger()
	if err != nil {
		return nil, fmt.Errorf("api: ler spec embutido: %w", err)
	}
	public := map[string]bool{}
	for _, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			if op.Security != nil && len(*op.Security) == 0 {
				public[goName(op.OperationID)] = true
			}
		}
	}
	return public, nil
}

// goName converte o operationId do spec ("getMe") no nome usado pelo código
// gerado ("GetMe").
func goName(operationID string) string {
	r := []rune(operationID)
	if len(r) > 0 {
		r[0] = unicode.ToUpper(r[0])
	}
	return string(r)
}

// authMiddleware exige Bearer válido nas operações não públicas e coloca a
// identidade (organização, usuário, papel) no context.
func authMiddleware(verifier TokenVerifier, public map[string]bool) gen.StrictMiddlewareFunc {
	return func(next gen.StrictHandlerFunc, operationID string) gen.StrictHandlerFunc {
		if public[operationID] {
			return next
		}
		return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
			raw, ok := bearer(r.Header.Get("Authorization"))
			if !ok {
				return nil, errUnauthenticated
			}
			p, err := verifier.Verify(raw)
			if err != nil {
				return nil, errUnauthenticated
			}
			return next(tenancy.WithPrincipal(ctx, p), w, r, req)
		}
	}
}

func bearer(h string) (string, bool) {
	const prefix = "Bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", false
	}
	return strings.TrimSpace(h[len(prefix):]), true
}

func writeUnauthenticated(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="nexora"`)
	httpx.WriteProblem(w, httpx.NewProblem(http.StatusUnauthorized, "unauthenticated", "Token de acesso ausente, inválido ou expirado."))
}
