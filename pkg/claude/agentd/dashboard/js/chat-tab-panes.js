// chat-tab-panes.js -- the open channel, and the thread beside it.

import { h } from 'preact';
import { useEffect, useRef } from 'preact/hooks';
import htm from 'htm';
import { AsyncLoadState } from './async-load-state.js';
import { ChannelMark } from './chat-tab-list.js';
import { Composer } from './chat-tab-composer.js';
import { PostList, PostRow, ThreadStatus } from './chat-tab-posts.js';
import { canWrite, directWith, isDirect, OPERATOR, ownKey } from './chat-tab-model.js';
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
  if (isDirect(channel)) {
    const other = (snapshot?.agents || []).find((agent) => agent.agent_id === directWith(channel.address));
    return !directWith(channel.address) ? 'direct message between two agents' : `direct message${other?.online ? '' : ' · offline'}`;
  }
  const group = (snapshot?.groups || []).find((entry) => entry.name === channel.group);
  const members = group?.members?.length;
  const online = group?.members?.filter((member) => member.online).length;
  const maker = channel.created_by === OPERATOR ? 'you'
    : (snapshot?.agents || []).find((agent) => agent.agent_id === channel.created_by)?.title;
  return [
    channel.kind === 'topic' && channel.group && `under ${channel.group}`,
    channel.private ? 'private' : 'open',
    !channel.private && members !== undefined && `${members} ${members === 1 ? 'member' : 'members'}, ${online} online`,
    channel.kind === 'topic' && maker && `made by ${maker}`,
    channel.read_only && 'archived, read only',
  ].filter(Boolean).join(' · ');
}

// Bottom is where a pane is written in, or why it is not.
function Bottom({ channel, thread = '', placeholder, writing, endRef }) {
  if (!channel) return null;
  if (!canWrite(channel)) {
    const { text } = writing.drafts.of(thread || ownKey(channel)).value;
    return html`<div class="chat-read-only">This channel is archived. It can be read, not written in.
      ${text.trim() && html`<div class="chat-unsent">Not confirmed: <span>${text}</span></div>`}</div>`;
  }
  return html`<${Composer} at=${thread || ownKey(channel)} focusNow=${!thread && isDirect(channel) && !channel.version} channel=${channel.id} thread=${thread} placeholder=${placeholder} ...${writing} onSend=${() => endRef.current?.()} />`;
}

export function ChannelPane({ channel, feed, fresh, snapshot, openThread, onThread, onBack, onRetry, writing, online }) {
  const end = useRef(null);
  return html`<section class="chat-pane chat-channel-pane" aria-label=${channel ? `Channel ${channel.name}` : 'Channel'}>
    <div class="chat-head">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      ${channel && html`<h2 class="chat-title"><${ChannelMark} channel=${channel} online=${online} /> ${channel.name}</h2>
        <span class="chat-facts">${channelFacts(channel, snapshot)}</span>`}
    </div>
    ${channel?.description && html`<p class="chat-description">${channel.description}</p>`}
    <${FeedState} feed=${feed} label="Posts" onRetry=${onRetry} />
    ${feed.view.value.phase === 'ready' && html`<${PostList} feed=${feed} fresh=${fresh} label=${`Posts in ${channel?.name || 'the channel'}`} openThread=${openThread} onThread=${onThread}
      writing=${canWrite(channel) ? writing : null} endRef=${end}
      empty=${html`<p class="ui-empty chat-none">Nothing here yet.</p>`} />
      <${Bottom} channel=${channel} placeholder=${`Message ${isDirect(channel) ? '' : '# '}${channel?.name || ''}`} writing=${writing} endRef=${end} />`}
  </section>`;
}

export function ThreadPane({ feed, onClose, onRetry, writing }) {
  const { first, phase, posts, channel } = feed.view.value;
  const mine = canWrite(channel) ? writing : null;
  const done = !!first?.state?.done;
  const count = first?.state?.replies ?? posts.length;
  // The focus goes along: in a narrow window the button that opened the thread
  // is out of sight, and Esc is for whoever has the focus.
  const pane = useRef(null);
  const end = useRef(null);
  useEffect(() => { pane.current?.focus({ preventScroll: true }); }, []);
  return html`<section class="chat-pane chat-thread-pane" aria-label="Thread" tabindex="-1" ref=${pane}>
    <div class="chat-head">
      <h2 class="chat-title">Thread</h2>
      ${first?.state && html`<${ThreadStatus} thread=${first.state} />`}
      ${mine && first?.state && html`<${Button} size="sm" variant=${done ? '' : 'success'} class="chat-done" onClick=${() => mine.actions.setDone(first.id, !done)}>${done ? 'Reopen' : '✓ Mark done'}<//>`}
      <${Button} size="sm" class="chat-close" onClick=${onClose} aria-label="Close the thread" title="Close the thread (Esc)">✕<//>
    </div>
    <${FeedState} feed=${feed} label="Thread" onRetry=${onRetry} />
    ${phase === 'ready' && html`<${PostList} feed=${feed} label="Replies" since=${first?.created_at} writing=${mine} endRef=${end}
      before=${first && html`<div class="chat-first"><${PostRow} post=${first} writing=${mine} />
        <div class="chat-day" role="separator"><span>${count ? `${count} ${count === 1 ? 'reply' : 'replies'}` : 'No replies yet'}</span></div></div>`} />
      <${Bottom} channel=${channel} thread=${first?.id} placeholder="Reply in thread" writing=${writing} endRef=${end} />`}
  </section>`;
}
