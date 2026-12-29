package webhook

import (
	"testing"
	"time"
)

func TestVerify(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"id":"1"}`)
	header := Sign("secret", now, body)

	cases := map[string]struct {
		secret string
		header string
		now    time.Time
		body   string
		want   bool
	}{
		"valid":          {"secret", header, now, string(body), true},
		"wrong secret":   {"other", header, now, string(body), false},
		"changed body":   {"secret", header, now, `{"id":"2"}`, false},
		"replayed later": {"secret", header, now.Add(6 * time.Minute), string(body), false},
		"malformed":      {"secret", "v1=abc", now, string(body), false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := Verify(c.secret, c.header, c.now, []byte(c.body)); got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}
