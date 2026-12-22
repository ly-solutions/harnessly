package sources

import (
	"errors"
	"net/http"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// A read that found its machine away is tried again; a read that was refused or failed is not.
func TestWatchOutage(t *testing.T) {
	coded := func(code string) error { return httpx.New(http.StatusServiceUnavailable, code, "x") }
	for name, c := range map[string]struct {
		res  hubproto.ConnCallResult
		err  error
		want error
	}{
		"offline":       {err: coded(hubproto.ConnOffline), want: watchspec.ErrOffline},
		"moving":        {err: coded(hubproto.ConnMoving), want: watchspec.ErrOffline},
		"no holder":     {err: coded(hubproto.ConnNoHolder), want: watchspec.ErrOffline},
		"no answer":     {err: coded(hubproto.ConnUnknown), want: watchspec.ErrNoAnswer},
		"not bound yet": {res: hubproto.ConnCallResult{Outcome: hubproto.CallNotHolder}, want: watchspec.ErrNoAnswer},
		"ok":            {res: hubproto.ConnCallResult{Outcome: hubproto.CallOK}},
		"tool failed":   {res: hubproto.ConnCallResult{Outcome: hubproto.CallFailed}},
		"changed":       {err: coded(hubproto.ConnChanged)},
		"not found":     {err: coded(hubproto.ConnNoConnection)},
		"other":         {err: errors.New("x")},
	} {
		if got := watchOutage(c.res, c.err); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
