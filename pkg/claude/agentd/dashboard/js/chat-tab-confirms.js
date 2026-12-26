// chat-tab-confirms.js -- several threads that somebody thinks are done, confirmed in one
// go. For a few seconds it can be undone, before it is sent. Each is confirmed as it was
// read: one that changed or got an answer meanwhile stays, and says so.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { UNDO_MS } from './chat-tab-choices.js';
import { canWrite, toConfirm } from './chat-tab-model.js';
import { useKeepFocus } from './chat-tab-propose.js';
import { Button, Check } from './ui-components.js';

const html = htm.bind(h);

// seenOf is the highest version of what a row shows: the daemon refuses with a later one.
const seenOf = (row) => Math.max(row.version || 0, row.first?.version || 0, row.proposal?.version || 0);

const threads = (count) => `${count} ${count === 1 ? 'thread' : 'threads'}`;
const notConfirmed = ({ done, kept }) => `${done ? `${threads(done)} confirmed, ${kept.size} not` : `${threads(kept.size)} not confirmed`}: ${[...new Set(kept.values())].join('; ')}`;

// createConfirms keeps what is to be confirmed until the daemon has it. confirm(thread,
// seen, keepalive) sends one and throws when that fails; wait() is for how long it can be
// undone.
export function createConfirms({ confirm, refresh = async () => {}, notify = () => {}, wait = () => UNDO_MS, timers = globalThis }) {
  const going = signal(new Map()); // thread → 'waits' | 'sending'
  const result = signal(null); // { done, kept: thread → why }
  let waiting = null; // { rows, timer }
  let last = Promise.resolve();
  const mark = (rows, state) => {
    const next = new Map(going.peek());
    for (const { thread } of rows) if (state) next.set(thread, state); else next.delete(thread);
    going.value = next;
  };
  const take = () => {
    const rows = waiting?.rows || [];
    timers.clearTimeout(waiting?.timer);
    waiting = null;
    return rows;
  };
  const send = (keepalive = false) => {
    const rows = take();
    if (!rows.length) return last;
    mark(rows, 'sending');
    const kept = new Map();
    const one = (row) => confirm(row.thread, row.seen, keepalive).catch((error) => { kept.set(row.thread, error.message); });
    const run = async () => {
      if (keepalive) await Promise.all(rows.map(one)); else for (const row of rows) await one(row);
      result.value = { done: rows.length - kept.size, kept };
      await Promise.resolve(refresh()).catch(() => {});
      mark(rows, '');
      // The page can be out of sight by then.
      if (kept.size) notify(notConfirmed(result.peek()), true);
    };
    last = keepalive ? run() : last.then(run);
    return last;
  };
  return {
    going,
    result,
    choose(rows) {
      void send();
      result.value = null;
      waiting = { rows: rows.map((row) => ({ thread: row.thread, seen: seenOf(row) })), timer: null };
      const time = wait();
      if (!time) { void send(); return; }
      waiting.timer = timers.setTimeout(() => void send(), time);
      mark(waiting.rows, 'waits');
    },
    undo() { mark(take(), ''); },
    // flush sends at once what still waits: the page is being left.
    flush() { void send(true); },
    forget() { result.value = null; },
  };
}

// Undo takes the focus from the button that is gone, and leaves it in the pane.
function Undo({ count, onUndo }) {
  const box = useRef(null);
  useKeepFocus(box);
  useEffect(() => {
    const { activeElement, body } = globalThis.document;
    if (!activeElement || activeElement === body) box.current?.querySelector('button')?.focus({ preventScroll: true });
  }, []);
  return html`<span ref=${box} class="chat-confirm-waits"><span role="status">${threads(count)} confirmed in a moment</span> <${Button} size="sm" class="chat-confirm-undo" onClick=${onUndo}>Undo<//></span>`;
}

// useConfirms gives a page of rows its ticks: bar is what stands above them, tick(row) the
// box of a row, and note(row) what to say in it.
export function useConfirms(confirms, rows, { more = false } = {}) {
  const [ticked, setTicked] = useState(() => new Set());
  useEffect(() => () => confirms?.forget(), [confirms]);
  if (!confirms) return { bar: null, tick: () => null, note: () => '' };
  const going = confirms.going.value;
  const result = confirms.result.value;
  const can = rows.filter((row) => toConfirm(row) && !row.moved && canWrite(row.channel) && !going.has(row.thread));
  const chosen = can.filter((row) => ticked.has(row.thread));
  const waits = [...going.values()].filter((state) => state === 'waits').length;
  const several = can.length > 1;
  const choose = () => { confirms.choose(chosen.length ? chosen : can); setTicked(new Set()); };
  const toggle = ({ thread }) => setTicked((before) => { const next = new Set(before); if (!next.delete(thread)) next.add(thread); return next; });
  const says = result && (result.kept.size ? notConfirmed(result) : `${threads(result.done)} confirmed`);
  const bar = (several || waits > 0 || going.size > 0 || says) && html`<div key="confirms" class="chat-confirms">
    ${several && html`<${Button} size="sm" variant="success" class="chat-confirm-all" onClick=${choose}>${chosen.length ? `✓ Confirm ${chosen.length}` : more ? `✓ Confirm these ${can.length}` : `✓ Confirm all ${can.length}`}<//>`}
    ${waits > 0 ? html`<${Undo} count=${waits} onUndo=${confirms.undo} />` : going.size > 0 ? html`<span role="status">Confirming…</span>` : says && html`<span role="status" class=${result.kept.size ? 'chat-confirm-kept' : ''}>${says}</span>`}
  </div>`;
  const tick = (row, title) => several && can.includes(row) && html`<${Check} labelClass="chat-confirm-tick" name=${`confirm-${row.thread}`} aria-label=${`Confirm: ${title}`} checked=${ticked.has(row.thread)} onChange=${() => toggle(row)} />`;
  const note = (row) => (going.has(row.thread) ? 'confirmed in a moment' : result?.kept.has(row.thread) && toConfirm(row) ? `not confirmed: ${result.kept.get(row.thread)}` : '');
  return { bar, tick, note, going };
}
