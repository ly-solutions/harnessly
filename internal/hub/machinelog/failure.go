// Package machinelog records machine failures without forwarding CLI output or request data.
package machinelog

import (
	"errors"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

var (
	version      = regexp.MustCompile(`^v?[0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}$`)
	deviceStatus = regexp.MustCompile(`device code request failed with status:? ([45][0-9]{2})\b`)
)

func failure(log *slog.Logger, m store.Machine, provider, stage, reason string, extra ...any) {
	switch provider {
	case hubproto.ProviderClaude, hubproto.ProviderCodex, hubproto.ProviderGemini, hubproto.ProviderAntigravity:
	default:
		provider = "other"
	}
	attrs := []any{"machine", m.ID, "provider", provider, "stage", stage, "reason", reason}
	if version.MatchString(m.AgentVersion) {
		attrs = append(attrs, "agent_version", m.AgentVersion)
	}
	log.Warn("machine_operation_failed", append(attrs, extra...)...)
}

// Login accepts only terminal failures. Error may contain codes, URLs and arbitrary terminal output.
func Login(log *slog.Logger, m store.Machine, l hubproto.Login) {
	if l.State != hubproto.LoginFailed && l.State != hubproto.LoginExpired {
		return
	}
	var extra []any
	if l.Status != nil && l.Status.Version != nil && version.MatchString(*l.Status.Version) {
		extra = append(extra, "cli_version", *l.Status.Version)
	}
	stage, reason := "login", l.State
	if l.State == hubproto.LoginFailed && l.Error != nil {
		msg := strings.ToLower(*l.Error)
		switch {
		case strings.Contains(msg, "device code request failed"):
			stage = "device_code"
			if match := deviceStatus.FindStringSubmatch(msg); match != nil {
				status, _ := strconv.Atoi(match[1])
				extra = append(extra, "http_status", status)
				reason = "http_error"
				switch status {
				case 403:
					reason = "forbidden"
				case 429:
					reason = "rate_limited"
				}
			}
		case strings.Contains(msg, "workspace routing discovery failed"):
			reason = "workspace_routing"
		case strings.Contains(msg, "no such host"):
			reason = "dns"
		case strings.Contains(msg, "x509:"):
			reason = "tls"
		case strings.Contains(msg, "timed out"), strings.Contains(msg, "timeout"):
			reason = "timeout"
		}
	}
	failure(log, m, l.Provider, stage, reason, extra...)
}

// Relay keeps Hub response codes separate from HTTP responses reported by a CLI.
func Relay(log *slog.Logger, m store.Machine, provider, op string, err error) {
	var he *httpx.Error
	reason := "machine_error"
	if errors.As(err, &he) {
		switch he.Code {
		case "machine_offline", "machine_timeout", "login_running", "machine_policy", "provider_off", "rate_limited", "invalid_request":
			reason = he.Code
		}
		failure(log, m, provider, op, reason, "hub_status", he.Status)
		return
	}
	failure(log, m, provider, op, reason)
}

func Check(log *slog.Logger, m store.Machine, provider string, c hubproto.ProviderCheck) {
	if c.Verdict != hubproto.VerdictNetwork && c.Verdict != hubproto.VerdictRejected {
		return
	}
	var extra []any
	if c.Via == "proxy" || c.Via == "direct" {
		extra = append(extra, "via", c.Via)
	}
	if c.Status != nil && *c.Status >= 100 && *c.Status <= 599 {
		extra = append(extra, "http_status", *c.Status)
	}
	failure(log, m, provider, hubproto.OpProviderCheck, c.Verdict, extra...)
}

func Job(log *slog.Logger, m store.Machine, j hubproto.Job) {
	if j.State != hubproto.JobFailed {
		return
	}
	var provider string
	if j.Provider != nil {
		provider = *j.Provider
	}
	failure(log, m, provider, "install", "failed")
}
