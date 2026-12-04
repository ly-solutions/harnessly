package dot

import (
	"context"
	"testing"
)

func TestDotMetricResultPreservesChronologyAndOptionalAnnotations(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	result := decodeResult(`{"kind":"alert","title":"API · 5 минут","metric":{"series":[{"at":3000,"value":1.8},{"at":1000,"value":0},{"at":2000},{"at":1000,"value":0.4}],"unit":"с","normal":{"min":0.3,"max":0.6},"threshold":{"value":1},"deployment":{"at":2500,"label":"выкат API"},"delta":"в 4,5 раза медленнее","impact":"Оплаты · веб"}}`)
	if result == nil || result.Metric == nil {
		t.Fatal("metric was lost")
	}
	msg, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, Body: "Алерт.", Result: result})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.getMessage(ctx, "u1", msg.ID)
	if err != nil || stored.Result == nil || stored.Result.Metric == nil {
		t.Fatalf("stored: %+v, %v", stored, err)
	}
	got := stored.Result.Metric
	if len(got.Series) != 2 || got.Series[0].At != 1000 || *got.Series[0].Value != 0.4 ||
		got.Series[1].At != 3000 || got.Normal == nil || *got.Normal.Max != 0.6 ||
		got.Threshold == nil || *got.Threshold.Value != 1 || got.Deployment == nil || got.Deployment.At != 2500 ||
		got.Impact != "Оплаты · веб" || got.Delta != "в 4,5 раза медленнее" {
		t.Fatalf("metric data: %+v", got)
	}
	legacy := decodeResult(`{"kind":"metric","points":[0,1.5,2]}`)
	if legacy == nil || legacy.Metric != nil || len(legacy.Points) != 3 {
		t.Fatalf("legacy data: %+v", legacy)
	}
}
