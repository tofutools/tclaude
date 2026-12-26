// chat-tab-threads.js -- the page of the threads in the chat: the open ones, or those
// marked done, everywhere or in one channel.
//
//   createThreadList   which are shown, and what was read
//   ThreadsPane        the page

import { h } from 'preact';
import { useLayoutEffect, useRef } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { AsyncLoadState } from './async-load-state.js';
import { Avatar } from './chat-tab-posts.js';
import { authorName, chatLocation, clockTime, dayLabel, isDirect, OPERATOR, postTitle, threadStatus, unreadOf } from './chat-tab-model.js';
import { FoundRow, nameOf, PlaceSelect } from './chat-tab-search.js';
import { ForYouCount } from './chat-tab-list.js';
import { Button, Seg } from './ui-components.js';

const html = htm.bind(h);

// threadsItem writes what is shown for the address, and readThreads reads it from there.
export function threadsItem({ done = false, in: channel = '' } = {}) {
  return new URLSearchParams({ ...(done ? { done: '1' } : {}), ...(channel ? { in: channel } : {}) }).toString();
}
export function readThreads(item = '') {
  const params = new URLSearchParams(item);
  return { done: params.get('done') === '1', in: params.get('in') || '' };
}

const EMPTY = { phase: 'idle', error: null, rows: [], more: false, next: '', loadingOlder: false, news: false };

// takeThreads puts the first page, read again, into rows without moving any: what is
// there changes in its place, one that went to the other list says so, and news is
// whether something belongs further up.
export function takeThreads(rows, page, more) {
  const now = new Map(page.map((row) => [row.thread, row]));
  const known = new Map(rows.map((row) => [row.thread, row]));
  const newer = (a, b) => Date.parse(a.at) > Date.parse(b.at);
  const last = page.at(-1);
  const news = page.some((row) => {
    const old = known.get(row.thread);
    return old ? old !== rows[0] && newer(row, old) : !rows.length || newer(row, rows.at(-1));
  });
  return {
    news,
    rows: rows.map((row) => now.get(row.thread) || (!more || newer(row, last) ? { ...row, moved: true } : row)),
  };
}

// createThreadList keeps one list. One that is opened again, by Back, is still there
// with its place.
export function createThreadList({ api, along = () => false }) {
  const item = signal('');
  const view = signal(EMPTY);
  let turn = 0; // of the reading that counts: a later one ends it
  let checking = null;
  const read = (before = '') => {
    const { done, in: channel } = readThreads(item.peek());
    return api.threads({ state: done ? 'done' : 'open', channel, along: along(), before });
  };
  const run = async (keep = false) => {
    const mine = ++turn;
    if (!keep) { self.top = 0; view.value = { ...EMPTY, phase: 'loading' }; }
    try {
      const { rows, more, next } = await read();
      if (mine !== turn) return;
      self.top = 0;
      view.value = { ...EMPTY, phase: 'ready', rows, more, next };
    } catch (error) {
      if (mine === turn) view.value = keep ? { ...view.peek(), error } : { ...EMPTY, phase: 'error', error };
    }
  };
  const self = {
    item,
    view,
    top: 0, // how far the page was scrolled
    open(next, again = false) {
      if (!again && next === item.peek() && view.peek().phase === 'ready') { void self.check(); return; }
      item.value = next;
      void run();
    },
    retry: () => void run(),
    // refresh shows what is new, from the top.
    refresh: () => run(true),
    // check reads the first page again when something changed in the chat.
    check() {
      if (view.peek().phase !== 'ready') return view.peek().phase === 'error' ? run() : null;
      checking ??= (async () => {
        const mine = turn;
        try {
          const { rows, more } = await read();
          if (mine !== turn) return;
          const taken = takeThreads(view.peek().rows, rows, more);
          view.value = { ...view.peek(), error: null, rows: taken.rows, news: view.peek().news || taken.news };
        } catch (error) {
          if (mine === turn) view.value = { ...view.peek(), error };
        }
      })().finally(() => { checking = null; });
      return checking;
    },
    async older() {
      const { more, next, loadingOlder } = view.peek();
      if (!more || loadingOlder) return;
      const mine = turn;
      view.value = { ...view.peek(), loadingOlder: true, error: null };
      try {
        const found = await read(next);
        if (mine !== turn) return;
        const { rows } = view.peek();
        const known = new Set(rows.map((row) => row.thread));
        view.value = { ...view.peek(), loadingOlder: false, rows: [...rows, ...found.rows.filter((row) => !known.has(row.thread))], more: found.more, next: found.next };
      } catch (error) {
        if (mine === turn) view.value = { ...view.peek(), loadingOlder: false, error };
      }
    },
    // stop ends what is still being asked for, when the page is left.
    stop() {
      turn += 1;
      const { phase, loadingOlder } = view.peek();
      if (phase === 'loading') view.value = EMPTY;
      else if (loadingOlder) view.value = { ...view.peek(), loadingOlder: false };
    },
  };
  return self;
}

const when = (iso) => {
  const day = dayLabel(iso);
  if (day === 'Today') return clockTime(iso);
  if (day === 'Yesterday') return day;
  const date = new Date(iso);
  return date.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short', ...(date.getFullYear() !== new Date().getFullYear() ? { year: 'numeric' } : {}) });
};
const textOf = (post) => (post.deleted_at ? 'This post was deleted.' : post.title || postTitle(post.body || '') || (post.files || []).map((file) => file.filename).join(', '));

function ThreadRow({ row, done, channels, onOpen }) {
  const { first, last, channel, replies = 0 } = row;
  const news = unreadOf({ named: channels.find((entry) => entry.id === channel.id)?.unread?.threads?.[row.thread]?.named });
  const status = threadStatus(row);
  const by = row.updated_by === OPERATOR ? 'you' : row.updated_by_name || row.updated_by;
  const facts = [nameOf(channel), first.author === OPERATOR ? 'you' : authorName(first), replies > 0 && `${replies} ${replies === 1 ? 'reply' : 'replies'}`,
    done && !row.moved && by && `marked done by ${by}`].filter(Boolean).join(' · ');
  const tag = row.moved ? (done ? 'opened again' : 'done') : status.kind === 'you' || status.kind === 'other' ? status.text : '';
  return html`<${FoundRow} class="chat-hit chat-thread-row" to=${chatLocation(channel.id, row.thread)} what=${{ channel: channel.id, thread: row.thread }} onOpen=${onOpen}>
    <${Avatar} post=${first} />
    <span class="chat-hit-text">
      <span class="chat-thread-line"><span class=${`chat-thread-title${news.named ? ' chat-thread-new' : ''}`}>${textOf(first)}</span><time datetime=${row.at}>${when(row.at)}</time></span>
      <span class="chat-thread-line"><span class="chat-thread-last">${last ? html`<b>${last.author === OPERATOR ? 'you' : authorName(last)}:</b> ${textOf(last)}` : html`<i>no answer yet</i>`}</span>
        <${ForYouCount} count=${news.named} text=${news.text} /></span>
      <span class="chat-thread-line"><small>${facts}</small>${tag && html`<span class=${`ui-tag${row.moved ? '' : status.kind === 'you' ? ' chat-status-you' : ' ui-tag-accent'}`} title=${tag}>${status.kind === 'you' && !row.moved ? '◆ ' : ''}${tag}</span>`}</span>
    </span>
  <//>`;
}

// ThreadsPane shows a list, and asks for another by onShow(item). channels are the
// operator's, with what is new in them; places are those one can choose from.
export function ThreadsPane({ threads, channels, places, onShow, onOpen, onBack }) {
  const item = threads.item.value;
  const { phase, error, rows, more, loadingOlder, news } = threads.view.value;
  const shown = readThreads(item);
  const box = useRef(null);
  const first = rows[0]?.thread;
  useLayoutEffect(() => { if (box.current) box.current.scrollTop = threads.top; }, [item, first]);
  const show = (change) => onShow(threadsItem({ ...shown, ...change }));
  const refresh = async () => {
    await threads.refresh();
    if (!box.current) return;
    box.current.scrollTop = 0;
    box.current.querySelector('.chat-thread-row')?.focus({ preventScroll: true });
  };
  return html`<section class="chat-pane chat-channel-pane chat-search chat-threads" aria-label="Threads">
    <div class="chat-head">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      <h2 class="chat-title">Threads</h2>
      <span class="chat-facts">${shown.done ? 'done, the last one first' : 'open, the newest answer first'}</span>
    </div>
    <div class="chat-search-form chat-threads-form">
      <${Seg} aria-label="Which threads">${[['Open', false], ['Done', true]].map(([text, done]) => html`<${Button} key=${text} size="sm" aria-pressed=${shown.done === done} onClick=${() => show({ done })}>${text}<//>`)}<//>
      <div class="chat-search-filters"><label>In <${PlaceSelect} name="chat-threads-in" value=${shown.in} channels=${places} onChange=${(channel) => show({ in: channel })} /></label></div>
    </div>
    <div class="chat-search-found" ref=${box} onScroll=${(event) => { threads.top = event.currentTarget.scrollTop; }}>
      ${news && html`<div class="chat-threads-news"><${Button} size="sm" variant="primary" onClick=${refresh}>${shown.done ? 'More were marked done' : 'New answers'}<//></div>`}
      ${(phase === 'loading' || phase === 'error') && html`<${AsyncLoadState} label="Threads" retry=${threads.retry} request=${{ phase, hasLoaded: false, error: error?.message || null }} />`}
      ${phase === 'ready' && html`
        ${error && html`<p class="chat-stale" role="status">No news at the moment: ${error.message}. Trying again.</p>`}
        ${rows.length > 0 && html`<ul>${rows.map((row) => html`<${ThreadRow} key=${row.thread} row=${row} done=${shown.done} channels=${channels} onOpen=${onOpen} />`)}</ul>`}
        ${!rows.length && !news && html`<p class="ui-empty chat-none">${shown.done ? 'No thread is marked done here.' : 'No open threads here.'}</p>`}
        ${more && html`<${Button} size="sm" busy=${loadingOlder} disabled=${loadingOlder} onClick=${threads.older}>${loadingOlder ? 'Loading…' : 'Older threads'}<//>`}`}
    </div>
  </section>`;
}

// ThreadsButton leads from a channel to its threads.
export const ThreadsButton = ({ channel, onThreads }) => html`<${Button} size="sm" class="chat-threads-button" title=${isDirect(channel) ? 'Threads in this direct message' : 'Threads in this channel'} onClick=${() => onThreads(threadsItem({ in: channel.id }))}>☰<span> Threads</span><//>`;
