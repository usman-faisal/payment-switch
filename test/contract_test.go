//go:build e2e

package test

import (
	"net/http"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
	"github.com/google/uuid"

	"github.com/usman-faisal/payment-switch/api"
)

var contract = sync.OnceValues(func() (routers.Router, error) {
	spec, err := api.Load()
	if err != nil {
		return nil, err
	}
	return gorillamux.NewRouter(spec)
})

// matchContract fails the test when a response differs from api/openapi.yaml.
func matchContract(t *testing.T, request *http.Request, response *http.Response, body []byte) {
	t.Helper()
	router, err := contract()
	if err != nil {
		t.Fatal(err)
	}
	route, params, err := router.FindRoute(request)
	if err != nil {
		t.Fatalf("%s %s is not in the contract: %v", request.Method, request.URL.Path, err)
	}
	input := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: request, PathParams: params, Route: route},
		Status:                 response.StatusCode,
		Header:                 response.Header,
		Options:                &openapi3filter.Options{IncludeResponseStatus: true},
	}
	if err := openapi3filter.ValidateResponse(request.Context(), input.SetBodyBytes(body)); err != nil {
		t.Errorf("%s %s breaks the contract: %v", request.Method, request.URL.Path, err)
	}
}

func TestErrorsMatchContract(t *testing.T) {
	valid := map[string]any{"card_number": approvedCard, "amount": 100, "currency": "PKR"}
	unknownCurrency := map[string]any{"card_number": approvedCard, "amount": 100, "currency": "XXX"}
	for name, c := range map[string]struct {
		method, path, key string
		body              any
		want              int
	}{
		"no idempotency key": {http.MethodPost, "/v1/payments", "", valid, http.StatusBadRequest},
		"unknown currency":   {http.MethodPost, "/v1/payments", uuid.NewString(), unknownCurrency, http.StatusUnprocessableEntity},
		"bad filter":         {http.MethodGet, "/v1/payments?limit=0", "", nil, http.StatusBadRequest},
		"unknown payment":    {http.MethodGet, "/v1/payments/" + uuid.NewString(), "", nil, http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			headers := map[string]string{"apikey": merchantKey()}
			if c.key != "" {
				headers["Idempotency-Key"] = c.key
			}
			if status, _, data := call(t, c.method, gateway+c.path, c.body, headers); status != c.want {
				t.Fatalf("got %d %s", status, data)
			}
		})
	}
}
