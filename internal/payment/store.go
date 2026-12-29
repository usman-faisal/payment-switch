package payment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

var (
	ErrKeyReused = errors.New("idempotency key was used for a different request")
	ErrNotFound  = errors.New("payment not found")
	ErrSettled   = errors.New("payment is already settled")
)

var statuses = []string{"pending", "approved", "declined", "reversing", "reversed"}

type Request struct {
	CardNumber string `json:"card_number"`
	Amount     int64  `json:"amount"`
	Currency   string `json:"currency"`
}

type Filter struct {
	Status string
	After  string
	Limit  int
}

func ParseFilter(query url.Values) (Filter, error) {
	f := Filter{Status: query.Get("status"), After: query.Get("after"), Limit: 20}
	if limit := query.Get("limit"); limit != "" {
		// Anything that is not a number becomes 0, which Validate refuses.
		f.Limit, _ = strconv.Atoi(limit)
	}
	return f, f.Validate()
}

func (f Filter) Validate() error {
	if f.Status != "" && !slices.Contains(statuses, f.Status) {
		return errors.New("status is not valid")
	}
	if f.After != "" && uuid.Validate(f.After) != nil {
		return errors.New("after must be a payment id")
	}
	if f.Limit < 1 || f.Limit > 100 {
		return errors.New("limit must be between 1 and 100")
	}
	return nil
}

type Payment struct {
	ID           string    `json:"id"`
	MerchantID   string    `json:"merchant_id"`
	Reference    string    `json:"reference"`
	Amount       int64     `json:"amount"`
	Currency     string    `json:"currency"`
	CardLast4    string    `json:"card_last4"`
	Status       string    `json:"status"`
	ResponseCode string    `json:"response_code,omitempty"`
	CreatedAt    time.Time `json:"created_at"`

	traceNumber int
}

func (p Payment) Final() bool {
	return p.Status != "pending" && p.Status != "reversing"
}

type Store struct {
	pool    *pgxpool.Pool
	hashKey []byte
}

func NewStore(pool *pgxpool.Pool, hashKey string) *Store {
	return &Store{pool: pool, hashKey: []byte(hashKey)}
}

const columns = `id, merchant_id, reference, amount, currency, card_last4, status,
	coalesce(response_code, ''), created_at, trace_number`

func scan(row pgx.Row) (Payment, error) {
	var p Payment
	err := row.Scan(&p.ID, &p.MerchantID, &p.Reference, &p.Amount, &p.Currency, &p.CardLast4,
		&p.Status, &p.ResponseCode, &p.CreatedAt, &p.traceNumber)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

func (s *Store) Create(ctx context.Context, merchant, key string, r Request, reverseAfter time.Duration) (Payment, bool, error) {
	hash := s.fingerprint(r)
	p, err := scan(s.pool.QueryRow(ctx, `
		with trace as (select nextval('payments.trace_number')::int as number)
		insert into payments.payments
			(merchant_id, idempotency_key, request_hash, reference, trace_number,
			 amount, currency, card_last4, reverse_after)
		select $1, $2, $3, upper(substr(replace(gen_random_uuid()::text, '-', ''), 1, 12)), number,
			$4, $5, $6, now() + $7::interval
		from trace
		on conflict (merchant_id, idempotency_key) do nothing
		returning `+columns,
		merchant, key, hash, r.Amount, r.Currency, r.CardNumber[len(r.CardNumber)-4:], reverseAfter))
	if !errors.Is(err, ErrNotFound) {
		return p, err == nil, err
	}

	var stored []byte
	err = s.pool.QueryRow(ctx, `select request_hash from payments.payments
		where merchant_id = $1 and idempotency_key = $2`, merchant, key).Scan(&stored)
	if err != nil {
		return Payment{}, false, err
	}
	if !hmac.Equal(stored, hash) {
		return Payment{}, false, ErrKeyReused
	}
	p, err = scan(s.pool.QueryRow(ctx, `select `+columns+` from payments.payments
		where merchant_id = $1 and idempotency_key = $2`, merchant, key))
	return p, false, err
}

func (s *Store) fingerprint(r Request) []byte {
	mac := hmac.New(sha256.New, s.hashKey)
	fmt.Fprintf(mac, "%s|%d|%s", r.CardNumber, r.Amount, r.Currency)
	return mac.Sum(nil)
}

func (s *Store) Get(ctx context.Context, merchant, id string) (Payment, error) {
	return scan(s.pool.QueryRow(ctx, `select `+columns+` from payments.payments
		where merchant_id = $1 and id = $2`, merchant, id))
}

// Page returns one page of payments, newest first, and the After value of the next one.
func (s *Store) Page(ctx context.Context, merchant string, f Filter) ([]Payment, string, error) {
	rows, err := s.pool.Query(ctx, `select `+columns+` from payments.payments
		where merchant_id = $1
			and ($2 = '' or status = $2)
			and ($3 = '' or (created_at, id) < (
				select created_at, id from payments.payments
				where merchant_id = $1 and id = nullif($3, '')::uuid))
		order by created_at desc, id desc
		limit $4`, merchant, f.Status, f.After, f.Limit+1)
	if err != nil {
		return nil, "", err
	}
	payments, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Payment, error) { return scan(row) })
	if err != nil {
		return nil, "", err
	}
	if payments == nil {
		payments = []Payment{}
	}
	if len(payments) > f.Limit {
		payments = payments[:f.Limit]
		return payments, payments[f.Limit-1].ID, nil
	}
	return payments, "", nil
}

func (s *Store) Settle(ctx context.Context, id, from, to, responseCode string) (Payment, error) {
	var settled Payment
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := scan(tx.QueryRow(ctx, `update payments.payments
			set status = $3, response_code = nullif($4, ''), updated_at = now()
			where id = $1 and status = $2
			returning `+columns, id, from, to, responseCode))
		if errors.Is(err, ErrNotFound) {
			return ErrSettled
		}
		if err != nil {
			return err
		}
		settled = p
		return publish(ctx, tx, p)
	})
	return settled, err
}

func (s *Store) ClaimUnsettled(ctx context.Context, retryAfter time.Duration) (Payment, error) {
	return scan(s.pool.QueryRow(ctx, `update payments.payments
		set status = 'reversing', reverse_after = now() + $1::interval, updated_at = now()
		where id = (
			select id from payments.payments
			where status in ('pending', 'reversing') and reverse_after < now()
			order by reverse_after
			limit 1
			for update skip locked
		)
		returning `+columns, retryAfter))
}

func (s *Store) RequestReversal(ctx context.Context, id string) (Payment, error) {
	p, err := scan(s.pool.QueryRow(ctx, `update payments.payments
		set status = 'reversing', reverse_after = now(), updated_at = now()
		where id = $1 and status = 'pending'
		returning `+columns, id))
	if errors.Is(err, ErrNotFound) {
		return p, ErrSettled
	}
	return p, err
}

func publish(ctx context.Context, tx pgx.Tx, p Payment) error {
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	var event string
	err = tx.QueryRow(ctx, `insert into payments.outbox
			(aggregatetype, aggregateid, type, payload, traceparent)
			values ('payment', $1, $2, $3, $4) returning id`,
		p.ID, "payment."+p.Status, payload, carrier.Get("traceparent")).Scan(&event)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `delete from payments.outbox where id = $1`, event)
	return err
}
