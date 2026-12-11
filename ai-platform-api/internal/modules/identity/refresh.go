package identity

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"time"
)

const (
	RefreshCookieName = "nexora_refresh"
	RefreshCookiePath = "/api/v1/auth"
	refreshTokenBytes = 32
)

// newRefreshToken devolve o valor para o cookie e o hash que vai para o banco.
// O valor em si nunca é gravado.
func newRefreshToken() (raw string, hash []byte, err error) {
	b := make([]byte, refreshTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	raw = base64.RawURLEncoding.EncodeToString(b)
	return raw, hashRefreshToken(raw), nil
}

func hashRefreshToken(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

// RefreshCookie monta o Set-Cookie do refresh token. Com raw vazio, monta o
// cookie que o apaga.
func RefreshCookie(raw string, expires time.Time, secure bool) string {
	c := &http.Cookie{
		Name:     RefreshCookieName,
		Value:    raw,
		Path:     RefreshCookiePath,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	}
	if raw == "" {
		c.MaxAge = -1 // Max-Age=0: apaga
	} else {
		c.Expires = expires.UTC()
		c.MaxAge = int(time.Until(expires).Seconds())
	}
	return c.String()
}
