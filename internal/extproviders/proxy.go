package extproviders

import (
	"net/http"
	"net/url"
	"strings"
)

// An account may reach its provider through an HTTP proxy of its own (a key bought for a region the machine is not in):
// the check, the runtime's relay and the agent's launch (HTTPS_PROXY, HTTP_PROXY) all go through it. "" is the
// machine's own network settings.

// CleanProxy is a proxy address as kept: http, https or socks5(h) with a host, nothing after it.
func CleanProxy(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > MaxURL || u.Host == "" || u.Hostname() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", refuse(ReasonBadProxy)
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", refuse(ReasonBadProxy)
	}
	u.Path = ""
	return u.String(), nil
}

// ShownProxy is the proxy as the page shows it: a password in it is not sent back.
func ShownProxy(proxy string) string {
	u, err := url.Parse(proxy)
	if err != nil || proxy == "" {
		return proxy
	}
	if _, set := u.User.Password(); set {
		u.User = url.UserPassword(u.User.Username(), "***")
	}
	return u.String()
}

// ProxyTransport is a transport through proxy; through the machine's settings when it is "" or not an address.
func ProxyTransport(proxy string) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if u, err := url.Parse(proxy); err == nil && proxy != "" {
		t.Proxy = http.ProxyURL(u)
	}
	return t
}

// ProxyEnv are the variables an agent launched on the account takes for its proxy; nil for none. The runtime on this
// machine (the relay of an OpenAI-compatible account, the hooks) stays reached directly.
func ProxyEnv(proxy string) map[string]string {
	if proxy == "" {
		return nil
	}
	return map[string]string{"HTTPS_PROXY": proxy, "HTTP_PROXY": proxy, "NO_PROXY": "localhost,127.0.0.1,::1"}
}
