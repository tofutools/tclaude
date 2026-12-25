// chat-tab-state.js -- what the Chat tab has loaded and what is open in it: the
// channel list, one channel, and a thread beside it.
//
// There is one way in which news arrives, with and without a live connection:
// a channel's version is higher than the one that was read, so what changed is
// read. The live connection brings the versions at once; without it they come
// with the channel list, which is then asked for every POLL_MS.

import { batch, computed, signal } from '@preact/signals';
import { createFeed } from './chat-tab-feed.js';
import { CHAT_LIST, CHAT_PAGES, CHAT_WAITING, chatLocation, firstChannel } from './chat-tab-model.js';

export const POLL_MS = 2000;

export function createChatState({ api, live, timers = globalThis, remember = { get: () => '', set: () => {} }, announce = () => {} }) {
  const list = signal({ phase: 'loading', error: null, channels: [] });
  const open = signal({ channel: '', thread: '' });
  const channelFeed = signal(null);
  const threadFeed = signal(null);
  const waiting = signal({ phase: 'loading', error: null, rows: [], more: false });
  const page = signal(''); // CHAT_LIST or CHAT_WAITING, when no channel is open
  const versions = new Map();
  let waitingOld = true; // something changed since it was read
  let shown = false;
  let timer = null;
  let reading = null;
  let readAgain = false;

  const feeds = () => [channelFeed.peek(), threadFeed.peek()].filter(Boolean);
  const versionNow = () => versions.get(open.peek().channel) || 0;

  const takeVersions = (entries) => {
    for (const [id, version] of entries) {
      if (version <= (versions.get(id) || 0)) continue;
      versions.set(id, version);
      waitingOld = true;
    }
    for (const feed of feeds()) if (feed.needsSync(versionNow())) void feed.sync(versionNow());
  };

  // readWaiting reads the threads that wait, while they are shown and something
  // changed.
  const readWaiting = async () => {
    if (page.peek() !== CHAT_WAITING || !waitingOld) return;
    waitingOld = false;
    try {
      waiting.value = { phase: 'ready', error: null, ...await api.waiting() };
    } catch (error) {
      waitingOld = true;
      waiting.value = { ...waiting.peek(), error, phase: waiting.peek().phase === 'ready' ? 'ready' : 'error' };
    }
  };

  const readList = async () => {
    try {
      const channels = await api.channels();
      list.value = { phase: 'ready', error: null, channels };
      takeVersions(channels.map((channel) => [channel.id, channel.version]));
      if (shown) settle();
      await readWaiting();
    } catch (error) {
      list.value = { ...list.peek(), error, phase: list.peek().phase === 'ready' ? 'ready' : 'error' };
    }
  };

  // loadList reads the list; asked again meanwhile, it reads once more after.
  const loadList = () => {
    if (reading) { readAgain = true; return reading; }
    reading = (async () => {
      do { readAgain = false; await readList(); } while (readAgain);
    })().finally(() => { reading = null; });
    return reading;
  };

  // settle opens a channel when none is, which corrects the address.
  const settle = () => {
    if (open.peek().channel || page.peek()) return;
    const first = firstChannel(list.peek().channels, remember.get());
    if (first) show({ channel: first }, { correction: true });
  };

  // show opens a channel, and a thread beside it; or a page in their place.
  function show({ channel = '', thread = '', page: at = '' }, { correction = false, silent = false } = {}) {
    const before = open.peek();
    if (before.channel === channel && before.thread === thread && page.peek() === at) return;
    batch(() => {
      page.value = at;
      open.value = { channel, thread };
      if (before.channel !== channel) {
        channelFeed.peek()?.close();
        channelFeed.value = channel ? createFeed((at) => api.history(channel, at)) : null;
      }
      if (before.channel !== channel || before.thread !== thread) {
        threadFeed.peek()?.close();
        threadFeed.value = thread ? createFeed((at) => api.thread(thread, at)) : null;
      }
    });
    if (channel) remember.set(channel);
    for (const feed of feeds()) if (feed.needsSync()) void feed.sync(versionNow());
    if (!silent) announce(chatLocation(channel || at, thread), correction);
    if (at === CHAT_WAITING) void loadList();
  }

  // tick asks for the list while nothing else brings news, and tries again
  // what failed.
  const tick = () => {
    timer = timers.setTimeout(tick, POLL_MS);
    if (!live.isOpen() || list.peek().error || (page.peek() === CHAT_WAITING && waiting.peek().error)) void loadList();
    for (const feed of feeds()) if (feed.needsSync(versionNow())) void feed.sync(versionNow());
  };

  return {
    list,
    open,
    page,
    waiting,
    // refresh fetches what the operator just changed, without waiting for the
    // live connection to tell.
    refresh: () => loadList(),
    channelFeed,
    threadFeed,
    location: computed(() => chatLocation(open.value.channel || page.value, open.value.thread)),
    channel: computed(() => list.value.channels.find((entry) => entry.id === open.value.channel) || channelFeed.value?.view.value.channel || null),
    show,
    // leave goes back to the list, where that is a page of its own (a narrow
    // window).
    leave: () => show({ page: CHAT_LIST }),
    // restore shows an address: Back and Forward, or a link. The bare tab
    // keeps what is open.
    restore(location) {
      if (CHAT_PAGES.includes(location?.selection)) show({ page: location.selection }, { silent: true });
      else if (location?.selection) show({ channel: location.selection, thread: location.item || '' }, { silent: true });
      else if (open.peek().channel) announce(chatLocation(open.peek().channel, open.peek().thread), true);
      else if (shown) settle();
    },
    changed({ versions: next, gone }) {
      for (const id of gone) if (versions.delete(id)) waitingOld = true;
      takeVersions(Object.entries(next));
      void loadList();
    },
    retry() {
      void loadList();
      for (const feed of feeds()) void feed.sync(versionNow());
    },
    // setShown says whether the tab can be seen: a hidden one asks for nothing.
    setShown(now) {
      if (now === shown) return;
      shown = now;
      if (!shown) {
        live.stop();
        timers.clearTimeout(timer);
        return;
      }
      live.start();
      // This opens a channel too when none is open. Not at once: the router has
      // still to take in the click on the tab that a correction would be of.
      void loadList();
      timer = timers.setTimeout(tick, POLL_MS);
    },
  };
}
