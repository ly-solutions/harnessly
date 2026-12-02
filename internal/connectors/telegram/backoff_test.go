package telegram

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/notifybots"
)

func TestBackoff(t *testing.T) {
	if d, msg := backoff(&notifybots.APIError{Code: 429, Reason: notifybots.ReasonRateLimited, RetryAfter: 17}, 1); d != 17*time.Second || !strings.Contains(msg, "17s") {
		t.Fatalf("429 waits retry_after: %s %q", d, msg)
	}
	if d, msg := backoff(&notifybots.APIError{Code: 409, Reason: notifybots.ReasonRejected}, 1); d != pause || !strings.Contains(msg, "Another client") {
		t.Fatalf("409: %s %q", d, msg)
	}
	// Longer each time, at most a minute.
	if d, _ := backoff(&notifybots.APIError{Code: 409}, 10); d != backoffMax {
		t.Fatalf("grows to the ceiling: %s", d)
	}
	if d, _ := backoff(&notifybots.APIError{Code: 409}, 2); d != 2*pause {
		t.Fatalf("doubles: %s", d)
	}
	// A first network hiccup is not shown; a third in a row is.
	if _, msg := backoff(errors.New("dial: refused"), 1); msg != "" {
		t.Fatalf("hiccup: %q", msg)
	}
	if _, msg := backoff(errors.New("dial: refused"), 3); msg == "" {
		t.Fatal("three in a row are said")
	}
}
