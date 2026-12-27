// js/chat-tab-refs.js: the posts, tasks, channels and agents that a text names.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const POST = 'po_0123456789ab';
const TASK = 'tk_01234567';
const load = async (t) => { const harness = await createPreactHarness(t); return { harness, ...await harness.importDashboardModule('js/chat-tab-refs.js') }; };

test('an id is found in a text, with the punctuation behind it, and not in a path or a word', async (t) => {
  const { refParts } = await load(t);
  assert.deepEqual(refParts(`See ${POST}, and (${TASK}).`), ['See ', { id: POST, after: ',' }, ' and (', { id: TASK, after: ').' }]);
  for (const text of [`/chat/${POST}`, `x${POST}`, `${TASK}/a`, `task=${TASK}`, 'po_123', `${POST}xyz`]) assert.deepEqual(refParts(text), [text]);
});

test('an address of this dashboard is the thing it opens, and no other address is', async (t) => {
  const { refOf } = await load(t);
  const here = 'http://127.0.0.1:8123';
  assert.equal(refOf(POST, here), POST);
  assert.equal(refOf(`${here}/chat/ch_01234567/${POST}`, here), POST);
  assert.equal(refOf(`${here}/chat/ch_01234567`, here), 'ch_01234567');
  assert.equal(refOf(`${here}/groups?task=${TASK}%3Aweb`, here), TASK);
  assert.equal(refOf(`${here}/groups?card=${TASK}%3Aweb`, here), TASK);
  for (const other of [`https://example.com/chat/ch_01234567/${POST}`, `${here}/chat/waiting`, `${here}/chat/threads/ch_01234567`, `${here}/chat/ch_01234567?filter=q%3Dx`, `${here}/groups?task=${TASK}%3Aweb&node=inst_1`, `${here}/groups`, 'notes.md', '']) assert.equal(refOf(other, here), '');
});

test('all ids are asked for at once, once, and again when they change or it failed', async (t) => {
  const { createRefs } = await load(t);
  const calls = [];
  let run = null;
  let fails = false;
  const refs = createRefs({ timers: { setTimeout: (fn) => { run = fn; return 1; } }, load: async (ids) => { calls.push(ids); if (fails) throw new Error('no'); return { [TASK]: { kind: 'task', id: TASK, title: `v${calls.length}` } }; } });
  refs.want([POST, 'po_12']);
  refs.want([TASK, POST]);
  await run();
  refs.want([TASK]);
  assert.deepEqual(calls, [[POST, TASK]]);
  assert.deepEqual(refs.things.value.get(POST), { id: POST, hidden: true });
  refs.changed({ tasks: [TASK, 'tk_99999999'] });
  await run();
  assert.equal(refs.things.value.get(TASK).title, 'v2');
  fails = true;
  refs.want(['tk_aaaaaaaa']);
  await run();
  refs.want(['tk_aaaaaaaa']);
  await run();
  assert.equal(calls.length, 4);
  fails = false;
  refs.changed({ all: true });
  await run();
  assert.ok(calls.at(-1).includes('tk_aaaaaaaa'), 'what failed is asked for with the next news');
});

test('a link alone on its line has a preview, three at most and never from code', async (t) => {
  const { previewsOf } = await load(t);
  const id = (n) => `tk_0000000${n}`;
  assert.deepEqual(previewsOf(`Look:\n${POST}\n[the task](${TASK})\nand ${id(1)} here\n${POST}`), [POST, TASK]);
  assert.deepEqual(previewsOf(['```', id(1), '```', id(2), id(3), id(4), id(5)].join('\n')), [id(2), id(3), id(4)]);
  assert.deepEqual(previewsOf(`Code:\n\n    ${id(1)}`), []);
});

test('in Markdown an id and a link to one are things, with the writer’s words, and never in code', async (t) => {
  const { harness, refOf } = await load(t);
  const { loadMarkdownParser, markdownToTree, THING } = await harness.importDashboardModule('js/markdown-model.js');
  const parser = await loadMarkdownParser();
  const things = (source) => JSON.stringify(markdownToTree(parser, source, { thingOf: (href) => refOf(href, 'http://127.0.0.1:8123') })).split(THING).length - 1;
  assert.equal(things(`[the pictures](${POST}) and http://127.0.0.1:8123/chat/ch_01234567`), 2);
  assert.equal(things(`\`[x](${POST})\` and [y](https://example.com/${POST})`), 0);
  assert.ok(!JSON.stringify(markdownToTree(parser, `[the pictures](${POST})`)).includes(THING), 'elsewhere nothing changes');
});

const provided = async (t, refs, find = null) => {
  const { harness, RefsContext } = await load(t);
  return { harness, wrap: (child) => harness.preact.h(RefsContext.Provider, { value: { refs, find, open() {}, peek() {} } }, child) };
};

test('an id with nothing but a full stop behind it is a sign too', async (t) => {
  const { signal } = await import('@preact/signals').catch(() => ({}));
  const things = new Map([[TASK, { kind: 'task', id: TASK, title: 'Teal buttons' }]]);
  const { harness, wrap } = await provided(t, { want() {}, things: signal ? signal(things) : { value: things } });
  const { PostText } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const { container } = await harness.mount(wrap(harness.preact.h(PostText, { post: { body: `${TASK}.`, mentions: [] } })));
  for (let i = 0; i < 100 && !container.querySelector('.chat-ref'); i += 1) await harness.act(() => new Promise((done) => { setTimeout(done, 10); }));
  assert.match(container.querySelector('.chat-ref').textContent, /Teal buttons/);
});

test('Enter after [[ takes nothing that was found for other words', async (t) => {
  let answer = null;
  const thing = (id, title) => ({ kind: 'task', id, title });
  const { harness, wrap } = await provided(t, { want() {}, things: { value: new Map() } }, () => new Promise((done) => { answer = done; }));
  const { ChatTextarea } = await harness.importDashboardModule('js/chat-tab-textarea.js');
  let value = '';
  let sent = 0;
  const view = () => wrap(harness.preact.h(ChatTextarea, { id: 'f', value, onInput: (next) => { value = next; }, people: [], onSubmit: () => { sent += 1; }, label: 'Text' }));
  const { container, rerender } = await harness.mount(view());
  const box = container.querySelector('textarea');
  box.setSelectionRange = (from, to) => { box.selectionStart = from; box.selectionEnd = to; };
  const type = async (text) => { await harness.act(() => { box.value = text; box.selectionStart = text.length; box.selectionEnd = text.length; box.dispatchEvent(new harness.window.Event('input', { bubbles: true })); }); await rerender(view()); };
  const enter = async () => { await harness.act(() => { const event = new harness.window.Event('keydown', { bubbles: true, cancelable: true }); Object.defineProperty(event, 'key', { value: 'Enter' }); box.dispatchEvent(event); }); await rerender(view()); };
  const found = async (list) => { for (let i = 0; i < 200 && !answer; i += 1) await new Promise((done) => { setTimeout(done, 10); }); const done = answer; answer = null; await harness.act(async () => { done(list); await Promise.resolve(); await Promise.resolve(); }); };
  await type('[[');
  await found([thing('tk_11111111', 'Newest')]);
  await type('[[teal');
  await enter();
  assert.deepEqual([value, sent], ['[[teal', 0]);
  await found([thing('tk_22222222', 'Teal')]);
  await enter();
  assert.match(value, /^tk_22222222/);
});

test('a preview that was closed stays closed after a reload, by the dashboard’s own store', async (t) => {
  const harness = await createPreactHarness(t);
  const { RefPreviews, RefsContext } = await harness.importDashboardModule('js/chat-tab-refs.js');
  const { dashPrefs } = await harness.importDashboardModule('js/prefs.js');
  const thing = { id: POST, kind: 'post', body: 'The teal one.', author: 'operator', channel: 'ch_1', created_at: '2026-12-26T10:00:00Z' };
  const context = { refs: { want() {}, things: { value: new Map([[POST, thing]]) } } };
  const view = harness.html`<${RefsContext.Provider} value=${context}><${RefPreviews} post=${{ id: 'po_1', body: POST }} /><//>`;
  const first = await harness.mount(view);
  await harness.act(() => first.container.querySelector('.chat-ref-close').click());
  assert.equal(first.container.querySelector('.chat-ref-preview'), null);
  assert.deepEqual(JSON.parse(dashPrefs.getItem('tclaude.dash.chat.previews.closed')), [`po_1 ${POST}`]);
  await first.unmount();
  const again = await harness.mount(view);
  assert.equal(again.container.querySelector('.chat-ref-preview'), null);
  await again.unmount();
});
