package providers

import (
	"net/url"
	"strings"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// WithRouteEffort fills in the documented default for an ID-only list on QwenCloud's own
// Messages or OpenAI-compatible endpoint. Gateways and explicit capabilities keep their own contract.
// https://docs.qwencloud.com/developer-guides/getting-started/latest-model
func (m Model) WithRouteEffort(base, api string) Model {
	if !m.EffortUnknown || m.ID != "qwen4-max" {
		return m
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return m
	}
	host := strings.ToLower(u.Host)
	if !strings.HasSuffix(host, ".maas.qwencloudapi.com") && host != "maas.qwencloudapi.com" &&
		!strings.HasSuffix(host, ".maas.aliyuncs.com") && host != "dashscope-intl.aliyuncs.com" && host != "dashscope.aliyuncs.com" &&
		host != "coding-intl.dashscope.aliyuncs.com" {
		return m
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	switch api {
	case "anthropic":
		if strings.TrimSuffix(path, "/v1") != "/apps/anthropic" {
			return m
		}
	case "openai", "openai-responses":
		if path != "/compatible-mode/v1" {
			return m
		}
	default:
		return m
	}
	m.Efforts = []wire.Effort{wire.EffortLow, wire.EffortHigh, wire.EffortXHigh}
	m.DefaultEffort = wire.EffortHigh
	m.EffortUnknown = false
	return m
}
