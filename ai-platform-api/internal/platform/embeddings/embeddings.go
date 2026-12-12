// Package embeddings gera vetores de texto com o modelo de embeddings da
// plataforma (Ollama /api/embed, bge-m3, 1024 dimensões), o mesmo do engine.
// O host vem da configuração e é confiável; não passa pela regra de egress
// dos provedores dos usuários.
package embeddings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Dimensions é a dimensão da coluna memories.embedding.
const Dimensions = 1024

// ErrUnavailable: serviço fora do ar, modelo ausente ou resposta inválida.
var ErrUnavailable = errors.New("embeddings: indisponível")

type Client struct {
	url   string
	model string
	http  *http.Client
}

func New(baseURL, model string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{url: strings.TrimRight(baseURL, "/") + "/api/embed", model: model, http: hc}
}

func (c *Client) Model() string { return c.model }

// Embed devolve o vetor de um texto, conferindo dimensão e valores.
func (c *Client) Embed(ctx context.Context, text string) ([]float32, error) {
	body, err := json.Marshal(map[string]any{"model": c.model, "input": text})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	}
	var out struct {
		Embeddings [][]float64 `json:"embeddings"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("%w: resposta inválida", ErrUnavailable)
	}
	if len(out.Embeddings) != 1 || len(out.Embeddings[0]) != Dimensions {
		return nil, fmt.Errorf("%w: dimensão inesperada", ErrUnavailable)
	}
	vec := make([]float32, Dimensions)
	for i, v := range out.Embeddings[0] {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("%w: valor inválido", ErrUnavailable)
		}
		vec[i] = float32(v)
	}
	return vec, nil
}

// Literal formata o vetor no texto aceito pelo pgvector ('[1,2,3]').
func Literal(vec []float32) string {
	var b strings.Builder
	b.Grow(len(vec) * 10)
	b.WriteByte('[')
	for i, v := range vec {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(v), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}
