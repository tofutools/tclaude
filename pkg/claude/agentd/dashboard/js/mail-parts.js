// mail-parts.js — the Messages panes' building blocks, driven by props so
// this node's mail client (mail-island.js) and the fused Messages view
// (fused-mail.js) render the same folders, rows, pager, filters and reader
// headers. Each view keeps its own data and actions and configures these
// with what it can do: the fused view adds a node pill to each row and
// disables what the owning node does not allow from here.
import { Fragment, h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { focusRow } from './mail-keynav.js';
import { idTooltip, relTime, shortAgentId } from './helpers.js';
import { attachmentHref, attachmentSize, bodilessNotice, messageAttachments } from './human-attachments.js';
import { ImageAttachmentPreview } from './image-preview-overlay.js';
import { AudioAttachmentPreview, VideoAttachmentPreview } from './video-preview-overlay.js';
import { MarkdownAttachment } from './markdown-attachment.js';
import { ROSTER_MAX } from './fused-mail-model.js';
import { dismissedNote, postDismiss } from './decision-dismiss.js';
import { DecisionDialog } from './decision-form.js';
import { MessageDownloadMenu } from './message-download-menu.js';
import { openHumanReplyModal } from './message-access-dialog-controller.js';
import { LockReason } from './lock-reason.js';
import { Pager } from './pager.js';
import { shellConfirm } from './shell-state.js';
import { allRecipientLabel, counterparty, senderLabel } from './mail-labels.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

export function Progress({ progress }) {
  const pct = progress.total ? Math.round((progress.done / progress.total) * 100) : 0;
  return html`<${Fragment}><span class="mail-progress-label">${progress.verb} ${progress.done} / ${progress.total}…</span>
    <span class="mail-progress grow"><span class="mail-progress-fill" style=${`width:${pct}%`}></span></span></${Fragment}>`;
}

// LoadMore ends a server-paged folder list: "Show more" for the next page,
// or — once the list holds the most one roster read returns — a hint to
// narrow it with the filter instead.
export function LoadMore({ shown, total, busy, what, onMore, nested = false }) {
  if (shown >= ROSTER_MAX) {
    return html`<div class=${`mailbox-load-more capped${nested ? ' nested' : ''}`}>${shown} of ${total} shown · filter to narrow</div>`;
  }
  return html`<${Button} size="sm" class=${`mailbox-load-more${nested ? ' nested' : ''}`} disabled=${busy}
    title=${`Load the next page of ${what}`} onClick=${onMore}>Show more · ${shown} of ${total}<//>`;
}

const ATTACHMENT_ICONS = {
  file: html`<path d="m21.4 11.6-8.9 8.9a6 6 0 0 1-8.5-8.5l9.7-9.7a4 4 0 0 1 5.7 5.7l-9.7 9.7a2 2 0 0 1-2.8-2.8l8.9-8.9" />`,
  image: html`<rect x="3" y="3" width="18" height="18" rx="2" />
    <circle cx="8" cy="8" r="1.5" /><path d="m3 17 5-5 4 4 4-6 5 7" />`,
  video: html`<rect x="3" y="5" width="13" height="14" rx="2" /><path d="m16 10 5-3v10l-5-3z" />`,
  audio: html`<path d="M9 18V5l12-2v13" /><circle cx="6" cy="18" r="3" /><circle cx="18" cy="16" r="3" />`,
};

export function MessageAttachmentIndicator({ attachments }) {
  if (!attachments.length) return null;
  const counts = { file: 0, image: 0, video: 0, audio: 0 };
  for (const attachment of attachments) {
    const mime = String(attachment.content_type || '').toLowerCase();
    // Type counts include media the browser may not be able to preview.
    const kind = attachment.video || mime.startsWith('video/') ? 'video'
      : attachment.audio || mime.startsWith('audio/') ? 'audio'
      : attachment.previewable || mime.startsWith('image/') ? 'image' : 'file';
    counts[kind] += 1;
  }
  const kinds = Object.keys(counts).filter((kind) => counts[kind]);
  const noun = (kind, n) => (kind === 'audio' ? `audio file${n === 1 ? '' : 's'}` : `${kind}${n === 1 ? '' : 's'}`);
  const label = kinds.map((kind) => `${counts[kind]} ${noun(kind, counts[kind])}`).join(', ');
  return html`<span class="mail-row-attachments" role="img" title=${label} aria-label=${label}>
    ${kinds.map((kind) => html`<span key=${kind} class="mail-row-attachment-type" data-type=${kind} aria-hidden="true">
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"
        stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${ATTACHMENT_ICONS[kind]}</svg>
      <span class="mail-row-attachment-count">${counts[kind]}</span>
    </span>`)}
  </span>`;
}

export function LinkifiedBody({ text }) {
  const source = String(text ?? '');
  const urlRe = /https?:\/\/[^\s<>"']+/g;
  const parts = [];
  let last = 0;
  let match;
  while ((match = urlRe.exec(source)) !== null) {
    if (match.index > last) parts.push(source.slice(last, match.index));
    let url = match[0];
    let trail = '';
    for (;;) {
      const ch = url[url.length - 1];
      if (".,;:!?'\"".includes(ch)) { trail = ch + trail; url = url.slice(0, -1); continue; }
      if (ch === ')' || ch === ']') {
        const open = ch === ')' ? '(' : '[';
        if (url.split(ch).length > url.split(open).length) { trail = ch + trail; url = url.slice(0, -1); continue; }
      }
      break;
    }
    if (url) parts.push(html`<a href=${url} target="_blank" rel="noopener noreferrer">${url}</a>`);
    if (trail) parts.push(trail);
    last = match.index + match[0].length;
  }
  if (last < source.length) parts.push(source.slice(last));
  return html`<${Fragment}>${parts}</${Fragment}>`;
}

// MessageAttachments lists a message's files under the reader body — a
// notification's published files, or the files that came with agent mail —
// each with its image, video or audio preview, download link, size and Markdown
// viewer. Every Messages reader (this node's, a peer's, the fused view) uses
// it for every kind of message, so the file affordances stay one component.
// label names where the files came from; the default is the notification's.
export function MessageAttachments({ message, label = 'Agent file', downloadTitle = 'Download this agent-published file' }) {
  const attachments = messageAttachments(message);
  if (!attachments.length) return null;
  return html`<${Fragment}>${attachments.map((attachment, index) => html`
    <div class="mail-attachment ui-card ui-inset" key=${attachment.url || attachment.id || index}>
      <${ImageAttachmentPreview} messageID=${message.id} attachment=${attachment} siblings=${attachments} surface="messages" />
      <${VideoAttachmentPreview} messageID=${message.id} attachment=${attachment} siblings=${attachments} surface="messages" />
      <${AudioAttachmentPreview} messageID=${message.id} attachment=${attachment} siblings=${attachments} surface="messages" />
      <span class="ui-eyebrow mail-attachment-label">${label}</span>
      <a href=${attachmentHref(message, attachment)}
        download=${attachment.filename || ''} title=${downloadTitle}>⤓ ${attachment.filename || 'attachment'}</a>
      <span class="mail-attachment-size">${attachmentSize(attachment.size_bytes)}</span>
      <${MarkdownAttachment} messageID=${message.id} attachment=${attachment}
        siblings=${attachments} surface="messages" />
    </div>`)}</${Fragment}>`;
}

// AgentMailAttachments is MessageAttachments for agent mail: the files an
// operator or agent sent with a message, or a startup briefing's uploads.
export function AgentMailAttachments({ message }) {
  return html`<${MessageAttachments} message=${message} label="Attached file"
    downloadTitle="Download this file that came with the message" />`;
}

export function HeaderRow({ label, children }) {
  if (children == null || children === '') return null;
  return html`<div class="mail-hrow"><span class="mail-hlabel">${label}</span><span class="mail-hval">${children}</span></div>`;
}

export function RecipientNames({ recipients }) {
  if (!recipients?.length) return null;
  return html`<${Fragment}>${recipients.map((recipient, index) => html`<${Fragment} key=${recipient.conv_id || index}>
    ${index > 0 ? ', ' : ''}${recipient.title ? `${recipient.title} ` : ''}<span class="mail-cid"
      title=${idTooltip(recipient.agent_id, recipient.conv_id)}>${recipient.agent_id
        ? shortAgentId(recipient.agent_id, recipient.conv_id) : shortAgentId('', recipient.conv_id)}</span>
  </${Fragment}>`)}</${Fragment}>`;
}

export function messageDeliveryState(message) {
  if (message.forward_state === 'queued' || message.forward_state === 'handoff') return 'forwarded to ' + message.forwarded_to;
  if (message.forward_state === 'refused') return 'forwarding refused';
  if (message.forward_state === 'accepted') return 'delivered';
  if (message.nudge_discarded_at) return 'discarded while offline';
  if (message.delivered_at) return 'delivered';
  if (message.direction === 'out') return 'undelivered';
  return '';
}

// FolderRow is one sidebar folder: a lead control (checkbox, expand caret or
// spacer), then the folder button with its icon, name, tags, total and unread
// badge. total null leaves the count out.
export function FolderRow({
  id, icon, label, title, tags = null, total, totalTitle, unread = 0, active = false,
  lead = null, className = '', nested = false, disabled = false, onSelect,
}) {
  const cls = `mailbox-row${className ? ` ${className}` : ''}${nested ? ' nested' : ''}`;
  return html`<div class=${cls}>${lead || html`<span class="mail-box-check-spacer"></span>`}<button data-ui-exempt
    class=${`mailbox${active ? ' active' : ''}${unread ? ' has-unread' : ''}`}
    data-id=${id} title=${title} disabled=${disabled}
    aria-current=${active ? 'true' : undefined}
    onClick=${(event) => { focusRow(event.currentTarget); onSelect(); }}>
    <span class="mailbox-icon">${icon}</span>
    <span class="mailbox-name">${label}</span>
    ${tags}
    ${total !== null && html`<span class="mailbox-count" title=${totalTitle}>${total}</span>`}
    ${unread ? html`<span class="mailbox-unread ui-badge ui-badge-accent">${unread > 99 ? '99+' : unread}</span>` : null}
  </button></div>`;
}

// FolderCaret expands or collapses a group folder's member folders.
export function FolderCaret({ expanded, disabled = false, group, onToggle }) {
  return html`<button type="button" data-ui-exempt class="mail-group-caret" data-group=${group} aria-expanded=${String(expanded)}
    disabled=${disabled}
    title=${expanded ? 'Collapse members' : 'Expand members'}
    onClick=${onToggle}>${expanded ? '▾' : '▸'}</button>`;
}

// SectionToggle is a foldable sidebar heading, such as "All agent mailboxes
// (12)" with its folded unread badge.
export function SectionToggle({ expanded, label, unread = 0, onToggle, className = '' }) {
  return html`<button type="button" data-ui-exempt class=${`mailbox-section mailbox-section-toggle${className ? ` ${className}` : ''}${unread ? ' has-unread' : ''}`}
    aria-expanded=${String(expanded)}
    title=${expanded ? 'Collapse the agent list' : 'Expand the agent list'}
    onClick=${onToggle}><span class="mailbox-section-caret">${expanded ? '▾' : '▸'}</span>
    ${label}
    ${unread > 0 && html` <span class="mailbox-unread ui-badge ui-badge-accent">${unread > 99 ? '99+' : unread}</span>`}</button>`;
}

// MessageHead names a row's parties: sender → recipient in an aggregate
// folder (all, a group), else the other party with the direction.
export function MessageHead({ message, aggregate }) {
  if (aggregate) {
    const sender = senderLabel(message);
    return html`<${Fragment}>
      ${sender && html`<span class="mail-row-party" title=${message.from_conv ? idTooltip(message.from_agent, message.from_conv) : undefined}>${sender}</span>`}
      <span class="mail-row-arrow">→</span>
      <span class="mail-row-party" title=${message.to_conv ? idTooltip(message.to_agent, message.to_conv) : undefined}>${allRecipientLabel(message)}</span>
    </${Fragment}>`;
  }
  const outgoing = message.direction === 'out';
  const party = counterparty(message);
  const conv = outgoing ? message.to_conv : message.from_conv;
  const agent = outgoing ? message.to_agent : message.from_agent;
  return html`<${Fragment}><span class=${`mail-dir ${outgoing ? 'out' : 'in'}`} title=${outgoing ? 'sent' : 'received'}>${outgoing ? '→' : '←'}</span>
    ${party && html`<span class="mail-row-party" title=${conv ? idTooltip(agent, conv) : undefined}>${party}</span>`}</${Fragment}>`;
}

// MailRow is one message in the list: select checkbox, the row (unread dot,
// lead such as a node pill, parties, group, time, subject and attachments)
// and its delete button. canDelete false keeps the 🗑 in place, disabled,
// with deleteTitle saying why.
export function MailRow({
  id, message, kind, aggregate, preview, lead = null, active = false, checked = false, busy = false,
  onCheck, onSelect, onDelete, canDelete = true, deleteTitle = 'Delete this message',
}) {
  const unread = !message.read;
  return html`<div class="mail-row-wrap" data-key=${id} data-kind=${kind}>
    <input name="mail-msg-check" type="checkbox" class="mail-msg-check" data-id=${id} checked=${checked}
      disabled=${busy} title="Select message"
      onChange=${(event) => onCheck(event.currentTarget.checked)} />
    <button data-ui-exempt class=${`mail-row${active ? ' active' : ''}${unread ? ' unread' : ''}`}
      data-id=${id} aria-current=${active ? 'true' : undefined}
      onClick=${(event) => { focusRow(event.currentTarget); onSelect(); }}>
      <span class="mail-row-top">
        ${unread && html`<span class="mail-row-dot" title="unread">●</span>`}
        ${lead}
        <${MessageHead} message=${message} aggregate=${aggregate} />
        ${message.group && html`<span class="mail-row-group">${message.group}</span>`}
        <span class="mail-row-time">${relTime(message.created_at)}</span>
      </span>
      <span class="mail-row-subject-line">
        <span class="mail-row-subject">${preview}</span>
        <${MessageAttachmentIndicator} attachments=${messageAttachments(message)} />
      </span>
    </button>
    <${Button} size="sm" icon=${true} variant="ghost danger" class="mail-row-del" data-id=${id}
      title=${deleteTitle} disabled=${busy || !canDelete}
      onClick=${onDelete}>🗑<//>
  </div>`;
}

// SelectAll ticks or clears every message on the page.
export function SelectAll({ checked, onChange }) {
  return html`<label title="Select / deselect every message on this page"><input name="mail-select-all" type="checkbox" class="mail-select-all"
    checked=${checked} onChange=${(event) => onChange(event.currentTarget.checked)} /> all</label>`;
}

export const PAGE_SIZES = [25, 50, 100, 200];

// MailPager steps through a folder's pages and picks the page size. note
// follows the page position (the fused view says where its pages end).
export function MailPager({ id, hidden = false, page, pages, pageSize, onPage, onPageSize, note = '', stepping = 0 }) {
  return html`<${Pager} id=${id} prefix="mail-pager" hidden=${hidden} page=${page} pages=${pages} onPage=${onPage} note=${note} stepping=${stepping}
    sizes=${PAGE_SIZES} pageSize=${pageSize} onPageSize=${onPageSize} sizeClass="mail-page-size" sizeTitle="Messages per page" />`;
}

// MailFilters is the folder filter above the sidebar and the message filter
// above the list, with its count and clear button.
export function MailFilters({
  boxId, boxPlaceholder, boxValue, onBoxInput, onBoxKeyDown,
  id, placeholder, value, onInput, onKeyDown, countId, countText, clearId, onClear,
}) {
  return html`<${Fragment}>
    <input id=${boxId} type="text" class="mail-sidebar-filter"
      placeholder=${boxPlaceholder}
      autocomplete="off" spellcheck=${false} value=${boxValue}
      onInput=${(event) => onBoxInput(event.currentTarget.value)}
      onKeyDown=${onBoxKeyDown} />
    <div class="mail-list-filter">
      <input id=${id} type="text"
        placeholder=${placeholder}
        autocomplete="off" spellcheck=${false} value=${value}
        onInput=${(event) => onInput(event.currentTarget.value)}
        onKeyDown=${onKeyDown} />
      <span class="filter-count" id=${countId}>${countText}</span>
      <button data-ui-exempt class="clear-filter" id=${clearId} title="Clear filter"
        aria-label="Clear message filter" onClick=${(event) => {
          const input = event.currentTarget.closest('.mail-list-filter')?.querySelector('input');
          onClear();
          input?.focus();
        }}>×</button>
    </div>
  </${Fragment}>`;
}

// MailFooterToggles are the sidebar's scope toggles. idPrefix keeps two
// mail clients on one page from sharing element IDs.
export function MailFooterToggles({ idPrefix, busy = false, showRetired, showEmpty, showPrevGens, onRetired, onEmpty, onPrevGens }) {
  return html`<${Fragment}>
    <label class="mail-sidebar-foot"
      title="Show folders for retired agents, and include their messages in the “All agent messages” firehose">
      <input type="checkbox" id=${`${idPrefix}-show-retired`} checked=${showRetired}
        disabled=${busy} onChange=${(event) => onRetired(event.currentTarget.checked)} /> show retired agents
    </label>
    <label class="mail-sidebar-foot" title="Show folders for agents that have never sent or received a message">
      <input type="checkbox" id=${`${idPrefix}-show-empty`} checked=${showEmpty}
        disabled=${busy} onChange=${(event) => onEmpty(event.currentTarget.checked)} /> show agents without messages
    </label>
    <label class="mail-sidebar-foot"
      title="Show folders for previous (superseded) generations of agents — past conversations left behind by a reincarnate / /clear. Only hides the folders in this list; no messages are hidden.">
      <input type="checkbox" id=${`${idPrefix}-show-prev-gens`} checked=${showPrevGens}
        disabled=${busy} onChange=${(event) => onPrevGens(event.currentTarget.checked)} /> show previous generations
    </label>
  </${Fragment}>`;
}

// MailGutters are the drag handles between the three panes (mail-resize.js).
export function MailGutters() {
  return html`<${Fragment}>
    <div class="mail-gutter" data-boundary="sidebar-list"
      title="Drag to resize · double-click to reset"></div>
    <div class="mail-gutter" data-boundary="list-reader"
      title="Drag to resize · double-click to reset"></div>
  </${Fragment}>`;
}

// MessageHeaders is the reader's subject line and From / To / Cc / Group /
// Date / Status block. extra adds rows after Date, such as the fused view's
// Node.
export function MessageHeaders({ message, extra = null }) {
  const when = message.created_at ? new Date(message.created_at).toLocaleString() : '';
  let to = message.to_recipients?.length ? html`<${RecipientNames} recipients=${message.to_recipients} />` : null;
  if (!to && (message.to_title || message.to_conv)) to = html`<${Fragment}>${message.to_title ? `${message.to_title} ` : ''}${message.to_conv && html`<span class="mail-cid"
    title=${idTooltip(message.to_agent, message.to_conv)}>${shortAgentId(message.to_agent, message.to_conv)}</span>`}</${Fragment}>`;
  const deliveryState = messageDeliveryState(message);
  const stateBits = html`<${Fragment}>${message.read ? 'read' : html`<span class="mail-state-unread">unread</span>`}${deliveryState
    ? html`<${Fragment}> · <span class=${deliveryState === 'delivered' ? '' : 'mail-state-pending'}>${deliveryState}</span></${Fragment}>` : null}</${Fragment}>`;
  return html`<div class="mail-reader-head"><div class="mail-subject">${message.subject || '(no subject)'} <span class="mail-id">#${message.id}</span></div>
    <div class="mail-headers">
      ${message.operator_authored
        ? html`<${HeaderRow} label="From">${senderLabel(message)}</${HeaderRow}>`
        : message.from_conv && html`<${HeaderRow} label="From">${message.from_title ? `${message.from_title} ` : ''}<span class="mail-cid"
          title=${idTooltip(message.from_agent, message.from_conv)}>${shortAgentId(message.from_agent, message.from_conv)}</span></${HeaderRow}>`}
      <${HeaderRow} label="To">${to}</${HeaderRow}>
      ${message.cc_recipients?.length > 0 && html`<${HeaderRow} label="Cc"><${RecipientNames} recipients=${message.cc_recipients} /></${HeaderRow}>`}
      <${HeaderRow} label="Group">${message.group || ''}</${HeaderRow}><${HeaderRow} label="Date">${when}</${HeaderRow}>
      ${extra}
      <${HeaderRow} label="Status">${stateBits}</${HeaderRow}>
    </div>
  </div>`;
}

// MessageBody is the reader's body: links clickable, everything else text.
// agentMail swaps the notification's bodiless notice for agent mail's: a
// message sent with only a file attached.
export function MessageBody({ message, agentMail = false }) {
  const notice = bodilessNotice(message) && (agentMail ? 'No message text — see the attached file.' : bodilessNotice(message));
  return html`<div class="mail-reader-body">${notice
    ? html`<span class="notification-bodiless">${notice}</span>`
    : html`<${LinkifiedBody} text=${message.body || ''} />`}</div>`;
}

// SAFE_AGENT admits only a plain agent ID into a terminal request.
const SAFE_AGENT = /^agt_[A-Za-z0-9]{4,64}$/;

// openProcessCardRun opens a waiting card's run in Groups.
export async function openProcessCardRun(message, { doc = globalThis.document } = {}) {
  doc?.querySelector?.('nav [data-tab="groups"]')?.click();
  const { openRunInProcesses } = await import('./groups-process-indicators.js');
  openRunInProcesses(message.group, message.process_run, { doc });
}

// ProcessCardRun names a waiting card's process as a link to its run.
export function ProcessCardRun({ message }) {
  if (!message?.process_card || !message.process_run) return null;
  return html`<div class="mail-process-run">In <${Button} size="sm" variant="link" data-process-run-link=${message.process_run}
    title="Open the run in Groups" onClick=${() => openProcessCardRun(message)}>${message.from_title || 'its run'}<//></div>`;
}

// DecisionChoices shows a decision an agent put to the operator (notify-human
// --option): one button per option, the agent's recommendation marked, or
// the pick once made. Answering posts the choice through the reply route, so
// the agent gets it as mail. A peer's decision is answered on that node.
export function DecisionChoices({ message, toast, onDone, remote = false, fetchImpl = (...a) => globalThis.fetch(...a) }) {
  const [busy, setBusy] = useState(0);
  // The decision form's dialog, open over the reader.
  const [form, setForm] = useState(false);
  useEffect(() => { setBusy(0); setForm(false); }, [message.id]);
  const options = Array.isArray(message.options) ? message.options : [];
  // A decision is answered back to the agent that asked; without one there
  // is nobody to send the pick to. A process run's decision (a concern that
  // reached the operator) is answered by the daemon, which applies it to the
  // run and tells the run's overseer.
  const process = !!message.process_run && !message.from_conv && !message.from_agent;
  if (options.length < 2 || (!process && !message.from_conv && !message.from_agent && !message.decision && !message.dismissed_at)) return null;
  const runLink = html`<${ProcessCardRun} message=${message} />`;
  if (message.dismissed_at) {
    return html`<div class="mail-decision decided dismissed" role="group" aria-label="Decision">
      <span class="mail-decision-label">${dismissedNote(message)}</span>${runLink}
    </div>`;
  }
  if (message.decision) {
    return html`<div class="mail-decision decided" role="group" aria-label="Decision">
      <span class="mail-decision-label">Decided:</span> <b>${message.decision}</b>${runLink}
    </div>`;
  }
  const choose = async (choice) => {
    setBusy(choice);
    try {
      const res = await fetchImpl('/api/human-messages/reply', {
        method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id: message.id, choice }),
      });
      if (!res.ok) {
        let reason = `HTTP ${res.status}`;
        try { reason = (await res.json())?.error || reason; } catch (_) { /* keep the status */ }
        throw new Error(reason);
      }
      toast?.(process ? `“${options[choice - 1]}” applied to run ${message.process_run}`
        : `Sent “${options[choice - 1]}” to ${message.from_title || 'the agent'}`, false);
      onDone?.();
    } catch (e) {
      setBusy(0);
      toast?.(`Decision failed: ${e?.message || e}`, true);
    }
  };
  const dismiss = async () => {
    setBusy('dismiss');
    try {
      await postDismiss(fetchImpl, [message.id]);
      toast?.(`Dismissed; ${message.from_title || 'the agent'} is told`, false);
      onDone?.();
    } catch (e) {
      setBusy(0);
      toast?.(`Dismiss failed: ${e?.message || e}`, true);
    }
  };
  // A step a person performs that fills in outputs is finished as done in
  // its run, where the fields are, not from the card.
  const card = message.process_card;
  const needsRun = (option) => !!card && (card.outputs || []).length > 0 && (card.passing || []).includes(option);
  return html`<div class="mail-decision" role="group" aria-label="Decide">
    <span class="mail-decision-label">Decide:</span>
    ${options.map((option, i) => {
      if (needsRun(option)) {
        return html`<${Button} key=${option} size="sm" data-process-open-run=${message.process_run}
          title=${`Finishing it as ${option} fills in ${card.outputs.join(', ')}`}
          onClick=${() => openProcessCardRun(message)}>Open in run to fill in ${card.outputs.join(', ')}<//>`;
      }
      const recommended = i + 1 === message.recommended;
      return html`<${Button} key=${option} size="sm" variant=${recommended ? 'primary' : ''} disabled=${!!busy || remote}
        title=${remote ? 'Answer this decision on the node it came from'
          : process ? `Apply this to run ${message.process_run}; its overseer is told`
            : recommended ? 'The agent recommends this one' : 'Send this choice to the agent'}
        onClick=${() => choose(i + 1)}>${busy === i + 1 ? 'Sending…' : option}${recommended ? ' ★' : ''}<//>`;
    })}
    ${!remote && !process && html`<${Button} size="sm" disabled=${!!busy} title="No longer relevant: dismiss without answering; the agent is told"
      onClick=${dismiss}>${busy === 'dismiss' ? 'Dismissing…' : 'Dismiss'}<//>`}
    ${!remote && !process && !card && html`<${Button} size="sm" variant="link" class="mail-decision-open" disabled=${!!busy}
      title="Answer in the decision form: every file, the options and a note"
      onClick=${() => setForm(true)}>Open ⤢<//>`}
    ${form && html`<${DecisionDialog} decision=${message} fetchImpl=${fetchImpl} notify=${toast || (() => {})} from=${message.from_title || ''}
      onClose=${() => { setForm(false); onDone?.(); }} />`}
    ${runLink}
  </div>`;
}

// HumanActions are the reader's buttons for a human notification, one row
// wherever a notification is read (this node's Messages, a peer's page, the
// fused view): reply, focus, mark read/unread, ⤓ download and delete, then
// children (such as an Open on NODE button); before leads the row.
//
// On this node row-action-handler.js runs them (data-act): reply opens the
// reply dialog, focus raises the sender's terminal. A notification that lives
// on another node (peer = { name, exportNode, canAnswer, canMark, canDelete,
// mark(id, read), reply(id, body), remove(id), focus(message) }, each action a
// promise) is answered through that node's routes, reply in the same dialog.
// What the node does not take from here stays in place, disabled, with a 🔒
// saying why.
export function HumanActions({ message, senderLive, harness = '', toast, peer = null, onDone, openReply = openHumanReplyModal, confirm = shellConfirm, before = null, children = null }) {
  const [busy, setBusy] = useState(false);
  useEffect(() => { setBusy(false); }, [message.id, peer?.name]);
  const label = message.from_title || message.from_conv || message.from_agent || 'the agent';
  const markTitle = message.read ? 'Mark this message unread' : 'Mark this message read';
  const markLabel = message.read ? 'mark unread' : 'mark read';
  if (!peer) {
    const fromTarget = message.from_agent || message.from_conv;
    return html`<div class="mail-reader-actions">
      ${before}
      ${message.from_conv && html`<${Fragment}><${Button} size="sm" data-act="msg-reply" data-id=${message.id} data-agent=${message.from_agent || ''}
        data-conv=${message.from_conv} data-label=${message.from_title || message.from_conv} data-subject=${message.subject || ''}
        title="Reply to this agent — opens a dialog to send your answer back">reply<//>
        <${Button} size="sm" data-act="msg-focus" data-id=${message.id} data-conv=${fromTarget} data-label=${message.from_title || message.from_conv}
          data-harness=${harness}
          disabled=${!senderLive} title=${senderLive ? 'Focus this agent’s terminal window and mark the message read' : 'Sending agent is offline — no window to focus'}>focus<//></${Fragment}>`}
      <${Button} size="sm" data-act=${message.read ? 'msg-mark-unread' : 'msg-mark-read'} data-id=${message.id} title=${markTitle}>${markLabel}<//>
      <span class="spacer"></span>
      <${MessageDownloadMenu} message=${message} toast=${toast} />
      <${Button} size="sm" variant="danger" data-act="msg-delete" data-id=${message.id} title="Permanently delete this message">delete<//>
      ${children}
    </div>`;
  }
  const { name } = peer;
  // An older caller names one answer gate for both.
  const canMark = peer.canMark ?? peer.canAnswer;
  // What the node withholds stays in place, disabled, with a 🔒 saying why.
  const keeps = (what) => `${name} keeps ${what} to its own operator: it needs unrestricted trust from ${name}.`;
  const replyLock = peer.canAnswer ? '' : keeps('answering its notifications');
  const markLock = canMark ? '' : `${name} shares its notifications for reading only: marking them read from here needs its node.messages.mark-read.`;
  const deleteLock = peer.remove && peer.canDelete ? '' : keeps('deleting its notifications');
  // Focus opens the sender's terminal here through the federation bridge
  // (never a window on the other host), which decides whether it shares it.
  const focusLock = !peer.focus ? `Focus raises a terminal window on this node; ${name}'s agent opens from its Groups tab.`
    : SAFE_AGENT.test(message.from_agent || '') ? '' : 'This sender has no stable agent ID to open its terminal by.';
  const offline = senderLive === false;
  const fail = (what) => (e) => {
    setBusy(false);
    const reason = e?.message || String(e);
    toast(e?.status === 403 ? `${what}: ${name} does not allow it from here (${reason}).` : `${what} failed: ${reason}`, true);
  };
  const mark = () => {
    setBusy(true);
    const read = !message.read;
    peer.mark(message.id, read).then((res) => {
      // A node on an older build ignores read:false and marks it read.
      if (res && typeof res.read === 'boolean' && res.read !== read) {
        throw Object.assign(new Error(`${name} runs an older build that cannot mark notifications unread`), { status: 409 });
      }
      setBusy(false);
      toast(`Marked ${read ? 'read' : 'unread'} on ${name}`, false);
      onDone?.();
    }).catch(fail(markLabel));
  };
  const reply = () => openReply({
    id: message.id, agent: message.from_agent || '', conv: message.from_conv || '', label, subject: message.subject || '',
    // senderLive is known only where the page shows the owning node's own
    // view; otherwise the node itself refuses an offline sender.
    nodeName: name, online: typeof senderLive === 'boolean' ? senderLive : undefined,
    send: (body) => peer.reply(message.id, body).then(() => { toast(`Replied on ${name}`, false); onDone?.(); }),
  });
  // As on this node, focusing marks the notification read: the human is
  // acting on it.
  const focus = () => {
    void peer.focus(message);
    if (!message.read && canMark) peer.mark(message.id, true).then(() => onDone?.(), () => {});
  };
  const remove = () => confirm({
    title: 'Delete this message?', body: `Permanently deletes this one message on ${name}, read or unread. This cannot be undone.`,
    meta: `#${message.id}`, okLabel: 'Delete', busyLabel: 'Deleting…', action: () => peer.remove(message.id),
  }).then((ok) => { if (ok) { toast(`Deleted on ${name}`, false); onDone?.(); } }, fail('Delete'));
  return html`<div class="mail-reader-actions">
    ${before}
    ${(message.from_conv || message.from_agent) && html`<${Fragment}><${Button} size="sm" data-human="reply" disabled=${!!replyLock}
      title=${replyLock ? undefined : `Reply to this agent on ${name} — opens a dialog to send your answer back`} onClick=${reply}>reply<//><${LockReason} why=${replyLock} />
      <${Button} size="sm" data-human="focus" disabled=${!!focusLock || offline}
        title=${focusLock ? undefined : offline ? 'Sending agent is offline — no terminal to open' : `Open this agent's terminal on ${name} here and mark the message read`} onClick=${focus}>focus<//><${LockReason} why=${focusLock} /></${Fragment}>`}
    <${Button} size="sm" data-human="mark" disabled=${busy || !!markLock}
      title=${markLock ? undefined : `${markTitle} on ${name}`} onClick=${mark}>${markLabel}<//><${LockReason} why=${markLock} />
    <span class="spacer"></span>
    <${MessageDownloadMenu} message=${message} node=${peer.exportNode || ''} toast=${toast} />
    <${Button} size="sm" variant="danger" data-human="delete" disabled=${busy || !!deleteLock}
      title=${deleteLock ? undefined : `Permanently delete this message on ${name}`} onClick=${remove}>delete<//><${LockReason} why=${deleteLock} />
    ${children}
  </div>`;
}
