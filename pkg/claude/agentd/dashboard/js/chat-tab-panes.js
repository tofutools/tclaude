// chat-tab-panes.js -- the open channel, and the thread beside it.

import { h } from 'preact';
import { useEffect, useRef } from 'preact/hooks';
import htm from 'htm';
import { AsyncLoadState } from './async-load-state.js';
import { channelMark } from './chat-tab-list.js';
import { PostList, PostRow, ThreadStatus } from './chat-tab-posts.js';
import { OPERATOR } from './chat-tab-model.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

function FeedState({ feed, label, onRetry }) {
  const { phase, error } = feed.view.value;
  if (phase !== 'ready') {
    return html`<${AsyncLoadState} label=${label} retry=${onRetry} request=${{ phase, hasLoaded: false, error: error?.message || null }} />`;
  }
  return error ? html`<p class="chat-stale" role="status">No news at the moment: ${error.message}. Trying again.</p>` : null;
}

// channelFacts is the line beside a channel's name.
export function channelFacts(channel, snapshot) {
  const group = (snapshot?.groups || []).find((entry) => entry.name === channel.group);
  const members = group?.members?.length;
  const maker = channel.created_by === OPERATOR ? 'you'
    : (snapshot?.agents || []).find((agent) => agent.agent_id === channel.created_by)?.title;
  return [
    channel.kind === 'topic' && channel.group && `under ${channel.group}`,
    channel.private ? 'private' : 'open',
    !channel.private && members !== undefined && `${members} ${members === 1 ? 'member' : 'members'}`,
    channel.kind === 'topic' && maker && `made by ${maker}`,
    channel.read_only && 'archived, read only',
  ].filter(Boolean).join(' · ');
}

export function ChannelPane({ channel, feed, snapshot, openThread, onThread, onBack, onRetry }) {
  return html`<section class="chat-pane chat-channel-pane" aria-label=${channel ? `Channel ${channel.name}` : 'Channel'}>
    <div class="chat-head">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      ${channel && html`<h2 class="chat-title"><span aria-hidden="true">${channelMark(channel)} </span>${channel.name}</h2>
        <span class="chat-facts">${channelFacts(channel, snapshot)}</span>`}
    </div>
    ${channel?.description && html`<p class="chat-description">${channel.description}</p>`}
    <${FeedState} feed=${feed} label="Posts" onRetry=${onRetry} />
    ${feed.view.value.phase === 'ready' && html`<${PostList} feed=${feed} label=${`Posts in ${channel?.name || 'the channel'}`} openThread=${openThread} onThread=${onThread}
      empty=${html`<p class="ui-empty chat-none">Nothing here yet.</p>`} />`}
  </section>`;
}

export function ThreadPane({ feed, onClose, onRetry }) {
  const { first, phase, posts } = feed.view.value;
  const count = first?.state?.replies ?? posts.length;
  // The focus goes along: in a narrow window the button that opened the thread
  // is out of sight, and Esc is for whoever has the focus.
  const pane = useRef(null);
  useEffect(() => { pane.current?.focus({ preventScroll: true }); }, []);
  return html`<section class="chat-pane chat-thread-pane" aria-label="Thread" tabindex="-1" ref=${pane}>
    <div class="chat-head">
      <h2 class="chat-title">Thread</h2>
      ${first?.state && html`<${ThreadStatus} thread=${first.state} />`}
      <${Button} size="sm" class="chat-close" onClick=${onClose} aria-label="Close the thread" title="Close the thread (Esc)">✕<//>
    </div>
    <${FeedState} feed=${feed} label="Thread" onRetry=${onRetry} />
    ${phase === 'ready' && html`<${PostList} feed=${feed} label="Replies" since=${first?.created_at}
      before=${first && html`<div class="chat-first"><${PostRow} post=${first} />
        <div class="chat-day" role="separator"><span>${count ? `${count} ${count === 1 ? 'reply' : 'replies'}` : 'No replies yet'}</span></div></div>`} />`}
  </section>`;
}
