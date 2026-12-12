// Package problem monta as respostas problem+json (RFC 9457) dos handlers
// a partir dos tipos gerados do OpenAPI.
package problem

import (
	"errors"
	"net/http"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
)

// New cria um problem com código estável; detail vazio é omitido.
func New(status int, code, detail string) gen.Problem {
	p := gen.Problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Code: code}
	if detail != "" {
		p.Detail = &detail
	}
	return p
}

// Validation é o 400 com os erros por campo.
func Validation(fields []httpx.FieldError) gen.Problem {
	p := New(http.StatusBadRequest, "validation_failed", "Verifique os campos informados.")
	out := make([]gen.FieldError, len(fields))
	for i, f := range fields {
		out[i] = gen.FieldError{Field: f.Field, Message: f.Message}
	}
	p.Errors = &out
	return p
}

func NotFound(code string) gen.NotFoundApplicationProblemPlusJSONResponse {
	return gen.NotFoundApplicationProblemPlusJSONResponse(New(http.StatusNotFound, code, ""))
}

func Conflict(code, detail string) gen.ConflictApplicationProblemPlusJSONResponse {
	return gen.ConflictApplicationProblemPlusJSONResponse(New(http.StatusConflict, code, detail))
}

func BadRequest(p gen.Problem) gen.BadRequestApplicationProblemPlusJSONResponse {
	return gen.BadRequestApplicationProblemPlusJSONResponse(p)
}

// Page interpreta limit e cursor; devolve um problem 400 se forem inválidos.
func Page(limit *int, cursor *string) (httpx.Page, *gen.Problem) {
	page, err := httpx.ParsePage(limit, cursor)
	switch {
	case errors.Is(err, httpx.ErrInvalidLimit):
		p := New(http.StatusBadRequest, "invalid_limit", "limit deve estar entre 1 e 100.")
		return page, &p
	case err != nil:
		p := New(http.StatusBadRequest, "invalid_cursor", "")
		return page, &p
	}
	return page, nil
}
