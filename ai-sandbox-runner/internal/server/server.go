// Package server expõe a API interna do runner para o engine e a API.
// Não fica exposta fora da rede interna do compose e exige um token.
package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wandealves/nexora/ai-sandbox-runner/internal/docker"
	"github.com/wandealves/nexora/ai-sandbox-runner/internal/workspace"
)

// Executor roda comandos no sandbox (interface para os testes).
type Executor interface {
	Exec(ctx context.Context, req docker.ExecRequest) (docker.ExecResult, error)
	RuntimeName() string
}

type Server struct {
	token string
	ws    *workspace.Store
	exec  Executor
	slots chan struct{}
	log   *slog.Logger
}

func New(token string, ws *workspace.Store, exec Executor, maxConcurrent int, log *slog.Logger) *Server {
	return &Server{token: token, ws: ws, exec: exec, slots: make(chan struct{}, max(1, maxConcurrent)), log: log}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /v1/info", s.auth(s.info))
	mux.HandleFunc("GET /v1/workspaces/{org}/{agent}/files", s.auth(s.withWS(s.list)))
	mux.HandleFunc("GET /v1/workspaces/{org}/{agent}/files/content", s.auth(s.withWS(s.read)))
	mux.HandleFunc("PUT /v1/workspaces/{org}/{agent}/files/content", s.auth(s.withWS(s.write)))
	mux.HandleFunc("POST /v1/workspaces/{org}/{agent}/files/edit", s.auth(s.withWS(s.edit)))
	mux.HandleFunc("DELETE /v1/workspaces/{org}/{agent}/files", s.auth(s.withWS(s.remove)))
	mux.HandleFunc("POST /v1/workspaces/{org}/{agent}/exec", s.auth(s.execute))
	return mux
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "token inválido")
			return
		}
		next(w, r)
	}
}

type wsHandler func(w http.ResponseWriter, r *http.Request, ws *workspace.Workspace)

func (s *Server) withWS(next wsHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ws, err := s.ws.Open(r.PathValue("org"), r.PathValue("agent"))
		if err != nil {
			s.fail(w, err)
			return
		}
		defer ws.Close()
		next(w, r, ws)
	}
}

func (s *Server) info(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"runtime": s.exec.RuntimeName()})
}

func (s *Server) list(w http.ResponseWriter, r *http.Request, ws *workspace.Workspace) {
	q := r.URL.Query()
	entries, truncated, err := ws.List(q.Get("path"), q.Get("glob"), q.Get("recursive") == "1", q.Get("internal") == "1")
	if err != nil {
		s.fail(w, err)
		return
	}
	if entries == nil {
		entries = []workspace.Entry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "truncated": truncated})
}

func (s *Server) read(w http.ResponseWriter, r *http.Request, ws *workspace.Workspace) {
	q := r.URL.Query()
	limit, _ := strconv.ParseInt(q.Get("max"), 10, 64)
	data, truncated, err := ws.Read(q.Get("path"), limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Truncated", strconv.FormatBool(truncated))
	_, _ = w.Write(data)
}

func (s *Server) write(w http.ResponseWriter, r *http.Request, ws *workspace.Workspace) {
	q := r.URL.Query()
	data, err := io.ReadAll(io.LimitReader(r.Body, workspace.MaxFileBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_body", "corpo inválido")
		return
	}
	existed, err := ws.Write(q.Get("path"), data, workspace.WriteOptions{
		KeepHistory:   q.Get("history") == "1",
		AllowInternal: false,
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"existed": existed, "bytes": len(data)})
}

func (s *Server) edit(w http.ResponseWriter, r *http.Request, ws *workspace.Workspace) {
	var body struct {
		Path string `json:"path"`
		Old  string `json:"old"`
		New  string `json:"new"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2*workspace.MaxFileBytes)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_body", "corpo inválido")
		return
	}
	if err := ws.Edit(body.Path, body.Old, body.New); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request, ws *workspace.Workspace) {
	q := r.URL.Query()
	dest, err := ws.Delete(q.Get("path"), q.Get("internal") == "1")
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trash_path": dest})
}

type execBody struct {
	Command        string  `json:"command"`
	RunID          string  `json:"run_id"`
	TimeoutSeconds int     `json:"timeout_seconds"`
	Network        bool    `json:"network"`
	CPUs           float64 `json:"cpus"`
	MemoryMB       int     `json:"memory_mb"`
}

const maxCommandBytes = 16 << 10

func (s *Server) execute(w http.ResponseWriter, r *http.Request) {
	org, agent := r.PathValue("org"), r.PathValue("agent")
	var body execBody
	if err := json.NewDecoder(io.LimitReader(r.Body, maxCommandBytes*2)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_body", "corpo inválido")
		return
	}
	if strings.TrimSpace(body.Command) == "" || len(body.Command) > maxCommandBytes || strings.ContainsRune(body.Command, 0) {
		writeErr(w, http.StatusBadRequest, "bad_command", "comando vazio, longo demais ou inválido")
		return
	}
	// Garante que a pasta exista antes do mount (o subpath precisa existir).
	ws, err := s.ws.Open(org, agent)
	if err != nil {
		s.fail(w, err)
		return
	}
	_ = ws.Close()
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-r.Context().Done():
		return
	}
	res, err := s.exec.Exec(r.Context(), docker.ExecRequest{
		Org: org, Agent: agent, Run: body.RunID, Command: body.Command,
		Timeout: time.Duration(body.TimeoutSeconds) * time.Second, Network: body.Network,
		CPUs: body.CPUs, MemoryMB: body.MemoryMB,
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	type mapping struct {
		target error
		status int
		code   string
	}
	for _, m := range []mapping{
		{workspace.ErrNotFound, http.StatusNotFound, "not_found"},
		{workspace.ErrInvalidPath, http.StatusBadRequest, "invalid_path"},
		{workspace.ErrIsDir, http.StatusBadRequest, "is_dir"},
		{workspace.ErrNotDir, http.StatusBadRequest, "not_dir"},
		{workspace.ErrTooLarge, http.StatusRequestEntityTooLarge, "too_large"},
		{workspace.ErrInternal, http.StatusForbidden, "internal_reserved"},
		{workspace.ErrNoMatch, http.StatusUnprocessableEntity, "no_match"},
		{workspace.ErrManyMatches, http.StatusUnprocessableEntity, "many_matches"},
		{workspace.ErrBinary, http.StatusUnsupportedMediaType, "binary"},
		{docker.ErrImageMissing, http.StatusServiceUnavailable, "sandbox_image_missing"},
	} {
		if errors.Is(err, m.target) {
			writeErr(w, m.status, m.code, m.target.Error())
			return
		}
	}
	s.log.Error("falha no runner", "error", err)
	writeErr(w, http.StatusInternalServerError, "runner_error", "falha no sandbox")
}

func writeErr(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "message": message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
