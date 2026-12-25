// chat-tab-island.js -- the Chat tab: places the list, the channel and the
// thread, and connects the state (chat-tab-state.js) to the page: the address,
// whether the tab shows, and the badge. It exists only while the snapshot has
// the chat (features.chat).

import { h, render } from 'preact';
import { useEffect } from 'preact/hooks';
import htm from 'htm';
import { effect } from '@preact/signals';
import { ChannelList } from './chat-tab-list.js';
import { chatLocation } from './chat-tab-model.js';
import { ChannelPane, ThreadPane } from './chat-tab-panes.js';
import { toPath } from './nav-history-core.js';

const html = htm.bind(h);

export function ChatTab({ state, snapshot }) {
  const { channel, thread } = state.open.value;
  const feed = state.channelFeed.value;
  const threadFeed = state.threadFeed.value;
  const closeThread = () => state.show({ channel });
  const onKeyDown = (event) => {
    if (event.key !== 'Escape' || !thread || event.defaultPrevented) return;
    event.preventDefault();
    closeThread();
  };
  // Closing the thread takes the focus with it: back to the post it is of.
  useEffect(() => {
    if (!thread) return undefined;
    return () => {
      const { activeElement, body } = globalThis.document;
      if (activeElement && activeElement !== body && activeElement.isConnected) return;
      [...globalThis.document.querySelectorAll('.chat-channel-pane [data-post]')].find((row) => row.dataset.post === thread)
        ?.querySelector('.chat-thread-chip, .chat-post-reply')?.focus();
    };
  }, [thread]);
  return html`<div class="chat-tab" data-view=${thread ? 'thread' : channel ? 'channel' : 'list'} onKeyDown=${onKeyDown}>
    <${ChannelList} list=${state.list.value} current=${channel} hrefOf=${(id) => toPath(chatLocation(id))}
      onOpen=${(id) => state.show({ channel: id })} onRetry=${state.retry} />
    ${feed ? html`<${ChannelPane} key=${channel} channel=${state.channel.value} feed=${feed} snapshot=${snapshot.value} openThread=${thread}
      onThread=${(post) => state.show({ channel, thread: post === thread ? '' : post })} onBack=${state.leave} onRetry=${state.retry} />`
      : html`<div class="chat-pane chat-channel-pane">${state.list.value.channels.length > 0 && html`<p class="ui-empty chat-none">Pick a channel in the list.</p>`}</div>`}
    ${threadFeed && html`<${ThreadPane} key=${thread} feed=${threadFeed} onClose=${closeThread} onRetry=${state.retry} />`}
  </div>`;
}

export function ChatBadge({ snapshot }) {
  const waiting = snapshot.value?.chat?.waiting || 0;
  if (!waiting) return null;
  const text = `${waiting} ${waiting === 1 ? 'thread waits' : 'threads wait'} for you`;
  return html`<span class="tab-badge ui-badge ui-badge-warn" title=${text} aria-label=${text}>${waiting > 99 ? '99+' : waiting}</span>`;
}

export function mountChatTab({ host, badgeHost, state, dashboard, doc = document, registerCleanup }) {
  const onRestore = (event) => { if (event.detail?.location?.tab === 'chat') state.restore(event.detail.location); };
  doc.addEventListener('tclaude:restore-location', onRestore);
  const show = () => state.setShown(!!dashboard.snapshot.value?.chat && dashboard.activeTab.value === 'chat' && doc.visibilityState !== 'hidden');
  const stop = effect(show);
  // Switched off while it is open: the tab goes, so leave it.
  const stopLeaving = effect(() => {
    if (dashboard.snapshot.value && !dashboard.snapshot.value.chat && dashboard.activeTab.value === 'chat') {
      doc.querySelector('nav [data-tab="groups"]')?.click();
    }
  });
  doc.addEventListener('visibilitychange', show);
  render(html`<${ChatTab} state=${state} snapshot=${dashboard.snapshot} />`, host);
  render(html`<${ChatBadge} snapshot=${dashboard.snapshot} />`, badgeHost);
  registerCleanup(() => {
    stop();
    stopLeaving();
    state.setShown(false);
    doc.removeEventListener('visibilitychange', show);
    doc.removeEventListener('tclaude:restore-location', onRestore);
    render(null, host);
    render(null, badgeHost);
  });
}
