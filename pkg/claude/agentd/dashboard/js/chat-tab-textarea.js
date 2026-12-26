// chat-tab-textarea.js -- the text field of the chat, for a new post and for
// one that is changed: Enter sends (not on a phone), Shift+Enter starts a line, and @ offers the
// names that fit what is typed after it.

import { h } from 'preact';
import { useContext, useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { AgentsContext, StatusDot } from './chat-tab-agents.js';
import { mentionChoices, mentionQuery, putMention } from './chat-tab-model.js';
import { Crown } from './chat-tab-owner.js';
import { Textarea } from './ui-components.js';

const html = htm.bind(h);

// ChatTextarea takes value and onInput(text), the people that can be named,
// onSubmit() for Enter, unless enterSends is false, and id, for the ids of its list. boxRef receives
// { focus(), mention() }, the second for a button that starts a name.
export function ChatTextarea({ id, value, onInput, people, onSubmit, label, placeholder = '', readOnly = false, boxRef = null, enterSends = true }) {
  const input = useRef(null);
  const caret = useRef(null); // where to put it after a name was written
  const [query, setQuery] = useState(null);
  const [active, setActive] = useState(0);
  const choices = query && !readOnly ? mentionChoices(people, query.query) : [];
  const listId = `${id}-names`;

  const look = () => {
    if (readOnly) return;
    const box = input.current;
    const next = box.selectionStart === box.selectionEnd ? mentionQuery(box.value, box.selectionStart) : null;
    if (next?.from !== query?.from || next?.query !== query?.query) setActive(0);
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
        setActive(0);
        setQuery({ from: at + gap.length, query: '' });
      },
    };
  }

  const onKeyDown = (event) => {
    if (event.isComposing || event.keyCode === 229) return;
    if (choices.length) {
      const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
      if (step) {
        event.preventDefault();
        setActive((active + step + choices.length) % choices.length);
        return;
      }
      if ((event.key === 'Enter' && !event.shiftKey) || event.key === 'Tab') {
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
      onSubmit();
    }
  };

  const agents = useContext(AgentsContext);
  return html`<div class="chat-textarea">
    <${Textarea} domRef=${input} id=${id} rows="1" value=${value} readOnly=${readOnly} placeholder=${placeholder} spellcheck=${true}
      aria-label=${label} role="combobox" aria-autocomplete="list" aria-expanded=${choices.length > 0} aria-controls=${listId}
      aria-activedescendant=${choices.length ? `${listId}-${active}` : null}
      onInput=${(event) => { onInput(event.currentTarget.value); look(); }} onKeyDown=${onKeyDown}
      onClick=${look} onKeyUp=${(event) => { if (/^(Arrow(Left|Right)|Home|End)$/.test(event.key)) look(); }} onBlur=${() => setQuery(null)} />
    ${choices.length > 0 && html`<ul class="chat-names" id=${listId} role="listbox" aria-label="Names">
      ${choices.map((choice, index) => html`<li key=${choice.id} id=${`${listId}-${index}`} role="option" aria-selected=${index === active}
        onMouseDown=${(event) => { event.preventDefault(); choose(choice); }} onMouseEnter=${() => setActive(index)}>
        ${agents.has(choice.id) ? html`<${StatusDot} id=${choice.id} />` : html`<span class=${choice.online ? 'online' : 'offline'} aria-hidden="true">${choice.online === undefined ? '' : choice.online ? '●' : '○'}</span>`}
        <span>${choice.name}</span><${Crown} id=${choice.id} />${choice.hint && html`<small>${choice.hint}</small>`}${choice.note && html`<small class="chat-names-note">${choice.note}</small>`}</li>`)}
    </ul>`}
  </div>`;
}
