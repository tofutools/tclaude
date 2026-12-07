// decision-form.js -- a decision an agent put to the operator
// (`notify-human --option ...`), wherever it is answered:
//
//   DecisionPreview  the compact card the Steward's chat, a detached window
//                    and other narrow places show: the question clamped to a
//                    few lines, a strip of the attached images, a file count,
//                    the recommended option and one more as one-click
//                    answers, and Open. The card (or a thumbnail) opens the
//                    full form.
//   DecisionForm     the full form: the whole text, every attached file (the
//                    images as a gallery that opens the Messages tab's
//                    attachment viewer, with ‹ › across them; other files
//                    with View when the viewer reads them, and Download), the
//                    options as radio cards (★ the agent's recommendation,
//                    1-9 pick one), a note, and Dismiss / Later / Send.
//   openDecisionForm the form in a dialog over the page; the phone shows the
//                    same form in its sheet, the To decide window inline.
//
// Only Download downloads: a thumbnail, a tile and View open the viewer,
// which shows the file from its route without navigating to it.

import { h, render } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { AttachmentViewer, viewerKind } from './attachment-viewer.js';
import { messageFileSource } from './attachment-source.js';
import { postDismiss } from './decision-dismiss.js';
import { attachmentSize, messageAttachments } from './human-attachments.js';
import { Dialog } from './ui-dialog.js';
import { shellConfirm } from './shell-state.js';
import { useGuardedOverlayClose } from './management-overlay.js';
import { Button, Textarea } from './ui-components.js';

const html = htm.bind(h);

// answerDecision sends the operator's pick (1-based) on a decision an agent
// put to them, with an optional note. It throws when the server refuses it.
export async function answerDecision(fetchImpl, id, choice, note = '') {
  const response = await fetchImpl('/api/human-messages/reply', {
    method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id, choice, body: String(note || '').trim() }),
  });
  if (!response.ok) throw new Error((await response.text?.()) || `${response.status}`);
}

const shown = (attachment) => !!(attachment?.previewable || attachment?.video);

// decisionFiles splits a decision's files into the media the gallery shows
// (images and videos) and the other files; all keeps their order, for the
// viewer's ‹ › and a document that references an image beside it.
export function decisionFiles(decision) {
  const all = messageAttachments(decision);
  return { all, media: all.filter(shown), files: all.filter((attachment) => !shown(attachment)) };
}

// filesLabel names what is attached: "3 images, 1 file".
export function filesLabel({ media, files }) {
  const parts = [];
  if (media.length) parts.push(`${media.length} ${media.length === 1 ? 'image' : 'images'}`);
  if (files.length) parts.push(`${files.length} ${files.length === 1 ? 'file' : 'files'}`);
  return parts.join(', ');
}

// previewOptions are the one-click answers a compact card shows: the
// recommended option first, then the first other one, and how many more the
// form holds.
export function previewOptions(decision, max = 2) {
  const all = (decision.options || []).map((label, i) => ({ label, choice: i + 1, recommended: i + 1 === decision.recommended }));
  const picked = [...all.filter((option) => option.recommended), ...all.filter((option) => !option.recommended)].slice(0, max);
  return { picked, more: all.length - picked.length };
}

function MediaThumb({ source, attachment }) {
  if (attachment.video) return html`<span class="decision-thumb-video" aria-hidden="true">▶</span>`;
  return html`<img src=${source.href(attachment)} alt="" loading="lazy" decoding="async" />`;
}

// DecisionThumbs is the compact card's strip: up to max images, then +N, and
// the count of other files. onOpen(attachment) opens the form on that image
// (null for +N).
export function DecisionThumbs({ decision, max = 3, onOpen }) {
  const split = decisionFiles(decision);
  if (!split.all.length) return null;
  const source = messageFileSource(decision.id);
  const thumbs = split.media.slice(0, max);
  const more = split.media.length - thumbs.length;
  const open = (attachment) => (event) => { event.stopPropagation(); onOpen(attachment); };
  return html`<div class="decision-thumbs">
    ${thumbs.map((attachment) => html`<button data-ui-exempt type="button" class="decision-thumb" key=${attachment.id}
      title=${attachment.filename || 'attached image'} aria-label=${`View ${attachment.filename || 'the attached image'}`}
      onClick=${open(attachment)}><${MediaThumb} source=${source} attachment=${attachment} /></button>`)}
    ${more > 0 && html`<button data-ui-exempt type="button" class="decision-thumb decision-thumb-more"
      aria-label=${`${more} more ${more === 1 ? 'image' : 'images'}: open the decision`} onClick=${open(null)}>+${more}</button>`}
    ${split.files.length > 0 && html`<span class="decision-thumb-files">📄 ${split.files.length} ${split.files.length === 1 ? 'file' : 'files'}</span>`}
  </div>`;
}

// DecisionPreview is a decision as a compact card. A one-click answer goes
// without a note; the form (onOpen) has the note and every option.
export function DecisionPreview({ decision, fetchImpl, notify, from = '', onOpen = null }) {
  const [busy, setBusy] = useState(0);
  const fetchWith = fetchImpl || ((...args) => globalThis.fetch(...args));
  const open = (attachment = null) => (onOpen || ((view) => openDecisionForm({ decision, from, fetchImpl, notify, view })))(attachment);
  const question = decision.subject || 'Decision';
  const { picked, more } = previewOptions(decision);
  async function choose(choice) {
    setBusy(choice);
    try {
      await answerDecision(fetchWith, decision.id, choice);
    } catch (error) {
      notify(`That decision could not be sent: ${error?.message || error}`, true);
      setBusy(0);
    }
  }
  // The card opens the form, except where a control inside it was used.
  const onCard = (event) => { if (!event.target.closest('button, a, input, textarea')) open(); };
  return html`<div class="companion-decision decision-preview" role="group" aria-label=${`Decision: ${question}`} onClick=${onCard}>
    <div class="decision-preview-head">
      <span class="decision-preview-kind">◆ Decide</span>${from && html`<span class="companion-decision-from">${from}</span>`}
      <${Button} size="sm" class="decision-preview-open" title="Open the whole decision: every file, every option and a note" onClick=${() => open()}>Open ⤢<//>
    </div>
    <b class="decision-preview-question">${question}</b>
    ${decision.body && decision.body !== decision.subject && html`<p class="decision-preview-body">${decision.body}</p>`}
    <${DecisionThumbs} decision=${decision} onOpen=${open} />
    <div class="companion-decision-options">
      ${picked.map((option) => html`<${Button} key=${option.choice} size="sm" variant=${option.recommended ? 'primary' : ''}
        class=${option.recommended ? 'companion-primary' : ''} disabled=${!!busy}
        title=${option.recommended ? 'The agent recommends this one: send it now, without a note' : 'Send this choice now, without a note'}
        onClick=${() => choose(option.choice)}>${busy === option.choice ? 'Sending…' : html`${option.recommended && html`<span class="companion-decision-rec">★</span> `}${option.label}`}<//>`)}
      ${more > 0 && html`<${Button} size="sm" variant="ghost" class="decision-preview-more" disabled=${!!busy} onClick=${() => open()}>+${more} more…<//>`}
    </div>
  </div>`;
}

function FileRow({ decision, attachment, onView }) {
  const source = messageFileSource(decision.id);
  const filename = attachment.filename || 'attachment';
  return html`<div class="decision-file ui-card ui-inset">
    <span class="decision-file-icon" aria-hidden="true">▣</span>
    <span class="decision-file-name"><strong>${filename}</strong>
      <span>${attachmentSize(attachment.size_bytes)} · ${attachment.content_type || 'file'}</span></span>
    ${viewerKind(attachment) && html`<${Button} size="sm" onClick=${() => onView(attachment)}>View<//>`}
    <a class="ui-btn ui-sm" href=${source.href(attachment)} download=${filename} title="Download this agent-published file">Download</a>
  </div>`;
}

// DecisionForm is the whole decision. onDone(label) runs once it is
// answered, with the option's label, or '' for a dismissal; onLater closes it
// unanswered (omitted where there is nothing to close). onDraft(note, busy)
// tells a container what a close would lose. view opens the viewer on that
// file at once (a thumbnail the operator clicked).
export function DecisionForm({ decision, fetchImpl, notify, from = '', onDone = () => {}, onLater = null, onDraft = null, view = null, keys = true }) {
  const [choice, setChoice] = useState(0);
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState('');
  const [viewing, setViewing] = useState(view);
  useEffect(() => { setChoice(0); setNote(''); setBusy(''); setViewing(view); onDraft?.('', false); }, [decision.id]);
  const fetchWith = fetchImpl || ((...args) => globalThis.fetch(...args));
  const split = decisionFiles(decision);
  const source = messageFileSource(decision.id);
  const options = decision.options || [];
  const asker = from || decision.from_title || 'the agent';
  const draft = (nextNote, nextBusy) => onDraft?.(nextNote, !!nextBusy);
  const run = async (key, act, sent, failure) => {
    setBusy(key);
    draft(note, true);
    try {
      await act();
      notify(sent ? `Sent “${sent}” to ${asker}` : `Dismissed; ${asker} is told`, false);
      onDone(sent);
    } catch (error) {
      notify(`${failure}: ${error?.message || error}`, true);
      setBusy('');
      draft(note, false);
    }
  };
  const send = () => choice && run('send', () => answerDecision(fetchWith, decision.id, choice, note), options[choice - 1], 'That decision could not be sent');
  const dismiss = () => run('dismiss', () => postDismiss(fetchWith, [decision.id]), '', 'That decision could not be dismissed');
  // 1-9 picks an option, anywhere in the form but the note.
  const onKeyDown = (event) => {
    // Not while the attachment viewer is up over the form: its keys are its own.
    if (!keys || busy || viewing || event.ctrlKey || event.metaKey || event.altKey || event.target.closest?.('textarea, input[type="text"]')) return;
    const n = Number(event.key);
    if (Number.isInteger(n) && n >= 1 && n <= options.length) { event.preventDefault(); setChoice(n); }
  };
  const group = `decision-${decision.id}`;
  return html`<div class="decision-form" data-decision=${decision.id} onKeyDown=${onKeyDown}>
    ${decision.body && decision.body !== decision.subject && html`<p class="decision-form-body">${decision.body}</p>`}
    ${split.all.length > 0 && html`<div class="decision-form-files" role="group" aria-label="Attached files">
      <div class="ui-eyebrow">Attachments · ${filesLabel(split)}</div>
      ${split.media.length > 0 && html`<div class="decision-gallery">
        ${split.media.map((attachment) => html`<button data-ui-exempt type="button" class="decision-tile ui-card ui-inset" key=${attachment.id}
          aria-label=${`View ${attachment.filename || 'the attached image'}`} onClick=${() => setViewing(attachment)}>
          <span class="decision-tile-img"><${MediaThumb} source=${source} attachment=${attachment} /></span>
          <span class="decision-tile-cap"><span>${attachment.filename || 'image'}</span><span>${attachmentSize(attachment.size_bytes)}</span></span>
        </button>`)}
      </div>`}
      ${split.files.map((attachment) => html`<${FileRow} key=${attachment.id} decision=${decision} attachment=${attachment} onView=${setViewing} />`)}
    </div>`}
    <fieldset class="decision-choices" disabled=${!!busy}>
      <legend class="ui-eyebrow">Your answer</legend>
      ${options.map((option, i) => {
        const recommended = i + 1 === decision.recommended;
        return html`<label key=${option} class=${`decision-choice${choice === i + 1 ? ' selected' : ''}`}>
          <input type="radio" name=${group} value=${i + 1} checked=${choice === i + 1} onChange=${() => setChoice(i + 1)} />
          <span class="decision-choice-label">${option}</span>
          ${recommended && html`<span class="decision-rec ui-tag ui-tag-warn" title="The agent recommends this one">★ recommended</span>`}
          ${keys && i < 9 && html`<kbd class="decision-choice-key" aria-hidden="true">${i + 1}</kbd>`}
        </label>`;
      })}
    </fieldset>
    <label class="ui-eyebrow decision-note-label" for=${`${group}-note`}>Note to ${asker} (optional)</label>
    <${Textarea} id=${`${group}-note`} class="decision-note" rows="3" value=${note} disabled=${!!busy}
      placeholder="Anything to add with your choice…"
      onInput=${(event) => { setNote(event.currentTarget.value); draft(event.currentTarget.value, busy); }} />
    <div class="decision-form-actions">
      <${Button} variant="ghost" class="decision-dismiss" disabled=${!!busy} title="No longer relevant: take it off the list without answering; the agent is told"
        onClick=${dismiss}>${busy === 'dismiss' ? 'Dismissing…' : 'Dismiss'}<//>
      <span class="spacer"></span>
      ${onLater && html`<${Button} disabled=${!!busy} title="Close it unanswered; it stays to decide" onClick=${onLater}>Later<//>`}
      <${Button} variant="primary" class="decision-send" disabled=${!!busy || !choice}
        title=${choice ? `Send “${options[choice - 1]}” to ${asker}` : 'Pick an option first'} onClick=${send}>
        ${busy === 'send' ? 'Sending…' : choice ? `Send “${clip(options[choice - 1])}”` : 'Send'}<//>
    </div>
    ${viewing && html`<${AttachmentViewer} source=${source} attachment=${viewing} attachments=${split.all}
      surface=${`decision-${decision.id}`} onClose=${() => setViewing(null)} />`}
  </div>`;
}

function clip(text, max = 28) {
  const value = String(text || '');
  return value.length > max ? `${value.slice(0, max - 1)}…` : value;
}

// DecisionDialog is the form in a dialog. A note written and not sent is
// asked about before a close drops it.
export function DecisionDialog({ decision, fetchImpl, notify, from = '', view = null, confirm = confirmDiscard, onClose }) {
  const note = useRef('');
  const [busy, setBusy] = useState(false);
  const guard = useGuardedOverlayClose();
  const asker = from || decision.from_title || '';
  return html`<${Dialog} id="decision-form-modal" dialogClass="cron-create-modal decision-dialog" onClose=${onClose} guard=${guard}
    title=${decision.subject || 'Decision'} busy=${busy} dirty=${() => !!note.current.trim()} confirmDiscard=${confirm}>
    ${asker && html`<p class="decision-form-from">◆ Decision from <b>${asker}</b></p>`}
    <${DecisionForm} decision=${decision} fetchImpl=${fetchImpl} notify=${notify} from=${asker} view=${view}
      onDraft=${(text, sending) => { note.current = text; setBusy(sending); }}
      onDone=${onClose} onLater=${() => { void guard.requestClose(); }} />
  <//>`;
}

// confirmDiscard asks before a close drops a note written and not sent.
function confirmDiscard() {
  return shellConfirm({
    title: 'Discard your note?', body: 'The decision stays to decide; the note you wrote is dropped.', okLabel: 'Discard',
  });
}

// The open form's close, while one is up: one decision form at a time.
let openClose = null;

// openDecisionForm shows the form in a dialog over the page, mounted on the
// page's body so no window or card it was opened from clips it. A second
// open while one is up (a double click) keeps the first.
export function openDecisionForm({ decision, fetchImpl, notify, from = '', view = null, onClosed = null, confirm = confirmDiscard, doc = globalThis.document }) {
  if (openClose) return openClose;
  const host = doc.createElement('div');
  host.className = 'decision-dialog-host';
  doc.body.appendChild(host);
  const close = () => {
    if (openClose !== close) return;
    openClose = null;
    render(null, host);
    host.remove();
    onClosed?.();
  };
  openClose = close;
  render(html`<${DecisionDialog} decision=${decision} fetchImpl=${fetchImpl} notify=${notify} from=${from} view=${view} confirm=${confirm} onClose=${close} />`, host);
  return close;
}
