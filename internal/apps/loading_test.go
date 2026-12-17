package apps

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackageLoadingImage(t *testing.T) {
	dir := scaffold(t, "acme.demo", "chat")
	path := filepath.Join(dir, loadingPath)
	read := func() string {
		t.Helper()
		p, ps := CachedPackage(dir)
		if p == nil || len(ps.Errors()) != 0 {
			t.Fatalf("optional art broke app: %v", ps)
		}
		return p.LoadingImage
	}
	if read() != "" {
		t.Fatal("unexpected default artwork")
	}
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 42 24"><circle r="5"><animate attributeName="r" values="3;5;3" dur="1s"/></circle></svg>`
	for _, bad := range []string{"<html/>", svg + svg, svg[:60], strings.Replace(svg, "<circle", "<circle onclick=\"x\"", 1), strings.Replace(svg, "<circle", "<script/><circle", 1), strings.Repeat(" ", maxLoadingBytes) + svg} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if read() != "" {
			t.Fatal("invalid image accepted")
		}
	}
	if err := os.WriteFile(path, []byte(svg), 0600); err != nil {
		t.Fatal(err)
	}
	if read() != "data:image/svg+xml;base64,"+base64.StdEncoding.EncodeToString([]byte(svg)) {
		t.Fatal("image did not round trip")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if read() != "" {
		t.Fatal("stale loading image")
	}
}
