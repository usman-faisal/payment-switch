// Package graph serves a read-only GraphQL view of a merchant's payments.
package graph

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/graph-gophers/graphql-go"

	"github.com/usman-faisal/payment-switch/internal/payment"
)

//go:embed schema.graphql
var schema string

type Store interface {
	Get(ctx context.Context, merchant, id string) (payment.Payment, error)
	List(ctx context.Context, merchant string, f payment.Filter) ([]payment.Payment, error)
}

type merchantKey struct{}

// Handler expects the gateway to put the merchant's name in X-Consumer-Username.
func Handler(store Store) http.Handler {
	parsed := graphql.MustParseSchema(schema, &resolver{store},
		graphql.MaxDepth(6), graphql.MaxQueryLength(4096))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		merchant := r.Header.Get("X-Consumer-Username")
		if merchant == "" {
			fail(w, http.StatusUnauthorized, "unknown merchant")
			return
		}
		var request struct {
			Query         string         `json:"query"`
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&request); err != nil {
			fail(w, http.StatusBadRequest, "body is not a valid GraphQL request")
			return
		}
		ctx := context.WithValue(r.Context(), merchantKey{}, merchant)
		_ = json.NewEncoder(w).Encode(parsed.Exec(ctx, request.Query, request.OperationName, request.Variables))
	})
}

func fail(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]string{{"message": message}}})
}

type resolver struct{ store Store }

func (r *resolver) Payment(ctx context.Context, args struct{ ID graphql.ID }) (*paymentResolver, error) {
	id := string(args.ID)
	if uuid.Validate(id) != nil {
		return nil, nil
	}
	p, err := r.store.Get(ctx, merchant(ctx), id)
	if errors.Is(err, payment.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, internal(ctx, err)
	}
	return &paymentResolver{p}, nil
}

func (r *resolver) Payments(ctx context.Context, args struct {
	Status *string
	First  int32
	After  *graphql.ID
}) (*pageResolver, error) {
	query := url.Values{"limit": {strconv.Itoa(int(args.First))}}
	if args.Status != nil {
		query.Set("status", strings.ToLower(*args.Status))
	}
	if args.After != nil {
		query.Set("after", string(*args.After))
	}
	filter, err := payment.ParseFilter(query)
	if err != nil {
		return nil, err
	}
	limit := filter.Limit
	filter.Limit++
	payments, err := r.store.List(ctx, merchant(ctx), filter)
	if err != nil {
		return nil, internal(ctx, err)
	}
	page := &pageResolver{}
	if len(payments) > limit {
		payments = payments[:limit]
		next := graphql.ID(payments[limit-1].ID)
		page.next = &next
	}
	for _, p := range payments {
		page.nodes = append(page.nodes, &paymentResolver{p})
	}
	return page, nil
}

func merchant(ctx context.Context) string {
	name, _ := ctx.Value(merchantKey{}).(string)
	return name
}

func internal(ctx context.Context, err error) error {
	slog.ErrorContext(ctx, "graphql", "error", err)
	return errors.New("internal error")
}

type pageResolver struct {
	nodes []*paymentResolver
	next  *graphql.ID
}

func (p *pageResolver) Nodes() []*paymentResolver { return p.nodes }
func (p *pageResolver) Next() *graphql.ID         { return p.next }

type paymentResolver struct{ p payment.Payment }

func (r *paymentResolver) ID() graphql.ID    { return graphql.ID(r.p.ID) }
func (r *paymentResolver) Reference() string { return r.p.Reference }

// Amount is a string because GraphQL's Int has 32 bits.
func (r *paymentResolver) Amount() string    { return strconv.FormatInt(r.p.Amount, 10) }
func (r *paymentResolver) Currency() string  { return r.p.Currency }
func (r *paymentResolver) CardLast4() string { return r.p.CardLast4 }
func (r *paymentResolver) Status() string    { return strings.ToUpper(r.p.Status) }
func (r *paymentResolver) CreatedAt() string { return r.p.CreatedAt.UTC().Format(time.RFC3339Nano) }
func (r *paymentResolver) ResponseCode() *string {
	if r.p.ResponseCode == "" {
		return nil
	}
	return &r.p.ResponseCode
}
