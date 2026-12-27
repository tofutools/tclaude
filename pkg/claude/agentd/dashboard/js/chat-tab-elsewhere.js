// chat-tab-elsewhere.js -- a channel or a thread on a linked machine: read there each time, and
// posted in with words. Nothing of it is kept here but which post was seen last
// (chat-tab-machines.js).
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
import { OPERATOR, canWrite, clockTime, latelyIn, threadStatus, toConfirm } from './chat-tab-model.js';
import { unreached } from './chat-tab-actions.js';
import { ProposeLine, canPropose, proposing } from './chat-tab-propose.js';
import { NamesContext, NO_NAMES } from './chat-tab-names.js';
import { PostList, PostRow, ThreadStatus } from './chat-tab-posts.js';
import { RefsContext } from './chat-tab-refs.js';
import { MuteButton } from './chat-tab-mute.js';
import { Button } from './ui-components.js';
import { randomUUID as uuid } from './insecure-origin.js';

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
  ...ownReactions(post), channels: undefined, ours: OURS.test(post.author),
  ...(post.state ? { state: { ...post.state, tasks: undefined, ...(OURS.test(post.state.proposed?.to?.id) ? { proposed: { ...post.state.proposed, to: { ...post.state.proposed.to, id: OPERATOR } } } : {}) } } : {}),
  ...(post.choices?.picked_by ? { choices: { ...post.choices, picked_by: people.get(post.choices.picked_by) || post.choices.picked_by } } : {}),
});
// The other machine calls this one's operator by the machine alone.
const OURS = /^peer:[^/]+$/;
// ownReactions marks those of the operator's as theirs, which a click takes back.
const ownReactions = (post) => (post.reactions ? { ...post, reactions: post.reactions.map((one) => ({ ...one, who: one.who.map((who) => (OURS.test(who.id) ? { ...who, id: OPERATOR } : who)) })) } : post);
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
// onSent hears of each post that was sent, with the answer to it.
export function createElsewhere({ api, now = Date.now, covered = () => false, onSent = () => {} }) {
  const item = signal('');
  const channel = createReading({ read: (address, part) => api.history(address, part), now });
  const thread = createReading({ read: (address, part) => api.thread(address, part), now });
  // members are those whom a post in a channel can name. This machine knows them itself.
  const members = signal({ of: '', rows: [] });
  let tried = {};
  const channelOf = () => thread.feed.peek()?.view.peek().channel?.id || '';
  return {
    item, channel, thread, members,
    async meet(of) {
      if (members.peek().of === of) return;
      members.value = { of, rows: [] };
      const rows = await api.membersThere?.(of).catch(() => null);
      if (members.peek().of === of) members.value = { of: rows ? of : '', rows: rows || [] };
    },
    stop() { channel.stop(); thread.stop(); },
    tick() {
      if (!thread.feed.peek() || !covered()) channel.tick();
      thread.tick();
    },
    open(next) {
      const place = placeThere(next);
      batch(() => { item.value = next; channel.open(place.channel); thread.open(place.thread); });
    },
    // react puts the operator's reaction on a post there, or takes it back.
    async react(id, emoji, on) {
      try {
        const post = plainThread({ posts: [await api.react(id, emoji, on)] }).posts[0];
        for (const { feed } of [channel, thread]) feed.peek()?.take(post);
      } finally { void thread.check(); void channel.check(); }
    },
    // becomes says what becomes of a thread there. Sent again after a failure, its words have the
    // same key, so that they are posted once.
    async becomes(id, change) {
      const what = JSON.stringify([id, change]);
      if (tried.what !== what) tried = { what, key: uuid() };
      try {
        const answer = await api.becomes(id, { ...change, ...(change.body || change.propose ? { key: tried.key } : {}) });
        tried = {};
        if (answer?.posted) onSent({ channel_id: channelOf(), seq: answer.posted.seq });
      } finally { void thread.check(); void channel.check(); }
    },
    async send(post) {
      try {
        const answer = await api.post(post);
        onSent(answer);
        return answer;
      } catch (error) {
        const unsure = !error.status || error.status >= 500 || UNSURE.includes(error.code);
        throw Object.assign(error, { unsure, ...(unsure && error.status ? { said: `${machineOf(post.thread || post.channel)} didn’t answer, so your post may have arrived or not.` } : {}) });
      } finally { void thread.check(); void channel.check(); }
    },
  };
}

// mayReact: an older tclaude there doesn't say that it takes reactions.
export const mayReact = (can, channel) => !!can?.includes('react') && canWrite(channel);

// doneThere is what the operator can do about whether a thread there is done, null for nothing. By a
// link one settles what one began or is asked in, and proposes the rest.
export function doneThere(can, channel, first) {
  if (!can?.includes('done') || !canWrite(channel) || !first || first.deleted_at || toConfirm(first.state)) return null;
  const mark = first.ours || OURS.test(first.state?.waits_for?.id);
  const propose = canPropose(first);
  return mark || propose ? { mark, propose, done: !!first.state?.done } : null;
}

// settleThere is what does it. Each answers whether it worked, and says why not.
export function settleThere(elsewhere, notify) {
  const tell = async (id, change) => {
    try { await elsewhere.becomes(id, change); return true; } catch (error) { notify(error.message, true); return false; }
  };
  return {
    setDone: (id, done, body = '') => tell(id, { done, ...(body ? { body } : {}) }),
    propose: (id, body = '') => tell(id, { propose: true, ...(body ? { body } : {}) }),
    // seen: what came since, they have not read.
    confirm: (id) => {
      const { first, posts } = elsewhere.thread.feed.peek().view.peek();
      return tell(id, { done: true, confirm: true, seen: Math.max(first.state.version || 0, first.version || 0, ...posts.map((post) => post.version || 0)) });
    },
  };
}

// Settle has the buttons for it. On the phone they are in the top bar.
function Settle({ may, first, actions }) {
  return html`${may.propose && html`<${Button} size="sm" variant="success" class="chat-think-done" title="Whoever began it confirms, or says what is missing" onClick=${() => { proposing.value = first.id; }}>I think it’s done<//>`}
    ${may.mark && html`<${Button} size="sm" class="chat-done" onClick=${() => actions.setDone(first.id, !may.done)}>${may.done ? 'Reopen' : 'Mark done'}<//>`}`;
}

export const elsewherePlace = (channel) => (channel ? `# ${channel.name}${channel.group && channel.kind !== 'main' ? ` in ${channel.group}` : ''}` : '');

// useWriting is what a field there needs: whom it can name and ask, and the names around it. They
// are who is in the channel's group, and who wrote or was named in what is shown.
function useWriting({ elsewhere, writing, machine, channel, can, posts }) {
  const address = channel?.address;
  // One that failed is tried again as the channel is read.
  useEffect(() => { if (address) void elsewhere.meet(address); }, [address, posts]);
  const { of, rows } = elsewhere.members.value;
  const people = useMemo(() => {
    const all = new Map(of === address ? rows.map((one) => [one.id, one.name]) : []);
    for (const post of posts) {
      for (const [id, name] of [[post.author, post.author_name], ...(post.mentions || []).map((one) => [one.id, one.name])]) {
        if (/^(agt_|operator@)/.test(id) && machineOf(id) === machine && !all.has(id)) all.set(id, name);
      }
    }
    return [...all].map(([id, name]) => ({ id, name }));
  }, [of, rows, address, machine, posts]);
  const names = useMemo(() => ({ ...NO_NAMES, outside: true, lately: () => latelyIn(posts) }), [posts]);
  const actions = useMemo(() => ({ ...writing.actions, takesFiles: false, async send(post) {
    const answer = await elsewhere.send(post);
    const text = unreached(answer, `on ${machine}`);
    if (text) writing.actions.notify(text, true);
    return answer;
  } }), [elsewhere, machine]);
  const settle = useMemo(() => settleThere(elsewhere, writing.actions.notify), [elsewhere]);
  const reactions = mayReact(can, channel) ? writing.reactions : null;
  return { names, reactions, settle, field: { people, members: people.map(({ id, name }) => ({ agent_id: id, title: name })), actions, drafts: writing.drafts, phone: !!writing.phone } };
}

// There holds a pane of what is there: no name in it and no id is one of here.
const There = ({ names = NO_NAMES, children }) => html`<${NamesContext.Provider} value=${names}><${RefsContext.Provider} value=${null}>${children}<//><//>`;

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
export function ElsewherePane({ elsewhere, writing, mute = null, onMute = null, onBack, onClose = null, outside = true, here }) {
  const address = elsewhere.thread.address.value;
  const machine = machineOf(address);
  const { phase, first, posts, channel, can } = elsewhere.thread.feed.value.view.value;
  const end = useRef(null);
  const pane = useRef(null);
  const ready = phase === 'ready';
  const count = first?.state?.replies ?? posts.length;
  const shown = useMemo(() => [first, ...posts].filter(Boolean), [first, posts]);
  const { names, field, reactions, settle } = useWriting({ elsewhere, writing, machine, channel, can, posts: shown });
  const may = ready && doneThere(can, channel, first);
  const buttons = !writing.phone && may && html`<${Settle} may=${may} first=${first} actions=${settle} />`;
  useEffect(() => { pane.current?.focus({ preventScroll: true }); }, [address]);
  useEffect(() => {
    const { activeElement, body } = globalThis.document;
    if (!ready || writing.phone || (activeElement && activeElement !== body && activeElement !== pane.current)) return;
    pane.current?.querySelector('.chat-composer :is(textarea, .cm-content)')?.focus({ preventScroll: true });
  }, [ready, address]);
  // On the phone the head of the pane is the top bar, which has no room for it.
  const status = first?.state && threadStatus(first.state).kind !== 'open' && html`<${ThreadStatus} thread=${first.state} />`;
  return html`<${There} names=${names}><section class=${`chat-pane ${onClose ? 'chat-thread-pane' : 'chat-channel-pane'} chat-elsewhere`} aria-label=${`Thread on ${machine}`} tabindex="-1" ref=${pane}>
    <div class="chat-head">
      ${!onClose && html`<${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>`}
      <h2 class="chat-title">Thread</h2>
      ${!onClose && html`<span class="chat-facts">${elsewherePlace(channel)}</span>`}
      ${status}
      ${buttons}
      ${onMute && first && html`<${MuteButton} mute=${mute} what="thread" onMute=${() => onMute(first.id)} />`}
      ${onClose && html`<${Button} size="sm" class="chat-close" onClick=${onClose} aria-label="Close this pane" title="Close this pane (Esc)">✕<//>`}
    </div>
    ${outside && html`<${Outside} machine=${machine}>${writing.phone && status && html`<span class="chat-outside-status">${status}</span>`}<//>`}
    ${may && html`<${ProposeLine} first=${first} actions=${settle} phone=${!!writing.phone} mark=${!!writing.phone && may.mark} />`}
    <${Reading} reading=${elsewhere.thread} machine=${machine} />
    ${ready && html`<${PostList} key=${address} feed=${elsewhere.thread.feed.value} here=${here} reactions=${reactions} label="Replies" since=${first?.created_at} endRef=${end} anchor=${first}
      before=${first && html`<div class="chat-first"><${PostRow} post=${first} reactions=${reactions} answers=${can?.includes('done') && canWrite(channel) ? settle : null} />
        <div class="chat-day" role="separator"><span>${count ? `${count} ${count === 1 ? 'reply' : 'replies'}` : 'No replies yet'}</span></div></div>`} />
      ${canWrite(channel) ? html`<${Composer} key=${address} ...${field} at=${address} thread=${address} placeholder=${`Reply on ${machine}`} onSend=${() => end.current?.()} />`
        : html`<div class="chat-read-only">This channel is archived. It can be read, not written in.</div>`}`}
  </section><//>`;
}

// ElsewhereChannel is a channel there. known is what the list has of it, until it is read.
export function ElsewhereChannel({ elsewhere, writing, known, onMute = null, onThread, onBack, here }) {
  const address = elsewhere.channel.address.value;
  const machine = machineOf(address);
  const { phase, channel: read, posts, can } = elsewhere.channel.feed.value.view.value;
  const channel = read || known;
  const open = placeThere(elsewhere.item.value).thread;
  const pane = useRef(null);
  const end = useRef(null);
  const { names, field, reactions } = useWriting({ elsewhere, writing, machine, channel, can, posts });
  // With a thread beside it, that has the focus.
  useEffect(() => { if (!open) pane.current?.focus({ preventScroll: true }); }, [address]);
  return html`<${There} names=${names}><section class="chat-pane chat-channel-pane chat-elsewhere" aria-label=${`Channel ${channel?.name || ''} on ${machine}`} tabindex="-1" ref=${pane}>
    <div class="chat-head">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      <h2 class="chat-title"><span class="chat-channel-mark" aria-hidden="true">#</span> ${channel?.name || 'Channel'}</h2>
      ${channel?.group && channel.kind !== 'main' && html`<span class="chat-facts">in ${channel.group}</span>`}
      ${onMute && channel && html`<${MuteButton} mute=${known?.mute} what="channel" onMute=${() => onMute({ ...channel, mute: known?.mute })} />`}
    </div>
    <${Outside} machine=${machine} />
    ${channel?.description && html`<p class="chat-description">${channel.description}</p>`}
    <${Reading} reading=${elsewhere.channel} machine=${machine} what="channel" />
    ${phase === 'ready' && html`<${PostList} key=${address} feed=${elsewhere.channel.feed.value} here=${here} endRef=${end} label=${`Posts in ${channel.name}`} openThread=${open} openPost=${elsewhere.thread.feed.value?.view.value.first} onThread=${onThread} reactions=${reactions}
        empty=${html`<p class="ui-empty chat-none">Nothing has been posted here yet.</p>`} />
      ${canWrite(channel) ? html`<${Composer} key=${address} ...${field} at=${address} channel=${address} placeholder=${`Post in # ${channel.name} on ${machine}`} onSend=${() => end.current?.()} />`
        : html`<div class="chat-read-only">This channel is archived. It can be read, not written in.</div>`}`}
  </section><//>`;
}
