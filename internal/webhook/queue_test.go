package webhook

import (
	"testing"
	"time"
)

func TestNextQueue(t *testing.T) {
	delays := []time.Duration{time.Second, 5 * time.Second}
	for attempt, want := range map[int]string{
		1: "webhooks.retry.1s",
		2: "webhooks.retry.5s",
		3: DeadQueue,
	} {
		if got := NextQueue(attempt, delays); got != want {
			t.Errorf("attempt %d: got %s, want %s", attempt, got, want)
		}
	}
}
