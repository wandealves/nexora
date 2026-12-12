package egress

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestIsBlocked(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"169.254.169.254", "100.64.0.1", "0.0.0.0", "255.255.255.255", "224.0.0.1",
		"192.0.2.10", "198.18.0.1", "240.0.0.1",
		"::1", "::", "fe80::1", "fc00::1", "fd12:3456::1", "ff02::1",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "64:ff9b::a00:1", "2002:a00:1::1", "2001:db8::1",
	}
	for _, s := range blocked {
		if !IsBlocked(netip.MustParseAddr(s)) {
			t.Errorf("%s deveria ser bloqueado", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "172.32.0.1", "2606:4700::1111"} {
		if IsBlocked(netip.MustParseAddr(s)) {
			t.Errorf("%s não deveria ser bloqueado", s)
		}
	}
}

func TestValidateBaseURL(t *testing.T) {
	p, err := NewPolicy([]string{"ollama:11434", "LOCALHOST:8000"})
	if err != nil {
		t.Fatal(err)
	}
	ok := map[string]string{
		"https://api.openai.com/v1/":   "https://api.openai.com/v1",
		"http://ollama:11434":          "http://ollama:11434",
		"http://localhost:8000/v1":     "http://localhost:8000/v1",
		"https://8.8.8.8/v1":           "https://8.8.8.8/v1",
		" https://example.com/api//  ": "https://example.com/api",
	}
	for in, want := range ok {
		got, err := p.ValidateBaseURL(in)
		if err != nil || got != want {
			t.Errorf("ValidateBaseURL(%q) = %q, %v; esperado %q", in, got, err, want)
		}
	}
	bad := []string{
		"", "ftp://example.com", "http://example.com", "http://ollama:11435",
		"https://user:pass@example.com", "https://example.com/?x=1", "https://example.com/#a",
		"https://localhost/v1", "https://api.localhost", "https://127.0.0.1", "https://169.254.169.254",
		"https://[::1]:8443", "https://10.0.0.5", "http://169.254.169.254", "mailto:a@b.c", "https:///x",
	}
	for _, in := range bad {
		if got, err := p.ValidateBaseURL(in); err == nil {
			t.Errorf("ValidateBaseURL(%q) = %q; esperado erro", in, got)
		}
	}
}

func TestNewPolicyRejectsMalformedHosts(t *testing.T) {
	for _, h := range []string{"ollama", ":11434", "ollama:"} {
		if _, err := NewPolicy([]string{h}); err == nil {
			t.Errorf("NewPolicy(%q) deveria falhar", h)
		}
	}
}

func get(t *testing.T, c *http.Client, raw string) (*http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c.Do(req)
}

func TestClientBlocksInternalDestinations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	_, port, _ := net.SplitHostPort(u.Host)

	c := mustPolicy(t).Client(5 * time.Second)
	// Pelo IP, e por um nome que resolve para loopback: ambos barrados na conexão.
	for _, target := range []string{srv.URL, "http://localhost:" + port} {
		_, err := get(t, c, target)
		if !errors.Is(err, ErrBlockedDestination) {
			t.Errorf("GET %s: erro = %v; esperado ErrBlockedDestination", target, err)
		}
	}
}

func TestClientReachesAllowedHostAndDoesNotFollowRedirects(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(strings.Repeat("a", 2048)))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)

	p, err := NewPolicy([]string{u.Host})
	if err != nil {
		t.Fatal(err)
	}
	c := p.Client(5 * time.Second)

	resp, err := get(t, c, srv.URL+"/ok")
	if err != nil {
		t.Fatalf("host liberado deveria ser alcançável: %v", err)
	}
	if _, err := ReadLimited(resp.Body, 1024); !errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("ReadLimited: erro = %v; esperado ErrResponseTooLarge", err)
	}
	resp.Body.Close()

	resp, err = get(t, c, srv.URL+"/redirect")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || hits != 2 {
		t.Errorf("redirect seguido: status %d, hits %d", resp.StatusCode, hits)
	}
}

func mustPolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := NewPolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
