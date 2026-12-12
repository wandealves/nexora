package api_test

import (
	"github.com/google/uuid"

	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/wandealves/nexora/ai-platform-api/internal/api"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/identity"
)

// discardLogger descarta os logs; TEST_LOG=1 os mostra para depurar.
func discardLogger() *slog.Logger {
	var w io.Writer = io.Discard
	if os.Getenv("TEST_LOG") != "" {
		w = os.Stderr
	}
	return slog.New(slog.NewTextHandler(w, nil))
}

func newTokens(t *testing.T) *identity.Tokens {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := identity.NewTokens("test", priv, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// newServer sobe a API sem banco: serve para rotas que não tocam o Postgres.
func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	h, err := api.NewServer(api.Deps{Log: discardLogger(), Tokens: newTokens(t)}).Handler()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func TestHealth(t *testing.T) {
	srv := newServer(t)
	resp, err := http.Get(srv.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body struct{ Status string }
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Status != "ok" {
		t.Fatalf("body = %+v, err = %v", body, err)
	}
}

func TestProtectedRouteWithoutTokenReturns401(t *testing.T) {
	srv := newServer(t)
	for _, auth := range []string{"", "Bearer", "Bearer lixo", "Basic dXNlcjpwYXNz"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/conversations", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("Authorization %q: status = %d", auth, resp.StatusCode)
		}
		if resp.Header.Get("WWW-Authenticate") == "" || resp.Header.Get("Content-Type") != "application/problem+json" {
			t.Errorf("Authorization %q: headers = %v", auth, resp.Header)
		}
	}
}

func TestUnimplementedRouteReturns501ForAuthenticatedUser(t *testing.T) {
	tokens := newTokens(t)
	h, err := api.NewServer(api.Deps{Log: discardLogger(), Tokens: tokens}).Handler()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	raw, err := tokens.Issue(somePrincipal())
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/v1/workspaces/"+uuid.NewString(), nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var p struct{ Code string }
	_ = json.NewDecoder(resp.Body).Decode(&p)
	if resp.StatusCode != http.StatusNotImplemented || p.Code != "not_implemented" {
		t.Fatalf("status = %d, code = %q", resp.StatusCode, p.Code)
	}
}

func TestInvalidPathParamReturns400Problem(t *testing.T) {
	tokens := newTokens(t)
	h, _ := api.NewServer(api.Deps{Log: discardLogger(), Tokens: tokens}).Handler()
	srv := httptest.NewServer(h)
	defer srv.Close()

	raw, _ := tokens.Issue(somePrincipal())
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/conversations/nao-e-uuid", nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Content-Type") != "application/problem+json" {
		t.Fatalf("status = %d, content-type = %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}
