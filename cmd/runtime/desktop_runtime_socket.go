package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

// An optional private listener for the machine agent. The existing loopback
// HTTP listener remains the local transport for installed CLI hooks and MCP.
func desktopRuntimeListener(path string) (net.Listener, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("desktop runtime socket path must be absolute")
	}
	info, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("desktop runtime socket needs a private directory")
	}
	address := &net.UnixAddr{Name: path, Net: "unix"}
	listener, err := net.ListenUnix("unix", address)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}

func desktopRuntimeHandler(handler http.Handler, cliPort int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The socket is only reachable by the user running this runtime.
		r.RemoteAddr = "127.0.0.1:0"
		if r.URL.Path == "/api/health" {
			w.Header().Set("X-Harnessly-CLI-Port", strconv.Itoa(cliPort))
		}
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), desktopSocketContext{}, true)))
	})
}
