// chat-tab-editor.js -- the chat's text field when it draws what is written: a block of code
// is a box, a list has its bullets, bold is bold. The text stays Markdown, exactly as it is
// sent. The library is the Markdown editor's (markdown-codemirror.js), loaded with the first
// field; until then, and when it does not come, the field is a plain one.
//
// What the keys do in blocks and lists is in chat-tab-lines.js. Here is what is drawn, and
// how the two and the browser meet.
// dashboard-imperative-boundary: text-editor

import { signal } from '@preact/signals';
import { backspace, before, closeBox, codeDone, cut, enter, escape, keep, lineBreak, opens, place, readLines, remove, rowOf, settle, tab } from './chat-tab-lines.js';
import { canHostCodeMirror, loadCodeMirror } from './markdown-codemirror.js';

// richOnPhone is chat.format_on_phone: the phone has the plain field otherwise.
export const richOnPhone = signal(false);

let library = null;
let kit = null; // what is made of it, once for all fields
export const readyEditor = () => library;
// A document without a selection (a test's) keeps the plain field.
export async function loadEditor() {
  if (!canHostCodeMirror(globalThis.document.body)) throw new Error('this document has no selection');
  library = await loadCodeMirror();
}

const mod = (event) => event.ctrlKey || event.metaKey;
// A word that is one of these, alone in a block that was just opened, names its language. Another
// one is code, and Enter sends it.
const LANGUAGES = /^(js|jsx|ts|tsx|javascript|typescript|go|golang|py|python|rb|ruby|rs|rust|c|cpp|cs|csharp|java|kotlin|swift|php|sh|bash|zsh|fish|shell|console|sql|json|jsonc|yaml|yml|toml|ini|xml|html|css|scss|md|markdown|diff|patch|dockerfile|text|txt|plaintext|log|csv|http|mermaid|graphql|proto|protobuf|lua|perl|r|scala|groovy|elixir|erlang|haskell|clojure|ocaml|dart|zig|nix|hcl|terraform|tf|makefile|cmake|powershell|ps1|vue|svelte|sass|less|svg|latex|tex|vim|awk)$/i;

// changeOf is the smallest one change between two texts, so that the cursor's
// neighbourhood is all that is drawn again.
export function changeOf(from, to) {
  let start = 0;
  const most = Math.min(from.length, to.length);
  while (start < most && from[start] === to[start]) start += 1;
  let end = 0;
  while (end < most - start && from[from.length - 1 - end] === to[to.length - 1 - end]) end += 1;
  return { from: start, to: from.length - end, insert: to.slice(start, to.length - end) };
}

function makeKit(cm) {
  const { Annotation, Decoration, EditorView, StateEffect, StateField, WidgetType, ensureSyntaxTree, isolateHistory, syntaxTree } = cm;
  const own = Annotation.define(); // a change that is right as it is
  const again = StateEffect.define(); // other names are known

  const element = (tag, name, more = {}) => Object.assign(globalThis.document.createElement(tag), { className: name, ...more });

  class Head extends WidgetType {
    constructor(info) { super(); this.info = info; }
    eq(other) { return other.info === this.info; }
    toDOM(view) {
      const head = element('div', 'chat-ed-head');
      const input = element('input', 'chat-ed-language', { type: 'text', value: this.info, placeholder: 'language', tabIndex: -1, autocomplete: 'off', spellcheck: false, name: 'chat-code-language' });
      input.setAttribute('aria-label', 'Language of the code');
      const line = () => view.state.doc.lineAt(view.posAtDOM(head));
      input.addEventListener('input', () => {
        const { from, to, text } = line();
        view.dispatch({ changes: { from: from + /^[`~]*/.exec(text)[0].length, to, insert: input.value.replace(/[`~\s]/g, '') }, annotations: own.of(true), userEvent: 'input' });
      });
      input.addEventListener('keydown', (event) => {
        if (event.isComposing || !(['Enter', 'ArrowDown', 'Escape'].includes(event.key) || (event.key === 'Tab' && !event.shiftKey))) return;
        event.preventDefault();
        event.stopPropagation();
        const { to } = line();
        view.focus();
        view.dispatch({ selection: { anchor: to + 1 } });
      });
      head.append(input);
      return head;
    }
    updateDOM(dom) {
      const input = dom.querySelector('input');
      if (input.value !== this.info) input.value = this.info;
      return true;
    }
    ignoreEvent() { return true; }
  }
  class Foot extends WidgetType {
    eq() { return true; }
    toDOM() {
      const foot = element('div', 'chat-ed-foot');
      foot.append(element('div', 'chat-ed-edge'));
      return foot;
    }
  }
  const BULLETS = ['•', '◦', '▪'];
  class Bullet extends WidgetType {
    constructor(text, task) { super(); this.text = text; this.task = task; }
    eq(other) { return other.text === this.text && other.task === this.task; }
    toDOM() {
      const bullet = element('span', 'chat-ed-bullet', { textContent: this.text });
      if (!this.task) return bullet;
      const all = element('span', 'chat-ed-task');
      all.append(bullet, element('span', 'chat-ed-check', { textContent: this.task === '[ ] ' ? '☐' : '☑' }));
      return all;
    }
  }

  const hide = Decoration.replace({});
  const marks = Object.fromEntries(['strong', 'em', 'strike', 'mono', 'dim', 'link', 'heading'].map((name) => [name, Decoration.mark({ class: `chat-ed-${name}` })]));
  const STYLES = { StrongEmphasis: 'strong', Emphasis: 'em', Strikethrough: 'strike', Link: 'link', EmphasisMark: 'dim', StrikethroughMark: 'dim', HeaderMark: 'dim', LinkMark: 'dim', TableDelimiter: 'dim' };
  const boxed = new Map();
  const lineStyle = (name, depth = 0) => {
    const key = `${name} ${depth}`;
    if (!boxed.has(key)) boxed.set(key, Decoration.line({ class: name, attributes: { ...(depth ? { style: `--depth:${depth}` } : {}), ...(/code/.test(name) ? { spellcheck: 'false' } : {}) } }));
    return boxed.get(key);
  };

  function draw(state, namesIn) {
    const text = state.doc.toString();
    const lines = readLines(text);
    const all = [];
    const hidden = [];
    const put = (what, from, to) => all.push(what.range(from, to));
    const conceal = (what, from, to) => { const range = what.range(from, to); all.push(range); hidden.push(range); };
    for (const line of lines) {
      const { kind, from, to, start } = line;
      if (kind === 'fence') conceal(Decoration.replace({ widget: new Head(line.info.trim()), block: true }), from, to);
      else if (kind === 'end') conceal(Decoration.replace({ widget: new Foot(), block: true }), from, to);
      else if (kind === 'code') put(lineStyle('chat-ed-code'), from);
      else if (kind === 'opening' || kind === 'open') put(lineStyle('chat-ed-open chat-ed-codeline'), from);
      else if (kind === 'gap') put(lineStyle('chat-ed-gap'), from);
      else if (kind === 'quote') { put(lineStyle('chat-ed-quote'), from); if (start) conceal(hide, from, from + start); }
      else if (kind === 'item') {
        put(lineStyle('chat-ed-item', line.depth), from);
        conceal(Decoration.replace({ widget: new Bullet(line.ordered ? line.sign : BULLETS[line.depth % 3], line.task.toLowerCase()) }), from, from + start);
      } else if (kind === 'more') {
        put(lineStyle(`chat-ed-item${line.code ? ' chat-ed-codeline' : ''}`, line.depth), from);
        if (start) conceal(hide, from, from + start);
      } else if (line.escaped !== undefined) conceal(hide, from + line.escaped, from + line.escaped + 1);
    }
    const quiet = []; // where no name is looked for
    const words = (from) => { const line = lines[rowOf(lines, from)]; return !line.code && ['text', 'item', 'more', 'quote'].includes(line.kind) ? line : null; };
    (ensureSyntaxTree(state, state.doc.length, 20) || syntaxTree(state)).iterate({ enter({ name, from, to, node }) {
      if (name === 'FencedCode' || name === 'CodeBlock') return false;
      if (!STYLES[name] && name !== 'InlineCode' && name !== 'URL' && !name.startsWith('ATXHeading')) return undefined;
      if (from === to || !words(from)) return undefined;
      if (name === 'InlineCode') {
        const [first, last] = [node.firstChild, node.lastChild];
        if (first && last && first.to < last.from) {
          put(marks.mono, first.to, last.from);
          conceal(hide, first.from, first.to);
          conceal(hide, last.from, last.to);
        }
        quiet.push([from, to]);
        return false;
      }
      // No line through its own signs.
      if (name === 'Strikethrough' && node.firstChild && node.firstChild.to < node.lastChild.from) { put(marks.strike, node.firstChild.to, node.lastChild.from); return undefined; }
      if (name === 'URL') { put(node.parent?.name === 'Link' ? marks.dim : marks.link, from, to); quiet.push([from, to]); } else put(name.startsWith('ATX') ? marks.heading : marks[STYLES[name]], from, to);
      return undefined;
    } });
    for (const line of lines) {
      if (!words(line.from) || !/[@#_]/.test(line.raw)) continue;
      for (const { from, to, look } of namesIn(line.raw, !text.slice(0, line.from).trim())) {
        if (!quiet.some(([low, high]) => line.from + from < high && line.from + to > low)) put(Decoration.mark({ class: look }), line.from + from, line.from + to);
      }
    }
    return { text, lines, quiet, all: Decoration.set(all, true), hidden: Decoration.set(hidden, true) };
  }

  return { EditorView, StateField, again, draw, isolateHistory, own, syntaxTree };
}

// mountEditor builds a field in parent and answers something that ChatTextarea can use as it
// uses a textarea: value, selectionStart, selectionEnd, setSelectionRange and focus; and
// edit(text, at) and paste(text) for changes that Ctrl+Z takes back.
//   on() gives what is wanted now: { onKeyDown, onPaste, onInput, onLook, onBlur, onSubmit(text, where it is not all that is written), sends, readOnly, attrs, namesIn(line, whether it is the first) }
export function mountEditor(parent, { doc, selection = null, placeholder = '', on }) {
  const cm = library;
  kit ||= makeKit(cm);
  const { EditorView, EditorState, Prec, keymap } = cm;
  const { again, draw, isolateHistory, own } = kit;
  const clean = (text) => text.replace(/\r\n?/g, '\n');
  let reported = clean(doc);
  let updating = false;
  let gone = false;
  let listed = null; // the document right after a list began
  let fresh = false; // a block was just opened
  const shape = kit.StateField.define({
    create: (state) => draw(state, on().namesIn),
    update: (value, tr) => (tr.docChanged || tr.effects.some((effect) => effect.is(again)) || kit.syntaxTree(tr.startState) !== kit.syntaxTree(tr.state) ? draw(tr.state, on().namesIn) : value),
    provide: (field) => [EditorView.decorations.from(field, (value) => value.all), EditorView.atomicRanges.of((view) => view.state.field(field).hidden)],
  });
  const spec = (from, { text, at }, { alone = false, userEvent = 'input' } = {}) => ({
    ...(text === from ? {} : { changes: changeOf(from, text) }), selection: { anchor: at }, scrollIntoView: true, userEvent,
    annotations: [own.of(true), ...(alone ? [isolateHistory.of('full')] : [])],
  });

  // What the browser or a paste does to the text is put right where it would break a block.
  const filter = EditorState.transactionFilter.of((tr) => {
    if (tr.annotation(own)) return tr;
    const { text, lines } = tr.startState.field(shape);
    if (!tr.docChanged) {
      const { main } = tr.newSelection;
      if (!tr.selection || !main.empty) return tr;
      const at = place(lines, main.head, tr.isUserEvent('select.pointer') ? null : tr.startState.selection.main.head);
      return at === main.head ? tr : [tr, { selection: { anchor: at }, sequential: true }];
    }
    if (!['input', 'delete', 'move'].some((event) => tr.isUserEvent(event))) return tr;
    const changes = [];
    tr.changes.iterChanges((from, to, _from, _to, inserted) => changes.push({ from, to, insert: inserted.toString() }));
    if (changes.length !== 1) return tr;
    const [{ from, to, insert }] = changes;
    if (/^`+$/.test(insert) && from === to) {
      // Not while a key puts it together: composed does it then.
      if (tr.isUserEvent('input.type.compose') || opens(text, from, insert)) return tr;
      const closed = insert === '`' && closeBox(text, from);
      if (closed) return spec(text, closed, { alone: true });
    }
    const less = from < to ? cut(text, from, to) : { text, at: from };
    let answer = { text: less.text.slice(0, less.at) + insert + less.text.slice(less.at), at: less.at + insert.length };
    const row = rowOf(lines, from);
    if (lines[row].kind === 'code' && to <= lines[lines[row].end - 1].to) answer = keep(lines, row, answer);
    answer = settle(answer);
    if (answer.at === from + insert.length && answer.text === text.slice(0, from) + insert + text.slice(to)) return tr;
    return spec(text, answer, { userEvent: tr.isUserEvent('delete') ? 'delete' : 'input' });
  });

  const now = (view) => ({ ...view.state.field(shape), main: view.state.selection.main });
  const apply = (view, answer, more) => { view.dispatch(spec(view.state.field(shape).text, settle(answer), more)); return true; };
  const go = (view, at) => { if (at === null) return false; view.dispatch({ selection: { anchor: at }, scrollIntoView: true, annotations: own.of(true), userEvent: 'select' }); return true; };

  // Out of a block, up and down, also where there is no line yet.
  const leave = (view, down) => {
    const { text, lines, main } = now(view);
    const row = rowOf(lines, main.head);
    const { kind, box, end, from, to } = lines[row];
    if (kind !== 'code' || row !== (down ? end - 1 : box + 1)) return false;
    const next = view.moveVertically(main, down).head;
    if (next !== main.head && next >= from && next <= to) return false;
    const other = lines[down ? end + 1 : box - 1];
    if (other && other.kind !== 'fence' && other.kind !== 'end') return go(view, place(lines, down ? other.from : other.to, main.head));
    if (down) return apply(view, { text: `${text.slice(0, lines[end].to)}\n${text.slice(lines[end].to)}`, at: lines[end].to + 1 });
    return apply(view, { text: `${text.slice(0, lines[box].from)}\n${text.slice(lines[box].from)}`, at: lines[box].from });
  };

  const key = (event, view) => {
    const wants = on();
    if (event.isComposing) return false;
    wants.onKeyDown(event);
    if (event.defaultPrevented) return true;
    if (wants.readOnly) return false;
    const { text, lines, main } = now(view);
    const { from, to, head, empty } = main;
    const plain = !event.shiftKey && !event.altKey && !mod(event);
    if (event.key === 'Enter') {
      if (mod(event)) { wants.onSubmit(); return true; }
      const line = lines[rowOf(lines, head)];
      if (fresh && plain && line.kind === 'code' && line.end === line.box + 2 && head === line.to && !lines[line.box].info && LANGUAGES.test(line.raw)) {
        fresh = false;
        const { to: named } = lines[line.box];
        return apply(view, { text: `${text.slice(0, named)}${line.raw}\n${text.slice(line.to)}`, at: line.to }, { alone: true });
      }
      fresh = false;
      const code = plain && wants.sends ? codeDone(text, head) : null;
      if (code !== null) { wants.onSubmit(code); return true; }
      const answer = plain || (line.kind === 'code' && !wants.sends) ? enter(text, from, to) : lineBreak(text, from, to);
      if (answer) return apply(view, answer);
      if (wants.sends) wants.onSubmit(); else apply(view, lineBreak(text, from, to));
      return true;
    }
    if (event.key === 'Backspace' || event.key === 'Delete') {
      const answer = empty && (event.key === 'Backspace' ? backspace : remove)(text, head);
      return answer ? apply(view, answer, { userEvent: 'delete' }) : false;
    }
    if (event.key === 'Tab' && !event.altKey && !mod(event)) {
      const answer = tab(text, head, event.shiftKey);
      const line = lines[rowOf(lines, head)];
      if (event.shiftKey && answer?.text === text && line.kind === 'code') { parent.querySelectorAll('.chat-ed-language')[lines.filter((one, index) => one.kind === 'fence' && index < line.box).length]?.focus(); return true; }
      return answer ? apply(view, answer) : false;
    }
    if (event.key === 'ArrowLeft' && !event.shiftKey && empty) return go(view, before(lines, head));
    if (plain && empty && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) return leave(view, event.key === 'ArrowDown');
    if (mod(event) && !event.shiftKey && !event.altKey && event.key.toLowerCase() === 'z' && listed === view.state.doc) {
      const answer = escape(text, head);
      return answer ? apply(view, answer, { alone: true }) : false;
    }
    return false;
  };

  // open makes a block of the ``` before the cursor.
  const open = (view) => {
    const { head } = view.state.selection.main;
    fresh = true;
    view.dispatch({ changes: { from: head, insert: '\n\n```' }, selection: { anchor: head + 1 }, scrollIntoView: true, annotations: [own.of(true), isolateHistory.of('full')], userEvent: 'input' });
  };
  // composed looks at a ` that was put together of two keys, as many keyboards do it.
  const composed = (view, was) => {
    const { text, main } = now(view);
    const [ticks = ''] = /`{1,2}$/.exec(text.slice(0, main.head)) || [];
    if (gone || !main.empty || on().readOnly || text === was) return;
    for (let n = 1; n <= ticks.length; n += 1) {
      const at = main.head - n;
      const less = text.slice(0, at) + text.slice(main.head);
      if (less !== was) continue;
      if (opens(less, at, '`'.repeat(n))) { open(view); return; }
      const closed = n === 1 && closeBox(less, at);
      if (closed) { apply(view, closed, { alone: true }); return; }
    }
  };

  const typed = (update) => {
    let one = null;
    if (update.transactions.length === 1 && update.transactions[0].isUserEvent('input.type')) update.changes.iterChanges((from, to, _from, _to, inserted) => { one = one ? { insert: '' } : { from, to, insert: inserted.toString() }; });
    if (!one || one.from !== one.to) return;
    const { text } = update.startState.field(shape);
    const { view, state } = update;
    const { head } = state.selection.main;
    if (/^`+$/.test(one.insert) && opens(text, one.from, one.insert)) {
      if (!update.transactions[0].isUserEvent('input.type.compose')) open(view);
    } else if (one.insert.endsWith(' ')) {
      const { lines } = state.field(shape);
      const line = lines[rowOf(lines, head)];
      const was = update.startState.field(shape).lines;
      if (line.kind === 'item' && head === line.from + line.start && was[rowOf(was, one.from)].kind !== 'item') listed = state.doc;
    }
  };

  // Keys that move, copy or delete whole lines would take a block's ends apart.
  const keys = [...cm.defaultKeymap.filter(({ key: name = '' }) => !/^(Shift-)?Alt-Arrow(Up|Down)$|^(Shift-)?Mod-(Enter|k|\\|\/|\[|\]|i)$|^Mod-Alt-|^Shift-Alt-|^Alt-(l|A)$|^(Ctrl-m|Enter|Tab)$/i.test(name)), ...cm.historyKeymap];
  const hint = new cm.Compartment();
  let composing = null; // the text before a letter that is being put together
  const stateOf = (text, at = null) => EditorState.create({
    doc: text,
    selection: at ? { anchor: Math.min(at.from, text.length), head: Math.min(at.to, text.length) } : { anchor: text.length },
    extensions: [
      cm.markdown({ extensions: [cm.GFM], completeHTMLTags: false, addKeymap: false }),
      shape, filter, cm.history(),
      Prec.highest(EditorView.domEventHandlers({
        keydown: key,
        blur: (event) => { on().onBlur(event); },
        compositionstart: (_event, its) => { composing = its.state.doc.toString(); },
        compositionend: (_event, its) => { const was = composing; setTimeout(() => { if (!gone && !its.composing) composed(its, was); }, 30); },
        // Files are for the pane, which hears of them after this.
        drop: (event) => Boolean(event.dataTransfer?.files?.length),
        paste: (event) => { on().onPaste(event); return event.defaultPrevented || [...(event.clipboardData?.items || [])].some((item) => item.kind === 'file'); },
      })),
      keymap.of(keys),
      EditorState.changeFilter.of((tr) => !on().readOnly || !!tr.annotation(own)),
      EditorView.lineWrapping,
      EditorView.contentAttributes.of(() => on().attrs),
      hint.of(cm.placeholder(placeholder)),
      EditorView.updateListener.of((update) => {
        updating = true;
        try {
          typed(update);
          if (update.docChanged) {
            const text = update.view.state.doc.toString();
            if (text !== reported) { reported = text; on().onInput(text); }
          }
          if (update.docChanged || update.selectionSet) on().onLook();
        } finally { updating = false; }
      }),
    ],
  });
  // A loaded text can end in a block: the cursor goes into it.
  const start = (text, at) => { const state = stateOf(text, at); const { main } = state.selection; const head = main.empty ? place(state.field(shape).lines, main.head) : main.head; return head === main.head ? state : state.update({ selection: { anchor: head }, annotations: own.of(true) }).state; };
  const view = new EditorView({ parent, state: start(reported, selection) });
  const later = (run) => { if (gone) return; if (updating) queueMicrotask(() => { if (!gone) run(); }); else run(); };

  return {
    get value() { return view.state.doc.toString(); },
    get selectionStart() { return view.state.selection.main.from; },
    get selectionEnd() { return view.state.selection.main.to; },
    get element() { return view.contentDOM; },
    // Whether the cursor is in code, where nobody is named; with a selection, its beginning.
    get inCode() {
      const { lines, quiet, main } = now(view);
      const line = lines[rowOf(lines, main.from)];
      return ['code', 'open', 'opening'].includes(line.kind) || !!line.code || quiet.some(([from, to]) => main.from > from && main.from < to);
    },
    setSelectionRange: (from, to) => later(() => view.dispatch({ selection: { anchor: from, head: to } })),
    // toEnd leaves a cursor that is at the end alone: a move offers the names that fit there.
    toEnd: () => later(() => {
      const { lines, main } = now(view);
      const head = place(lines, view.state.doc.length);
      if (!main.empty || main.head !== head) view.dispatch({ selection: { anchor: head } });
    }),
    focus: () => view.focus(),
    edit: (text, at) => { apply(view, { text, at }, { alone: true }); view.focus(); },
    // paste puts a text where the cursor is, as if it had been pasted.
    paste: (text) => view.dispatch({ ...view.state.replaceSelection(text), scrollIntoView: true, userEvent: 'input.paste' }),
    // set is a text that comes from outside: a draft that was sent, or put there.
    set: (raw) => later(() => {
      const text = clean(raw);
      if (text === reported) return;
      reported = text;
      listed = null;
      const next = start(text);
      // setState alone does not tell Chrome on Android, which keeps a text of its own: the
      // next word would be lost.
      view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: next.doc }, selection: next.selection, annotations: own.of(true) });
      view.setState(next);
    }),
    hint: (text) => later(() => { if (text === placeholder) return; placeholder = text; view.dispatch({ effects: hint.reconfigure(cm.placeholder(text)) }); }),
    refresh: () => later(() => view.dispatch({ effects: again.of(null) })),
    destroy: () => { gone = true; view.destroy(); },
  };
}
