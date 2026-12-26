// chat-tab-choices.js -- a question with options under its text: whoever is asked picks
// with a click. The pick is a normal answer in the thread, and which one counts is the
// daemon's to say (post.choices). For a few seconds it can be undone, before it is sent.

import { h } from 'preact';
import { useContext, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { AgentsContext } from './chat-tab-agents.js';
import { OPERATOR } from './chat-tab-model.js';
import { randomUUID } from './insecure-origin.js';
import { Button, Check } from './ui-components.js';

const html = htm.bind(h);

const UNDO_MS = 5000;

// createPicks keeps what was clicked until the daemon has it. pick({ thread, question,
// pick, key, keepalive }) sends one and throws when that fails.
export function createPicks({ pick, wait = UNDO_MS, timers = globalThis, uuid = randomUUID }) {
  // question → { options, version, key, state: 'waits' | 'sending' | 'sent' | 'failed', error }
  const picks = signal({});
  const words = signal('');
  const running = new Map(); // question → { timer, send }
  const put = (id, entry) => {
    const { [id]: before, ...rest } = picks.peek();
    picks.value = entry ? { ...rest, [id]: entry } : rest;
  };
  const stop = (id) => { timers.clearTimeout(running.get(id)?.timer); running.delete(id); };
  return {
    picks,
    // words is the thread whose field is to be written in ("Something else…").
    words,
    choose(post, options) {
      const before = picks.peek()[post.id];
      if (before?.state === 'sending') return;
      stop(post.id);
      // The same pick after a failure has the same key: it may have arrived.
      const key = before?.state === 'failed' && `${before.options}` === `${options}` ? before.key : uuid();
      const entry = { options, version: post.version, key };
      put(post.id, { ...entry, state: 'waits' });
      const send = async (keepalive = false) => {
        stop(post.id);
        put(post.id, { ...entry, state: 'sending' });
        try {
          await pick({ thread: post.thread || post.id, question: post.id, pick: options, key, keepalive });
          put(post.id, { ...entry, state: 'sent' });
        } catch (error) {
          put(post.id, { ...entry, state: 'failed', error: error.message });
        }
      };
      running.set(post.id, { send, timer: timers.setTimeout(() => void send(), wait) });
    },
    undo(id) { stop(id); put(id, null); },
    // flush sends at once what still waits: the page is being left.
    flush() { for (const { send } of [...running.values()]) void send(true); },
  };
}

// pickOf is what is picked for a question: what was clicked here, until the post is
// newer than that, and else what the daemon says.
export function pickOf(post, entry) {
  const here = entry && entry.state !== 'failed' && !(entry.state === 'sent' && post.version > entry.version) ? entry : null;
  return { picked: here ? here.options : post.choices.picked || [], state: here?.state || '', error: entry?.state === 'failed' ? entry.error : '' };
}

function Option({ option, on, recommended }) {
  return html`<span class="chat-choice-label">${on ? '✓ ' : ''}${option.label}${recommended && html` <span class="ui-tag chat-choice-recommended">recommended</span>`}</span>
    ${option.description && html`<span class="chat-choice-description">${option.description}</span>`}`;
}

// Choices are the options of a post. picks is there where the operator can write, and
// onWords opens the thread's field.
export function Choices({ post, picks = null, onWords = null }) {
  const { options, multi = false, recommend = 0, picked_by: by, can_pick: open } = post.choices;
  const agents = useContext(AgentsContext);
  const { picked, state, error } = pickOf(post, picks?.picks.value[post.id]);
  const [ticked, setTicked] = useState(null);
  const can = !!open && !!picks;
  const chosen = ticked || picked;
  const who = state || by === OPERATOR ? 'You' : agents.get(by)?.title || by;
  const names = picked.map((number) => options[number - 1]?.label).join(', ');
  const look = (on) => `chat-choice${on ? ' chat-choice-on' : picked.length ? ' chat-choice-off' : ''}`;
  const toggle = (number) => setTicked((chosen.includes(number) ? chosen.filter((one) => one !== number) : [...chosen, number]).sort((a, b) => a - b));
  const undo = state === 'waits' && html`<${Button} size="sm" class="chat-choice-undo" onClick=${() => { picks.undo(post.id); setTicked(null); }}>Undo<//>`;
  return html`<div class="chat-choices" role="group" aria-label="Options">
    ${options.map((option, at) => {
      const number = at + 1;
      const on = (multi && can ? chosen : picked).includes(number);
      const what = html`<${Option} option=${option} on=${on && !(multi && can)} recommended=${recommend === number} />`;
      if (!can) return html`<div key=${number} class=${look(on)}>${what}</div>`;
      if (multi) return html`<${Check} key=${number} labelClass=${look(on)} name=${`chat-choice-${post.id}`} checked=${on} disabled=${state === 'sending'} onChange=${() => toggle(number)}><span>${what}</span><//>`;
      return html`<div key=${number} class="chat-choice-row"><button data-ui-exempt type="button" class=${look(on)} aria-pressed=${on} aria-disabled=${state === 'sending' ? 'true' : null}
        onClick=${() => { if (!on) picks.choose(post, [number]); }}>${what}</button>${on && undo}</div>`;
    })}
    ${can && html`<div class="chat-choice-tools">
      ${multi && html`<${Button} size="sm" variant="primary" disabled=${!chosen.length || `${chosen}` === `${picked}` || state === 'sending'} onClick=${() => { picks.choose(post, chosen); setTicked(null); }}>Send<//>${undo}`}
      ${onWords && html`<${Button} size="sm" onClick=${() => { picks.words.value = post.thread || post.id; onWords(); }}>Something else…<//>`}</div>`}
    ${picked.length > 0 && html`<small class="chat-choice-by" role="status">${state === 'waits' ? `${names}: sent in a moment` : `${who} picked ${names}`}</small>`}
    ${error && html`<div class="ui-error" role="alert">Not sent: ${error}</div>`}
  </div>`;
}
