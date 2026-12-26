// chat-tab-refs.js -- the things of tclaude that a text names: posts, board tasks, channels
// and agents, by their ids or by a link of the dashboard to them. Each is a sign with its
// name. The daemon says what an id is for the operator (GET /v1/chat/refs); what they may
// not see, or is not there, stays the bare id.
//
// Another kind of thing is another entry in KINDS.

import { createContext, h } from 'preact';
import { useContext, useEffect } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { authorName, clockTime, dayLabel, postTitle } from './chat-tab-model.js';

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
// dashboard that opens such a thing. "" for any other.
export function refOf(href, origin = globalThis.location?.origin) {
  const text = String(href || '').trim();
  if (isRef(text)) return text;
  let url;
  try { url = new URL(text); } catch { return ''; }
  if (url.origin !== origin) return '';
  const [tab, ...rest] = url.pathname.split('/').filter(Boolean);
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
      } catch { for (const id of ids) asked.delete(id); } // the next one that wants it asks again
    }
  };
  const ask = (ids) => {
    for (const id of ids) { asked.add(id); queue.add(id); }
    if (queue.size) timer ??= timers.setTimeout(flush, WAIT_MS);
  };
  return {
    things,
    want: (ids) => ask(ids.filter((id) => isRef(id) && !asked.has(id))),
    // changed asks again for what the live connection says has changed: tasks by their
    // ids, and posts and channels by the channel's.
    changed({ tasks = [], channels = [] }) {
      const news = new Set([...tasks, ...channels]);
      ask([...things.peek()].filter(([, thing]) => news.has(thing.id) || news.has(thing.channel?.id)).map(([id]) => id));
    },
  };
}

// RefsContext: refs is a createRefs, open(thing) goes to a thing. Where there is none a
// text keeps its bare ids.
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
  return html`<button data-ui-exempt type="button" class=${`chat-ref${words ? ' chat-ref-words' : ''}${line ? ' chat-ref-line' : ''}`} data-ref=${thing.id} title=${thing.id} disabled=${!context?.open}
    onClick=${(event) => { event.stopPropagation(); context.open(thing); }}>${inside}${more}</button>`;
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
const ALONE = /^\s*(?:\[[^\]]*\]\(([^()\s]+)\)|<?(\S+?)>?)\s*$/;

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
