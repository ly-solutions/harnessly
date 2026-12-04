import { useState } from 'react';
import type { IDotMetric } from '@/next/features/dot/api';

const WIDTH = 600;
const HEIGHT = 132;
const PAD = 8;
const number = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 2 });
const time = new Intl.DateTimeFormat('ru-RU', { hour: '2-digit', minute: '2-digit' });
const secondTime = new Intl.DateTimeFormat('ru-RU', {
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
});
const dateTime = new Intl.DateTimeFormat('ru-RU', {
  day: 'numeric',
  month: 'short',
  hour: '2-digit',
  minute: '2-digit',
});

type Point = IDotMetric['series'][number];

export function MetricCard({ title, metric }: { title?: string; metric: IDotMetric }) {
  const [active, setActive] = useState<number | null>(null);
  const { series, normal, threshold, deployment } = metric;
  const last = series[series.length - 1];
  if (!last) return null;
  const first = series[0];
  const duration = last.at - first.at;
  const formatTime = (
    duration >= 24 * 60 * 60_000 ? dateTime : duration > 0 && duration < 180_000 ? secondTime : time
  ).format;
  const value = (x: number) => [number.format(x), metric.unit].filter(Boolean).join(' ');
  const bounds = series.map((p) => p.value);
  if (normal) bounds.push(normal.min, normal.max);
  if (threshold) bounds.push(threshold.value);
  const min = Math.min(...bounds);
  const span = Math.max(...bounds) - min;
  const x = (at: number) => (duration ? ((at - first.at) / duration) * WIDTH : WIDTH);
  const y = (v: number) => (span ? HEIGHT - PAD - ((v - min) / span) * (HEIGHT - PAD * 2) : HEIGHT / 2);
  const left = (at: number) => `${(x(at) / WIDTH) * 100}%`;
  const line = (points: Point[]) =>
    points.map((point, index) => `${index === 0 ? 'M' : 'L'}${x(point.at)} ${y(point.value)}`).join(' ');
  const isOutside = (point: Point) => !!normal && (point.value < normal.min || point.value > normal.max);
  const firstOutside = series.findIndex(isOutside);
  let outside: Point[] = [];
  if (normal && firstOutside >= 0) {
    outside = series.slice(firstOutside);
    if (firstOutside > 0) {
      const current = series[firstOutside];
      const previous = series[firstOutside - 1];
      const boundary = current.value < normal.min ? normal.min : normal.max;
      const ratio = (boundary - previous.value) / (current.value - previous.value);
      outside.unshift({ at: previous.at + (current.at - previous.at) * ratio, value: boundary });
    }
  }

  const selected = active === null ? last : (series[active] ?? last);
  const ticks = duration ? Array.from({ length: 4 }, (_, i) => first.at + (duration * i) / 3) : [last.at];
  const hover = (clientX: number, plot: HTMLElement) => {
    const rect = plot.getBoundingClientRect();
    if (!rect.width) return;
    const at = first.at + ((clientX - rect.left) / rect.width) * duration;
    const index = series.reduce(
      (best, point, i) => (Math.abs(point.at - at) < Math.abs(series[best].at - at) ? i : best),
      0,
    );
    setActive(index);
  };

  return (
    <section className="hx-dot__metric-card" aria-label={title || 'Метрика'}>
      <div className="hx-dot__metric-head">
        <div>
          {title && <div className="hx-dot__metric-title">{title}</div>}
          <div className="hx-dot__metric-value">
            <b>{value(selected.value)}</b>
            <span>{active === null ? 'сейчас' : `в ${formatTime(selected.at)}`}</span>
          </div>
        </div>
        {metric.delta && <span className="hx-dot__metric-delta">{metric.delta}</span>}
      </div>
      <div
        className="hx-dot__metric-plot"
        tabIndex={0}
        role="group"
        aria-label="График метрики. Стрелки выбирают точку"
        onPointerMove={(event) => {
          if (event.pointerType === 'mouse') hover(event.clientX, event.currentTarget);
        }}
        onPointerLeave={() => setActive(null)}
        onBlur={() => setActive(null)}
        onKeyDown={(event) => {
          const index = active ?? series.length - 1;
          if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
            event.preventDefault();
            setActive(Math.max(0, Math.min(series.length - 1, index + (event.key === 'ArrowLeft' ? -1 : 1))));
          } else if (event.key === 'Home' || event.key === 'End') {
            event.preventDefault();
            setActive(event.key === 'Home' ? 0 : series.length - 1);
          }
        }}
      >
        <svg
          width="100%"
          height={HEIGHT}
          viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
          preserveAspectRatio="none"
          aria-hidden="true"
        >
          {normal && (
            <rect
              className="hx-dot__metric-band"
              x="0"
              y={y(normal.max)}
              width={WIDTH}
              height={Math.max(1, y(normal.min) - y(normal.max))}
            />
          )}
          {threshold && (
            <line
              className="hx-dot__metric-threshold"
              x1="0"
              x2={WIDTH}
              y1={y(threshold.value)}
              y2={y(threshold.value)}
            />
          )}
          {deployment && (
            <line
              className="hx-dot__metric-deployment"
              x1={x(deployment.at)}
              x2={x(deployment.at)}
              y1="0"
              y2={HEIGHT}
            />
          )}
          <path className="hx-dot__metric-line" d={line(series)} />
          {outside.length > 0 && (
            <path className="hx-dot__metric-line" data-outside="true" d={line(outside)} />
          )}
          {active !== null && (
            <line
              className="hx-dot__metric-cross"
              x1={x(selected.at)}
              x2={x(selected.at)}
              y1="0"
              y2={HEIGHT}
            />
          )}
        </svg>
        <span
          className="hx-dot__metric-point"
          data-outside={isOutside(last)}
          style={{ left: left(last.at), top: y(last.value) }}
          aria-hidden="true"
        />
        {active !== null && selected !== last && (
          <span
            className="hx-dot__metric-point"
            data-outside={isOutside(selected)}
            style={{ left: left(selected.at), top: y(selected.value) }}
            aria-hidden="true"
          />
        )}
        {normal && (
          <span className="hx-dot__metric-label" style={{ top: y(normal.max) }}>
            {normal.label || `обычно ${number.format(normal.min)}–${value(normal.max)}`}
          </span>
        )}
        {threshold && (
          <span
            className="hx-dot__metric-label hx-dot__metric-threshold-label"
            style={{ top: y(threshold.value) }}
          >
            {threshold.label || `порог ${value(threshold.value)}`}
          </span>
        )}
        {deployment && (
          <span
            className="hx-dot__metric-deployment-label"
            data-edge={
              x(deployment.at) < WIDTH / 6 ? 'start' : x(deployment.at) > (WIDTH * 5) / 6 ? 'end' : undefined
            }
            style={{ left: left(deployment.at) }}
          >
            {deployment.label || 'выкат'}
          </span>
        )}
      </div>
      <div className="hx-dot__metric-axis">
        {ticks.map((at) => (
          <time key={at} dateTime={new Date(at).toISOString()} style={{ left: left(at) }}>
            {formatTime(at)}
          </time>
        ))}
      </div>
      {metric.impact && (
        <div className="hx-dot__metric-impact" title={metric.impact}>
          {metric.impact}
        </div>
      )}
    </section>
  );
}
