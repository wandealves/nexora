package identity

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
)

const (
	tokenIssuer   = "nexora"
	tokenAudience = "nexora-api"
	clockSkew     = 30 * time.Second
)

var ErrInvalidToken = errors.New("identity: access token inválido")

type accessClaims struct {
	jwt.RegisteredClaims
	Org  string `json:"org"`
	Role string `json:"role"`
}

// Tokens emite e valida access tokens JWT assinados com Ed25519 (EdDSA).
type Tokens struct {
	kid    string
	priv   ed25519.PrivateKey
	public map[string]ed25519.PublicKey // por kid, para rotação de chaves
	ttl    time.Duration
	now    func() time.Time
}

func NewTokens(kid string, priv ed25519.PrivateKey, ttl time.Duration) (*Tokens, error) {
	if kid == "" || len(priv) != ed25519.PrivateKeySize || ttl <= 0 {
		return nil, errors.New("identity: configuração de tokens inválida")
	}
	pub, _ := priv.Public().(ed25519.PublicKey)
	return &Tokens{
		kid:    kid,
		priv:   priv,
		public: map[string]ed25519.PublicKey{kid: pub},
		ttl:    ttl,
		now:    time.Now,
	}, nil
}

// TrustKey aceita tokens de uma chave anterior durante a rotação.
func (t *Tokens) TrustKey(kid string, pub ed25519.PublicKey) { t.public[kid] = pub }

func (t *Tokens) TTL() time.Duration { return t.ttl }

func (t *Tokens) Issue(p tenancy.Principal) (string, error) {
	now := t.now()
	claims := accessClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    tokenIssuer,
			Audience:  jwt.ClaimStrings{tokenAudience},
			Subject:   p.UserID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(t.ttl)),
			ID:        uuid.NewString(),
		},
		Org:  p.OrganizationID.String(),
		Role: p.Role,
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	tok.Header["kid"] = t.kid
	return tok.SignedString(t.priv)
}

func (t *Tokens) Verify(raw string) (tenancy.Principal, error) {
	var claims accessClaims
	_, err := jwt.ParseWithClaims(raw, &claims,
		func(tok *jwt.Token) (any, error) {
			kid, _ := tok.Header["kid"].(string)
			pub, ok := t.public[kid]
			if !ok {
				return nil, fmt.Errorf("kid desconhecido %q", kid)
			}
			return pub, nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(tokenIssuer),
		jwt.WithAudience(tokenAudience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(clockSkew),
		jwt.WithTimeFunc(t.now),
	)
	if err != nil {
		return tenancy.Principal{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	user, err1 := uuid.Parse(claims.Subject)
	org, err2 := uuid.Parse(claims.Org)
	p := tenancy.Principal{OrganizationID: org, UserID: user, Role: claims.Role}
	if err1 != nil || err2 != nil || !p.Valid() {
		return tenancy.Principal{}, ErrInvalidToken
	}
	return p, nil
}

// ParsePrivateKeyPEM lê uma chave Ed25519 em PEM PKCS#8 (formato do
// `openssl genpkey -algorithm ed25519`).
func ParsePrivateKeyPEM(data []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("identity: PEM da chave JWT inválido")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("identity: chave JWT: %w", err)
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("identity: a chave JWT precisa ser Ed25519")
	}
	return priv, nil
}
