// chat-tab-widths.js -- how wide the list, the thread and the members are: a grip on the edge
// of each is dragged. A width is a CSS variable of the tab, so a drag draws no post again.
// The limits are in chat-tab.css: where the window has no room for what was chosen, it gives
// way for as long. They are kept for each size of screen, in the dashboard's prefs.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';

const html = htm.bind(h);

const KEPT = 'tclaude.dash.chat.widths';
const SCREENS = 8; // of so many
// side is the way the pointer goes to make it wider.
const PANELS = {
  list: { of: '.chat-list', side: 1, min: 180, max: 420, title: 'Drag to make the list wider or narrower' },
  thread: { of: '.chat-thread-pane', side: -1, min: 280, max: Infinity, title: 'Drag to make the thread wider or narrower' },
  members: { of: '.chat-members', side: -1, min: 220, max: 480, title: 'Drag to make the members wider or narrower' },
};
const variable = (panel) => `--chat-${panel}-width`;

const screenNow = () => `${globalThis.screen?.width || 0}x${globalThis.screen?.height || 0}`;

// What is kept: [[screen, { panel: width }], …], the screen used last first.
function readAll(prefs) {
  try {
    const kept = JSON.parse(prefs.getItem(KEPT));
    return Array.isArray(kept) ? kept.filter((one) => Array.isArray(one) && one[1] && typeof one[1] === 'object') : [];
  } catch { return []; }
}
const readOf = (prefs, screen) => Object.fromEntries(Object.entries(readAll(prefs).find(([its]) => its === screen)?.[1] || {})
  .filter(([panel, width]) => PANELS[panel] && Number.isFinite(width)));

// useWidths is { style, set }: the variables for the tab, and set(panel, width) that keeps one.
// A window that is moved to a screen of another size takes the widths of that.
export function useWidths(prefs) {
  const [{ screen, widths }, setNow] = useState(() => ({ screen: screenNow(), widths: readOf(prefs, screenNow()) }));
  useEffect(() => {
    const look = () => setNow((now) => (now.screen === screenNow() ? now : { screen: screenNow(), widths: readOf(prefs, screenNow()) }));
    globalThis.addEventListener?.('resize', look);
    return () => globalThis.removeEventListener?.('resize', look);
  }, [prefs]);
  const set = (panel, width) => {
    const next = { ...widths, [panel]: width };
    prefs.setItem(KEPT, JSON.stringify([[screen, next], ...readAll(prefs).filter(([its]) => its !== screen)].slice(0, SCREENS)));
    setNow({ screen, widths: next });
  };
  return { set, style: Object.fromEntries(Object.entries(widths).map(([panel, width]) => [variable(panel), `${width}px`])) };
}

export function Grip({ panel, onWidth }) {
  const drag = useRef(null);
  const { of, side, min, max, title } = PANELS[panel];
  const down = (event) => {
    if (event.button || drag.current) return;
    const grip = event.currentTarget;
    const tab = grip.closest('.chat-tab');
    const pane = tab.querySelector(of);
    if (!pane) return;
    grip.setPointerCapture?.(event.pointerId);
    drag.current = { tab, pane, id: event.pointerId, from: event.clientX, width: pane.getBoundingClientRect().width, before: tab.style.getPropertyValue(variable(panel)), moved: false };
    grip.dataset.dragged = '';
  };
  const move = (event) => {
    const now = drag.current;
    if (!now || event.pointerId !== now.id) return;
    const by = (event.clientX - now.from) * side;
    if (!by && !now.moved) return;
    now.moved = true;
    now.tab.style.setProperty(variable(panel), `${Math.round(Math.max(min, Math.min(max, now.width + by)))}px`);
  };
  const end = (event, keeps) => {
    const now = drag.current;
    if (!now || event.pointerId !== now.id) return;
    drag.current = null;
    delete event.currentTarget.dataset.dragged;
    if (!now.moved) return;
    if (keeps) {
      // What it became, and not where the pointer went beyond the limit. When that is what it
      // was, nothing is drawn, so it is set here too.
      const width = Math.round(now.pane.getBoundingClientRect().width);
      now.tab.style.setProperty(variable(panel), `${width}px`);
      onWidth(panel, width);
    } else if (now.before) now.tab.style.setProperty(variable(panel), now.before);
    else now.tab.style.removeProperty(variable(panel));
  };
  return html`<div class=${`chat-grip chat-grip-${panel}`} title=${title} aria-hidden="true" onMouseDown=${(event) => event.preventDefault()}
    onPointerDown=${down} onPointerMove=${move} onPointerUp=${(event) => end(event, true)} onPointerCancel=${(event) => end(event, false)} onLostPointerCapture=${(event) => end(event, false)}></div>`;
}
