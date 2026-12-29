package issuer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/usman-faisal/payment-switch/internal/iso8583"
)

func listen(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go handle(conn)
		}
	}()
	return listener.Addr().String()
}

func request(reference string) *iso8583.Message {
	return iso8583.New("0200").Set(11, "1").Set(37, reference)
}

func TestResponsesOutOfOrderReachTheRightCaller(t *testing.T) {
	const callers = 20
	address := listen(t, func(conn net.Conn) {
		received := make([]*iso8583.Message, 0, callers)
		for range callers {
			m, err := iso8583.ReadFrame(conn)
			if err != nil {
				return
			}
			received = append(received, m)
		}
		for i := len(received) - 1; i >= 0; i-- {
			received[i].MTI = "0210"
			_ = iso8583.WriteFrame(conn, received[i])
		}
	})
	client := NewClient(address)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var group sync.WaitGroup
	for i := range callers {
		group.Go(func() {
			reference := fmt.Sprintf("%012d", i)
			response, err := client.Send(ctx, request(reference))
			if err != nil {
				t.Error(err)
				return
			}
			if response.Get(37) != reference {
				t.Errorf("got %s, want %s", response.Get(37), reference)
			}
		})
	}
	group.Wait()
}

func TestTimeoutThenReconnect(t *testing.T) {
	count := 0
	var mu sync.Mutex
	address := listen(t, func(conn net.Conn) {
		mu.Lock()
		count++
		first := count == 1
		mu.Unlock()
		m, err := iso8583.ReadFrame(conn)
		if err != nil {
			return
		}
		if first {
			time.Sleep(100 * time.Millisecond)
			conn.Close()
			return
		}
		m.MTI = "0210"
		_ = iso8583.WriteFrame(conn, m)
	})
	client := NewClient(address)

	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := client.Send(short, request("A")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want a timeout", err)
	}
	time.Sleep(200 * time.Millisecond)

	ctx, cancelLong := context.WithTimeout(context.Background(), time.Second)
	defer cancelLong()
	if _, err := client.Send(ctx, request("B")); err != nil {
		t.Fatalf("after reconnect: %v", err)
	}
}
