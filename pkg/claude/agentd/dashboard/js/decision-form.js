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
//                    1-9 pick one), a note, and Dismiss / Later / Send. An
//                    option paired with its picture (`--option-image`) is a
//                    picture card instead, its image large beside the others.
//   DecisionDialog   the form in a dialog over the page, rendered by the card
//                    (or reader) that opens it; the phone shows the same form
//                    in its sheet, the To decide window inline.
//
// Only Download downloads: a thumbnail, a tile and View open the viewer,
// which shows the file from its route without navigating to it.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { AttachmentViewer, viewerKind } from './attachment-viewer.js';
import { messageFileSource } from './attachment-source.js';
import { postDismiss } from './decision-dismiss.js';
import { attachmentSize, messageAttachments } from './human-attachments.js';
import { LinkifiedBody } from './message-text.js';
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

const shown = (attachment) => !!(attachment?.previewable || attachment?.video || attachment?.audio);

// optionPictures is each option's picture (an attached image or video the
// agent paired it with; an audio file shows as a note), or null; [] when no option has one.
export function optionPictures(decision) {
  const ids = decision.option_attachments || [];
  const all = messageAttachments(decision);
  const pictures = (decision.options || []).map((_, i) => all.find((attachment) => ids[i] && attachment.id === ids[i] && shown(attachment)) || null);
  return pictures.some(Boolean) ? pictures : [];
}

// decisionFiles splits a decision's files into the options' pictures, the
// other media the gallery shows (images and videos) and the other files; all
// keeps their order, for the viewer's ‹ › and a document that references an
// image beside it.
export function decisionFiles(decision) {
  const all = messageAttachments(decision);
  const pictures = optionPictures(decision);
  const paired = (attachment) => pictures.includes(attachment);
  return {
    all, pictures,
    media: all.filter((attachment) => shown(attachment) && !paired(attachment)),
    files: all.filter((attachment) => !shown(attachment)),
  };
}

// pictureChoice is the option (1-based) an attachment is the picture of, 0
// when it is none's.
export function pictureChoice(decision, attachment) {
  return attachment ? optionPictures(decision).indexOf(attachment) + 1 : 0;
}

// mediaCounts splits shown media into pictures (images and videos) and audio
// files, for the labels that name them.
export function mediaCounts(media) {
  const audio = media.filter((attachment) => attachment?.audio).length;
  return { images: media.length - audio, audio };
}

// filesLabel names what is attached: "3 images, 1 audio file, 1 file".
export function filesLabel({ media, files }) {
  const parts = [];
  const { images, audio } = mediaCounts(media);
  if (images) parts.push(`${images} ${images === 1 ? 'image' : 'images'}`);
  if (audio) parts.push(`${audio} ${audio === 1 ? 'audio file' : 'audio files'}`);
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
  if (attachment.audio) return html`<span class="decision-thumb-video decision-thumb-audio" aria-hidden="true">♪</span>`;
  return html`<img src=${source.href(attachment)} alt="" loading="lazy" decoding="async" />`;
}

// DecisionThumbs is the compact card's strip: up to max images, then +N, and
// the count of other files. onOpen(attachment) opens the form on that image
// (null for +N). When options have pictures, those come first, each labelled
// with its option, and open the form with that option picked; the other
// images are only counted.
export function DecisionThumbs({ decision, max = 3, onOpen }) {
  const split = decisionFiles(decision);
  if (!split.all.length) return null;
  const source = messageFileSource(decision.id);
  const open = (attachment) => (event) => { event.stopPropagation(); onOpen(attachment); };
  const files = split.files.length > 0 && html`<span class="decision-thumb-files">📄 ${split.files.length} ${split.files.length === 1 ? 'file' : 'files'}</span>`;
  const options = decision.options || [];
  const paired = split.pictures.map((attachment, i) => attachment && { attachment, choice: i + 1 }).filter(Boolean);
  if (paired.length) {
    const shownPairs = paired.slice(0, max);
    const rest = paired.length - shownPairs.length;
    const others = split.media.length;
    return html`<div class="decision-thumbs labelled">
      <div class="decision-option-thumbs">
        ${shownPairs.map(({ attachment, choice }) => {
          const label = options[choice - 1];
          const recommended = choice === decision.recommended;
          return html`<button data-ui-exempt type="button" class="decision-option-thumb" key=${attachment.id}
            title=${`${label}: open the decision with it picked`} aria-label=${`${label}${recommended ? ' (recommended)' : ''}: open the decision with it picked`}
            onClick=${open(attachment)}>
            <span class="decision-option-thumb-img"><${MediaThumb} source=${source} attachment=${attachment} /></span>
            <span class="decision-option-thumb-cap"><i>${choice}</i>${recommended && html`<span class="companion-decision-rec">★</span>`}<span>${label}</span></span>
          </button>`;
        })}
      </div>
      ${(rest > 0 || others > 0 || files) && html`<div class="decision-thumbs-rest">
        ${rest > 0 && html`<span>+${rest} more ${rest === 1 ? 'option' : 'options'} with pictures</span>`}
        ${others > 0 && html`<span>+${others} ${others === 1 ? 'image' : 'images'}</span>`}
        ${files}
      </div>`}
    </div>`;
  }
  const thumbs = split.media.slice(0, max);
  const more = split.media.length - thumbs.length;
  return html`<div class="decision-thumbs">
    ${thumbs.map((attachment) => html`<button data-ui-exempt type="button" class="decision-thumb" key=${attachment.id}
      title=${attachment.filename || 'attached image'} aria-label=${`View ${attachment.filename || 'the attached image'}`}
      onClick=${open(attachment)}><${MediaThumb} source=${source} attachment=${attachment} /></button>`)}
    ${more > 0 && html`<button data-ui-exempt type="button" class="decision-thumb decision-thumb-more"
      aria-label=${`${more} more ${more === 1 ? 'image' : 'images'}: open the decision`} onClick=${open(null)}>+${more}</button>`}
    ${files}
  </div>`;
}

// DecisionPreview is a decision as a compact card. A one-click answer goes
// without a note; the form (onOpen) has the note and every option.
export function DecisionPreview({ decision, fetchImpl, notify, from = '', onOpen = null }) {
  const [busy, setBusy] = useState(0);
  // The open dialog, { view } (the file to show at once, or null), or null.
  const [form, setForm] = useState(null);
  const fetchWith = fetchImpl || ((...args) => globalThis.fetch(...args));
  const open = (attachment = null) => (onOpen ? onOpen(attachment) : setForm((current) => current || { view: attachment }));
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
  // The card opens the form, except where a control inside it was used, or
  // the click came from the open dialog (it renders inside the card).
  const onCard = (event) => { if (!form && !event.target.closest('button, a, input, textarea, label, .modal-overlay')) open(); };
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
    ${form && html`<${DecisionDialog} decision=${decision} fetchImpl=${fetchImpl} notify=${notify} from=${from} view=${form.view}
      onClose=${() => setForm(null)} />`}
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
// file at once (a thumbnail the operator clicked), or, for an option's
// picture, starts with that option picked.
export function DecisionForm({ decision, fetchImpl, notify, from = '', onDone = () => {}, onLater = null, onDraft = null, view = null, keys = true }) {
  const opening = () => { const pick = pictureChoice(decision, view); return { pick, view: pick ? null : view }; };
  const [choice, setChoice] = useState(() => opening().pick);
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState('');
  const [viewing, setViewing] = useState(() => opening().view);
  useEffect(() => { const start = opening(); setChoice(start.pick); setNote(''); setBusy(''); setViewing(start.view); onDraft?.('', false); }, [decision.id]);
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
    // A linked file's player opens inside the form too.
    const overlay = event.target.closest?.('.modal-overlay');
    if (overlay && event.currentTarget.contains(overlay)) return;
    const n = Number(event.key);
    if (Number.isInteger(n) && n >= 1 && n <= options.length) { event.preventDefault(); setChoice(n); }
  };
  const group = `decision-${decision.id}`;
  const pictures = split.pictures;
  const pictured = pictures.filter(Boolean);
  // The viewer steps across the options' pictures from one of them, and
  // across every file from anything else.
  const viewerList = pictured.includes(viewing) ? pictured : split.all;
  const others = split.media.length + split.files.length;
  const choiceCard = (option, i) => {
    const recommended = i + 1 === decision.recommended;
    const picture = pictures[i];
    const parts = html`
      <input type="radio" name=${group} value=${i + 1} checked=${choice === i + 1} onChange=${() => setChoice(i + 1)} />
      <span class="decision-choice-label">${option}</span>
      ${recommended && html`<span class="decision-rec ui-tag ui-tag-warn" title="The agent recommends this one">★ recommended</span>`}
      ${keys && i < 9 && html`<kbd class="decision-choice-key" aria-hidden="true">${i + 1}</kbd>`}`;
    if (!picture) return html`<label key=${option} class=${`decision-choice${choice === i + 1 ? ' selected' : ''}`}>${parts}</label>`;
    return html`<div key=${option} class=${`decision-picture ui-card ui-inset${choice === i + 1 ? ' selected' : ''}`}>
      <label class="decision-picture-pick">
        <span class="decision-picture-img"><${MediaThumb} source=${source} attachment=${picture} /></span>
        <span class="decision-picture-row">${parts}</span>
      </label>
      <button data-ui-exempt type="button" class="decision-picture-zoom" title="View larger"
        aria-label=${`${picture.audio ? 'Play the recording' : 'View the picture'} for ${option}`} onClick=${() => setViewing(picture)}>⤢</button>
    </div>`;
  };
  return html`<div class="decision-form" data-decision=${decision.id} onKeyDown=${onKeyDown}>
    ${decision.body && decision.body !== decision.subject && html`<p class="decision-form-body"><${LinkifiedBody} text=${decision.body} fileLinks=${decision.file_links} /></p>`}
    ${others > 0 && html`<div class="decision-form-files" role="group" aria-label="Attached files">
      <div class="ui-eyebrow">${pictured.length ? 'Other attachments' : 'Attachments'} · ${filesLabel(split)}</div>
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
      ${pictured.length > 0 && html`<div class="decision-pictures">
        ${options.map((option, i) => pictures[i] && choiceCard(option, i))}
      </div>`}
      ${options.map((option, i) => !pictures[i] && choiceCard(option, i))}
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
    ${viewing && html`<${AttachmentViewer} source=${source} attachment=${viewing} attachments=${viewerList}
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
