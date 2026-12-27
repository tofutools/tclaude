// phone-approval.js -- the phone's cards for what waits on the operator, in
// the shape of the Now mock: an agent's access request (amber edge, a
// countdown, Deny / +5 min / Approve), a decision put to the operator (purple
// edge, two options and ⋯ for the rest), and an agent asking (blue edge,
// Open). Now shows them; Access and Mail can reuse them.
//
// They answer through the same calls as the desktop companion cards
// (companion-approval.js), which the dock keeps using unchanged. Request
// bodies, questions and options are agent text, rendered as text.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { decideAccessRequest } from './companion-approval.js';
import { postDismiss } from './decision-dismiss.js';
import { answerDecision, DecisionForm, DecisionThumbs } from './decision-form.js';
import { ago, approvalAsk, approvalFactLines, approvalTiming, cardOptions, countdown, waitWords } from './phone-now-model.js';
import { openPhoneSheet, requestClosePhoneSheet } from './phone-sheet.js';
import { DiscardAsk, useDraftGuard } from './phone-draft-guard.js';
import { Button, Input } from './ui-components.js';
import { Avatar, ButtonRow, Card, SheetTitle, StatePill } from './phone-ui.js';
import { ContextMeter } from './context-meter.js';
import { useHold } from './phone-hold.js';

const html = htm.bind(h);

// Who a card is from: the agent's name, its group muted after it, and its
// context meter (context-meter.js) when its agent's state is known
// (ctxState).
function Who({ name, sub = '', ctxState = null }) {
  return html`<div class="phone-who"><span class="phone-who-name">${name}</span>${sub && html`<span class="phone-who-sub">${sub}</span>`}${ctxState && html`<${ContextMeter} state=${ctxState} />`}</div>`;
}

// useNow ticks once a second while the card shows, for its countdown.
export function useNow(enabled) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!enabled) return undefined;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [enabled]);
  return now;
}

// useApprovalDecide is how a request is answered: busy names the decision on
// its way, and decide(decision) sends it. decideWith replaces the default
// call (Mail's controller, which updates its list at once).
function useApprovalDecide(request, { fetchImpl, notify, decideWith }) {
  const [busy, setBusy] = useState('');
  async function decide(decision) {
    setBusy(decision);
    try {
      await (decideWith ? decideWith(request.id, decision) : decideAccessRequest(fetchImpl, request.id, decision));
      // An extension leaves the request pending: free the buttons again.
      if (decision === 'extend') setBusy('');
    } catch (error) {
      // A decide override that already told the operator marks its error told.
      if (!error?.told) notify(`That decision could not be recorded: ${error?.message || error}`, true);
      setBusy('');
    }
  }
  return { busy, decide };
}

// ApprovalButtons are Deny, +5 min (only while it can still buy time) and
// Approve; a card and the reader's pinned bar show them.
export function ApprovalButtons({ request, fetchImpl, notify, decide: decideWith = null, now, lapsed = false, class: cls = '' }) {
  const { busy, decide } = useApprovalDecide(request, { fetchImpl, notify, decideWith });
  const { left, extendable } = approvalTiming(request, now);
  const off = !!busy || left === 0 || lapsed;
  return html`<${ButtonRow} class=${cls} buttons=${[
    { key: 'deny', label: busy === 'deny' ? 'Denying…' : 'Deny', tone: 'no', disabled: off, onClick: () => decide('deny') },
    ...(extendable ? [{ key: 'extend', label: '+5 min', title: 'Push the auto-decline back five minutes, as far as the agent waits', disabled: off, onClick: () => decide('extend') }] : []),
    { key: 'approve', label: busy === 'approve' ? 'Approving…' : 'Approve', tone: 'ok', disabled: off, onClick: () => decide('approve') },
  ]} />`;
}

// PhoneApprovalCard is an agent's pending access request: who asks, how much
// and when, every permission it asks for (wrapped, never cut), the agent's
// reason or the request's fields, and both clocks: when it is declined
// unanswered and how long the agent still waits. "+5 min" shows only while it
// can still buy time (see approvalTiming). Tapping its text opens the request
// in Mail (onMore), and so does tapping its permissions or reason (the
// button stays the keyboard and screen-reader path). decide(id, decision)
// replaces the default call.
export function PhoneApprovalCard({ request, fetchImpl, notify, from = '', group = '', ctxState = null, onMore = null, decide = null, moreLabel = '' }) {
  const now = useNow(!!request.deadline);
  const { left, waitLeft, extendable, ceilingSecs } = approvalTiming(request, now);
  const expired = left === 0;
  const ask = approvalAsk(request);
  const facts = approvalFactLines(request);
  const name = from || request.conv_title || 'An agent';
  const when = ago(request.created_at, now);
  const meta = `asks ${ask.meta}${when ? ` · ${when}` : ''}`;
  const text = html`<${Who} name=${name} sub=${group || request.target_group || ''} ctxState=${ctxState} /><div class="phone-card-line phone-approval-meta">${meta}</div>`;
  const label = `${name} ${ask.title}${ask.why ? (ask.plan ? `, because: ${ask.why}` : `: ${ask.why}`) : ''}`;
  return html`<${Card} accent="key" class="phone-now-card phone-approval-card" role="group" aria-label=${label}>
    <div class="phone-card-row">
      <${Avatar} bot glyph="🤖" badge="🔑" />
      ${onMore
        ? html`<button data-ui-exempt type="button" class="phone-card-text" aria-label=${moreLabel || `Open ${name}'s request in Mail`} onClick=${onMore}>${text}</button>`
        : html`<div class="phone-card-text">${text}</div>`}
      ${left !== null && html`<${StatePill} tone="key" title="Declined automatically when this runs out">${expired ? 'timing out' : countdown(left)}<//>`}
    </div>
    ${ask.slugs.length > 0 && html`<div class=${`phone-approval-slugs${onMore ? ' phone-approval-more' : ''}`} aria-label="Permissions" onClick=${onMore || undefined}>${ask.slugs.map((slug) => html`<code key=${slug} class="phone-approval-slug">${slug}</code>`)}</div>`}
    ${facts.length > 0 && html`<div class="phone-approval-facts" tabindex="0">${facts.map((line) => html`<div key=${line}>${line}</div>`)}</div>`}
    ${facts.length === 0 && ask.why && html`<div class=${`phone-approval-why${onMore ? ' phone-approval-more' : ''}`} onClick=${onMore || undefined}>${ask.plan ? `“${ask.why}”` : ask.why}</div>`}
    ${left !== null && html`<div class="phone-approval-timing">
      <span>${expired ? 'Declining…' : html`Auto-denies in <b>${countdown(left)}</b>`}</span>
      ${waitLeft !== null && html`<span>${extendable ? `agent waits ${countdown(waitLeft)}` : 'agent stops waiting then'}</span>`}
    </div>`}
    <${ApprovalButtons} request=${request} fetchImpl=${fetchImpl} notify=${notify} decide=${decide} now=${now} />
    ${!extendable && !expired && ceilingSecs > 0 && html`<div class="phone-approval-note">Can't be extended: the agent asked to wait ${waitWords(ceilingSecs)}.</div>`}
  <//>`;
}

// DecisionAnswer answers a decision: a note to send with the pick, every
// option as a full-width button (the recommended one ★ and primary), and
// Dismiss. onDone(label) runs once it is sent, with the option's label, or ''
// for a dismissal. Now's ⋯ sheet and Mail's reader show it.
// onDraft(note, busy) tells a sheet holding it what would be lost and
// whether an answer is on its way, so it can guard its close.
export function DecisionAnswer({ decision, fetchImpl, notify, onDone, onDraft = null }) {
  const [busy, setBusy] = useState(0);
  const [note, setNote] = useState('');
  useEffect(() => { setBusy(0); setNote(''); onDraft?.('', false); }, [decision.id]);
  // Reported as it changes, not a render later: a Back right after a
  // keystroke must find the note.
  const draft = (nextNote, nextBusy) => onDraft?.(nextNote, !!nextBusy);
  const fetchWith = fetchImpl || ((...args) => globalThis.fetch(...args));
  const run = async (key, act, sent, failure) => {
    setBusy(key);
    draft(note, true);
    try {
      await act();
      onDone(sent);
    } catch (error) {
      notify(`${failure}: ${error?.message || error}`, true);
      setBusy(0);
      draft(note, false);
    }
  };
  return html`<${Input} class="phone-decision-note" placeholder="Add a note (optional)" aria-label="Note to send with your choice"
      value=${note} disabled=${!!busy} onInput=${(event) => { setNote(event.currentTarget.value); draft(event.currentTarget.value, busy); }} />
    <div class="phone-decision-options">
      ${decision.options.map((option, i) => {
        const recommended = i + 1 === decision.recommended;
        return html`<${Button} key=${option} class=${`phone-btn${recommended ? ' phone-btn-pri' : ''}`} disabled=${!!busy}
          title=${recommended ? 'The agent recommends this one' : undefined}
          onClick=${() => run(i + 1, () => answerDecision(fetchWith, decision.id, i + 1, note), option, 'That decision could not be sent')}>
          ${busy === i + 1 ? 'Sending…' : html`${recommended && html`<span class="phone-star" aria-label="recommended">★</span> `}${option}`}
        <//>`;
      })}
      <${Button} class="phone-btn" disabled=${!!busy} title="No longer relevant: take it off the list without answering; the agent is told"
        onClick=${() => run('dismiss', () => postDismiss(fetchWith, [decision.id]), '', 'That decision could not be dismissed')}>
        ${busy === 'dismiss' ? 'Dismissing…' : 'Dismiss'}<//>
    </div>`;
}

// DecisionSheet is a decision in full, behind its card's ⋯ (or a tap on the
// card): the question and the whole DecisionForm, every file in its gallery.
// view opens the viewer on the thumbnail that was tapped.
export function DecisionSheet({ decision, from = '', fetchImpl, notify, close, view = null }) {
  const question = decision.subject || 'Decision';
  // A note written and not sent is asked about before Back or ✕ drops it.
  const draft = useRef({ note: '', busy: false });
  const root = useRef(null);
  const guard = useDraftGuard(() => !!draft.current.note.trim(), () => draft.current.busy,
    () => root.current?.querySelector('.phone-decision-note'));
  // Close comes first: the sheet focuses its first button, and that must not
  // be an answer a stray Enter would send.
  return html`<div ref=${root} class="phone-decision-sheet">
    <div class="phone-sheet-head">
      <${SheetTitle}>${question}<//>
      <button data-ui-exempt type="button" class="phone-sheet-close" aria-label="Close" onClick=${requestClosePhoneSheet}>✕</button>
    </div>
    ${from && html`<p class="phone-sheet-sub">from ${from}</p>`}
    <${DecisionForm} decision=${decision} fetchImpl=${fetchImpl} notify=${notify} from=${from} view=${view} keys=${false}
      onDone=${() => close()} onDraft=${(note, busy) => { draft.current = { note, busy }; }} />
    ${guard.asking && html`<${DiscardAsk} what="your note" guard=${guard} close=${close} />`}
  </div>`;
}

// PhoneDecisionCard is a decision an agent put to the operator: who asks, the
// question, the recommended option (★) and another as buttons, and ⋯ for the
// rest. A pick on the card goes without a note.
export function PhoneDecisionCard({ decision, fetchImpl, notify, from = '', steward = false }) {
  const [busy, setBusy] = useState(0);
  const question = decision.subject || 'Decision';
  async function choose(choice) {
    setBusy(choice);
    try {
      await answerDecision(fetchImpl, decision.id, choice);
    } catch (error) {
      notify(`That decision could not be sent: ${error?.message || error}`, true);
      setBusy(0);
    }
  }
  const more = (view = null) => openPhoneSheet({ label: question, Body: DecisionSheet, props: { decision, from, fetchImpl, notify, view } });
  return html`<${Card} accent="ask" class="phone-now-card" role="group" aria-label=${`Decision: ${question}`}>
    <div class="phone-card-row">
      ${steward ? html`<${Avatar} bot glyph="✦" />` : html`<${Avatar} bot glyph="🤖" badge="❓" />`}
      <div class="phone-card-text"><${Who} name=${from || 'An agent'} sub="decide" /><div class="phone-card-line">${question}</div></div>
    </div>
    <${DecisionThumbs} decision=${decision} max=${4} onOpen=${(attachment) => more(attachment)} />
    <${ButtonRow} class="phone-decision-choices" buttons=${[
      ...cardOptions(decision).map((option) => ({
        key: `o${option.choice}`, disabled: !!busy, title: option.recommended ? `${option.label} (the agent recommends this one)` : option.label,
        // A long label ends in an ellipsis inside its own button; the title has it whole.
        label: busy === option.choice ? 'Sending…' : html`${option.recommended && html`<span class="phone-star" aria-label="recommended">★</span> `}<span class="phone-btn-text">${option.label}</span>`,
        ariaLabel: option.recommended ? `${option.label} (recommended)` : undefined,
        onClick: () => choose(option.choice),
      })),
      { key: 'more', label: '⋯', grow: false, ariaLabel: 'All options, a note, or dismiss', disabled: !!busy, onClick: () => more() },
    ]} />
  <//>`;
}

// AskCard is an agent waiting on the operator in its terminal: what it asks,
// and Open. A hold on it opens the agent's menu (onMenu).
export function AskCard({ agent, onOpen, onMenu = null }) {
  const { holding, handlers } = useHold(onMenu ? () => onMenu(agent) : null);
  return html`<${Card} accent="q" class=${`phone-now-card phone-holdable${holding ? ' phone-holding' : ''}`} role="group" aria-label=${`${agent.name} is asking`} ...${handlers}>
    <div class="phone-card-row">
      <${Avatar} bot glyph=${agent.steward ? '✦' : '🤖'} badge=${agent.steward ? '' : '❓'} />
      <div class="phone-card-text"><${Who} name=${agent.name} sub=${agent.group} ctxState=${agent.ctxState ?? null} />
        <div class="phone-card-line">${agent.detail ? `Asking: ${agent.detail}` : 'is asking you'}</div></div>
      <${Button} class="phone-btn" onClick=${() => onOpen(agent)}>Open<//>
    </div>
  <//>`;
}
