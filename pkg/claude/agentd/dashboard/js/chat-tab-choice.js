// chat-tab-choice.js -- a button of the chat's filter that opens a menu with one choice, of
// which some are a number of days, also one's own.

import { h } from 'preact';
import { useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { placeFor } from './chat-tab-place.js';
import { useDismissablePopover } from './hover-popover.js';
import { Button, Input, Menu, MenuHeading, MenuItem, MenuSep } from './ui-components.js';

const html = htm.bind(h);

export const MOST_DAYS = 365;

// daysOf reads a number of days, 0 for what is none.
export function daysOf(text) {
  const days = /^\d{1,3}$/.test(String(text ?? '').trim()) ? Number(text) : 0;
  return days <= MOST_DAYS ? days : 0;
}

// ChoiceMenu shows parts: { title, items }. An item is { key, label, run }, or { key, before,
// after, name, run(days) } for one's own number. chosen is the key of what is on, and own the
// number, when it is one's own.
export function ChoiceMenu({ label, name, active, parts, chosen, own = 0 }) {
  const [open, setOpen] = useState(false);
  const [place, setPlace] = useState(null);
  const [typed, setTyped] = useState('');
  const root = useRef(null);
  const button = useRef(null);
  const menu = useRef(null);
  const items = () => [...menu.current.querySelectorAll('[role="menuitemradio"], input')];
  const number = parts.flatMap(({ items: some }) => some).find((item) => item.before !== undefined);
  const wrong = !!typed.trim() && !daysOf(typed);
  useLayoutEffect(() => {
    if (!open) return;
    const { left, top, bottom } = button.current.getBoundingClientRect();
    setPlace(placeFor(menu.current, { x: left, y: bottom + 2, above: top - 2 }));
  }, [open]);
  // Not before it is placed: what is hidden takes no focus.
  useLayoutEffect(() => {
    if (place) (menu.current.querySelector('[data-chosen]') || items()[0]).focus({ preventScroll: true });
  }, [!!place]);
  const show = () => { setTyped(own ? String(own) : ''); setPlace(null); setOpen(true); };
  // What was typed counts however the menu is left, but not with Escape.
  const close = (why) => {
    if (why === 'away') return;
    setOpen(false);
    setPlace(null);
    if (why !== 'outside') button.current?.focus({ preventScroll: true });
    if (why !== 'escape' && why !== 'chosen' && daysOf(typed) && daysOf(typed) !== own) number.run(daysOf(typed));
  };
  useDismissablePopover(root, open, close);
  const choose = (item) => { close('chosen'); item.run(); };
  const onKeyDown = (event) => {
    if (event.isComposing) return;
    if (event.key === 'Tab') { event.preventDefault(); close(); return; }
    const all = items();
    const now = all.indexOf(event.target);
    const typing = all[now]?.matches('input');
    if (typing && event.key === 'Enter') { event.preventDefault(); if (!wrong) close(); return; }
    const next = { ArrowDown: (now + 1) % all.length, ArrowUp: (now < 1 ? all.length : now) - 1, ...(typing ? {} : { Home: 0, End: all.length - 1 }) }[event.key];
    if (next === undefined) return;
    event.preventDefault();
    all[next].focus();
  };
  const tick = (on) => html`<span class="chat-pick-tick" aria-hidden="true">${on ? '✓' : ''}</span>`;
  const row = (item) => {
    const on = item.key === chosen;
    if (item !== number) return html`<${MenuItem} key=${item.key} role="menuitemradio" aria-checked=${on ? 'true' : 'false'} data-chosen=${on ? '' : null} onClick=${() => choose(item)}>${tick(on)}${item.label}<//>`;
    return html`<label key=${item.key} class="chat-pick-own" data-on=${on ? '' : null}>${tick(on)}${item.before}
      <${Input} size="sm" name=${`${name}-days`} data-chosen=${on ? '' : null} value=${typed} inputmode="numeric" maxlength="4" autocomplete="off" placeholder="…" invalid=${wrong}
        aria-label=${`${item.name}: a number of days, 1 to ${MOST_DAYS}`} onInput=${(event) => setTyped(event.currentTarget.value)} />
      ${item.after}<span class="chat-pick-wrong" role="status">${wrong ? `1 to ${MOST_DAYS}` : ''}</span></label>`;
  };
  return html`<span class="chat-pick" ref=${root}>
    <${Button} size="sm" domRef=${button} class=${`chat-pick-button${active ? ' active' : ''}`} data-choice=${name} aria-haspopup="menu" aria-expanded=${open ? 'true' : 'false'} onClick=${() => (open ? close() : show())}>${label}<span class="chat-pick-arrow" aria-hidden="true">▾</span><//>
    ${open && html`<div ref=${menu} class="chat-post-menu chat-pick-menu ui-popover" style=${place ? `left:${place.left}px;top:${place.top}px` : 'visibility:hidden'} onKeyDown=${onKeyDown}>
      <${Menu} size="sm" aria-label=${label}>${parts.map(({ title, items: some }, index) => html`${index > 0 && html`<${MenuSep} />`}
        <div role="group" class="chat-post-menu-part" aria-label=${title || null}>${title && html`<${MenuHeading}>${title}<//>`}${some.map(row)}</div>`)}<//>
    </div>`}
  </span>`;
}
