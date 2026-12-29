package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const id = "0b0e7f0e-6d7e-4c57-9d5e-0a4b1f6f3c11"

func connect(t *testing.T, handler http.HandlerFunc) *mcp.ClientSession {
	t.Helper()
	backend := httptest.NewServer(handler)
	t.Cleanup(backend.Close)
	clientSide, serverSide := mcp.NewInMemoryTransports()
	server := newServer(gateway{url: backend.URL, key: "secret", client: backend.Client()})
	if _, err := server.Connect(context.Background(), serverSide, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(context.Background(), clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestToolsReadThroughTheGateway(t *testing.T) {
	session := connect(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("apikey") != "secret" {
			t.Error("no API key sent")
		}
		payment := `{"id":"` + id + `","status":"approved","amount":500,"created_at":"2026-12-29T10:00:00Z"}`
		if r.URL.Path == "/v1/payments" {
			if r.URL.Query().Get("status") != "approved" {
				t.Errorf("got query %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"data":[` + payment + `],"next":""}`))
			return
		}
		_, _ = w.Write([]byte(payment))
	})

	for name, arguments := range map[string]map[string]any{
		"list_payments": {"status": "approved"},
		"get_payment":   {"id": id},
	} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: arguments})
		if err != nil || result.IsError {
			t.Fatalf("%s: %v %+v", name, err, result)
		}
		var out struct {
			ID   string
			Data []struct{ ID string }
		}
		encoded, _ := json.Marshal(result.StructuredContent)
		if err := json.Unmarshal(encoded, &out); err != nil {
			t.Fatal(err)
		}
		if out.ID != id && (len(out.Data) != 1 || out.Data[0].ID != id) {
			t.Errorf("%s returned %s", name, encoded)
		}
	}
}

func TestBadInputNeverReachesTheGateway(t *testing.T) {
	session := connect(t, func(http.ResponseWriter, *http.Request) { t.Error("gateway was called") })
	result, err := session.CallTool(context.Background(),
		&mcp.CallToolParams{Name: "get_payment", Arguments: map[string]any{"id": "../admin"}})
	if err != nil || !result.IsError {
		t.Fatalf("got %+v, %v", result, err)
	}
}
