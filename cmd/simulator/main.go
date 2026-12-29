package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/usman-faisal/payment-switch/internal/iso8583"
	"github.com/usman-faisal/payment-switch/internal/platform"
	"github.com/usman-faisal/payment-switch/internal/webhook"
)

const (
	declinedCard = "4000000000000002"
	silentCard   = "4000000000000044"
)

func main() {
	platform.Main("simulator", run)
}

func run(ctx context.Context) error {
	listener, err := net.Listen("tcp", platform.Env("ISSUER_LISTEN", ":8583"))
	if err != nil {
		return err
	}
	defer listener.Close()
	latency := platform.Duration("ISSUER_LATENCY", 5*time.Millisecond)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go issuer(conn, latency)
		}
	}()

	m := &merchant{secret: platform.Env("WEBHOOK_SECRET", ""), failures: map[string]int{}, received: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhooks", m.receive)
	mux.HandleFunc("PUT /failures/{amount}/{count}", m.fail)
	mux.HandleFunc("GET /received/{payment}", m.count)
	mux.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {})
	return platform.Serve(ctx, platform.Env("LISTEN", ":8090"), mux)
}

func issuer(conn net.Conn, latency time.Duration) {
	defer conn.Close()
	var mu sync.Mutex
	for {
		request, err := iso8583.ReadFrame(conn)
		if err != nil {
			if err != io.EOF {
				slog.Warn("issuer connection", "error", err)
			}
			return
		}
		card := request.Get(2)
		if request.MTI == "0200" && card == silentCard {
			continue
		}
		go func() {
			time.Sleep(latency)
			response := iso8583.New(request.MTI[:2] + "10")
			for _, field := range []int{3, 4, 7, 11, 37, 41, 49} {
				response.Set(field, request.Get(field))
			}
			response.Set(39, "00")
			if card == declinedCard {
				response.Set(39, "05")
			}
			mu.Lock()
			defer mu.Unlock()
			if err := iso8583.WriteFrame(conn, response); err != nil {
				slog.Warn("issuer reply", "error", err)
			}
		}()
	}
}

type merchant struct {
	secret string

	mu       sync.Mutex
	failures map[string]int
	received map[string]int
}

func (m *merchant) receive(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil || !webhook.Verify(m.secret, r.Header.Get("Webhook-Signature"), time.Now(), body) {
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}
	var event struct {
		Data struct {
			ID     string `json:"id"`
			Amount int64  `json:"amount"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		http.Error(w, "bad event", http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	amount := strconv.FormatInt(event.Data.Amount, 10)
	if m.failures[amount] > 0 {
		m.failures[amount]--
		http.Error(w, "try later", http.StatusServiceUnavailable)
		return
	}
	m.received[event.Data.ID]++
}

func (m *merchant) fail(w http.ResponseWriter, r *http.Request) {
	count, err := strconv.Atoi(r.PathValue("count"))
	if err != nil {
		http.Error(w, "bad count", http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failures[r.PathValue("amount")] = count
}

func (m *merchant) count(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = json.NewEncoder(w).Encode(m.received[r.PathValue("payment")])
}
