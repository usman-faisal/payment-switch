package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/usman-faisal/payment-switch/internal/payment"
)

type fakeStore struct {
	payments []payment.Payment
	filter   payment.Filter
	err      error
}

func (f *fakeStore) Get(_ context.Context, merchant, id string) (payment.Payment, error) {
	for _, p := range f.payments {
		if p.MerchantID == merchant && p.ID == id {
			return p, f.err
		}
	}
	return payment.Payment{}, payment.ErrNotFound
}

func (f *fakeStore) Page(_ context.Context, merchant string, filter payment.Filter) ([]payment.Payment, string, error) {
	f.filter = filter
	var found []payment.Payment
	for _, p := range f.payments {
		if p.MerchantID != merchant {
			continue
		}
		if len(found) == filter.Limit {
			return found, found[filter.Limit-1].ID, f.err
		}
		found = append(found, p)
	}
	return found, "", f.err
}

func ask(t *testing.T, store Store, merchant, query string) (int, string) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"query": query})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/graphql", bytes.NewReader(body))
	request.Header.Set("X-Consumer-Username", merchant)
	recorder := httptest.NewRecorder()
	Handler(store).ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

func TestPaymentBelongsToItsMerchant(t *testing.T) {
	id := uuid.NewString()
	store := &fakeStore{payments: []payment.Payment{
		{ID: id, MerchantID: "demo", Amount: 5_000_000_000, Status: "approved"}}}
	query := `{payment(id: "` + id + `") {amount status responseCode}}`

	want := `{"data":{"payment":{"amount":"5000000000","status":"APPROVED","responseCode":null}}}`
	if _, body := ask(t, store, "demo", query); strings.TrimSpace(body) != want {
		t.Fatalf("got %s", body)
	}
	if _, body := ask(t, store, "other", query); strings.TrimSpace(body) != `{"data":{"payment":null}}` {
		t.Fatalf("another merchant got %s", body)
	}
	if status, _ := ask(t, store, "", query); status != http.StatusUnauthorized {
		t.Fatalf("no merchant: got %d", status)
	}
}

func TestPaymentsArePaged(t *testing.T) {
	store := &fakeStore{}
	for range 3 {
		store.payments = append(store.payments, payment.Payment{ID: uuid.NewString(), MerchantID: "demo", Status: "declined"})
	}
	_, body := ask(t, store, "demo", `{payments(first: 2, status: DECLINED) {nodes {id} next}}`)
	var page struct {
		Data struct {
			Payments struct {
				Nodes []struct{ ID string }
				Next  string
			}
		}
	}
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatal(err)
	}
	if got := page.Data.Payments; len(got.Nodes) != 2 || got.Next != store.payments[1].ID {
		t.Fatalf("got %s", body)
	}
	if store.filter.Status != "declined" {
		t.Fatalf("status filter was %q", store.filter.Status)
	}
}

func TestBadRequestsAreRefused(t *testing.T) {
	for _, query := range []string{
		`{payments(first: 101) {next}}`,
		`{payments(first: -1) {next}}`,
		`{payments(after: "1 or 1") {next}}`,
		`{payments(status: LOST) {next}}`,
		`{payments {nodes {merchantId}}}`,
	} {
		if _, body := ask(t, &fakeStore{}, "demo", query); !strings.Contains(body, `"errors"`) {
			t.Errorf("%s: got %s", query, body)
		}
	}
}

func TestDatabaseErrorsStayInside(t *testing.T) {
	_, body := ask(t, &fakeStore{err: errors.New("secret host")}, "demo", `{payments {next}}`)
	if !strings.Contains(body, "internal error") || strings.Contains(body, "secret host") {
		t.Fatalf("got %s", body)
	}
}
