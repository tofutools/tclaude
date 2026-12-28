// chat-tab-lines.js -- the lines of a post that is being written, and what the keys do in
// its blocks of code, lists and quotes. The text stays Markdown; the field
// (chat-tab-editor.js) hides the signs at the beginning of a line and draws what they mean.
//
// What a key does takes the text and the cursor in it, and answers { text, at }, or null
// where the key does what it does in every text.

const FENCE = /^(`{3,}|~{3,})([^`]*)$/;
// One that is indented is code in the post too, but gets no box.
const INDENTED = /^ {1,3}(`{3,}|~{3,})([^`]*)$/;
const ITEM = /^( *)([-*+]|\d{1,9}[.)])( +)(\[[ xX]\] )?/;
const QUOTE = /^ {0,3}> ?/;
// A line that no paragraph goes on after, or in.
const ALONE = /^\s*(#{1,6}( |$)|`{3}|~{3}|([-*_])( *\3){2,} *$|$)/;
// A sign that is only a sign: Ctrl+Z right after a list began puts the \ there.
const ESCAPED = /^( *(?:\d{1,9})?)\\(?=[-*+.)] )/;
const spaces = (n) => ' '.repeat(Math.max(0, n));
const leadOf = (raw) => /^ */.exec(raw)[0].length;

const closes = (raw, marks) => {
  const [, its] = /^ {0,3}(`{3,}|~{3,})\s*$/.exec(raw) || [];
  return !!its && its[0] === marks[0] && its.length >= marks.length;
};

// readLines says what each line is. kind:
//   fence, code, end    a block of code, which has an end and a line in it
//   opening, open       one without: its first line, and the rest
//   item, more          an item of a list, and a further line of it (depth, inner: the
//                       column of its words, code: in a block that is in the item)
//   quote
//   gap                 the empty line that ends a list or a quote for Markdown
//   text, blank
// start is how much at its beginning is a sign, and not words.
export function readLines(text) {
  const raws = text.split('\n');
  const lines = [];
  let from = 0;
  let stack = []; // the items that a line can belong to
  let inner = null; // the marks of a block in an item
  const put = (kind, more = {}) => {
    const raw = raws[lines.length];
    lines.push({ kind, raw, from, to: from + raw.length, start: 0, ...more });
    from += raw.length + 1;
  };
  while (lines.length < raws.length) {
    const at = lines.length;
    const raw = raws[at];
    const [, marks, info] = FENCE.exec(raw) || [];
    if (marks) {
      stack = [];
      inner = null;
      const end = raws.findIndex((one, index) => index > at && closes(one, marks));
      if (end > at + 1) {
        const box = at;
        put('fence', { marks, info, box, end });
        while (lines.length < end) put('code', { box, end });
        put('end', { box, end });
      } else {
        put('opening', { marks, info });
        while (lines.length < (end < 0 ? raws.length : end + 1)) put('open');
      }
      continue;
    }
    const lead = leadOf(raw);
    const [, loose, its] = (!stack.length || lead < stack[0].inner) && INDENTED.exec(raw) || [];
    if (loose) {
      stack = [];
      inner = null;
      const end = raws.findIndex((one, index) => index > at && closes(one, loose));
      if (end < 0) put('opening', { marks: loose, info: its });
      while (lines.length < (end < 0 ? raws.length : end + 1)) put('open');
      continue;
    }
    const above = lines[at - 1];
    const listed = above?.kind === 'item' || above?.kind === 'more';
    if (inner && raw.trim() && lead < stack.at(-1).inner) inner = null;
    if (inner) {
      const top = stack.at(-1);
      put('more', { depth: stack.length - 1, inner: top.inner, start: Math.min(lead, top.inner), code: true });
      if (closes(raw.slice(top.inner), inner)) inner = null;
      continue;
    }
    if (!raw.trim()) {
      // One that begins under the words of its item belongs to it.
      if (listed && lead >= stack.at(-1).inner) put('more', { depth: stack.length - 1, inner: stack.at(-1).inner, start: stack.at(-1).inner });
      else put('blank');
      continue;
    }
    const item = ITEM.exec(raw);
    if (item) {
      const [head, , sign, gap, task = ''] = item;
      const left = stack.filter((one) => lead >= one.inner);
      const ordered = /^\d/.test(sign);
      // Markdown takes no other number for the beginning of a list in a paragraph.
      const begins = lead - (left.at(-1)?.inner || 0) <= 3 && !(ordered && !stack.length && above?.kind === 'text' && parseInt(sign, 10) !== 1);
      if (begins) {
        stack = [...left, { inner: lead + sign.length + gap.length }];
        put('item', { lead, sign, gap, task, ordered, depth: stack.length - 1, inner: stack.at(-1).inner, start: head.length });
        [, inner = null] = /^(`{3,}|~{3,})[^`]*$/.exec(raw.slice(head.length)) || [];
        continue;
      }
    }
    if (QUOTE.test(raw)) {
      stack = [];
      put('quote', { start: QUOTE.exec(raw)[0].length });
      continue;
    }
    if (stack.length && (listed || lead >= stack[0].inner)) {
      const left = stack.filter((one) => lead >= one.inner);
      // Without its spaces a line right after an item is of that item all the same.
      stack = left.length ? left : stack;
      put('more', { depth: stack.length - 1, inner: stack.at(-1).inner, start: Math.min(lead, stack.at(-1).inner) });
      [, inner = null] = /^(`{3,}|~{3,})[^`]*$/.exec(raw.slice(stack.at(-1).inner)) || [];
      continue;
    }
    stack = [];
    // Without its sign a line right after a quote is of the quote all the same.
    if (above?.kind === 'quote' && !ALONE.test(above.raw.slice(above.start)) && !ALONE.test(raw)) { put('quote'); continue; }
    const escaped = ESCAPED.exec(raw);
    put('text', escaped ? { escaped: escaped[1].length } : {});
  }
  lines.forEach((line, at) => {
    const next = lines[at + 1];
    if (line.kind !== 'blank' || !next || !['item', 'more', 'quote'].includes(lines[at - 1]?.kind)) return;
    if (next.kind !== 'item' && next.kind !== 'more' && next.kind !== 'quote') line.kind = 'gap';
  });
  return lines;
}

// withoutLastItems leaves out the empty items at the end of a text: one began a list and
// thought better of it. Under a line of text Markdown would make a heading of that line.
export function withoutLastItems(text) {
  let left = text;
  for (;;) {
    const last = left.slice(left.lastIndexOf('\n') + 1);
    if (last.trim() && !(ITEM.test(last) && !last.replace(ITEM, '').trim())) return left;
    if (last.trim() && readLines(left).at(-1).kind !== 'item') return left;
    if (!left) return left;
    left = left.slice(0, Math.max(0, left.length - last.length - 1));
  }
}

// rowOf is the number of the line that a place is in.
export function rowOf(lines, at) {
  let low = 0;
  for (let high = lines.length - 1; low < high;) {
    const middle = (low + high + 1) >> 1;
    if (lines[middle].from <= at) low = middle; else high = middle - 1;
  }
  return low;
}

const inList = (line) => line?.kind === 'item' || line?.kind === 'more';
const raw = ({ raw: its }) => its;
// done is the answer: the lines, and the cursor by line and column.
const done = (rows, row, col) => ({ text: rows.join('\n'), at: rows.slice(0, row).reduce((sum, one) => sum + one.length + 1, 0) + Math.max(0, Math.min(col, rows[row].length)) });

// relist puts the list around a line right: its numbers count, and what is under an item
// begins under its words.
function relist(rows, row, col) {
  const lines = readLines(rows.join('\n'));
  if (!inList(lines[row])) return done(rows, row, col);
  const its = (at) => inList(lines[at]) || (lines[at]?.kind === 'blank' && inList(lines[at + 1]) && inList(lines[at - 1]));
  let first = row;
  while (its(first - 1)) first -= 1;
  let last = row;
  while (its(last + 1)) last += 1;
  const open = []; // by depth: the item that was there last, as it is now
  let caret = col;
  for (let at = first; at <= last; at += 1) {
    const line = lines[at];
    if (line.kind === 'blank') continue;
    let head;
    if (line.kind === 'item') {
      const before = open[line.depth];
      const lead = before ? before.lead : line.depth ? open[line.depth - 1]?.inner ?? line.lead : line.lead;
      const number = before?.ordered && line.ordered ? before.number + 1 : line.depth ? 1 : parseInt(line.sign, 10);
      const sign = line.ordered ? `${number}${line.sign.at(-1)}` : line.sign;
      open.length = line.depth;
      open[line.depth] = { lead, number, ordered: line.ordered, inner: lead + sign.length + line.gap.length };
      head = spaces(lead) + sign + line.gap + line.task;
    } else head = spaces(open[line.depth]?.inner ?? line.start);
    if (at === row) caret = Math.max(head.length, col + head.length - line.start);
    rows[at] = head + line.raw.slice(line.start);
  }
  return done(rows, row, caret);
}

// ownerOf is the item that a line belongs to.
function ownerOf(lines, row) {
  let at = row;
  while (lines[at].kind !== 'item' || lines[at].depth > lines[row].depth) at -= 1;
  return at;
}
const words = (line) => line.raw.slice(line.start);

// plain makes a line one without a sign. After a list or a quote Markdown needs an empty
// line between.
function plain(rows, lines, row, text, col = 0) {
  rows[row] = text;
  const gap = inList(lines[row - 1]) || lines[row - 1]?.kind === 'quote';
  if (gap) rows.splice(row, 0, '');
  return done(rows, row + (gap ? 1 : 0), col);
}

// out is what becomes of an empty item: a level up, or no item any more.
function out(rows, lines, row) {
  const line = lines[row];
  if (!line.depth) return plain(rows, lines, row, '');
  let parent = row;
  while (lines[parent].kind !== 'item' || lines[parent].depth >= line.depth) parent -= 1;
  const { lead, sign, gap } = lines[parent];
  rows[row] = spaces(lead) + sign + gap + line.task;
  return relist(rows, row, rows[row].length);
}

// below is the line after a block, which it gets when there is none, or another block.
const below = (rows, row) => { if (row === rows.length || FENCE.test(rows[row])) rows.splice(row, 0, ''); return done(rows, row, 0); };

// cut takes a part of the text away. A block of code that loses one of its ends loses the
// other too.
export function cut(text, from, to) {
  const lines = readLines(text);
  let [low, high] = [from, to];
  const gone = [];
  for (const line of lines) {
    if (line.kind !== 'fence') continue;
    const end = lines[line.end];
    const hit = (one) => low <= one.to && high >= one.from && !(high === one.from && one === line) && !(low === one.to && one === end) && low < high;
    const [top, bottom] = [hit(line), hit(end)];
    if (top) { low = Math.min(low, Math.max(low, line.from)); high = Math.max(high, line.to); }
    if (bottom) high = Math.max(high, end.to);
    if (bottom && low > end.from) low = end.from;
    if (top !== bottom) gone.push(top ? end : line);
  }
  let left = text;
  let at = low;
  const ranges = [{ from: low, to: high }, ...gone.map((line) => (line.to < text.length ? { from: line.from, to: line.to + 1 } : { from: Math.max(0, line.from - 1), to: line.to }))];
  for (const range of ranges.sort((a, b) => b.from - a.from)) {
    left = left.slice(0, range.from) + left.slice(range.to);
    if (range.from < low) at -= range.to - range.from;
  }
  return { text: left, at };
}

// keep makes the ends of a block longer when a change in it (answer) made a line that would
// close it. row is a line of code in lines, which are those before.
export function keep(lines, row, answer) {
  const { box, end } = lines[row];
  const { marks, info } = lines[box];
  const rows = answer.text.split('\n');
  const last = end + rows.length - lines.length;
  const wide = widen(answer.text, box, rows.slice(box + 1, last));
  if (wide === marks) return answer;
  rows[box] = wide + info;
  rows[last] = wide;
  return { text: rows.join('\n'), at: answer.at + wide.length - marks.length };
}

// settle is the answer with the cursor where one can write: not in a sign that is not shown.
export function settle({ text, at }) {
  const lines = readLines(text);
  const row = rowOf(lines, at);
  const { kind, from, start } = lines[row];
  if (kind === 'end') return settle(below(lines.map(raw), row + 1));
  if (kind === 'fence') return { text, at: lines[row + 1].from };
  return { text, at: Math.max(at, from + start) };
}

const withCut = (key) => (text, from, to = from) => {
  if (from === to) return key(text, from);
  const less = cut(text, from, to);
  return key(less.text, less.at) || null;
};

function newLine(rows, row, col) {
  const its = rows[row];
  const indent = spaces(Math.min(leadOf(its), col));
  rows.splice(row, 1, its.slice(0, col), indent + its.slice(col));
  return done(rows, row + 1, indent.length);
}

// enter: a new line of code (where Enter sends, codeDone comes first), a new item, more of a
// quote; or the end of each when there is nothing in it. null: it sends.
export const enter = withCut((text, at) => {
  const lines = readLines(text);
  const rows = lines.map(raw);
  const row = rowOf(lines, at);
  const line = lines[row];
  const col = at - line.from;
  if (line.kind === 'code') {
    if (row === line.end - 1 && !line.raw && lines[row - 1].kind === 'code' && !lines[row - 1].raw) {
      const less = Math.min(2, line.end - line.box - 2);
      rows.splice(row - less + 1, less);
      return below(rows, line.end - less + 1);
    }
    return keep(lines, row, newLine(rows, row, col));
  }
  if (line.kind === 'opening' && col === line.raw.length) {
    rows.splice(row + 1, 0, '', line.marks);
    return done(rows, row + 1, 0);
  }
  if (line.kind === 'opening' || line.kind === 'open' || line.code) return newLine(rows, row, col);
  if (inList(line)) {
    if (line.kind === 'item' && !words(line).trim()) return out(rows, lines, row);
    const { lead, sign, gap, task } = lines[ownerOf(lines, row)];
    const cutAt = Math.max(col, line.start);
    const head = spaces(lead) + sign + gap + (task && '[ ] ');
    rows.splice(row, 1, line.raw.slice(0, cutAt), head + line.raw.slice(cutAt).trimStart());
    return relist(rows, row + 1, head.length);
  }
  if (line.kind === 'quote') {
    if (!words(line).trim()) return plain(rows, lines, row, '');
    rows.splice(row, 1, line.raw.slice(0, col), `> ${line.raw.slice(Math.max(col, line.start))}`);
    return done(rows, row + 1, 2);
  }
  return null;
});

// codeDone is the text to send when Enter sends from a block of code: without the empty
// lines at the block's end. '' has nothing to send, and null is not in a block.
export function codeDone(text, at) {
  const lines = readLines(text);
  const line = lines[rowOf(lines, at)];
  if (line.kind !== 'code') return line.kind === 'open' || line.code ? text : null;
  const empty = (one) => !one.raw.trim();
  if (lines.every((one) => ['fence', 'end'].includes(one.kind) || empty(one))) return '';
  let last = line.end - 1;
  while (last > line.box + 1 && empty(lines[last])) last -= 1;
  return [...lines.slice(0, last + 1), ...lines.slice(line.end)].map(raw).join('\n');
}

// lineBreak (Shift+Enter) stays in the item, and in the block of code.
export const lineBreak = withCut((text, at) => {
  const lines = readLines(text);
  const row = rowOf(lines, at);
  const line = lines[row];
  if (line.kind === 'code') return keep(lines, row, newLine(lines.map(raw), row, at - line.from));
  if (!inList(line) || line.code) {
    if (['open', 'opening', 'quote'].includes(line.kind) || line.code) return enter(text, at);
    return { text: `${text.slice(0, at)}\n${text.slice(at)}`, at: at + 1 };
  }
  const rows = lines.map(raw);
  const col = Math.max(at - line.from, line.start);
  rows.splice(row, 1, line.raw.slice(0, col), spaces(line.inner) + line.raw.slice(col).trimStart());
  return done(rows, row + 1, line.inner);
});

// backspace at the beginning of a line's words takes its sign away.
export function backspace(text, at) {
  const lines = readLines(text);
  const rows = lines.map(raw);
  const row = rowOf(lines, at);
  const line = lines[row];
  const above = lines[row - 1];
  if (at - line.from > line.start) return null;
  if (line.kind === 'item') return words(line).trim() ? plain(rows, lines, row, words(line)) : out(rows, lines, row);
  if (line.kind === 'quote') return plain(rows, lines, row, words(line));
  if (line.kind === 'more' && line.start && above) {
    rows.splice(row - 1, 2, above.raw + words(line));
    return done(rows, row - 1, above.raw.length);
  }
  if (line.kind === 'code' && above.kind === 'fence') {
    rows.splice(line.end, 1);
    rows.splice(line.box, 1);
    return done(rows, line.box, 0);
  }
  if (above?.kind === 'gap') {
    const back = lines[row - 2].raw;
    rows.splice(row - 2, 3, back + line.raw);
    return relist(rows, row - 2, back.length);
  }
  if (above?.kind === 'end') {
    if (!line.raw) rows.splice(row, 1);
    return done(rows, row - 2, lines[row - 2].raw.length);
  }
  return null;
}

// remove (Delete) at the end of a line takes the next one's sign with it.
export function remove(text, at) {
  const lines = readLines(text);
  const row = rowOf(lines, at);
  const line = lines[row];
  if (at !== line.to || row === lines.length - 1) return null;
  const rows = lines.map(raw);
  const next = lines[row + 1];
  if (next.kind === 'end') return { text, at };
  if (next.kind === 'fence') {
    if (!line.raw) rows.splice(row, 1);
    return done(rows, row + (line.raw ? 2 : 1), 0);
  }
  if (next.kind === 'gap' && lines[row + 2].kind === 'fence') return { text, at: lines[row + 3].from };
  if (next.kind === 'gap') {
    rows.splice(row, 3, line.raw + words(lines[row + 2]));
    return relist(rows, row, line.raw.length);
  }
  if (!next.start) return null;
  rows.splice(row, 2, line.raw + words(next));
  return relist(rows, row, line.raw.length);
}

// tab moves an item with all that is under it a level down, or up. In code it is two spaces.
// null: it leaves the field.
export function tab(text, at, up = false) {
  const lines = readLines(text);
  const rows = lines.map(raw);
  const row = rowOf(lines, at);
  const line = lines[row];
  const col = at - line.from;
  if (line.kind === 'code' || line.kind === 'open' || line.code) {
    const base = line.start;
    const kept = (answer) => (line.kind === 'code' ? keep(lines, row, answer) : answer);
    if (!up) { rows[row] = `${line.raw.slice(0, col)}  ${line.raw.slice(col)}`; return kept(done(rows, row, col + 2)); }
    const less = Math.min(2, leadOf(line.raw.slice(base)));
    rows[row] = line.raw.slice(0, base) + line.raw.slice(base + less);
    return kept(done(rows, row, Math.max(base, col - less)));
  }
  if (!inList(line)) return null;
  const from = ownerOf(lines, row);
  const { depth, lead, ordered, sign } = lines[from];
  if (up && !depth) return null;
  let beside = from - 1;
  while (beside >= 0 && (lines[beside].kind !== 'item' || lines[beside].depth >= depth + (up ? 0 : 1))) beside -= inList(lines[beside]) || lines[beside].kind === 'blank' ? 1 : beside + 1;
  if (beside < 0 || (!up && lines[beside].depth !== depth)) return { text, at };
  const by = (up ? lines[beside].lead : lines[beside].inner) - lead;
  let last = from;
  while (inList(lines[last + 1]) && (lines[last + 1].depth > depth || (lines[last + 1].kind === 'more' && lines[last + 1].depth === depth))) last += 1;
  let moved = col;
  // Only spaces go: a line can begin further left than its item.
  const shift = (index, n) => {
    const real = Math.max(n, -leadOf(rows[index]));
    rows[index] = real > 0 ? spaces(real) + rows[index] : rows[index].slice(-real);
    if (index === row) moved += real;
  };
  for (let index = from; index <= last; index += 1) shift(index, by);
  if (!up && ordered) {
    const first = `1${sign.at(-1)}`;
    rows[from] = rows[from].replace(sign, first);
    if (row === from) moved += first.length - sign.length;
    // What is under it begins further left then: as much as its number is shorter.
    for (let index = from + 1; index <= last; index += 1) shift(index, first.length - sign.length);
  }
  return relist(rows, row, moved);
}

// opens says whether a ` typed at `at` opens a block: the third one, alone in its line. Some
// keyboards give two at once.
export function opens(text, at, ticks = '`') {
  const lines = readLines(text);
  const line = lines[rowOf(lines, at)];
  return line.kind === 'text' && line.raw + ticks === '```' && at === line.to;
}

// closeBox is what a ` typed at `at` does when it is the third at the end of a line of code:
// the block ends there, and what stood after it goes on below as text.
export function closeBox(text, at) {
  const lines = readLines(text);
  const rows = lines.map(raw);
  const row = rowOf(lines, at);
  const line = lines[row];
  if (line.kind !== 'code' || at !== line.to || !line.raw.endsWith('``')) return null;
  const before = line.raw.slice(0, -2);
  const code = [...rows.slice(line.box + 1, row), ...(before.trim() ? [before] : [])];
  const rest = rows.slice(row + 1, line.end);
  rows.splice(line.box + 1, line.end - line.box, ...(code.length ? code : ['']), rows[line.end], ...rest);
  const next = line.box + 1 + Math.max(1, code.length) + 1;
  return below(rows, next);
}

// widen makes the ends of a block longer than any that was pasted into it, so that nothing
// in it closes it. lines are those before, and box the line where it began.
export function widen(text, box, code) {
  const longest = code.reduce((most, one) => Math.max(most, /^ {0,3}(`{3,}|~{3,})\s*$/.exec(one)?.[1].length || 0), 0);
  const marks = /^[`~]+/.exec(text.split('\n')[box])[0];
  return longest >= marks.length ? marks[0].repeat(longest + 1) : marks;
}

// escape makes the sign of a list that was just typed only a sign.
export function escape(text, at) {
  const lines = readLines(text);
  const line = lines[rowOf(lines, at)];
  if (line.kind !== 'item') return null;
  const cutAt = line.from + line.lead + line.sign.length - 1;
  return { text: `${text.slice(0, cutAt)}\\${text.slice(cutAt)}`, at: at + 1 };
}

// place is where the cursor goes that was put at `at`: never in a sign that is not shown.
// old is where it was, or null when somebody clicked.
export function place(lines, at, old = null) {
  const row = rowOf(lines, at);
  const line = lines[row];
  const back = old !== null && at < old;
  const endOf = (one) => { let index = one; while (index >= 0 && ['gap', 'fence', 'end'].includes(lines[index].kind)) index -= 1; return index < 0 ? null : lines[index].to; };
  const beginOf = (one) => (lines[one] ? lines[one].from + lines[one].start : null);
  if (line.kind === 'gap') return back ? endOf(row - 1) : place(lines, lines[row + 1].from, old);
  if (line.kind === 'fence') return (back ? endOf(row - 1) : null) ?? beginOf(row + 1);
  if (line.kind === 'end') return (old === null || back ? null : lines[row + 1]?.kind === 'fence' ? beginOf(row + 2) : beginOf(row + 1)) ?? lines[row - 1].to;
  return Math.max(at, line.from + line.start);
}

// before is where the cursor goes from the beginning of a line's words to the left.
export function before(lines, at) {
  const row = rowOf(lines, at);
  if (!row || at !== lines[row].from + lines[row].start) return null;
  return place(lines, lines[row].from - 1, at);
}
