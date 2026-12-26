import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

// A channel in which every third number is a post and the others are answers in
// threads, read in pages of 50 like the daemon's.
async function setup(t, { count = 900 } = {}) {
  const harness = await createPreactHarness(t);
  const { createFeed } = await harness.importDashboardModule('js/chat-tab-feed.js');
  const posts = [];
  const channel = { id: 'ch_a', version: 0, last_seq: 0 };
  const post = () => {
    channel.last_seq += 1;
    channel.version += 1;
    if (channel.last_seq % 3 === 0) posts.push({ id: `po_${channel.last_seq}`, seq: channel.last_seq, version: channel.version });
  };
  for (let i = 0; i < count; i += 1) post();
  const calls = [];
  let hold = null;
  const read = async (at) => {
    calls.push(at);
    const some = at.changedAfter !== undefined ? posts.filter((p) => p.version > at.changedAfter)
      : at.since !== undefined ? posts.filter((p) => p.seq >= Number(at.since)).slice(0, 1)
        : at.after !== undefined ? posts.filter((p) => p.seq > at.after).slice(0, 50)
          : at.around !== undefined ? [...posts.filter((p) => p.seq < at.around).slice(-25), ...posts.filter((p) => p.seq >= at.around).slice(0, 25)]
            : posts.filter((p) => at.before === undefined || p.seq < at.before).slice(-50);
    const older = some.length > 0 && posts[0].seq < some[0].seq;
    const answer = { channel: { ...channel }, posts: some, older, more: at.changedAfter === undefined && older, newer: some.length > 0 && posts.at(-1).seq > some.at(-1).seq, next_changed_after: channel.version };
    if (hold && (at.before || at.after)) await hold;
    return answer;
  };
  return { createFeed, read, calls, post, channel, posts, holdPages: () => { let go; hold = new Promise((resolve) => { go = () => { hold = null; resolve(); }; }); return go; } };
}
const seqs = (feed) => feed.view.value.posts.map((p) => p.seq);

test('a feed opens around an old post and grows to the newest', async (t) => {
  const { createFeed, read, calls, posts, channel } = await setup(t);
  const feed = createFeed(read, { at: 300 });
  await feed.sync(channel.version);
  assert.ok(seqs(feed).includes(300));
  assert.equal(seqs(feed).at(-1), 372, 'and some after it');
  assert.equal(calls.length, 1, 'with one request');
  assert.equal(feed.view.value.newer, true);
  assert.equal(feed.view.value.older, true);
  for (let i = 0; feed.view.value.newer && i < 50; i += 1) await feed.loadNewer();
  assert.equal(feed.view.value.newer, false);
  const from = seqs(feed)[0];
  assert.deepEqual(seqs(feed), posts.map((p) => p.seq).filter((seq) => seq >= from), 'with nothing left out');
});

test('what comes in meanwhile is not put behind a gap, and is there in the end', async (t) => {
  const { createFeed, read, post, channel, holdPages, posts } = await setup(t, { count: 350 });
  const feed = createFeed(read, { at: 30 });
  await feed.sync(channel.version);
  const end = seqs(feed).at(-1);
  for (let i = 0; i < 10; i += 1) post();
  await feed.sync(channel.version);
  assert.equal(seqs(feed).at(-1), end);
  assert.equal(feed.view.value.newer, true);
  // The last stretch is on its way while more is posted.
  while (channel.last_seq - seqs(feed).at(-1) > 45) await feed.loadNewer();
  const go = holdPages();
  const last = feed.loadNewer();
  for (let i = 0; i < 6; i += 1) post();
  await feed.sync(channel.version);
  go();
  await last;
  for (let i = 0; feed.view.value.newer && i < 5; i += 1) await feed.loadNewer();
  assert.equal(feed.view.value.newer, false);
  assert.equal(seqs(feed).at(-1), posts.at(-1).seq);
  assert.equal(new Set(seqs(feed)).size, seqs(feed).length);
});

test('a post on the newest page needs no window, and toNewest leaves one', async (t) => {
  const { createFeed, read, calls, channel, posts } = await setup(t);
  const near = createFeed(read, { at: 840 });
  await near.sync(channel.version);
  assert.equal(near.view.value.newer, false);
  assert.equal(calls.length, 1);
  const feed = createFeed(read, { at: 30 });
  await feed.sync(channel.version);
  await feed.toNewest();
  assert.equal(feed.view.value.newer, false);
  assert.deepEqual(seqs(feed), posts.slice(-50).map((p) => p.seq));
});

test('a feed opens at the first post of a time, and at the newest when there is none', async (t) => {
  const { createFeed, read, channel, posts } = await setup(t);
  const feed = createFeed(read);
  await feed.sync(channel.version);
  assert.equal(await feed.openSince('301'), 'po_303');
  assert.ok(seqs(feed).includes(303));
  assert.equal(feed.view.value.newer, true);
  assert.equal(await feed.openSince('9999'), '');
  assert.equal(feed.view.value.newer, false);
  assert.equal(seqs(feed).at(-1), posts.at(-1).seq);
});

test('a page that is on its way when the newest is shown changes nothing any more', async (t) => {
  for (const which of ['loadNewer', 'loadOlder']) {
    const { createFeed, read, channel, posts, post, holdPages } = await setup(t);
    const feed = createFeed(read, { at: 300 });
    await feed.sync(channel.version);
    const go = holdPages();
    const late = feed[which]();
    await feed.toNewest();
    go();
    await late;
    for (let i = 0; i < 3; i += 1) post();
    await feed.sync(channel.version);
    assert.equal(feed.view.value.newer, false, which);
    assert.deepEqual(seqs(feed), posts.slice(-51).map((p) => p.seq), which);
    await feed.loadOlder();
    assert.equal(seqs(feed).length, 101, which);
  }
});

test('of two places asked for at once the last one is shown, with nothing left out', async (t) => {
  for (const [first, second] of [[300, 0], [0, 300], [300, 600]]) {
    const { createFeed, read, channel, posts, post } = await setup(t);
    let go = null;
    const slow = async (at) => { const answer = await read(at); if (go === null && at.changedAfter !== undefined) await new Promise((done) => { go = done; }); return answer; };
    const feed = createFeed(slow);
    await feed.sync(channel.version);
    for (let i = 0; i < 3; i += 1) post();
    void feed.sync(channel.version); // changes are on their way
    const both = [feed.openAt(first), feed.openAt(second)];
    assert.equal(feed.moving(), true);
    await new Promise((done) => setTimeout(done, 0));
    go();
    await Promise.all(both);
    assert.equal(feed.moving(), false);
    const has = seqs(feed);
    const what = `${first}, ${second}`;
    if (second) assert.ok(has.includes(second), what); else assert.equal(has.at(-1), posts.at(-1).seq, what);
    assert.equal(feed.view.value.newer, second > 0, what);
    assert.equal(feed.view.value.older, true, what);
  }
});

test('a day that is still looked for gives way to what was asked for after it', async (t) => {
  const { createFeed, read, channel, posts } = await setup(t);
  let go;
  const feed = createFeed(async (at) => { const answer = await read(at); if (at.since) await new Promise((done) => { go = done; }); return answer; });
  await feed.sync(channel.version);
  const day = feed.openSince('301');
  await new Promise((done) => setTimeout(done, 0));
  assert.equal(feed.moving(), true);
  await feed.toNewest();
  go();
  assert.equal(await day, null);
  assert.equal(seqs(feed).at(-1), posts.at(-1).seq);
  assert.deepEqual([feed.view.value.newer, feed.moving()], [false, false]);
});
