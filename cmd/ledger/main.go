package main

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/segmentio/kafka-go"

	"github.com/usman-faisal/payment-switch/internal/payment"
	"github.com/usman-faisal/payment-switch/internal/platform"
)

var events = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "ledger_events_total", Help: "Events read by the ledger.",
}, []string{"result"})

func main() {
	platform.Main("ledger", run)
}

func run(ctx context.Context) error {
	pool, err := pgxpool.New(ctx, platform.Env("DATABASE_URL", ""))
	if err != nil {
		return err
	}
	defer pool.Close()
	go func() { _ = platform.Metrics(ctx) }()

	return platform.Consume(ctx, "ledger", func(ctx context.Context, message kafka.Message) error {
		if platform.Header(message, "type") != "payment.approved" {
			events.WithLabelValues("ignored").Inc()
			return nil
		}
		var p payment.Payment
		if err := json.Unmarshal(message.Value, &p); err != nil {
			return err
		}
		applied, err := post(ctx, pool, platform.Header(message, "id"), p)
		if err != nil {
			return err
		}
		if applied {
			events.WithLabelValues("applied").Inc()
		} else {
			events.WithLabelValues("duplicate").Inc()
		}
		return nil
	})
}

func post(ctx context.Context, pool *pgxpool.Pool, event string, p payment.Payment) (bool, error) {
	applied := false
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `insert into ledger.processed_events (event_id) values ($1)
			on conflict do nothing`, event)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		applied = true
		_, err = tx.Exec(ctx, `insert into ledger.entries (event_id, payment_id, account, amount, currency)
			values ($1, $2, 'issuer:receivable', $4, $5), ($1, $2, 'merchant:' || $3, -$4::bigint, $5)`,
			event, p.ID, p.MerchantID, p.Amount, p.Currency)
		return err
	})
	return applied, err
}
