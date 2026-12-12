// Package egress controla as conexões de saída feitas em nome dos usuários
// (provedores de LLM e, no futuro, ferramentas HTTP), evitando SSRF.
//
// A checagem de IP acontece no momento da conexão, depois da resolução de
// DNS, então um nome que resolve para um endereço interno (inclusive por DNS
// rebinding) é bloqueado. Endereços internos só são alcançáveis quando o
// administrador libera o host:porta explicitamente (ex.: Ollama local).
package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

var (
	// ErrBlockedDestination indica um destino interno ou reservado não liberado.
	ErrBlockedDestination = errors.New("egress: destino não permitido")
	// ErrResponseTooLarge indica uma resposta maior que o limite.
	ErrResponseTooLarge = errors.New("egress: resposta grande demais")
)

// Faixas bloqueadas além das que netip já classifica (loopback, privadas,
// link-local, multicast, não especificadas).
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "esta rede"
	netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT
	netip.MustParsePrefix("192.0.0.0/24"),    // atribuições do IETF
	netip.MustParsePrefix("192.0.2.0/24"),    // documentação
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmark
	netip.MustParsePrefix("198.51.100.0/24"), // documentação
	netip.MustParsePrefix("203.0.113.0/24"),  // documentação
	netip.MustParsePrefix("240.0.0.0/4"),     // reservado e broadcast
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64: pode apontar para IPv4 interno
	netip.MustParsePrefix("64:ff9b:1::/48"),  // NAT64 local
	netip.MustParsePrefix("2001::/32"),       // Teredo
	netip.MustParsePrefix("2001:db8::/32"),   // documentação
	netip.MustParsePrefix("2002::/16"),       // 6to4: pode embutir IPv4 interno
	netip.MustParsePrefix("100::/64"),        // descarte
}

// IsBlocked diz se o IP não pode ser alcançado sem liberação explícita.
func IsBlocked(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Policy decide quais destinos podem ser acessados.
type Policy struct {
	allowed map[string]bool // host:porta em minúsculas
}

// NewPolicy recebe a lista de host:porta liberados para endereços internos.
func NewPolicy(allowedHosts []string) (*Policy, error) {
	p := &Policy{allowed: make(map[string]bool, len(allowedHosts))}
	for _, h := range allowedHosts {
		host, port, err := net.SplitHostPort(strings.TrimSpace(h))
		if err != nil || host == "" || port == "" {
			return nil, fmt.Errorf("egress: %q precisa estar no formato host:porta", h)
		}
		p.allowed[strings.ToLower(net.JoinHostPort(host, port))] = true
	}
	return p, nil
}

// Allowed diz se host:porta foi liberado pelo administrador.
func (p *Policy) Allowed(hostport string) bool {
	return p.allowed[strings.ToLower(hostport)]
}

// URLError descreve por que uma URL base foi recusada.
type URLError struct{ Reason string }

func (e *URLError) Error() string { return "egress: url inválida: " + e.Reason }

// ValidateBaseURL valida a URL de um provedor e devolve a forma normalizada
// (sem barra no fim). Fora dos hosts liberados, exige https e recusa nomes e
// IPs internos conhecidos antes mesmo de qualquer conexão.
func (p *Policy) ValidateBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return "", &URLError{"deve ter entre 1 e 2048 caracteres"}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Hostname() == "" {
		return "", &URLError{"URL inválida"}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", &URLError{"use http ou https"}
	}
	if u.User != nil {
		return "", &URLError{"não inclua usuário ou senha na URL"}
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", &URLError{"não inclua parâmetros de consulta ou fragmento"}
	}

	if !p.Allowed(hostPort(u)) {
		if u.Scheme != "https" {
			return "", &URLError{"use https (http só é aceito para hosts liberados pelo administrador)"}
		}
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		if host == "localhost" || strings.HasSuffix(host, ".localhost") {
			return "", &URLError{"destino interno não permitido"}
		}
		if ip, err := netip.ParseAddr(host); err == nil && IsBlocked(ip) {
			return "", &URLError{"destino interno não permitido"}
		}
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// Client devolve um cliente HTTP que aplica a política em cada conexão,
// ignora proxies do ambiente e não segue redirects.
func (p *Policy) Client(timeout time.Duration) *http.Client {
	guarded := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || IsBlocked(ap.Addr()) {
				return ErrBlockedDestination
			}
			return nil
		},
	}
	open := &net.Dialer{Timeout: 10 * time.Second}

	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if p.Allowed(addr) {
				return open.DialContext(ctx, network, addr)
			}
			return guarded.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          50,
		IdleConnTimeout:       90 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// ReadLimited lê até max bytes; acima disso devolve ErrResponseTooLarge.
func ReadLimited(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, ErrResponseTooLarge
	}
	return b, nil
}
