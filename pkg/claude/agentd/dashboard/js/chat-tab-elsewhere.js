// chat-tab-elsewhere.js -- a thread on a linked machine: read there each time, and answered
// in words. Nothing of it is kept here.
//
//   createElsewhere   what is read, and how often
//   ElsewherePane     the thread, on the desktop and on the phone

import { h } from 'preact';
import { useEffect, useMemo, useRef } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { createFeed } from './chat-tab-feed.js';
import { Composer } from './chat-tab-composer.js';
import { canWrite, clockTime, threadStatus } from './chat-tab-model.js';
import { NamesContext, NO_NAMES } from './chat-tab-names.js';
import { PostList, PostRow, ThreadStatus } from './chat-tab-posts.js';
import { RefsContext } from './chat-tab-refs.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

// How long until the thread is read again: a machine lets all of this one read 120 times a
// minute, its agents too. One that doesn't answer is asked less and less often.
export const READ_MS = 10_000;
const SILENT_MS = [20_000, 40_000, 60_000];

// machineOf is the machine in an address, "po_…@laptop".
export const machineOf = (address) => address.slice(address.indexOf('@') + 1);

// The answers after which nobody knows whether a post is there.
const UNSURE = ['peer_unreachable', 'peer_invalid_response', 'peer_failed'];
const SILENT = [...UNSURE, 'peer_busy'];

// whyNot is what a refused reading says here: the daemon's words are for a terminal.
export function whyNot(error, machine) {
  if (error.code === 'not_found') return `This thread is not open to you. It may be gone, or the link to ${machine} doesn’t open its channel any more.`;
  if (!error.status) return 'No connection to tclaude.';
  return SILENT.includes(error.code) ? `${machine} doesn’t answer.` : `${error.message}.`;
}

// plainPost is a post without what leads nowhere from here: tasks, and channels in its text.
// Who picked is told by an id: people are the names in the thread, kept from reading to reading,
// as a later one brings only what changed.
const plainPost = (people) => (post) => ({
  ...post, channels: undefined,
  ...(post.state ? { state: { ...post.state, tasks: undefined } } : {}),
  ...(post.choices?.picked_by ? { choices: { ...post.choices, picked_by: people.get(post.choices.picked_by) || post.choices.picked_by } } : {}),
});
export function plainThread(answer, people = new Map()) {
  const all = [answer.first, ...answer.posts].filter(Boolean);
  for (const post of all) {
    people.set(post.author, post.author_name);
    for (const { id, name } of [post.state?.waits_for, ...(post.mentions || [])].filter(Boolean)) people.set(id, name);
  }
  return { ...answer, first: answer.first && plainPost(people)(answer.first), posts: answer.posts.map(plainPost(people)) };
}

// createElsewhere keeps the thread that is open, by its address. tick is for as long as
// somebody sees it, and reads when it is time.
export function createElsewhere({ api, now = Date.now }) {
  const item = signal('');
  const feed = signal(null);
  const readAt = signal(0); // when the machine answered last
  const busy = signal(false);
  let due = 0;
  let silent = 0;
  let running = null; // the feed that is being read
  let more = false; // and it was asked for again since
  const check = async () => {
    const mine = feed.peek();
    if (!mine) return;
    if (running === mine) { more = true; return; }
    running = mine;
    due = Infinity;
    busy.value = true;
    do {
      more = false;
      await mine.reread();
      if (mine !== feed.peek()) return;
    } while (more);
    running = null;
    busy.value = false;
    silent = mine.view.peek().error ? silent + 1 : 0;
    if (!silent) readAt.value = now();
    due = now() + (silent ? SILENT_MS[Math.min(silent, SILENT_MS.length) - 1] : READ_MS);
  };
  const stop = () => { feed.peek()?.close(); feed.value = null; };
  return {
    item, feed, readAt, busy, check, stop,
    tick() { if (now() >= due) void check(); },
    open(address) {
      if (feed.peek() && address === item.peek()) return;
      stop();
      item.value = address;
      silent = 0;
      due = 0; // with the next tick
      readAt.value = 0;
      if (!address) return;
      const people = new Map();
      feed.value = createFeed(async (part) => plainThread(await api.thread(address, part), people));
    },
    async send(post) {
      try {
        return await api.post(post);
      } catch (error) {
        const unsure = !error.status || error.status >= 500 || UNSURE.includes(error.code);
        throw Object.assign(error, { unsure, ...(unsure && error.status ? { said: `${machineOf(post.thread)} didn’t answer, so your post may have arrived or not.` } : {}) });
      } finally { void check(); }
    },
  };
}

export const elsewherePlace = (channel) => (channel ? `# ${channel.name}${channel.group ? ` in ${channel.group}` : ''}` : '');

const NOBODY = [];

export function ElsewherePane({ elsewhere, writing, onBack, here }) {
  const address = elsewhere.item.value;
  const machine = machineOf(address);
  const { phase, error, first, posts, channel } = elsewhere.feed.value.view.value;
  const busy = elsewhere.busy.value;
  const end = useRef(null);
  const pane = useRef(null);
  const ready = phase === 'ready';
  const count = first?.state?.replies ?? posts.length;
  const actions = useMemo(() => ({ ...writing.actions, takesFiles: false, send: elsewhere.send }), [elsewhere]);
  useEffect(() => { pane.current?.focus({ preventScroll: true }); }, [address]);
  useEffect(() => {
    const { activeElement, body } = globalThis.document;
    if (!ready || writing.phone || (activeElement && activeElement !== body && activeElement !== pane.current)) return;
    pane.current?.querySelector('.chat-composer :is(textarea, .cm-content)')?.focus({ preventScroll: true });
  }, [ready, address]);
  // On the phone the head of the pane is the top bar, which has no room for it.
  const status = first?.state && threadStatus(first.state).kind !== 'open' && html`<${ThreadStatus} thread=${first.state} />`;
  const again = html`<${Button} size="sm" disabled=${busy} busy=${busy} onClick=${elsewhere.check}>${busy ? 'Trying…' : 'Try again'}<//>`;
  return html`<${NamesContext.Provider} value=${NO_NAMES}><${RefsContext.Provider} value=${null}><section class="chat-pane chat-channel-pane chat-elsewhere" aria-label=${`Thread on ${machine}`} tabindex="-1" ref=${pane}>
    <div class="chat-head">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      <h2 class="chat-title">Thread</h2>
      <span class="chat-facts">${elsewherePlace(channel)}</span>
      ${status}
    </div>
    <p class="chat-outside"><span aria-hidden="true">⇄</span> <span><strong>On ${machine}, another machine.</strong> From outside: names and texts are as ${machine} sends them.${writing.phone && status && html`<span class="chat-outside-status">${status}</span>`}</span></p>
    ${!ready && (error ? html`<div class="chat-silent" role="alert"><p>${whyNot(error, machine)}</p>${again}</div>` : html`<div class="empty" role="status">Asking ${machine}…</div>`)}
    ${ready && error && html`<div class="chat-silent" role="status"><p>${whyNot(error, machine)} This is from ${clockTime(new Date(elsewhere.readAt.value).toISOString())}.</p>${again}</div>`}
    ${ready && html`<${PostList} key=${address} feed=${elsewhere.feed.value} here=${here} label="Replies" since=${first?.created_at} endRef=${end} anchor=${first}
      before=${first && html`<div class="chat-first"><${PostRow} post=${first} />
        <div class="chat-day" role="separator"><span>${count ? `${count} ${count === 1 ? 'reply' : 'replies'}` : 'No replies yet'}</span></div></div>`} />
      ${canWrite(channel) ? html`<${Composer} key=${address} plain at=${address} thread=${address} placeholder=${`Reply on ${machine}`} people=${NOBODY} members=${NOBODY} actions=${actions} drafts=${writing.drafts} phone=${!!writing.phone} onSend=${() => end.current?.()} />`
        : html`<div class="chat-read-only">This channel is archived. It can be read, not written in.</div>`}`}
  </section><//><//>`;
}
