package dotreport

import (
	"maps"
	"strings"
)

// A worker sometimes repeats a verified quotation under "case" as if that
// field accepted a fact. There is no case outcome in such an object. On the
// last correction alone, keep the separately validated decision and discard
// the duplicate. Do not infer a target, a state transition or a memory write.
// The hub still verifies the actual signed read before any publication.
func withoutDuplicateFact(p Policy, artifact map[string]any) map[string]any {
	if p.ConditionRef == "" || !p.Layers || str(artifact, "kind") != LayersKind {
		return artifact
	}
	l, ok := artifact["layers"].(map[string]any)
	if !ok || l["cases"] != nil {
		return artifact
	}
	item, ok := l["case"].(map[string]any)
	if !ok || str(item, "kind") != "fact" || str(item, "text") == "" || str(item, "quote") == "" {
		return artifact
	}
	for key := range item {
		switch key {
		case "text", "kind", "case", "quote", "source", "subject", "evidenceRef", "confidence", "novelty", "relevance":
		default:
			return artifact
		}
	}
	review, ok := l["review"].(map[string]any)
	if !ok || str(review, "subjectRef") != p.ConditionRef || str(review, "status") != "verified" || str(review, "stopReason") != "answered" ||
		str(review, "card") != "upsert" || str(review, "notify") != "normal" || !strings.EqualFold(str(review, "quote"), str(item, "quote")) {
		return artifact
	}
	if a, b := str(review, "evidenceRef"), str(item, "evidenceRef"); a != "" && b != "" && a != b {
		return artifact
	}
	fixed, copyLayers := maps.Clone(artifact), maps.Clone(l)
	delete(copyLayers, "case")
	fixed["layers"] = copyLayers
	return fixed
}
