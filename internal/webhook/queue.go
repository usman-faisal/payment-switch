package webhook

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	Queue     = "webhooks"
	DeadQueue = "webhooks.dead"
)

type Publisher struct {
	mu      sync.Mutex
	channel *amqp.Channel
}

func Declare(channel *amqp.Channel, delays []time.Duration) error {
	quorum := amqp.Table{"x-queue-type": "quorum"}
	for _, name := range []string{Queue, DeadQueue} {
		if _, err := channel.QueueDeclare(name, true, false, false, false, quorum); err != nil {
			return err
		}
	}
	for _, delay := range delays {
		_, err := channel.QueueDeclare(RetryQueue(delay), true, false, false, false, amqp.Table{
			"x-queue-type":              "quorum",
			"x-message-ttl":             delay.Milliseconds(),
			"x-dead-letter-exchange":    "",
			"x-dead-letter-routing-key": Queue,
			"x-dead-letter-strategy":    "at-least-once",
			"x-overflow":                "reject-publish",
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func RetryQueue(delay time.Duration) string {
	return fmt.Sprintf("%s.retry.%s", Queue, delay)
}

func NextQueue(attempt int, delays []time.Duration) string {
	if attempt > len(delays) {
		return DeadQueue
	}
	return RetryQueue(delays[attempt-1])
}

func NewPublisher(channel *amqp.Channel) (*Publisher, error) {
	return &Publisher{channel: channel}, channel.Confirm(false)
}

func (p *Publisher) Publish(ctx context.Context, queue string, message amqp.Publishing) error {
	message.DeliveryMode = amqp.Persistent
	p.mu.Lock()
	confirmation, err := p.channel.PublishWithDeferredConfirmWithContext(ctx, "", queue, true, false, message)
	p.mu.Unlock()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	acknowledged, err := confirmation.WaitContext(ctx)
	if err != nil {
		return err
	}
	if !acknowledged {
		return errors.New("webhook: broker refused the message")
	}
	return nil
}
