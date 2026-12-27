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

test('the place can be chosen from the start, and the mark beside it says what comes of it', async (t) => {
  const { html, mount, importDashboardModule } = await createPreactHarness(t);
  const { ChatStartField, ChatStartSelect, ChatPlaceSetting } = await importDashboardModule('js/chat-start-field.js');
  const got = [];
  const show = async (props) => {
    const view = await mount(html`<${ChatStartSelect} id="x" answer=${answer} value="" onChange=${(value) => got.push(value)} ...${props} />`);
    const select = view.container.querySelector('select');
    const out = [select.disabled, select.value];
    await view.unmount();
    return out;
  };
  assert.deepEqual(await show({}), [false, '']);
  assert.deepEqual(await show({ value: 'ch_ui' }), [false, 'ch_ui'], 'and stays without a message');
  assert.deepEqual(await show({ disabled: true }), [true, '']);
  assert.deepEqual(await show({ value: 'ch_ui' }), [false, 'ch_ui']);
  assert.deepEqual(await show({ value: 'po_1', thread: { id: 'po_1', title: 'Paint' } }), [false, 'po_1']);
  assert.deepEqual(got, []);
  assert.deepEqual(await show({ value: 'ch_web' }), [false, ''], 'the group’s own is the first choice');
  assert.deepEqual(got, [], 'and leaves the form as it was');
  assert.deepEqual(await show({ value: 'ch_of_another_group' }), [false, '']);
  assert.deepEqual(got, ['']);

  const mark = async (props) => {
    let open = '';
    const view = await mount(html`<${ChatStartField} id="x" answer=${answer} value="" files=${0} open=${open} setOpen=${(id) => { open = id; }} onChange=${() => {}} ...${props} />`);
    const button = view.container.querySelector('button');
    const select = view.container.querySelector('select');
    const said = view.container.querySelector(`#${select.getAttribute('aria-describedby')}`);
    assert.equal(button.nextElementSibling, said);
    button.click();
    const out = [button.textContent, button.classList.contains('warn'), said.textContent, open];
    await view.unmount();
    return out;
  };
  assert.deepEqual(await mark({ hasText: false }), ['!', true, 'Without a message or a file no thread is started.', 'x']);
  assert.deepEqual(await mark({ hasText: true }), ['?', false, 'The message starts a thread there, as a task for the new agent.', 'x']);
  assert.deepEqual((await mark({ hasText: false, value: 'po_1', thread: { id: 'po_1', title: 'Paint' } })).slice(0, 2), ['?', false]);
  assert.deepEqual((await mark({ hasText: false, value: 'po_1', thread: { id: 'po_1', title: 'Paint' }, again: true }))[2], 'The task is in this thread already. Another try does not post it again.');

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
  assert.deepEqual([moved('ch_ui', 'design'), moved('ch_ui', 'web'), moved('none', 'design'), moved('po_1', 'design')], ['', 'ch_ui', 'none', 'po_1']);
});
