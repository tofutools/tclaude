// chat-tab-emoji-text.js -- an emoji in the text of a post, by its name: : and two letters
// have a list in the field (chat-tab-textarea.js), and a name that ends with another : is the
// emoji at once. A smiley such as :) becomes one as the writer goes on. The text has the
// emoji itself.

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

// smileysOn is chat.smileys.
export const smileysOn = signal(true);

// Not those that are often meant as text: 8) and B) in a list, :3, =).
const SMILEYS = { ':)': '🙂', ':-)': '🙂', ':D': '😄', ':-D': '😄', ';)': '😉', ';-)': '😉', ':(': '🙁', ':-(': '🙁', ':P': '😛', ':p': '😛', ':-P': '😛', ':-p': '😛', ':O': '😮', ':o': '😮', ':-O': '😮', ':-o': '😮',
  ":'(": '😢', ":'-(": '😢', ':|': '😐', ':-|': '😐', ':/': '😕', ':-/': '😕', '<3': '❤️', '</3': '💔', XD: '😆', xD: '😆', 'B-)': '😎' };

// smileyBefore is the smiley that ends at the caret, or before a full stop there, and stands
// alone: { from, end, smiley, emoji }, or null.
export function smileyBefore(text, caret) {
  const line = text.slice(text.lastIndexOf('\n', caret - 1) + 1, caret);
  const word = /(?:^|\s)(\S+)$/.exec(line)?.[1];
  if (!word || /^\s*\|/.test(line)) return null; // a table
  const smiley = Object.hasOwn(SMILEYS, word) ? word : word.endsWith('.') && Object.hasOwn(SMILEYS, word.slice(0, -1)) ? word.slice(0, -1) : '';
  if (!smiley || inCode(text, caret)) return null;
  const from = caret - word.length;
  return { from, end: from + smiley.length, smiley, emoji: SMILEYS[smiley] };
}

// createSmileys follows what is typed in one field. Only a smiley whose last sign was typed
// just before counts, so that what is pasted, or was taken back, stays text.
export function createSmileys() {
  let before = '';
  let ripe = null; // { from, end, emoji, at: the caret after it }
  return {
    // typed answers what to write now, { from, to, text }, or null.
    typed(text, caret) {
      const was = before;
      if (text === was) return null;
      before = text;
      const old = ripe;
      ripe = null;
      const size = text.length - was.length;
      if (!smileysOn.peek() || size < 1 || was !== text.slice(0, caret - size) + text.slice(caret)) return null;
      if (old && old.at === caret - size && /^\s/.test(text.slice(old.at, caret))) return { from: old.from, to: caret, text: old.emoji + text.slice(old.end, caret) };
      if (size === 1 && (caret === text.length || /\s/.test(text[caret]))) {
        const found = smileyBefore(text, caret);
        ripe = found && { ...found, at: caret };
      }
      return null;
    },
    // final is the text as it is sent: a smiley at its end has nothing after it.
    final: (text) => (ripe && smileysOn.peek() && text === before && !text.slice(ripe.at).trim() ? text.slice(0, ripe.from) + ripe.emoji + text.slice(ripe.end) : text),
  };
}
