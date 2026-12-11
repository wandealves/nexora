package identity

import (
	"context"
	"errors"
	"math"
	"net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
)

// Handlers implementa as operações de autenticação da gen.StrictServerInterface.
type Handlers struct {
	svc            *Service
	cookieSecure   bool
	allowedOrigins map[string]bool
}

func NewHandlers(svc *Service, cookieSecure bool, allowedOrigins []string) *Handlers {
	origins := make(map[string]bool, len(allowedOrigins))
	for _, o := range allowedOrigins {
		origins[o] = true
	}
	return &Handlers{svc: svc, cookieSecure: cookieSecure, allowedOrigins: origins}
}

func (h *Handlers) Register(ctx context.Context, req gen.RegisterRequestObject) (gen.RegisterResponseObject, error) {
	in := RegisterInput{
		Name:             req.Body.Name,
		Email:            req.Body.Email,
		OrganizationName: req.Body.OrganizationName,
	}
	if req.Body.Password != nil {
		in.Password = *req.Body.Password
	}
	sess, err := h.svc.Register(ctx, in)
	var verr *ValidationError
	var rl *RateLimitedError
	switch {
	case err == nil:
		cookie := h.cookie(sess)
		return gen.Register201JSONResponse{Body: accessToken(sess), Headers: gen.Register201ResponseHeaders{SetCookie: &cookie}}, nil
	case errors.As(err, &verr):
		return gen.Register400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(verr))}, nil
	case errors.Is(err, ErrEmailTaken):
		return gen.Register409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(problem(http.StatusConflict, "email_taken", "Já existe uma conta com este e-mail."))}, nil
	case errors.As(err, &rl):
		return gen.Register429ApplicationProblemPlusJSONResponse{TooManyRequestsApplicationProblemPlusJSONResponse: tooMany(rl)}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) Login(ctx context.Context, req gen.LoginRequestObject) (gen.LoginResponseObject, error) {
	password := ""
	if req.Body.Password != nil {
		password = *req.Body.Password
	}
	sess, err := h.svc.Login(ctx, req.Body.Email, password)
	var rl *RateLimitedError
	switch {
	case err == nil:
		cookie := h.cookie(sess)
		return gen.Login200JSONResponse{Body: accessToken(sess), Headers: gen.Login200ResponseHeaders{SetCookie: &cookie}}, nil
	case errors.Is(err, ErrInvalidCredentials):
		return gen.Login401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(problem(http.StatusUnauthorized, "invalid_credentials", "E-mail ou senha inválidos."))}, nil
	case errors.As(err, &rl):
		return gen.Login429ApplicationProblemPlusJSONResponse{TooManyRequestsApplicationProblemPlusJSONResponse: tooMany(rl)}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) RefreshToken(ctx context.Context, req gen.RefreshTokenRequestObject) (gen.RefreshTokenResponseObject, error) {
	if !h.originAllowed(ctx) {
		return gen.RefreshToken403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, "origin_not_allowed", ""))}, nil
	}
	sess, err := h.svc.Refresh(ctx, cookieValue(req.Params.NexoraRefresh))
	switch {
	case err == nil:
		cookie := h.cookie(sess)
		return gen.RefreshToken200JSONResponse{Body: accessToken(sess), Headers: gen.RefreshToken200ResponseHeaders{SetCookie: &cookie}}, nil
	case errors.Is(err, ErrInvalidRefresh):
		return gen.RefreshToken401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(problem(http.StatusUnauthorized, "invalid_refresh_token", "Sessão expirada. Entre novamente."))}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) Logout(ctx context.Context, req gen.LogoutRequestObject) (gen.LogoutResponseObject, error) {
	if !h.originAllowed(ctx) {
		return gen.Logout403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, "origin_not_allowed", ""))}, nil
	}
	if err := h.svc.Logout(ctx, cookieValue(req.Params.NexoraRefresh)); err != nil {
		return nil, err
	}
	clear := RefreshCookie("", time.Time{}, h.cookieSecure)
	return gen.Logout204Response{Headers: gen.Logout204ResponseHeaders{SetCookie: &clear}}, nil
}

func (h *Handlers) GetMe(ctx context.Context, _ gen.GetMeRequestObject) (gen.GetMeResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	profile, err := h.svc.Me(ctx, p)
	if errors.Is(err, ErrInactiveAccount) {
		return gen.GetMe401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(problem(http.StatusUnauthorized, "inactive_account", ""))}, nil
	}
	if err != nil {
		return nil, err
	}
	return gen.GetMe200JSONResponse{User: user(profile), Organization: organization(profile), Role: gen.MemberRole(profile.Role)}, nil
}

// originAllowed protege refresh/logout contra CSRF além do SameSite=Strict:
// navegadores enviam Origin em POST; se vier, precisa ser conhecido.
func (h *Handlers) originAllowed(ctx context.Context) bool {
	origin := httpx.MetaFromContext(ctx).Origin
	return origin == "" || h.allowedOrigins[origin]
}

func (h *Handlers) cookie(s Session) string {
	return RefreshCookie(s.RefreshToken, s.RefreshExpires, h.cookieSecure)
}

func cookieValue(c *gen.RefreshCookie) string {
	if c == nil {
		return ""
	}
	return *c
}

func accessToken(s Session) gen.AccessToken {
	return gen.AccessToken{
		AccessToken:  s.AccessToken,
		TokenType:    gen.Bearer,
		ExpiresIn:    int(s.ExpiresIn.Seconds()),
		User:         user(s.Profile),
		Organization: organization(s.Profile),
		Role:         gen.MemberRole(s.Profile.Role),
	}
}

func user(p Profile) gen.User {
	return gen.User{Id: p.UserID, Name: p.UserName, Email: openapi_types.Email(p.UserEmail), CreatedAt: p.UserCreatedAt}
}

func organization(p Profile) gen.Organization {
	return gen.Organization{Id: p.OrganizationID, Name: p.OrgName, Slug: p.OrgSlug, CreatedAt: p.OrgCreatedAt}
}

func problem(status int, code, detail string) gen.Problem {
	p := gen.Problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Code: code}
	if detail != "" {
		p.Detail = &detail
	}
	return p
}

func validationProblem(v *ValidationError) gen.Problem {
	p := problem(http.StatusBadRequest, "validation_failed", "Verifique os campos informados.")
	fields := make([]gen.FieldError, len(v.Fields))
	for i, f := range v.Fields {
		fields[i] = gen.FieldError{Field: f.Field, Message: f.Message}
	}
	p.Errors = &fields
	return p
}

func tooMany(rl *RateLimitedError) gen.TooManyRequestsApplicationProblemPlusJSONResponse {
	secs := int(math.Ceil(rl.RetryAfter.Seconds()))
	return gen.TooManyRequestsApplicationProblemPlusJSONResponse{
		Body:    problem(http.StatusTooManyRequests, "too_many_attempts", "Muitas tentativas. Aguarde e tente novamente."),
		Headers: gen.TooManyRequestsResponseHeaders{RetryAfter: &secs},
	}
}
