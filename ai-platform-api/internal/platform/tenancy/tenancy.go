// Package tenancy carrega a identidade autenticada (organização e usuário)
// no context da requisição. Esses valores vêm só do token, nunca do corpo
// da requisição (seção 3.5 do documento de produto).
package tenancy

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

type Principal struct {
	OrganizationID uuid.UUID
	UserID         uuid.UUID
	Role           string
}

// Valid informa se organização e usuário estão preenchidos.
func (p Principal) Valid() bool {
	return p.OrganizationID != uuid.Nil && p.UserID != uuid.Nil
}

var ErrNoPrincipal = errors.New("tenancy: requisição sem identidade autenticada")

type ctxKey struct{}

func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

func FromContext(ctx context.Context) (Principal, error) {
	p, ok := ctx.Value(ctxKey{}).(Principal)
	if !ok || !p.Valid() {
		return Principal{}, ErrNoPrincipal
	}
	return p, nil
}
