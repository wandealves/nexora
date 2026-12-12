package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/egress"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

const (
	maxTestTimeout   = 30 * time.Second
	maxListBytes     = 8 << 20 // catálogos grandes (ex.: agregadores) passam de 1 MiB
	maxModelsListed  = 1000
	maxModelNameSize = 200
)

// Mensagens fixas: nunca repassamos o corpo da resposta do provedor.
var testMessages = map[gen.ProviderTestResultErrorCode]string{
	gen.BlockedDestination: "O endereço aponta para uma rede interna não liberada pelo administrador.",
	gen.Unreachable:        "Não foi possível conectar ao provedor.",
	gen.Timeout:            "O provedor não respondeu dentro do tempo limite.",
	gen.AuthFailed:         "O provedor recusou a credencial.",
	gen.InvalidResponse:    "O provedor respondeu em um formato inesperado.",
}

type tester struct {
	client *http.Client
	now    func() time.Time
}

func newTester(policy *egress.Policy) *tester {
	// Sem timeout no cliente: cada teste usa o prazo do próprio provedor.
	return &tester{client: policy.Client(0), now: time.Now}
}

func (t *tester) test(ctx context.Context, typ store.ProviderType, baseURL, apiKey string, timeout time.Duration) gen.ProviderTestResult {
	timeout = min(timeout, maxTestTimeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	path := "/models"
	if typ == store.ProviderTypeOllama {
		path = "/api/tags"
	}
	start := t.now()
	res := gen.ProviderTestResult{TestedAt: start.UTC()}
	fail := func(code gen.ProviderTestResultErrorCode) gen.ProviderTestResult {
		msg := testMessages[code]
		res.Ok, res.ErrorCode, res.ErrorMessage = false, &code, &msg
		return res
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return fail(gen.InvalidResponse)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Nexora/provider-test")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return fail(classify(err))
	}
	defer resp.Body.Close()
	latency := int(t.now().Sub(start).Milliseconds())
	res.LatencyMs = &latency

	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fail(gen.AuthFailed)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return fail(gen.InvalidResponse)
	}
	body, err := egress.ReadLimited(resp.Body, maxListBytes)
	if err != nil {
		if isTimeout(err) {
			return fail(gen.Timeout)
		}
		return fail(gen.InvalidResponse)
	}
	names, ok := parseModels(typ, body)
	if !ok {
		return fail(gen.InvalidResponse)
	}
	res.Ok, res.AvailableModels = true, &names
	return res
}

func parseModels(typ store.ProviderType, body []byte) ([]string, bool) {
	var raw []string
	if typ == store.ProviderTypeOllama {
		var r struct {
			Models *[]struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if json.Unmarshal(body, &r) != nil || r.Models == nil {
			return nil, false
		}
		for _, m := range *r.Models {
			raw = append(raw, m.Name)
		}
	} else {
		var r struct {
			Data *[]struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &r) != nil || r.Data == nil {
			return nil, false
		}
		for _, m := range *r.Data {
			raw = append(raw, m.ID)
		}
	}
	names := make([]string, 0, min(len(raw), maxModelsListed))
	for _, n := range raw {
		if n != "" && len(n) <= maxModelNameSize && len(names) < maxModelsListed {
			names = append(names, n)
		}
	}
	return names, true
}

func classify(err error) gen.ProviderTestResultErrorCode {
	switch {
	case errors.Is(err, egress.ErrBlockedDestination):
		return gen.BlockedDestination
	case isTimeout(err):
		return gen.Timeout
	default:
		return gen.Unreachable
	}
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}
