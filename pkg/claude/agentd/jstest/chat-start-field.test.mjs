import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const place = (id, more = {}) => ({ id, name: id.slice(3), group: 'web', kind: 'topic', ...more });
const MAIN = place('ch_web', { name: 'web', kind: 'main' });
const answer = { group: 'web', default: 'ch_web', places: [MAIN, place('ch_ui'), place('ch_ops', { private: true }), place('ch_ideas', { group: 'design', linked: true })] };
const flat = (options) => options.flatMap((entry) => (entry.options ? [`[${entry.label}]`, ...entry.options.map(({ label }) => label)] : [entry.label]));

test('the choices: the group’s channel once, none, its others, and those of linked groups', async (t) => {
  const { importDashboardModule } = await createPreactHarness(t);
  const { placeOptions, chatStartBody, chatStartHint } = await importDashboardModule('js/chat-start-model.js');
  const none = 'No thread, give it the text directly';
  assert.deepEqual(flat(placeOptions(answer)), ["Group's channel: # web", none, '[web]', '# ui', '🔒 ops', '[Linked: design]', '# design/ideas']);
  assert.deepEqual(flat(placeOptions({ ...answer, default: 'ch_ui' })).slice(0, 5), ["Group's channel: # ui", none, '[web]', '# web (main)', '🔒 ops']);
  assert.deepEqual(flat(placeOptions({ ...answer, default: 'none' })).slice(0, 3), ["Group's setting: no thread", '[web]', '# web (main)']);
  assert.equal(flat(placeOptions(answer, { thread: { id: 'po_1', title: 'Paint' } }))[0], 'In the thread: Paint');
  assert.deepEqual(['', 'none', 'ch_ui', 'po_1'].map(chatStartBody), [{}, { chat_channel: 'none' }, { chat_channel: 'ch_ui' }, { chat_thread: 'po_1' }]);
  for (const value of ['', 'none', 'ch_ui']) assert.equal(chatStartHint(value, false, answer), 'Without a message or a file no thread is started.');
  assert.match(chatStartHint('po_1', false, answer), /reads all of the thread/);
  assert.match(chatStartHint('ch_ui', true, answer), /^The message starts a thread there/);
  assert.match(chatStartHint('', true, answer, 2), /The message and the files start a thread/);
  assert.match(chatStartHint('', true, { ...answer, default: 'none' }), /directly/);
});

// field mounts the choice, and says what it shows, what it offers and what was asked for.
async function field(harness, props = {}, threads = []) {
  const { ChatStartField } = await harness.importDashboardModule('js/chat-start-field.js');
  const got = [];
  const asked = [];
  const loadThreads = async (group, words) => {
    asked.push(words);
    return { threads: threads.filter(({ id, title }) => words === id || title.toLowerCase().includes(words.toLowerCase())).slice(0, 2) };
  };
  const App = () => {
    const [value, setValue] = harness.hooks.useState(props.value || '');
    return harness.html`<${ChatStartField} id="x" answer=${answer} files=${0} loadThreads=${loadThreads} ...${props} value=${value} onChange=${(next) => { got.push(next); setValue(next); }} />`;
  };
  const view = await harness.mount(harness.html`<${App} />`);
  const q = (selector) => view.container.querySelector(selector);
  const wait = (ms = 0) => harness.act(() => new Promise((done) => { setTimeout(done, ms); }));
  await wait();
  return {
    got, asked, q, wait, unmount: view.unmount,
    shown: () => q('#x-input').value,
    rows: () => [...view.container.querySelectorAll('[role=option]')].map((row) => row.querySelector('.rowname').textContent),
    use: async () => { await harness.act(() => { harness.fireEvent(q('#x-input'), 'focusin'); harness.fireEvent(q('#x-input'), 'click'); }); await wait(); },
    type: async (text, until) => { await harness.input(q('#x-input'), text); for (let n = 0; n < 100 && !until(); n += 1) await wait(20); },
    key: (key) => harness.act(() => harness.fireEvent(q('#x-input'), 'keydown', { key })),
    pick: (key) => harness.act(() => harness.fireEvent(q(`[data-key="${key}"]`), 'mousedown')),
  };
}
const THREADS = [{ id: 'po_1', title: '**Paint** the shed', channel: 'ch_ui' }, { id: 'po_2', title: 'Release notes', channel: 'ch_web' }, { id: 'po_3', title: 'Old paint', channel: 'ch_web' }];

test('the field offers the group’s channel first, then the others and the newest threads, and finds the rest', async (t) => {
  const harness = await createPreactHarness(t);
  const one = await field(harness, { hasText: true }, THREADS);
  assert.equal(one.shown(), "Group's channel: # web");
  assert.deepEqual(one.asked, [], 'nothing is loaded before the field is used');
  await one.use();
  assert.deepEqual(one.rows(), ["Group's channel: # web", 'No thread, give it the text directly', '# ui', '🔒 ops', '# design/ideas', 'Paint the shed', 'Release notes']);
  await one.type('old', () => one.rows().includes('Old paint'));
  assert.deepEqual(one.rows(), ['Old paint']);
  assert.deepEqual(one.asked, ['', 'old']);
  await one.key('Enter');
  assert.deepEqual([one.got, one.shown()], [['po_3'], 'Old paint']);
  assert.match(one.q('#x-hint').textContent, /reads all of the thread/);
  assert.deepEqual(one.q('#x').choiceItems.map(({ key }) => key).filter((key) => key.startsWith('po_')), ['po_3'], 'a capture tells no other thread');
  await one.use();
  await one.pick('ch_web');
  assert.deepEqual(one.got, ['po_3', ''], 'the group’s own is the choice without a name');
  assert.equal(one.shown(), "Group's channel: # web");
  await one.unmount();
});

test('a chosen thread shows by its name, and a channel of another group goes back to the group’s', async (t) => {
  const harness = await createPreactHarness(t);
  const carried = await field(harness, { value: 'po_3' }, THREADS);
  assert.deepEqual([carried.asked, carried.shown(), carried.got], [['po_3'], 'Old paint', []]);
  await carried.unmount();
  const opened = await field(harness, { value: 'po_9', thread: { id: 'po_9', title: 'Plan' } }, THREADS);
  assert.deepEqual([opened.asked, opened.shown()], [[], 'In the thread: Plan']);
  await opened.unmount();
  const other = await field(harness, { value: 'ch_of_another_group' });
  assert.deepEqual([other.got, other.shown()], [[''], "Group's channel: # web"]);
  await other.unmount();
  const there = await field(harness, { answer: { ...answer, there: true } }, THREADS);
  await there.use();
  assert.deepEqual([there.asked, there.rows().length], [[], 5], 'another machine tells no threads');
  await there.unmount();
  const own = await field(harness, { value: 'ch_web', disabled: true });
  assert.deepEqual([own.got, own.q('#x-input').disabled, own.shown()], [[], true, "Group's channel: # web"]);
  await own.unmount();
});

test('many channels are few at first, and all are found', async (t) => {
  const harness = await createPreactHarness(t);
  const many = { ...answer, places: [MAIN, ...Array.from({ length: 40 }, (_, n) => place(`ch_c${n}`))] };
  const one = await field(harness, { answer: many });
  await one.use();
  assert.equal(one.rows().length, 15);
  assert.equal(one.rows().at(-1), '28 more: type to find them');
  assert.equal(one.q('#x').choiceItems.length, 42, 'a form fill can choose any of them');
  await one.type('c39', () => one.rows().length === 1);
  assert.deepEqual(one.rows(), ['# c39']);
  await one.unmount();

  const linked = Array.from({ length: 9 }, (_, g) => Array.from({ length: 12 }, (_, n) => place(`ch_g${g}n${n}`, { group: `g${g}`, linked: true }))).flat();
  const all = await field(harness, { answer: { ...answer, places: [MAIN, ...linked] } }, THREADS);
  await all.use();
  assert.equal(all.rows().length, 2 + 30 + 1 + 2, 'rows, not a summary of the groups');
  assert.ok(all.rows().includes('Paint the shed'));
  await all.unmount();
});

test('what Tab fills in still finds the thread, and a search that is not through does not say there is none', async (t) => {
  const harness = await createPreactHarness(t);
  const long = { id: 'po_5', title: `Investigate ${'something '.repeat(30)}`, channel: 'ch_web' };
  const one = await field(harness, {}, [long]);
  await one.use();
  await one.type('invest', () => one.asked.includes('invest'));
  await one.key('Tab');
  await one.type(one.shown(), () => one.asked.length > 2);
  assert.match(one.shown(), /…$/);
  assert.doesNotMatch(one.asked.at(-1), /…/);
  assert.equal(one.rows().length, 1);
  await one.unmount();
  const fails = await field(harness, { loadThreads: async (_, words) => { if (words) throw new Error('gone'); return { threads: [] }; } });
  await fails.use();
  const said = () => fails.q('[role=listbox]').textContent;
  await harness.input(fails.q('#x-input'), 'zzz');
  assert.match(said(), /Searching/);
  await fails.type('zzzz', () => /could not/.test(said()));
  assert.match(said(), /could not be searched/);
  await fails.unmount();
});

test('the line under the field says what comes of it', async (t) => {
  const harness = await createPreactHarness(t);
  const { html, mount } = harness;
  const { ChatPlaceSetting } = await harness.importDashboardModule('js/chat-start-field.js');
  const line = async (props) => {
    const one = await field(harness, props);
    const said = one.q(`#${one.q('#x-input').getAttribute('aria-describedby')}`).textContent;
    assert.equal(one.q('.spawn-field-help-trigger'), null);
    await one.unmount();
    return said;
  };
  assert.equal(await line({ hasText: false }), 'Without a message or a file no thread is started.');
  assert.equal(await line({ hasText: true }), 'The message starts a thread there, as a task for the new agent.');
  assert.equal(await line({ value: 'po_1', thread: { id: 'po_1', title: 'Paint' }, again: true }), 'The task is in this thread already. Another try does not post it again.');

  const view = await mount(html`<${ChatPlaceSetting} id="y" answer=${answer} value="ch_gone" onChange=${() => {}} />`);
  assert.deepEqual([...view.container.querySelectorAll('option')].map((one) => one.textContent),
    ['The main channel, # web', 'No thread, give agents their task directly', 'A channel that is not there any more', '# ui', '🔒 ops', '# design/ideas']);
  await view.unmount();
});

test('the request has the choice only where there is a chat to post in', async (t) => {
  const { importDashboardModule } = await createPreactHarness(t);
  const { buildSpawnRequest, createSpawnDraft, selectSpawnGroup, validateSpawnDraft } = await importDashboardModule('js/agent-spawn-model.js');
  const context = { groups: [{ name: 'web' }, { name: 'design' }], harnesses: [{ name: 'claude' }], roles: [], chat: true };
  const draft = { ...createSpawnDraft({ ...context, groupName: 'web', rememberedEffort: () => '' }), chatThread: 'po_1' };
  const chat = (one, at = context) => { const { chat_thread, chat_channel } = buildSpawnRequest(one, at).body; return chat_thread || chat_channel || ''; };
  assert.equal(chat(draft), 'po_1');
  assert.equal(chat(draft, { ...context, chat: false }), '');
  assert.equal(chat({ ...draft, harness: 'shell' }), '');
  assert.equal(validateSpawnDraft(draft, context), '', 'the thread is the task');
  assert.match(validateSpawnDraft({ ...draft, chatThread: '' }, context), /name or an initial/);
  assert.equal(validateSpawnDraft({ ...draft, chatThread: '' }, context, 1), '', 'so is a file');
  const moved = (chatThread, to) => selectSpawnGroup({ ...draft, chatThread }, to, context).chatThread;
  assert.deepEqual([moved('ch_ui', 'design'), moved('ch_ui', 'web'), moved('none', 'design'), moved('po_1', 'design'), moved('po_1', 'web')], ['', 'ch_ui', 'none', '', 'po_1']);
  assert.equal(selectSpawnGroup({ ...draft, chatIn: { id: 'po_1', title: 'Paint' } }, 'design', context).chatThread, 'po_1', 'the thread that it was opened in is one for every group');
});
