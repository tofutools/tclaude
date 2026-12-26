// chat-tab-nothing.js -- a post says something: blanks and names alone are not sent, and the
// field says why.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';

const html = htm.bind(h);

const FENCE = /^[\s>]*(?:[-*+]\s+)?(?:`{3,}|~{3,})[^`]*$/;
const BARE = /^(?:[,;:]+|>*(?:[-*+]|#{1,6})?)$/;
// Without a blank after it a number is an answer.
const NUMBER = /(^|[\s>])[0-9]{1,9}[.)]\s/g;

// nothingIn answers null for a text that says something, and else the names in it. The daemon
// has the same rule (chat_nothing.go), and testdata/chat-nothing.json the cases of both.
// Whatever word follows an "@" is a name; names are those that have more than one word.
export function nothingIn(text, names = []) {
  const named = [];
  const known = names.filter(Boolean).map((name) => name.toLowerCase()).sort((a, b) => b.length - a.length);
  let rest = '';
  let at = 0;
  while (at < text.length) {
    const sign = String.fromCodePoint(text.codePointAt(at));
    if (sign === '@' && !/[\p{L}\p{Nd}_/.@`]$/u.test(text.slice(Math.max(0, at - 2), at))) {
      const after = text.slice(at + 1);
      const word = after.match(/^[\p{L}\p{N}][\p{L}\p{N}_-]*/u)?.[0].length || 0;
      const whole = known.find((name) => after.slice(0, name.length).toLowerCase() === name && !/^[\p{L}\p{N}_-]/u.test(after.slice(name.length)))?.length || 0;
      const length = Math.max(word, whole);
      if (length) {
        const name = text.slice(at, at + 1 + length);
        if (!named.includes(name)) named.push(name);
        rest += ' ';
        at += 1 + length;
        continue;
      }
    }
    if (sign === '\n' || sign === '\t' || !/[\p{Cf}\p{Cc}]/u.test(sign)) rest += sign;
    at += sign.length;
  }
  const says = rest.split('\n').some((line) => !FENCE.test(line)
    && line.replace(/([-*+.)])[ \t]+\[[ xX]\]/g, '$1 ').replace(NUMBER, '$1 ').split(/\s+/).some((word) => !BARE.test(word)));
  return says ? null : named;
}

const HINT_MS = 3000;
const SHAKE = { transform: ['none', 'translateX(-6px)', 'translateX(5px)', 'translateX(-4px)', 'translateX(2px)', 'none'] };

// useRefusal is for a field: refuse(named) shakes it (root) and says for a moment why nothing
// is sent, and hint is where that stands. What is written is not touched.
export function useRefusal(root) {
  const [shown, setShown] = useState(null);
  const timer = useRef(0);
  const clear = () => { clearTimeout(timer.current); setShown(null); };
  useEffect(() => () => clearTimeout(timer.current), []);
  const refuse = (named) => {
    clearTimeout(timer.current);
    setShown((last) => ({ n: (last?.n || 0) + 1, text: named.length ? `Add a message to ${named.slice(0, 3).join(', ')}${named.length > 3 ? ' …' : ''}` : 'Write something first' }));
    timer.current = setTimeout(() => setShown(null), HINT_MS);
    if (!globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches) root.current?.animate?.(SHAKE, { duration: 300 });
  };
  return { refuse, clear: () => { if (shown) clear(); }, hint: html`<div class="chat-refused" role="status">${shown && html`<span key=${shown.n}>${shown.text}</span>`}</div>` };
}
