// chat-tab-choices.js -- a question with options under its text: whoever is asked picks
// with a click. The pick is a normal answer in the thread, and which one counts is the
// daemon's to say (post.choices). For a few seconds it can be undone, before it is sent.

import { h } from 'preact';
import { useContext, useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { AgentsContext } from './chat-tab-agents.js';
import { OPERATOR, waitsForYou } from './chat-tab-model.js';
import { useKeepFocus } from './chat-tab-propose.js';
import { EndButton, Ended, ending, EXPLAINS } from './chat-tab-question.js';
import { randomUUID } from './insecure-origin.js';
import { Button, Check } from './ui-components.js';

const html = htm.bind(h);

// UNDO_MS is for a daemon that names no time.
export const UNDO_MS = 3000;

// createPicks keeps what was clicked until the daemon has it; wait() is for how long it can
// be undone. pick({ thread, question,
// pick, key, keepalive }) sends one, answers with the post, and throws when that
// fails, which notify tells too: the question can be out of sight by then. With no options
// (ENDS, EXPLAINS) the question is ended instead: end({ question, end, explain, key, keepalive },
// thread). called() is the operator's name.
export function createPicks({ pick, end = null, called = () => '', notify = () => {}, wait = () => UNDO_MS, timers = globalThis, uuid = randomUUID }) {
  // question → { thread, text, at, options, quiet, version, key, state: 'waits' | 'sending' | 'sent' | 'failed', error, seq }
  const picks = signal({});
  const words = signal('');
  const running = new Map(); // question → { timer, send }
  const put = (id, entry) => {
    const { [id]: before, ...rest } = picks.peek();
    picks.value = entry ? { ...rest, [id]: entry } : rest;
  };
  const flights = new Map(); // question → what is being sent
  const stop = (id) => { timers.clearTimeout(running.get(id)?.timer); running.delete(id); };
  return {
    picks,
    // words is the thread whose field is to be written in ("Something else…").
    words,
    choose(post, options) {
      const before = picks.peek()[post.id];
      const explain = options === EXPLAINS;
      if (before?.state === 'sending') return;
      stop(post.id);
      // The same pick after a failure has the same key: it may have arrived.
      const key = before?.state === 'failed' && !isOver(post, before) && `${before.options}` === `${options}` && before.explain === explain ? before.key : uuid();
      // Who asked withdraws it without a post.
      const quiet = !options.length && post.author === OPERATOR;
      const entry = { thread: post.thread || post.id, text: options.length ? textOf(post, options) : dismissText(post, called(), explain), quiet, explain, answers: !!options.length || !!post.choices?.can_pick, at: new Date().toISOString(), options, version: post.version, key };
      const fly = async (keepalive) => {
        stop(post.id);
        put(post.id, { ...entry, state: 'sending' });
        try {
          const answer = await (options.length ? pick({ thread: entry.thread, question: post.id, pick: options, key, keepalive }) : end({ question: post.id, end: true, ...(explain ? { explain } : {}), key, keepalive }, entry.thread));
          put(post.id, { ...entry, state: 'sent', seq: answer?.seq || 0 });
        } catch (error) {
          put(post.id, { ...entry, state: 'failed', error: error.message });
          notify(!options.length ? `The question was not ended: ${error.message}` : `Your pick “${options.map((number) => post.choices.options[number - 1]?.label).join(', ')}” was not confirmed: ${error.message}`, true);
        }
      };
      const send = (keepalive = false) => {
        const flight = fly(keepalive).finally(() => { if (flights.get(post.id)?.flight === flight) flights.delete(post.id); });
        flights.set(post.id, { thread: entry.thread, flight });
        return flight;
      };
      const time = wait();
      if (!time) { void send(); return; }
      put(post.id, { ...entry, state: 'waits' });
      running.set(post.id, { thread: entry.thread, send, timer: timers.setTimeout(() => void send(), time) });
    },
    undo(id) { stop(id); put(id, null); },
    async reopen(post) {
      put(post.id, null);
      try { await end({ question: post.id, end: false }); } catch (error) { notify(`Not opened again: ${error.message}`, true); }
    },
    // settle sends at once what still waits in a thread, and is over when it is there: what is
    // written after it comes after it.
    async settle(thread) {
      for (const one of [...running.values()]) if (one.thread === thread) void one.send();
      await Promise.all([...flights.values()].filter((one) => one.thread === thread).map(({ flight }) => flight));
    },
    // flush sends at once what still waits: the page is being left.
    flush() { for (const { send } of [...running.values()]) void send(true); },
  };
}

// textOf is the text of the answer, as the daemon writes it (ChatPick.Text).
function textOf(post, options) {
  const labels = (numbers) => numbers.map((number) => post.choices.options[number - 1]?.label).join(', ');
  const before = post.choices.picked || [];
  return `${labels(options)}${before.length ? ` (was: ${labels(before)})` : ''}`;
}

// dismissText is that of an answer that ends the question, as the daemon writes it (chatEndText).
const dismissText = (post, name, explain) => `${name || 'The operator'} dismissed the question${explain ? ' and will explain what to do instead' : ''}.${post.choices ? ' No option was chosen.' : ''}`;

const isOver = (post, entry) => ['sent', 'failed'].includes(entry.state) && post.version > entry.version;

// withPicks is a thread's state after what was clicked in it: from the click on it does not wait
// for the operator, until the daemon's own state has the answer, or it failed. An older question
// that is ended there (not answers) changes nothing: the newest one is what it waits with.
export function withPicks(thread, id, picks) {
  if (!waitsForYou(thread)) return thread;
  const answered = Object.values(picks?.picks.value || {}).some((entry) => entry.thread === id && entry.answers
    && (['waits', 'sending'].includes(entry.state) || (entry.state === 'sent' && (thread.last_seq || 0) < entry.seq)));
  return answered ? { ...thread, waits_for: null } : thread;
}

// sendingIn are the answers in a thread that are not there yet, as posts to show under
// those that are: what was picked there. Each goes as the real one comes.
export function sendingIn(picks, first, posts) {
  const last = posts.at(-1)?.seq || 0;
  return Object.entries(picks?.picks.value || {}).filter(([id, entry]) => {
    const question = [first, ...posts].find((post) => post?.id === id);
    return !entry.quiet && entry.thread === first?.id && !(entry.state === 'sent' && entry.seq <= last) && !(entry.state === 'failed' && question && isOver(question, entry));
  }).map(([id, entry], at) => ({
    id: `sending-${id}`, thread: entry.thread, seq: last + 1 + at, author: OPERATOR, author_name: OPERATOR, body: entry.text, created_at: entry.at,
    sending: { state: entry.state, error: entry.error, undo: () => picks.undo(id) },
  }));
}

// Sending is on such a post, where the real one has its buttons.
export function Sending({ sending: { state, error, undo } }) {
  const box = useRef(null);
  useKeepFocus(box);
  return html`<span ref=${box} class="chat-sending">${state === 'failed' ? html`<span class="ui-error" role="alert">Not sent: ${error}</span> <${Button} size="sm" onClick=${undo}>Remove<//>`
    : html`<span role="status">sending…</span>${state === 'waits' && html` <${Button} size="sm" class="chat-sending-undo" onClick=${undo}>Undo<//>`}`}</span>`;
}

// pickOf is what is picked for a question: what was clicked here, until the post is
// newer than that, and else what the daemon says.
export function pickOf(post, entry) {
  const over = !entry || isOver(post, entry);
  const failed = !over && entry.state === 'failed' && entry.options.length > 0;
  const here = over || entry.state === 'failed' || ending(entry) ? null : entry;
  return { picked: here ? here.options : post.choices.picked || [], state: here?.state || '', error: failed ? entry.error : '', tried: failed ? entry.options : null };
}

// Undo is there for a few seconds. When it goes with the focus on it, that goes to the
// options and not to the page's body.
function Undo({ onClick }) {
  const root = useRef(null);
  useLayoutEffect(() => {
    const own = root.current;
    return () => {
      if (own.contains(globalThis.document.activeElement)) own.closest('.chat-choices')?.querySelector('.chat-choice-on:is(button), button.chat-choice, .chat-choice input')?.focus({ preventScroll: true });
    };
  }, []);
  return html`<span ref=${root}><${Button} size="sm" class="chat-choice-undo" onClick=${onClick}>Undo<//></span>`;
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
  const { picked, state, error, tried } = pickOf(post, picks?.picks.value[post.id]);
  const [ticked, setTicked] = useState(null);
  const entry = picks?.picks.value[post.id];
  const ended = !!post.question?.ended || (ending(entry) && !isOver(post, entry));
  const can = !!open && !!picks && !ended;
  const chosen = ticked || tried || picked;
  // Whoever is asked can end the question without a pick, unless one counts already.
  const dismiss = !!post.question?.can_dismiss;
  // Back to what counts already is no new pick.
  const choose = (numbers) => {
    if (`${numbers}` === `${post.choices.picked || []}`) picks.undo(post.id); else picks.choose(post, numbers);
    setTicked(null);
  };
  const who = state || by === OPERATOR ? 'You' : agents.get(by)?.title || by;
  const names = picked.map((number) => options[number - 1]?.label).join(', ');
  const look = (on) => `chat-choice${on ? ' chat-choice-on' : picked.length || ended ? ' chat-choice-off' : ''}`;
  const toggle = (number) => setTicked((chosen.includes(number) ? chosen.filter((one) => one !== number) : [...chosen, number]).sort((a, b) => a - b));
  const undo = state === 'waits' && html`<${Undo} onClick=${() => { picks.undo(post.id); if (multi) setTicked(picked); }} />`;
  return html`<div class="chat-choices" role="group" aria-label="Options">
    ${options.map((option, at) => {
      const number = at + 1;
      const on = (multi && can ? chosen : picked).includes(number);
      const what = html`<${Option} option=${option} on=${on && !(multi && can)} recommended=${recommend === number} />`;
      if (!can) return html`<div key=${number} class=${look(on)}>${what}</div>`;
      if (multi) return html`<${Check} key=${number} labelClass=${look(on)} name=${`chat-choice-${post.id}`} checked=${on} disabled=${state === 'sending'} onChange=${() => toggle(number)}><span>${what}</span><//>`;
      return html`<div key=${number} class="chat-choice-row"><button data-ui-exempt type="button" class=${look(on)} aria-pressed=${on} aria-disabled=${state === 'sending' ? 'true' : null}
        onClick=${() => { if (!on) choose([number]); }}>${what}</button></div>`;
    })}
    ${can && html`<div class="chat-choice-tools">
      ${multi && html`<${Button} size="sm" variant="primary" disabled=${!chosen.length || `${chosen}` === `${picked}` || state === 'sending'} onClick=${() => choose(chosen)}>Send<//>`}
      ${onWords && html`<${Button} size="sm" title=${dismiss ? 'None of them: whoever asked is told that you will explain what to do instead' : null} onClick=${() => {
        if (dismiss) picks.choose(post, EXPLAINS); else if (state === 'waits') picks.undo(post.id);
        picks.words.value = post.thread || post.id;
        onWords();
      }}>Something else…<//>`}
      ${post.question?.can_end && !picked.length && html`<${EndButton} post=${post} picks=${picks} />`}</div>`}
    ${post.question && !picked.length && (ended || !can || entry?.state === 'failed') && html`<${Ended} post=${post} picks=${picks} bare=${can} />`}
    ${post.question?.words && !picked.length && !ended && html`<small class="chat-choice-by">Answered in words</small>`}
    ${picked.length > 0 && html`<div class="chat-choice-now"><small class="chat-choice-by" role="status">${state === 'waits' ? 'Sent in a moment' : `${who} picked ${names}`}</small>${undo && html`<span aria-hidden="true">·</span>${undo}`}</div>`}
    ${error && html`<div class="ui-error" role="alert">Not confirmed: ${error}</div>`}
  </div>`;
}
