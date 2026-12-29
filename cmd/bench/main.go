package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	target := flag.String("url", "http://localhost:18000/v1/payments", "payment endpoint")
	workers := flag.Int("workers", 32, "concurrent clients")
	duration := flag.Duration("duration", 30*time.Second, "test length")
	flag.Parse()
	log.SetFlags(0)

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, "postgres://switch:"+os.Getenv("POSTGRES_PASSWORD")+"@localhost:15432/switch")
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	var started time.Time
	if err := pool.QueryRow(ctx, `select now()`).Scan(&started); err != nil {
		log.Fatal(err)
	}

	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{MaxIdleConnsPerHost: *workers},
	}
	var mu sync.Mutex
	var latencies []time.Duration
	statuses := map[int]int{}
	begin := time.Now()
	var group sync.WaitGroup
	for range *workers {
		group.Go(func() {
			for time.Since(begin) < *duration {
				sent := time.Now()
				status := send(client, *target)
				elapsed := time.Since(sent)
				mu.Lock()
				statuses[status]++
				if status == http.StatusCreated {
					latencies = append(latencies, elapsed)
				}
				mu.Unlock()
			}
		})
	}
	group.Wait()
	elapsed := time.Since(begin)
	if len(latencies) == 0 {
		log.Fatalf("no payment succeeded: %v", statuses)
	}
	slices.Sort(latencies)
	fmt.Printf("clients            %d\n", *workers)
	fmt.Printf("responses          %v\n", statuses)
	fmt.Printf("throughput         %.0f payments/s\n", float64(len(latencies))/elapsed.Seconds())
	fmt.Printf("latency            p50 %s  p95 %s  p99 %s\n", at(latencies, 50), at(latencies, 95), at(latencies, 99))

	drain := time.Now()
	var approved, posted int
	for {
		err := pool.QueryRow(ctx, `select count(*), count(e.payment_id)
			from payments.payments p
			left join (select distinct payment_id from ledger.entries) e on e.payment_id = p.id
			where p.status = 'approved' and p.created_at >= $1`, started).Scan(&approved, &posted)
		if err != nil {
			log.Fatal(err)
		}
		if approved == posted || time.Since(drain) > 5*time.Minute {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	fmt.Printf("ledger caught up   %s after the last request\n", time.Since(drain).Round(100*time.Millisecond))
	fmt.Printf("approved / posted  %d / %d\n", approved, posted)

	var p50, p99 float64
	var imbalance int64
	err = pool.QueryRow(ctx, `select
			percentile_cont(0.5) within group (order by lag),
			percentile_cont(0.99) within group (order by lag),
			(select coalesce(sum(amount), 0)::bigint from ledger.entries)
		from (
			select extract(epoch from ev.processed_at - p.updated_at)::float8 * 1000 as lag
			from payments.payments p
			join (select distinct payment_id, event_id from ledger.entries) e on e.payment_id = p.id
			join ledger.processed_events ev on ev.event_id = e.event_id
			where p.created_at >= $1
		) lags`, started).Scan(&p50, &p99, &imbalance)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("commit to ledger   p50 %.0f ms  p99 %.0f ms\n", p50, p99)
	fmt.Printf("ledger imbalance   %d\n", imbalance)
	if approved != posted || imbalance != 0 {
		os.Exit(1)
	}
}

func send(client *http.Client, target string) int {
	request, err := http.NewRequest(http.MethodPost, target,
		strings.NewReader(`{"card_number":"4111111111111111","amount":100,"currency":"PKR"}`))
	if err != nil {
		return 0
	}
	request.Header.Set("apikey", os.Getenv("DEMO_MERCHANT_KEY"))
	request.Header.Set("Idempotency-Key", uuid.NewString())
	response, err := client.Do(request)
	if err != nil {
		return 0
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	return response.StatusCode
}

func at(sorted []time.Duration, percentile int) time.Duration {
	return sorted[(len(sorted)-1)*percentile/100].Round(100 * time.Microsecond)
}
