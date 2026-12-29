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
import { FilterButton, FilterContext, filterItem, filterParams, readFilter, rememberedOf, rowStays, withoutWords } from './chat-tab-filter.js';
import { ChannelSearch, SearchButton } from './chat-tab-search-row.js';
import { Composer } from './chat-tab-composer.js';
import { FILE_LIMITS } from './chat-tab-drafts.js';
import { OPERATOR, canWrite, clockTime, latelyIn, threadStatus, toConfirm } from './chat-tab-model.js';
import { unreached } from './chat-tab-actions.js';
import { ProposeLine, ToConfirm, canPropose, doneItems, proposing } from './chat-tab-propose.js';
import { NamesContext, NO_NAMES } from './chat-tab-names.js';
import { PostList, PostRow, ThreadStatus } from './chat-tab-posts.js';
import { PlaceMenu } from './chat-tab-short.js';
import { RefsContext } from './chat-tab-refs.js';
import { MuteButton } from './chat-tab-mute.js';
import { ReplyContext, startReply } from './chat-tab-reply.js';
import { Button } from './ui-components.js';
import { randomUUID as uuid } from './insecure-origin.js';

const html = htm.bind(h);

// How long until the thread is read again: a machine lets all of this one read 120 times a
// minute, its agents too. One that doesn't answer is asked less and less often.
export const READ_MS = 10_000;
const SILENT_MS = [20_000, 40_000, 60_000];
// It lets this machine search only so often at once, which is soon over.
const LIMITED_MS = 2_000;

// How often a post with files is asked how far it is, and how often that may fail.
const SENDING_MS = 1_000;
const LOST_MOST = 20;

// machineOf is the machine in an address, "po_…@laptop".
export const machineOf = (address) => address.slice(address.indexOf('@') + 1);

// The answers after which nobody knows whether a post is there.
export const UNSURE = ['peer_unreachable', 'peer_invalid_response', 'peer_failed'];
const SILENT = [...UNSURE, 'peer_busy'];

// whyNot is what a refused reading says here: the daemon's words are for a terminal.
export function whyNot(error, machine, what = 'thread') {
  if (error.code === 'not_found') return `This ${what} is not open to you. It may be gone, or the link to ${machine} doesn’t open ${what === 'thread' ? 'its channel' : 'it'} any more.`;
  if (!error.status) return 'No connection to tclaude.';
  return SILENT.includes(error.code) ? `${machine} doesn’t answer.` : `${error.message}.`;
}

// takesOf is what a post there may have of files, null when that machine takes none. They go
// through this one, so its limits hold as well.
function takesOf({ max_files: files = 0, max_bytes: bytes = 0, max_all_bytes: all = 0 } = {}) {
  const { maxFiles, maxBytes, maxAllBytes } = FILE_LIMITS;
  return files > 0 ? { maxFiles: Math.min(maxFiles, files), maxBytes: Math.min(maxBytes, bytes), maxAllBytes: Math.min(maxAllBytes, all) } : null;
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
  return { ...answer, channel: { ...answer.channel, takes: takesOf(answer.files || {}) }, first: answer.first && plainPost(people)(answer.first), posts: answer.posts.map(plainPost(people)) };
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
// plain makes a page of its answer.
export function createReading({ read, now, plain = plainThread }) {
  const address = signal('');
  const feed = signal(null);
  const readAt = signal(0); // when the machine answered last
  const busy = signal(false);
  let due = 0;
  let silent = 0;
  let running = null; // the feed that is being read
  let more = false; // and it was asked for again since
  let ending = null; // ends what is on its way for the feed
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
    const { error } = mine.view.peek();
    silent = error ? silent + 1 : 0;
    if (!silent) readAt.value = now();
    due = now() + (silent === 1 && error.code === 'machine_limited' ? LIMITED_MS : silent ? SILENT_MS[Math.min(silent, SILENT_MS.length) - 1] : READ_MS);
  };
  const stop = () => { feed.peek()?.close(); ending?.abort(); feed.value = null; address.value = ''; };
  return {
    address, feed, readAt, busy, check, stop,
    tick() { if (now() >= due) void check(); },
    // again reads the same from the start: what it is read with has changed. at is the number of
    // the post to begin around, 0 for the newest.
    open(next, again = false, at = 0) {
      if (feed.peek() && next === address.peek() && !again) return;
      stop();
      address.value = next;
      silent = 0;
      due = 0; // with the next tick
      readAt.value = 0;
      busy.value = false;
      if (!next) return;
      const people = new Map();
      const { signal: ended } = ending = new AbortController();
      feed.value = createFeed(async (part) => plain(await read(next, part, ended), people), { at });
    },
  };
}

// createElsewhere keeps what is open there: a channel, a thread, or both. covered says
// that a thread lies over its channel, which is not read then.
// onSent hears of each post that was sent, with the answer to it.
export function createElsewhere({ api, now = Date.now, covered = () => false, onSent = () => {}, wait = (ms) => new Promise((done) => { setTimeout(done, ms); }), closedIn = { get: () => '', set: () => {} } }) {
  const item = signal('');
  // filter, filtering and searching are the open channel's, as in chat-tab-state.js. It is not in
  // the address of the page. searches is the channel once its machine says that it can, also while it
  // is read again.
  const filter = signal('');
  const filtering = signal(false);
  const searching = signal(false);
  const searches = signal(null);
  let since = 0; // days count from when the filter was set, so that all pages are of one
  const channel = createReading({ read: async (address, part, ended) => {
    const here = () => !ended.aborted;
    const answer = await api.history(address, part, filterParams(filter.peek(), null, since), ended).catch((error) => {
      // What is remembered must not keep the channel shut, when its machine is older or too slow for it.
      if (!here() || searches.peek() || !filter.peek() || !['invalid_arg', 'timeout'].includes(error.code)) throw error;
      filter.value = '';
      return api.history(address, part, {}, ended);
    });
    if (here()) searches.value = answer.can?.includes('search') ? { ...answer.channel, takes: takesOf(answer.files || {}) } : null;
    return answer;
  }, now });
  const setFilter = (next) => {
    const address = channel.address.peek();
    if (!address || next === filter.peek()) return;
    if (rememberedOf(next) !== rememberedOf(filter.peek())) closedIn.set(address, rememberedOf(next));
    since = now();
    batch(() => { filter.value = next; channel.open(address, true); });
    channel.tick();
  };
  const thread = createReading({ read: (address, part) => api.thread(address, part), now });
  // focus is the answer that the open thread was opened at, { post, seq }, and led the one that the
  // next opening is for (lead).
  const focus = signal(null);
  let led = null;
  // The upload of a post that is not in yet, by its key: sent again, only what is missing goes.
  const uploads = new Map();
  // postFiles sends a post with files. That goes on in the daemon, which is asked how far it is.
  const postFiles = async ({ files, went = () => {}, ...post }, upload) => {
    const { key } = post;
    const start = async () => {
      const known = uploads.get(key);
      // One that does not get as far as here has not been posted.
      if (!known) uploads.set(key, await upload(files).catch((error) => { throw Object.assign(error, { unsure: false }); }));
      return api.post({ ...post, token: uploads.get(key), later: true }).catch((error) => {
        if (error.code !== 'attachments') throw error;
        // It is kept for a day only.
        uploads.delete(key);
        if (known) return start();
        throw error;
      });
    };
    let answer = await start();
    for (let lost = 0; answer.sending;) {
      await wait(SENDING_MS);
      const is = await api.sending(key).catch((error) => {
        lost += 1;
        if (lost > LOST_MOST) throw Object.assign(error, { unsure: true });
        return { state: error.status === 404 ? 'forgotten' : '' };
      });
      if (is.state === 'sending') { lost = 0; went({ bytes: is.sent_bytes, of: is.size_bytes }); }
      // The daemon began anew, and knows nothing of it.
      if (is.state === 'forgotten') answer = await start();
      if (is.state === 'sent') answer = is.post;
      if (is.state === 'failed') throw Object.assign(new Error(is.error), { code: is.code, status: 409 });
    }
    uploads.delete(key);
    return answer;
  };
  // members are those whom a post in a channel can name. This machine knows them itself.
  const members = signal({ of: '', rows: [] });
  let tried = {};
  const channelOf = () => thread.feed.peek()?.view.peek().channel?.id || '';
  return {
    item, channel, thread, focus, members, filter, filtering, searching, searches, setFilter,
    async meet(of) {
      if (members.peek().of === of) return;
      members.value = { of, rows: [] };
      const rows = await api.membersThere?.(of).catch(() => null);
      if (members.peek().of === of) members.value = { of: rows ? of : '', rows: rows || [] };
    },
    stop() {
      led = null;
      batch(() => { channel.stop(); thread.stop(); focus.value = null; filter.value = ''; filtering.value = searching.value = false; searches.value = null; });
    },
    tick() {
      if (!thread.feed.peek() || !covered()) channel.tick();
      thread.tick();
    },
    // lead goes to an answer in a thread. It says whether the thread was open already: otherwise the
    // caller opens it.
    lead(to, at) {
      if (thread.address.peek() !== to) { led = { to, at }; return false; }
      batch(() => { focus.value = at; thread.open(to, true, at.seq); });
      thread.tick();
      return true;
    },
    open(next) {
      const place = placeThere(next);
      const at = led?.to === place.thread ? led.at : null;
      led = null;
      batch(() => {
        item.value = next;
        if (place.channel !== channel.address.peek()) {
          since = now();
          filter.value = place.channel ? closedIn.get(place.channel) : '';
          filtering.value = searching.value = false;
          searches.value = null;
        }
        channel.open(place.channel);
        if (place.thread !== thread.address.peek()) focus.value = at;
        thread.open(place.thread, false, at?.seq);
      });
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
    // upload answers a token for files.
    async send({ files = [], went, ...post }, upload = null) {
      try {
        const answer = await (files.length ? postFiles({ ...post, files, went }, upload) : api.post(post));
        onSent(answer);
        // A filter could hide what was just written.
        if (post.channel && post.channel === channel.address.peek()) setFilter(rememberedOf(filter.peek()));
        return answer;
      } catch (error) {
        const unsure = error.unsure ?? (!error.status || error.status >= 500 || UNSURE.includes(error.code));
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
  if (!can?.includes('done') || !canWrite(channel) || !first || (first.deleted_at && !first.state) || toConfirm(first.state)) return null;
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
function useWriting({ elsewhere, writing, machine, channel, takes = channel?.takes || null, can, posts, open = null }) {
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
  const actions = useMemo(() => ({ ...writing.actions, takesFiles: !!takes, async send(post) {
    const answer = await elsewhere.send(post, writing.actions.uploadFiles);
    const text = unreached(answer, `on ${machine}`);
    if (text) writing.actions.notify(text, true);
    return answer;
  } }), [elsewhere, machine, !!takes]);
  const settle = useMemo(() => settleThere(elsewhere, writing.actions.notify), [elsewhere]);
  const reactions = mayReact(can, channel) ? writing.reactions : null;
  const now = useRef(null);
  now.current = (post) => { open?.(post); startReply({ post, drafts: writing.drafts, people }); };
  const may = canWrite(channel) && !!can?.includes('reply');
  const reply = useMemo(() => (may ? (post) => now.current(post) : null), [may]);
  return { names, reactions, settle, reply, field: { ...(takes ? { limits: takes } : {}), people, members: people.map(({ id, name }) => ({ agent_id: id, title: name })), actions, drafts: writing.drafts, phone: !!writing.phone } };
}

// There holds a pane of what is there: no name in it and no id is one of here.
const There = ({ names = NO_NAMES, reply = null, children }) => html`<${NamesContext.Provider} value=${names}><${RefsContext.Provider} value=${null}><${ReplyContext.Provider} value=${reply}>${children}<//><//><//>`;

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
  const { names, field, reactions, reply, settle } = useWriting({ elsewhere, writing, machine, channel, can, posts: shown });
  const may = ready && doneThere(can, channel, first);
  const answers = can?.includes('done') && canWrite(channel) ? settle : null;
  const buttons = !writing.phone && may && html`<${Settle} may=${may} first=${first} actions=${settle} />`;
  useEffect(() => { pane.current?.focus({ preventScroll: true }); }, [address]);
  useEffect(() => {
    const { activeElement, body } = globalThis.document;
    if (!ready || writing.phone || (activeElement && activeElement !== body && activeElement !== pane.current)) return;
    pane.current?.querySelector('.chat-composer :is(textarea, .cm-content)')?.focus({ preventScroll: true });
  }, [ready, address]);
  // On the phone the head of the pane is the top bar, which has no room for it.
  const status = first?.state && threadStatus(first.state).kind !== 'open' && !toConfirm(first.state) && html`<${ThreadStatus} thread=${first.state} />`;
  return html`<${There} names=${names} reply=${reply}><section class=${`chat-pane ${onClose ? 'chat-thread-pane' : 'chat-channel-pane'} chat-elsewhere`} aria-label=${`Thread on ${machine}`} tabindex="-1" ref=${pane}>
    <div class="chat-head"><div class="chat-head-name">
      ${!onClose && html`<${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>`}
      <h2 class="chat-title">Thread</h2>
      ${!onClose && html`<div class="chat-head-about"><span class="chat-facts">${elsewherePlace(channel)}</span></div>`}
      ${status}
      </div><div class="chat-head-tools">
      ${buttons}
      ${onMute && first && html`<${MuteButton} mute=${mute} what="thread" onMute=${() => onMute(first.id)} />`}
      ${!writing.phone && ready && html`<${PlaceMenu} place=${address} feed=${elsewhere.thread.feed.value} what="thread" items=${ready ? doneItems(first, { confirm: answers && toConfirm(first?.state), propose: may?.propose, mark: may?.mark && (may.done ? 'reopen' : 'done') }, settle) : []} />`}
      ${onClose && html`<${Button} size="sm" class="chat-close" onClick=${onClose} aria-label="Close this pane" title="Close this pane (Esc)">✕<//>`}
    </div></div>
    ${outside && html`<${Outside} machine=${machine}>${writing.phone && status && html`<span class="chat-outside-status">${status}</span>`}<//>`}
    ${may && html`<${ProposeLine} first=${first} actions=${settle} phone=${!!writing.phone} mark=${!!writing.phone && may.mark} />`}
    <${ToConfirm} first=${first} actions=${answers} />
    <${Reading} reading=${elsewhere.thread} machine=${machine} />
    ${ready && html`<${PostList} key=${address} of=${address} feed=${elsewhere.thread.feed.value} focus=${elsewhere.focus.value} here=${here} reactions=${reactions} label="Replies" since=${first?.created_at} endRef=${end} anchor=${first}
      before=${first && html`<div class="chat-first"><${PostRow} root post=${first} reactions=${reactions} />
        <div class="chat-day" role="separator"><span>${count ? `${count} ${count === 1 ? 'reply' : 'replies'}` : 'No replies yet'}</span></div></div>`} />
      ${canWrite(channel) ? html`<${Composer} key=${address} ...${field} at=${address} thread=${address} placeholder=${`Reply on ${machine}`} onSend=${() => end.current?.()} />`
        : html`<div class="chat-read-only">This channel is archived. It can be read, not written in.</div>`}`}
  </section><//>`;
}

// ElsewhereChannel is a channel there. known is what the list has of it, until it is read.
// filter is useFilter's for elsewhere.
export function ElsewhereChannel({ elsewhere, writing, known, filter = null, onMute = null, onThread, onBack, here }) {
  const address = elsewhere.channel.address.value;
  const machine = machineOf(address);
  const { phase, channel: read, posts, can, filter: counts } = elsewhere.channel.feed.value.view.value;
  const channel = read || known || elsewhere.searches.value;
  const open = placeThere(elsewhere.item.value).thread;
  const pane = useRef(null);
  const end = useRef(null);
  const { names, field, reactions, reply } = useWriting({ elsewhere, writing, machine, channel, takes: (read || elsewhere.searches.value)?.takes, can, posts, open: (post) => { if (open !== post.id) onThread(post.id); } });
  const nameOf = (id) => field.people.find((one) => one.id === id)?.name || id;
  const search = filter && elsewhere.searches.value ? { ...filter, there: true, people: field.people, nameOf } : null;
  // With a thread beside it, that has the focus.
  useEffect(() => { if (!open) pane.current?.focus({ preventScroll: true }); }, [address]);
  return html`<${There} names=${names} reply=${reply}><section class="chat-pane chat-channel-pane chat-elsewhere" aria-label=${`Channel ${channel?.name || ''} on ${machine}`} tabindex="-1" ref=${pane}>
    <div class="chat-head"><div class="chat-head-name">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      <h2 class="chat-title"><span class="chat-channel-mark" aria-hidden="true">#</span> ${channel?.name || 'Channel'}</h2>
      ${channel?.group && channel.kind !== 'main' && html`<div class="chat-head-about"><span class="chat-facts">in ${channel.group}</span></div>`}
      </div><div class="chat-head-tools">
      ${search && html`${!search.searching && html`<${FilterButton} ...${search} open=${search.open || rowStays(search.item)} />`}<${SearchButton} filter=${search} />`}
      ${onMute && channel && html`<${MuteButton} mute=${known?.mute} what="channel" onMute=${() => onMute({ ...channel, mute: known?.mute })} />`}
      ${!writing.phone && phase === 'ready' && html`<${PlaceMenu} place=${address} feed=${elsewhere.channel.feed.value} what="channel" />`}
    </div></div>
    ${search && html`<${ChannelSearch} filter=${search} channel=${channel} counts=${counts} phone=${!!writing.phone} />`}
    <${Outside} machine=${machine} />
    ${channel?.description && html`<p class="chat-description">${channel.description}</p>`}
    <${Reading} reading=${elsewhere.channel} machine=${machine} what="channel" />
    ${phase === 'ready' && html`<${FilterContext.Provider} value=${{ words: readFilter(elsewhere.filter.value).q, onFound: ({ thread, post, seq }) => { if (!elsewhere.lead(thread, { post, seq })) onThread(thread); } }}><${PostList} key=${address} of=${address} feed=${elsewhere.channel.feed.value} here=${here} endRef=${end} label=${`Posts in ${channel.name}`} openThread=${open} openPost=${elsewhere.thread.feed.value?.view.value.first} onThread=${onThread} reactions=${reactions}
        empty=${html`<p class="ui-empty chat-none">${elsewhere.filter.value ? (withoutWords(elsewhere.filter.value) ? 'No post fits the filter.' : 'Nothing found with these words.') : 'Nothing has been posted here yet.'}</p>`} /><//>`}
    ${(phase === 'ready' || search) && html`${canWrite(channel) ? html`<${Composer} key=${address} ...${field} at=${address} channel=${address} placeholder=${`Post in # ${channel.name} on ${machine}`} onSend=${() => end.current?.()} />`
        : html`<div class="chat-read-only">This channel is archived. It can be read, not written in.</div>`}`}
  </section><//>`;
}
