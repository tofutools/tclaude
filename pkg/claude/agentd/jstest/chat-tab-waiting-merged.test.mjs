import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const LAPTOP = { id: 'inst_laptop', name: 'laptop', color: '#a371f7', online: true };
const SERVER = { id: 'inst_server', name: 'server', color: '#3fb950', online: true };
const HUB = { id: 'inst_hub', name: 'hub', color: '#58a6ff', local: true };
const ago = (minutes) => new Date(Date.UTC(2026, 0, 2, 12) - minutes * 60_000).toISOString();
const channel = { id: 'ch_1', address: 'ch:data/main', kind: 'main', name: 'data', group: 'data', version: 3 };
const ask = (id, body, minutes, more = {}) => ({ thread: id, version: 4, updated_at: ago(minutes), waits_for: { id: 'operator', name: 'operator' }, channel, answerable: true, ...more,
  first: { id, author: 'agt_bob', author_name: 'bob', body, version: 5, created_at: ago(minutes), question: { can_end: true }, ...more.first } });
const done = (id, body, minutes) => ({ ...ask(id, body, minutes), waits_for: undefined, first: { id, author: 'agt_bob', author_name: 'bob', body, version: 5, created_at: ago(minutes) },
  proposed: { by: { id: 'agt_bob', name: 'bob' }, to: { id: 'operator', name: 'operator' }, at: ago(minutes) }, proposal: { id: 'po_said', author: 'agt_bob', author_name: 'bob', body: 'Painted.', version: 9 } });
const listOf = (questions, confirm = [], more = {}) => ({ questions, questions_total: questions.length, confirm, confirm_total: confirm.length, peer_view: { included: ['human.chat', 'human.chat.answer'] }, ...more });

// setup has machines that answer with lists[id], an answer or a function of the path, and a clock.
async function setup(t, lists, { nodes = [LAPTOP, SERVER] } = {}) {
  const harness = await createPreactHarness(t);
  const { createWaitingMerged, countThere } = await harness.importDashboardModule('js/chat-tab-waiting-merged.js');
  const clock = { at: Date.UTC(2026, 0, 2, 12), tick: null };
  const doc = { visibilityState: 'visible' };
  const calls = [];
  let n = 0;
  const merged = createWaitingMerged({
    now: () => clock.at, uuid: () => `key-${++n}`, doc,
    timers: { setInterval: (tick) => { clock.tick = tick; return 1; }, clearInterval: () => { clock.tick = null; } },
    fetchImpl: async (url, init) => {
      const [, id, path] = /^\/api\/peer\/([^/]+)\/human-chat(.*)$/.exec(url);
      const body = init.body && JSON.parse(init.body);
      calls.push({ id, path, body, tag: init.headers['If-None-Match'] });
      const is = lists[id];
      const answer = await (typeof is === 'function' ? is({ path, body, tag: init.headers['If-None-Match'] }) : is);
      if (answer === 304) return new Response(null, { status: 304 });
      const { status = 200, tag = '', ...rest } = answer;
      return new Response(JSON.stringify(rest), { status, headers: tag ? { ETag: tag } : {} });
    },
  });
  t.after(() => merged.close());
  merged.self.value = HUB;
  merged.setNodes(nodes);
  const settle = () => harness.act(async () => { for (let i = 0; i < 30; i += 1) await null; await new Promise((resolve) => { setTimeout(resolve, 0); }); });
  const pass = async (seconds) => { for (let i = 0; i < seconds; i += 1) { clock.at += 1000; clock.tick?.(); await settle(); } };
  return { harness, merged, calls, pass, doc, settle, clock, countThere };
}

test('the machines are asked how many there are, and for the list only while it is looked at', async (t) => {
  const { merged, calls, pass } = await setup(t, { inst_laptop: ({ path, tag }) => (tag ? 304 : { ...(path ? {} : listOf([])), questions_total: 2, confirm_total: 1, tag: '"1"' }), inst_server: { questions_total: 1, confirm_total: 0 } });
  await pass(19);
  assert.deepEqual(calls.map(({ id, path }) => [id, path]), [['inst_laptop', '?count=1'], ['inst_server', '?count=1']]);
  assert.equal(merged.count.value, 4);
  await pass(3);
  assert.equal(calls.filter(({ tag }) => tag === '"1"').length, 1);
  assert.equal(merged.count.value, 4, 'unchanged is an answer too');
  calls.length = 0;
  merged.look(true);
  await pass(11);
  assert.deepEqual(calls.filter(({ id }) => id === 'inst_laptop').map(({ path }) => path), ['', '', '']);
});

test('the count rests out of sight and with no other machine, and waits longer for one that does not answer', async (t) => {
  let away = false;
  const { merged, calls, pass, doc, clock } = await setup(t, { inst_laptop: () => (away ? { status: 502, code: 'peer_unreachable', error: 'x' } : { questions_total: 1 }) }, { nodes: [LAPTOP] });
  await pass(1);
  doc.visibilityState = 'hidden';
  await pass(100);
  assert.equal(calls.length, 1);
  doc.visibilityState = 'visible';
  away = true;
  await pass(1);
  assert.equal(calls.length, 2, 'at once when it is seen again');
  await pass(39);
  assert.equal(calls.length, 2);
  await pass(1);
  assert.equal(calls.length, 3);
  merged.setNodes([]);
  assert.equal(clock.tick, null);
  assert.equal(merged.count.value, 0);
});

test('a machine that is away keeps what it showed, counts three readings more, and holds up nobody', async (t) => {
  let away = false;
  const { merged, pass } = await setup(t, {
    inst_laptop: () => (away ? { status: 502, code: 'peer_unreachable', error: 'x' } : listOf([ask('po_1', 'Drop the table?', 25)])),
    inst_server: () => new Promise(() => {}),
  });
  merged.look(true);
  await pass(2);
  away = true;
  await pass(5);
  const [laptop] = merged.shownNodes.value;
  assert.equal(laptop.closed.kind, 'away');
  assert.equal(laptop.rows.questions.length, 1);
  assert.equal(merged.count.value, 1);
  await pass(40);
  assert.equal(merged.count.value, 0);
  assert.equal(merged.shownNodes.value[0].rows.questions.length, 1);
  away = false;
  merged.again('inst_laptop');
  await pass(1);
  assert.equal(merged.count.value, 1);
});

test('a refusal leaves nothing of what was shown', async (t) => {
  for (const [answer, kind] of [[{ status: 403, code: 'permission', error: 'requires human.chat.read' }, 'closed'], [{ status: 404, code: 'not_found' }, 'old'], [{ status: 403, code: 'not_trusted' }, 'closed']]) {
    let refuses = false;
    const { merged, pass } = await setup(t, { inst_laptop: () => (refuses ? answer : listOf([ask('po_1', 'x', 1)])) }, { nodes: [LAPTOP] });
    merged.look(true);
    await pass(1);
    refuses = true;
    await pass(6);
    const [laptop] = merged.shownNodes.value;
    assert.deepEqual([laptop.closed.kind, laptop.rows.questions.length, merged.count.value], [kind, 0, 0]);
  }
});

test('an answer goes to its machine, with what was asked, and once', async (t) => {
  let fails = true;
  const { merged, calls, pass } = await setup(t, { inst_laptop: ({ path }) => (path !== '/answer' ? listOf([ask('po_1', 'x', 9)], [done('po_2', 'Paint the shed', 3)]) : fails ? { status: 502, code: 'peer_unreachable', error: 'x' } : { id: 'po_9', seq: 9 }) }, { nodes: [LAPTOP] });
  merged.look(true);
  await pass(1);
  const [shed] = merged.shownNodes.value[0].rows.confirm;
  await assert.rejects(merged.confirm(shed), /laptop didn’t answer, so it may have arrived or not.*only once/);
  fails = false;
  await merged.confirm(shed);
  const sent = calls.filter(({ path }) => path === '/answer').map(({ body }) => body);
  assert.deepEqual(sent[0], { thread: 'po_2', question: 'po_said', key: 'key-1', confirm: true, seen: 9 });
  assert.deepEqual(sent[1], sent[0], 'again is the same');
  await merged.notYet(shed, 'The door.');
  assert.deepEqual(calls.filter(({ path }) => path === '/answer').at(-1).body, { thread: 'po_2', question: 'po_said', key: 'key-2', not_yet: true, body: 'The door.' });
});

test('what was answered does not come back with a list from before that', async (t) => {
  let release;
  let slow = false;
  const { merged, pass, settle } = await setup(t, { inst_laptop: async ({ path }) => {
    if (path === '/answer') return { id: 'po_9', seq: 9 };
    if (slow) { slow = false; await new Promise((resolve) => { release = resolve; }); return listOf([ask('po_1', 'x', 9)]); }
    return release ? listOf([]) : listOf([ask('po_1', 'x', 9)]);
  } }, { nodes: [LAPTOP] });
  merged.look(true);
  await pass(1);
  slow = true;
  await pass(5);
  await merged.answer('po_1@inst_laptop', 'po_1@inst_laptop', { body: 'Yes' });
  assert.equal(merged.count.value, 0);
  release();
  await settle();
  assert.equal(merged.count.value, 0);
  await pass(1);
  assert.equal(merged.shownNodes.value[0].rows.questions.length, 0);
});

test('more of one machine, and a thread is there once', async (t) => {
  const { merged, calls, pass } = await setup(t, { inst_laptop: ({ path }) => (path ? { questions: [ask('po_1', 'a', 9), ask('po_2', 'b', 8)], questions_total: 2 } : listOf([ask('po_1', 'a', 9)], [], { questions_total: 2, questions_next: 'po_1.4' })) }, { nodes: [LAPTOP] });
  merged.look(true);
  await pass(1);
  assert.equal(merged.shownNodes.value[0].next.questions, 'po_1.4');
  await merged.more('inst_laptop', 'questions');
  await pass(1);
  assert.ok(calls.some(({ path }) => path === '?part=questions&after=po_1.4'));
  assert.deepEqual(merged.shownNodes.value[0].rows.questions.map(({ thread }) => thread), ['po_1@inst_laptop', 'po_2@inst_laptop']);
});

test('more is asked for with a list already on its way, and an unchanged first page hides none behind it', async (t) => {
  let release;
  const { merged, calls, pass, settle } = await setup(t, { inst_laptop: async ({ path, tag }) => {
    if (path) return { questions: [ask('po_2', 'b', 8)], questions_total: 2 };
    if (!release) await new Promise((resolve) => { release = resolve; });
    return tag ? 304 : listOf([ask('po_1', 'a', 9)], [], { questions_total: 2, questions_next: 'po_1.4', tag: '"1"' });
  } }, { nodes: [LAPTOP] });
  merged.look(true);
  await settle();
  await merged.more('inst_laptop', 'questions');
  release();
  await pass(2);
  assert.equal(merged.shownNodes.value[0].rows.questions.length, 2);
  await pass(5);
  assert.equal(calls.filter(({ path }) => path.startsWith('?part')).length, 2);
});

test('a thread that does not come is not asked for with each reading of the fleet', async (t) => {
  const { merged, calls, pass, settle } = await setup(t, { inst_laptop: ({ path }) => (path.startsWith('/thread') ? { status: 502, code: 'peer_unreachable', error: 'x' } : listOf([])) }, { nodes: [] });
  merged.open('po_1@inst_laptop');
  await settle();
  const threads = () => calls.filter(({ path }) => path.startsWith('/thread')).length;
  assert.equal(threads(), 0);
  for (let i = 0; i < 10; i += 1) { merged.setNodes([{ ...LAPTOP }]); await pass(1); }
  assert.equal(threads(), 1, 'once, as its machine came');
});

test('a notice here of a post that its machine lists is there once, and counts once', async (t) => {
  const { merged, pass } = await setup(t, { inst_laptop: ({ path }) => (path === '?count=1' ? { questions_total: 2, confirm_total: 0 } : listOf([ask('po_1', 'a', 9)])) }, { nodes: [LAPTOP] });
  const rows = [{ post: 'po_1@laptop', instance: 'inst_laptop' }, { post: 'po_7@laptop', instance: 'inst_laptop' }, { post: 'po_1@other', instance: 'inst_other' }];
  merged.setMine(rows);
  assert.equal(merged.once(rows).length, 3);
  merged.look(true);
  await pass(1);
  assert.deepEqual(merged.once(rows).map(({ post }) => post), ['po_7@laptop', 'po_1@other']);
  assert.equal(merged.count.value, 0, 'the notice is in this machine’s own number');
  merged.look(false);
  await pass(1);
  assert.equal(merged.count.value, 0, 'the rows are still those of now');
  await pass(25);
  assert.equal(merged.count.value, 2, 'by now they are not');
});

// draw shows the pane on top of that.
async function draw(t, lists, { own = {}, phone = false } = {}) {
  const all = await setup(t, lists);
  const { harness, merged, pass } = all;
  const [{ WaitingPane }, { createPicks }] = await Promise.all([harness.importDashboardModule('js/chat-tab-waiting.js'), harness.importDashboardModule('js/chat-tab-choices.js')]);
  const told = [];
  const shown = [];
  const farPicks = createPicks({ end: ({ question, explain, key }, thread) => merged.answer(thread, question, { dismiss: true, ...(explain ? { explain } : {}) }, { key }), pick: ({ thread, question, pick, key }) => merged.answer(thread, question, { pick }, { key }), wait: () => 0, uuid: () => 'picked' });
  merged.look(true);
  await pass(2);
  const { container } = await harness.mount(harness.preact.h(WaitingPane, { waiting: { phase: 'ready', rows: [], confirm: [], ...own }, actions: { notify: (text) => told.push(text) }, merged, farPicks, phone, onOpen: (...of) => shown.push(of), onShow: (at) => shown.push(at), onBack() {}, onRetry() {} }));
  const click = async (element) => { await harness.act(() => harness.fireEvent(element, 'click')); await all.settle(); };
  const button = (text, at = container) => [...at.querySelectorAll('button')].find((one) => one.textContent.trim() === text);
  return { ...all, container, told, shown, click, button, titles: () => [...container.querySelectorAll('.chat-waiting-title')].map((one) => one.textContent) };
}

test('one list of all machines, the longest waiting first', async (t) => {
  const settled = new Set();
  const { harness, merged, container, titles, click, button, shown, calls } = await draw(t, {
    inst_laptop: ({ path, body }) => {
      if (path === '/answer') { settled.add(body.thread); return { id: 'po_9', seq: 9 }; }
      const still = (rows) => rows.filter(({ thread }) => !settled.has(thread));
      return listOf(still([ask('po_1', 'Drop the table?', 25, { first: { choices: { options: [{ label: 'Yes' }, { label: 'No' }], can_pick: true } } })]), still([done('po_2', 'Paint the shed', 3)]));
    },
    inst_server: listOf([ask('po_1', 'Which day?', 60)]),
  }, { own: { rows: [ask('po_5', 'Blue or green?', 12)] } });
  assert.deepEqual(titles(), ['Which day?', 'Drop the table?', 'Blue or green?', 'Paint the shed']);
  assert.deepEqual([...container.querySelectorAll('.chat-waiting-row .scope-pill')].map((one) => one.textContent), ['server', 'laptop', '⌂ hub', 'laptop']);
  await click(button('Open'));
  assert.deepEqual(shown, [{ page: 'waiting', item: 'po_1@inst_server' }]);
  await harness.act(() => merged.open('po_1@inst_server'));
  assert.deepEqual([...container.querySelectorAll('[aria-current] .chat-waiting-title')].map((one) => one.textContent), ['Which day?'], 'what is open beside the list');
  await click(button('Yes'));
  assert.deepEqual(calls.find(({ path }) => path === '/answer'), { id: 'inst_laptop', path: '/answer', tag: undefined, body: { thread: 'po_1', question: 'po_1', key: 'picked', pick: [1] } });
  assert.deepEqual(titles(), ['Which day?', 'Blue or green?', 'Paint the shed']);
  await click(button('✓ Confirm'));
  assert.deepEqual(titles(), ['Which day?', 'Blue or green?']);
});

test('a question of another machine is dismissed there, unless that machine is older', async (t) => {
  const options = { choices: { options: [{ label: 'Yes' }, { label: 'No' }], can_pick: true } };
  let answered = false;
  const { button, click, container, calls, shown } = await draw(t, {
    inst_laptop: ({ path }) => { if (path === '/answer') answered = true; return path === '/answer' ? { id: 'po_9', seq: 9 } : listOf(answered ? [] : [ask('po_1', 'Drop the table?', 25, { first: { ...options, question: { can_end: true, can_dismiss: true } } })]); },
    inst_server: listOf([ask('po_1', 'Which day?', 60, { first: options })]),
  });
  const [older, newer] = container.querySelectorAll('.chat-waiting-row');
  assert.equal(button('Dismiss', older), undefined);
  assert.ok(button('Dismiss', newer));
  await click(button('Something else…', newer));
  assert.deepEqual(calls.find(({ path }) => path === '/answer').body, { thread: 'po_1', question: 'po_1', key: 'picked', dismiss: true, explain: true });
  assert.equal(shown.length, 1, 'its thread is open to write in');
});

test('what a machine says that shows nothing, may not be answered, or is away', async (t) => {
  let away = false;
  const { container, button, pass } = await draw(t, {
    inst_laptop: { status: 403, code: 'permission', error: 'requires human.chat.read' },
    inst_server: () => (away ? { status: 502, code: 'peer_unreachable', error: 'x' } : listOf([], [{ ...done('po_2', 'Paint the shed', 3), answerable: false }], { peer_view: { included: ['human.chat'] } })),
  });
  const lines = () => [...container.querySelectorAll('.chat-waiting-machine')].map((one) => one.textContent.trim());
  assert.deepEqual(lines(), ['servershows it, and only its own operator answers: human.chat.answer is missing.', 'laptopdoesn’t show you what waits there. Its operator can grant human.chat.read.']);
  assert.equal(button('✓ Confirm'), undefined);
  assert.equal(button('Open').disabled, false);
  away = true;
  await pass(6);
  assert.match(lines()[0], /^serverdoesn’t answer\. This is from \d\d:\d\d.*\..*Try again$/s);
  assert.match(container.querySelector('.chat-waiting-facts').textContent, /as of \d\d:\d\d/);
  assert.equal(button('Open').disabled, true);
});

test('on the phone the machines are pills, and those that show nothing one line', async (t) => {
  const { container, titles, click } = await draw(t, { inst_laptop: listOf([ask('po_1', 'Drop the table?', 25)]), inst_server: { status: 404, code: 'not_found' } }, { own: { rows: [ask('po_5', 'Blue or green?', 12)] }, phone: true });
  const pills = () => [...container.querySelectorAll('.chat-waiting-filter button')];
  assert.deepEqual(pills().map((one) => one.textContent), ['hub 1', 'laptop 1']);
  assert.equal(container.querySelector('summary').textContent, 'server doesn’t show its list');
  await click(pills()[1]);
  assert.deepEqual(titles(), ['Drop the table?']);
  await click(pills()[1]);
  assert.equal(titles().length, 2);
});

test('a thread there opens beside the list, and an answer in words goes to its machine', async (t) => {
  const { harness, merged, calls, pass, settle } = await setup(t, { inst_laptop: ({ path }) => (path === '/answer' ? { id: 'po_9', seq: 9 }
    : path.startsWith('/thread') ? { first: ask('po_1', 'Drop the table?', 25).first, replies: [{ id: 'po_3', thread: 'po_1', seq: 2, author: 'operator', author_name: 'operator', body: 'Which one?', created_at: ago(20), version: 6 }], channel, answerable: true }
      : listOf([ask('po_1', 'Drop the table?', 25)])) }, { nodes: [LAPTOP] });
  const [{ WaitingThread }, { createDrafts }] = await Promise.all([harness.importDashboardModule('js/chat-tab-waiting-far.js'), harness.importDashboardModule('js/chat-tab-drafts.js')]);
  merged.look(true);
  merged.open('po_1@inst_laptop');
  await pass(1);
  const drafts = createDrafts();
  const { container } = await harness.mount(harness.preact.h(WaitingThread, { merged, writing: { drafts, actions: { notify() {} } }, here: () => true, onBack() {}, onClose() {} }));
  await settle();
  assert.match(container.textContent, /Drop the table\?.*You.*Which one\?/s);
  assert.equal(container.querySelector('[aria-label="Name somebody"]'), null);
  await harness.act(() => drafts.change('po_1@inst_laptop', { text: 'The old one' }));
  await harness.act(() => harness.fireEvent(container.querySelector('.chat-send'), 'click'));
  await settle();
  const { key, ...body } = calls.find(({ path }) => path === '/answer').body;
  assert.ok(key);
  assert.deepEqual(body, { thread: 'po_1', question: 'po_1', body: 'The old one' });
  assert.equal(drafts.of('po_1@inst_laptop').value.text, '');
});

test('words never answer a question that was not shown, and a machine that refuses shows nothing', async (t) => {
  let asks = ask('po_1', 'Drop A?', 25);
  let thread = () => ({ first: ask('po_1', 'Drop A?', 25).first, replies: [], channel, answerable: true });
  const { harness, merged, calls, pass, settle } = await setup(t, { inst_laptop: ({ path }) => (path === '/answer' ? { status: 409, code: 'changed_meanwhile', error: 'x' } : path.startsWith('/thread') ? thread() : listOf([asks])) }, { nodes: [LAPTOP] });
  const [{ WaitingThread }, { createDrafts }] = await Promise.all([harness.importDashboardModule('js/chat-tab-waiting-far.js'), harness.importDashboardModule('js/chat-tab-drafts.js')]);
  merged.look(true);
  merged.open('po_1@inst_laptop');
  await pass(1);
  const drafts = createDrafts();
  const { container } = await harness.mount(harness.preact.h(WaitingThread, { merged, writing: { drafts, actions: { notify() {} } }, here: () => true, onBack() {}, onClose() {} }));
  await settle();
  thread = () => new Promise(() => {});
  asks = { ...asks, version: 8, question: { id: 'po_2', author: 'agt_bob', author_name: 'bob', body: 'Drop B?', version: 8, created_at: ago(1), question: {} } };
  await pass(6);
  await harness.act(() => drafts.change('po_1@inst_laptop', { text: 'yes' }));
  await harness.act(() => harness.fireEvent(container.querySelector('.chat-send'), 'click'));
  await settle();
  assert.equal(calls.find(({ path }) => path === '/answer').body.question, 'po_1');
  assert.match(container.querySelector('.chat-composer .ui-error').textContent, /Something else is asked there by now/);
  assert.equal(drafts.of('po_1@inst_laptop').value.text, 'yes');

  const refusing = await setup(t, { inst_laptop: ({ path }) => (path.startsWith('/thread') ? { status: 403, code: 'permission', error: 'requires human.chat.read' } : listOf([])) }, { nodes: [LAPTOP] });
  refusing.merged.open('po_1@inst_laptop');
  await refusing.pass(1);
  const view = await refusing.harness.importDashboardModule('js/chat-tab-waiting-far.js');
  const { container: pane } = await refusing.harness.mount(refusing.harness.preact.h(view.WaitingThread, { merged: refusing.merged, writing: { drafts, actions: { notify() {} } }, here: () => true, onBack() {} }));
  assert.match(pane.textContent, /laptop doesn’t show you what waits there\. Its operator can grant human\.chat\.read\./);
  assert.equal(pane.querySelector('.chat-composer'), null);
});

test('the computer looks at the ticked machines, the phone at all', async (t) => {
  const harness = await createPreactHarness(t);
  const { allMachines, tickedMachines } = await harness.importDashboardModule('js/chat-tab-waiting-nodes.js');
  const fleet = { value: { self: HUB, peers: [LAPTOP, SERVER, { ...SERVER, id: 'inst_twin99' }] } };
  const ids = ({ nodes }) => nodes.map(({ id }) => id);
  assert.deepEqual(ids(tickedMachines({ fleet, fused: { value: null } }, '')), []);
  assert.deepEqual(ids(tickedMachines({ fleet, fused: { value: ['inst_hub', 'inst_server'] } }, '')), ['inst_server']);
  assert.equal(ids(allMachines({ fleet }, '')).length, 3);
  assert.equal(new Set(allMachines({ fleet }, '').nodes.map(({ name }) => name)).size, 3);
  assert.deepEqual(ids(allMachines({ fleet }, 'inst_laptop')), []);
});
