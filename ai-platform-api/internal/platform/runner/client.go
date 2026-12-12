// Package runner fala com o sandbox-runner (serviço interno que guarda os
// arquivos de cada agente e roda os comandos no sandbox). A API usa só as
// operações de arquivo, para a tela Arquivos; quem executa comandos é o
// engine.
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
)

// MaxFileBytes é o limite do runner por arquivo.
const MaxFileBytes = 10 << 20

var (
	ErrNotFound    = errors.New("runner: não encontrado")
	ErrInvalidPath = errors.New("runner: caminho inválido")
	ErrTooLarge    = errors.New("runner: arquivo grande demais")
	ErrUnavailable = errors.New("runner: indisponível")
)

// Error é um erro devolvido pelo runner (código estável e mensagem segura).
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("runner: %d %s", e.Status, e.Code) }

func (e *Error) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.Status == http.StatusNotFound
	case ErrInvalidPath:
		return e.Status == http.StatusBadRequest || e.Status == http.StatusForbidden ||
			e.Status == http.StatusUnsupportedMediaType || e.Status == http.StatusUnprocessableEntity
	case ErrTooLarge:
		return e.Status == http.StatusRequestEntityTooLarge
	case ErrUnavailable:
		return e.Status >= 500
	}
	return false
}

type Client struct {
	base  string
	token string
	http  *http.Client
}

func New(baseURL, token string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{base: baseURL, token: token, http: hc}
}

// Entry é um item de uma pasta.
type Entry struct {
	Path     string    `json:"path"`
	Type     string    `json:"type"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

func (c *Client) path(org, agent uuid.UUID, suffix string) string {
	return fmt.Sprintf("%s/v1/workspaces/%s/%s%s", c.base, org, agent, suffix)
}

func (c *Client) do(ctx context.Context, method, u string, body io.Reader, ctype string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
		return nil, &Error{Status: resp.StatusCode, Code: e.Code, Message: e.Message}
	}
	return resp, nil
}

// List lista uma pasta do workspace do agente.
func (c *Client) List(ctx context.Context, org, agent uuid.UUID, dir string, recursive, internal bool) ([]Entry, bool, error) {
	q := url.Values{"path": {dir}}
	if recursive {
		q.Set("recursive", "1")
	}
	if internal {
		q.Set("internal", "1")
	}
	resp, err := c.do(ctx, http.MethodGet, c.path(org, agent, "/files?"+q.Encode()), nil, "")
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	var out struct {
		Entries   []Entry `json:"entries"`
		Truncated bool    `json:"truncated"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, false, err
	}
	return out.Entries, out.Truncated, nil
}

// Read devolve o conteúdo do arquivo; feche o ReadCloser.
func (c *Client) Read(ctx context.Context, org, agent uuid.UUID, p string) (io.ReadCloser, int64, error) {
	q := url.Values{"path": {p}}
	resp, err := c.do(ctx, http.MethodGet, c.path(org, agent, "/files/content?"+q.Encode()), nil, "")
	if err != nil {
		return nil, 0, err
	}
	return resp.Body, resp.ContentLength, nil
}

// Write cria ou substitui o arquivo, guardando a versão anterior.
func (c *Client) Write(ctx context.Context, org, agent uuid.UUID, p string, data []byte) (bool, error) {
	if len(data) > MaxFileBytes {
		return false, ErrTooLarge
	}
	q := url.Values{"path": {p}, "history": {"1"}}
	resp, err := c.do(ctx, http.MethodPut, c.path(org, agent, "/files/content?"+q.Encode()), bytes.NewReader(data), "application/octet-stream")
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var out struct {
		Existed bool `json:"existed"`
	}
	return out.Existed, json.NewDecoder(resp.Body).Decode(&out)
}

// Delete move para a lixeira do workspace.
func (c *Client) Delete(ctx context.Context, org, agent uuid.UUID, p string) error {
	q := url.Values{"path": {p}}
	resp, err := c.do(ctx, http.MethodDelete, c.path(org, agent, "/files?"+q.Encode()), nil, "")
	if err != nil {
		return err
	}
	return resp.Body.Close()
}
