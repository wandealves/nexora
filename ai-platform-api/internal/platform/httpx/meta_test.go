package httpx

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("172.30.0.0/16")}
	cases := []struct {
		name, remote, xff, want string
	}{
		{"sem proxy", "203.0.113.9:5000", "", "203.0.113.9"},
		{"XFF de conexão não confiável é ignorado", "203.0.113.9:5000", "1.2.3.4", "203.0.113.9"},
		{"proxy confiável com cliente externo", "172.30.0.7:5000", "198.51.100.4", "198.51.100.4"},
		{"cadeia: último não confiável vence", "172.30.0.7:5000", "1.2.3.4, 198.51.100.4, 172.30.0.2", "198.51.100.4"},
		{"todos confiáveis: primeiro da cadeia", "172.30.0.7:5000", "172.30.0.1", "172.30.0.1"},
		{"proxy confiável sem XFF", "172.30.0.7:5000", "", "172.30.0.7"},
		{"XFF malformado", "172.30.0.7:5000", "lixo", "172.30.0.7"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = c.remote
			if c.xff != "" {
				r.Header.Set("X-Forwarded-For", c.xff)
			}
			if got := clientIP(r, trusted); got != c.want {
				t.Fatalf("clientIP = %q, esperado %q", got, c.want)
			}
		})
	}
}
