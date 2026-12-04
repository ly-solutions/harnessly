package dot

import (
	"slices"
	"strings"
)

const maxMetricTime = 8_640_000_000_000_000 // Last representable JavaScript Date, in milliseconds.

const metricResultPrompt = `Для kind=metric или alert передай title (название метрики, шаг/окно агрегации) и metric: {series:[{at,value}],unit,normal:{min,max,label},threshold:{value,label},deployment:{at,label},delta,impact}. at — время в миллисекундах Unix. Значения ряда, нормы и порога должны быть в одних единицах. delta — конкретное отклонение от обычного, impact — что задето и где сильнее всего. Возьми фактический ряд из PostHog или Prometheus через читающие инструменты, норму — по тому же часу за предыдущие семь дней, порог — из правила, ближайший подтверждённый выкат в окне — из Radar. Если данных нет, пропусти соответствующее поле и скажи об этом в тексте; не выдумывай точки или причинную связь.`

func cleanMetric(in *MetricResult) *MetricResult {
	if in == nil {
		return nil
	}
	out := MetricResult{
		Unit: clip(strings.TrimSpace(in.Unit), 20), Delta: clip(strings.TrimSpace(in.Delta), 100),
		Impact: clip(strings.TrimSpace(in.Impact), 240),
	}
	for _, point := range in.Series {
		if point.At > 0 && point.At <= maxMetricTime && point.Value != nil {
			out.Series = append(out.Series, point)
		}
	}
	slices.SortStableFunc(out.Series, func(a, b MetricPoint) int {
		if a.At < b.At {
			return -1
		}
		if a.At > b.At {
			return 1
		}
		return 0
	})
	unique := out.Series[:0]
	for _, point := range out.Series {
		if n := len(unique); n > 0 && unique[n-1].At == point.At {
			unique[n-1] = point
		} else {
			unique = append(unique, point)
		}
	}
	out.Series = unique[max(0, len(unique)-120):]
	if len(out.Series) == 0 {
		return nil
	}
	if normal := in.Normal; normal != nil && normal.Min != nil && normal.Max != nil && *normal.Min <= *normal.Max {
		out.Normal = &MetricRange{Min: normal.Min, Max: normal.Max, Label: clip(strings.TrimSpace(normal.Label), 80)}
	}
	if threshold := in.Threshold; threshold != nil && threshold.Value != nil {
		out.Threshold = &MetricThreshold{Value: threshold.Value, Label: clip(strings.TrimSpace(threshold.Label), 80)}
	}
	if deployment := in.Deployment; deployment != nil && deployment.At >= out.Series[0].At && deployment.At <= out.Series[len(out.Series)-1].At {
		out.Deployment = &MetricDeployment{At: deployment.At, Label: clip(strings.TrimSpace(deployment.Label), 80)}
	}
	return &out
}
