package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDesktopRuntimeServesAProtectedUnixSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("desktop helper uses Unix sockets")
	}
	dir, err := os.MkdirTemp("", "hl-sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "run")
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if listener, err := desktopRuntimeListener(path); err == nil {
		listener.Close()
		t.Fatal("accepted a directory readable by other users")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := desktopRuntimeListener(path)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: desktopRuntimeHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.RemoteAddr)
	}), 4567)}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost/api/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 || response.Header.Get("X-Harnessly-CLI-Port") != "4567" {
		t.Fatalf("socket health: %v", response)
	}
}
