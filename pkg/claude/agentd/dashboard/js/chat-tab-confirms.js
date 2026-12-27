// chat-tab-confirms.js -- several threads that somebody thinks are done, confirmed in one
// go. For a few seconds it can be undone, before it is sent. Each is confirmed as it was
// read: one that changed or got an answer meanwhile stays, and says so.

import { h } from 'preact';
import { useEffect, useLayoutEffect, useRef } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { UNDO_MS } from './chat-tab-choices.js';
import { canWrite, toConfirm } from './chat-tab-model.js';
import { useKeepFocus } from './chat-tab-propose.js';
import { Button, Check } from './ui-components.js';

const html = htm.bind(h);

// seenOf is the highest version of what a row shows: the daemon refuses with a later one.
const seenOf = (row) => Math.max(row.version || 0, row.first?.version || 0, row.proposal?.version || 0);

// answeredSince: an answer came after what is to be confirmed. Such a thread needs its own tick.
const answeredSince = (row) => !!row.proposal && row.last_seq > row.proposal.seq;

const threads = (count) => `${count} ${count === 1 ? 'thread' : 'threads'}`;
const notConfirmed = ({ done, kept }) => `${done ? `${threads(done)} confirmed, ${kept.size} not` : `${threads(kept.size)} not confirmed`}: ${[...new Set(kept.values())].join('; ')}`;

// createConfirms keeps what is to be confirmed until the daemon has it. confirm(thread,
// seen, keepalive) sends one and throws when that fails; wait() is for how long it can be
// undone.
export function createConfirms({ confirm, refresh = async () => {}, notify = () => {}, wait = () => UNDO_MS, timers = globalThis }) {
  const going = signal(new Map()); // thread → 'waits' | 'sending'
  const result = signal(null); // { done, kept: thread → why }
  const ticked = signal(new Map()); // thread → seenOf(row) at the tick. It outlives the page: one may open a thread to look
  let waiting = null; // { rows, timer }
  let last = Promise.resolve();
  const batches = new Set(); // what is being sent: { left, now, kept, rest }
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
  const one = async ({ kept }, row, keepalive = false) => {
    try { await confirm(row.thread, row.seen, keepalive); kept.delete(row.thread); } catch (error) { kept.set(row.thread, error.message); }
  };
  const send = () => {
    const rows = take();
    if (!rows.length) return;
    mark(rows, 'sending');
    const kept = new Map();
    const batch = { left: [...rows], now: null, kept, rest: null };
    batches.add(batch);
    last = last.then(async () => {
      while (batch.left.length) {
        batch.now = batch.left.shift();
        await one(batch, batch.now);
      }
      batch.now = null;
      await batch.rest;
      batches.delete(batch);
      result.value = { done: rows.length - kept.size, kept };
      await Promise.resolve(refresh()).catch(() => {});
      mark(rows, '');
      // The page can be out of sight by then.
      if (kept.size) notify(notConfirmed({ done: rows.length - kept.size, kept }), true);
    });
  };
  return {
    going,
    result,
    ticked,
    choose(rows) {
      send();
      result.value = null;
      waiting = { rows: rows.map((row) => ({ thread: row.thread, seen: seenOf(row) })), timer: null };
      const time = wait();
      if (!time) { send(); return; }
      waiting.timer = timers.setTimeout(send, time);
      mark(waiting.rows, 'waits');
    },
    undo() { mark(take(), ''); },
    // flush sends at once all that is left: the page goes. What is on its way goes again, as it
    // may not arrive; one that is done already stays so.
    flush() {
      send();
      for (const batch of batches) {
        const rows = [batch.now, ...batch.left].filter(Boolean);
        batch.left = [];
        batch.rest = Promise.all([batch.rest, ...rows.map((row) => one(batch, row, true))]);
      }
    },
    forget() { result.value = null; },
  };
}

// Undo takes the focus from the button that is gone, and leaves it in the pane.
function Undo({ count, onUndo }) {
  const box = useRef(null);
  useKeepFocus(box);
  useLayoutEffect(() => {
    const { activeElement, body } = globalThis.document;
    if (!activeElement || activeElement === body) box.current?.querySelector('button')?.focus({ preventScroll: true });
  }, []);
  return html`<span ref=${box} class="chat-confirm-waits"><span role="status">${threads(count)} confirmed in a moment</span> <${Button} size="sm" class="chat-confirm-undo" onClick=${onUndo}>Undo<//></span>`;
}

function ConfirmButton({ children, ...rest }) {
  const box = useRef(null);
  useKeepFocus(box);
  return html`<${Button} ...${rest} domRef=${box} size="sm" variant="success" class="chat-confirm-all">${children}<//>`;
}

// useConfirms gives a page of rows its ticks: bar is what stands above them, tick(row) the
// box of a row, and note(row) what to say in it.
export function useConfirms(confirms, rows, { more = false } = {}) {
  useEffect(() => { confirms?.forget(); return () => confirms?.forget(); }, [confirms]);
  if (!confirms) return { bar: null, tick: () => null, note: () => '' };
  const going = confirms.going.value;
  const ticked = confirms.ticked.value;
  const result = confirms.result.value;
  const can = rows.filter((row) => toConfirm(row) && !row.moved && canWrite(row.channel) && !going.has(row.thread));
  const chosen = can.filter((row) => ticked.get(row.thread) === seenOf(row));
  // A tick is for what one saw: it goes as the thread changes, and until one looks again
  // nothing else is confirmed in its place.
  const changed = can.filter((row) => ticked.has(row.thread) && !chosen.includes(row)).length;
  const waits = [...going.values()].filter((state) => state === 'waits').length;
  const several = can.length > 1;
  const plain = can.filter((row) => !answeredSince(row));
  const all = !more && plain.length === can.length;
  const choose = () => { confirms.choose(chosen.length ? chosen : plain); confirms.ticked.value = new Map(); };
  const toggle = (row) => { const next = new Map(ticked); if (chosen.includes(row)) next.delete(row.thread); else next.set(row.thread, seenOf(row)); confirms.ticked.value = next; };
  const says = result && (result.kept.size ? notConfirmed(result) : `${threads(result.done)} confirmed`);
  const bar = (several || waits > 0 || going.size > 0 || says) && html`<div key="confirms" class="chat-confirms">
    ${several && (chosen.length || (!changed && plain.length)) > 0 && html`<${ConfirmButton} onClick=${choose}>${chosen.length ? `✓ Confirm ${chosen.length}` : all ? `✓ Confirm all ${can.length}` : `✓ Confirm ${plain.length} ${plain.length === 1 ? 'thread' : 'threads'}`}<//>`}
    ${several && changed > 0 && html`<span role="status" class="chat-confirm-kept">${changed} changed since you ticked ${changed === 1 ? 'it' : 'them'}: look, and tick again</span>`}
    ${several && !chosen.length && !changed && plain.length < can.length && html`<span>${can.length - plain.length} with a newer answer: tick to confirm</span>`}
    ${waits > 0 ? html`<${Undo} count=${waits} onUndo=${confirms.undo} />` : going.size > 0 ? html`<span role="status">Confirming…</span>` : says && html`<span role="status" class=${result.kept.size ? 'chat-confirm-kept' : ''}>${says}</span>`}
  </div>`;
  const tick = (row, title) => several && can.includes(row) && html`<${Check} labelClass="chat-confirm-tick" name=${`confirm-${row.thread}`} aria-label=${`Confirm: ${title}`} checked=${chosen.includes(row)} onChange=${() => toggle(row)} />`;
  const note = (row) => (going.has(row.thread) ? 'confirmed in a moment' : result?.kept.has(row.thread) && toConfirm(row) ? `not confirmed: ${result.kept.get(row.thread)}` : '');
  return { bar, tick, note, going };
}
