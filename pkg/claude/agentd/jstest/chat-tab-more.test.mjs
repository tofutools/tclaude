// The chat's lists that only grow: direct messages between agents, the operator's own, and
// archived channels. What the page asks for is counted at a daemon that has thousands of them.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const PAIRS = 2000;
const at = (minute) => new Date(Date.UTC(2026, 5, 1, 0, minute)).toISOString();

function daemon() {
  const pairs = Array.from({ length: PAIRS }, (_, i) => ({ id: `ch_${String(i).padStart(4, '0')}`, address: `ch_${i}`, kind: 'direct', private: true, along: 'direct', name: `a${i}, b${i}`, version: 1, last_seq: 1 }));
  const own = Array.from({ length: 130 }, (_, i) => ({ id: `dm_${i}`, address: `dm:agt_${i}`, kind: 'direct', private: true, name: `own${String(i).padStart(3, '0')}`, version: 1, last_seq: 1, recent_at: at(1000 - i) }));
  const closed = Array.from({ length: 25 }, (_, i) => ({ id: `ch_k${i}`, address: `ch:web/k${i}`, kind: 'topic', group: 'web', private: true, along: 'private', name: `keys${i}`, version: 1 }));
  const archived = Array.from({ length: 90 }, (_, i) => ({ id: `ch_z${i}`, address: `ch_z${i}`, kind: 'topic', group: 'web', name: `old${i}`, version: 1, read_only: true, archived_at: at(90 - i) }));
  const main = { id: 'ch_main', address: 'ch:web/main', kind: 'main', group: 'web', name: 'web', version: 1, last_seq: 0 };
  const lists = []; // of each answer: the query, and how many pairs, own ones and archived channels it had
  const page = (rows, max, after) => { const from = rows.findIndex(({ id }) => id === after) + 1; return rows.slice(from, max === null ? undefined : from + Number(max)); };
  const reads = { open: 0 };
  const channels = (q) => {
    const along = q.get('along') === '1';
    const kept = (rows) => rows.filter(({ id, address }) => id === q.get('open') || address === q.get('open'));
    const some = (rows, max) => [...new Set([...page(rows, max, ''), ...kept(rows)])];
    let out;
    if (q.get('pairs_after')) out = { channels: page(pairs, q.get('pairs'), q.get('pairs_after')), totals: { pairs: PAIRS } };
    else if (q.get('archived') === 'only') out = { channels: page(archived, q.get('archived_max'), q.get('archived_after')), totals: { archived: archived.length } };
    else out = { channels: [main, ...some(own, q.get('direct')), ...(along ? [...some(pairs, q.get('pairs')), ...closed] : []), ...(q.get('archived') ? page(archived, q.get('archived_max'), '') : [])],
      totals: { direct: own.length, ...(along ? { pairs: PAIRS } : {}) } };
    const count = (is) => out.channels.filter(is).length;
    lists.push({ q: q.toString(), pairs: count(({ along: how }) => how === 'direct'), own: count(({ id }) => id.startsWith('dm_')), archived: count((one) => one.read_only) });
    return structuredClone(out);
  };
  const fetchImpl = async (url) => {
    const { pathname, searchParams: q } = new URL(url, 'http://here');
    const answer = pathname === '/v1/chat/channels' && q.get('machines') ? { channels: [] } : pathname === '/v1/chat/channels' ? channels(q)
      : pathname === '/v1/chat/history' ? { channel: [main, ...own, ...pairs].find(({ id, address }) => id === q.get('channel') || address === q.get('channel')), posts: [] } : { waiting: [], rows: [], mailboxes: [], members: [] };
    const response = new Response(JSON.stringify(answer), { status: 200, headers: { 'Content-Type': 'application/json' } });
    // Reading the answer takes as long as it takes, on a busy machine.
    reads.open += 1;
    for (const how of ['json', 'text']) {
      const read = response[how].bind(response);
      response[how] = () => read().finally(() => { reads.open -= 1; });
    }
    return response;
  };
  return { pairs, lists, reads, fetchImpl };
}

async function setup(t, phone) {
  const harness = await createPreactHarness(t);
  // Time passes when a test says so. A second after it is there the page reads all channels for
  // the command palette, and on a slow machine that would come anywhere in a test.
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const [{ ChatTab }, { PhoneChat }, { createChatState }, { createChatActions }, { createChatAPI }] = await Promise.all(
    ['chat-tab-island', 'phone-chat-island', 'chat-tab-state', 'chat-tab-actions', 'chat-tab-api'].map((name) => harness.importDashboardModule(`js/${name}.js`)));
  const far = daemon();
  const api = createChatAPI({ fetchImpl: far.fetchImpl });
  const state = createChatState({ api, home: phone, live: { isOpen: () => true, start() {}, stop() {} }, timers: { setTimeout: () => 1, clearTimeout() {} } });
  const actions = createChatActions({ api, state, notify: () => {}, takesFiles: false });
  const snapshot = harness.signals.signal({ chat: { waiting: 0, direct_shown: 10 }, groups: [{ name: 'web', members: [] }], agents: [] });
  const settle = () => harness.act(async () => { 
    // Until nothing has been under way for some turns: one answer can ask for the next.
    const until = Date.now() + 30_000;
    for (let quiet = 0; quiet < 25; quiet = far.reads.open ? 0 : quiet + 1) {
      assert.ok(Date.now() < until, `${far.reads.open} answers are still not read`);
      await new Promise((done) => { setImmediate(done); });
    }
  });
  const { container: root } = await harness.mount(harness.html`<${phone ? PhoneChat : ChatTab} state=${state} snapshot=${snapshot} actions=${actions} />`);
  await harness.act(() => state.setShown(true));
  await settle();
  const click = async (text, within = root) => {
    const button = [...within.querySelectorAll('button')].find((one) => one.textContent.replace(/\s+/g, ' ').trim().startsWith(text));
    assert.ok(button, `${text} in ${[...within.querySelectorAll('button')].map((one) => one.textContent.trim()).join(' | ').slice(0, 400)}`);
    await harness.act(() => button.click());
    await settle();
  };
  const drawn = (word) => [...root.querySelectorAll(phone ? '.phone-chat-name' : '.chat-channel-name')].filter((one) => one.textContent.trim().startsWith(word)).length;
  return { harness, root, state, click, drawn, settle, ...far };
}

for (const phone of [false, true]) {
  const where = phone ? 'on the phone' : 'on the computer';

  test(`reading along gets ten pairs, and a page more with each click, ${where}`, async (t) => {
    const { harness, state, click, drawn, lists, settle, pairs, root } = await setup(t, phone);
    assert.ok(lists.length > 0);
    assert.ok(lists.every((one) => one.pairs === 0), 'nothing asks for them while it is off');
    await harness.act(() => state.setAlong(true));
    await settle();
    assert.equal(drawn('a'), 10);
    assert.equal(drawn('keys'), 10, 'private channels too');
    const block = root.querySelector('.chat-along');
    await click('Show 15 more', block);
    assert.equal(drawn('keys'), 25);
    await click('Show 50 more of 1,990', block);
    assert.equal(drawn('a'), 60);
    await click('Show 50 more of 1,940', block);
    assert.equal(drawn('a'), 110);

    // A new post brings one to the top; the rest stays, and is not asked for again.
    pairs.unshift(...pairs.splice(500, 1));
    pairs[0].last_seq += 1;
    lists.length = 0;
    await harness.act(() => state.refresh());
    await settle();
    assert.equal(drawn('a500'), 1);
    assert.equal(drawn('a'), 110);
    assert.deepEqual(lists.map((one) => one.pairs), [10]);

    // While nobody looked, one that is listed and more than a page of others got posts: nothing
    // is missing after that, without a word.
    const news = [...pairs.splice(300, 12), ...pairs.splice(0, 1)];
    for (const one of news) one.last_seq += 1;
    pairs.unshift(...news.reverse());
    await harness.act(() => state.refresh());
    await settle();
    const inOrder = () => { const shown = state.list.value.channels.filter(({ along }) => along === 'direct').map(({ id }) => id); assert.deepEqual(shown, pairs.slice(0, shown.length).map(({ id }) => id)); return shown.length; };
    assert.equal(inOrder(), 10);
    await harness.act(async () => { await Promise.all([state.refresh(), state.morePairs()]); });
    await harness.act(() => state.morePairs());
    await settle();
    assert.equal(inOrder(), 110);

    // An old one that is open stays in the list, and the next page follows on the last one.
    await harness.act(() => state.show({ channel: 'ch_1500' }));
    await settle();
    assert.equal(drawn('a1500'), 1);
    await harness.act(() => state.refresh());
    await settle();
    assert.equal(drawn('a1500'), 1);
    await harness.act(() => state.morePairs());
    await settle();
    assert.equal(new Set(state.list.value.channels.map(({ id }) => id)).size, state.list.value.channels.length, 'none is there twice');
    assert.equal(state.list.value.channels.filter(({ along }) => along === 'direct').length, 161);

    lists.length = 0;
    await harness.act(() => state.setAlong(false));
    await harness.act(() => state.refresh());
    await settle();
    assert.equal(drawn('a1'), 0);
    assert.deepEqual(lists.map((one) => one.pairs), [0, 0]);

    // The command palette, which the phone has not, looks also in what the operator is not in.
    lists.length = 0;
    await harness.act(() => t.mock.timers.tick(1000));
    await settle();
    assert.deepEqual(lists.map(({ q, ...counts }) => counts), phone ? [] : [{ pairs: 10, own: 50, archived: 50 }]);
    assert.equal(drawn('a1'), 0, 'and the list shows none of it');

    await harness.act(() => state.setAlong(true));
    await settle();
    assert.equal(drawn('a'), 10, 'it starts small again');
    assert.ok(lists.every((one) => one.pairs <= 50));
  });

  test(`the jump field and the archived channels are bounded, ${where}`, async (t) => {
    const { harness, root, lists, settle, click, drawn } = await setup(t, phone);
    lists.length = 0;
    const field = root.querySelector('input[name="chat-jump"]');
    await harness.act(() => { field.dispatchEvent(new harness.window.Event('focus', { bubbles: true })); });
    await settle();
    assert.deepEqual(lists.map(({ q, ...counts }) => counts), [{ pairs: 10, own: 50, archived: 50 }]);
    await harness.input(field, 'b3');
    await settle();
    assert.equal(drawn('a3'), 1, 'one of the newest is found');
    await harness.input(field, '');
    await settle();
    lists.length = 0;
    await click('▸Archived channels');
    assert.deepEqual(lists.map(({ q, ...counts }) => counts), [{ pairs: 0, own: 0, archived: 20 }]);
    assert.match(root.querySelector('.chat-archived-toggle').textContent, /90/);
    assert.equal(drawn('old'), 20);
    await click('Show 50 more of 70');
    await click('Show 20 more');
    assert.equal(drawn('old'), 90);
    assert.ok(lists.every((one) => one.archived <= 50));
  });

  test(`the operator's own direct messages come in pages too, ${where}`, async (t) => {
    const { root, lists, click, drawn, harness, state, settle } = await setup(t, phone);
    assert.equal(drawn('own'), 10);
    assert.ok(lists.every((one) => one.own <= 51));
    await click('120 more');
    assert.equal(drawn('own'), 50);
    await click('Show 50 more of 80', root);
    assert.equal(drawn('own'), 100);
    await click('Show 30 more', root);
    assert.equal(drawn('own'), 130);
    await click('Show fewer');
    assert.equal(drawn('own'), 10);
    await harness.act(() => state.show({ channel: 'dm:agt_129' }));
    await settle();
    assert.equal(state.open.value.channel, 'dm_129', 'an old one is opened by whom it is with');
  });
}
