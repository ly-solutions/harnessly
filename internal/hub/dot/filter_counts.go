package dot

import (
	"strings"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

func (r *FilterArmReport) countFilterDecision(v FilterVerdict) {
	if v.Model != "" {
		if r.ModelEvents == nil {
			r.ModelEvents = map[string]int{}
		}
		r.ModelEvents[v.Model]++
		if len(r.ModelEvents) > 1 {
			r.Model = "mixed"
		} else {
			r.Model = v.Model
		}
	}
	kind := v.unjudgedReason()
	if kind == "" {
		return
	}
	if r.FailureKinds == nil {
		r.FailureKinds = map[string]int{}
	}
	r.Failed++
	r.FailureKinds[kind]++
}

func filterErrorKind(raw string) string {
	msg := strings.ToLower(raw)
	switch {
	case strings.Contains(msg, "no p in"), strings.Contains(msg, "no segments in"), strings.Contains(msg, "no choices"):
		return "invalid_answer"
	case strings.Contains(msg, "no machine"), strings.Contains(msg, "not connected"):
		return "offline"
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline exceeded"), strings.Contains(msg, "timed out"):
		return "timeout"
	case strings.Contains(msg, "429"), strings.Contains(msg, "rate limit"), strings.Contains(msg, "quota"):
		return "rate_limit"
	case strings.Contains(msg, "401"), strings.Contains(msg, "403"), strings.Contains(msg, "no openrouter key"):
		return "access"
	case strings.Contains(msg, "402"), strings.Contains(msg, "credits"):
		return "credits"
	case strings.Contains(msg, "filter did not answer"), strings.Contains(msg, "an empty batch"), strings.Contains(msg, "no answer in the batch"):
		return "no_answer"
	default:
		return "other"
	}
}

// An emergency pass preserves an input for sorting. It is not a
// probability estimate and must never train threshold calibration.
func (v FilterVerdict) unjudgedReason() string {
	if !v.Passed || (v.Rule != "" && v.Rule != "batch") {
		return ""
	}
	switch {
	case v.Error != "":
		return filterErrorKind(v.Error)
	case v.Rule != "batch":
		return ""
	case v.Fallback == dotsignal.OmittedMessage || v.Fallback == dotsignal.InvalidProbability || v.Fallback == dotsignal.MissingInput:
		return v.Fallback
	case v.P == 1 && v.Route == dotsignal.RouteNew && v.Why == dotsignal.OmittedReason:
		// Older parsers left this exact marker when repairing a missing id.
		return "legacy_missing_id"
	default:
		return ""
	}
}
