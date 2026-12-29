// Read-only MCP server: lets an assistant look up payments through the gateway.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/usman-faisal/payment-switch/internal/payment"
	"github.com/usman-faisal/payment-switch/internal/platform"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	g := gateway{
		url:    platform.Env("GATEWAY_URL", "http://localhost:18000"),
		key:    os.Getenv("DEMO_MERCHANT_KEY"),
		client: &http.Client{Timeout: 5 * time.Second},
	}
	if err := newServer(g).Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

type gateway struct {
	url, key string
	client   *http.Client
}

type listInput struct {
	Status string `json:"status,omitempty" jsonschema:"pending, approved, declined, reversing or reversed; empty for all"`
	After  string `json:"after,omitempty" jsonschema:"the next value of the previous page"`
	Limit  int    `json:"limit,omitempty" jsonschema:"1 to 100, 20 if not given"`
}

type listOutput struct {
	Data []payment.Payment `json:"data"`
	Next string            `json:"next"`
}

type getInput struct {
	ID string `json:"id" jsonschema:"payment id, a UUID"`
}

func newServer(g gateway) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "payment-switch", Version: "0.1.0"}, nil)
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_payments",
		Description: "List the merchant's payments, newest first. Amounts are in minor units.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listInput) (*mcp.CallToolResult, listOutput, error) {
		query := url.Values{"status": {in.Status}, "after": {in.After}}
		if in.Limit != 0 {
			query.Set("limit", strconv.Itoa(in.Limit))
		}
		var out listOutput
		err := g.get(ctx, "/v1/payments?"+query.Encode(), &out)
		return nil, out, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_payment",
		Description: "Get one payment by id. A reversing payment got no answer from the issuer and is being cancelled.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getInput) (*mcp.CallToolResult, payment.Payment, error) {
		var out payment.Payment
		if uuid.Validate(in.ID) != nil {
			return nil, out, errors.New("id must be a UUID")
		}
		err := g.get(ctx, "/v1/payments/"+in.ID, &out)
		return nil, out, err
	})
	return server
}

func (g gateway) get(ctx context.Context, path string, out any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, g.url+path, nil)
	if err != nil {
		return err
	}
	request.Header.Set("apikey", g.key)
	response, err := g.client.Do(request)
	if err != nil {
		return errors.New("the gateway did not answer")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &failure)
		return fmt.Errorf("gateway answered %d %s", response.StatusCode, failure.Error)
	}
	return json.Unmarshal(body, out)
}
