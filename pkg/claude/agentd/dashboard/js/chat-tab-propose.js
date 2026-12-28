// chat-tab-propose.js -- a thread that somebody thinks is done, for whoever is to confirm
// it: the green box with Confirm and Not yet, and the line that proposes one.

import { h } from 'preact';
import { useContext, useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { AgentsContext } from './chat-tab-agents.js';
import { toField } from './chat-tab-focus.js';
import { OPERATOR, canPickIn, canWrite, toConfirm } from './chat-tab-model.js';
import { Button, Input } from './ui-components.js';

const html = htm.bind(h);

// proposing is the thread whose line is open: the button for it can be elsewhere.
export const proposing = signal('');

// canPropose: a thread that somebody else began is theirs to confirm.
// An automatic notice is nobody's.
export const canPropose = (first) => !!first && !first.thread && !first.deleted_at && !first.source && first.author !== OPERATOR && !first.ours && !first.state?.done && !first.state?.proposed;

// The focus goes to the pane's field when what had it goes, or stays in the pane.
export function useKeepFocus(ref) {
  useEffect(() => {
    const pane = ref.current?.closest('.chat-scroll, [tabindex="-1"]');
    return () => queueMicrotask(() => {
      const { activeElement, body } = globalThis.document;
      if (pane?.isConnected && (!activeElement || activeElement === body) && !toField(pane)) pane.focus({ preventScroll: true });
    });
  }, []);
}

// WordsLine is a line for a few words, which can stay empty.
function WordsLine({ label, placeholder, send, look = 'success', onSend, onCancel, children = null }) {
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  const box = useRef(null);
  useKeepFocus(box);
  useEffect(() => { box.current?.querySelector('input')?.focus(); }, []);
  const submit = async (event) => {
    event.preventDefault();
    if (busy) return;
    setBusy(true);
    if (await onSend(text.trim())) onCancel(); else setBusy(false);
  };
  const onKeyDown = (event) => {
    if (event.key !== 'Escape' || event.isComposing) return;
    event.preventDefault();
    event.stopPropagation();
    onCancel();
  };
  return html`<form ref=${box} class="chat-words-line" onSubmit=${submit} onKeyDown=${onKeyDown}>
    <${Input} name="chat-words" aria-label=${label} placeholder=${placeholder} value=${text} onInput=${(event) => setText(event.currentTarget.value)} />
    <span class="chat-words-buttons"><${Button} size="sm" type="submit" variant=${look} disabled=${busy}>${send}<//>${children}<${Button} size="sm" onClick=${onCancel}>Cancel<//></span>
  </form>`;
}

// ProposeLine is at the top of its thread.
export function ProposeLine({ first, actions, phone = false, mark = phone }) {
  const id = first?.id;
  const can = canPropose(first);
  const agents = useContext(AgentsContext);
  const close = () => { if (id && proposing.peek() === id) proposing.value = ''; };
  // It is over when the thread is left, or somebody else proposed it.
  useEffect(() => { if (!can) close(); }, [id, can]);
  useEffect(() => close, [id]);
  if (!id || proposing.value !== id || !can) return null;
  // The daemon asks somebody else when the author is no longer there.
  return html`<div class="chat-propose"><p>${agents.has(first.author) ? first.author_name : 'Whoever is asked'} confirms it, or says what is missing.</p>
    <${WordsLine} label="What was done" placeholder="What was done (can stay empty)" send="I think it’s done" onCancel=${close} onSend=${(text) => actions.propose(first.id, text)}>
      ${mark && html`<${Button} size="sm" onClick=${() => { close(); void actions.setDone(first.id, true); }}>Mark done<//>`}<//></div>`;
}

function Answers({ onConfirm, onMissing }) {
  const box = useRef(null);
  useKeepFocus(box);
  return html`<span ref=${box} class="chat-words-buttons"><${Button} size="sm" variant="success" onClick=${onConfirm}>✓ Confirm<//><${Button} size="sm" onClick=${onMissing}>Not yet<//></span>`;
}

// Without words nobody would be told.
const NOT_YET = 'Not done yet.';

// ToConfirm is it at the top of the open thread, where it stays in sight: a thread opens at
// its end. actions are there for whoever can answer it.
export const ToConfirm = ({ first, actions }) => toConfirm(first?.state) && html`<div class="chat-to-confirm"><${Proposed} thread=${first.state} id=${first.id} actions=${actions} /></div>`;

// settling is what the operator can do about whether a thread is done: { confirm, propose, mark },
// mark being 'done' or 'reopen'. It goes by what the daemon takes from them: everything but in an
// archived channel and between two agents. To propose it is a post, which would make them join a
// channel that they only read along. The head, the menu and the phone all ask here.
export function settling(first, channel) {
  if (!first || !canPickIn(channel) || (first.deleted_at && !first.state)) return {};
  const confirm = toConfirm(first.state);
  return { confirm, propose: canPropose(first) && canWrite(channel), mark: confirm ? '' : first.state?.done ? 'reopen' : 'done' };
}

// doneItems are for the thread's ⋯ menu, from settling.
export const doneItems = (first, { confirm, propose, mark }, actions) => [
  propose && { key: 'propose', label: 'I think it’s done', run: () => { proposing.value = first.id; } },
  confirm && { key: 'confirm', label: 'Confirm that it’s done', run: () => actions.confirm(first.id) },
  mark && { key: 'done', label: mark === 'reopen' ? 'Reopen' : 'Mark done', run: () => actions.setDone(first.id, mark === 'done') },
].filter(Boolean);

// Proposed is on the post in its channel, and at the top of its thread. In Waiting for you it is
// bare: the row says the rest.
export function Proposed({ thread, id, actions = null, bare = false }) {
  const [missing, setMissing] = useState(false);
  if (!toConfirm(thread)) return null;
  return html`<div class=${bare ? 'chat-proposed-bare' : 'chat-proposed'} role="group" aria-label="Is it done?">
    ${!bare && html`<strong>Done?</strong> <span>${thread.proposed.by.name} thinks so</span>`}
    ${actions && !missing && html`<${Answers} onConfirm=${() => actions.confirm(id)} onMissing=${() => setMissing(true)} />`}
    ${actions && missing && html`<${WordsLine} label="What is missing" placeholder="What is missing" send="Not yet" look="primary" onCancel=${() => setMissing(false)} onSend=${(text) => actions.setDone(id, false, text || NOT_YET)} />`}
  </div>`;
}
