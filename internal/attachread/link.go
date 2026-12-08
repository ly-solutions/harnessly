package attachread

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// A link is read like a browser would, with care: only http and https on the usual ports, never an address of this
// machine or of its network (the check is made on the address each connection is really made to, so a redirect or a
// name that turns into a private address is refused too), a short time, a small page.
const (
	pageMax     = 1500 << 10
	pageTimeout = 12 * time.Second
	linkGistMax = 1500
)

var errPrivate = errors.New("address is not public")

func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsValid() && !a.IsLoopback() && !a.IsPrivate() && !a.IsLinkLocalUnicast() && !a.IsLinkLocalMulticast() &&
		!a.IsMulticast() && !a.IsUnspecified() && !a.IsInterfaceLocalMulticast() &&
		!netip.MustParsePrefix("100.64.0.0/10").Contains(a) && !netip.MustParsePrefix("192.0.0.0/24").Contains(a) &&
		!netip.MustParsePrefix("198.18.0.0/15").Contains(a)
}

func safeClient() *http.Client {
	d := &net.Dialer{Timeout: 6 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || !publicAddr(ip) {
			return errPrivate
		}
		return nil
	}}
	return &http.Client{Timeout: pageTimeout, Transport: &http.Transport{DialContext: d.DialContext, Proxy: nil,
		TLSHandshakeTimeout: 6 * time.Second, ResponseHeaderTimeout: 8 * time.Second, DisableKeepAlives: true},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 4 {
				return errors.New("too many redirects")
			}
			return checkURL(req.URL)
		}}
}

func checkURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("not a web link")
	}
	if u.User != nil || u.Hostname() == "" {
		return errors.New("odd link")
	}
	switch u.Port() {
	case "", "80", "443", "8080", "8443":
	default:
		return errors.New("odd port")
	}
	h := strings.ToLower(u.Hostname())
	if h == "localhost" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".localhost") {
		return errPrivate
	}
	if ip, err := netip.ParseAddr(h); err == nil && !publicAddr(ip) {
		return errPrivate
	}
	return nil
}

// Page is what a web page says of itself.
type Page struct {
	Title, Desc, Body string
}

// link gives the title and the gist of the page behind a link. The source's own preview is free and comes first; the
// page is fetched for what the preview lacks.
func (r *run) link(ctx context.Context, it Item) (string, string, error) {
	u, err := url.Parse(it.URL)
	if err != nil {
		return "", "", err
	}
	var pg Page
	via := "preview"
	if err := checkURL(u); err != nil {
		return "", "", err
	}
	if p, ferr := fetchPage(ctx, it.URL); ferr == nil {
		pg, via = p, "page"
	} else if strings.TrimSpace(it.Preview) == "" {
		return "", "", ferr
	}
	var sb strings.Builder
	if pg.Title != "" {
		sb.WriteString("Заголовок: " + clip(oneLine(pg.Title), 200) + "\n")
	}
	if pg.Desc != "" {
		sb.WriteString("Описание: " + clip(oneLine(pg.Desc), 400) + "\n")
	}
	if p := strings.TrimSpace(it.Preview); p != "" && pg.Title == "" {
		sb.WriteString(p + "\n")
	}
	body := tidy(pg.Body)
	switch n := utf8.RuneCountInString(body); {
	case n == 0:
	case n <= 2000:
		sb.WriteString("Страница: " + body + "\n")
	default:
		m := r.e.Models.fill()
		sum, v, err := r.askChain(ctx, m.Text, "", summaryPrompt, []part{textPart(clip(body, 30000))}, 600, Link)
		if err != nil {
			sb.WriteString("Страница: " + clip(body, linkGistMax) + "\n")
		} else {
			sb.WriteString("Суть страницы: " + sum + "\n")
			via += "+" + v
		}
	}
	return strings.TrimSpace(sb.String()), via, nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func fetchPage(ctx context.Context, raw string) (Page, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return Page{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; HarnesslyLinkReader/1.0)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.8")
	req.Header.Set("Accept-Language", "ru,en;q=0.8")
	res, err := safeClient().Do(req)
	if err != nil {
		return Page{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Page{}, fmt.Errorf("page answered %d", res.StatusCode)
	}
	ct := strings.ToLower(res.Header.Get("Content-Type"))
	if ct != "" && !strings.Contains(ct, "html") && !strings.Contains(ct, "text/plain") {
		return Page{}, errors.New("not a page: " + ct)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, pageMax))
	if err != nil {
		return Page{}, err
	}
	if strings.Contains(ct, "text/plain") {
		return Page{Body: decodeText(b)}, nil
	}
	return pageText(strings.NewReader(decodeText(b))), nil
}

// pageText takes the title, the description and the visible text out of an HTML page.
func pageText(r io.Reader) Page {
	doc, err := html.Parse(r)
	if err != nil {
		return Page{}
	}
	var pg Page
	var sb strings.Builder
	skip := map[string]bool{"script": true, "style": true, "noscript": true, "svg": true, "nav": true, "footer": true, "header": true,
		"aside": true, "form": true, "iframe": true, "template": true}
	block := map[string]bool{"p": true, "div": true, "br": true, "li": true, "h1": true, "h2": true, "h3": true, "h4": true, "tr": true,
		"section": true, "article": true, "table": true, "ul": true, "ol": true, "pre": true, "blockquote": true}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "title":
				if pg.Title == "" && n.FirstChild != nil {
					pg.Title = strings.TrimSpace(n.FirstChild.Data)
				}
				return
			case "meta":
				var name, content string
				for _, a := range n.Attr {
					switch a.Key {
					case "name", "property":
						name = strings.ToLower(a.Val)
					case "content":
						content = a.Val
					}
				}
				switch name {
				case "og:title":
					if pg.Title == "" {
						pg.Title = content
					}
				case "description", "og:description":
					if pg.Desc == "" {
						pg.Desc = content
					}
				}
				return
			}
			if skip[n.Data] {
				return
			}
		}
		if n.Type == html.TextNode {
			if t := strings.TrimSpace(n.Data); t != "" {
				sb.WriteString(t + " ")
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode && block[n.Data] {
			sb.WriteString("\n")
		}
	}
	walk(doc)
	pg.Body = sb.String()
	return pg
}

func parseAddr(s string) (netip.Addr, error) { return netip.ParseAddr(s) }
