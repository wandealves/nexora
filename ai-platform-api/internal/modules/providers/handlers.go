package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
)

// Handlers implementa as operações de provedores e modelos da gen.StrictServerInterface.
type Handlers struct{ svc *Service }

func NewHandlers(svc *Service) *Handlers { return &Handlers{svc: svc} }

// ---------------------------------------------------------- provedores

func (h *Handlers) ListProviders(ctx context.Context, req gen.ListProvidersRequestObject) (gen.ListProvidersResponseObject, error) {
	p, page, prob, err := principalAndPage(ctx, req.Params.Limit, req.Params.Cursor)
	if err != nil {
		return nil, err
	}
	if prob != nil {
		return gen.ListProvidersdefaultApplicationProblemPlusJSONResponse{Body: *prob, StatusCode: prob.Status}, nil
	}
	rows, next, err := h.svc.ListProviders(ctx, p, page)
	if err != nil {
		return nil, err
	}
	items := make([]gen.Provider, len(rows))
	for i, r := range rows {
		items[i] = provider(r)
	}
	return gen.ListProviders200JSONResponse{Items: items, NextCursor: next}, nil
}

func (h *Handlers) CreateProvider(ctx context.Context, req gen.CreateProviderRequestObject) (gen.CreateProviderResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	row, err := h.svc.CreateProvider(ctx, p, *req.Body)
	var verr *ValidationError
	switch {
	case err == nil:
		return gen.CreateProvider201JSONResponse(provider(row)), nil
	case errors.As(err, &verr):
		return gen.CreateProvider400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(verr))}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) GetProvider(ctx context.Context, req gen.GetProviderRequestObject) (gen.GetProviderResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	row, err := h.svc.GetProvider(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.GetProvider200JSONResponse(provider(row)), nil
	case errors.Is(err, ErrNotFound):
		return gen.GetProvider404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFoundProblem("provider_not_found")}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) UpdateProvider(ctx context.Context, req gen.UpdateProviderRequestObject) (gen.UpdateProviderResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	row, err := h.svc.UpdateProvider(ctx, p, req.Id, *req.Body)
	var verr *ValidationError
	switch {
	case err == nil:
		return gen.UpdateProvider200JSONResponse(provider(row)), nil
	case errors.As(err, &verr):
		return gen.UpdateProvider400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(verr))}, nil
	case errors.Is(err, ErrNotFound):
		return gen.UpdateProvider404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFoundProblem("provider_not_found")}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) DeleteProvider(ctx context.Context, req gen.DeleteProviderRequestObject) (gen.DeleteProviderResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	err = h.svc.DeleteProvider(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.DeleteProvider204Response{}, nil
	case errors.Is(err, ErrNotFound):
		return gen.DeleteProvider404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFoundProblem("provider_not_found")}, nil
	case errors.Is(err, ErrInUse):
		return gen.DeleteProvider409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
			problem(http.StatusConflict, "provider_in_use", "Há agentes usando modelos deste provedor."))}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) TestProvider(ctx context.Context, req gen.TestProviderRequestObject) (gen.TestProviderResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	res, err := h.svc.TestProvider(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.TestProvider200JSONResponse(res), nil
	case errors.Is(err, ErrNotFound):
		return gen.TestProvider404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFoundProblem("provider_not_found")}, nil
	default:
		return nil, err
	}
}

// ------------------------------------------------------------- modelos

func (h *Handlers) ListModels(ctx context.Context, req gen.ListModelsRequestObject) (gen.ListModelsResponseObject, error) {
	p, page, prob, err := principalAndPage(ctx, req.Params.Limit, req.Params.Cursor)
	if err != nil {
		return nil, err
	}
	if prob != nil {
		return gen.ListModelsdefaultApplicationProblemPlusJSONResponse{Body: *prob, StatusCode: prob.Status}, nil
	}
	rows, next, err := h.svc.ListModels(ctx, p, req.Params.ProviderId, page)
	if err != nil {
		return nil, err
	}
	items := make([]gen.Model, len(rows))
	for i, r := range rows {
		if items[i], err = model(r); err != nil {
			return nil, err
		}
	}
	return gen.ListModels200JSONResponse{Items: items, NextCursor: next}, nil
}

func (h *Handlers) CreateModel(ctx context.Context, req gen.CreateModelRequestObject) (gen.CreateModelResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	row, err := h.svc.CreateModel(ctx, p, *req.Body)
	var verr *ValidationError
	switch {
	case err == nil:
		m, err := model(row)
		return gen.CreateModel201JSONResponse(m), err
	case errors.As(err, &verr):
		return gen.CreateModel400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(verr))}, nil
	case errors.Is(err, ErrModelExists):
		return gen.CreateModel409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: modelExistsProblem()}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) GetModel(ctx context.Context, req gen.GetModelRequestObject) (gen.GetModelResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	row, err := h.svc.GetModel(ctx, p, req.Id)
	switch {
	case err == nil:
		m, err := model(row)
		return gen.GetModel200JSONResponse(m), err
	case errors.Is(err, ErrNotFound):
		return gen.GetModel404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFoundProblem("model_not_found")}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) UpdateModel(ctx context.Context, req gen.UpdateModelRequestObject) (gen.UpdateModelResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	row, err := h.svc.UpdateModel(ctx, p, req.Id, *req.Body)
	var verr *ValidationError
	switch {
	case err == nil:
		m, err := model(row)
		return gen.UpdateModel200JSONResponse(m), err
	case errors.As(err, &verr):
		return gen.UpdateModel400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(validationProblem(verr))}, nil
	case errors.Is(err, ErrNotFound):
		return gen.UpdateModel404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFoundProblem("model_not_found")}, nil
	case errors.Is(err, ErrModelExists):
		return gen.UpdateModel409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: modelExistsProblem()}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) DeleteModel(ctx context.Context, req gen.DeleteModelRequestObject) (gen.DeleteModelResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	err = h.svc.DeleteModel(ctx, p, req.Id)
	switch {
	case err == nil:
		return gen.DeleteModel204Response{}, nil
	case errors.Is(err, ErrNotFound):
		return gen.DeleteModel404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFoundProblem("model_not_found")}, nil
	case errors.Is(err, ErrInUse):
		return gen.DeleteModel409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
			problem(http.StatusConflict, "model_in_use", "Há agentes usando este modelo."))}, nil
	default:
		return nil, err
	}
}

// ---------------------------------------------------------- conversões

func provider(r Provider) gen.Provider {
	out := gen.Provider{
		Id: r.ID, Name: r.Name, Type: gen.ProviderType(r.Type), BaseUrl: r.BaseUrl,
		HasApiKey: r.CredentialID != nil, TimeoutSeconds: int(r.TimeoutSeconds),
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if len(r.LastTest) > 0 {
		var t gen.ProviderTestResult
		if json.Unmarshal(r.LastTest, &t) == nil {
			out.LastTest = &t
		}
	}
	return out
}

func model(r Model) (gen.Model, error) {
	var caps gen.ModelCapabilities
	if err := json.Unmarshal(r.Capabilities, &caps); err != nil {
		return gen.Model{}, err
	}
	m := gen.Model{
		Id: r.ID, ProviderId: r.ProviderID, Name: r.Name, Capabilities: caps, Enabled: r.Enabled, CreatedAt: r.CreatedAt,
		Pricing: &gen.ModelPricing{InputPerMillionUsd: trimDecimal(r.InputPrice), OutputPerMillionUsd: trimDecimal(r.OutputPrice)},
	}
	if r.DisplayName != "" {
		m.DisplayName = &r.DisplayName
	}
	return m, nil
}

// trimDecimal tira os zeros do numeric(14,6): "0.500000" vira "0.5".
func trimDecimal(s string) string {
	if !strings.Contains(s, ".") {
		return s
	}
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}

func principalAndPage(ctx context.Context, limit *int, cursor *string) (tenancy.Principal, httpx.Page, *gen.Problem, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return p, httpx.Page{}, nil, err
	}
	page, err := httpx.ParsePage(limit, cursor)
	switch {
	case errors.Is(err, httpx.ErrInvalidLimit):
		prob := problem(http.StatusBadRequest, "invalid_limit", "limit deve estar entre 1 e 100.")
		return p, page, &prob, nil
	case errors.Is(err, httpx.ErrInvalidCursor):
		prob := problem(http.StatusBadRequest, "invalid_cursor", "")
		return p, page, &prob, nil
	}
	return p, page, nil, err
}

func problem(status int, code, detail string) gen.Problem {
	p := gen.Problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Code: code}
	if detail != "" {
		p.Detail = &detail
	}
	return p
}

func notFoundProblem(code string) gen.NotFoundApplicationProblemPlusJSONResponse {
	return gen.NotFoundApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, code, ""))
}

func modelExistsProblem() gen.ConflictApplicationProblemPlusJSONResponse {
	return gen.ConflictApplicationProblemPlusJSONResponse(problem(http.StatusConflict, "model_exists", "Este modelo já está cadastrado neste provedor."))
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
