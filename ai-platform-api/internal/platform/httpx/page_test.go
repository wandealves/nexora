package httpx

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestPage(t *testing.T) {
	p, err := ParsePage(nil, nil)
	if err != nil || p.Limit != DefaultPageLimit || p.Before != nil || p.FetchLimit() != DefaultPageLimit+1 {
		t.Fatalf("padrão: %+v, %v", p, err)
	}
	for _, l := range []int{0, -1, MaxPageLimit + 1} {
		if _, err := ParsePage(&l, nil); !errors.Is(err, ErrInvalidLimit) {
			t.Errorf("limit %d: erro = %v", l, err)
		}
	}
	for _, c := range []string{"não-base64!", "YWJj"} {
		if _, err := ParsePage(nil, &c); !errors.Is(err, ErrInvalidCursor) {
			t.Errorf("cursor %q: erro = %v", c, err)
		}
	}

	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	two := 2
	p, _ = ParsePage(&two, nil)
	rows, next := Next(p, ids, func(u uuid.UUID) uuid.UUID { return u })
	if len(rows) != 2 || next == nil {
		t.Fatalf("Next: %d linhas, cursor %v", len(rows), next)
	}
	p2, err := ParsePage(&two, next)
	if err != nil || *p2.Before != ids[1] {
		t.Fatalf("cursor não volta ao último id: %v, %v", p2.Before, err)
	}
	if _, next := Next(p, ids[:2], func(u uuid.UUID) uuid.UUID { return u }); next != nil {
		t.Error("última página não deveria ter cursor")
	}
}
