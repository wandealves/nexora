// Package broker publica comandos para o Agent Engine no RabbitMQ
// (exchange engine.commands, seção 4.1 da spec do engine).
//
// Cada publicação espera a confirmação do broker (publisher confirms): se
// ela não chega, o chamador trata como falha e o dispatcher tenta de novo.
// A conexão é refeita sob demanda depois de uma queda.
package broker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	Exchange       = "engine.commands"
	Queue          = "engine.commands"
	RouteRunStart  = "run.start"
	publishTimeout = 5 * time.Second
)

// Publisher publica mensagens persistentes com confirmação.
type Publisher struct {
	url      string
	exchange string
	queue    string

	mu   sync.Mutex
	conn *amqp.Connection
	ch   *amqp.Channel
}

// Option ajusta nomes (os testes usam exchange e fila próprios).
type Option func(*Publisher)

func WithNames(exchange, queue string) Option {
	return func(p *Publisher) { p.exchange, p.queue = exchange, queue }
}

func NewPublisher(url string, opts ...Option) *Publisher {
	p := &Publisher{url: url, exchange: Exchange, queue: Queue}
	for _, o := range opts {
		o(p)
	}
	return p
}

// Publish envia body com a routing key e espera a confirmação do broker.
func (p *Publisher) Publish(ctx context.Context, routingKey, messageID string, body []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()

	if err := p.ensure(); err != nil {
		return err
	}
	conf, err := p.ch.PublishWithDeferredConfirmWithContext(ctx, p.exchange, routingKey, false, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		MessageId:    messageID,
		Timestamp:    time.Now(),
		Body:         body,
	})
	if err != nil {
		p.reset()
		return fmt.Errorf("broker: publicar: %w", err)
	}
	ok, err := conf.WaitContext(ctx)
	if err != nil {
		p.reset()
		return fmt.Errorf("broker: confirmação: %w", err)
	}
	if !ok {
		return errors.New("broker: mensagem recusada pelo broker")
	}
	return nil
}

// Ready informa se dá para conectar (readiness).
func (p *Publisher) Ready() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ensure()
}

func (p *Publisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn == nil {
		return nil
	}
	err := p.conn.Close()
	p.conn, p.ch = nil, nil
	return err
}

// ensure abre conexão e canal em modo confirm e declara exchange, fila e
// binding. A fila é declarada também aqui (com os mesmos argumentos do
// engine) para que comandos publicados antes de o engine subir não se percam.
func (p *Publisher) ensure() error {
	if p.conn != nil && !p.conn.IsClosed() && p.ch != nil && !p.ch.IsClosed() {
		return nil
	}
	p.reset()
	conn, err := amqp.DialConfig(p.url, amqp.Config{Dial: amqp.DefaultDial(5 * time.Second)})
	if err != nil {
		return fmt.Errorf("broker: conectar: %w", err)
	}
	ch, err := conn.Channel()
	if err == nil {
		err = ch.Confirm(false)
	}
	if err == nil {
		err = ch.ExchangeDeclare(p.exchange, amqp.ExchangeDirect, true, false, false, false, nil)
	}
	if err == nil {
		_, err = ch.QueueDeclare(p.queue, true, false, false, false, nil)
	}
	if err == nil {
		err = ch.QueueBind(p.queue, RouteRunStart, p.exchange, false, nil)
	}
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("broker: preparar canal: %w", err)
	}
	p.conn, p.ch = conn, ch
	return nil
}

func (p *Publisher) reset() {
	if p.conn != nil {
		_ = p.conn.Close()
	}
	p.conn, p.ch = nil, nil
}
