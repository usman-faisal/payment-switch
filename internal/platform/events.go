package platform

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const PaymentTopic = "payment.events"

func Header(message kafka.Message, name string) string {
	for _, h := range message.Headers {
		if h.Key == name {
			return strings.Trim(string(h.Value), `"`)
		}
	}
	return ""
}

type Handler func(context.Context, kafka.Message) error

func Consume(ctx context.Context, group string, handle Handler) error {
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:               strings.Split(Env("KAFKA_BROKERS", "localhost:9092"), ","),
		GroupID:               group,
		Topic:                 PaymentTopic,
		StartOffset:           kafka.FirstOffset,
		MaxWait:               250 * time.Millisecond,
		CommitInterval:        500 * time.Millisecond,
		WatchPartitionChanges: true,
	})
	defer reader.Close()
	c := consumer{group: group, reader: reader, handle: handle, tracer: otel.Tracer(group)}

	partitions := map[int]chan kafka.Message{}
	var workers sync.WaitGroup
	defer workers.Wait()
	defer func() {
		for _, messages := range partitions {
			close(messages)
		}
	}()

	for {
		message, err := reader.FetchMessage(ctx)
		if errors.Is(err, io.EOF) || ctx.Err() != nil {
			return nil
		}
		if err != nil {
			slog.Warn("fetch", "error", err)
			time.Sleep(time.Second)
			continue
		}
		messages, ok := partitions[message.Partition]
		if !ok {
			messages = make(chan kafka.Message, 64)
			partitions[message.Partition] = messages
			workers.Go(func() { c.work(ctx, messages) })
		}
		select {
		case messages <- message:
		case <-ctx.Done():
			return nil
		}
	}
}

type consumer struct {
	group  string
	reader *kafka.Reader
	handle Handler
	tracer trace.Tracer
}

func (c consumer) work(ctx context.Context, messages <-chan kafka.Message) {
	for message := range messages {
		for ctx.Err() == nil {
			err := c.attempt(ctx, message)
			if err == nil {
				if err := c.reader.CommitMessages(ctx, message); err != nil && ctx.Err() == nil {
					slog.Warn("commit", "error", err)
				}
				break
			}
			slog.Error("event will be retried", "partition", message.Partition, "offset", message.Offset, "error", err)
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
	}
}

func (c consumer) attempt(ctx context.Context, message kafka.Message) error {
	carrier := propagation.MapCarrier{"traceparent": Header(message, "traceparent")}
	ctx, span := c.tracer.Start(otel.GetTextMapPropagator().Extract(ctx, carrier),
		c.group+" "+Header(message, "type"), trace.WithSpanKind(trace.SpanKindConsumer))
	defer span.End()
	err := c.handle(ctx, message)
	if err != nil {
		span.RecordError(err)
	}
	return err
}
