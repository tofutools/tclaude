// chat-tab-refs.js -- the things of tclaude that a text names: posts, board tasks, channels
// and agents, by their ids or by a link of the dashboard to them. Each is a sign with its
// name. The daemon says what an id is for the operator (GET /v1/chat/refs); what they may
// not see, or is not there, stays the bare id.
//
// Another kind of thing is another entry in KINDS.

import { createContext, h } from 'preact';
import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { authorName, cardFor, CHAT_PAGES, clockTime, dayLabel, postTitle } from './chat-tab-model.js';
import { useDismissablePopover, useLeaveGrace } from './hover-popover.js';
import { navigateToPath } from './nav-history.js';
import { taskPath } from './task-route.js';

const html = htm.bind(h);

const ID = '(?:po_[0-9a-f]{12,}|tk_[0-9a-f]{8,}|ch_[0-9a-f]{8,}|agt_[0-9a-f]{8,32})';
const WHOLE = new RegExp(`^${ID}$`);
// What stands before or after one makes it a part of something else: a path, a longer word.
// Signs of punctuation behind it go with it, so that they start no line.
const IN_TEXT = new RegExp(`(?<![\\w/.:=-])(${ID})(?![\\w/=-])([,.;:!?)\\]]*)`, 'g');

export const isRef = (text) => WHOLE.test(text);

// refParts splits a text at the ids in it: strings, and { id, after }.
export function refParts(text) {
  const out = [];
  let from = 0;
  for (const match of text.matchAll(IN_TEXT)) {
    if (match.index > from) out.push(text.slice(from, match.index));
    out.push({ id: match[1], after: match[2] });
    from = match.index + match[0].length;
  }
  if (from < text.length) out.push(text.slice(from));
  return out;
}

// refOf is the id that a link's address stands for: the id itself, or an address of this
// dashboard that opens such a thing. "" for any other, and for one that says more than the
// id does: a filter, another node, a page of the chat.
export function refOf(href, origin = globalThis.location?.origin) {
  const text = String(href || '').trim();
  if (isRef(text)) return text;
  let url;
  try { url = new URL(text); } catch { return ''; }
  if (url.origin !== origin || url.searchParams.has('filter') || url.searchParams.has('node')) return '';
  const [tab, ...rest] = url.pathname.split('/').filter(Boolean);
  if (tab === 'chat' && CHAT_PAGES.includes(rest[0])) return '';
  let id = '';
  if (tab === 'chat') id = rest.findLast(Boolean) || '';
  else if (tab === 'groups') id = (url.searchParams.get('task') || '').split(':')[0];
  return isRef(id) ? id : '';
}

const WAIT_MS = 30;
const AT_ONCE = 100;

// createRefs keeps what is known of ids, for as long as the page is open. want(ids) asks for
// those it has not asked for, all that come within a moment in one request. load(ids)
// answers { id: thing }.
export function createRefs({ load, timers = globalThis }) {
  const things = signal(new Map());
  const asked = new Set();
  const failed = new Set();
  let queue = new Set();
  let timer = null;
  const flush = async () => {
    timer = null;
    const all = [...queue];
    queue = new Set();
    for (let at = 0; at < all.length; at += AT_ONCE) {
      const ids = all.slice(at, at + AT_ONCE);
      try {
        const found = await load(ids);
        things.value = new Map([...things.peek(), ...ids.map((id) => [id, found[id] || { id, hidden: true }])]);
      } catch { for (const id of ids) { asked.delete(id); failed.add(id); } } // the next one that wants it asks again, or changed
    }
  };
  const ask = (ids) => {
    for (const id of ids) { asked.add(id); failed.delete(id); queue.add(id); }
    if (queue.size) timer ??= timers.setTimeout(flush, WAIT_MS);
  };
  return {
    things,
    want: (ids) => ask(ids.filter((id) => isRef(id) && !asked.has(id))),
    // changed asks again for what the live connection says has changed: tasks by their
    // ids, and posts and channels by the channel's. all is for everything. And for those
    // that could not be asked for.
    changed({ tasks = [], channels = [], all = false }) {
      const news = new Set([...tasks, ...channels]);
      ask([...failed, ...[...things.peek()].filter(([, thing]) => all || news.has(thing.id) || news.has(thing.channel?.id)).map(([id]) => id)]);
    },
  };
}

// RefsContext: refs is a createRefs, open(thing) goes to a thing, find(text) searches
// them, and peek(thing, element) shows its card, or with null lets it go. Where there is no
// context a text keeps its bare ids.
export const RefsContext = createContext(null);

const firstLine = (post) => post.title || postTitle(post.text || '') || post.file?.filename || 'a post';
export const KINDS = {
  post: { mark: '💬', name: (post) => `${authorName(post)}: ${firstLine(post)}`, note: () => '' },
  task: { mark: '☑', name: (task) => task.title, note: (task) => task.stage_name || '' },
  channel: { mark: '#', name: (channel) => channel.name, note: (channel) => (channel.archived ? 'archived' : '') },
  agent: { mark: '@', name: (agent) => agent.name, note: (agent) => (agent.retired ? 'retired' : '') },
};

const isKnown = (thing) => !!thing && !thing.hidden && !!KINDS[thing.kind];

// Ref is the sign of one thing, as it is given: nothing is asked for. words are the
// writer's own, in place of its mark and name. line is the form with a line to itself: a
// task's stage, title, who has it and its pull request.
export function Ref({ thing, words = null, line = false }) {
  const context = useContext(RefsContext);
  if (!isKnown(thing)) return words || thing.id;
  if (thing.gone) return html`<span class="chat-ref chat-ref-gone" title=${thing.id}>${words || html`<s>${thing.id}</s>`} <small>deleted</small></span>`;
  const kind = KINDS[thing.kind];
  const note = kind.note(thing);
  const inside = words || html`<span class="chat-ref-mark" aria-hidden="true">${thing.private ? '🔒' : kind.mark}</span><span class="chat-ref-name">${kind.name(thing)}</span>${note && html`<small>${note}</small>`}`;
  const more = line && thing.kind === 'task' && html`${thing.assignee && html`<small class="chat-ref-who">${thing.assignee.name}</small>`}${thing.pr && html`<small>PR #${thing.pr.number}${thing.pr.state ? `, ${thing.pr.state}` : ''}</small>`}`;
  // An agent has its own card, on a click, and a channel's is on a right-click, as elsewhere.
  const card = thing.kind === 'agent' ? cardFor(thing.id, thing.name, { click: true }) : thing.kind === 'channel' ? cardFor(thing.id, thing.name) : null;
  const peek = card ? {} : { onMouseEnter: (event) => context?.peek?.(thing, event.currentTarget), onMouseLeave: () => context?.peek?.(null), onFocus: (event) => { if (event.currentTarget.matches(':focus-visible')) context?.peek?.(thing, event.currentTarget); }, onBlur: () => context?.peek?.(null) };
  return html`<button data-ui-exempt type="button" ...${card} ...${peek} class=${`chat-ref${words ? ' chat-ref-words' : ''}${line ? ' chat-ref-line' : ''}`} data-ref=${thing.id} title=${thing.id} disabled=${!context?.open}
    onClick=${(event) => { if (thing.kind === 'agent') return; event.stopPropagation(); context.peek?.(null); context.open(thing); }}>${inside}${more}</button>`;
}

// RefById is it for an id in a text; until the daemon has answered it is the bare id.
export function RefById({ id, words = null, after = '' }) {
  const context = useContext(RefsContext);
  useEffect(() => { context?.refs.want([id]); }, [context, id]);
  const thing = context?.refs.things.value.get(id);
  if (!isKnown(thing)) return html`${words || id}${after}`;
  return html`<span class="chat-ref-keep"><${Ref} thing=${thing} words=${words} />${after}</span>`;
}

export const RefText = ({ text }) => refParts(text).map((part, index) => (typeof part === 'string' ? part : html`<${RefById} key=${index} ...${part} />`));

const PREVIEWS = 3;
const FENCE = /^\s*(```|~~~)/;
// Four spaces before it make it code.
const ALONE = /^ {0,3}(?:\[[^\]]*\]\(([^()\s]+)\)|<?(\S+?)>?)\s*$/;

// previewsOf are the ids that stand alone on a line of a post, three at most.
export function previewsOf(body, origin) {
  const out = [];
  let code = false;
  for (const line of String(body || '').split('\n')) {
    if (FENCE.test(line)) { code = !code; continue; }
    const [, link, word] = (!code && line.match(ALONE)) || [];
    const id = refOf(link || word, origin);
    if (id && !out.includes(id)) out.push(id);
    if (out.length === PREVIEWS) break;
  }
  return out;
}

// RefDetails is what the card of a post or a task shows, and its preview in a post.
export function RefDetails({ thing }) {
  if (thing.kind === 'task') {
    return html`<strong class="chat-ref-title">☑ ${thing.title}</strong>
      <p class="chat-ref-facts"><span class="ui-tag">${thing.stage_name}</span> ${[thing.blocked && 'blocked', thing.assignee?.name, thing.pr && `PR #${thing.pr.number}${thing.pr.state ? `, ${thing.pr.state}` : ''}`, `on ${thing.group}’s board`].filter(Boolean).join(' · ')}</p>
      ${thing.brief && html`<p class="chat-ref-text">${thing.brief}</p>`}`;
  }
  const picture = thing.file?.content_type?.startsWith('image/') ? thing.file : null;
  return html`<strong class="chat-ref-title">${authorName(thing)}</strong> <small class="chat-ref-facts">${dayLabel(thing.created_at)}, ${clockTime(thing.created_at)} · ${thing.channel.name}</small>
    ${(thing.title || thing.text) && html`<p class="chat-ref-text">${thing.title || thing.text}</p>`}
    ${picture && html`<img class="chat-ref-picture" src=${picture.url} alt=${picture.filename} loading="lazy" />`}
    <p class="chat-ref-facts">${[thing.replies ? `${thing.replies} ${thing.replies === 1 ? 'reply' : 'replies'}` : '', thing.done && 'done'].filter(Boolean).join(' · ')}</p>`;
}

// openRef goes to a thing: a post in its thread, a task on its board.
export function openRef(thing, show) {
  if (thing.kind === 'task') navigateToPath(taskPath({ taskId: thing.id, group: thing.group }));
  else if (thing.kind === 'channel') show({ channel: thing.id });
  else if (thing.kind === 'post') show({ channel: thing.channel.id, thread: thing.thread || thing.id, ...(thing.thread && thing.seq ? { at: { post: thing.id, seq: thing.seq } } : {}) });
}

const AGAIN_MS = 60000;

// useRefs is the context's value. What the live connection does not tell of, such as the
// state of a pull request, is asked for now and then while the page is seen.
export function useRefs(state, find) {
  const [card, setCard] = useState(null);
  const value = useMemo(() => (state.refs ? { refs: state.refs, find, open: (thing) => openRef(thing, state.show), peek: (thing, from = null) => setCard((now) => (thing ? { thing, from } : now && { ...now, left: true })) } : null), [state]);
  useEffect(() => {
    if (!state.refs) return undefined;
    const timer = globalThis.setInterval(() => { if (state.here()) state.refs.changed({ all: true }); }, AGAIN_MS);
    return () => globalThis.clearInterval(timer);
  }, [state]);
  return { value, card, close: () => setCard(null) };
}

const WAIT_CARD_MS = 300;
const EDGE = 8;

// RefCard is the card of a post or a task beside its sign, for as long as the pointer is
// on one of the two.
export function RefCard({ card, onClose }) {
  const { refs } = useContext(RefsContext);
  const root = useRef(null);
  const [shown, setShown] = useState(false);
  const [place, setPlace] = useState(null);
  const { schedule, cancel } = useLeaveGrace(onClose);
  const { from, left } = card;
  const thing = refs.things.value.get(card.thing.id) || card.thing;
  useEffect(() => {
    setShown(false);
    setPlace(null);
    const timer = globalThis.setTimeout(() => setShown(true), WAIT_CARD_MS);
    return () => globalThis.clearTimeout(timer);
  }, [from]);
  useEffect(() => { if (left) { if (shown) schedule(); else onClose(); } else cancel(); }, [left, from]);
  useLayoutEffect(() => {
    if (!shown || !root.current) return;
    const at = from.getBoundingClientRect();
    const { offsetWidth: width, offsetHeight: height } = root.current;
    const below = at.bottom + 4;
    setPlace({ left: Math.max(EDGE, Math.min(at.left, globalThis.innerWidth - EDGE - width)), top: below + height <= globalThis.innerHeight - EDGE ? below : Math.max(EDGE, at.top - 4 - height) });
  }, [shown, from]);
  useDismissablePopover(root, shown, (why) => { if (why === 'escape' || why === 'outside') onClose(); });
  if (!shown || !isKnown(thing) || thing.gone) return null;
  return html`<div ref=${root} class="chat-ref-card ui-popover" role="tooltip" style=${place ? `left:${place.left}px;top:${place.top}px` : 'visibility:hidden'} onMouseEnter=${cancel} onMouseLeave=${schedule}><${RefDetails} thing=${thing} /></div>`;
}

const CLOSED = 'tclaude.dash.chat.previews.closed';
const CLOSED_MAX = 300;
const closedOnes = () => { try { return JSON.parse(globalThis.localStorage.getItem(CLOSED) || '[]'); } catch { return []; } };

// RefPreviews are the previews under a post. One that is closed stays so in this browser.
export function RefPreviews({ post }) {
  const context = useContext(RefsContext);
  const ids = useMemo(() => previewsOf(post.body), [post.body]);
  const [closed, setClosed] = useState(closedOnes);
  useEffect(() => { if (ids.length) context?.refs.want(ids); }, [context, ids]);
  if (!context || !ids.length) return null;
  const close = (key) => {
    const all = [...closedOnes(), key].slice(-CLOSED_MAX);
    try { globalThis.localStorage.setItem(CLOSED, JSON.stringify(all)); } catch { /* until the page is loaded again */ }
    setClosed(all);
  };
  return ids.map((id) => {
    const thing = context.refs.things.value.get(id);
    const key = `${post.id} ${id}`;
    if (!isKnown(thing) || thing.gone || !['post', 'task'].includes(thing.kind) || closed.includes(key)) return null;
    return html`<div key=${id} class="chat-ref-preview"><button data-ui-exempt type="button" class="chat-ref-close" aria-label="Close the preview" title="Close the preview" onClick=${(event) => { event.stopPropagation(); close(key); }}>✕</button><${RefDetails} thing=${thing} /></div>`;
  });
}

const TYPING_MS = 150;

// useFound are the choices for the words after [[: tasks and threads, by the daemon's
// search. null asks for none. What was found stays until the next answer is there, and
// late is true so long: it is for other words.
export function useFound(words, find) {
  const [found, setFound] = useState({ words: null, choices: [] });
  useEffect(() => {
    if (words === null || !find) { setFound({ words: null, choices: [] }); return undefined; }
    let live = true;
    const timer = globalThis.setTimeout(async () => {
      let all = [];
      try { all = await find(words.trim()); } catch { /* nothing is offered */ }
      if (live) setFound({ words, choices: all.filter(isKnown).map((thing) => ({ id: thing.id, text: thing.id, mark: KINDS[thing.kind].mark, name: KINDS[thing.kind].name(thing), hint: KINDS[thing.kind].note(thing) || (thing.created_at ? dayLabel(thing.created_at) : '') })) });
    }, TYPING_MS);
    return () => { live = false; globalThis.clearTimeout(timer); };
  }, [words, find]);
  return { choices: found.choices, late: words !== null && !!find && found.words !== words };
}
