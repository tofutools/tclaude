// chat-tab-waiting.js -- the page of every thread that waits for somebody:
// first those that wait for the operator, the longest waiting first.

import { h } from 'preact';
import htm from 'htm';
import { Choices } from './chat-tab-choices.js';
import { AsyncLoadState } from './async-load-state.js';
import { Avatar } from './chat-tab-posts.js';
import { canPickIn, OPERATOR, postTitle, waitedFor, waitsForYou } from './chat-tab-model.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

const placeOf = (channel) => (channel.kind === 'direct' ? 'Direct message' : `${channel.private ? '🔒' : '#'} ${channel.name}`);

function WaitingRow({ row, picks, onOpen }) {
  // The question itself, where the daemon names it; else what the thread is of.
  const post = row.question || row.first;
  const yours = waitsForYou(row);
  const title = post.title || postTitle(post.body) || post.files?.map((file) => file.filename).join(', ') || 'A question';
  const facts = [placeOf(row.channel), post.author === OPERATOR ? 'you' : post.author_name, waitedFor(row.updated_at)].filter(Boolean).join(' · ');
  return html`<li class=${`chat-waiting-row${yours ? ' chat-waiting-yours' : ''}`}>
    <${Avatar} post=${post} />
    <div class="chat-waiting-text"><div class="chat-waiting-title">${title}</div><div class="chat-waiting-facts">${facts}</div>
      ${!yours && html`<div class="chat-waiting-on"><span class="ui-tag ui-tag-accent">waits for ${row.waits_for.name}</span></div>`}
      ${yours && post.choices && html`<${Choices} key=${post.id} post=${post} picks=${canPickIn(row.channel) ? picks : null} onWords=${() => onOpen(row.channel.id, row.thread)} />`}</div>
    <${Button} size="sm" variant=${yours ? 'primary' : ''} aria-label=${`Open: ${title}`} onClick=${() => onOpen(row.channel.id, row.thread)}>Open<//>
  </li>`;
}

export function WaitingPane({ waiting, picks = null, onOpen, onBack, onRetry }) {
  const { phase, error, rows, more } = waiting;
  const list = (some) => html`<ul class="chat-waiting-list">${some.map((row) => html`<${WaitingRow} key=${row.thread} row=${row} picks=${picks} onOpen=${onOpen} />`)}</ul>`;
  const yours = rows.filter(waitsForYou);
  // Not in what the operator is not in, such as direct messages between agents.
  const others = rows.filter((row) => !waitsForYou(row) && !row.channel.along);
  return html`<section class="chat-pane chat-channel-pane" aria-label="Waiting for you">
    <div class="chat-head">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      <h2 class="chat-title">Waiting for you</h2>
      <span class="chat-facts">every open question to you, the longest waiting first</span>
    </div>
    ${phase !== 'ready' && html`<${AsyncLoadState} label="Questions" retry=${onRetry} request=${{ phase, hasLoaded: false, error: error?.message || null }} />`}
    ${phase === 'ready' && error && html`<p class="chat-stale" role="status">No news at the moment: ${error.message}. Trying again.</p>`}
    ${phase === 'ready' && html`<div class="chat-waiting">
      ${yours.length ? list(yours) : html`<p class="ui-empty chat-none">Nothing waits for you.</p>`}
      ${others.length > 0 && html`<h3 class="ui-eyebrow chat-waiting-heading">Waiting for somebody else</h3>${list(others)}`}
      ${more && html`<p class="chat-waiting-more">There are more. They show when these are answered.</p>`}
    </div>`}
  </section>`;
}
