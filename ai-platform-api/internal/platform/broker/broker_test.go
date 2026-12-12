package broker_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/wandealves/nexora/ai-platform-api/internal/platform/broker"
)

func TestPublishIsConfirmedAndPersistent(t *testing.T) {
	url := os.Getenv("TEST_RABBITMQ_URL")
	if url == "" {
		t.Skip("TEST_RABBITMQ_URL não definido; teste do broker pulado")
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	name := "test.commands." + hex.EncodeToString(b)
	pub := broker.NewPublisher(url, broker.WithNames(name, name))
	t.Cleanup(func() { _ = pub.Close() })

	ctx := context.Background()
	if err := pub.Ready(); err != nil {
		t.Fatal(err)
	}
	// Publicar antes de existir consumidor: a fila já foi declarada pelo Go,
	// então a mensagem fica guardada até o engine subir.
	if err := pub.Publish(ctx, broker.RouteRunStart, "cmd-1", []byte(`{"type":"run.start"}`)); err != nil {
		t.Fatal(err)
	}

	conn, err := amqp.Dial(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = ch.QueueDelete(name, false, false, false)
		_ = ch.ExchangeDelete(name, false, false)
	})
	var msg amqp.Delivery
	var ok bool
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if msg, ok, err = ch.Get(name, true); err != nil || ok {
			break
		}
	}
	if err != nil || !ok {
		t.Fatalf("mensagem não chegou à fila: ok=%v err=%v", ok, err)
	}
	if string(msg.Body) != `{"type":"run.start"}` || msg.MessageId != "cmd-1" || msg.DeliveryMode != amqp.Persistent {
		t.Fatalf("mensagem: %+v", msg)
	}

	// Depois de a conexão cair, a próxima publicação reconecta.
	_ = pub.Close()
	if err := pub.Publish(ctx, broker.RouteRunStart, "cmd-2", []byte(`{}`)); err != nil {
		t.Fatalf("reconexão: %v", err)
	}
}
