package grpcapi

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	paymentsv1 "github.com/usman-faisal/payment-switch/internal/gen/payments/v1"
	"github.com/usman-faisal/payment-switch/internal/payment"
)

type fakeStore struct {
	id       string
	statuses []string
	reads    int
	filter   payment.Filter
}

func (f *fakeStore) Get(_ context.Context, merchant, id string) (payment.Payment, error) {
	if merchant != "demo" || id != f.id {
		return payment.Payment{}, payment.ErrNotFound
	}
	current := f.statuses[min(f.reads, len(f.statuses)-1)]
	f.reads++
	return payment.Payment{ID: id, MerchantID: merchant, Amount: 1500, Status: current}, nil
}

func (f *fakeStore) Page(_ context.Context, _ string, filter payment.Filter) ([]payment.Payment, string, error) {
	f.filter = filter
	return []payment.Payment{{ID: f.id, Status: "declined"}}, "token", nil
}

func client(t *testing.T, store Store) paymentsv1.PaymentsServiceClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	paymentsv1.RegisterPaymentsServiceServer(server, New(store, time.Millisecond))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	connection, err := grpc.NewClient("passthrough:///test",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return paymentsv1.NewPaymentsServiceClient(connection)
}

func as(t *testing.T, merchant string) context.Context {
	return metadata.AppendToOutgoingContext(t.Context(), "x-consumer-username", merchant)
}

func TestGetPaymentErrors(t *testing.T) {
	id := uuid.NewString()
	c := client(t, &fakeStore{id: id, statuses: []string{"approved"}})
	for name, test := range map[string]struct {
		ctx  context.Context
		id   string
		want codes.Code
	}{
		"own payment":        {as(t, "demo"), id, codes.OK},
		"no merchant":        {t.Context(), id, codes.Unauthenticated},
		"another merchant's": {as(t, "other"), id, codes.NotFound},
		"malformed id":       {as(t, "demo"), "1", codes.InvalidArgument},
	} {
		_, err := c.GetPayment(test.ctx, &paymentsv1.GetPaymentRequest{Id: test.id})
		if got := status.Code(err); got != test.want {
			t.Errorf("%s: got %s, want %s", name, got, test.want)
		}
	}
}

func TestListPaymentsMapsTheFilter(t *testing.T) {
	store := &fakeStore{id: uuid.NewString()}
	c := client(t, store)
	response, err := c.ListPayments(as(t, "demo"), &paymentsv1.ListPaymentsRequest{Status: paymentsv1.Status_STATUS_DECLINED})
	if err != nil {
		t.Fatal(err)
	}
	if store.filter.Status != "declined" || store.filter.Limit != 20 {
		t.Fatalf("got filter %+v", store.filter)
	}
	if response.NextPageToken != "token" || response.Payments[0].Status != paymentsv1.Status_STATUS_DECLINED {
		t.Fatalf("got %v", response)
	}
	_, err = c.ListPayments(as(t, "demo"), &paymentsv1.ListPaymentsRequest{PageSize: 101})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("page of 101: got %v", err)
	}
}

func TestWatchPaymentSendsEachChangeOnce(t *testing.T) {
	id := uuid.NewString()
	c := client(t, &fakeStore{id: id, statuses: []string{"pending", "pending", "reversing", "reversing", "reversed"}})
	stream, err := c.WatchPayment(as(t, "demo"), &paymentsv1.WatchPaymentRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	want := []paymentsv1.Status{
		paymentsv1.Status_STATUS_PENDING, paymentsv1.Status_STATUS_REVERSING, paymentsv1.Status_STATUS_REVERSED,
	}
	for _, expected := range want {
		update, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if update.Payment.Status != expected {
			t.Fatalf("got %s, want %s", update.Payment.Status, expected)
		}
	}
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("stream did not end: %v", err)
	}
}
