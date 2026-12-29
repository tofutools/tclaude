// chat-tab-textarea.js -- the text field of the chat, for a new post and for
// one that is changed: Enter sends (not on a phone), Shift+Enter starts a line, and @ offers the
// names that fit what is typed after it, # those of channels, : and two letters emojis. While they are offered Enter
// takes the marked one, and the next Enter sends. It draws what is written as it will be
// (chat-tab-editor.js) once that is loaded.

import { h } from 'preact';
import { useContext, useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { AgentsContext, agentStatus, StatusDot } from './chat-tab-agents.js';
import { askForEmojis, createSmileys, emojiChoices, emojiQuery, emojiWritten, known } from './chat-tab-emoji-text.js';
import { loadEditor, mountEditor, readyEditor, richOnPhone } from './chat-tab-editor.js';
import { channelParts, mentionParts, channelChoices, mentionChoices, nameIsWhole, nameQuery, putMention, bothNames, wakingParts } from './chat-tab-model.js';
import { NamesContext } from './chat-tab-names.js';
import { refOf, refParts, RefsContext, useFound } from './chat-tab-refs.js';
import { latelyIn } from './chat-tab-reactions.js';
import { StewardMark } from './chat-tab-direct.js';
import { Signs } from './chat-tab-owner.js';
import { Textarea } from './ui-components.js';
import { useSteady } from './use-steady.js';

const html = htm.bind(h);

// A line of somebody else's words.
const QUOTE = /^[ \t]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)*>/;

// namesIn is where a line names somebody or a channel, and how that looks in a post.
function namesIn(line, people, names) {
  const found = [];
  const note = (parts, look) => {
    let at = 0;
    for (const part of parts) {
      const text = typeof part === 'string' ? part : part.waking || part.text;
      if (part !== text) found.push({ from: at, to: at + text.length, look: look(part) });
      at += text.length;
    }
  };
  if (line.includes('@') && !names.outside && !QUOTE.test(line)) note(wakingParts(line), () => 'chat-waking');
  if (line.includes('@')) note(mentionParts(line, [{ id: 'operator', name: 'operator' }, { id: 'channel', name: 'channel' }, ...bothNames(people)].filter(({ name }) => line.toLowerCase().includes(`@${name.toLowerCase()}`))), () => 'chat-mention');
  if (line.includes('#')) {
    const links = [...names.all.values()].flatMap(({ id, group, name, kind }) => [name, `${group || ''}/${kind === 'main' ? 'main' : name}`].filter((text) => text && line.toLowerCase().includes(`#${text.toLowerCase()}`)).map((text) => ({ id, text: text.toLowerCase() })));
    note(channelParts(line, links), () => 'chat-channel-link');
  }
  if (line.includes('_')) note(refParts(line).flatMap((part) => (typeof part === 'string' ? [part] : [{ text: part.id }, part.after])), () => 'chat-ed-link');
  return found;
}

// ChatTextarea takes value and onInput(text), the people that can be named,
// onSubmit() for Enter, unless enterSends is false, onSpawn() for Ctrl+Shift+Enter, if any, onUp() for
// the arrow up while nothing is written, which answers whether it did something, and id, for the ids of its list. boxRef receives
// { focus(), focusEnd(), final(text), mention() }: the second has the cursor after the text, the
// third is the text to send, and the last is for a button that starts a name.
export function ChatTextarea({ id, value, onInput, people, onSubmit, label, placeholder = '', readOnly = false, boxRef = null, enterSends = true, onSpawn = null, onUp = null }) {
  const input = useRef(null);
  const instead = useRef(null); // what is sent now, where it is not all that is written
  const caret = useRef(null); // where to put it after a name was written
  const [query, setQuery] = useState(null);
  const [marked, setMarked] = useState(null); // the row the operator went to
  const names = useContext(NamesContext);
  const list = useRef(null);
  const context = useContext(RefsContext);
  const { choices: things, late } = useFound(query?.sign === '[[' ? query.query : null, context?.find);
  const steady = useSteady(query ? `${query.sign}${query.from} ${query.query}` : null);
  const choices = !query || readOnly ? [] : query.sign === '[[' ? things : query.sign === ':' ? emojiChoices(known.value, query.query, latelyIn().all()) : query.sign === '#' ? channelChoices([...names.all.values()], names.group, query.query)
    : mentionChoices(people, query.query, names.lately(), { group: names.group, operator: names.operator, everybody: !names.outside, waking: !names.outside && !QUOTE.test(value.slice(value.lastIndexOf('\n', query.from - 1) + 1, query.from)), direct: names.direct, steady });
  // Else a name that is typed whole, also when another one comes first.
  const whole = (textOf) => choices.findIndex((choice) => textOf(choice).toLowerCase() === query.query.toLowerCase());
  const active = marked ?? [whole(({ text }) => text.slice(1)), whole(({ name }) => name), 0].find((at) => at >= 0);
  // On a phone Enter starts a line then.
  const startsLine = !enterSends && !marked && query?.sign !== ':' && nameIsWhole(choices, query?.query || '');
  const listId = `${id}-names`;

  // write puts an emoji in the place of what was typed for it, so that Ctrl+Z gives that back.
  const write = (next, from, to, written) => {
    const box = input.current;
    setQuery(null);
    if (box.edit) { box.edit(next.text, next.caret); return; }
    box.focus();
    box.setSelectionRange(from, to);
    if (box.ownerDocument.execCommand?.('insertText', false, written)) return;
    caret.current = next.caret;
    onInput(next.text);
  };
  const [smileys] = useState(createSmileys);
  const made = useRef(null); // the smiley that was just replaced: { was, back, text, caret }
  const before = useRef(value); // the text at the last look
  const closed = useRef(-1); // where a list of emojis was closed with Escape
  // finish makes the emoji of a name as its second : is typed, and only then: not when one
  // comes by, or takes it back.
  const finish = (box) => {
    const { value: text, selectionStart: at } = box;
    const was = before.current;
    before.current = text;
    if (text.includes(':')) askForEmojis();
    const smile = smileys.typed(text, at);
    if (smile && at === box.selectionEnd) {
      const next = { text: text.slice(0, smile.from) + smile.text + text.slice(at), caret: smile.from + smile.text.length };
      queueMicrotask(() => {
        if (input.current !== box || box.value !== text) return;
        made.current = { was: text.slice(smile.from, at), from: smile.from, back: { text, caret: at }, ...next };
        write(next, smile.from, at, smile.text);
      });
      return;
    }
    if (text[at - 1] !== ':' || at !== box.selectionEnd || was !== text.slice(0, at - 1) + text.slice(at)) return;
    const next = emojiWritten(known.peek(), text, at);
    // The field that draws is in the middle of a change here.
    if (next) queueMicrotask(() => { if (input.current === box && box.value === text) { latelyIn().note(next.emoji); write(next, next.from, at, next.emoji); } });
  };
  const look = () => {
    if (readOnly) return;
    const box = input.current;
    finish(box);
    let next = box.selectionStart === box.selectionEnd && !box.inCode ? nameQuery(box.value, box.selectionStart) || emojiQuery(box.value, box.selectionStart) : null;
    if (next?.sign !== ':') closed.current = -1;
    else if (next.from === closed.current) next = null;
    if (next?.from !== query?.from || next?.query !== query?.query) setMarked(null);
    if (next?.sign === '#' && query?.sign !== '#') void names.load();
    setQuery(next);
  };
  const choose = (choice) => {
    const next = putMention(input.current.edit ? input.current.value : value, input.current.selectionStart, query, choice);
    if (query.sign === ':') {
      latelyIn().note(choice.id);
      write(next, query.from, input.current.selectionStart, next.text.slice(query.from, next.caret));
      return;
    }
    if (input.current.edit) { input.current.edit(next.text, next.caret); setQuery(null); return; }
    caret.current = next.caret;
    setQuery(null);
    onInput(next.text);
    input.current.focus();
    if (next.text !== value) return;
    // The whole name was typed already: nothing is drawn again.
    input.current.setSelectionRange(next.caret, next.caret);
    caret.current = null;
  };
  useLayoutEffect(() => {
    if (caret.current === null || input.current.edit) return;
    input.current.setSelectionRange(caret.current, caret.current);
    caret.current = null;
  }, [value]);

  if (boxRef) {
    boxRef.current = {
      focus: (how) => input.current?.focus(how),
      final: (text) => instead.current ?? smileys.final(text),
      focusEnd: () => {
        const field = input.current;
        if (field?.toEnd) field.toEnd(); else field?.setSelectionRange?.(field.value.length, field.value.length);
        field?.focus({ preventScroll: true });
      },
      mention() {
        const box = input.current;
        const at = box.selectionStart;
        const text = box.value;
        const before = text.slice(0, at);
        const gap = /(^|\s)$/.test(before) ? '' : ' ';
        const next = `${before}${gap}@${text.slice(box.selectionEnd)}`;
        if (box.edit) box.edit(next, at + gap.length + 1);
        else {
          caret.current = at + gap.length + 1;
          box.focus();
          onInput(next);
        }
        setMarked(null);
        setQuery({ sign: '@', from: at + gap.length, query: '' });
      },
    };
  }

  // An address of the dashboard is written as the id of what it opens.
  const onPaste = (event) => {
    const id = context && refOf(event.clipboardData?.getData?.('text/plain'));
    if (!id || readOnly) return;
    // In code it stays what it is.
    if (input.current.inCode) return;
    event.preventDefault();
    if (input.current.paste) { input.current.paste(id); return; }
    const { selectionStart: from, selectionEnd: to } = input.current;
    caret.current = from + id.length;
    onInput(value.slice(0, from) + id + value.slice(to));
  };

  // The browser selects a name that Undo gives back: the next letter would take its place.
  const afterUndo = ({ inputType, currentTarget: box }) => {
    const marked = box.value.slice(box.selectionStart, box.selectionEnd);
    if (inputType === 'historyUndo' && marked && (/^:\S+$/.test(marked) || marked === made.current?.was)) box.setSelectionRange(box.selectionEnd, box.selectionEnd);
  };

  const onKeyDown = (event) => {
    if (event.isComposing || event.keyCode === 229) return;
    const { current: smile } = made;
    if (event.key === 'Backspace' && smile && !event.ctrlKey && !event.metaKey && !event.altKey && input.current.value === smile.text && input.current.selectionStart === smile.caret && input.current.selectionEnd === smile.caret) {
      event.preventDefault();
      made.current = null;
      write(smile.back, smile.from, smile.caret, smile.was);
      return;
    }
    if (onSpawn && event.key === 'Enter' && (event.ctrlKey || event.metaKey) && event.shiftKey && !event.altKey) {
      event.preventDefault();
      if (event.repeat) return;
      setQuery(null);
      onSpawn();
      return;
    }
    // It sends in spite of an open list; the field that draws does it itself.
    if (event.key === 'Enter' && (event.ctrlKey || event.metaKey) && !event.shiftKey) {
      if (input.current.edit) return;
      event.preventDefault();
      setQuery(null);
      onSubmit?.();
      return;
    }
    // The list is still for other words: what Enter would take is not known yet.
    if (late && ((event.key === 'Enter' && !event.shiftKey && marked === null) || event.key === 'Tab')) { event.preventDefault(); return; }
    if (choices.length || late) {
      const step = choices.length > 0 && { ArrowDown: 1, ArrowUp: -1 }[event.key];
      if (step) {
        event.preventDefault();
        setMarked((active + step + choices.length) % choices.length);
        return;
      }
      if ((event.key === 'Enter' && !event.shiftKey && !startsLine) || event.key === 'Tab') {
        event.preventDefault();
        choose(choices[active]);
        return;
      }
      if (event.key === 'Escape') {
        event.preventDefault();
        if (query.sign === ':') closed.current = query.from;
        setQuery(null);
        return;
      }
    }
    if (onUp && event.key === 'ArrowUp' && !event.shiftKey && !event.ctrlKey && !event.altKey && !event.metaKey && !readOnly && !input.current.value) {
      if (onUp()) event.preventDefault();
      return;
    }
    if (!input.current.edit && enterSends && event.key === 'Enter' && !event.shiftKey && !event.altKey) {
      event.preventDefault();
      setQuery(null);
      onSubmit();
    }
  };

  // The field that draws takes the plain one's place, with its text, cursor and focus.
  // On the phone only when it is wanted: keyboards there write into a field each in their
  // own way.
  const rich = enterSends || richOnPhone.value;
  const [drawn, setDrawn] = useState(() => rich && !!readyEditor());
  const host = useRef(null);
  const composing = useRef(false);
  const from = useRef(null);
  // What the one that goes has is read here, right before it does: the focus can come to it
  // after the other was asked for.
  const stands = useRef(drawn);
  if (stands.current !== drawn) {
    stands.current = drawn;
    const box = input.current;
    const element = box.element || box;
    from.current = { from: box.selectionStart, to: box.selectionEnd, focused: element.ownerDocument.activeElement === element };
  }
  useEffect(() => {
    if (rich === drawn) return undefined;
    let live = true;
    const take = () => {
      if (live && input.current) setDrawn(rich);
    };
    if (!rich) { take(); return undefined; }
    // Not in the middle of a letter that is being put together.
    loadEditor().then(() => { if (live && composing.current) input.current?.addEventListener('compositionend', () => setTimeout(take), { once: true }); else take(); }, () => {});
    return () => { live = false; };
  }, [rich, drawn]);
  const chosen = choices.length ? `${listId}-${active}` : null;
  const attrs = { id, role: 'combobox', spellcheck: 'true', autocapitalize: 'sentences', autocorrect: 'on', 'aria-label': label, 'aria-autocomplete': 'list', 'aria-expanded': String(choices.length > 0), 'aria-controls': listId, 'aria-multiline': 'true',
    ...(readOnly ? { 'aria-readonly': 'true' } : {}), ...(chosen ? { 'aria-activedescendant': chosen } : {}) };
  const wants = useRef(null);
  // The command palette gives the focus back: the list of names stays.
  const onBlur = (event) => { if (event?.relatedTarget?.id !== 'palette-input') setQuery(null); };
  wants.current = { onKeyDown, onPaste, onInput, onLook: look, onBlur, onSubmit: (text = null) => { setQuery(null); instead.current = text; try { onSubmit?.(); } finally { instead.current = null; } }, sends: enterSends, readOnly, attrs, namesIn: (text) => namesIn(text, people, names) };
  useLayoutEffect(() => {
    const at = from.current;
    if (!drawn) {
      // The plain one is back.
      if (at) { input.current.setSelectionRange(at.from, at.to); if (at.focused) input.current.focus(); }
      from.current = null;
      return undefined;
    }
    const editor = mountEditor(host.current, { doc: value, selection: at, placeholder, on: () => wants.current });
    input.current = editor;
    if (at?.focused) editor.focus();
    from.current = null;
    return () => { editor.destroy(); };
  }, [drawn]);
  useLayoutEffect(() => { if (drawn) input.current.set(value); }, [value, drawn]);
  useLayoutEffect(() => { if (drawn) input.current.hint(placeholder); }, [placeholder, drawn]);
  useLayoutEffect(() => { if (drawn) input.current.refresh(); }, [drawn, JSON.stringify(attrs), people.length, names.all]);

  // The chosen row stays in sight.
  useLayoutEffect(() => { list.current?.querySelectorAll('[role="option"]')[active]?.scrollIntoView?.({ block: 'nearest' }); }, [active, choices.length > 0]);
  const agents = useContext(AgentsContext);
  // A row says enough to tell two of a name apart.
  const facts = (choice) => [agentStatus(agents.get(choice.id))?.text, choice.note].filter(Boolean).join(' · ');
  return html`<div class="chat-textarea">
    ${drawn ? html`<div key="drawn" ref=${host} class="chat-ed"></div>` : html`<${Textarea} key="plain" domRef=${input} id=${id} rows="1" value=${value} readOnly=${readOnly} placeholder=${placeholder} spellcheck=${true}
      aria-label=${label} role="combobox" aria-autocomplete="list" aria-expanded=${choices.length > 0} aria-controls=${listId}
      aria-activedescendant=${chosen}
      onInput=${(event) => { afterUndo(event); onInput(event.currentTarget.value); look(); }} onKeyDown=${onKeyDown} onPaste=${onPaste} onCompositionStart=${() => { composing.current = true; }} onCompositionEnd=${() => { composing.current = false; }}
      onClick=${look} onKeyUp=${(event) => { if (/^(Arrow(Left|Right)|Home|End)$/.test(event.key)) look(); }} onBlur=${onBlur} />`}
    ${choices.length > 0 && html`<ul ref=${list} class="chat-names" id=${listId} role="listbox" onMouseDown=${(event) => event.preventDefault()} aria-label=${{ '#': 'Channels', '[[': 'Tasks and threads', ':': 'Emojis' }[query.sign] || 'Names'}>
      ${choices.map((choice, index) => html`${choice.away && !choices[index - 1]?.away && html`<li key="away" class="chat-names-away ui-eyebrow" role="presentation">${choice.away}</li>`}<li key=${choice.id} aria-description=${choice.away || null} id=${`${listId}-${index}`} role="option" aria-selected=${index === active}
        onMouseDown=${() => choose(choice)} onMouseMove=${() => { if (index !== active) setMarked(index); }}>
        ${query.sign === '[[' ? html`<span class="chat-names-sign" aria-hidden="true">${choice.mark}</span>`
          : query.sign === ':' ? html`<span class="chat-names-emoji" aria-hidden="true">${choice.id}</span>`
          : query.sign === '#' ? html`<span class="chat-names-sign" role="img" aria-label=${choice.private ? 'private' : 'channel'}>${choice.private ? '🔒' : '#'}</span>`
          : agents.has(choice.id) ? html`<${StatusDot} id=${choice.id} said />` : html`<span class=${choice.online ? 'online' : 'offline'} aria-hidden="true">${choice.online === undefined ? '' : choice.online ? '●' : '○'}</span>`}
        <span class="chat-names-name">${query.sign === ':' ? `:${choice.name}:` : choice.name}</span>${query.sign === '@' && html`<${StewardMark} channel=${choice} /><${Signs} id=${choice.id} />`}
        ${[choice.role, choice.hint].filter(Boolean).map((hint) => html`<small key=${hint}>${hint}</small>`)}
        ${query.sign === '@' && facts(choice) && html`<small class="chat-names-note">${facts(choice)}</small>`}</li>`)}
    </ul>`}
  </div>`;
}
