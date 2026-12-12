// Package memories cuida das memórias que o usuário vê e edita na tela:
// listar, buscar por significado, adicionar e excluir. O engine grava e
// busca as mesmas memórias pelas ferramentas memory_save e memory_search.
// Tudo sob RLS: só as memórias do próprio usuário, na própria organização.
package memories

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/runs"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/embeddings"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/httpx"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

var (
	ErrNotFound      = errors.New("memories: não encontrada")
	ErrAgentNotFound = errors.New("memories: agente não encontrado")
	ErrExists        = errors.New("memories: conteúdo já salvo")
	ErrUnavailable   = errors.New("memories: embeddings indisponíveis")
)

type ValidationError struct{ Fields []httpx.FieldError }

func (e *ValidationError) Error() string { return "memories: dados inválidos" }

const (
	maxContent = 8000
	maxQuery   = 500
)

// Embedder gera o vetor de um texto (embeddings.Client; falso nos testes).
type Embedder interface {
	Embed(ctx context.Context, text string) ([]float32, error)
	Model() string
}

type Service struct {
	pool *pgxpool.Pool
	emb  Embedder
	log  *slog.Logger
}

func NewService(pool *pgxpool.Pool, emb Embedder, log *slog.Logger) *Service {
	return &Service{pool: pool, emb: emb, log: log}
}

// Memory é uma memória com o score quando veio de uma busca.
type Memory struct {
	store.ListMemoriesRow
	Score *float32
}

// ContentHash deduplica por escopo com a mesma normalização do engine:
// espaços colapsados e minúsculas.
func ContentHash(content string) []byte {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.Join(strings.Fields(content), " "))))
	return sum[:]
}

// List pagina as memórias; com q, devolve as mais parecidas (até limit),
// sem cursor.
func (s *Service) List(ctx context.Context, p tenancy.Principal, agent *uuid.UUID, q *string, page httpx.Page) ([]Memory, *string, error) {
	if q != nil && strings.TrimSpace(*q) != "" {
		query := strings.TrimSpace(*q)
		if utf8.RuneCountInString(query) > maxQuery {
			return nil, nil, &ValidationError{Fields: []httpx.FieldError{{Field: "q", Message: fmt.Sprintf("no máximo %d caracteres", maxQuery)}}}
		}
		out, err := s.search(ctx, p, agent, query, page.Limit)
		return out, nil, err
	}
	var rows []store.ListMemoriesRow
	err := db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		var err error
		rows, err = store.New(tx).ListMemories(ctx, store.ListMemoriesParams{
			AgentID: agent, Before: page.Before, RowLimit: page.FetchLimit(),
		})
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	rows, next := httpx.Next(page, rows, func(r store.ListMemoriesRow) uuid.UUID { return r.ID })
	out := make([]Memory, len(rows))
	for i, r := range rows {
		out[i] = Memory{ListMemoriesRow: r}
	}
	return out, next, nil
}

func (s *Service) search(ctx context.Context, p tenancy.Principal, agent *uuid.UUID, query string, limit int) ([]Memory, error) {
	vec, err := s.emb.Embed(ctx, query)
	if err != nil {
		s.log.WarnContext(ctx, "embeddings indisponíveis na busca de memórias", slog.String("error", err.Error()))
		return nil, ErrUnavailable
	}
	var out []Memory
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		// O sqlc não conhece o tipo vector: SQL direto, ainda sob RLS. O
		// filtro de dono vem antes da similaridade.
		rows, err := tx.Query(ctx, `
			SELECT id, agent_id, type, content, source, confidence, sensitivity, expires_at, created_at,
			       (1 - (embedding <=> $1::vector))::real AS score
			FROM memories
			WHERE owner_user_id = $2 AND embedding IS NOT NULL
			  AND ($3::uuid IS NULL OR agent_id = $3::uuid)
			  AND (expires_at IS NULL OR expires_at > now())
			ORDER BY embedding <=> $1::vector
			LIMIT $4`, embeddings.Literal(vec), p.UserID, agent, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				m     Memory
				score float32
			)
			if err := rows.Scan(&m.ID, &m.AgentID, &m.Type, &m.Content, &m.Source, &m.Confidence,
				&m.Sensitivity, &m.ExpiresAt, &m.CreatedAt, &score); err != nil {
				return err
			}
			m.Score = &score
			out = append(out, m)
		}
		return rows.Err()
	})
	return out, err
}

// Create grava uma memória do usuário (source = user). O mesmo conteúdo no
// mesmo escopo devolve ErrExists.
func (s *Service) Create(ctx context.Context, p tenancy.Principal, in gen.MemoryInput) (Memory, error) {
	content := strings.TrimSpace(in.Content)
	sensitivity := store.MemorySensitivityInternal
	if in.Sensitivity != nil {
		sensitivity = store.MemorySensitivity(*in.Sensitivity)
	}
	var fields []httpx.FieldError
	switch {
	case content == "":
		fields = append(fields, httpx.FieldError{Field: "content", Message: "escreva o que o agente deve lembrar"})
	case utf8.RuneCountInString(content) > maxContent:
		fields = append(fields, httpx.FieldError{Field: "content", Message: fmt.Sprintf("no máximo %d caracteres", maxContent)})
	}
	switch sensitivity {
	case store.MemorySensitivityPublic, store.MemorySensitivityInternal, store.MemorySensitivityConfidential:
	default:
		fields = append(fields, httpx.FieldError{Field: "sensitivity", Message: "valor inválido"})
	}
	if in.ExpiresAt != nil && !in.ExpiresAt.After(time.Now()) {
		fields = append(fields, httpx.FieldError{Field: "expires_at", Message: "deve estar no futuro"})
	}
	if len(fields) > 0 {
		return Memory{}, &ValidationError{Fields: fields}
	}
	vec, err := s.emb.Embed(ctx, content)
	if err != nil {
		s.log.WarnContext(ctx, "embeddings indisponíveis ao salvar memória", slog.String("error", err.Error()))
		return Memory{}, ErrUnavailable
	}
	var out Memory
	err = db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if in.AgentId != nil {
			// O agente precisa ser do próprio usuário (RLS esconde os outros).
			ok, err := q.AgentExists(ctx, *in.AgentId)
			if err != nil {
				return err
			}
			if !ok {
				return ErrAgentNotFound
			}
		}
		row := tx.QueryRow(ctx, `
			INSERT INTO memories (organization_id, owner_user_id, agent_id, type, content, content_hash,
			                      embedding, embedding_model, source, confidence, sensitivity, expires_at)
			VALUES ($1, $2, $3, 'semantic', $4, $5, $6::vector, $7, 'user', 1, $8, $9)
			ON CONFLICT DO NOTHING
			RETURNING id, agent_id, type, content, source, confidence, sensitivity, expires_at, created_at`,
			p.OrganizationID, p.UserID, in.AgentId, content, ContentHash(content), embeddings.Literal(vec),
			s.emb.Model(), sensitivity, in.ExpiresAt)
		m := &out.ListMemoriesRow
		if err := row.Scan(&m.ID, &m.AgentID, &m.Type, &m.Content, &m.Source, &m.Confidence,
			&m.Sensitivity, &m.ExpiresAt, &m.CreatedAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrExists
			}
			return err
		}
		// Sem o conteúdo na auditoria: só a referência.
		meta := map[string]any{"source": "user"}
		if in.AgentId != nil {
			meta["agent_id"] = in.AgentId.String()
		}
		return runs.AuditResource(ctx, q, p.OrganizationID, &p.UserID, "memory.created", "memory", m.ID, meta)
	})
	return out, err
}

// Delete apaga a memória de vez.
func (s *Service) Delete(ctx context.Context, p tenancy.Principal, id uuid.UUID) error {
	return db.WithTenant(ctx, s.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		n, err := q.DeleteMemory(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return runs.AuditResource(ctx, q, p.OrganizationID, &p.UserID, "memory.deleted", "memory", id, nil)
	})
}
