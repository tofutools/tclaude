// chat-tab-waiting.js -- the page of every thread that waits for somebody:
// first those that wait for the operator, the longest waiting first.

import { h } from 'preact';
import htm from 'htm';
import { Choices } from './chat-tab-choices.js';
import { Ended } from './chat-tab-question.js';
import { useConfirms } from './chat-tab-confirms.js';
import { Proposed } from './chat-tab-propose.js';
import { AsyncLoadState } from './async-load-state.js';
import { WaitingThere } from './chat-tab-there.js';
import { Avatar, TaskFor } from './chat-tab-posts.js';
import { asYou, authorName, canPickIn, OPERATOR, youOf, postTitle, shownLine, waitedFor, threadStatus, untoldText, waitsForYou, calledHere } from './chat-tab-model.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

const placeOf = (channel) => (channel.kind === 'direct' ? 'Direct message' : `${channel.private ? '🔒' : '#'} ${channel.name}`);

function WaitingRow({ row, picks, onOpen }) {
  // The question itself, where the daemon names it; else what the thread is of.
  const post = row.question || row.first;
  const yours = waitsForYou(row);
  const title = asYou(post.title || postTitle(post.body), post.mentions) || post.files?.map((file) => file.filename).join(', ') || 'A question';
  const facts = [placeOf(row.channel), row.name, post.author === OPERATOR ? 'you' : calledHere(post.author, post.author_name), waitedFor(row.updated_at)].filter(Boolean).join(' · ');
  return html`<li class=${`chat-waiting-row${yours ? ' chat-waiting-yours' : ''}`}>
    <${Avatar} post=${post} />
    <div class="chat-waiting-text"><div class="chat-waiting-title">${title}</div><${TaskFor} start=${row.first?.task_for && (row.start || row.first.task_for)} /><div class="chat-waiting-facts">${facts}</div>
      ${!yours && html`<div class="chat-waiting-on"><span class="ui-tag ui-tag-accent">${untoldText(row) ? threadStatus(row).text : `waits for ${calledHere(row.waits_for.id, row.waits_for.name)}`}</span></div>`}
      ${yours && post.choices && html`<${Choices} key=${post.id} post=${post} picks=${canPickIn(row.channel) ? picks : null} onWords=${() => onOpen(row.channel.id, row.thread)} />`}
      ${yours && !post.choices && post.question && picks && canPickIn(row.channel) && html`<${Ended} post=${post} picks=${picks} />`}</div>
    <${Button} size="sm" class="chat-waiting-open" variant=${yours ? 'primary' : ''} aria-label=${`Open: ${title}`} onClick=${() => onOpen(row.channel.id, row.thread)}>Open<//>
  </li>`;
}

// ConfirmRow is a thread that somebody thinks is done: what it was, and what was done.
function ConfirmRow({ row, actions, several, onOpen }) {
  const title = shownLine({ ...row.first, state: row });
  const facts = [`${row.proposed.by.name} thinks it is done`, placeOf(row.channel), waitedFor(row.proposed.at)].filter(Boolean).join(' · ');
  const note = several.note(row);
  const going = !!several.going?.has(row.thread);
  return html`<li class=${`chat-waiting-row chat-waiting-confirm${going ? ' chat-confirm-going' : ''}`}>
    ${several.tick(row, title)}
    <${Avatar} post=${row.proposal || { author: row.proposed.by.id, author_name: row.proposed.by.name }} />
    <div class="chat-waiting-text"><div class="chat-waiting-title">${title}</div><${TaskFor} start=${row.first?.task_for && (row.start || row.first.task_for)} />
      ${row.proposal && html`<div class="chat-waiting-did">${shownLine(row.proposal)}</div>`}
      ${row.last && html`<div class="chat-waiting-did chat-waiting-later"><b>${row.last.author === OPERATOR ? youOf(row.last) : authorName(row.last)}:</b> ${shownLine(row.last)}</div>`}
      <div class="chat-waiting-facts">${facts}</div>
      ${note && html`<div class="chat-confirm-note">${note}</div>`}
      ${!going && html`<${Proposed} bare thread=${row} id=${row.thread} actions=${actions} />`}</div>
    <${Button} size="sm" class="chat-waiting-open" aria-label=${`Open: ${title}`} onClick=${() => onOpen(row.channel.id, row.thread)}>Open<//>
  </li>`;
}

export function WaitingPane({ waiting, picks = null, confirms = null, actions = null, there = null, onShow = null, onOpen, onBack, onRetry, onClick = null }) {
  const { phase, error, rows, confirm = [], more, moreConfirm } = waiting;
  const elsewhere = !!there?.view.value.rows.length;
  const list = (some) => html`<ul class="chat-waiting-list">${some.map((row) => html`<${WaitingRow} key=${row.thread} row=${row} picks=${picks} onOpen=${onOpen} />`)}</ul>`;
  const yours = rows.filter(waitsForYou);
  const several = useConfirms(confirms, confirm, { more: moreConfirm });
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
      ${yours.length ? list(yours) : !confirm.length && !elsewhere && html`<p class="ui-empty chat-none">Nothing waits for you.</p>`}
      ${!confirm.length && several.bar}
      ${confirm.length > 0 && html`<h3 class=${`ui-eyebrow${yours.length ? ' chat-waiting-heading' : ' chat-waiting-first'}`}>To confirm</h3>
        ${several.bar}
        <ul class="chat-waiting-list">${confirm.map((row) => html`<${ConfirmRow} key=${row.thread} row=${row} actions=${actions} several=${several} onOpen=${onOpen} />`)}</ul>
        ${moreConfirm && html`<p class="chat-waiting-more">There are more to confirm. They show when these are.</p>`}`}
      ${elsewhere && html`<${WaitingThere} there=${there} onOpen=${onShow} notify=${actions.notify} first=${!yours.length && !confirm.length} />`}
      ${others.length > 0 && html`<h3 class="ui-eyebrow chat-waiting-heading">Waiting for somebody else</h3>${list(others)}`}
      ${more && html`<p class="chat-waiting-more">There are more. They show when these are answered.</p>`}
    </div>`}
  </section>`;
}
