package httpx

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// RequestMeta guarda dados da requisição que os handlers strict não recebem
// diretamente (eles só veem o context).
type RequestMeta struct {
	ClientIP string
	Origin   string
}

type metaKey struct{}

func MetaFromContext(ctx context.Context) RequestMeta {
	m, _ := ctx.Value(metaKey{}).(RequestMeta)
	return m
}

func WithMeta(ctx context.Context, m RequestMeta) context.Context {
	return context.WithValue(ctx, metaKey{}, m)
}

// Meta coloca RequestMeta no context. O IP vem de RemoteAddr; o
// X-Forwarded-For só é considerado quando a conexão vem de um proxy
// confiável (ex.: o nginx do web), e então vale o último IP não confiável.
func Meta(trusted []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m := RequestMeta{ClientIP: clientIP(r, trusted), Origin: r.Header.Get("Origin")}
			next.ServeHTTP(w, r.WithContext(WithMeta(r.Context(), m)))
		})
	}
}

func clientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !isTrusted(addr, trusted) {
		return host
	}
	hops := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	var first string
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return host // cadeia malformada: não confia em nada dela
		}
		if !isTrusted(hop, trusted) {
			return hop.String()
		}
		first = hop.String()
	}
	if first != "" {
		// Todos os saltos são confiáveis: o cliente é o primeiro da cadeia.
		return first
	}
	return host
}

func isTrusted(a netip.Addr, trusted []netip.Prefix) bool {
	a = a.Unmap()
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
