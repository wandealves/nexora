package runs

import (
	"crypto/ed25519"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	contextIssuer   = "nexora-api"
	contextAudience = "nexora-engine"
	// Folga além do prazo do Run: o engine ainda grava o resultado final.
	contextTokenGrace = 2 * time.Minute
)

// ContextSigner emite o context token que acompanha cada comando ao engine
// (spec do engine, seção 3.3). A chave é separada da que assina o login:
// o engine só conhece a pública e não consegue emitir tokens de usuário.
type ContextSigner struct {
	priv ed25519.PrivateKey
	now  func() time.Time
}

func NewContextSigner(priv ed25519.PrivateKey) (*ContextSigner, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("runs: chave do context token inválida")
	}
	return &ContextSigner{priv: priv, now: time.Now}, nil
}

type contextClaims struct {
	Org    string   `json:"org"`
	Run    string   `json:"run"`
	AGV    string   `json:"agv"`
	Scopes []string `json:"scopes"`
	jwt.RegisteredClaims
}

// Sign vale até o prazo do Run mais a folga; sem prazo, uma hora. scopes
// são as ferramentas autorizadas (`tool:<nome>`), lidas da versão publicada.
func (s *ContextSigner) Sign(org, user, run, agentVersion uuid.UUID, deadline *time.Time, scopes []string) (string, error) {
	now := s.now()
	exp := now.Add(time.Hour)
	if deadline != nil {
		exp = deadline.Add(contextTokenGrace)
	}
	if scopes == nil {
		scopes = []string{}
	}
	claims := contextClaims{
		Org: org.String(), Run: run.String(), AGV: agentVersion.String(), Scopes: scopes,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    contextIssuer,
			Subject:   user.String(),
			Audience:  jwt.ClaimStrings{contextAudience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        uuid.NewString(),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(s.priv)
}
