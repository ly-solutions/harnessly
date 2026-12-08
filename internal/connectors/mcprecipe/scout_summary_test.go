package mcprecipe

import (
	"slices"
	"testing"
)

// radar's events keep their headline in message, grafana's annotations in text; both reach Dot now.
func TestScoutSummaryTakesAnEventsMessage(t *testing.T) {
	for field, want := range map[string]string{
		"message":   "event.new · Back-off restarting failed container test-reader",
		"text":      "event.new · Back-off restarting failed container test-reader",
		"body":      "event.new",
		"items.0.x": "event.new",
	} {
		r := Recipe{Trigger: "event.new", Title: field, Scout: true}
		if got := scoutSummary(r, thing{title: "Back-off restarting failed container: test-reader"}); got != want {
			t.Errorf("%s: %q, want %q", field, got, want)
		}
	}
}

func TestGuessFactsTakesShortEventFields(t *testing.T) {
	item := map[string]any{
		"reason": "BackOff", "type": "Warning", "message": "long text",
		"involvedObject": map[string]any{"kind": "Pod", "name": "test-reader-1"},
		"namespace":      "example-test", "count": 1251.0,
	}
	got := guessFacts(item)
	want := []string{"reason", "type", "namespace", "involvedObject.kind"}
	if !slices.Equal(got, want) {
		t.Fatalf("facts %v, want %v", got, want)
	}
}

// a k8s event whose count and last time grow every poll keeps its snapshot id.
func TestSnapshotIDIgnoresCountersAndTimes(t *testing.T) {
	a := map[string]any{"reason": "FailedCreate", "message": "quota exceeded", "count": 1250.0, "lastTimestamp": "2026-12-04T21:00:00Z"}
	b := map[string]any{"reason": "FailedCreate", "message": "quota exceeded", "count": 1251.0, "lastTimestamp": "2026-12-04T21:30:00Z"}
	if snapshotID(a, nil) != snapshotID(b, nil) {
		t.Fatal("the same event with a grown counter is new again")
	}
}

func TestScoutGrafanaAnnotationPreservesFailureSignal(t *testing.T) {
	r := Recipe{ID: "id", Trigger: "annotation.new", Tool: "get_annotations", Scout: true}
	item, ok := r.mapThing(map[string]any{
		"id": "753", "newState": "Alerting", "alertName": "Systemd unit failed",
		"text": "Systemd unit failed {alertname=Systemd unit failed, grafana_folder=Infrastructure, host=runner-2, instance=long-worker-name.example.com, job=overlay-node-exporter, name=design-backup.service, state=failed}",
		"time": float64(1796418140000),
	})
	if !ok || item.facts["newState"] != "Alerting" || item.at.IsZero() ||
		scoutSummary(r, item) != "annotation.new · Systemd unit failed design-backup.service runner-2" {
		t.Fatalf("annotation lost its failure context: %+v", item)
	}
}
