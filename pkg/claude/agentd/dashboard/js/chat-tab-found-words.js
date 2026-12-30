// chat-tab-found-words.js -- marks the words of a channel's search in the posts that show. The
// marks are the browser's own highlights over the text: nothing in the page is changed. A
// browser that has none shows the posts without marks.

import { useEffect } from 'preact/hooks';

const TEXTS = '.chat-scroll .chat-text, .chat-scroll .chat-folded-line[aria-expanded="false"] .chat-folded-text';
// Text in one of these does not go on in the next.
const BLOCK = /^(P|LI|PRE|TD|TH|H[1-6]|BLOCKQUOTE|DIV|BR|UL|OL|TABLE|TR)$/;

// fold makes capitals and accents equal, as the search does.
const fold = (char) => char.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase();

// wordsOf is a pattern for what the search finds (chatTermsOf in common/db/chat_search.go): each
// word, "a phrase" in quotes, and from 4 letters on the beginning of the last word. null: nothing.
export function wordsOf(q) {
  const terms = [];
  const add = (term, last) => {
    const parts = [...term].map(fold).join('').match(/[\p{L}\p{N}]+/gu);
    if (parts) terms.push(parts.join('[^\\p{L}\\p{N}]+') + (last && [...parts.at(-1)].length >= 4 && /[\p{L}\p{N}\p{M}]$/u.test(term) ? '[\\p{L}\\p{N}]*' : ''));
  };
  const parts = q.split('"');
  parts.forEach((part, at) => {
    if (at % 2 && at < parts.length - 1) { add(part, false); return; }
    const words = part.split(/\s+/).filter(Boolean);
    words.forEach((word, index) => add(word, at === parts.length - 1 && index === words.length - 1));
  });
  // The longest first, so that a phrase is not cut short by one of its words.
  terms.sort((one, other) => other.length - one.length);
  return terms.length ? new RegExp(`(?<![\\p{L}\\p{N}])(?:${terms.join('|')})(?![\\p{L}\\p{N}])`, 'gu') : null;
}

// placesIn are the [start, end] of the words in a text.
export function placesIn(text, pattern) {
  let folded = '';
  const from = [];
  let at = 0;
  for (const char of text) {
    const now = fold(char);
    for (let i = 0; i < now.length; i += 1) from.push(at);
    folded += now;
    at += char.length;
  }
  from.push(at);
  return [...folded.matchAll(pattern)].map((hit) => [from[hit.index], from[hit.index + hit[0].length]]);
}

// textOf is the text under a node with where each piece of it stands: a word can go over several.
// What a button says is not of the post.
export function textOf(root) {
  let text = '';
  const pieces = [];
  const walk = (node) => {
    if (node.nodeType === 3) { pieces.push({ node, start: text.length }); text += node.data; return; }
    const button = node !== root && node.nodeName === 'BUTTON';
    const apart = button || BLOCK.test(node.nodeName);
    if (apart) text += '\n';
    if (!button) node.childNodes.forEach(walk);
    if (apart) text += '\n';
  };
  walk(root);
  return { text, pieces };
}

function rangesIn(root, pattern, literal) {
  const { text, pieces } = textOf(root);
  const places = literal ? [...text.matchAll(pattern)].map((hit) => [hit.index, hit.index + hit[0].length]) : placesIn(text, pattern);
  return places.map(([start, end]) => {
    const first = pieces.findLast((piece) => piece.start <= start);
    const last = pieces.findLast((piece) => piece.start < end);
    const range = root.ownerDocument.createRange();
    range.setStart(first.node, start - first.start);
    range.setEnd(last.node, end - last.start);
    return range;
  });
}

// useFoundWords marks the words q in the pane that box is in, also in posts that come later.
export function useFoundWords(box, q, thread = false) {
  useEffect(() => {
    const { CSS, Highlight, MutationObserver, requestAnimationFrame, cancelAnimationFrame } = globalThis;
    // A thread filters by literal substring, including punctuation and partial words.
    const name = thread ? 'chat-thread-found' : 'chat-found';
    const pattern = q && (thread ? new RegExp(q.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'giu') : wordsOf(q));
    const pane = box.current?.closest(thread ? '.chat-thread-pane' : '.chat-channel-pane');
    const texts = thread ? '.chat-filtered-thread :is(.chat-text, .chat-post-title, .chat-author)' : TEXTS;
    if (!pattern || !pane || !CSS?.highlights || !Highlight) return undefined;
    let asked = 0;
    const mark = () => {
      asked = 0;
      CSS.highlights.set(name, new Highlight(...[...pane.querySelectorAll(texts)].flatMap((text) => rangesIn(text, pattern, thread))));
    };
    // Not for each key in the field for a message.
    const ofPosts = ({ target }) => !(target.closest ? target : target.parentElement)?.closest('.chat-composer');
    const watch = new MutationObserver((changes) => { if (changes.some(ofPosts)) asked ||= requestAnimationFrame(mark); });
    watch.observe(pane, { childList: true, characterData: true, subtree: true });
    mark();
    return () => { watch.disconnect(); cancelAnimationFrame(asked); CSS.highlights.delete(name); };
  }, [q, thread]);
}
