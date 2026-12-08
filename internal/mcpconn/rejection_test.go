package mcpconn

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestRPCInvalidArgumentsPreservesSafeReason(t *testing.T) {
	header := http.Header{"Authorization": {"Bearer short-secret"}}
	_, ok, err := reply([]byte(`{"jsonrpc":"2.0","id":9,"error":{"code":-32602,"message":"Missing title (short-secret)"}}`), 9, header)
	if !ok || !errors.Is(err, ErrBadRequest) || !strings.Contains(err.Error(), "Missing title") || strings.Contains(err.Error(), "short-secret") {
		t.Fatalf("reply = %t, %v", ok, err)
	}
	if errors.Is(toolOutcome(err), ErrOutcomeUnknown) {
		t.Fatal("a validation rejection is a known outcome")
	}
}

func TestAPIRejectionHint(t *testing.T) {
	msg := apiErrorDetail([]byte(`{"error":{"message":"Wrong project"},"code":400}`))
	if msg != "Wrong project" {
		t.Fatalf("reason = %q", msg)
	}
	got := apiFailure(APIAnswer{Status: 429, safeFailure: "Quota exceeded"})
	for _, part := range []string{"429", "Quota exceeded", "Wait before retrying"} {
		if !strings.Contains(got, part) {
			t.Fatalf("missing %q in %q", part, got)
		}
	}
	got = apiFailure(APIAnswer{Status: 429, retryAfter: "17"})
	if !strings.Contains(got, "Retry after 17 s") {
		t.Fatalf("missing retry duration in %q", got)
	}

}
