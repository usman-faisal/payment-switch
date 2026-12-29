package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/usman-faisal/payment-switch/internal/payment"
	"github.com/usman-faisal/payment-switch/internal/platform"
	"github.com/usman-faisal/payment-switch/internal/webhook"
)

var attempts = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "webhook_attempts_total", Help: "Webhook delivery attempts by outcome.",
}, []string{"result"})

func main() {
	platform.Main("notifier", run)
}

func run(ctx context.Context) error {
	delays, err := parseDelays(platform.Env("WEBHOOK_RETRY_DELAYS", "1s,5s,30s"))
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, platform.Env("DATABASE_URL", ""))
	if err != nil {
		return err
	}
	defer pool.Close()

	connection, err := amqp.Dial(platform.Env("AMQP_URL", ""))
	if err != nil {
		return err
	}
	defer connection.Close()
	lost := connection.NotifyClose(make(chan *amqp.Error, 1))
	publishing, err := connection.Channel()
	if err != nil {
		return err
	}
	if err := webhook.Declare(publishing, delays); err != nil {
		return err
	}
	publisher, err := webhook.NewPublisher(publishing)
	if err != nil {
		return err
	}
	consuming, err := connection.Channel()
	if err != nil {
		return err
	}
	const workers = 16
	if err := consuming.Qos(workers, 0, false); err != nil {
		return err
	}
	deliveries, err := consuming.Consume(webhook.Queue, "", false, false, false, false, nil)
	if err != nil {
		return err
	}

	d := deliverer{
		pool: pool, publisher: publisher, delays: delays,
		client: &http.Client{Timeout: 5 * time.Second},
		tracer: otel.Tracer("notifier"),
	}
	for range workers {
		go d.work(ctx, deliveries)
	}
	go func() { _ = platform.Metrics(ctx) }()

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		if reason := <-lost; reason != nil {
			cancel(reason)
		}
	}()
	err = platform.Consume(ctx, "notifier", func(ctx context.Context, message kafka.Message) error {
		carrier := propagation.MapCarrier{}
		otel.GetTextMapPropagator().Inject(ctx, carrier)
		return publisher.Publish(ctx, webhook.Queue, amqp.Publishing{
			ContentType: "application/json",
			MessageId:   platform.Header(message, "id"),
			Type:        platform.Header(message, "type"),
			Headers:     amqp.Table{"traceparent": carrier.Get("traceparent"), "attempt": int32(1)},
			Body:        message.Value,
		})
	})
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}

type deliverer struct {
	pool      *pgxpool.Pool
	publisher *webhook.Publisher
	delays    []time.Duration
	client    *http.Client
	tracer    trace.Tracer
}

func (d deliverer) work(ctx context.Context, deliveries <-chan amqp.Delivery) {
	for delivery := range deliveries {
		if err := d.handle(ctx, delivery); err != nil {
			slog.Error("webhook returned to the queue", "event", delivery.MessageId, "error", err)
			_ = delivery.Nack(false, true)
			continue
		}
		_ = delivery.Ack(false)
	}
}

func (d deliverer) handle(ctx context.Context, delivery amqp.Delivery) error {
	attempt, _ := delivery.Headers["attempt"].(int32)
	parent, _ := delivery.Headers["traceparent"].(string)
	ctx = otel.GetTextMapPropagator().Extract(ctx, propagation.MapCarrier{"traceparent": parent})
	ctx, span := d.tracer.Start(ctx, "deliver webhook", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.Int("webhook.attempt", int(attempt))))
	defer span.End()

	err := d.deliver(ctx, delivery)
	if err == nil {
		attempts.WithLabelValues("delivered").Inc()
		return nil
	}
	span.RecordError(err)
	next := webhook.NextQueue(int(attempt), d.delays)
	slog.Warn("webhook failed", "event", delivery.MessageId, "attempt", attempt, "next", next, "error", err)
	if next == webhook.DeadQueue {
		attempts.WithLabelValues("dead").Inc()
	} else {
		attempts.WithLabelValues("retried").Inc()
	}
	return d.publisher.Publish(ctx, next, amqp.Publishing{
		ContentType: delivery.ContentType,
		MessageId:   delivery.MessageId,
		Type:        delivery.Type,
		Headers:     amqp.Table{"traceparent": parent, "attempt": attempt + 1, "error": err.Error()},
		Body:        delivery.Body,
	})
}

func (d deliverer) deliver(ctx context.Context, delivery amqp.Delivery) error {
	var p payment.Payment
	if err := json.Unmarshal(delivery.Body, &p); err != nil {
		return err
	}
	var url, secret string
	err := d.pool.QueryRow(ctx, `select webhook_url, webhook_secret from payments.merchants where id = $1`,
		p.MerchantID).Scan(&url, &secret)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"id": delivery.MessageId, "type": delivery.Type, "data": p})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Webhook-Signature", webhook.Sign(secret, time.Now(), body))
	response, err := d.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("merchant answered %d", response.StatusCode)
	}
	return nil
}

func parseDelays(value string) ([]time.Duration, error) {
	var delays []time.Duration
	for _, part := range strings.Split(value, ",") {
		delay, err := time.ParseDuration(part)
		if err != nil {
			return nil, err
		}
		delays = append(delays, delay)
	}
	return delays, nil
}
