// chat-tab-short.js -- a long post that is folded to three lines of its text, by hand, with
// all of its place, or by itself once it was read (chat.fold_long). All else of it stays, and
// its files go by name. A done post that is one line is another thing (chat-tab-folds.js).
//
//   createShort   what is folded, for this dashboard on every device
//   useShort      whether one post is, and whether it can be
//   FoldArrow     the arrow beside its time

import { createContext, h } from 'preact';
import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { computed, signal } from '@preact/signals';
import { RowMenu } from './row-menu.js';

const html = htm.bind(h);

// { post: ±when }, folded or unfolded by hand: + is folded. The oldest go.
const POSTS = 'tclaude.dash.chat.shortposts';
export const POSTS_MAX = 500;
// { channel or thread: [up to which number, ±when] }, all of it folded or unfolded.
const PLACES = 'tclaude.dash.chat.shortplaces';
export const PLACES_MAX = 200;

const whenOf = (value) => Math.abs(Array.isArray(value) ? value[1] : value) || 0;

function readPref(prefs, key) {
  try {
    const kept = JSON.parse(prefs.getItem(key) || '{}');
    return kept && typeof kept === 'object' ? kept : {};
  } catch { return {}; }
}

// keyOf: the first post of a thread is folded there by itself. Whoever opens a thread wants to
// read it, also when its post is folded in the channel.
export const keyOf = (id, root = false) => (root ? `thread:${id}` : id);

// createShort: what was done last counts, a post's own fold or that of all in its place. The
// posts that came after all were folded are not among them.
export function createShort(prefs) {
  const read = () => ({ posts: readPref(prefs, POSTS), places: readPref(prefs, PLACES) });
  const kept = signal(read());
  const led = signal(new Set()); // something led to these: they are open until they are folded again
  const long = signal(false); // chat.fold_long
  // After all that was done, also on a device whose clock is ahead.
  const now = () => Math.max(Date.now(), ...[kept.peek().posts, kept.peek().places].flatMap((all) => Object.values(all).map((one) => whenOf(one) + 1)));
  const put = (key, of, id, value, max) => {
    const all = { ...kept.peek()[of], [id]: value };
    const old = Object.keys(all).sort((a, b) => whenOf(all[b]) - whenOf(all[a])).slice(max);
    prefs.mergeItem(key, { [id]: value, ...Object.fromEntries(old.map((one) => [one, null])) });
    kept.value = read();
  };
  return {
    long,
    // stateOf is true for folded, false for open, and null when nobody said.
    stateOf(key, place, seq) {
      if (led.value.has(key)) return false;
      const { posts, places } = kept.value;
      const own = Number(posts[key]) || 0;
      const all = Array.isArray(places[place]) && seq <= places[place][0] ? Number(places[place][1]) || 0 : 0;
      const newer = Math.abs(own) > Math.abs(all) ? own : all;
      return newer ? newer > 0 : null;
    },
    set(key, on) {
      if (led.peek().has(key)) led.value = new Set([...led.peek()].filter((one) => one !== key));
      put(POSTS, 'posts', key, on ? now() : -now(), POSTS_MAX);
    },
    setAll(place, upTo, on) {
      if (!place) return;
      led.value = new Set();
      put(PLACES, 'places', place, [upTo || 0, on ? now() : -now()], PLACES_MAX);
    },
    // show unfolds a post that something leads to, and keeps nothing of it.
    show(key) { if (key && !led.peek().has(key)) led.value = new Set([...led.peek(), key]); },
    // hide takes that back.
    hide(key) { if (led.peek().has(key)) led.value = new Set([...led.peek()].filter((one) => one !== key)); },
    // start reads what another device folded whenever the page comes back into view.
    start(doc = globalThis.document) {
      const seen = async () => {
        if (doc.visibilityState !== 'hidden' && await prefs.refreshAll?.((key) => key === POSTS || key === PLACES)) kept.value = read();
      };
      doc.addEventListener('visibilitychange', seen);
      return () => doc.removeEventListener('visibilitychange', seen);
    },
  };
}

export const ShortContext = createContext(null);
// PlaceContext is the list that a post is in: { place, direct, reading, readTo, words }, the channel or
// thread, what useReading keeps, and whether words are searched for in it. newest() is its newest
// post's number. goTo({ id, seq }) goes to a post of it. root is a thread's first post, and alone
// that it has one answer at most.
export const PlaceContext = createContext({ place: '', reading: null, readTo: null, words: false, newest: () => 0, goTo: null, root: '', alone: false });

// useReading is for the pane of a channel or thread, from its opening until it is left, whatever
// is filtered meanwhile: { readTo, long }, up to where it was read as it was opened, null until
// that is known, and which posts were too long then. Nothing else folds by itself while one reads.
export const useReading = () => useRef({ readTo: null, long: new Map() }).current;

export function useShortFolds(prefs, snapshot) {
  const short = useMemo(() => createShort(prefs), []);
  useEffect(() => short.start(), []);
  const long = !!snapshot?.chat?.fold_long;
  useLayoutEffect(() => { short.long.value = long; }, [long]);
  return short;
}

// noteReadTo says it once. fresh is what is new (firstNew), and windowed that the list began at a
// hit, before its newest posts were there: then nothing folds by itself this time.
export function noteReadTo(reading, { fresh, posts, windowed }) {
  if (reading.readTo !== null || (!fresh && !windowed)) return;
  reading.readTo = !fresh ? 0 : fresh.upTo > fresh.after ? fresh.after : Math.max(fresh.after, posts.at(-1)?.seq || 0);
}

// newestOf is the number of the newest post there is where a feed is of.
export function newestOf(feed) {
  const { channel, posts } = feed.view.peek();
  return Math.max(channel?.last_seq || 0, posts.at(-1)?.seq || 0);
}

// allItems fold and unfold all posts of a place, for its menu. where is said of a thread that
// is not the only thing the menu is about.
export const allItems = (short, place, feed, where = '') => (short && place && feed ? [[true, 'Fold'], [false, 'Unfold']]
  .map(([on, word]) => ({ key: `${word.toLowerCase()}-all`, on, label: `${word} all posts${where}`, run: () => short.setAll(place, newestOf(feed), on) })) : []);

// PlaceMenu is the ⋯ at the top of what has no other menu. items stand before the two.
export function PlaceMenu({ place, feed, what, items = [] }) {
  const all = allItems(useContext(ShortContext), place, feed);
  return all.length > 0 && html`<${RowMenu} keepSlot=${true} buttonClass="chat-more" label=${what} title=${`More about this ${what}`} items=${[...items, ...(items.length ? [{ key: 'sep', sep: true }] : []), ...all]} />`;
}

// What stays of the text, in lines, and what folds by itself. Between paragraphs there is some room
// too, so that three short ones are no fourth line.
const STAYS = 3.6;
const LONG = 15.5;

// guess is how many lines a text has that is not measured yet: at least so many on any screen.
const guess = (body = '') => body.split('\n').reduce((lines, line) => lines + (line.trim() ? Math.ceil(line.length / 400) : 0), 0);

// All texts have one observer: with one each, every answer lays the page out again, and a thousand
// posts take seconds. So all are measured first, and drawn after that.
const measures = new WeakMap();
let watching = null;
function watchSize(element, measure) {
  const Observer = globalThis.ResizeObserver;
  if (!Observer) return undefined;
  if (watching?.Observer !== Observer) watching = { Observer, observer: new Observer((entries) => { for (const take of entries.map(({ target }) => measures.get(target)?.())) take?.(); }) };
  const { observer } = watching;
  measures.set(element, measure);
  observer.observe(element);
  return () => { observer.unobserve(element); measures.delete(element); };
}

// useShort says of a post { can, folded, cut, box, toggle }: box goes around its text, which is
// measured while it is whole, and cut says that the text is what is folded. shown: its text is
// there at all. led: something led to it.
export function useShort({ post, root, shown, led }) {
  const short = useContext(ShortContext);
  const { place, reading, readTo, words, newest } = useContext(PlaceContext);
  const box = useRef(null);
  const of = useMemo(() => guess(post.body), [post.body]);
  const [measured, setMeasured] = useState(null);
  const lines = measured?.body === post.body ? measured.lines : of;
  const key = keyOf(post.id, root);
  const said = useMemo(() => computed(() => short?.stateOf(key, place, post.seq) ?? null), [short, key, place, post.seq]).value;
  useLayoutEffect(() => { if (led) short?.show(key); }, [led, short, key]);
  // What was found by its words can stand below the three lines.
  useLayoutEffect(() => {
    if (!words || root || !short) return undefined;
    short.show(key);
    return () => short.hide(key);
  }, [words, root, short, key]);
  // Said once for each opening: a pane that gets narrower, or an edit, folds nothing.
  if (reading && !root && shown && readTo !== null && post.seq <= readTo && !reading.long.has(post.id) && (measured?.body === post.body || of > LONG || !globalThis.ResizeObserver)) reading.long.set(post.id, lines > LONG);
  const byItself = !!short?.long.value && !root && !!reading?.long.get(post.id);
  const can = !!short && shown && !post.sending && !post.deleted_at && (lines > STAYS || !!post.files?.length);
  const folded = can && (said ?? byItself);
  const cut = folded && lines > STAYS;
  useLayoutEffect(() => {
    const element = box.current;
    if (!short || !element || cut) return undefined;
    const measure = () => {
      const text = element.querySelector('.chat-text');
      const height = text?.offsetHeight;
      const one = height && parseFloat(globalThis.getComputedStyle(text).lineHeight);
      return one ? () => setMeasured((was) => (was?.body === post.body && was.lines === height / one ? was : { body: post.body, lines: height / one })) : null;
    };
    measure()?.();
    return watchSize(element, measure);
  }, [short, cut, shown, post.body]);
  const toggle = (event) => {
    if (event.altKey) short.setAll(place, Math.max(post.seq, newest()), !folded);
    else short.set(key, !folded);
  };
  return { can, folded, cut, box, toggle };
}

// FoldArrow is the arrow. A click with Alt is for all posts there.
export const FoldArrow = ({ short }) => short.can && html`<button data-ui-exempt type="button" class="chat-short" aria-expanded=${!short.folded} aria-label="The whole post"
  title=${`${short.folded ? 'Unfold' : 'Fold'} this post (Alt+click: all here)`} onClick=${short.toggle}>${short.folded ? '▸' : '▾'}</button>`;

const BLOCKS = new Set(['p', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'blockquote', 'ul', 'ol', 'li', 'pre', 'table', 'thead', 'tbody', 'tr', 'hr']);
// More than three lines have on any screen.
const FLOW_MAX = 3000;

// flowOf makes one run of text of a post's tree (markdown-model.js): its blocks follow each other
// with a dot between them, and a picture is its words.
export function flowOf(nodes) {
  const parts = [[]];
  let left = FLOW_MAX;
  const inline = (list) => list.flatMap((node) => {
    if (left <= 0) return [];
    if (typeof node === 'string') { const text = node.slice(0, left); left -= text.length; return [text]; }
    if (node.tag === 'br') return [' '];
    if (node.tag === 'input') return [node.attrs?.checked ? '☑ ' : '☐ '];
    if (node.tag === 'img' || node.tag === 'remote-image') return [node.attrs?.alt || ''];
    return [{ ...node, children: inline(node.children || []) }];
  });
  let quotes = 0; // in so many
  const add = (what) => parts.at(-1).push(...(quotes ? [{ tag: 'span', attrs: {}, quoted: true, children: what }] : what));
  const walk = (list) => {
    for (const node of list) {
      if (left <= 0) return;
      if (typeof node === 'string' || !(BLOCKS.has(node.tag) || ['td', 'th'].includes(node.tag))) { add(inline([node])); continue; }
      if (node.tag === 'td' || node.tag === 'th') { if (parts.at(-1).length) add([' | ']); add(inline(node.children)); continue; }
      parts.push([]);
      if (node.tag === 'pre') add(inline(node.children));
      else if (/^h\d$/.test(node.tag)) add([{ tag: 'strong', attrs: {}, children: inline(node.children) }]);
      else if (node.tag === 'ol') {
        const from = Number(node.attrs?.start ?? 1);
        node.children.filter((item) => item.tag === 'li').forEach((item, at) => { parts.push([`${from + at}. `]); walk(item.children.flatMap((one, first) => (!first && one.tag === 'p' ? one.children : [one]))); });
      } else {
        const quote = node.tag === 'blockquote' ? 1 : 0;
        quotes += quote;
        walk(node.children || []);
        quotes -= quote;
      }
      parts.push([]);
    }
  };
  walk(nodes);
  const says = (node) => (typeof node === 'string' ? !!node.trim() : (node.children || []).some(says) || node.attrs?.bare);
  const full = parts.filter((part) => part.some(says));
  return [{ tag: 'span', attrs: {}, children: full.flatMap((part, at) => (at ? [' · ', ...part] : part)) }];
}
