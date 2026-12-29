// chat-spoiler-text.js -- what of a post is covered: ||words|| in a sentence, and all after a
// line "spoiler> title", up to "spoiler<" or the end. The rule is that of
// agentwire/chat_spoiler.go, which says it in full; testdata/chat_spoilers.json is for both.

const WORD = '(spoiler)';
const BEGINS = /^ {0,3}((?:> {0,3})*)spoiler>(?:[ \t]+([^\n]*?))?[ \t]*$/i;
const ENDS = /^ {0,3}(?:> {0,3})*spoiler<[ \t]*$/i;
const QUOTED = /^ {0,3}(?:> {0,3})*/;
const FENCE = /^[ \t]*(```+|~~~+)([^\n]*)$/;
const CONTAINER = /[ \t]*(?:(?:[-*+]|[0-9]{1,9}[.)])(?=[ \t])|>)/y;
const TABLE_ROW = /^\s*\|(?:[^|]|$)/;
const LETTER = /[\p{L}\p{N}]/u;
const SPACE = /\s/;

const quotes = (text) => text.split('>').length - 1;
const unquoted = (text, many) => (many ? text.split('\n').map((line) => line.replace(new RegExp(`^ {0,3}(?:> ?){${many}}`), '')).join('\n') : text);

const shown = ({ title }) => (title ? `Spoiler: ${title}` : WORD);

// fenceOf reads a line that begins or ends a block of code: [before, marks, rest], or []. Before the
// marks can be those of a list's item or a quote. It is read piece by piece: as one expression a long
// line of such marks would take for ever.
function fenceOf(text) {
  if (!text.includes('```') && !text.includes('~~~')) return [];
  let at = 0;
  for (;;) {
    CONTAINER.lastIndex = at;
    if (!CONTAINER.test(text)) break;
    at = CONTAINER.lastIndex;
  }
  const [, marks, rest] = FENCE.exec(text.slice(at)) || [];
  return marks ? [text.slice(0, at), marks, rest] : [];
}

// codeEnd is where the code ends that begins with the backticks at i, or where they end.
function codeEnd(line, i) {
  const ticks = /^`+/.exec(line.slice(i))[0].length;
  for (const run of line.slice(i + ticks).matchAll(/`+/g)) if (run[0].length === ticks) return i + ticks + run.index + ticks;
  return i + ticks;
}

function inLine(line, from) {
  const out = [];
  let begun = -1;
  for (let i = 0; i < line.length;) {
    if (line[i] === '\\' && i + 1 < line.length) { i += 1 + String.fromCodePoint(line.codePointAt(i + 1)).length; continue; }
    if (line[i] === '`') { i = codeEnd(line, i); continue; }
    if (!line.startsWith('||', i)) { i += 1; continue; }
    const end = i + /^\|+/.exec(line.slice(i))[0].length;
    const before = Array.from(line.slice(Math.max(0, i - 2), i)).at(-1) || '';
    const after = end < line.length ? String.fromCodePoint(line.codePointAt(end)) : '';
    if (end - i !== 2) begun = -1;
    else if (begun >= 0 && !SPACE.test(before) && !LETTER.test(after)) { out.push({ from: from + begun, to: from + end }); begun = -1; }
    else begun = after && !SPACE.test(after) && !LETTER.test(before) ? i : -1;
    i = end;
  }
  return out;
}

// spoilersOf finds the covered pieces of a text, in their order: { from, to } with the marks,
// and of a line that covers what follows { from, to, block, title, text }.
export function spoilersOf(body = '') {
  if (!body.includes('||') && !/spoiler>/i.test(body)) return [];
  const out = [];
  let open = null;
  let quoted = 0; // in so many quotes it began
  let fence = '';
  let within = false; // of an item or a quote, with which it ends
  let at = 0;
  const end = (to, textTo) => { open.to = to; open.text = unquoted(body.slice(Math.min(open.begins, textTo), textTo), quoted); open = null; };
  for (const line of body.split('\n')) {
    const from = at;
    at += line.length + 1;
    const text = line.replace(/\r+$/, '');
    if (open && quotes(QUOTED.exec(text)[0]) < quoted) { const to = body.slice(0, from).replace(/[\r\n]+$/, '').length; end(to, to); fence = ''; }
    if (within && text && !' \t>'.includes(text[0])) { fence = ''; within = false; }
    const [before, marks, rest] = fenceOf(text);
    if (marks && !fence && (marks[0] === '~' || !rest.includes('`'))) { fence = marks; within = !!before; continue; }
    if (marks && fence && !/[^ \t>]/.test(before) && marks[0] === fence[0] && marks.length >= fence.length && !rest.trim()) { fence = ''; within = false; continue; }
    if (fence) continue;
    if (open) {
      if (ENDS.test(text)) end(from + text.length, from);
      continue;
    }
    const begins = BEGINS.exec(text);
    if (begins) {
      quoted = quotes(begins[1]);
      open = { from, block: true, title: begins[2] || '', begins: at };
      out.push(open);
    } else if (!TABLE_ROW.test(text)) out.push(...inLine(text, from));
  }
  if (open) end(body.length, body.length);
  return out;
}

// withoutSpoilers is a text for where it is shown short, with nothing of what is covered.
export function withoutSpoilers(body = '') {
  let out = '';
  let at = 0;
  for (const one of spoilersOf(body)) { out += body.slice(at, one.from) + shown(one); at = one.to; }
  return out + body.slice(at);
}

// coversFiles: a line that covers what follows covers the post's files too.
export const coversFiles = (body) => spoilersOf(body).some(({ block }) => block);

// COVER_FROM and COVER_TO stand for the marks in what the Markdown parser gets
// (markdown-document.js): characters that no text has a use for, and that end an address.
export const COVER_FROM = '\u0001';
export const COVER_TO = '\u0002';

// spoilerParts splits a post into runs of text and what is covered between them:
// { text } with the marks of covered words for the parser, or { title, text }.
export function spoilerParts(body = '') {
  const clean = body.replace(/[\u0001\u0002]/g, ' ');
  const parts = [];
  let text = '';
  let at = 0;
  for (const one of spoilersOf(clean)) {
    text += clean.slice(at, one.from);
    at = one.to;
    if (!one.block) { text += COVER_FROM + clean.slice(one.from + 2, one.to - 2) + COVER_TO; continue; }
    if (text.trim()) parts.push({ text });
    parts.push({ title: one.title, text: one.text, block: true });
    text = '';
  }
  text += clean.slice(at);
  if (text.trim() || !parts.length) parts.push({ text });
  return parts;
}
