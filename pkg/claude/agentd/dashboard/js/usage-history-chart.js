import { aicToUSD, fmtAicUSD } from './copilot-credits.js';
import { fmtAxisUSD } from './costs-model.js';
import { Fragment, h } from 'preact';
import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import {
  formatUsageAxisTick, usageAxisStart, usageAxisTicks, usageForecastPoint,
} from './usage-history-axis.js';
import {
  formatUsageDuration, formatUsageUnits, usageScopeLabel,
} from './usage-history-model.js';

const html = htm.bind(h);
// The chart is drawn at the width its frame measures, in CSS pixels, so its
// text (axis ticks) and strokes keep one size however wide the card is; only
// the plot stretches. Its height keeps the original 720x210 proportion (so a
// card looks as it did when the SVG scaled), floored at the CSS min-height.
// BASE_W is also the width until the first measurement, and in layout-less
// tests.
const BASE_W = 720;
const BASE_H = 210;
const MIN_W = 320;
const MIN_H = 180;
// Tick labels are real 10px text now, so a narrow plot gets fewer of them
// rather than overlapping ones ("Jul 18, 02:00 PM" is ~85px).
const MIN_TICK_SPACING = 110;

export function usageChartSize(measuredWidth) {
  const width = Number(measuredWidth) > 0 ? Math.max(MIN_W, Math.round(measuredWidth)) : BASE_W;
  return { W: width, H: Math.max(MIN_H, Math.round(width * BASE_H / BASE_W)) };
}
const PAD = { left: 42, right: 18, top: 14, bottom: 28 };
// Gap, in CSS pixels, between the hovered mark and the tooltip's edge.
const TOOLTIP_GAP = 10;
const HOVER_DISTANCE = 8;
const HOVER_TIE_EPSILON = 1e-6;
const POINT_PRIORITY_DISTANCE = 3;

function finiteDate(value) {
  if (value === null || value === undefined || value === '') return null;
  const result = new Date(value).getTime();
  return Number.isFinite(result) ? result : null;
}

function sampledPoints(points, maxPoints) {
  if (points.length <= maxPoints) return points;
  const excluded = points.filter((point) => point.excluded);
  const included = points.filter((point) => !point.excluded);
  const budget = Math.max(2, maxPoints - excluded.length);
  const stride = Math.ceil((included.length - 1) / (budget - 1));
  const sampled = included.filter((_, index) => index === 0 || index === included.length - 1 || index % stride === 0);
  return [...sampled.slice(0, budget), ...excluded].sort((a, b) => a.time - b.time);
}

function chartPointerPosition(svg, event, { W, H }) {
  const matrix = svg?.getScreenCTM?.();
  if (matrix?.inverse && svg?.createSVGPoint) {
    const point = svg.createSVGPoint();
    point.x = event.clientX;
    point.y = event.clientY;
    return point.matrixTransform(matrix.inverse());
  }
  const rect = svg?.getBoundingClientRect();
  if (!rect?.width || !rect?.height) return null;
  const scale = Math.min(rect.width / W, rect.height / H);
  const offsetX = (rect.width - W * scale) / 2;
  const offsetY = (rect.height - H * scale) / 2;
  return {
    x: (event.clientX - rect.left - offsetX) / scale,
    y: (event.clientY - rect.top - offsetY) / scale,
  };
}

// The tooltip is HTML laid over the chart rather than SVG inside it, so its
// font and padding are plain CSS pixels (it was SVG in a fixed viewBox once,
// and shrank to 8px on a 2-up row of narrow cards), and it can extend past
// the plot without clipping. This maps the hovered mark's chart coordinates
// to pixels within the frame, through the SVG's own transform.
function chartAnchorInFrame(svg, frame, point, { W, H }) {
  const matrix = svg?.getScreenCTM?.();
  const frameRect = frame?.getBoundingClientRect?.();
  if (!frameRect) return null;
  if (matrix && svg.createSVGPoint) {
    const screen = svg.createSVGPoint();
    screen.x = point.x;
    screen.y = point.y;
    const at = screen.matrixTransform(matrix);
    return { x: at.x - frameRect.left, y: at.y - frameRect.top };
  }
  const rect = svg?.getBoundingClientRect?.();
  if (!rect?.width || !rect?.height) return null;
  const scale = Math.min(rect.width / W, rect.height / H);
  return {
    x: rect.left - frameRect.left + (rect.width - W * scale) / 2 + point.x * scale,
    y: rect.top - frameRect.top + (rect.height - H * scale) / 2 + point.y * scale,
  };
}

// placeChartTooltip puts a tooltip of size tip beside anchor — right of it in
// the chart's left half, left of it in the right half, above it unless that
// would leave the frame — clamped so it stays inside the frame.
export function placeChartTooltip(anchor, tip, frame) {
  const left = anchor.x > frame.width / 2 ? anchor.x - TOOLTIP_GAP - tip.width : anchor.x + TOOLTIP_GAP;
  const top = anchor.y - TOOLTIP_GAP - tip.height < 0 ? anchor.y + TOOLTIP_GAP : anchor.y - TOOLTIP_GAP - tip.height;
  return {
    left: Math.round(Math.max(0, Math.min(frame.width - tip.width, left))),
    top: Math.round(Math.max(0, Math.min(frame.height - tip.height, top))),
  };
}

function ChartTooltip({ tooltip, svgRef, frameRef, size }) {
  const panel = useRef(null);
  const [position, setPosition] = useState(null);
  useLayoutEffect(() => {
    const node = panel.current;
    const frame = frameRef.current;
    const anchor = chartAnchorInFrame(svgRef.current, frame, tooltip, size);
    if (!node || !frame || !anchor) return;
    const next = placeChartTooltip(anchor,
      { width: node.offsetWidth || 0, height: node.offsetHeight || 0 },
      { width: frame.clientWidth || 0, height: frame.clientHeight || 0 });
    setPosition((current) => current?.left === next.left && current?.top === next.top ? current : next);
  }, [tooltip, size.W, size.H]);
  // Hidden until measured, so it never flashes at the frame's corner. The
  // marks' aria-labels already carry every line, so this stays aria-hidden.
  const style = position ? `left:${position.left}px;top:${position.top}px` : 'left:0;top:0;visibility:hidden';
  return html`<div ref=${panel} class=${`usage-chart-tooltip ${tooltip.tone}`} style=${style} aria-hidden="true">
    <div class="usage-tooltip-title">${tooltip.title}</div>
    ${tooltip.lines.map((line, index) => html`<div key=${index}>${line}</div>`)}
  </div>`;
}

function distanceToSegment(pointer, start, end) {
  const dx = end.x - start.x;
  const dy = end.y - start.y;
  const lengthSquared = dx * dx + dy * dy;
  const ratio = lengthSquared === 0 ? 0 : Math.max(0, Math.min(1,
    ((pointer.x - start.x) * dx + (pointer.y - start.y) * dy) / lengthSquared));
  const nearest = { x: start.x + ratio * dx, y: start.y + ratio * dy };
  return {
    ratio,
    distance: (pointer.x - nearest.x) ** 2 + (pointer.y - nearest.y) ** 2,
  };
}

function nearestCandidate(best, candidate) {
  if (!best) return candidate;
  if (best.kind === 'point' && candidate.kind !== 'point'
      && best.distance <= HOVER_DISTANCE ** 2
      && Math.sqrt(best.distance) <= Math.sqrt(candidate.distance) + POINT_PRIORITY_DISTANCE) return best;
  if (candidate.kind === 'point' && best.kind !== 'point'
      && candidate.distance <= HOVER_DISTANCE ** 2
      && Math.sqrt(candidate.distance) <= Math.sqrt(best.distance) + POINT_PRIORITY_DISTANCE) return candidate;
  if (candidate.distance < best.distance - HOVER_TIE_EPSILON) return candidate;
  if (Math.abs(candidate.distance - best.distance) <= HOVER_TIE_EPSILON
      && candidate.priority < best.priority) return candidate;
  return best;
}

// The wizard voice for the chart's own labels — see the vocabulary note in
// usage-history-model.js for why these are plain strings rather than the
// two-spans `Words` trick (SVG <text> cannot hold a <span> twin).
function beforeResetLabel(resetAt, time, wizard = false) {
  if (resetAt === null) return '';
  const delta = resetAt - time;
  if (Math.abs(delta) <= 60_000) return wizard ? 'at replenishment' : 'at reset';
  const word = wizard ? 'replenishment' : 'reset';
  return delta > 0
    ? `${formatUsageDuration(delta)} before ${word}`
    : `${formatUsageDuration(delta)} after ${word}`;
}

function relativeMarkerTime(at, now, wizard = false) {
  const delta = at - now;
  if (Math.abs(delta) <= 60_000) return 'now';
  if (delta > 0) return wizard ? `${formatUsageDuration(delta)} hence` : `${formatUsageDuration(delta)} remaining`;
  return `${formatUsageDuration(delta)} ago`;
}

function resetTimingLabel(resetAt, now, wizard = false) {
  if (resetAt === null) return '';
  const delta = resetAt - now;
  if (Math.abs(delta) <= 60_000) return wizard ? 'The reserves replenish now' : 'Quota resets now';
  if (wizard) {
    return delta > 0
      ? `The reserves replenish in ${formatUsageDuration(delta)}`
      : `The reserves replenished ${formatUsageDuration(delta)} ago`;
  }
  return delta > 0
    ? `Quota resets in ${formatUsageDuration(delta)}`
    : `Reported quota reset ${formatUsageDuration(delta)} ago`;
}

function ariaClauses(parts) {
  return parts.filter(Boolean).join('; ');
}

export function UsageHistoryChart({
  series, from, generatedAt, forecast: selectedForecast, lookaheadHours = 168, unit = 'percent', wizard = false, onTogglePoint,
  onToggleReset,
}) {
  const w = (plain, wizardly) => (wizard ? wizardly : plain);
  const [tooltip, setTooltip] = useState(null);
  const svgRef = useRef(null);
  const frameRef = useRef(null);
  const [frameWidth, setFrameWidth] = useState(0);
  const [keyboardPointAt, setKeyboardPointAt] = useState(null);
  const [keyboardResetAt, setKeyboardResetAt] = useState(null);
  // A tooltip's strings are baked when it is shown, so an OPEN one (a
  // keyboard-focused marker holds it open indefinitely) would keep the
  // previous theme's voice after a flip — the one path the island's repaint
  // does not reach. Dismiss it instead of trying to rebuild it: the hover or
  // focus that produced it will produce it again in the new voice.
  useEffect(() => { setTooltip(null); }, [wizard]);
  // An open tooltip holds chart coordinates from the size it opened at; a
  // resize redraws the chart at a new size, so drop it rather than misplace it.
  useEffect(() => { setTooltip(null); }, [frameWidth]);
  const points = (series.points || []).map((point) => ({ ...point, time: finiteDate(point.at) })).filter((point) => point.time !== null);
  const plotted = points.length > 0;
  // Keyed on plotted: the frame only exists once there are points to draw.
  useEffect(() => {
    const node = frameRef.current;
    if (!node) return undefined;
    const update = () => setFrameWidth(node.clientWidth || 0);
    update();
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener?.('resize', update);
      return () => window.removeEventListener?.('resize', update);
    }
    const observer = new ResizeObserver(update);
    observer.observe(node);
    return () => observer.disconnect();
  }, [plotted]);
  if (!plotted) return html`<div class="usage-chart-empty ui-empty">${w('No samples in this range.', 'No readings in this span of the scrying.')}</div>`;
  const size = usageChartSize(frameWidth);
  const { W, H } = size;
  const now = finiteDate(generatedAt) ?? points[points.length - 1].time;
  const start = usageAxisStart(finiteDate(from), points[0].time, now);
  // The selected algorithm's forecast, falling back to the server's default
  // one so the chart never draws a line the card's footer disagrees with.
  const forecast = selectedForecast || series.forecast || {};
  const rate = Number(forecast.rate_pct_per_hour) || 0;
  const hitAt = finiteDate(forecast.hits_limit_at);
  const resetAt = finiteDate(forecast.reset_at);
  const projecting = rate > 0 && ['before_reset', 'after_reset', 'projected'].includes(forecast.status);
  const lookahead = [5, 24, 168, 720].includes(Number(lookaheadHours)) ? Number(lookaheadHours) : 168;
  const horizon = now + lookahead * 3600000;
  const x = (time) => PAD.left + Math.max(0, Math.min(1, (time - start) / (horizon - start))) * (W - PAD.left - PAD.right);
  const includedPoints = points.filter((point) => !point.excluded);
  const latestLimit = [...includedPoints].reverse().find((point) => Number(point.limit_units || 0) > 0)?.limit_units || 0;
  // AIC and dollars plot the same allowance series; dollars only relabel it.
  const units = (unit === 'units' || unit === 'usd') && latestLimit > 0;
  const usd = units && unit === 'usd';
  const unitScale = units ? Math.max(latestLimit,
    ...points.map((point) => Number(point.limit_units || 0)), ...points.map((point) => Number(point.used_units || 0))) : 100;
  const pctValue = (pct) => units ? pct * latestLimit / 100 : pct;
  const pointValue = (point) => units && Number(point.limit_units || 0) > 0
    ? Number(point.used_units || 0) : pctValue(point.pct);
  const resetValue = (reset) => units && Number(reset.limit_units || 0) > 0
    ? Number(reset.used_units || 0) : pctValue(reset.pct);
  const formatValue = (value) => usd ? fmtAicUSD(value) : units ? formatUsageUnits(value) : `${value.toFixed(1)}%`;
  const y = (value) => PAD.top + (1 - Math.max(0, Math.min(unitScale, value)) / unitScale) * (H - PAD.top - PAD.bottom);
  const resetMarkers = (series.resets || [])
    .map((reset) => ({ ...reset, time: finiteDate(reset.at) }))
    .filter((reset) => reset.time !== null);
  // An ignored (false) reset stays drawn, dimmed, so it can be restored, but
  // the observed line runs straight through it.
  const resetTimes = new Set(resetMarkers.filter((reset) => !reset.ignored).map((reset) => reset.time));
  const lastActiveResetIndex = resetMarkers.reduce((last, reset, index) => (reset.ignored ? last : index), -1);
  const resetTitle = (reset, index) => {
    if (reset.ignored) return w('Ignored reset', 'False replenishment');
    return index === lastActiveResetIndex
      ? w('Last reset', 'Last replenishment')
      : w('Previous reset', 'Earlier replenishment');
  };
  const resetActionLabel = (reset) => reset.ignored
    ? w('restore this reset', 'believe this replenishment again')
    : w('ignore this reset as false', 'unmask this replenishment as false');
  const segments = [];
  let current = [];
  for (const point of includedPoints) {
    if (resetTimes.has(point.time) && current.length) {
      segments.push(current);
      current = [];
    }
    current.push(point);
  }
  if (current.length) segments.push(current);
  const latest = includedPoints[includedPoints.length - 1] || null;
  const forecastAt = Math.min(horizon, hitAt ?? horizon, resetAt ?? horizon);
  const forecastPct = latest ? Math.min(100, latest.pct + rate * Math.max(0, forecastAt - latest.time) / 3600000) : 0;
  const forecastValue = pctValue(forecastPct);
  const hasForecastLine = Boolean(latest) && projecting && forecastAt > latest.time;
  const scheduledResetVisible = resetAt !== null && resetAt > now && resetAt <= horizon;
  const pointMarkers = sampledPoints(points, 240);
  const keyboardPointIndex = Number.isInteger(keyboardPointAt) && keyboardPointAt < pointMarkers.length
    ? keyboardPointAt
    : pointMarkers.length - 1;
  const keyboardResetIndex = Number.isInteger(keyboardResetAt) && keyboardResetAt < resetMarkers.length
    ? keyboardResetAt
    : resetMarkers.length - 1;
  const xTicks = usageAxisTicks(start, horizon,
    Math.max(2, Math.min(5, Math.floor((W - PAD.left - PAD.right) / MIN_TICK_SPACING))));
  const scope = usageScopeLabel(series, wizard, ' · ');
  const showForecastTooltip = (ratio) => {
    const hoverPoint = usageForecastPoint(latest.time, latest.pct, rate, forecastAt, ratio);
    setTooltip({
      x: x(hoverPoint.time), y: y(pctValue(hoverPoint.pct)), tone: 'forecast', title: w('Prediction', 'Prophecy'),
      lines: [
        scope,
        `${formatValue(pctValue(hoverPoint.pct))} · ${new Date(hoverPoint.time).toLocaleString()}`,
        beforeResetLabel(resetAt, hoverPoint.time, wizard),
      ].filter(Boolean),
    });
  };
  const showTooltip = (anchorX, anchorY, tone, title, lines, pointAt = null) => {
    setTooltip({ x: anchorX, y: anchorY, tone, title, lines: lines.filter(Boolean), pointAt });
  };
  const hideTooltip = () => setTooltip(null);
  const togglePoint = (point) => {
    hideTooltip();
    onTogglePoint?.(point);
  };
  const showPointTooltip = (point) => {
    const pointResetLabel = beforeResetLabel(finiteDate(point.resets_at), point.time, wizard);
    showTooltip(x(point.time), y(pointValue(point)), point.excluded ? 'excluded' : 'observed',
      point.excluded ? w('Excluded sample', 'Veiled reading') : w('Sample', 'Reading'), [
      scope, `${formatValue(pointValue(point))} · ${new Date(point.time).toLocaleString()}`,
      pointResetLabel,
      point.excluded
        ? w('Excluded from calculations · click to include', 'Veiled from reckonings · click to reveal')
        : w('Click to exclude from calculations', 'Click to veil from reckonings'),
    ], point.time);
  };
  const showResetTooltip = (reset, index, anchorY = y(resetValue(reset))) => {
    const clickable = typeof onToggleReset === 'function';
    showTooltip(x(reset.time), anchorY, reset.ignored ? 'excluded' : 'reset', resetTitle(reset, index), [
      scope, new Date(reset.time).toLocaleString(),
      reset.ignored
        ? w(`Ignored as false · the line and prediction run through it · ${relativeMarkerTime(reset.time, now)}`,
          `Unmasked as false · the trace and prophecy run through it · ${relativeMarkerTime(reset.time, now, wizard)}`)
        : w(`New post-reset baseline: ${formatValue(resetValue(reset))} · ${relativeMarkerTime(reset.time, now)}`,
          `Reserves refilled to ${formatValue(resetValue(reset))} · ${relativeMarkerTime(reset.time, now, wizard)}`),
      clickable && (reset.ignored
        ? w('Click the line to restore this reset', 'Click the line to believe this replenishment again')
        : w('Click the line to ignore as a false reset', 'Click the line to unmask as a false replenishment')),
    ]);
  };
  const toggleReset = (reset) => {
    hideTooltip();
    onToggleReset?.(reset);
  };
  const showScheduledResetTooltip = (anchorY = PAD.top + 18) => showTooltip(
    x(resetAt), anchorY, 'reset', w('Next reset', 'Next replenishment'),
    [scope, new Date(resetAt).toLocaleString(), relativeMarkerTime(resetAt, now, wizard)],
  );
  const showNowTooltip = (anchorY = PAD.top + 18) => showTooltip(x(now), anchorY, 'now', w('Now', 'This moment'), [
    scope, new Date(now).toLocaleString(), resetTimingLabel(resetAt, now, wizard),
  ]);
  const updateChartHover = (event) => {
    const svg = event.currentTarget.ownerSVGElement || event.currentTarget.closest('svg');
    const pointer = chartPointerPosition(svg, event, size);
    if (!pointer) return;
    let nearest = pointMarkers.reduce((best, point) => {
      const distance = (x(point.time) - pointer.x) ** 2 + (y(pointValue(point)) - pointer.y) ** 2;
      return nearestCandidate(best, { kind: 'point', point, distance, priority: 0 });
    }, null);
    if (hasForecastLine) {
      const forecastDistance = distanceToSegment(pointer,
        { x: x(latest.time), y: y(pointValue(latest)) },
        { x: x(forecastAt), y: y(forecastValue) });
      nearest = nearestCandidate(nearest, {
        kind: 'forecast', priority: 1, ...forecastDistance,
      });
    }
    resetMarkers.forEach((reset, index) => {
      nearest = nearestCandidate(nearest, {
        kind: 'reset', reset, index, priority: 2,
        distance: (x(reset.time) - pointer.x) ** 2,
      });
    });
    if (scheduledResetVisible) {
      nearest = nearestCandidate(nearest, {
        kind: 'scheduled-reset', priority: 2,
        distance: (x(resetAt) - pointer.x) ** 2,
      });
    }
    if (now > start && now < horizon) {
      nearest = nearestCandidate(nearest, {
        kind: 'now', priority: 3,
        distance: (x(now) - pointer.x) ** 2,
      });
    }
    if (!nearest || nearest.distance > HOVER_DISTANCE ** 2) {
      hideTooltip();
    } else if (nearest.kind === 'point') {
      showPointTooltip(nearest.point);
    } else if (nearest.kind === 'forecast') {
      showForecastTooltip(nearest.ratio);
    } else if (nearest.kind === 'reset') {
      showResetTooltip(nearest.reset, nearest.index, pointer.y);
    } else if (nearest.kind === 'scheduled-reset') {
      showScheduledResetTooltip(pointer.y);
    } else if (nearest.kind === 'now') {
      showNowTooltip(pointer.y);
    }
  };
  // A click acts on what the hover is showing: the nearest point, or a reset
  // marker when the pointer is on its line rather than on a point.
  const toggleNearestPoint = (event) => {
    const svg = event.currentTarget.ownerSVGElement || event.currentTarget.closest('svg');
    const pointer = chartPointerPosition(svg, event, size);
    if (!pointer) return;
    let nearest = pointMarkers.reduce((best, point) => {
      const distance = (x(point.time) - pointer.x) ** 2 + (y(pointValue(point)) - pointer.y) ** 2;
      return nearestCandidate(best, { kind: 'point', point, distance, priority: 0 });
    }, null);
    resetMarkers.forEach((reset) => {
      nearest = nearestCandidate(nearest, { kind: 'reset', reset, priority: 2, distance: (x(reset.time) - pointer.x) ** 2 });
    });
    if (!nearest || nearest.distance > HOVER_DISTANCE ** 2) return;
    if (nearest.kind === 'point' && typeof onTogglePoint === 'function') togglePoint(nearest.point);
    else if (nearest.kind === 'reset' && typeof onToggleReset === 'function') toggleReset(nearest.reset);
  };
  const focusChartItemByKey = (event, index, selector, length) => {
    let target = index;
    if (event.key === 'ArrowLeft') target = Math.max(0, index - 1);
    else if (event.key === 'ArrowRight') target = Math.min(length - 1, index + 1);
    else if (event.key === 'Home') target = 0;
    else if (event.key === 'End') target = length - 1;
    else return;
    event.preventDefault();
    const svg = event.currentTarget.ownerSVGElement || event.currentTarget.closest('svg');
    svg?.querySelectorAll(selector)[target]?.focus();
  };
  return html`<div ref=${frameRef} class="usage-chart-frame"><svg ref=${svgRef} class="usage-line-chart" viewBox=${`0 0 ${W} ${H}`} role="group"
    aria-label=${`${series.provider} ${series.window_name} ${usd ? 'dollars' : units ? 'AIC' : w('subscription usage history', 'mana reserve chronicle')}`}>
    ${[0, .5, 1].map((ratio) => {
      const tick = unitScale * ratio;
      return html`<g class="usage-grid" key=${ratio}>
      <line x1=${PAD.left} x2=${W - PAD.right} y1=${y(tick)} y2=${y(tick)} />
      <text x=${PAD.left - 8} y=${y(tick) + 4} text-anchor="end">${usd ? fmtAxisUSD(aicToUSD(tick)) : units ? formatUsageUnits(tick).replace(' AIC', '') : `${tick}%`}</text>
    </g>`;})}
    ${xTicks.map((tick, index) => html`<g class="usage-x-tick" key=${tick.time}>
      <line x1=${x(tick.time)} x2=${x(tick.time)} y1=${PAD.top} y2=${H - PAD.bottom} />
      <text x=${x(tick.time)} y=${H - 6}
        text-anchor=${index === 0 ? 'start' : index === xTicks.length - 1 ? 'end' : 'middle'}>
        ${formatUsageAxisTick(tick.time, start, horizon)}
      </text>
    </g>`)}
    ${segments.map((segment, index) => html`<polyline key=${index} class="usage-observed-line"
      points=${segment.map((point) => `${x(point.time)},${y(pointValue(point))}`).join(' ')} />`)}
    ${resetMarkers.map((reset, index) => {
      const at = reset.time;
      const title = resetTitle(reset, index);
      const clickable = typeof onToggleReset === 'function';
      const detail = reset.ignored
        ? w('ignored as false', 'unmasked as false')
        : w(`new post-reset baseline ${formatValue(resetValue(reset))}`, `reserves refilled to ${formatValue(resetValue(reset))}`);
      return html`<g class=${`usage-reset-mark${reset.ignored ? ' ignored' : ''}`} key=${reset.at}>
        <line x1=${x(at)} x2=${x(at)} y1=${PAD.top} y2=${H - PAD.bottom} />
        <circle cx=${x(at)} cy=${y(resetValue(reset))} r="3" />
        <line class="usage-marker-hit-target" x1=${x(at)} x2=${x(at)} y1=${PAD.top} y2=${H - PAD.bottom}
          tabIndex=${index === keyboardResetIndex ? '0' : '-1'} role=${clickable ? 'button' : 'img'}
          aria-pressed=${clickable ? Boolean(reset.ignored) : undefined}
          aria-label=${`${ariaClauses([title, scope, new Date(at).toLocaleString(), detail, relativeMarkerTime(at, now, wizard),
            clickable && resetActionLabel(reset)])}${index === keyboardResetIndex ? w('; use left and right arrow keys to explore detected resets', '; use left and right arrow keys to explore witnessed replenishments') : ''}`}
          onfocus=${() => {
            setKeyboardResetAt(index);
            showResetTooltip(reset, index);
          }} onblur=${hideTooltip}
          onkeydown=${(event) => {
            if (clickable && (event.key === 'Enter' || event.key === ' ')) {
              event.preventDefault();
              toggleReset(reset);
              return;
            }
            focusChartItemByKey(event, index, '.usage-reset-mark .usage-marker-hit-target', resetMarkers.length);
          }} />
      </g>`;
    })}
    ${scheduledResetVisible && html`<g class="usage-scheduled-reset">
      <line x1=${x(resetAt)} x2=${x(resetAt)} y1=${PAD.top} y2=${H - PAD.bottom} />
      <line class="usage-marker-hit-target" x1=${x(resetAt)} x2=${x(resetAt)} y1=${PAD.top} y2=${H - PAD.bottom}
        tabIndex="0" role="img"
        aria-label=${`${w('Next reset', 'Next replenishment')}; ${scope}; ${new Date(resetAt).toLocaleString()}; ${relativeMarkerTime(resetAt, now, wizard)}`}
        onfocus=${() => showScheduledResetTooltip()} onblur=${hideTooltip} />
    </g>`}
    ${hasForecastLine && html`<${Fragment}>
      <line class="usage-forecast-line" x1=${x(latest.time)} y1=${y(pointValue(latest))}
        x2=${x(forecastAt)} y2=${y(forecastValue)} />
      <line class="usage-forecast-hit-target" x1=${x(latest.time)} y1=${y(pointValue(latest))}
        x2=${x(forecastAt)} y2=${y(forecastValue)} tabIndex="0" role="img"
        aria-label=${ariaClauses([w('Prediction', 'Prophecy'), scope,
          `${formatValue(forecastValue)} at ${new Date(forecastAt).toLocaleString()}`,
          beforeResetLabel(resetAt, forecastAt, wizard)])}
        onfocus=${() => showForecastTooltip(1)} onblur=${hideTooltip} />
    </${Fragment}>`}
    ${now > start && now < horizon && html`<g class="usage-now-mark">
      <line x1=${x(now)} x2=${x(now)} y1=${PAD.top} y2=${H - PAD.bottom} />
      <line class="usage-marker-hit-target" x1=${x(now)} x2=${x(now)} y1=${PAD.top} y2=${H - PAD.bottom}
        tabIndex="0" role="img" aria-label=${ariaClauses([w('Now', 'This moment'), scope,
          new Date(now).toLocaleString(), beforeResetLabel(resetAt, now, wizard)])}
        onfocus=${() => showNowTooltip()} onblur=${hideTooltip} />
    </g>`}
    ${pointMarkers.map((point, index) => {
      const pointResetLabel = beforeResetLabel(finiteDate(point.resets_at), point.time, wizard);
      const actionLabel = point.excluded ? w('include this sample', 'reveal this reading') : w('exclude this sample', 'veil this reading');
      return html`<g class=${`usage-point-mark${point.excluded ? ' excluded' : ''}${tooltip?.pointAt === point.time ? ' active' : ''}`} key=${point.at}>
        <circle class="usage-point" cx=${x(point.time)} cy=${y(pointValue(point))} r="2.25" />
        <circle class="usage-point-hit-target" cx=${x(point.time)} cy=${y(pointValue(point))} r="8"
          tabIndex=${index === keyboardPointIndex ? '0' : '-1'} role="button" aria-pressed=${Boolean(point.excluded)}
          aria-label=${`${ariaClauses([
            point.excluded ? w('Excluded sample', 'Veiled reading') : w('Sample', 'Reading'), scope,
            `${formatValue(pointValue(point))} at ${new Date(point.time).toLocaleString()}`, pointResetLabel, actionLabel,
          ])}${index === keyboardPointIndex ? w('; use left and right arrow keys to explore samples', '; use left and right arrow keys to explore readings') : ''}`}
          onfocus=${() => {
            setKeyboardPointAt(index);
            showPointTooltip(point);
          }} onblur=${hideTooltip}
          onkeydown=${(event) => {
            if (event.key === 'Enter' || event.key === ' ') {
              event.preventDefault();
              togglePoint(point);
              return;
            }
            focusChartItemByKey(event, index, '.usage-point-hit-target', pointMarkers.length);
          }} />
      </g>`;
    })}
    <rect class="usage-chart-hover-surface" x=${PAD.left} y=${PAD.top}
      width=${W - PAD.left - PAD.right} height=${H - PAD.top - PAD.bottom}
      aria-hidden="true" onmouseenter=${updateChartHover} onmousemove=${updateChartHover}
      onmouseleave=${hideTooltip} onclick=${toggleNearestPoint} />
  </svg>
  ${tooltip && html`<${ChartTooltip} tooltip=${tooltip} svgRef=${svgRef} frameRef=${frameRef} size=${size} />`}
  </div>`;
}
