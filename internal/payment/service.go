package payment

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/usman-faisal/payment-switch/internal/iso8583"
)

var (
	tracer = otel.Tracer("payment")

	settledTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "payments_settled_total", Help: "Payments that reached a final status.",
	}, []string{"status"})
	issuerSeconds = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name: "issuer_request_seconds", Help: "Issuer round trip time.",
		Buckets: prometheus.ExponentialBuckets(0.001, 2, 13),
	}, []string{"mti", "result"})
)

var currencies = map[string]string{"PKR": "586", "USD": "840", "AED": "784"}

type Issuer interface {
	Send(context.Context, *iso8583.Message) (*iso8583.Message, error)
}

type Service struct {
	store   *Store
	issuer  Issuer
	timeout time.Duration
}

func NewService(store *Store, issuer Issuer, timeout time.Duration) *Service {
	return &Service{store: store, issuer: issuer, timeout: timeout}
}

func (r Request) Validate() error {
	if r.Amount <= 0 || r.Amount > 999_999_999_999 {
		return errors.New("amount must be between 1 and 999999999999 minor units")
	}
	if _, ok := currencies[r.Currency]; !ok {
		return errors.New("currency must be PKR, USD or AED")
	}
	if !luhn(r.CardNumber) {
		return errors.New("card_number is not valid")
	}
	return nil
}

func (s *Service) Pay(ctx context.Context, merchant, key string, r Request) (Payment, bool, error) {
	p, created, err := s.store.Create(ctx, merchant, key, r, 3*s.timeout)
	if err != nil || !created {
		return p, false, err
	}
	ctx = context.WithoutCancel(ctx)

	message := financial("0200", p).Set(2, r.CardNumber)
	response, err := s.exchange(ctx, message)
	if err != nil {
		slog.WarnContext(ctx, "authorisation has no answer, reversing", "payment", p.ID, "error", err)
		p, err = s.store.RequestReversal(ctx, p.ID)
		return p, true, err
	}
	status := "declined"
	if response.Get(39) == "00" {
		status = "approved"
	}
	p, err = s.settle(ctx, p.ID, "pending", status, response.Get(39))
	return p, true, err
}

func (s *Service) ReverseUnsettled(ctx context.Context, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		for {
			err := s.reverseNext(ctx)
			if errors.Is(err, ErrNotFound) {
				break
			}
			if err != nil {
				slog.WarnContext(ctx, "reversal will be retried", "error", err)
				break
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (s *Service) reverseNext(ctx context.Context) error {
	p, err := s.store.ClaimUnsettled(ctx, 2*s.timeout)
	if err != nil {
		return err
	}
	ctx, span := tracer.Start(ctx, "reverse payment", trace.WithAttributes(attribute.String("payment.id", p.ID)))
	defer span.End()
	response, err := s.exchange(ctx, financial("0400", p))
	if err != nil {
		return err
	}
	if code := response.Get(39); code != "00" {
		return fmt.Errorf("issuer refused reversal of %s: %s", p.ID, code)
	}
	_, err = s.settle(ctx, p.ID, "reversing", "reversed", "")
	return err
}

func (s *Service) settle(ctx context.Context, id, from, to, code string) (Payment, error) {
	p, err := s.store.Settle(ctx, id, from, to, code)
	if err == nil {
		settledTotal.WithLabelValues(to).Inc()
	}
	return p, err
}

func (s *Service) exchange(ctx context.Context, message *iso8583.Message) (*iso8583.Message, error) {
	ctx, span := tracer.Start(ctx, "issuer "+message.MTI, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	start := time.Now()
	response, err := s.issuer.Send(ctx, message)
	result := "answered"
	if err != nil {
		result = "failed"
		span.RecordError(err)
	} else {
		span.SetAttributes(attribute.String("iso8583.response_code", response.Get(39)))
	}
	issuerSeconds.WithLabelValues(message.MTI, result).Observe(time.Since(start).Seconds())
	return response, err
}

func financial(mti string, p Payment) *iso8583.Message {
	return iso8583.New(mti).
		Set(3, "000000").
		Set(4, strconv.FormatInt(p.Amount, 10)).
		Set(7, p.CreatedAt.UTC().Format("0102150405")).
		Set(11, strconv.Itoa(p.traceNumber)).
		Set(37, p.Reference).
		Set(41, "SWITCH01").
		Set(49, currencies[p.Currency])
}

func luhn(number string) bool {
	if len(number) < 12 || len(number) > 19 {
		return false
	}
	sum := 0
	for i := range len(number) {
		c := number[len(number)-1-i]
		if c < '0' || c > '9' {
			return false
		}
		digit := int(c - '0')
		if i%2 == 1 {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
	}
	return sum%10 == 0
}
