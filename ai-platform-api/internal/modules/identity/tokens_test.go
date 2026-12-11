package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
)

func newTestTokens(t *testing.T, kid string) *Tokens {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := NewTokens(kid, priv, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func principal() tenancy.Principal {
	return tenancy.Principal{OrganizationID: uuid.New(), UserID: uuid.New(), Role: "member"}
}

func TestTokenRoundTrip(t *testing.T) {
	tk := newTestTokens(t, "k1")
	p := principal()
	raw, err := tk.Issue(p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := tk.Verify(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got != p {
		t.Fatalf("principal = %+v, esperado %+v", got, p)
	}
}

func TestTokenExpired(t *testing.T) {
	tk := newTestTokens(t, "k1")
	raw, _ := tk.Issue(principal())
	tk.now = func() time.Time { return time.Now().Add(16*time.Minute + clockSkew) }
	if _, err := tk.Verify(raw); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("token expirado aceito: %v", err)
	}
}

func TestTokenFromAnotherKeyOrUnknownKid(t *testing.T) {
	a := newTestTokens(t, "k1")
	b := newTestTokens(t, "k1") // mesmo kid, chave diferente
	c := newTestTokens(t, "k2")
	for name, issuer := range map[string]*Tokens{"outra chave": b, "kid desconhecido": c} {
		raw, _ := issuer.Issue(principal())
		if _, err := a.Verify(raw); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: aceito (%v)", name, err)
		}
	}
}

func TestTokenKeyRotation(t *testing.T) {
	old := newTestTokens(t, "k1")
	cur := newTestTokens(t, "k2")
	cur.TrustKey("k1", old.priv.Public().(ed25519.PublicKey))
	raw, _ := old.Issue(principal())
	if _, err := cur.Verify(raw); err != nil {
		t.Fatalf("token da chave anterior confiável rejeitado: %v", err)
	}
}

func TestTokenRejectsOtherAlgorithmsAndClaims(t *testing.T) {
	tk := newTestTokens(t, "k1")
	p := principal()
	base := accessClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    tokenIssuer,
			Audience:  jwt.ClaimStrings{tokenAudience},
			Subject:   p.UserID.String(),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
		},
		Org: p.OrganizationID.String(),
	}

	none := jwt.NewWithClaims(jwt.SigningMethodNone, base)
	none.Header["kid"] = "k1"
	rawNone, _ := none.SignedString(jwt.UnsafeAllowNoneSignatureType)

	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, base)
	hs.Header["kid"] = "k1"
	rawHS, _ := hs.SignedString([]byte(tk.public["k1"]))

	sign := func(c accessClaims) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, c)
		tok.Header["kid"] = "k1"
		s, _ := tok.SignedString(tk.priv)
		return s
	}
	wrongAud := base
	wrongAud.Audience = jwt.ClaimStrings{"outro-servico"}
	wrongIss := base
	wrongIss.Issuer = "outro"
	noExp := base
	noExp.ExpiresAt = nil
	badOrg := base
	badOrg.Org = "nao-e-uuid"

	cases := map[string]string{
		"alg none":      rawNone,
		"HS256":         rawHS,
		"audience":      sign(wrongAud),
		"issuer":        sign(wrongIss),
		"sem expiração": sign(noExp),
		"org inválida":  sign(badOrg),
		"lixo":          "a.b.c",
	}
	for name, raw := range cases {
		if _, err := tk.Verify(raw); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: aceito (%v)", name, err)
		}
	}
}
