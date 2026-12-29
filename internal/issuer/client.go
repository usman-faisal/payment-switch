package issuer

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/usman-faisal/payment-switch/internal/iso8583"
)

var ErrDisconnected = errors.New("issuer: connection lost")

type Client struct {
	address string

	mu      sync.Mutex
	conn    net.Conn
	waiting map[string]chan *iso8583.Message
}

func NewClient(address string) *Client {
	return &Client{address: address, waiting: map[string]chan *iso8583.Message{}}
}

func (c *Client) Send(ctx context.Context, request *iso8583.Message) (*iso8583.Message, error) {
	key := correlation(request)
	reply := make(chan *iso8583.Message, 1)

	if err := c.write(ctx, key, reply, request); err != nil {
		return nil, err
	}
	select {
	case response, ok := <-reply:
		if !ok {
			return nil, ErrDisconnected
		}
		return response, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.waiting, key)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *Client) write(ctx context.Context, key string, reply chan *iso8583.Message, request *iso8583.Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		dialer := net.Dialer{Timeout: 2 * time.Second}
		conn, err := dialer.DialContext(ctx, "tcp", c.address)
		if err != nil {
			return err
		}
		c.conn = conn
		go c.read(conn)
	}
	c.waiting[key] = reply
	_ = c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := iso8583.WriteFrame(c.conn, request); err != nil {
		delete(c.waiting, key)
		c.conn.Close()
		return err
	}
	return nil
}

func (c *Client) read(conn net.Conn) {
	for {
		response, err := iso8583.ReadFrame(conn)
		if err != nil {
			c.disconnect(conn)
			return
		}
		key := correlation(response)
		c.mu.Lock()
		reply, ok := c.waiting[key]
		delete(c.waiting, key)
		c.mu.Unlock()
		if ok {
			reply <- response
		}
	}
}

func (c *Client) disconnect(conn net.Conn) {
	conn.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != conn {
		return
	}
	c.conn = nil
	for key, reply := range c.waiting {
		close(reply)
		delete(c.waiting, key)
	}
}

func correlation(m *iso8583.Message) string {
	return m.MTI[:2] + m.Get(37)
}
