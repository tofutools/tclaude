// chat-tab-feed.js -- the posts of one channel, or the replies of one thread,
// as far as they are loaded: the newest page, older pages as asked for, and
// then what changed, by the channel's version. Of two readings of a post the
// newer stays (takePosts), whichever arrives first.
//
// One that is opened at an old post of a channel begins with the posts around that
// one, and `newer` is true until it has reached the newest.

import { signal } from '@preact/signals';
import { takePosts } from './chat-tab-model.js';

// How many numbers a window opens with after its post, and grows by.
const AFTER = 25;
const STEP = 50;

// createFeed reads with read({ before } | { changedAfter } | {}), which answers
// { channel, posts, more, next_changed_after, first }. at is the number of the post to
// open at; with whole everything from there on is loaded, as fits a thread.
export function createFeed(read, { at = 0, whole = false } = {}) {
  const view = signal({ phase: 'loading', error: null, channel: null, first: null, posts: [], older: false, loadingOlder: false, newer: false, loadingNewer: false });
  let version = -1; // everything up to this version of the channel is taken in
  let wanted = 0;
  let running = null;
  let closed = false;
  let again = false;
  // Changes that arrive while an older page is on its way: that page may have
  // been read before them.
  let meanwhile = [];
  // Where a window ends: the first number that it does not have. And the changes
  // that arrive from there on while it grows.
  let end = Infinity;
  let beyond = [];
  // Raised when the newest page takes the place of what was loaded: a page that was
  // on its way for that belongs nowhere then.
  let run = 0;

  const set = (patch) => { if (!closed) view.value = { ...view.peek(), ...patch }; };
  const oldest = (posts) => posts[0]?.seq || 0;

  const loadNewest = async () => {
    const answer = await read({});
    let posts = takePosts([], answer.posts);
    let older = !!answer.more;
    let to = Infinity;
    if (!whole && at && older && at + AFTER < oldest(posts)) {
      to = at + AFTER;
      const around = await read({ before: to });
      posts = takePosts([], around.posts);
      older = !!around.more;
    }
    while (at && older && posts.length && at < oldest(posts)) {
      const page = await read({ before: oldest(posts) });
      posts = takePosts(posts, page.posts);
      older = !!page.more;
    }
    end = to;
    run += 1;
    version = answer.channel.version;
    set({ phase: 'ready', error: null, channel: answer.channel, first: answer.first || null, posts, older, newer: end !== Infinity, loadingOlder: false, loadingNewer: false });
  };

  const loadChanges = async () => {
    for (let more = true; more && !closed;) {
      const answer = await read({ changedAfter: version });
      const { posts, older, loadingOlder, loadingNewer } = view.peek();
      const inside = answer.posts.filter((post) => post.seq < end);
      if (loadingOlder) meanwhile.push(...inside);
      if (loadingNewer) beyond.push(...answer.posts.filter((post) => post.seq >= end));
      const next = answer.next_changed_after;
      more = !!answer.more && next > version;
      // The channel was read before its posts, so a page that is the last one
      // has everything up to its version.
      version = more ? next : Math.max(next || 0, answer.channel.version);
      set({
        error: null, channel: answer.channel, first: answer.first || null,
        posts: takePosts(posts, inside, older ? oldest(posts) : 0),
      });
    }
  };

  const bring = async () => {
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
    running ||= bring().finally(() => { running = null; });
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
      const mine = run;
      try {
        const answer = await read({ before: oldest(posts) });
        if (mine !== run) return;
        const all = takePosts(view.peek().posts, answer.posts);
        set({ posts: takePosts(all, meanwhile, answer.more ? oldest(all) : 0), older: !!answer.more, loadingOlder: false });
      } catch (error) {
        if (mine === run) set({ loadingOlder: false, error });
      }
    },
    // loadNewer makes a window reach further towards the newest post, up to one that
    // it did not have: whole stretches of numbers can be answers in threads.
    async loadNewer() {
      const { phase, newer, loadingNewer } = view.peek();
      if (phase !== 'ready' || !newer || loadingNewer) return;
      set({ loadingNewer: true });
      beyond = [];
      const mine = run;
      try {
        for (let had = view.peek().posts.at(-1)?.seq || 0; !closed && end !== Infinity && (view.peek().posts.at(-1)?.seq || 0) <= had;) {
          const to = end + STEP;
          const answer = await read({ before: to });
          if (mine !== run) return;
          end = to > answer.channel.last_seq ? Infinity : to;
          const { posts, older } = view.peek();
          const from = older ? oldest(posts) : 0;
          set({ posts: takePosts(takePosts(posts, answer.posts, from), beyond.filter((post) => post.seq < end), from), newer: end !== Infinity });
        }
        set({ loadingNewer: false });
      } catch (error) {
        if (mine === run) set({ loadingNewer: false, error });
      }
    },
    // toNewest leaves the window for the newest page.
    async toNewest() {
      await running;
      at = 0;
      version = -1;
      return sync();
    },
    close() { closed = true; },
  };
}
