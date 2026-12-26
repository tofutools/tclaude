// chat-tab-feed.js -- the posts of one channel, or the replies of one thread,
// as far as they are loaded: the newest page, older pages as asked for, and
// then what changed, by the channel's version. Of two readings of a post the
// newer stays (takePosts), whichever arrives first.

import { signal } from '@preact/signals';
import { takePosts } from './chat-tab-model.js';

// createFeed reads with read({ before } | { changedAfter } | {}), which answers
// { channel, posts, more, next_changed_after, first }.
export function createFeed(read) {
  const view = signal({ phase: 'loading', error: null, channel: null, first: null, posts: [], older: false, loadingOlder: false });
  let version = -1; // everything up to this version of the channel is taken in
  let wanted = 0;
  let running = null;
  let closed = false;
  let again = false;
  // Changes that arrive while an older page is on its way: that page may have
  // been read before them.
  let meanwhile = [];

  const set = (patch) => { if (!closed) view.value = { ...view.peek(), ...patch }; };
  const oldest = (posts) => posts[0]?.seq || 0;

  const loadNewest = async () => {
    const answer = await read({});
    version = answer.channel.version;
    set({
      phase: 'ready', error: null, channel: answer.channel, first: answer.first || null,
      posts: takePosts([], answer.posts), older: !!answer.more,
    });
  };

  const loadChanges = async () => {
    for (let more = true; more && !closed;) {
      const answer = await read({ changedAfter: version });
      const { posts, older, loadingOlder } = view.peek();
      if (loadingOlder) meanwhile.push(...answer.posts);
      const next = answer.next_changed_after;
      more = !!answer.more && next > version;
      // The channel was read before its posts, so a page that is the last one
      // has everything up to its version.
      version = more ? next : Math.max(next || 0, answer.channel.version);
      set({
        error: null, channel: answer.channel, first: answer.first || null,
        posts: takePosts(posts, answer.posts, older ? oldest(posts) : 0),
      });
    }
  };

  const run = async () => {
    try {
      if (version < 0) await loadNewest();
      else if (view.peek().error || again) { // one reading that succeeds ends the error
        again = false;
        await loadChanges();
      }
      // A change that comes in meanwhile is wanted again. One pass that gets
      // nowhere ends it.
      for (let before = -1; version < wanted && version > before && !closed;) {
        before = version;
        await loadChanges();
      }
    } catch (error) {
      set({ error, ...(version < 0 ? { phase: 'error' } : {}) });
    }
  };

  // sync brings the feed to at least this version of the channel, and tries
  // again what failed.
  const sync = (to = 0) => {
    wanted = Math.max(wanted, to);
    running ||= run().finally(() => { running = null; });
    return running;
  };

  return {
    view,
    sync,
    // reread reads once more, for what raises no version: whether the operator is
    // in the channel.
    reread: () => { again = true; return sync(); },
    needsSync: (to = 0) => version < 0 || again || !!view.peek().error || to > version,
    async loadOlder() {
      const { phase, posts, older, loadingOlder } = view.peek();
      if (phase !== 'ready' || !older || loadingOlder || !posts.length) return;
      set({ loadingOlder: true });
      meanwhile = [];
      try {
        const answer = await read({ before: oldest(posts) });
        const all = takePosts(view.peek().posts, answer.posts);
        set({ posts: takePosts(all, meanwhile, answer.more ? oldest(all) : 0), older: !!answer.more, loadingOlder: false });
      } catch (error) {
        set({ loadingOlder: false, error });
      }
    },
    close() { closed = true; },
  };
}
