// decision-arrival.js -- making a new decision impossible to miss, without
// taking anything from what the operator is doing.
//
// A decision an agent puts to the operator while the dashboard is open
// slides in as a toast at the top centre: who asks and what, with Answer
// (the decision's form) and Later. It never takes the keyboard: a terminal
// keeps its focus, and both buttons are clicked, not typed into. After
// ARRIVAL_SHOW_MS of the page being in view (or on Later) the toast flies
// along an arc into the "N to decide" chip, which keeps a pulsing ring until
// the operator opens the queue. Several arrivals share one toast. With
// prefers-reduced-motion the toast only fades and the ring holds still.
//
// The page title carries "◆ N ·" while decisions wait, and /?decide=ID (the
// link a decision's push opens) opens that decision's form once.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { decisionFiles } from './decision-form.js';
import { decideTab } from './chat-window-model.js';

const html = htm.bind(h);

export const ARRIVAL_SHOW_MS = 8000;
export const ARRIVAL_LEAVE_MS = 650;
const TITLE_MARK = /^◆ \d+ · /;
const DECIDE_TAB_ID = decideTab().id;

// decideLinkID is the decision /?decide=ID names, 0 for none.
export function decideLinkID(win) {
  try {
    const n = Number(new URLSearchParams(win.location.search).get('decide'));
    return Number.isInteger(n) && n > 0 ? n : 0;
  } catch {
    return 0;
  }
}

// clearDecideLink takes ?decide off the address, so a reload does not open
// the form again.
export function clearDecideLink(win) {
  try {
    const url = new URL(win.location.href);
    if (!url.searchParams.has('decide')) return;
    url.searchParams.delete('decide');
    win.history.replaceState(win.history.state, '', `${url.pathname}${url.search}${url.hash}`);
  } catch { /* the address keeps it; the form opened all the same */ }
}

// titled is the page title with "◆ N · " in front while n decisions wait.
export function titled(title, n) {
  const base = String(title || '').replace(TITLE_MARK, '');
  return n > 0 ? `◆ ${n} · ${base}` : base;
}

// useDecisionTitle keeps the "◆ N · " mark on the page title.
export function useDecisionTitle(n, win) {
  useEffect(() => {
    const doc = win?.document;
    if (!doc) return;
    const next = titled(doc.title, n);
    if (doc.title !== next) doc.title = next;
  }, [n, win]);
  useEffect(() => () => { const doc = win?.document; if (doc) doc.title = titled(doc.title, 0); }, [win]);
}

// useDecisionArrivals follows the queue for decisions that arrive while the
// page is open (those there when it opened are no news): fresh is what the
// toast shows, still waiting; ringing holds until the queue is opened.
export function useDecisionArrivals(queue) {
  const seen = useRef(null);
  if (seen.current === null) seen.current = new Set(queue.map((decision) => decision.id));
  const [freshIds, setFreshIds] = useState([]);
  const [ringing, setRinging] = useState(false);
  const ids = queue.map((decision) => decision.id).join();
  useEffect(() => {
    const added = queue.filter((decision) => !seen.current.has(decision.id));
    for (const decision of added) seen.current.add(decision.id);
    if (added.length) {
      setFreshIds((current) => [...current, ...added.map((decision) => decision.id)]);
      setRinging(true);
    }
    if (!queue.length) setRinging(false);
  }, [ids]);
  const fresh = freshIds.map((id) => queue.find((decision) => decision.id === id)).filter(Boolean);
  return {
    fresh,
    ringing,
    // The toast is gone (answered from it, Later, or its time is up).
    settle: () => setFreshIds([]),
    // The operator opened the queue or a decision: nothing is unseen.
    opened: () => { setFreshIds([]); setRinging(false); },
  };
}

// arrivalText is the toast's two lines.
export function arrivalText(fresh, askerName) {
  const latest = fresh[fresh.length - 1];
  const question = latest?.subject || String(latest?.body || '').split('\n')[0] || 'A decision';
  if (fresh.length > 1) return { title: `${fresh.length} decisions waiting`, sub: `Latest: ${askerName(latest)} asks “${question}”` };
  const { media, pictures, files } = decisionFiles(latest);
  const images = media.length + (pictures || []).filter(Boolean).length;
  const parts = [`${askerName(latest)} asks`, `${(latest.options || []).length} options`];
  if (images) parts.push(`${images} ${images === 1 ? 'image' : 'images'}`);
  if (files.length) parts.push(`${files.length} ${files.length === 1 ? 'file' : 'files'}`);
  return { title: question, sub: parts.join(' · ') };
}

// flyTarget is where the toast goes when it leaves: the "to decide" chip,
// or the queue's tab when the chips are hidden behind the Steward's window.
function flyTarget(doc) {
  return doc?.querySelector('.companion-chip-decide[data-decide-chip]')
    || doc?.querySelector(`[data-tab-id="${DECIDE_TAB_ID}"]`) || null;
}

// DecisionToast shows the arrivals until its time is up, then flies off.
// onAnswer() opens what answers them; onLater() lets them wait.
export function DecisionToast({ fresh, askerName, onAnswer, onLater, onGone, win = globalThis.window, showMs = ARRIVAL_SHOW_MS, leaveMs = ARRIVAL_LEAVE_MS }) {
  const [leaving, setLeaving] = useState(null);
  const [hovered, setHovered] = useState(false);
  const [visible, setVisible] = useState(() => win?.document?.visibilityState !== 'hidden');
  const node = useRef(null);
  const count = fresh.length;
  useEffect(() => {
    const doc = win?.document;
    if (!doc) return undefined;
    const sync = () => setVisible(doc.visibilityState !== 'hidden');
    doc.addEventListener('visibilitychange', sync);
    return () => doc.removeEventListener('visibilitychange', sync);
  }, [win]);
  // A new arrival brings it back and starts the clock again.
  useEffect(() => { setLeaving(null); }, [count]);
  const leave = () => {
    const from = node.current?.getBoundingClientRect?.();
    const to = flyTarget(win?.document)?.getBoundingClientRect?.();
    const fly = from && to ? { x: to.left + to.width / 2 - (from.left + from.width / 2), y: to.top + to.height / 2 - (from.top + from.height / 2) } : null;
    setLeaving(fly || { x: 0, y: 0, fade: true });
  };
  // The clock runs only while the page is in view and the pointer is not on
  // the toast: a toast nobody saw is not done.
  useEffect(() => {
    if (leaving || !visible || hovered || !count) return undefined;
    const timer = win.setTimeout(leave, showMs);
    return () => win.clearTimeout(timer);
  }, [leaving, visible, hovered, count]);
  useEffect(() => {
    if (!leaving) return undefined;
    const timer = win.setTimeout(onGone, leaveMs);
    return () => win.clearTimeout(timer);
  }, [leaving]);
  if (!count) return null;
  const { title, sub } = arrivalText(fresh, askerName);
  const style = leaving && !leaving.fade ? `--decision-fly-x:${Math.round(leaving.x)}px;--decision-fly-y:${Math.round(leaving.y)}px` : null;
  return html`<div ref=${node} class=${`decision-toast${leaving ? (leaving.fade ? ' fading' : ' leaving') : ''}`} style=${style}
    role="status" aria-live="polite" onMouseEnter=${() => setHovered(true)} onMouseLeave=${() => setHovered(false)}>
    <span class="decision-toast-mark" aria-hidden="true">◆</span>
    <span class="decision-toast-text"><b>${title}</b><span>${sub}</span></span>
    <${Button} size="sm" variant="primary" class="decision-toast-answer" onClick=${onAnswer}>${count > 1 ? 'Open them' : 'Answer'}<//>
    <${Button} size="sm" class="decision-toast-later" title="It stays in “to decide”" onClick=${() => { onLater?.(); leave(); }}>Later<//>
    ${!leaving && html`<span class="decision-toast-clock" style=${`animation-duration:${showMs}ms;animation-play-state:${visible && !hovered ? 'running' : 'paused'}`} aria-hidden="true"></span>`}
  </div>`;
}
