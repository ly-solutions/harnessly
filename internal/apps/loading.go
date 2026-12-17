package apps

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
)

const loadingPath = "harnessly/loading.svg"
const maxLoadingBytes = 16 << 10

// The installed-app list carries the artwork so the host can paint it before the
// view starts. It is an image only: never inject package markup into the host.
func (p *Package) readLoading() (string, error) {
	root, err := os.OpenRoot(p.Dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Lstat(loadingPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("expected a regular SVG file")
	}
	file, err := root.Open(loadingPath)
	if err != nil {
		return "", err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxLoadingBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxLoadingBytes {
		return "", errors.New("loading image exceeds 16 KiB")
	}
	if !validLoadingSVG(raw) {
		return "", errors.New("expected a self-contained SVG image without scripts")
	}
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(raw), nil
}

// Check the shape of the document for author feedback. Image-mode rendering,
// rather than this validation, isolates the SVG from the page.
func validLoadingSVG(raw []byte) bool {
	d := xml.NewDecoder(bytes.NewReader(raw))
	depth := 0
	seen := false
	for {
		t, err := d.Token()
		if err == io.EOF {
			return seen && depth == 0
		}
		if err != nil {
			return false
		}
		switch v := t.(type) {
		case xml.StartElement:
			if depth == 0 {
				if seen || v.Name.Local != "svg" || v.Name.Space != "http://www.w3.org/2000/svg" {
					return false
				}
				seen = true
			}
			depth++
			switch strings.ToLower(v.Name.Local) {
			case "script", "foreignobject":
				return false
			}
			for _, a := range v.Attr {
				k := strings.ToLower(a.Name.Local)
				if strings.HasPrefix(k, "on") || k == "href" && !strings.HasPrefix(a.Value, "#") {
					return false
				}
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(v)) != 0 {
				return false
			}
		case xml.Directive:
			return false
		case xml.ProcInst:
			if seen || v.Target != "xml" {
				return false
			}
		}
	}
}
