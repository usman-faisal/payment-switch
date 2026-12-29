package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"google.golang.org/grpc"

	paymentsv1 "github.com/usman-faisal/payment-switch/internal/gen/payments/v1"
	"github.com/usman-faisal/payment-switch/internal/graph"
	"github.com/usman-faisal/payment-switch/internal/grpcapi"
	"github.com/usman-faisal/payment-switch/internal/issuer"
	"github.com/usman-faisal/payment-switch/internal/payment"
	"github.com/usman-faisal/payment-switch/internal/platform"
)

func main() {
	platform.Main("api", run)
}

func run(ctx context.Context) error {
	pool, err := pgxpool.New(ctx, platform.Env("DATABASE_URL", ""))
	if err != nil {
		return err
	}
	defer pool.Close()

	hashKey := platform.Env("REQUEST_HASH_KEY", "")
	if hashKey == "" {
		return errors.New("REQUEST_HASH_KEY is required")
	}
	store := payment.NewStore(pool, hashKey)
	service := payment.NewService(
		store,
		issuer.NewClient(platform.Env("ISSUER_ADDRESS", "localhost:8583")),
		platform.Duration("ISSUER_TIMEOUT", 2*time.Second),
	)
	go func() { _ = service.ReverseUnsettled(ctx, time.Second) }()

	h := handler{service: service, store: store}
	mux := http.NewServeMux()
	mux.Handle("POST /v1/payments", otelhttp.NewHandler(http.HandlerFunc(h.create), "POST /v1/payments"))
	mux.Handle("GET /v1/payments", otelhttp.NewHandler(http.HandlerFunc(h.list), "GET /v1/payments"))
	mux.Handle("GET /v1/payments/{id}", otelhttp.NewHandler(http.HandlerFunc(h.get), "GET /v1/payments/{id}"))
	mux.Handle("POST /v1/graphql", otelhttp.NewHandler(graph.Handler(store), "POST /v1/graphql"))
	mux.Handle("GET /metrics", promhttp.Handler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		}
	})

	server := grpc.NewServer(grpc.StatsHandler(otelgrpc.NewServerHandler()))
	paymentsv1.RegisterPaymentsServiceServer(server, grpcapi.New(store, 250*time.Millisecond))

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() { cancel(platform.ServeGRPC(ctx, platform.Env("GRPC_LISTEN", ":9090"), server)) }()
	err = platform.Serve(ctx, platform.Env("LISTEN", ":8080"), mux)
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}

type handler struct {
	service *payment.Service
	store   *payment.Store
}

func (h handler) create(w http.ResponseWriter, r *http.Request) {
	merchant := r.Header.Get("X-Consumer-Username")
	key := r.Header.Get("Idempotency-Key")
	if merchant == "" {
		fail(w, http.StatusUnauthorized, "unknown merchant")
		return
	}
	if key == "" || len(key) > 128 {
		fail(w, http.StatusBadRequest, "Idempotency-Key header is required")
		return
	}
	var request payment.Request
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		fail(w, http.StatusBadRequest, "body is not a valid payment request")
		return
	}
	if err := request.Validate(); err != nil {
		fail(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	p, created, err := h.service.Pay(r.Context(), merchant, key, request)
	switch {
	case errors.Is(err, payment.ErrKeyReused):
		fail(w, http.StatusConflict, err.Error())
	case errors.Is(err, payment.ErrSettled):
		fail(w, http.StatusConflict, "payment was settled by another process")
	case err != nil:
		slog.ErrorContext(r.Context(), "create payment", "error", err)
		fail(w, http.StatusInternalServerError, "internal error")
	case !p.Final():
		reply(w, http.StatusAccepted, p)
	case created:
		reply(w, http.StatusCreated, p)
	default:
		w.Header().Set("Idempotency-Replayed", "true")
		reply(w, http.StatusOK, p)
	}
}

func (h handler) list(w http.ResponseWriter, r *http.Request) {
	filter, err := payment.ParseFilter(r.URL.Query())
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	payments, next, err := h.store.Page(r.Context(), r.Header.Get("X-Consumer-Username"), filter)
	if err != nil {
		slog.ErrorContext(r.Context(), "list payments", "error", err)
		fail(w, http.StatusInternalServerError, "internal error")
		return
	}
	reply(w, http.StatusOK, map[string]any{"data": payments, "next": next})
}

func (h handler) get(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if uuid.Validate(id) != nil {
		fail(w, http.StatusNotFound, payment.ErrNotFound.Error())
		return
	}
	p, err := h.store.Get(r.Context(), r.Header.Get("X-Consumer-Username"), id)
	switch {
	case errors.Is(err, payment.ErrNotFound):
		fail(w, http.StatusNotFound, err.Error())
	case err != nil:
		slog.ErrorContext(r.Context(), "get payment", "error", err)
		fail(w, http.StatusInternalServerError, "internal error")
	default:
		reply(w, http.StatusOK, p)
	}
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, message string) {
	reply(w, status, map[string]string{"error": message})
}
