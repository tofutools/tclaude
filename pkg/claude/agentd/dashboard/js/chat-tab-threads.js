// chat-tab-threads.js -- the page of the threads in the chat: the open ones, or those
// marked done, everywhere or in one channel.
//
//   createThreadList   which are shown, and what was read
//   ThreadsPane        the page

import { h } from 'preact';
import { useContext, useEffect, useLayoutEffect, useRef } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { AsyncLoadState } from './async-load-state.js';
import { Avatar, TaskFor } from './chat-tab-posts.js';
import { authorName, cardForChannel, CHAT_THREADS, chatLocation, clockTime, dayLabel, isDirect, OPERATOR, shownLine, threadStatus, unreadOf, shortAuthor, writerOf } from './chat-tab-model.js';
import { useConfirms } from './chat-tab-confirms.js';
import { ChannelNames } from './chat-tab-names.js';
import { FoundRow, nameOf, PlaceSelect } from './chat-tab-search.js';
import { ForYouCount, QuietNews } from './chat-tab-list.js';
import { MutesContext } from './chat-tab-mute.js';
import { MutedState, mutedText } from './chat-tab-muted.js';
import { Button, Seg } from './ui-components.js';

const html = htm.bind(h);

// threadsItem writes what is shown for the address, and readThreads reads it from there.
// confirm are the open ones that somebody thinks are done.
// later has those too that are muted until a time, and noGood leaves out those muted for good.
export function threadsItem({ done = false, confirm = false, later = false, noGood = false, in: channel = '' } = {}) {
  return new URLSearchParams({ ...(done ? { done: '1' } : confirm ? { confirm: '1' } : {}), ...(later ? { later: '1' } : {}), ...(noGood ? { nogood: '1' } : {}), ...(channel ? { in: channel } : {}) }).toString();
}
export function readThreads(item = '') {
  const params = new URLSearchParams(item);
  return { done: params.get('done') === '1', confirm: params.get('confirm') === '1', later: params.get('later') === '1', noGood: params.get('nogood') === '1', in: params.get('in') || '' };
}

const EMPTY = { phase: 'idle', error: null, muted: null, rows: [], more: false, next: '', loadingOlder: false, news: false };

// takeThreads puts the first page, read again, into rows without moving any: what is
// there changes in its place. gone are those that should be in that page and are not, and
// news is whether something belongs further up: by the page's order, as its times are in
// whole seconds. whole says that rows are all there were, and more that the page is not all
// there is.
export function takeThreads(rows, page, { whole, more }) {
  const now = new Map(page.map((row) => [row.thread, row]));
  const places = new Map(rows.map((row, index) => [row.thread, index]));
  const last = page.at(-1);
  const newer = (a, b) => Date.parse(a.at) > Date.parse(b.at);
  const known = page.map((row) => places.get(row.thread));
  const lowest = known.findLastIndex((place) => place !== undefined);
  const news = known.some((place, index) => (place === undefined ? whole || lowest < 0 || index < lowest
    : known.slice(index + 1).some((other) => other < place)));
  return {
    news,
    rows: rows.map((row) => now.get(row.thread) || row),
    gone: rows.filter((row) => !now.has(row.thread) && !row.moved && (!more || newer(row, last))).map((row) => row.thread),
  };
}

// createThreadList keeps one list. One that is opened again, by Back, is still there
// with its place.
export function createThreadList({ api, along = () => false }) {
  const item = signal('');
  const view = signal(EMPTY);
  let turn = 0; // of the reading that counts: a later one ends it
  let checking = null;
  let withAlong = false; // whether what is there was read with what the operator is not in
  const read = (before = '', other = false) => {
    const { done, confirm, later, noGood, in: channel } = readThreads(item.peek());
    return api.threads({ state: done !== other ? 'done' : confirm && !other ? 'proposed' : 'open', channel, along: along(), before, ...(done !== other ? {} : { later: later || other, noGood: noGood && !other }) });
  };
  const change = (moved) => { view.value = { ...view.peek(), rows: view.peek().rows.map((row) => (moved.has(row.thread) ? { ...row, moved: moved.get(row.thread) } : row)) }; };
  const run = async (keep = false) => {
    const mine = ++turn;
    withAlong = along();
    if (keep) view.value = { ...view.peek(), loadingOlder: false };
    else { self.top = 0; view.value = { ...EMPTY, phase: 'loading' }; }
    try {
      const { rows, more, next, muted = null } = await read();
      if (mine !== turn) return;
      self.top = 0;
      view.value = { ...EMPTY, phase: 'ready', rows, more, next, muted };
    } catch (error) {
      if (mine === turn) view.value = keep ? { ...view.peek(), error } : { ...EMPTY, phase: 'error', error };
    }
  };
  const self = {
    item,
    view,
    top: 0, // how far the page was scrolled
    last: '', // the thread that was opened from it
    open(next, again = false) {
      if (!again && next === item.peek() && view.peek().phase === 'ready' && withAlong === along()) { void self.check(); return; }
      item.value = next;
      void run();
    },
    retry: () => void run(),
    // refresh shows what is new, from the top.
    refresh: () => run(true),
    // note says what the operator saw of a thread: it can be far down in the list.
    note(thread, done) {
      const other = done !== readThreads(item.peek()).done;
      if (view.peek().rows.some((row) => row.thread === thread && (row.moved === 'other') !== other)) change(new Map([[thread, other ? 'other' : '']]));
    },
    // named has a thread's new name at once: one far down in the list is not read again.
    named(thread, name) {
      view.value = { ...view.peek(), rows: view.peek().rows.map((row) => (row.thread === thread ? { ...row, name } : row)) };
    },
    // check reads the first page again when something changed in the chat.
    check() {
      if (view.peek().phase !== 'ready') return view.peek().phase === 'error' ? run(true) : null;
      checking ??= (async () => {
        const mine = turn;
        try {
          const { rows, more, muted = null } = await read();
          if (mine !== turn) return;
          const taken = takeThreads(view.peek().rows, rows, { whole: !view.peek().more, more });
          view.value = { ...view.peek(), error: null, muted, rows: taken.rows, news: view.peek().news || taken.news };
          if (!taken.gone.length) return;
          // It went to the top of the other list; or it was deleted, or left with its channel.
          const others = new Set((await read('', true)).rows.map((row) => row.thread));
          if (mine === turn) change(new Map(taken.gone.map((thread) => [thread, others.has(thread) ? 'other' : 'gone'])));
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

// movedNow: one that was muted while it is looked at is not gone.
export const movedNow = (row, mute) => (row.moved === 'gone' && mute ? '' : row.moved);

function ThreadRow({ row: read, mute, done, confirm, several, channels, onOpen }) {
  const row = { ...read, moved: movedNow(read, mute) };
  const { first, last, proposal, channel, replies = 0 } = row;
  const unread = channels.find((entry) => entry.id === channel.id)?.unread;
  const news = unreadOf({ named: unread?.threads?.[row.thread]?.named });
  const status = threadStatus(row);
  const by = row.updated_by === OPERATOR ? 'you' : row.updated_by_name || row.updated_by;
  const facts = [nameOf(channel), shortAuthor(first, 'you'), replies > 0 && `${replies} ${replies === 1 ? 'reply' : 'replies'}`,
    done && !row.moved && by && `marked done by ${by}`].filter(Boolean).join(' · ');
  const tag = row.moved === 'gone' ? (confirm ? 'no longer to confirm' : 'no longer here') : row.moved ? (done ? 'opened again' : 'done') : ['you', 'other', 'proposed'].includes(status.kind) ? status.text : '';
  const title = shownLine({ ...first, state: row });
  const note = confirm ? several.note(row) : '';
  // What was done, and after it the answer that came later.
  const did = confirm && proposal && proposal.id !== last?.id ? proposal : null;
  return html`<${FoundRow} before=${confirm && several.tick(row, title)} draggable=${false} class=${`chat-hit chat-thread-row${confirm && several.going?.has(row.thread) ? ' chat-confirm-going' : ''}${mute && !done ? ' chat-thread-muted' : ''}`} data-thread=${row.thread} to=${chatLocation(channel.id, row.thread)} what=${{ channel: channel.id, thread: row.thread }} onOpen=${onOpen}>
    <${Avatar} post=${writerOf(first)} />
    <span class="chat-hit-text">
      <span class="chat-thread-line"><span class=${`chat-thread-title${news.named ? ' chat-thread-new' : ''}`}><${ChannelNames} text=${title} channels=${first.channels} row /></span><time datetime=${row.at}>${when(row.at)}</time></span>
      ${!first.deleted_at && first.task_for && html`<span class="chat-thread-line"><${TaskFor} start=${row.start || first.task_for} plain /></span>`}
      ${did && html`<span class="chat-thread-line"><span class="chat-thread-last"><b>${authorName(did)}:</b> ${shownLine(did)}</span></span>`}
      <span class="chat-thread-line"><span class="chat-thread-last">${last ? html`<b>${shortAuthor(last, 'you')}:</b> ${shownLine(last)}` : html`<i>no answer yet</i>`}</span>
        <${ForYouCount} count=${news.named} text=${news.text} /><${QuietNews} count=${unread?.quiet?.[row.thread]?.named} /></span>
      <span class="chat-thread-line"><small ...${cardForChannel(channel)}>${facts}</small>${mute && !done && html`<${MutedState} text=${mutedText(mute)} />`}${tag && html`<span class=${`ui-tag${row.moved ? '' : status.kind === 'you' ? ' chat-status-you' : status.kind === 'proposed' ? ' chat-status-proposed' : ' ui-tag-accent'}`} title=${tag}>${status.kind === 'you' && !row.moved ? '◆ ' : ''}${tag}</span>`}</span>
      ${note && html`<span class="chat-confirm-note">${note}</span>`}
    </span>
  <//>`;
}

// ThreadsPane shows a list, and asks for another by onShow(item). channels are the
// operator's, with what is new in them; places are those one can choose from.
export function ThreadsPane({ threads, confirms = null, channels, places, onShow, onOpen, onBack }) {
  const item = threads.item.value;
  const { phase, error, rows, more, loadingOlder, news, muted } = threads.view.value;
  const mutes = useContext(MutesContext);
  const toggle = (name, count, text) => !shown.done && (count > 0 || shown[name]) && html`<${Button} size="sm" class=${shown[name] ? 'active' : ''} pressed=${shown[name]} onClick=${() => show({ [name]: !shown[name] })}>${text} (${count || 0})<//>`;
  const shown = readThreads(item);
  const several = useConfirms(shown.confirm ? confirms : null, rows, { more });
  const box = useRef(null);
  const first = rows[0]?.thread;
  useLayoutEffect(() => { if (box.current) box.current.scrollTop = threads.top; }, [item, first]);
  // Coming back, the focus is on the thread that was opened.
  useEffect(() => {
    const { activeElement, body } = globalThis.document;
    if (activeElement && activeElement !== body) return;
    [...box.current.querySelectorAll('.chat-thread-row')].find((row) => row.dataset.thread === threads.last)?.focus({ preventScroll: true });
  }, []);
  const open = (what) => { threads.last = what.thread; onOpen(what); };
  const show = (change) => onShow(threadsItem({ ...shown, ...change }));
  const refresh = async () => {
    await threads.refresh();
    if (!box.current) return;
    box.current.scrollTop = 0;
    box.current.querySelector('.chat-thread-row')?.focus({ preventScroll: true });
  };
  return html`<section class="chat-pane chat-channel-pane chat-search chat-threads" aria-label="Threads" tabindex="-1">
    <div class="chat-head">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      <h2 class="chat-title">Threads</h2>
      <span class="chat-facts">${shown.done ? 'done, the last one first' : shown.confirm ? 'somebody thinks they are done' : 'open, the newest answer first'}</span>
    </div>
    <div class="chat-search-form chat-threads-form">
      <${Seg} aria-label="Which threads">${[['Open', {}], ['To confirm', { confirm: true }], ['Done', { done: true }]].map(([text, { done = false, confirm = false }]) => html`<${Button} key=${text} size="sm" aria-pressed=${shown.done === done && shown.confirm === confirm} onClick=${() => show({ done, confirm })}>${text}<//>`)}<//>
      <div class="chat-search-filters"><label>In <${PlaceSelect} name="chat-threads-in" value=${shown.in} channels=${places} onChange=${(channel) => show({ in: channel })} /></label>
        ${toggle('later', muted?.until, 'Muted until later')}${toggle('noGood', muted?.for_good, 'Hide muted for good')}</div>
    </div>
    <div class="chat-search-found" ref=${box} onScroll=${(event) => { threads.top = event.currentTarget.scrollTop; }}>
      <div class="chat-threads-news" role="status">${news && html`<${Button} size="sm" variant="primary" onClick=${refresh}>${shown.done ? 'More were marked done' : shown.confirm ? 'More to confirm' : 'New answers'}<//>`}</div>
      ${(phase === 'loading' || phase === 'error') && html`<${AsyncLoadState} label="Threads" retry=${threads.retry} request=${{ phase, hasLoaded: false, error: error?.message || null }} />`}
      ${phase === 'ready' && html`
        ${error && html`<p class="chat-stale" role="status">No news at the moment: ${error.message}. Trying again.</p>`}
        ${several.bar}
        ${rows.length > 0 && html`<ul>${rows.map((row) => html`<${ThreadRow} key=${row.thread} row=${row} mute=${mutes.find((one) => one.thread === row.thread)} done=${shown.done} confirm=${shown.confirm} several=${several} channels=${channels} onOpen=${open} />`)}</ul>`}
        ${!rows.length && !news && html`<p class="ui-empty chat-none">${shown.done ? 'No thread is marked done here.' : shown.confirm ? 'Nothing to confirm here.' : 'No open threads here.'}${!shown.done && !shown.later && muted?.until > 0 ? ' Those muted until later are not shown.' : ''}</p>`}
        ${more && html`<${Button} size="sm" busy=${loadingOlder} disabled=${loadingOlder} onClick=${threads.older}>${loadingOlder ? 'Loading…' : 'Older threads'}<//>`}`}
    </div>
  </section>`;
}

// ResultsButton leads back to the page that what is open came from: via is its name.
export const ResultsButton = ({ via, onResults }) => html`<${Button} size="sm" class="chat-results" onClick=${onResults} title=${via === CHAT_THREADS ? 'Back to the threads' : 'Back to what was found'}>${via === CHAT_THREADS ? '‹ Threads' : '‹ Search'}<//>`;

// ThreadsButton leads from a channel to its threads.
export const ThreadsButton = ({ channel, onThreads }) => html`<${Button} size="sm" class="chat-threads-button" aria-label="Threads" title=${isDirect(channel) ? 'Threads in this direct message' : 'Threads in this channel'} onClick=${() => onThreads(threadsItem({ in: channel.id }))}>☰<span> Threads</span><//>`;
