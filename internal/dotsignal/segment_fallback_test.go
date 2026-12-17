package dotsignal

import "testing"

func TestSegmentProbabilityDistinguishesZeroFromMissing(t *testing.T) {
	ids := []string{"zero", "none", "null", "high", "absent", "yes"}
	text := `{"segments":[
		{"ids":["zero"],"p":0,"fallback":"missing_id"},
		{"ids":["none"],"route":"case:one"},
		{"ids":["null"],"p":null,"route":"case:one"},
		{"ids":["high"],"p":21,"route":"case:one"},
		{"ids":["yes"],"p":0.95,"route":"case:one"}]}`
	got, err := ParseSegments(text, ids, []Option{{ID: "one"}}, nil)
	if err != nil || len(got) != len(ids) {
		t.Fatalf("segments %+v %v", got, err)
	}
	for _, sg := range got {
		switch sg.IDs[0] {
		case "zero":
			if sg.P != 0 || sg.Fallback != "" {
				t.Fatal(sg)
			}
		case "yes":
			if sg.P != .95 || sg.Fallback != "" || sg.Route != "case:one" {
				t.Fatal(sg)
			}
		case "absent":
			if sg.Fallback != OmittedMessage || sg.P != 1 || sg.Route != RouteNew {
				t.Fatal(sg)
			}
		default:
			if sg.Fallback != InvalidProbability || sg.P != 1 || sg.Route != RouteNew {
				t.Fatal(sg)
			}
		}
	}
}

func TestParsePRejectsTruncatedProbability(t *testing.T) {
	for _, raw := range []string{`{"p":0.3unknown}`, `{"p":0.9e2}`, `{"p":0.7.1}`, `{"p":1e-}`, `{"p":0.2%}`} {
		if _, ok := ParseP(raw); ok {
			t.Fatalf("accepted partial number in %s", raw)
		}
	}
	if p, ok := ParseP(`{"p":1e-2}`); !ok || p != .01 {
		t.Fatal(p, ok)
	}
}
