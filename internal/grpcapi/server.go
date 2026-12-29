// Package grpcapi serves payments over gRPC.
package grpcapi

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	paymentsv1 "github.com/usman-faisal/payment-switch/internal/gen/payments/v1"
	"github.com/usman-faisal/payment-switch/internal/payment"
)

type Store interface {
	Get(ctx context.Context, merchant, id string) (payment.Payment, error)
	Page(ctx context.Context, merchant string, f payment.Filter) ([]payment.Payment, string, error)
}

type Server struct {
	paymentsv1.UnimplementedPaymentsServiceServer
	store Store
	poll  time.Duration
}

func New(store Store, poll time.Duration) *Server {
	return &Server{store: store, poll: poll}
}

func (s *Server) GetPayment(ctx context.Context, r *paymentsv1.GetPaymentRequest) (*paymentsv1.GetPaymentResponse, error) {
	merchant, err := merchant(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.get(ctx, merchant, r.GetId())
	if err != nil {
		return nil, err
	}
	return &paymentsv1.GetPaymentResponse{Payment: convert(p)}, nil
}

func (s *Server) ListPayments(ctx context.Context, r *paymentsv1.ListPaymentsRequest) (*paymentsv1.ListPaymentsResponse, error) {
	merchant, err := merchant(ctx)
	if err != nil {
		return nil, err
	}
	filter := payment.Filter{After: r.GetPageToken(), Limit: 20}
	if r.GetStatus() != paymentsv1.Status_STATUS_UNSPECIFIED {
		filter.Status = strings.ToLower(strings.TrimPrefix(r.GetStatus().String(), "STATUS_"))
	}
	if r.GetPageSize() != 0 {
		filter.Limit = int(r.GetPageSize())
	}
	if err := filter.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	page, next, err := s.store.Page(ctx, merchant, filter)
	if err != nil {
		return nil, failure(ctx, err)
	}
	response := &paymentsv1.ListPaymentsResponse{NextPageToken: next}
	for _, p := range page {
		response.Payments = append(response.Payments, convert(p))
	}
	return response, nil
}

func (s *Server) WatchPayment(r *paymentsv1.WatchPaymentRequest, stream paymentsv1.PaymentsService_WatchPaymentServer) error {
	ctx := stream.Context()
	merchant, err := merchant(ctx)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(s.poll)
	defer ticker.Stop()
	last := ""
	for {
		p, err := s.get(ctx, merchant, r.GetId())
		if err != nil {
			return err
		}
		if p.Status != last {
			if err := stream.Send(&paymentsv1.WatchPaymentResponse{Payment: convert(p)}); err != nil {
				return err
			}
			last = p.Status
		}
		if p.Final() {
			return nil
		}
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-ticker.C:
		}
	}
}

func (s *Server) get(ctx context.Context, merchant, id string) (payment.Payment, error) {
	if uuid.Validate(id) != nil {
		return payment.Payment{}, status.Error(codes.InvalidArgument, "id must be a UUID")
	}
	p, err := s.store.Get(ctx, merchant, id)
	if err != nil {
		return p, failure(ctx, err)
	}
	return p, nil
}

func merchant(ctx context.Context) (string, error) {
	if names := metadata.ValueFromIncomingContext(ctx, "x-consumer-username"); len(names) == 1 && names[0] != "" {
		return names[0], nil
	}
	return "", status.Error(codes.Unauthenticated, "unknown merchant")
}

func failure(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, payment.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case ctx.Err() != nil:
		return status.FromContextError(ctx.Err()).Err()
	}
	slog.ErrorContext(ctx, "grpc request", "error", err)
	return status.Error(codes.Internal, "internal error")
}

func convert(p payment.Payment) *paymentsv1.Payment {
	return &paymentsv1.Payment{
		Id: p.ID, MerchantId: p.MerchantID, Reference: p.Reference,
		Amount: p.Amount, Currency: p.Currency, CardLast4: p.CardLast4,
		Status:       paymentsv1.Status(paymentsv1.Status_value["STATUS_"+strings.ToUpper(p.Status)]),
		ResponseCode: p.ResponseCode,
		CreatedAt:    timestamppb.New(p.CreatedAt),
	}
}
