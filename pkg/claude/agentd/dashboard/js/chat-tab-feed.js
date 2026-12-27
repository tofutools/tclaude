// chat-tab-feed.js -- the posts of one channel, or the replies of one thread,
// as far as they are loaded: the newest page, older pages as asked for, and
// then what changed, by the channel's version. Of two readings of a post the
// newer stays (takePosts), whichever arrives first.
//
// One that is opened at an old post of a channel begins with the posts around that
// one, and `newer` is true until it has reached the newest.

import { signal } from '@preact/signals';
import { newest, takePosts } from './chat-tab-model.js';

// newerOf is the newer one of two readings of a post, or else b.
const newerOf = (a, b) => (a && b && a.id === b.id && newest(a) > newest(b) ? a : b);

// createFeed reads with read({ before } | { after } | { around } | { since } |
// { changedAfter } | {}), which answers { channel, posts, more, older, newer,
// next_changed_after, first }. at is the number of the post to open at.
// ownNow(id) reads a post that add put there, when it does not fit a filter: null is that
// it is to go.
export function createFeed(read, { at = 0, ownNow = async () => null } = {}) {
  const view = signal({ phase: 'loading', error: null, channel: null, first: null, posts: [], older: false, loadingOlder: false, newer: false, loadingNewer: false });
  let version = -1; // everything up to this version of the channel is taken in
  let wanted = 0;
  let running = null;
  let closed = false;
  const own = new Map(); // what add put there, by id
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
  // Another place was asked for, and is not there yet. The last one asked for wins,
  // whatever is on its way: wish counts them, and pending those that are not done.
  let moving = false;
  let wish = 0;
  let pending = 0;

  const set = (patch) => { if (!closed) view.value = { ...view.peek(), ...patch }; };
  const oldest = (posts) => posts[0]?.seq || 0;
  const withOwn = (posts, older) => takePosts(posts, [...own.values()], older ? oldest(posts) : 0);

  const loadNewest = async () => {
    let answer;
    for (let of = null; of !== at && !closed;) {
      of = at;
      answer = await read(of ? { around: of } : {});
    }
    if (closed) return;
    moving = false;
    const posts = takePosts([], answer.posts);
    end = at && answer.newer && posts.length ? posts.at(-1).seq + 1 : Infinity;
    run += 1;
    version = answer.channel.version;
    set({ phase: 'ready', error: null, channel: answer.channel, first: answer.first || null, read: answer.read_seq, can: answer.can, filter: answer.filter || null, posts: end === Infinity ? withOwn(posts, !!(at ? answer.older : answer.more)) : posts, older: !!(at ? answer.older : answer.more), newer: end !== Infinity, loadingOlder: false, loadingNewer: false });
  };

  const loadChanges = async () => {
    for (let more = true; more && !closed;) {
      const answer = await read({ changedAfter: version });
      // With a filter, some that changed do not fit any more. The operator's own stay, as
      // they are now.
      const gone = new Set(answer.gone || []);
      const kept = [];
      for (const id of gone) {
        if (!own.has(id)) continue;
        const now = await ownNow(id).catch(() => own.get(id));
        if (now) { own.set(id, now); kept.push(now); gone.delete(id); } else own.delete(id);
      }
      const { posts, older, loadingOlder, loadingNewer } = view.peek();
      const inside = answer.posts.filter((post) => post.seq < end);
      if (loadingOlder) meanwhile.push(...inside);
      if (loadingNewer) beyond.push(...answer.posts.filter((post) => post.seq >= end));
      const next = answer.next_changed_after;
      more = !!answer.more && next > version;
      // The channel was read before its posts, so a page that is the last one
      // has everything up to its version.
      version = more ? next : Math.max(next || 0, answer.channel.version);
      const from = older ? oldest(posts) : 0;
      const all = takePosts(takePosts(posts, inside, from, !!answer.filter), end === Infinity ? kept : [], from, true);
      set({
        error: null, channel: answer.channel, can: answer.can, first: newerOf(view.peek().first, answer.first || null), filter: answer.filter || null,
        posts: gone.size && all.some(({ id }) => gone.has(id)) ? all.filter(({ id }) => !gone.has(id)) : all,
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

  // openAt shows the posts around a number in place of what is loaded.
  const openAt = async (seq) => {
    wish += 1;
    pending += 1;
    at = seq;
    moving = true;
    try {
      await running;
      if (moving) version = -1;
      await sync();
    } finally { pending -= 1; }
  };

  return {
    view,
    // take shows a newer reading of a post that is loaded. What a filter found in it stays.
    take(post) {
      const { posts, first } = view.peek();
      const found = posts.find(({ id }) => id === post.id)?.found;
      if (first?.id === post.id) set({ first: newerOf(first, post) });
      else if (posts.some(({ id }) => id === post.id)) set({ posts: takePosts(posts, [found ? { ...post, found } : post]) });
    },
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
    // loadNewer makes a window reach further towards the newest post.
    async loadNewer() {
      const { phase, newer, loadingNewer } = view.peek();
      if (phase !== 'ready' || !newer || loadingNewer) return;
      set({ loadingNewer: true });
      beyond = [];
      const mine = run;
      try {
        const answer = await read({ after: end - 1 });
        if (mine !== run) return;
        end = answer.newer && answer.posts.length ? answer.posts.at(-1).seq + 1 : Infinity;
        const { posts, older } = view.peek();
        const from = older ? oldest(posts) : 0;
        const all = takePosts(takePosts(posts, answer.posts, from), beyond.filter((post) => post.seq < end), from);
        set({ posts: end === Infinity ? withOwn(all, older) : all, newer: end !== Infinity, loadingNewer: false });
      } catch (error) {
        if (mine === run) set({ loadingNewer: false, error });
      }
    },
    // add shows a post of the operator's own, whether it fits the filter or not.
    add(post) {
      own.set(post.id, post);
      if (view.peek().phase === 'ready' && !view.peek().newer) set({ posts: takePosts(view.peek().posts, [post]) });
    },
    openAt,
    // toNewest leaves the window for the newest page.
    toNewest: () => openAt(0),
    // moving is whether another place is on its way.
    moving: () => pending > 0,
    // openSince opens at the first post from a time on, and answers its id: "" when
    // there is none, and then at the newest page. null: something else was asked for
    // meanwhile.
    async openSince(time) {
      wish += 1;
      pending += 1;
      const mine = wish;
      try {
        const { posts: [post] } = await read({ since: time });
        if (mine !== wish) return null;
        await openAt(post?.seq || 0);
        return mine + 1 === wish ? post?.id || '' : null;
      } finally { pending -= 1; }
    },
    close() { closed = true; },
  };
}
