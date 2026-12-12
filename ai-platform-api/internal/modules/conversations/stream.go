package conversations

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/wandealves/nexora/ai-platform-api/internal/modules/runs"
	"github.com/wandealves/nexora/ai-platform-api/internal/platform/tenancy"
)

const (
	pingEvery = 15 * time.Second
	// O XREAD bloqueia em fatias curtas para o handler notar logo que o
	// cliente saiu (o go-redis não interrompe a leitura ao cancelar o
	// contexto) e não segurar o desligamento da API.
	readBlock   = 2 * time.Second
	streamBatch = 100
)

// Formato do ID de entrada de um Redis Stream (ms-seq).
var streamIDRe = regexp.MustCompile(`^\d{1,20}-\d{1,20}$`)

// Stream abre o SSE da conversa. A conversa é conferida sob RLS antes; a
// chave do stream sai do ID já autorizado, então não há como ler eventos de
// outra conversa. Sem Last-Event-ID (ou com um inválido), só chegam eventos
// novos.
func (s *Service) Stream(ctx context.Context, p tenancy.Principal, id uuid.UUID, lastEventID *string) (io.ReadCloser, error) {
	if _, err := s.Get(ctx, p, id); err != nil {
		return nil, err
	}
	from := "$"
	if lastEventID != nil && streamIDRe.MatchString(strings.TrimSpace(*lastEventID)) {
		from = strings.TrimSpace(*lastEventID)
	}
	pr, pw := io.Pipe()
	go s.pump(ctx, runs.StreamKey(id), from, pw)
	return pr, nil
}

// pump lê o stream e escreve no formato SSE. Termina quando o cliente sai
// (a escrita no pipe falha) ou o contexto da requisição acaba.
func (s *Service) pump(ctx context.Context, key, from string, w *io.PipeWriter) {
	err := s.pumpLoop(ctx, key, from, w)
	_ = w.CloseWithError(err)
}

func (s *Service) pumpLoop(ctx context.Context, key, from string, w io.Writer) error {
	// Abre o stream na hora: o navegador sabe que está conectado e o
	// proxy não espera o primeiro evento para repassar os headers.
	if _, err := io.WriteString(w, ": connected\n\n"); err != nil {
		return err
	}
	last, wrote := from, time.Now()
	for ctx.Err() == nil {
		res, err := s.rdb.XRead(ctx, &redis.XReadArgs{
			Streams: []string{key, last}, Count: streamBatch, Block: readBlock,
		}).Result()
		switch {
		case errors.Is(err, redis.Nil):
			if time.Since(wrote) >= pingEvery {
				if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
					return err
				}
				wrote = time.Now()
			}
			continue
		case err != nil:
			if ctx.Err() != nil {
				return nil
			}
			s.log.WarnContext(ctx, "stream de eventos", slog.String("error", err.Error()))
			return err
		}
		for _, st := range res {
			for _, msg := range st.Messages {
				last = msg.ID
				typ, _ := msg.Values["type"].(string)
				data, _ := msg.Values["event"].(string)
				if typ == "" || data == "" || strings.ContainsAny(typ, "\r\n") {
					continue
				}
				// O JSON do envelope não tem quebras de linha cruas.
				data = strings.ReplaceAll(data, "\n", "\\n")
				if _, err := fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", msg.ID, typ, data); err != nil {
					return err
				}
				wrote = time.Now()
			}
		}
	}
	return nil
}
