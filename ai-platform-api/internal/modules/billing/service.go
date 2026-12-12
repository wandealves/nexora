package billing

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wandealves/nexora/ai-platform-api/internal/modules/runs"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

var (
	ErrForbidden    = errors.New("billing: só o dono da organização altera o limite")
	ErrInvalidRange = errors.New("billing: intervalo inválido")
)

type ValidationError struct{ Fields []httpx.FieldError }

func (e *ValidationError) Error() string { return "billing: dados inválidos" }

// MaxRangeDays limita o intervalo do relatório de consumo.
const MaxRangeDays = 366

var budgetRe = regexp.MustCompile(`^\d{1,12}(\.\d{1,2})?$`)

type Service struct{ pool *pgxpool.Pool }

func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Item é uma linha do relatório (ou os totais).
type Item struct {
	Key, Label                string
	Runs, InputTokens, Output int64
	CostUSD                   string
}

type Usage struct {
	Items  []Item
	Totals Item
}

// Usage agrega o consumo do próprio usuário (RLS) entre from e to,
// inclusive, em UTC.
func (s *Service) Usage(ctx context.Context, p tenancy.Principal, from, to time.Time, groupBy string) (Usage, error) {
	if to.Before(from) || to.Sub(from) > (MaxRangeDays-1)*24*time.Hour {
		return Usage{}, ErrInvalidRange
	}
	start, end := from.UTC(), to.UTC().AddDate(0, 0, 1)
	var out Usage
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		switch groupBy {
		case "model":
			rows, err := q.UsageByModel(ctx, store.UsageByModelParams{FromTs: start, ToTs: end})
			if err != nil {
				return err
			}
			for _, r := range rows {
				out.Items = append(out.Items, Item{Key: r.Key, Runs: r.Runs, InputTokens: r.InputTokens, Output: r.OutputTokens, CostUSD: r.CostUsd})
			}
		case "day":
			rows, err := q.UsageByDay(ctx, store.UsageByDayParams{FromTs: start, ToTs: end})
			if err != nil {
				return err
			}
			for _, r := range rows {
				out.Items = append(out.Items, Item{Key: r.Key, Runs: r.Runs, InputTokens: r.InputTokens, Output: r.OutputTokens, CostUSD: r.CostUsd})
			}
		default:
			rows, err := q.UsageByAgent(ctx, store.UsageByAgentParams{FromTs: start, ToTs: end})
			if err != nil {
				return err
			}
			for _, r := range rows {
				out.Items = append(out.Items, Item{Key: r.Key, Label: r.Label, Runs: r.Runs, InputTokens: r.InputTokens, Output: r.OutputTokens, CostUSD: r.CostUsd})
			}
		}
		t, err := q.UsageTotals(ctx, store.UsageTotalsParams{FromTs: start, ToTs: end})
		if err != nil {
			return err
		}
		out.Totals = Item{Key: "total", Runs: t.Runs, InputTokens: t.InputTokens, Output: t.OutputTokens, CostUSD: t.CostUsd}
		return nil
	})
	return out, err
}

// Organization é a organização com o limite e o gasto do mês (da
// organização inteira, não só do usuário).
type Organization struct {
	store.GetOrganizationBudgetRow
}

// Budget devolve o limite como texto; nil quando não há limite.
func (o Organization) Budget() *string {
	if !o.MonthlyBudgetUsd.Valid {
		return nil
	}
	v, err := o.MonthlyBudgetUsd.Value()
	if err != nil || v == nil {
		return nil
	}
	s, _ := v.(string)
	return &s
}

func (s *Service) Organization(ctx context.Context, p tenancy.Principal) (Organization, error) {
	var out Organization
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		out.GetOrganizationBudgetRow, err = store.New(tx).GetOrganizationBudget(ctx, p.OrganizationID)
		return err
	})
	return out, err
}

// SetBudget altera o limite mensal; budget nil remove o limite. Só o dono
// da organização, conferido no banco (o papel no token pode estar velho).
func (s *Service) SetBudget(ctx context.Context, p tenancy.Principal, budget *string) (Organization, error) {
	var value pgtype.Numeric
	if budget != nil {
		b := strings.TrimSpace(*budget)
		if !budgetRe.MatchString(b) {
			return Organization{}, &ValidationError{Fields: []httpx.FieldError{{
				Field: "monthly_budget_usd", Message: "use um valor em dólares, como 50 ou 49.90",
			}}}
		}
		if err := value.Scan(b); err != nil {
			return Organization{}, err
		}
	}
	var out Organization
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		role, err := q.MembershipRole(ctx, store.MembershipRoleParams{OrganizationID: p.OrganizationID, UserID: p.UserID})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && role != store.MemberRoleOrganizationOwner) {
			return ErrForbidden
		}
		if err != nil {
			return err
		}
		if err := q.SetOrganizationBudget(ctx, store.SetOrganizationBudgetParams{Budget: value, ID: p.OrganizationID}); err != nil {
			return err
		}
		meta := map[string]any{"monthly_budget_usd": nil}
		if budget != nil {
			meta["monthly_budget_usd"] = strings.TrimSpace(*budget)
		}
		if err := runs.AuditResource(ctx, q, p.OrganizationID, &p.UserID, "organization.budget_updated",
			"organization", p.OrganizationID, meta); err != nil {
			return err
		}
		out.GetOrganizationBudgetRow, err = q.GetOrganizationBudget(ctx, p.OrganizationID)
		return err
	})
	return out, err
}
