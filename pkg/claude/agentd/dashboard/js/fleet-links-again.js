// fleet-links-again.js -- links between groups outlast the trust in a machine and the sharing of a
// group. A change that brings either back answers with the links that work again, and this names
// them, each with a way to remove it or to have it carry messages only.
import { h } from 'preact';
import { useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { Dialog } from './ui-dialog.js';
import { errText } from './cell-format.js';

const html = htm.bind(h);

// CHANGES are the fleet actions whose answer may carry links_again.
const CHANGES = ['trust', 'grant', 'extend', 'addPoolMember', 'applyProfile', 'enroll', 'becomeNode'];

// withLinksAgain is the fleet actions with tell(links) called when a change brought links back. It
// is called later, once the dialog that made the change has closed and given the focus back.
export function withLinksAgain(actions, tell, later = (fn) => setTimeout(fn, 0)) {
  // Defined, not assigned: the actions are frozen, and so is what inherits from them.
  const wrapped = {};
  for (const name of CHANGES) {
    if (!actions[name]) continue;
    wrapped[name] = { enumerable: true, value: async (...args) => {
      const answer = await actions[name](...args);
      if (answer?.links_again?.length) later(() => tell(answer.links_again));
      return answer;
    } };
  }
  return Object.create(actions, wrapped);
}

// linkWay says from which group into which a link goes.
export const linkWay = (l, peer) => (l.direction === 'in'
  ? html`<b>${l.remote_group}</b> on ${peer} → <b>${l.group}</b>`
  : html`<b>${l.group}</b> → <b>${l.remote_group}</b> on ${peer}`);

export function LinksAgainDialog({ links, actions, onClose }) {
  const [state, setState] = useState({}); // id: 'removed' or 'messages'
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const done = useRef(null); // not the first button, as nobody asked for this dialog
  const change = async (l, action, now) => {
    if (busy) return;
    setBusy(l.id); setError('');
    try {
      await action(l);
      setState((was) => ({ ...was, [l.id]: now }));
    } catch (e) {
      if (e?.status === 404) setState((was) => ({ ...was, [l.id]: 'removed' }));
      else setError(errText(e));
    } finally { setBusy(''); }
  };
  return html`<${Dialog} id="fleet-links-again-modal" onClose=${onClose} initialFocusRef=${done} blocked=${!!busy} title="Old links work again">
    <p class="fa-para">${links.length === 1 ? 'This link between groups carries' : 'These links between groups carry'} something again with this change:</p>
    <div class="fa-links"><ul>${links.map((l) => {
      const open = l.channels && !state[l.id];
      return html`<li key=${l.id} data-link=${l.id}><span>${linkWay(l, l.machine)}</span>
        <span class=${open ? 'fa-links-open' : 'muted'}>${state[l.id] === 'removed' ? 'removed' : open ? 'messages and open chat channels' : 'messages only'}</span>
        ${state[l.id] !== 'removed' && html`<span class="fa-links-do">
          ${open && html`<${Button} size="sm" data-fa="messages-only" disabled=${!!busy} onClick=${() => change(l, actions.messagesOnly, 'messages')}>Messages only<//>`}
          <${Button} size="sm" variant="ghost danger" data-fa="remove-link" title="Removes the link on both machines" disabled=${!!busy} onClick=${() => change(l, actions.removeLink, 'removed')}>Remove<//>
        </span>`}</li>`;
    })}</ul></div>
    <div class="cron-create-error ui-error-box" role="alert">${error}</div>
    <div class="modal-buttons"><span class="spacer"></span>
      <${Button} variant="primary" domRef=${done} id="fleet-links-again-done" disabled=${!!busy} onClick=${onClose}>Done<//></div>
  </${Dialog}>`;
}
