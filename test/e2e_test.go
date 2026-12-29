//go:build e2e

package test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	paymentsv1 "github.com/usman-faisal/payment-switch/internal/gen/payments/v1"
)

const (
	gateway       = "http://localhost:18000"
	simulator     = "http://localhost:18090"
	dashboard     = "http://localhost:13001"
	approvedCard  = "4111111111111111"
	declinedCard  = "4000000000000002"
	silentCard    = "4000000000000044"
	eventuallyMax = 45 * time.Second
)

type result struct {
	status   int
	replayed bool
	request  string
	ID       string `json:"id"`
	Status   string `json:"status"`
	Code     string `json:"response_code"`
}

func call(t *testing.T, method, target string, body any, headers map[string]string) (int, http.Header, []byte) {
	t.Helper()
	var content io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		content = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, target, content)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(target, gateway) {
		matchContract(t, request, response, data)
	}
	return response.StatusCode, response.Header, data
}

func merchantKey() string {
	return os.Getenv("DEMO_MERCHANT_KEY")
}

func pay(t *testing.T, key, card string, amount int64) result {
	t.Helper()
	status, header, data := call(t, http.MethodPost, gateway+"/v1/payments",
		map[string]any{"card_number": card, "amount": amount, "currency": "PKR"},
		map[string]string{"apikey": merchantKey(), "Idempotency-Key": key})
	r := result{status: status, replayed: header.Get("Idempotency-Replayed") == "true", request: header.Get("X-Request-Id")}
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatalf("%d %s", status, data)
	}
	return r
}

func lookup(t *testing.T, id string) result {
	t.Helper()
	_, _, data := call(t, http.MethodGet, gateway+"/v1/payments/"+id, nil,
		map[string]string{"apikey": merchantKey()})
	var r result
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func received(t *testing.T, id string) int {
	t.Helper()
	_, _, data := call(t, http.MethodGet, simulator+"/received/"+id, nil, nil)
	var count int
	if err := json.Unmarshal(data, &count); err != nil {
		t.Fatal(err)
	}
	return count
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(eventuallyMax)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func database(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(),
		"postgres://switch:"+os.Getenv("POSTGRES_PASSWORD")+"@localhost:15432/switch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func entries(t *testing.T, pool *pgxpool.Pool, id string) (count int, sum int64) {
	t.Helper()
	err := pool.QueryRow(context.Background(),
		`select count(*), coalesce(sum(amount), 0)::bigint from ledger.entries where payment_id = $1`, id).Scan(&count, &sum)
	if err != nil {
		t.Fatal(err)
	}
	return count, sum
}

func uniqueAmount() int64 {
	return time.Now().UnixNano() % 900_000_000_000
}

func TestGatewayRejectsUnknownKey(t *testing.T) {
	status, _, _ := call(t, http.MethodPost, gateway+"/v1/payments", nil, map[string]string{"apikey": "wrong"})
	if status != http.StatusUnauthorized {
		t.Fatalf("got %d", status)
	}
}

func TestApprovedPaymentReachesLedgerAndMerchant(t *testing.T) {
	pool := database(t)
	p := pay(t, uuid.NewString(), approvedCard, 12550)
	if p.status != http.StatusCreated || p.Status != "approved" || p.Code != "00" {
		t.Fatalf("got %+v", p)
	}
	eventually(t, "ledger entries", func() bool {
		count, sum := entries(t, pool, p.ID)
		return count == 2 && sum == 0
	})
	eventually(t, "webhook", func() bool { return received(t, p.ID) == 1 })
}

func TestDeclinedPaymentLeavesLedgerUntouched(t *testing.T) {
	pool := database(t)
	p := pay(t, uuid.NewString(), declinedCard, 900)
	if p.Status != "declined" || p.Code != "05" {
		t.Fatalf("got %+v", p)
	}
	eventually(t, "webhook", func() bool { return received(t, p.ID) == 1 })
	if count, _ := entries(t, pool, p.ID); count != 0 {
		t.Fatalf("got %d ledger entries", count)
	}
}

func TestConcurrentRetriesCreateOnePayment(t *testing.T) {
	pool := database(t)
	key := uuid.NewString()
	results := make([]result, 20)
	var group sync.WaitGroup
	for i := range results {
		group.Go(func() { results[i] = pay(t, key, approvedCard, 5000) })
	}
	group.Wait()

	created := 0
	for _, r := range results {
		if r.ID != results[0].ID {
			t.Fatalf("two payments: %s and %s", r.ID, results[0].ID)
		}
		if r.status == http.StatusCreated {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("%d requests created a payment", created)
	}
	eventually(t, "ledger entries", func() bool { count, _ := entries(t, pool, results[0].ID); return count == 2 })

	if again := pay(t, key, approvedCard, 5000); !again.replayed || again.ID != results[0].ID {
		t.Fatalf("got %+v", again)
	}
	if other := pay(t, key, approvedCard, 5001); other.status != http.StatusConflict {
		t.Fatalf("reused key: got %d", other.status)
	}
}

func TestPaymentsAreListedInPages(t *testing.T) {
	var made []string
	for range 3 {
		made = append(made, pay(t, uuid.NewString(), declinedCard, 100).ID)
	}
	var listed []string
	after := ""
	for range made {
		status, _, data := call(t, http.MethodGet, gateway+"/v1/payments?status=declined&limit=1&after="+after, nil,
			map[string]string{"apikey": merchantKey()})
		var page struct {
			Data []result `json:"data"`
			Next string   `json:"next"`
		}
		if err := json.Unmarshal(data, &page); err != nil || len(page.Data) != 1 {
			t.Fatalf("%d %s", status, data)
		}
		listed = append(listed, page.Data[0].ID)
		after = page.Next
	}
	slices.Reverse(listed)
	if !slices.Equal(made, listed) {
		t.Fatalf("made %v, listed %v", made, listed)
	}
}

func TestGraphQLReturnsThePayment(t *testing.T) {
	p := pay(t, uuid.NewString(), approvedCard, 4_200)
	query := map[string]any{
		"query":     `query($id: ID!) { payment(id: $id) { id amount status } }`,
		"variables": map[string]string{"id": p.ID},
	}
	status, _, _ := call(t, http.MethodPost, gateway+"/v1/graphql", query, nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("without a key: got %d", status)
	}
	_, _, data := call(t, http.MethodPost, gateway+"/v1/graphql", query,
		map[string]string{"apikey": os.Getenv("DEMO_MERCHANT_KEY")})
	want := `{"data":{"payment":{"id":"` + p.ID + `","amount":"4200","status":"APPROVED"}}}`
	if got := strings.TrimSpace(string(data)); got != want {
		t.Fatalf("got %s", got)
	}
}

func TestPaymentIsWatchedOverGRPC(t *testing.T) {
	connection, err := grpc.NewClient("localhost:18002", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	client := paymentsv1.NewPaymentsServiceClient(connection)
	ctx, cancel := context.WithTimeout(context.Background(), eventuallyMax)
	defer cancel()

	p := pay(t, uuid.NewString(), silentCard, 700)
	// Without a key the gateway refuses the call, whatever merchant the caller claims to be.
	forged := metadata.AppendToOutgoingContext(ctx, "x-consumer-username", "demo")
	if _, err := client.GetPayment(forged, &paymentsv1.GetPaymentRequest{Id: p.ID}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("no key: got %v", err)
	}

	ctx = metadata.AppendToOutgoingContext(ctx, "apikey", os.Getenv("DEMO_MERCHANT_KEY"))
	stream, err := client.WatchPayment(ctx, &paymentsv1.WatchPaymentRequest{Id: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	var last paymentsv1.Status
	for {
		update, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		last = update.Payment.Status
	}
	if last != paymentsv1.Status_STATUS_REVERSED {
		t.Fatalf("stream ended on %s", last)
	}
	page, err := client.ListPayments(ctx, &paymentsv1.ListPaymentsRequest{PageSize: 1})
	if err != nil || len(page.Payments) != 1 || page.NextPageToken == "" {
		t.Fatalf("got %v, %v", page, err)
	}
}

func TestDashboardShowsPayment(t *testing.T) {
	p := pay(t, uuid.NewString(), approvedCard, 12345)
	status, _, page := call(t, http.MethodGet, dashboard+"/payments/"+p.ID, nil, nil)
	if status != http.StatusOK || !strings.Contains(string(page), "123.45") {
		t.Fatalf("got %d, amount missing from the page", status)
	}
	if strings.Contains(string(page), os.Getenv("DEMO_MERCHANT_KEY")) {
		t.Fatal("the page contains the API key")
	}
}

func TestSilentIssuerIsReversed(t *testing.T) {
	pool := database(t)
	p := pay(t, uuid.NewString(), silentCard, 700)
	if p.status != http.StatusAccepted || p.Status != "reversing" {
		t.Fatalf("got %+v", p)
	}
	eventually(t, "reversal", func() bool { return lookup(t, p.ID).Status == "reversed" })
	eventually(t, "webhook", func() bool { return received(t, p.ID) == 1 })
	if count, _ := entries(t, pool, p.ID); count != 0 {
		t.Fatalf("got %d ledger entries", count)
	}
}

func TestReplayedEventIsPostedOnce(t *testing.T) {
	pool := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), eventuallyMax)
	defer cancel()
	p := pay(t, uuid.NewString(), approvedCard, 8800)
	eventually(t, "ledger entries", func() bool { count, _ := entries(t, pool, p.ID); return count == 2 })

	var event string
	if err := pool.QueryRow(ctx, `select event_id from ledger.entries where payment_id = $1 limit 1`, p.ID).Scan(&event); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"id": p.ID, "merchant_id": "demo", "amount": 8800, "currency": "PKR", "status": "approved"})
	marker := uuid.NewString()
	markerPayment := uuid.NewString()
	markerPayload, _ := json.Marshal(map[string]any{"id": markerPayment, "merchant_id": "demo", "amount": 1, "currency": "PKR", "status": "approved"})

	writer := &kafka.Writer{Addr: kafka.TCP("localhost:19092"), Topic: "payment.events", Balancer: &kafka.Hash{}, RequiredAcks: kafka.RequireAll}
	defer writer.Close()
	message := func(id string, value []byte) kafka.Message {
		return kafka.Message{Key: []byte(p.ID), Value: value, Headers: []kafka.Header{
			{Key: "id", Value: []byte(id)}, {Key: "type", Value: []byte("payment.approved")},
		}}
	}
	if err := writer.WriteMessages(ctx, message(event, payload), message(event, payload), message(marker, markerPayload)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "marker event", func() bool { count, _ := entries(t, pool, markerPayment); return count == 2 })
	if count, _ := entries(t, pool, p.ID); count != 2 {
		t.Fatalf("got %d ledger entries after replay", count)
	}
}

func compose(t *testing.T, args ...string) {
	t.Helper()
	command := exec.Command("docker", append([]string{"compose"}, args...)...)
	command.Dir = ".."
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("docker compose %v: %v\n%s", args, err, output)
	}
}

func TestKilledServicesLoseNothing(t *testing.T) {
	pool := database(t)
	var mu sync.Mutex
	var ids []string
	stop := make(chan struct{})
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				p := pay(t, uuid.NewString(), approvedCard, 1500)
				if p.status == http.StatusCreated {
					mu.Lock()
					ids = append(ids, p.ID)
					mu.Unlock()
				}
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
	time.Sleep(time.Second)
	compose(t, "kill", "ledger", "notifier", "connect")
	time.Sleep(3 * time.Second)
	compose(t, "start", "--wait", "connect", "ledger", "notifier")
	close(stop)
	group.Wait()

	if len(ids) < 50 {
		t.Fatalf("only %d payments were made", len(ids))
	}
	eventually(t, "every ledger entry", func() bool {
		var posted int
		err := pool.QueryRow(context.Background(),
			`select count(*) from ledger.entries where payment_id = any($1::uuid[])`, ids).Scan(&posted)
		if err != nil {
			t.Fatal(err)
		}
		return posted == 2*len(ids)
	})
	for _, id := range ids {
		eventually(t, "webhook", func() bool { return received(t, id) >= 1 })
	}
	t.Logf("%d payments posted exactly once, each webhook delivered at least once", len(ids))
}

func TestWebhookIsRetriedThenDelivered(t *testing.T) {
	amount := uniqueAmount()
	call(t, http.MethodPut, fmt.Sprintf("%s/failures/%d/2", simulator, amount), nil, nil)
	p := pay(t, uuid.NewString(), approvedCard, amount)
	eventually(t, "webhook after retries", func() bool { return received(t, p.ID) == 1 })
}

func TestUndeliverableWebhookIsDeadLettered(t *testing.T) {
	depth := func() int {
		request, _ := http.NewRequest(http.MethodGet, "http://localhost:15672/api/queues/%2F/webhooks.dead", nil)
		request.SetBasicAuth("switch", os.Getenv("RABBITMQ_PASSWORD"))
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var queue struct {
			Messages int `json:"messages"`
		}
		if err := json.NewDecoder(response.Body).Decode(&queue); err != nil {
			t.Fatal(err)
		}
		return queue.Messages
	}
	before := depth()
	amount := uniqueAmount()
	call(t, http.MethodPut, fmt.Sprintf("%s/failures/%d/99", simulator, amount), nil, nil)
	p := pay(t, uuid.NewString(), approvedCard, amount)
	eventually(t, "dead letter", func() bool { return depth() == before+1 })
	if count := received(t, p.ID); count != 0 {
		t.Fatalf("delivered %d times", count)
	}
}

func TestOneTraceCoversEveryService(t *testing.T) {
	trace := strings.ReplaceAll(uuid.NewString(), "-", "")
	status, _, _ := call(t, http.MethodPost, gateway+"/v1/payments",
		map[string]any{"card_number": approvedCard, "amount": 4200, "currency": "PKR"},
		map[string]string{
			"apikey": merchantKey(), "Idempotency-Key": uuid.NewString(),
			"traceparent": "00-" + trace + "-00f067aa0ba902b7-01",
		})
	if status != http.StatusCreated {
		t.Fatalf("got %d", status)
	}
	want := []string{"POST /v1/payments", "issuer 0200", "ledger payment.approved", "notifier payment.approved", "deliver webhook"}
	eventually(t, "complete trace", func() bool {
		_, _, data := call(t, http.MethodGet, "http://localhost:16686/api/traces/"+trace, nil, nil)
		var found struct {
			Data []struct {
				Spans []struct {
					OperationName string `json:"operationName"`
				} `json:"spans"`
			} `json:"data"`
		}
		if json.Unmarshal(data, &found) != nil || len(found.Data) != 1 {
			return false
		}
		var names []string
		for _, span := range found.Data[0].Spans {
			names = append(names, span.OperationName)
		}
		for _, name := range want {
			if !slices.Contains(names, name) {
				return false
			}
		}
		return true
	})
}

func TestGatewayLogIsSearchableWithoutTheKey(t *testing.T) {
	p := pay(t, uuid.NewString(), approvedCard, 3100)
	var document string
	eventually(t, "gateway log", func() bool {
		_, _, data := call(t, http.MethodGet,
			"http://localhost:19200/gateway-*/_search?q="+url.QueryEscape(`request_id.keyword:"`+p.request+`"`), nil, nil)
		document = string(data)
		return strings.Contains(document, p.request)
	})
	if !strings.Contains(document, `"status":201`) || !strings.Contains(document, `"merchant":"demo"`) {
		t.Fatalf("missing fields: %s", document)
	}
	if strings.Contains(document, os.Getenv("DEMO_MERCHANT_KEY")) {
		t.Fatal("API key was written to the log")
	}
}
