package billing

import (
	"context"
	"errors"
	"net/http"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/api/problem"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
)

type Handlers struct{ svc *Service }

func NewHandlers(svc *Service) *Handlers { return &Handlers{svc: svc} }

func (h *Handlers) GetUsage(ctx context.Context, req gen.GetUsageRequestObject) (gen.GetUsageResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	group := gen.GetUsageParamsGroupByAgent
	if req.Params.GroupBy != nil {
		group = *req.Params.GroupBy
	}
	u, err := h.svc.Usage(ctx, p, req.Params.From.Time, req.Params.To.Time, string(group))
	switch {
	case errors.Is(err, ErrInvalidRange):
		return gen.GetUsage400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(
			problem.New(http.StatusBadRequest, "invalid_range", "Use um período de até 366 dias, com o início antes do fim."))}, nil
	case err != nil:
		return nil, err
	}
	items := make([]gen.UsageItem, len(u.Items))
	for i, it := range u.Items {
		items[i] = item(it)
	}
	return gen.GetUsage200JSONResponse{
		From: req.Params.From, To: req.Params.To, GroupBy: gen.UsageSummaryGroupBy(group),
		Items: items, Totals: item(u.Totals),
	}, nil
}

func (h *Handlers) GetOrganization(ctx context.Context, _ gen.GetOrganizationRequestObject) (gen.GetOrganizationResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.svc.Organization(ctx, p)
	if err != nil {
		return nil, err
	}
	return gen.GetOrganization200JSONResponse(organization(o)), nil
}

func (h *Handlers) UpdateOrganization(ctx context.Context, req gen.UpdateOrganizationRequestObject) (gen.UpdateOrganizationResponseObject, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.svc.SetBudget(ctx, p, req.Body.MonthlyBudgetUsd)
	var verr *ValidationError
	switch {
	case err == nil:
		return gen.UpdateOrganization200JSONResponse(organization(o)), nil
	case errors.As(err, &verr):
		return gen.UpdateOrganization400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(problem.Validation(verr.Fields))}, nil
	case errors.Is(err, ErrForbidden):
		return gen.UpdateOrganization403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
			problem.New(http.StatusForbidden, "forbidden", "Só o dono da organização pode alterar o limite mensal."))}, nil
	default:
		return nil, err
	}
}

func item(it Item) gen.UsageItem {
	out := gen.UsageItem{
		Key: it.Key, Runs: int(it.Runs), InputTokens: int(it.InputTokens), OutputTokens: int(it.Output),
		CostUsd: gen.Decimal(it.CostUSD),
	}
	if it.Label != "" {
		label := it.Label
		out.Label = &label
	}
	return out
}

func organization(o Organization) gen.Organization {
	spend := gen.Decimal(o.MonthSpendUsd)
	return gen.Organization{
		Id: o.ID, Name: o.Name, Slug: o.Slug, CreatedAt: o.CreatedAt,
		MonthlyBudgetUsd: o.Budget(), MonthSpendUsd: &spend,
	}
}
