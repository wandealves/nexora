package runs

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	streamMaxLen = 1000
	streamTTL    = time.Hour
	// CancelFlagTTL cobre o prazo máximo de um Run.
	CancelFlagTTL = 2 * time.Hour
)

// StreamKey é o Redis Stream de eventos de uma conversa (spec do engine,
// seção 4.3). O SSE lê daqui; o engine e o Go escrevem.
func StreamKey(conversation uuid.UUID) string { return "conv:" + conversation.String() + ":events" }

// CancelKey é a flag que o engine consulta durante o Run.
func CancelKey(run uuid.UUID) string { return "cancel:" + run.String() }

// Event é o envelope da seção 4.4 da spec do engine.
type Event struct {
	EventID    uuid.UUID      `json:"event_id"`
	Type       string         `json:"type"`
	RunID      uuid.UUID      `json:"run_id"`
	Seq        int64          `json:"seq"`
	OccurredAt time.Time      `json:"occurred_at"`
	Data       map[string]any `json:"data"`
}

// Events publica, pelo lado do Go, as mudanças de status que ele mesmo faz
// (cancelar Run na fila, prazo vencido), para o navegador saber sem recarregar.
type Events struct{ rdb *redis.Client }

func NewEvents(rdb *redis.Client) *Events { return &Events{rdb: rdb} }

func (e *Events) Publish(ctx context.Context, conversation, run uuid.UUID, typ string, data map[string]any) error {
	seqKey := "run:" + run.String() + ":seq"
	seq, err := e.rdb.Incr(ctx, seqKey).Result()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(Event{
		EventID: uuid.New(), Type: typ, RunID: run, Seq: seq, OccurredAt: time.Now().UTC(), Data: data,
	})
	if err != nil {
		return err
	}
	key := StreamKey(conversation)
	pipe := e.rdb.Pipeline()
	pipe.Expire(ctx, seqKey, streamTTL)
	pipe.XAdd(ctx, &redis.XAddArgs{
		Stream: key, MaxLen: streamMaxLen, Approx: true,
		Values: map[string]any{"type": typ, "event": string(raw)},
	})
	pipe.Expire(ctx, key, streamTTL)
	_, err = pipe.Exec(ctx)
	return err
}

// StatusChanged é o evento run.status_changed.
func StatusChanged(status, errorCode string) map[string]any {
	d := map[string]any{"status": status}
	if errorCode != "" {
		d["error_code"] = errorCode
	}
	return d
}
