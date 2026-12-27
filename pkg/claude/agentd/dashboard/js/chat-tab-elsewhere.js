// chat-tab-elsewhere.js -- a channel or a thread on a linked machine: read there each time, and
// a thread answered in words. Nothing of it is kept here.
//
//   createElsewhere    what is read, and how often
//   ElsewhereChannel   the channel, on the desktop and on the phone
//   ElsewherePane      the thread

import { h } from 'preact';
import { useEffect, useMemo, useRef } from 'preact/hooks';
import htm from 'htm';
import { batch, signal } from '@preact/signals';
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
export function whyNot(error, machine, what = 'thread') {
  if (error.code === 'not_found') return `This ${what} is not open to you. It may be gone, or the link to ${machine} doesn’t open ${what === 'thread' ? 'its channel' : 'it'} any more.`;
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

// placeThere takes the page's item apart: a thread, a channel, or a thread beside its channel,
// "po_…~ch_…@machine". itemThere puts it together.
export function placeThere(item = '') {
  const [, thread, channel] = /^(po_[^~@]*)~(ch_.*)$/.exec(item) || [];
  if (channel) return { channel, thread: `${thread}@${machineOf(channel)}` };
  return item.startsWith('ch_') ? { channel: item, thread: '' } : { channel: '', thread: item };
}
export const itemThere = ({ channel = '', thread = '' }) => (channel && thread ? `${thread.slice(0, thread.indexOf('@'))}~${channel}` : channel || thread);

// createReading keeps one thing that is open, by its address. tick is for as long as
// somebody sees it, and reads when it is time.
function createReading({ read, now }) {
  const address = signal('');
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
    address, feed, readAt, busy, check, stop,
    tick() { if (now() >= due) void check(); },
    open(next) {
      if (feed.peek() && next === address.peek()) return;
      stop();
      address.value = next;
      silent = 0;
      due = 0; // with the next tick
      readAt.value = 0;
      busy.value = false;
      if (!next) return;
      const people = new Map();
      feed.value = createFeed(async (part) => plainThread(await read(next, part), people));
    },
  };
}

// createElsewhere keeps what is open there: a channel, a thread, or both. covered says
// that a thread lies over its channel, which is not read then.
export function createElsewhere({ api, now = Date.now, covered = () => false }) {
  const item = signal('');
  const channel = createReading({ read: (address, part) => api.history(address, part), now });
  const thread = createReading({ read: (address, part) => api.thread(address, part), now });
  return {
    item, channel, thread,
    stop() { channel.stop(); thread.stop(); },
    tick() {
      if (!thread.feed.peek() || !covered()) channel.tick();
      thread.tick();
    },
    open(next) {
      const place = placeThere(next);
      batch(() => { item.value = next; channel.open(place.channel); thread.open(place.thread); });
    },
    async send(post) {
      try {
        return await api.post(post);
      } catch (error) {
        const unsure = !error.status || error.status >= 500 || UNSURE.includes(error.code);
        throw Object.assign(error, { unsure, ...(unsure && error.status ? { said: `${machineOf(post.thread)} didn’t answer, so your post may have arrived or not.` } : {}) });
      } finally { void thread.check(); void channel.check(); }
    },
  };
}

export const elsewherePlace = (channel) => (channel ? `# ${channel.name}${channel.group && channel.kind !== 'main' ? ` in ${channel.group}` : ''}` : '');

const NOBODY = [];

// There holds a pane of what is there: no name in it and no id is one of here.
const There = ({ children }) => html`<${NamesContext.Provider} value=${NO_NAMES}><${RefsContext.Provider} value=${null}>${children}<//><//>`;

const Outside = ({ machine, children }) => html`<p class="chat-outside"><span aria-hidden="true">⇄</span> <span><strong>On ${machine}, another machine.</strong> From outside: names and texts are as ${machine} sends them.${children}</span></p>`;

// Reading says how it stands with the machine while there is nothing to show, or something old.
function Reading({ reading, machine, what }) {
  const { phase, error } = reading.feed.value.view.value;
  const busy = reading.busy.value;
  const again = html`<${Button} size="sm" disabled=${busy} busy=${busy} onClick=${reading.check}>${busy ? 'Trying…' : 'Try again'}<//>`;
  if (phase !== 'ready') return error ? html`<div class="chat-silent" role="alert"><p>${whyNot(error, machine, what)}</p>${again}</div>` : html`<div class="empty" role="status">Asking ${machine}…</div>`;
  return error && html`<div class="chat-silent" role="status"><p>${whyNot(error, machine, what)} This is from ${clockTime(new Date(reading.readAt.value).toISOString())}.</p>${again}</div>`;
}

// ElsewherePane is a thread there: a page of its own, or with onClose beside its channel, which
// says then where all this is.
export function ElsewherePane({ elsewhere, writing, onBack, onClose = null, outside = true, here }) {
  const address = elsewhere.thread.address.value;
  const machine = machineOf(address);
  const { phase, first, posts, channel } = elsewhere.thread.feed.value.view.value;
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
  return html`<${There}><section class=${`chat-pane ${onClose ? 'chat-thread-pane' : 'chat-channel-pane'} chat-elsewhere`} aria-label=${`Thread on ${machine}`} tabindex="-1" ref=${pane}>
    <div class="chat-head">
      ${!onClose && html`<${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>`}
      <h2 class="chat-title">Thread</h2>
      ${!onClose && html`<span class="chat-facts">${elsewherePlace(channel)}</span>`}
      ${status}
      ${onClose && html`<${Button} size="sm" class="chat-close" onClick=${onClose} aria-label="Close this pane" title="Close this pane (Esc)">✕<//>`}
    </div>
    ${outside && html`<${Outside} machine=${machine}>${writing.phone && status && html`<span class="chat-outside-status">${status}</span>`}<//>`}
    <${Reading} reading=${elsewhere.thread} machine=${machine} />
    ${ready && html`<${PostList} key=${address} feed=${elsewhere.thread.feed.value} here=${here} label="Replies" since=${first?.created_at} endRef=${end} anchor=${first}
      before=${first && html`<div class="chat-first"><${PostRow} post=${first} />
        <div class="chat-day" role="separator"><span>${count ? `${count} ${count === 1 ? 'reply' : 'replies'}` : 'No replies yet'}</span></div></div>`} />
      ${canWrite(channel) ? html`<${Composer} key=${address} plain at=${address} thread=${address} placeholder=${`Reply on ${machine}`} people=${NOBODY} members=${NOBODY} actions=${actions} drafts=${writing.drafts} phone=${!!writing.phone} onSend=${() => end.current?.()} />`
        : html`<div class="chat-read-only">This channel is archived. It can be read, not written in.</div>`}`}
  </section><//>`;
}

// ElsewhereChannel is a channel there. known is what the list has of it, until it is read.
export function ElsewhereChannel({ elsewhere, known, onThread, onBack, here }) {
  const address = elsewhere.channel.address.value;
  const machine = machineOf(address);
  const { phase, channel: read } = elsewhere.channel.feed.value.view.value;
  const channel = read || known;
  const open = placeThere(elsewhere.item.value).thread;
  const pane = useRef(null);
  // With a thread beside it, that has the focus.
  useEffect(() => { if (!open) pane.current?.focus({ preventScroll: true }); }, [address]);
  return html`<${There}><section class="chat-pane chat-channel-pane chat-elsewhere" aria-label=${`Channel ${channel?.name || ''} on ${machine}`} tabindex="-1" ref=${pane}>
    <div class="chat-head">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      <h2 class="chat-title"><span class="chat-channel-mark" aria-hidden="true">#</span> ${channel?.name || 'Channel'}</h2>
      ${channel?.group && channel.kind !== 'main' && html`<span class="chat-facts">in ${channel.group}</span>`}
    </div>
    <${Outside} machine=${machine} />
    ${channel?.description && html`<p class="chat-description">${channel.description}</p>`}
    <${Reading} reading=${elsewhere.channel} machine=${machine} what="channel" />
    ${phase === 'ready' && html`<${PostList} key=${address} feed=${elsewhere.channel.feed.value} here=${here} label=${`Posts in ${channel.name}`} openThread=${open} openPost=${elsewhere.thread.feed.value?.view.value.first} onThread=${onThread}
        empty=${html`<p class="ui-empty chat-none">Nothing has been posted here yet.</p>`} />
      <div class="chat-read-only">${canWrite(channel) ? 'To write here, answer in a thread.' : 'This channel is archived. It can be read, not written in.'}</div>`}
  </section><//>`;
}
