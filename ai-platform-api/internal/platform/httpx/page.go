package httpx

import (
	"encoding/base64"
	"errors"

	"github.com/google/uuid"
)

const (
	DefaultPageLimit = 20
	MaxPageLimit     = 100
)

var (
	ErrInvalidCursor = errors.New("httpx: cursor inválido")
	ErrInvalidLimit  = errors.New("httpx: limit fora do intervalo")
)

// Page resolve os parâmetros de paginação por cursor (keyset no id UUIDv7,
// do mais novo para o mais antigo). Before é nil na primeira página.
type Page struct {
	Limit  int
	Before *uuid.UUID
}

func ParsePage(limit *int, cursor *string) (Page, error) {
	p := Page{Limit: DefaultPageLimit}
	if limit != nil {
		if *limit < 1 || *limit > MaxPageLimit {
			return p, ErrInvalidLimit
		}
		p.Limit = *limit
	}
	if cursor != nil && *cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(*cursor)
		if err != nil || len(raw) != 16 {
			return p, ErrInvalidCursor
		}
		id := uuid.UUID(raw)
		p.Before = &id
	}
	return p, nil
}

// FetchLimit é quantas linhas buscar: uma a mais revela se há próxima página.
func (p Page) FetchLimit() int32 { return int32(p.Limit + 1) }

// Next corta a linha extra e devolve o cursor da próxima página, se houver.
func Next[T any](p Page, rows []T, id func(T) uuid.UUID) ([]T, *string) {
	if len(rows) <= p.Limit {
		return rows, nil
	}
	rows = rows[:p.Limit]
	last := id(rows[len(rows)-1])
	c := base64.RawURLEncoding.EncodeToString(last[:])
	return rows, &c
}
