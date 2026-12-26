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
  for (const other of [`https://example.com/chat/ch_01234567/${POST}`, `${here}/chat/waiting`, `${here}/groups`, 'notes.md', '']) assert.equal(refOf(other, here), '');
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
});

test('a link alone on its line has a preview, three at most and never from code', async (t) => {
  const { previewsOf } = await load(t);
  const id = (n) => `tk_0000000${n}`;
  assert.deepEqual(previewsOf(`Look:\n${POST}\n[the task](${TASK})\nand ${id(1)} here\n${POST}`), [POST, TASK]);
  assert.deepEqual(previewsOf(['```', id(1), '```', id(2), id(3), id(4), id(5)].join('\n')), [id(2), id(3), id(4)]);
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
