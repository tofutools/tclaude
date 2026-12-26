// chat-tab-textarea.js -- the text field of the chat, for a new post and for
// one that is changed: Enter sends (not on a phone), Shift+Enter starts a line, and @ offers the
// names that fit what is typed after it, # those of channels. While they are offered Enter
// takes the marked one, and the next Enter sends.

import { h } from 'preact';
import { useContext, useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { AgentsContext, agentStatus, StatusDot } from './chat-tab-agents.js';
import { channelChoices, mentionChoices, nameIsWhole, nameQuery, putMention } from './chat-tab-model.js';
import { NamesContext } from './chat-tab-names.js';
import { refOf, RefsContext, useFound } from './chat-tab-refs.js';
import { Signs } from './chat-tab-owner.js';
import { Textarea } from './ui-components.js';

const html = htm.bind(h);

// ChatTextarea takes value and onInput(text), the people that can be named,
// onSubmit() for Enter, unless enterSends is false, and id, for the ids of its list. boxRef receives
// { focus(), mention() }, the second for a button that starts a name.
export function ChatTextarea({ id, value, onInput, people, onSubmit, label, placeholder = '', readOnly = false, boxRef = null, enterSends = true }) {
  const input = useRef(null);
  const caret = useRef(null); // where to put it after a name was written
  const [query, setQuery] = useState(null);
  const [marked, setMarked] = useState(null); // the row the operator went to
  const names = useContext(NamesContext);
  const list = useRef(null);
  const context = useContext(RefsContext);
  const { choices: things, late } = useFound(query?.sign === '[[' ? query.query : null, context?.find);
  const choices = !query || readOnly ? [] : query.sign === '[[' ? things : query.sign === '#' ? channelChoices([...names.all.values()], names.group, query.query)
    : mentionChoices(people, query.query, names.lately());
  // Else a name that is typed whole, also when another one comes first.
  const whole = (textOf) => choices.findIndex((choice) => textOf(choice).toLowerCase() === query.query.toLowerCase());
  const active = marked ?? [whole(({ text }) => text.slice(1)), whole(({ name }) => name), 0].find((at) => at >= 0);
  // On a phone Enter starts a line then.
  const startsLine = !enterSends && !marked && nameIsWhole(choices, query?.query || '');
  const listId = `${id}-names`;

  const look = () => {
    if (readOnly) return;
    const box = input.current;
    const next = box.selectionStart === box.selectionEnd ? nameQuery(box.value, box.selectionStart) : null;
    if (next?.from !== query?.from || next?.query !== query?.query) setMarked(null);
    if (next?.sign === '#' && query?.sign !== '#') void names.load();
    setQuery(next);
  };
  const choose = (choice) => {
    const next = putMention(value, input.current.selectionStart, query, choice);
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
    if (caret.current === null) return;
    input.current.setSelectionRange(caret.current, caret.current);
    caret.current = null;
  }, [value]);

  if (boxRef) {
    boxRef.current = {
      focus: () => input.current?.focus(),
      mention() {
        const box = input.current;
        const at = box.selectionStart;
        const before = value.slice(0, at);
        const gap = /(^|\s)$/.test(before) ? '' : ' ';
        caret.current = at + gap.length + 1;
        box.focus();
        onInput(`${before}${gap}@${value.slice(box.selectionEnd)}`);
        setMarked(null);
        setQuery({ sign: '@', from: at + gap.length, query: '' });
      },
    };
  }

  // An address of the dashboard is written as the id of what it opens.
  const onPaste = (event) => {
    const id = context && refOf(event.clipboardData?.getData?.('text/plain'));
    if (!id || readOnly) return;
    event.preventDefault();
    const { selectionStart: from, selectionEnd: to } = input.current;
    caret.current = from + id.length;
    onInput(value.slice(0, from) + id + value.slice(to));
  };

  const onKeyDown = (event) => {
    if (event.isComposing || event.keyCode === 229) return;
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
        setQuery(null);
        return;
      }
    }
    if (enterSends && event.key === 'Enter' && !event.shiftKey && !event.altKey) {
      event.preventDefault();
      setQuery(null);
      onSubmit();
    }
  };

  // The chosen row stays in sight.
  useLayoutEffect(() => { list.current?.querySelectorAll('[role="option"]')[active]?.scrollIntoView?.({ block: 'nearest' }); }, [active, choices.length > 0]);
  const agents = useContext(AgentsContext);
  // A row says enough to tell two of a name apart.
  const facts = (choice) => [agentStatus(agents.get(choice.id))?.text, choice.note].filter(Boolean).join(' · ');
  return html`<div class="chat-textarea">
    <${Textarea} domRef=${input} id=${id} rows="1" value=${value} readOnly=${readOnly} placeholder=${placeholder} spellcheck=${true}
      aria-label=${label} role="combobox" aria-autocomplete="list" aria-expanded=${choices.length > 0} aria-controls=${listId}
      aria-activedescendant=${choices.length ? `${listId}-${active}` : null}
      onInput=${(event) => { onInput(event.currentTarget.value); look(); }} onKeyDown=${onKeyDown} onPaste=${onPaste}
      onClick=${look} onKeyUp=${(event) => { if (/^(Arrow(Left|Right)|Home|End)$/.test(event.key)) look(); }} onBlur=${() => setQuery(null)} />
    ${choices.length > 0 && html`<ul ref=${list} class="chat-names" id=${listId} role="listbox" onMouseDown=${(event) => event.preventDefault()} aria-label=${{ '#': 'Channels', '[[': 'Tasks and threads' }[query.sign] || 'Names'}>
      ${choices.map((choice, index) => html`${choice.away && !choices[index - 1]?.away && html`<li key="away" class="chat-names-away ui-eyebrow" role="presentation">${choice.away}</li>`}<li key=${choice.id} aria-description=${choice.away || null} id=${`${listId}-${index}`} role="option" aria-selected=${index === active}
        onMouseDown=${() => choose(choice)} onMouseMove=${() => { if (index !== active) setMarked(index); }}>
        ${query.sign === '[[' ? html`<span class="chat-names-sign" aria-hidden="true">${choice.mark}</span>`
          : query.sign === '#' ? html`<span class="chat-names-sign" role="img" aria-label=${choice.private ? 'private' : 'channel'}>${choice.private ? '🔒' : '#'}</span>`
          : agents.has(choice.id) ? html`<${StatusDot} id=${choice.id} said />` : html`<span class=${choice.online ? 'online' : 'offline'} aria-hidden="true">${choice.online === undefined ? '' : choice.online ? '●' : '○'}</span>`}
        <span class="chat-names-name">${choice.name}</span>${query.sign === '@' && html`<${Signs} id=${choice.id} />`}
        ${[choice.role, choice.hint].filter(Boolean).map((hint) => html`<small key=${hint}>${hint}</small>`)}
        ${query.sign === '@' && facts(choice) && html`<small class="chat-names-note">${facts(choice)}</small>`}</li>`)}
    </ul>`}
  </div>`;
}
