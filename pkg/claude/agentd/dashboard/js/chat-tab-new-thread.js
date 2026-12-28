// chat-tab-new-thread.js -- a new thread from posts of the open one. The posts are ticked in the
// thread itself, and what the new one is to be stands in a panel over it, which covers nothing
// that has to be clicked: the thread scrolls on under it. On the phone it is a bar at the bottom.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { computed, signal } from '@preact/signals';
import { useForm } from './chat-tab-manage.js';
import { randomUUID } from './insecure-origin.js';
import { NAME_MAX } from './chat-tab-rename.js';
import { shellConfirmDiscard } from './shell-state.js';
import { Button, Input, Select, Textarea } from './ui-components.js';

const html = htm.bind(h);

// As the daemon has it (ChatCopiesMax).
export const COPIES_MAX = 200;

// copying is what is being ticked: { thread, channel, from, ticked, last }. from is the number of
// the post that it began at. ticked are the posts' numbers by their ids: a post stays ticked when
// the thread is shown at another place and it isn't loaded any more. last is the one that was
// clicked last. fresh: it has just begun, and run is another one each time that it begins.
export const copying = signal(null);
// copyingIn is the thread whose posts are being ticked. It doesn't change with each tick.
export const copyingIn = computed(() => copying.value?.thread || '');

export const canCopy = (post) => !post.deleted_at && !post.sending && (!post.source || post.source === 'copy');
// kept is what was chosen for a thread and not used yet, { name, words, channel, fold }: leaving the
// thread loses none of it. Cancel asks, and drops it.
const kept = new Map();
// asked is the last request of a thread and its key: the same one again is a retry, also after
// the thread was left meanwhile.
const asked = new Map();
// What the panel that is open does.
let cancelNow = null;
let rangeNow = null;
export const cancelCopying = () => cancelNow?.();

// startCopying begins at a post, or takes it along when posts of its thread are ticked already.
export function startCopying(post) {
  const thread = post.thread || post.id;
  const now = copying.peek()?.thread === thread ? copying.peek() : null;
  copying.value = { thread, channel: post.channel_id, from: Math.min(post.seq, now?.from ?? post.seq), ticked: new Map([...(now?.ticked || []), [post.id, post.seq]]), last: { id: post.id, seq: post.seq }, fresh: true, run: now?.run || {} };
}
export const stopCopying = (thread = copying.peek()?.thread) => { if (copying.peek()?.thread === thread) copying.value = null; };

// offered are the posts of a thread that have a box, of those that are loaded: the one it began at, and all after it.
export const offered = ({ from }, { first, posts }) => [first, ...posts.filter(({ id }) => id !== first?.id)].filter((post) => post && post.seq >= from && canCopy(post));

// tick ticks posts, or with on false takes their ticks away. last is the one that was clicked.
export function tick(now, posts, on, last = posts[0]) {
  const ticked = new Map(now.ticked);
  for (const { id, seq } of posts) if (on) ticked.set(id, seq); else ticked.delete(id);
  return { ...now, ticked, last: { id: last.id, seq: last.seq } };
}
// inOrder are the ids of what is ticked, in the order of the thread.
export const inOrder = ({ ticked }) => [...ticked].sort(([, a], [, b]) => a - b).map(([id]) => id);

// CopyBox is the box of one post. It reads by itself what is ticked, so that the list is not
// drawn again for it.
export function CopyBox({ post, name }) {
  const now = copying.value;
  if (!now || now.thread !== (post.thread || post.id) || post.seq < now.from || !canCopy(post)) return null;
  const on = now.ticked.has(post.id);
  return html`<label class="chat-copy-box" data-on=${on ? '' : null}><input type="checkbox" name="chat-copy-post" checked=${on} aria-label=${`Copy the post of ${name}`}
    onClick=${(event) => {
      const { checked } = event.currentTarget;
      const { last } = now;
      copying.value = tick(now, [post], checked);
      if (event.shiftKey && last.id !== post.id) void rangeNow?.(last, post, checked);
    }} /></label>`;
}

const placeName = (channel) => `${channel.private ? '🔒' : '#'} ${channel.name}`;

// settled is when the feed has the page that it is loading.
const settled = (feed) => new Promise((done) => {
  let stop = null;
  const look = (view) => { if (view.loadingNewer || view.loadingOlder) return; done(); if (stop) stop(); else queueMicrotask(() => stop()); };
  stop = feed.view.subscribe(look);
});

// between are the posts that can be copied from one number to another, all of them: what isn't
// loaded is fetched first. Null: there are more than can be copied at once.
async function between(feed, from, to) {
  for (let had = ''; ;) {
    const view = feed.view.peek();
    if (view.error) throw view.error;
    const { posts, older, newer } = view;
    const way = older && posts[0]?.seq > from ? 'Older' : newer && (posts.at(-1)?.seq || 0) < to ? 'Newer' : '';
    const those = offered({ from }, view).filter(({ seq }) => seq <= to);
    if (those.length > COPIES_MAX) return null;
    if (!way) return those;
    // Scrolling can have asked for a page already.
    if (view.loadingOlder || view.loadingNewer) { await settled(feed); had = ''; continue; }
    const at = `${posts[0]?.seq} ${posts.at(-1)?.seq}`;
    if (at === had) throw new Error('The posts in between could not be loaded.');
    had = at;
    await feed[`load${way}`]();
  }
}

// NewThreadPanel is there while posts of the thread are ticked.
// canFold: the operator can fold the posts in this thread.
export function NewThreadPanel({ feed, actions, canFold = false, phone = false }) {
  const now = copying.value;
  const channels = actions.copyTargets();
  const { thread } = now;
  const [channel, setChannel] = useState(() => [kept.get(thread)?.channel, now.channel].find((id) => channels.some((one) => one.id === id)) || '');
  const [name, setName] = useState(() => kept.get(now.thread)?.name || '');
  const [words, setWords] = useState(() => kept.get(now.thread)?.words || '');
  const [fold, setFold] = useState(() => kept.get(now.thread)?.fold ?? true);
  const root = useRef(null);
  const [open, setOpen] = useState(!phone);
  const [loading, setLoading] = useState(false);
  const [trouble, setTrouble] = useState('');
  useEffect(() => {
    const own = root.current;
    const pane = own.closest('.chat-thread-pane');
    return () => {
      const { activeElement, body } = globalThis.document;
      if (!activeElement || activeElement === body || own.contains(activeElement) || activeElement.closest('.chat-copy-box')) pane?.querySelector('.chat-scroll')?.focus({ preventScroll: true });
    };
  }, []);
  // The focus goes to the box of the post that it began at.
  useEffect(() => {
    if (!now.fresh) return;
    copying.value = { ...copying.peek(), fresh: false };
    const row = root.current.closest('.chat-thread-pane')?.querySelector(`.chat-post[data-post=${JSON.stringify(now.last.id)}]`);
    row?.querySelector('.chat-copy-box input')?.focus({ preventScroll: true });
    row?.scrollIntoView?.({ block: 'nearest' });
  }, [now.fresh]);
  useEffect(() => { kept.set(thread, { name, words, channel, fold }); }, [name, words, channel, fold]);
  // One that was deleted meanwhile cannot be copied any more.
  const view = feed.view.value;
  useEffect(() => {
    const dead = [view.first, ...view.posts].filter((post) => post && now.ticked.has(post.id) && !canCopy(post));
    if (!dead.length) return;
    copying.value = tick(now, dead, false, now.last);
    setTrouble('A post that you had ticked was deleted.');
  }, [view, now.ticked]);
  const count = now.ticked.size;
  const counted = `${count} ${count === 1 ? 'post' : 'posts'}`;
  const long = [...name.trim()].length > NAME_MAX;
  const form = useForm(() => {
    const what = { posts: inOrder(copying.peek()), channel, name: name.trim(), body: words.trim(), ...(canFold && fold ? { fold } : {}) };
    const same = JSON.stringify(what);
    if (asked.get(thread)?.same !== same) asked.set(thread, { same, key: randomUUID() });
    return actions.newThread({ ...what, key: asked.get(thread).key }, () => !!root.current).catch((error) => {
      // It was deleted while it wasn't loaded: the page had no word of that.
      const [, dead] = /^(po_\w+) cannot be copied/.exec(error.message) || [];
      const later = copying.peek();
      if (!dead || !later?.ticked.has(dead)) throw error;
      copying.value = tick(later, [{ id: dead }], false, later.last);
      throw new Error('A post that you had ticked was deleted. Its tick is gone now: try again.');
    });
  }, () => { kept.delete(thread); asked.delete(thread); stopCopying(thread); });
  // fill ticks what between has, and what none is for says why nothing was ticked.
  const fill = async (from, to, on, last, none) => {
    const { run, ticked } = copying.peek();
    setLoading(true);
    setTrouble('');
    try {
      const posts = await between(feed, from, to);
      const later = copying.peek();
      // Cancelled meanwhile, and perhaps begun again.
      if (later?.run !== run) return;
      // What was clicked while it was loading stays as it was clicked.
      if (posts) copying.value = tick(later, posts.filter(({ id }) => ticked.has(id) === later.ticked.has(id)), on, last || later.last); else setTrouble(none);
    } catch (error) { setTrouble(error.message); } finally { setLoading(false); }
  };
  const all = () => fill(now.from, Infinity, true, null, `More than ${COPIES_MAX} posts follow. Tick those that you want.`);
  rangeNow = (one, other, on) => fill(Math.min(one.seq, other.seq), Math.max(one.seq, other.seq), on, other, `More than ${COPIES_MAX} posts are between the two. Only the one you clicked was changed.`);
  const cancel = async () => {
    if (form.busy || ((name.trim() || words.trim()) && !await shellConfirmDiscard())) return;
    kept.delete(thread);
    asked.delete(thread);
    stopCopying(thread);
  };
  const error = count > COPIES_MAX ? `At most ${COPIES_MAX} posts at once.` : long ? `At most ${NAME_MAX} characters for the name.` : trouble || form.error;
  const ready = count > 0 && count <= COPIES_MAX && !long && !!channel && !loading;
  // On the phone the channel can still be missing while the fields are folded away.
  const make = () => { if (!channel) setOpen(true); else if (ready) { setTrouble(''); void form.submit(); } };
  // The keys work in the whole thread: Esc would close it otherwise.
  const keys = useRef(null);
  keys.current = (event) => {
    if (event.defaultPrevented || event.isComposing || event.target.closest('[role="dialog"]')) return;
    if (event.key === 'Escape') { event.preventDefault(); void cancel(); }
    if (event.key === 'Enter' && (event.ctrlKey || event.metaKey) && !event.target.closest('.chat-composer')) { event.preventDefault(); make(); }
  };
  useEffect(() => {
    const pane = root.current.closest('.chat-thread-pane') || root.current;
    const onKey = (event) => keys.current(event);
    pane.addEventListener('keydown', onKey);
    return () => pane.removeEventListener('keydown', onKey);
  }, []);
  cancelNow = cancel;
  useEffect(() => () => { cancelNow = null; rangeNow = null; }, []);
  return html`<section ref=${root} class=${`chat-copy-panel${phone ? ' chat-copy-bar' : ' ui-popover'}`} aria-label="New thread">
    <div class="chat-copy-head"><strong>New thread${phone && html` · <span role="status">${counted}</span>`}</strong>
      ${!phone && html`<${Button} size="sm" disabled=${form.busy} onClick=${cancel}>Cancel<//>`}</div>
    <div class="chat-copy-count">${phone ? html`<${Button} size="sm" aria-expanded=${open} onClick=${() => setOpen(!open)}>${open ? 'Less' : 'Channel, name…'}<//>` : html`<strong role="status">${counted}</strong>`}
      <${Button} size="sm" disabled=${form.busy || loading} busy=${loading} onClick=${all}>${loading ? 'Loading…' : 'All after this'}<//>
      <${Button} size="sm" disabled=${form.busy || loading || !count} onClick=${() => { copying.value = { ...now, ticked: new Map() }; }}>None<//></div>
    ${open && html`<label>Channel<${Select} name="chat-copy-channel" value=${channel} disabled=${form.busy} onChange=${(event) => setChannel(event.currentTarget.value)}>
        ${!channel && html`<option value="">Pick a channel</option>`}
        ${channels.map((one) => html`<option key=${one.id} value=${one.id}>${placeName(one)}${one.group && one.kind !== 'main' ? ` · ${one.group}` : ''}${one.id === now.channel ? ' · the same one' : ''}</option>`)}<//></label>
      <label>Name (optional)<${Input} name="chat-copy-name" value=${name} disabled=${form.busy} autocomplete="off" onInput=${(event) => setName(event.currentTarget.value)} /></label>
      <label>Your words (optional)<${Textarea} name="chat-copy-words" rows="2" value=${words} disabled=${form.busy} placeholder="They become the last answer" onInput=${(event) => setWords(event.currentTarget.value)} /></label>
      ${canFold && html`<label class="chat-copy-folds"><input type="checkbox" name="chat-copy-fold" checked=${fold} disabled=${form.busy} onChange=${(event) => setFold(event.currentTarget.checked)} />Fold these posts in the old thread</label>`}`}
    ${error && html`<div class="ui-error" role="alert">${error}</div>`}
    <div class="chat-copy-foot"><${Button} variant="primary" disabled=${form.busy || (!ready && !(phone && count && !channel))} busy=${form.busy} onClick=${make}>${form.busy ? 'Making it…' : 'Make the thread'}<//></div>
  </section>`;
}
