// Package agentfiles é a tela Arquivos: navegar, baixar, enviar e excluir
// arquivos do workspace de um agente. Os arquivos ficam no sandbox-runner;
// aqui só se confere, pelo RLS, que o agente é do usuário antes de repassar.
package agentfiles

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wandealves/nexora/ai-platform-api/internal/api/gen"
	"github.com/wandealves/nexora/ai-platform-api/internal/api/problem"
	"github.com/wandealves/nexora/ai-platform-api/internal/modules/runs"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/db"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/runner"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
	"github.com/wandealves/nexora/ai-platform-api/internal/store"
)

// Files é o que o módulo usa do runner (interface para os testes).
type Files interface {
	List(ctx context.Context, org, agent uuid.UUID, dir string, recursive, internal bool) ([]runner.Entry, bool, error)
	Read(ctx context.Context, org, agent uuid.UUID, p string) (io.ReadCloser, int64, error)
	Write(ctx context.Context, org, agent uuid.UUID, p string, data []byte) (bool, error)
	Delete(ctx context.Context, org, agent uuid.UUID, p string) error
}

var errAgentNotFound = errors.New("agentfiles: agente não encontrado")

type Handlers struct {
	pool  *pgxpool.Pool
	files Files
	log   *slog.Logger
}

func NewHandlers(pool *pgxpool.Pool, files Files, log *slog.Logger) *Handlers {
	return &Handlers{pool: pool, files: files, log: log}
}

var unavailable = problem.New(http.StatusServiceUnavailable, "sandbox_unavailable",
	"O serviço de arquivos dos agentes está indisponível. Tente de novo em instantes.")

// agent confere que o agente existe para este usuário (RLS) e, se audit não
// for vazio, grava o evento na mesma transação.
func (h *Handlers) agent(ctx context.Context, id uuid.UUID, audit string, meta map[string]any) (tenancy.Principal, error) {
	p, err := tenancy.FromContext(ctx)
	if err != nil {
		return p, err
	}
	err = db.WithTenant(ctx, h.pool, p, func(tx pgx.Tx) error {
		q := store.New(tx)
		if _, err := q.GetAgent(ctx, id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errAgentNotFound
			}
			return err
		}
		if audit == "" {
			return nil
		}
		return runs.AuditResource(ctx, q, p.OrganizationID, &p.UserID, audit, "agent", id, meta)
	})
	return p, err
}

type kind int

const (
	kindOK kind = iota
	kindBad
	kindNotFound
	kindTooLarge
	kindUnavailable
	kindOther
)

func classify(err error) (kind, gen.Problem) {
	var rerr *runner.Error
	switch {
	case err == nil:
		return kindOK, gen.Problem{}
	case errors.Is(err, errAgentNotFound):
		return kindNotFound, problem.New(http.StatusNotFound, "agent_not_found", "")
	case errors.Is(err, runner.ErrNotFound):
		return kindNotFound, problem.New(http.StatusNotFound, "file_not_found", "Arquivo ou pasta não encontrado.")
	case errors.Is(err, runner.ErrTooLarge):
		return kindTooLarge, problem.New(http.StatusRequestEntityTooLarge, "file_too_large", "O arquivo passa de 10 MB.")
	case errors.Is(err, runner.ErrInvalidPath):
		msg := "Caminho inválido."
		if errors.As(err, &rerr) && rerr.Message != "" {
			msg = rerr.Message
		}
		code := "invalid_path"
		if rerr != nil && rerr.Code != "" {
			code = rerr.Code
		}
		return kindBad, problem.New(http.StatusBadRequest, code, msg)
	case errors.Is(err, runner.ErrUnavailable):
		return kindUnavailable, unavailable
	default:
		return kindOther, gen.Problem{}
	}
}

func (h *Handlers) ListAgentFiles(ctx context.Context, req gen.ListAgentFilesRequestObject) (gen.ListAgentFilesResponseObject, error) {
	p, err := h.agent(ctx, req.Id, "", nil)
	var entries []runner.Entry
	var truncated bool
	if err == nil {
		dir := ""
		if req.Params.Path != nil {
			dir = *req.Params.Path
		}
		entries, truncated, err = h.files.List(ctx, p.OrganizationID, req.Id, dir,
			req.Params.Recursive != nil && *req.Params.Recursive, req.Params.Internal != nil && *req.Params.Internal)
	}
	switch k, prob := classify(err); k {
	case kindOK:
		out := make([]gen.AgentFile, len(entries))
		for i, e := range entries {
			out[i] = gen.AgentFile{Path: e.Path, Type: gen.AgentFileType(e.Type), Size: e.Size, Modified: e.Modified}
		}
		return gen.ListAgentFiles200JSONResponse{Entries: out, Truncated: truncated}, nil
	case kindNotFound:
		return gen.ListAgentFiles404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(prob)}, nil
	case kindBad, kindTooLarge:
		return gen.ListAgentFiles400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(prob)}, nil
	case kindUnavailable:
		return gen.ListAgentFiles503ApplicationProblemPlusJSONResponse{ServiceUnavailableApplicationProblemPlusJSONResponse: gen.ServiceUnavailableApplicationProblemPlusJSONResponse(prob)}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) DownloadAgentFile(ctx context.Context, req gen.DownloadAgentFileRequestObject) (gen.DownloadAgentFileResponseObject, error) {
	p, err := h.agent(ctx, req.Id, "", nil)
	var data []byte
	if err == nil {
		var rc io.ReadCloser
		rc, _, err = h.files.Read(ctx, p.OrganizationID, req.Id, req.Params.Path)
		if err == nil {
			data, err = io.ReadAll(io.LimitReader(rc, runner.MaxFileBytes+1))
			_ = rc.Close()
		}
	}
	switch k, prob := classify(err); k {
	case kindOK:
		return gen.DownloadAgentFile200ApplicationoctetStreamResponse{Body: bytes.NewReader(data), ContentLength: int64(len(data))}, nil
	case kindNotFound:
		return gen.DownloadAgentFile404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(prob)}, nil
	case kindBad, kindTooLarge:
		return gen.DownloadAgentFile400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(prob)}, nil
	case kindUnavailable:
		return gen.DownloadAgentFile503ApplicationProblemPlusJSONResponse{ServiceUnavailableApplicationProblemPlusJSONResponse: gen.ServiceUnavailableApplicationProblemPlusJSONResponse(prob)}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) UploadAgentFile(ctx context.Context, req gen.UploadAgentFileRequestObject) (gen.UploadAgentFileResponseObject, error) {
	data, err := io.ReadAll(io.LimitReader(req.Body, runner.MaxFileBytes+1))
	if err != nil {
		return gen.UploadAgentFile400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(
			problem.New(http.StatusBadRequest, "invalid_body", "Não foi possível ler o arquivo."))}, nil
	}
	var existed bool
	if len(data) > runner.MaxFileBytes {
		err = runner.ErrTooLarge
	} else {
		var p tenancy.Principal
		p, err = h.agent(ctx, req.Id, "", nil)
		if err == nil {
			existed, err = h.files.Write(ctx, p.OrganizationID, req.Id, req.Params.Path, data)
		}
		if err == nil {
			// Auditoria depois de gravar: registra o que de fato aconteceu.
			_, err = h.agent(ctx, req.Id, "agent_file.uploaded",
				map[string]any{"path": req.Params.Path, "bytes": len(data), "replaced": existed})
		}
	}
	switch k, prob := classify(err); k {
	case kindOK:
		return gen.UploadAgentFile200JSONResponse{Existed: existed, Bytes: len(data)}, nil
	case kindNotFound:
		return gen.UploadAgentFile404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(prob)}, nil
	case kindTooLarge:
		return gen.UploadAgentFile413ApplicationProblemPlusJSONResponse(prob), nil
	case kindBad:
		return gen.UploadAgentFile400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(prob)}, nil
	case kindUnavailable:
		return gen.UploadAgentFile503ApplicationProblemPlusJSONResponse{ServiceUnavailableApplicationProblemPlusJSONResponse: gen.ServiceUnavailableApplicationProblemPlusJSONResponse(prob)}, nil
	default:
		return nil, err
	}
}

func (h *Handlers) DeleteAgentFile(ctx context.Context, req gen.DeleteAgentFileRequestObject) (gen.DeleteAgentFileResponseObject, error) {
	p, err := h.agent(ctx, req.Id, "", nil)
	if err == nil {
		err = h.files.Delete(ctx, p.OrganizationID, req.Id, req.Params.Path)
	}
	if err == nil {
		_, err = h.agent(ctx, req.Id, "agent_file.deleted", map[string]any{"path": req.Params.Path})
	}
	switch k, prob := classify(err); k {
	case kindOK:
		return gen.DeleteAgentFile204Response{}, nil
	case kindNotFound:
		return gen.DeleteAgentFile404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(prob)}, nil
	case kindBad, kindTooLarge:
		return gen.DeleteAgentFile400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: problem.BadRequest(prob)}, nil
	case kindUnavailable:
		return gen.DeleteAgentFile503ApplicationProblemPlusJSONResponse{ServiceUnavailableApplicationProblemPlusJSONResponse: gen.ServiceUnavailableApplicationProblemPlusJSONResponse(prob)}, nil
	default:
		return nil, err
	}
}
