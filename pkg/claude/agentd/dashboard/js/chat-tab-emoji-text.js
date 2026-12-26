// chat-tab-emoji-text.js -- an emoji in the text of a post, by its name: : and two letters
// have a list in the field (chat-tab-textarea.js), and a name that ends with another : is the
// emoji at once. The text has the emoji itself.

import { signal } from '@preact/signals';
import { findEmojis, loadEmojis } from './chat-tab-emoji.js';
import { readLines, rowOf } from './chat-tab-lines.js';

// known is the list once a field has asked for it.
export const known = signal(null);
export const askForEmojis = () => { if (!known.peek()) loadEmojis().then((groups) => { known.value = groups; }, () => {}); };

const ROWS = 50;

// inCode: the cursor is in a block of code, or after a ` that is still open in its line.
function inCode(text, at) {
  if (!text.includes('`') && !text.includes('~~~')) return false;
  const lines = readLines(text);
  const line = lines[rowOf(lines, at)];
  return ['code', 'open', 'opening', 'fence', 'end'].includes(line.kind) || !!line.code || (text.slice(line.from, at).match(/`/g) || []).length % 2 === 1;
}

// Not within a word, a time or an address.
const BEFORE = '(?:^|[^\\p{L}\\p{N}\\p{M}_:/\\\\.@#&=?~`-])';
const WRITING = new RegExp(`${BEFORE}:([\\p{L}+-][\\p{L}\\p{N}_+-]+)$`, 'u');
const WRITTEN = new RegExp(`${BEFORE}:([\\p{L}\\p{N}_+-]+):$`, 'u');

// emojiQuery is the name that is being typed at the caret, as nameQuery has those of people.
export function emojiQuery(text, caret) {
  const match = WRITING.exec(text.slice(0, caret));
  return match && !inCode(text, caret) ? { sign: ':', from: caret - match[1].length - 1, query: match[1] } : null;
}

// emojiWritten is the text with the emoji whose name ends at the caret, or null.
export function emojiWritten(groups, text, caret) {
  const match = WRITTEN.exec(text.slice(0, caret));
  if (!match || inCode(text, caret)) return null;
  const name = match[1].toLowerCase();
  const [emoji] = (groups || []).flatMap(({ emojis }) => emojis).find(([, names]) => names.split(' ').includes(name)) || [];
  if (!emoji) return null;
  const from = caret - match[1].length - 2;
  return { emoji, from, text: text.slice(0, from) + emoji + text.slice(caret), caret: from + emoji.length };
}

// emojiChoices are the emojis that fit, those used lately first, each by the name that fits.
export function emojiChoices(groups, query, lately = []) {
  const typed = query.toLowerCase();
  const late = (emoji) => (lately.indexOf(emoji) + 1 || Infinity);
  return findEmojis(groups || [], typed).map(([emoji, names]) => {
    const all = names.split(' ');
    return { id: emoji, text: emoji, name: all.find((name) => name === typed) || all.find((name) => name.startsWith(typed)) || all[0] };
  }).sort((a, b) => (late(a.id) === late(b.id) ? 0 : late(a.id) - late(b.id))).slice(0, ROWS);
}
