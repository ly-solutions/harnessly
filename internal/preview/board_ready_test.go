package preview

import (
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"
)

type coldBoardTransport int

func (n *coldBoardTransport) RoundTrip(*http.Request) (*http.Response, error) {
	*n++
	if *n == 1 {
		return nil, syscall.ECONNREFUSED
	}
	return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
}

func TestColdBoardRetry(t *testing.T) {
	for _, c := range []struct {
		method, path string
		local        bool
		want         int
	}{
		{"GET", "/a/shop/p/slide.dc.html", true, 2},
		{"POST", "/a/shop/p/slide.dc.html", true, 1},
		{"GET", "/a/shop/p/slide.dc.html", false, 1},
		{"GET", "/admin", true, 1},
	} {
		var n coldBoardTransport
		req := httptest.NewRequest(c.method, "http://localhost/", nil)
		req.URL.Opaque = c.path
		res, err := roundTripReady(&n, req, c.local)
		if int(n) != c.want || (err == nil) != (c.want == 2) {
			t.Fatalf("calls=%d err=%v for %+v", n, err, c)
		}
		if res != nil {
			res.Body.Close()
		}
	}
}
