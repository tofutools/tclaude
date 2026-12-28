// chat-tab-new-thread.js -- a new thread from posts of the open one. The posts are ticked in the
// thread itself, and what the new one is to be stands in a panel over it, which covers nothing
// that has to be clicked: the thread scrolls on under it. On the phone it is a bar at the bottom.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { useForm } from './chat-tab-manage.js';
import { randomUUID } from './insecure-origin.js';
import { NAME_MAX } from './chat-tab-rename.js';
import { shellConfirmDiscard } from './shell-state.js';
import { Button, Input, Select, Textarea } from './ui-components.js';

const html = htm.bind(h);

// As the daemon has it (ChatCopiesMax).
export const COPIES_MAX = 200;

// copying is what is being ticked: { thread, channel, from, ticked, last }. from is the number of
// the post that it began at, ticked the ids, and last the one that was clicked last.
export const copying = signal(null);

export const canCopy = (post) => !post.deleted_at && !post.sending && (!post.source || post.source === 'copy');
// kept is what was written for a thread and not used yet, { name, words }: leaving the thread, or
// the page of the chat, loses nothing. Cancel asks, and drops it.
const kept = new Map();
let cancelNow = null;
export const cancelCopying = () => cancelNow?.();

export function startCopying(post) {
  copying.value = { thread: post.thread || post.id, channel: post.channel_id, from: post.seq, ticked: new Set([post.id]), last: post.id };
}
export const stopCopying = () => { copying.value = null; };

// offered are the posts of a thread that have a box: the one it began at, and all after it.
export const offered = ({ from }, { first, posts }) => [first, ...posts.filter(({ id }) => id !== first?.id)].filter((post) => post && post.seq >= from && canCopy(post));

// tick changes one post, or with range all between the last one clicked and this one.
export function tick(now, posts, id, { on, range = false }) {
  const ticked = new Set(now.ticked);
  const at = posts.findIndex((post) => post.id === id);
  const last = range ? posts.findIndex((post) => post.id === now.last) : -1;
  const those = last < 0 ? [id] : posts.slice(Math.min(at, last), Math.max(at, last) + 1).map((post) => post.id);
  for (const one of those) if (on) ticked.add(one); else ticked.delete(one);
  return { ...now, ticked, last: id };
}

// CopyBox is the box of one post. It reads by itself what is ticked, so that the list is not
// drawn again for it.
export function CopyBox({ post, name }) {
  const now = copying.value;
  if (!now || now.thread !== (post.thread || post.id) || post.seq < now.from || !canCopy(post)) return null;
  const on = now.ticked.has(post.id);
  return html`<label class="chat-copy-box" data-on=${on ? '' : null}><input type="checkbox" name="chat-copy-post" checked=${on} aria-label=${`Copy the post of ${name}`}
    onClick=${(event) => { const { checked } = event.currentTarget; const { shiftKey } = event; copying.value = tick(now, now.posts?.() || [post], post.id, { on: checked, range: shiftKey }); }} /></label>`;
}

const placeName = (channel) => `${channel.private ? '🔒' : '#'} ${channel.name}`;

// settled is when the feed has the page that it is loading.
const settled = (feed) => new Promise((done) => {
  let stop = null;
  const look = (view) => { if (view.loadingNewer || view.loadingOlder) return; done(); if (stop) stop(); else queueMicrotask(() => stop()); };
  stop = feed.view.subscribe(look);
});

// fetchTo has posts of the thread fetched for as long as wants(view) says which way, 'Older' or
// 'Newer', or until there are more than can be copied.
async function fetchTo(feed, wants) {
  for (let had = -1; ;) {
    const view = feed.view.peek();
    if (view.error) throw view.error;
    const way = wants(view);
    if (!way || view.posts.length === had || !copying.peek() || offered(copying.peek(), view).length > COPIES_MAX) return;
    // Scrolling can have asked for a page already.
    if (view.loadingOlder || view.loadingNewer) { await settled(feed); had = -1; continue; }
    had = view.posts.length;
    await feed[`load${way}`]();
  }
}
// A long thread opens at its end: posts between its first one and those can be missing.
const gap = ({ posts, older }) => older && copying.peek() && posts[0]?.seq > copying.peek().from && 'Older';

// allAfter ticks all that follow, which it has fetched first.
async function allAfter(feed) {
  await fetchTo(feed, (view) => gap(view) || (view.newer && 'Newer'));
  const now = copying.peek();
  if (now) copying.value = { ...now, ticked: new Set(offered(now, feed.view.peek()).map(({ id }) => id)) };
}

// NewThreadPanel is there while posts of the thread are ticked.
export function NewThreadPanel({ feed, actions, phone = false }) {
  const now = copying.value;
  const channels = actions.copyTargets();
  const [channel, setChannel] = useState(() => (channels.some(({ id }) => id === now.channel) ? now.channel : ''));
  const [name, setName] = useState(() => kept.get(now.thread)?.name || '');
  const [words, setWords] = useState(() => kept.get(now.thread)?.words || '');
  const root = useRef(null);
  const [open, setOpen] = useState(!phone);
  const [loading, setLoading] = useState(false);
  const [trouble, setTrouble] = useState('');
  const key = useRef(randomUUID());
  useEffect(() => {
    copying.value = { ...copying.peek(), posts: () => offered(copying.peek(), feed.view.peek()) };
    // So that none is left out unseen when all between two are ticked.
    void fetchTo(feed, gap).catch((error) => setTrouble(error.message));
    // Ticking goes on from the post that it began at, and the focus goes back there.
    const pane = root.current.closest('.chat-thread-pane');
    const box = pane?.querySelector('.chat-copy-box[data-on] input');
    box?.focus({ preventScroll: true });
    box?.closest('.chat-post').scrollIntoView?.({ block: 'nearest' });
    return () => {
      const { activeElement, body } = globalThis.document;
      if (!activeElement || activeElement === body || root.current?.contains(activeElement) || activeElement.closest('.chat-copy-box')) pane?.querySelector('.chat-scroll')?.focus({ preventScroll: true });
    };
  }, []);
  useEffect(() => { if (name || words) kept.set(now.thread, { name, words }); else kept.delete(now.thread); }, [name, words]);
  const count = now.ticked.size;
  const counted = `${count} ${count === 1 ? 'post' : 'posts'}`;
  const long = [...name.trim()].length > NAME_MAX;
  const form = useForm(() => {
    // In the order of the thread, as they are ticked now.
    const posts = offered(copying.peek(), feed.view.peek()).filter(({ id }) => copying.peek().ticked.has(id)).map(({ id }) => id);
    return actions.newThread({ posts, channel, name: name.trim(), body: words.trim(), key: key.current });
  }, () => { kept.delete(now.thread); stopCopying(); });
  // Another request is not a retry of the one before.
  useEffect(() => { key.current = randomUUID(); }, [now.ticked, channel, name, words]);
  const all = async () => {
    setLoading(true);
    setTrouble('');
    try { await allAfter(feed); } catch (error) { setTrouble(error.message); }
    setLoading(false);
  };
  const cancel = async () => {
    if (form.busy || ((name.trim() || words.trim()) && !await shellConfirmDiscard())) return;
    kept.delete(now.thread);
    stopCopying();
  };
  const error = count > COPIES_MAX ? `At most ${COPIES_MAX} posts at once.` : long ? `At most ${NAME_MAX} characters for the name.` : trouble || form.error;
  const ready = count > 0 && count <= COPIES_MAX && !long && !!channel && !loading;
  // On the phone the channel can still be missing while the fields are folded away.
  const make = () => { if (!channel) setOpen(true); else if (ready) void form.submit(); };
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
  useEffect(() => () => { cancelNow = null; }, []);
  return html`<section ref=${root} class=${`chat-copy-panel${phone ? ' chat-copy-bar' : ' ui-popover'}`} aria-label="New thread">
    <div class="chat-copy-head"><strong>New thread${phone && html` · <span role="status">${counted}</span>`}</strong>
      ${!phone && html`<${Button} size="sm" disabled=${form.busy} onClick=${cancel}>Cancel<//>`}</div>
    <div class="chat-copy-count">${phone ? html`<${Button} size="sm" aria-expanded=${open} onClick=${() => setOpen(!open)}>${open ? 'Less' : 'Channel, name…'}<//>` : html`<strong role="status">${counted}</strong>`}
      <${Button} size="sm" disabled=${form.busy || loading} busy=${loading} onClick=${all}>${loading ? 'Loading…' : 'All after this'}<//>
      <${Button} size="sm" disabled=${form.busy || !count} onClick=${() => { copying.value = { ...now, ticked: new Set() }; }}>None<//></div>
    ${open && html`<label>Channel<${Select} name="chat-copy-channel" value=${channel} disabled=${form.busy} onChange=${(event) => setChannel(event.currentTarget.value)}>
        ${!channel && html`<option value="">Pick a channel</option>`}
        ${channels.map((one) => html`<option key=${one.id} value=${one.id}>${placeName(one)}${one.group && one.kind !== 'main' ? ` · ${one.group}` : ''}${one.id === now.channel ? ' · the same one' : ''}</option>`)}<//></label>
      <label>Name (optional)<${Input} name="chat-copy-name" value=${name} disabled=${form.busy} autocomplete="off" onInput=${(event) => setName(event.currentTarget.value)} /></label>
      <label>Your words (optional)<${Textarea} name="chat-copy-words" rows="2" value=${words} disabled=${form.busy} placeholder="They become the last answer" onInput=${(event) => setWords(event.currentTarget.value)} /></label>`}
    ${error && html`<div class="ui-error" role="alert">${error}</div>`}
    <div class="chat-copy-foot"><${Button} variant="primary" disabled=${form.busy || (!ready && !(phone && count && !channel))} busy=${form.busy} onClick=${make}>${form.busy ? 'Making it…' : 'Make the thread'}<//></div>
  </section>`;
}
