// chat-tab-waiting.js -- the page of every thread that waits for somebody:
// first those that wait for the operator, the longest waiting first.

import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { Choices } from './chat-tab-choices.js';
import { Ended } from './chat-tab-question.js';
import { useConfirms } from './chat-tab-confirms.js';
import { BackMessage, LaterLine } from './chat-tab-back.js';
import { Proposed } from './chat-tab-propose.js';
import { AsyncLoadState } from './async-load-state.js';
import { WaitingThere } from './chat-tab-there.js';
import { Avatar, TaskFor } from './chat-tab-posts.js';
import { asYou, canPickIn, CHAT_WAITING, OPERATOR, postTitle, shownLine, waitedFor, threadStatus, untoldText, waitsForYou, calledHere, shortAuthor } from './chat-tab-model.js';
import { untilText } from './chat-tab-mute.js';
import { NodePill } from './cell-parts.js';
import { actionsThere, MachineFilter, MachineLines, MoreThere, placeOf, timeOf } from './chat-tab-waiting-far.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);


// node is the machine that a row is of, when the list has several. asOf is for one that is away: when
// it was read. Nothing can be done with it then.
const Facts = ({ node, asOf, children }) => html`<div class="chat-waiting-facts">${node && html`<${NodePill} node=${node} /> `}${children}${asOf && ` · as of ${asOf}`}</div>`;

function WaitingRow({ row, picks, onOpen, node = null, asOf = '', open = false }) {
  // The question itself, where the daemon names it; else what the thread is of.
  const post = row.question || row.first;
  const yours = waitsForYou(row);
  const title = asYou(post.title || postTitle(post.body), post.mentions) || post.files?.map((file) => file.filename).join(', ') || 'A question';
  const facts = [placeOf(row.channel), row.name, post.author === OPERATOR ? 'you' : calledHere(post.author, post.author_name), waitedFor(row.updated_at), row.muted_until && `muted ${untilText({ until: row.muted_until })}`].filter(Boolean).join(' · ');
  return html`<li class=${`chat-waiting-row${yours ? ' chat-waiting-yours' : ''}${open ? ' chat-waiting-beside' : ''}`} aria-current=${open ? 'true' : null}>
    <${Avatar} post=${post} />
    <div class="chat-waiting-text"><div class="chat-waiting-title">${title}</div><${TaskFor} start=${row.first?.task_for && (row.start || row.first.task_for)} /><${Facts} node=${node} asOf=${asOf}>${facts}<//>
      ${!yours && html`<div class="chat-waiting-on"><span class="ui-tag ui-tag-accent">${untoldText(row) ? threadStatus(row).text : `waits for ${calledHere(row.waits_for.id, row.waits_for.name)}`}</span></div>`}
      ${yours && post.choices && html`<${Choices} key=${post.id} post=${post} picks=${canPickIn(row.channel) ? picks : null} onWords=${() => onOpen(row.channel.id, row.thread)} />`}
      ${yours && !post.choices && post.question && picks && canPickIn(row.channel) && html`<${Ended} post=${post} picks=${picks} />`}</div>
    <${Button} size="sm" class="chat-waiting-open" disabled=${!!asOf} variant=${yours ? 'primary' : ''} aria-label=${`Open: ${title}`} onClick=${() => onOpen(row.channel.id, row.thread)}>Open<//>
  </li>`;
}

// A row of another machine is confirmed by itself.
const ALONE = { tick: () => null, note: () => '', going: null };

// ConfirmRow is a thread that somebody thinks is done: what it was, and what was done.
function ConfirmRow({ row, actions, several = ALONE, onOpen, node = null, asOf = '', open = false }) {
  const title = shownLine({ ...row.first, state: row });
  const facts = [`${row.proposed.by.name} thinks it is done`, placeOf(row.channel), waitedFor(row.proposed.at), row.muted_until && `muted ${untilText({ until: row.muted_until })}`].filter(Boolean).join(' · ');
  const note = several.note(row);
  const going = !!several.going?.has(row.thread);
  return html`<li class=${`chat-waiting-row chat-waiting-confirm${going ? ' chat-confirm-going' : ''}${open ? ' chat-waiting-beside' : ''}`} aria-current=${open ? 'true' : null}>
    ${several.tick(row, title)}
    <${Avatar} post=${row.proposal || { author: row.proposed.by.id, author_name: row.proposed.by.name }} />
    <div class="chat-waiting-text"><div class="chat-waiting-title">${title}</div><${TaskFor} start=${row.first?.task_for && (row.start || row.first.task_for)} />
      ${row.proposal && html`<div class="chat-waiting-did">${shownLine(row.proposal)}</div>`}
      ${row.last && html`<div class="chat-waiting-did chat-waiting-later"><b>${shortAuthor(row.last)}:</b> ${shownLine(row.last)}</div>`}
      <${Facts} node=${node} asOf=${asOf}>${facts}<//>
      ${note && html`<div class="chat-confirm-note">${note}</div>`}
      ${!going && html`<${Proposed} bare thread=${row} id=${row.thread} actions=${actions} />`}</div>
    <${Button} size="sm" class="chat-waiting-open" disabled=${!!asOf} aria-label=${`Open: ${title}`} onClick=${() => onOpen(row.channel.id, row.thread)}>Open<//>
  </li>`;
}

export function WaitingPane({ waiting, picks = null, confirms = null, actions = null, there = null, onShow = null, onOpen, onBack, onRetry, onClick = null, merged = null, farPicks = null, phone = false, onMute = null }) {
  const { phase, error, rows: all, confirm: allConfirm = [], more, moreConfirm, back } = waiting;
  // What is muted until later waits in one line.
  const isLater = (row) => !!row.muted_until;
  const rows = all.filter((row) => !isLater(row));
  const confirm = allConfirm.filter((row) => !isLater(row));
  const later = { rows: all.filter((row) => isLater(row) && !row.channel.along), confirm: allConfirm.filter(isLater) };
  const several = useConfirms(confirms, confirm, { more: moreConfirm });
  const [picked, setPicked] = useState('');
  const together = !!merged?.on.value;
  const self = together ? merged.self.value : null;
  // One that went from the list is not looked at alone any more.
  const only = together && [self?.id, ...merged.nodes.value.map(({ id }) => id)].includes(picked) ? picked : '';
  const seen = (id) => !only || only === id;
  const onceThere = (some) => (together ? merged.once(some) : some);
  const nowThere = (some) => onceThere(some).filter((row) => !isLater(row));
  const laterThere = (some) => onceThere(some).filter(isLater);
  const thereRows = there?.view.value.rows || [];
  const elsewhere = seen(self?.id) && !!there && (nowThere(thereRows).length > 0 || there.view.value.more > 0);
  const untils = seen(self?.id) ? [...later.rows, ...later.confirm, ...laterThere(thereRows)].map((row) => row.muted_until) : [];
  const list = (some) => html`<ul class="chat-waiting-list">${some.map(({ row, ...of }) => html`<${WaitingRow} key=${row.thread} row=${row} picks=${picks} onOpen=${onOpen} ...${of} />`)}</ul>`;
  // farOf are the rows of the other machines, each with what it needs to be one of the list.
  const farOf = (part, of) => (together ? merged.shownNodes.value : []).filter(({ node }) => seen(node.id)).flatMap(({ node, rows: has, closed, at }) => has[part].map((row) => ({
    row, node, open: merged.item.value === row.thread, asOf: closed ? timeOf(at) : '', onOpen: () => onShow({ page: CHAT_WAITING, item: row.thread }), ...of(row, row.answerable && !closed),
  })));
  const own = (some) => (seen(self?.id) ? some.map((row) => ({ row, node: self })) : []);
  // Among several machines the one that has waited longest is first, whichever it is on.
  const longest = (some, since) => (together ? some.sort((a, b) => Date.parse(since(a.row)) - Date.parse(since(b.row))) : some);
  const mine = rows.filter(waitsForYou);
  const yours = longest([...own(mine), ...farOf('questions', (row, may) => ({ picks: may ? farPicks : null }))], (row) => row.updated_at);
  const toConfirm = longest([...own(confirm).map((one) => ({ ...one, actions, several })), ...farOf('confirm', (row, may) => ({ actions: may ? actionsThere(merged, row, actions.notify) : null }))], (row) => row.proposed.at);
  // Not in what the operator is not in, such as direct messages between agents.
  const others = rows.filter((row) => !waitsForYou(row) && !row.channel.along);
  return html`<section class="chat-pane chat-channel-pane" aria-label="Waiting for you" tabindex="-1" onClick=${onClick}>
    <div class="chat-head">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      <h2 class="chat-title">Waiting for you</h2>
      <span class="chat-facts">what you are asked, the longest waiting first</span>
    </div>
    ${phase !== 'ready' && html`<${AsyncLoadState} label="Questions" retry=${onRetry} request=${{ phase, hasLoaded: false, error: error?.message || null }} />`}
    ${phase === 'ready' && error && html`<p class="chat-stale" role="status">No news at the moment: ${error.message}. Trying again.</p>`}
    ${phase === 'ready' && html`<div class="chat-waiting">
      ${together && phone && self && html`<${MachineFilter} self=${self} own=${mine.length + confirm.length} merged=${merged} only=${only} onOnly=${setPicked} />`}
      ${together && html`<${MachineLines} merged=${merged} phone=${phone} />`}
      <${BackMessage} back=${back} onSeen=${actions?.backSeen} onMute=${onMute} onOpen=${(where) => (onShow || (({ channel, thread }) => onOpen(channel, thread)))(where)} />
      ${yours.length ? list(yours) : !toConfirm.length && !elsewhere && !back?.rows.length && !(together && merged.shownNodes.value.some(({ closed, at }) => !closed && !at)) && html`<p class="ui-empty chat-none">Nothing waits for you.</p>`}
      ${together && html`<${MoreThere} merged=${merged} part="questions" only=${only} />`}
      ${!confirm.length && several.bar}
      ${toConfirm.length > 0 && html`<h3 class=${`ui-eyebrow${yours.length ? ' chat-waiting-heading' : ' chat-waiting-first'}`}>To confirm</h3>
        ${several.bar}
        <ul class="chat-waiting-list">${toConfirm.map(({ row, ...of }) => html`<${ConfirmRow} key=${row.thread} row=${row} onOpen=${onOpen} ...${of} />`)}</ul>
        ${together && html`<${MoreThere} merged=${merged} part="confirm" only=${only} />`}
        ${moreConfirm && html`<p class="chat-waiting-more">There are more to confirm. They show when these are.</p>`}`}
      ${elsewhere && html`<${WaitingThere} there=${there} onOpen=${onShow} notify=${actions.notify} once=${nowThere} first=${!yours.length && !toConfirm.length} />`}
      <${LaterLine} untils=${untils}>
        ${later.rows.length > 0 && list(later.rows.map((row) => ({ row, node: self })))}
        ${later.confirm.length > 0 && html`<ul class="chat-waiting-list">${later.confirm.map((row) => html`<${ConfirmRow} key=${row.thread} row=${row} node=${self} actions=${actions} onOpen=${onOpen} />`)}</ul>`}
        ${there && html`<${WaitingThere} plain there=${there} onOpen=${onShow} notify=${actions?.notify} once=${laterThere} />`}<//>
      ${seen(self?.id) && others.length > 0 && html`<h3 class="ui-eyebrow chat-waiting-heading">Waiting for somebody else</h3>${list(others.map((row) => ({ row, node: self })))}`}
      ${more && html`<p class="chat-waiting-more">There are more. They show when these are answered.</p>`}
    </div>`}
  </section>`;
}
