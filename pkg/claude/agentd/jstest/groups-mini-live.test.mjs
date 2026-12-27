// The inline process editor and an agent saving the same draft
// (dashboard/js/groups-mini-live.js and its use in groups-mini-editor.js).

import test from 'node:test';
import assert from 'node:assert/strict';
import { installFastClock, waitUntil } from './fast-clock.mjs';
import { createPreactHarness } from './preact-harness.mjs';
import { LIVE_POLL_MS, changeList, freshNodeIds, inlineHelpNote, mergeIncoming } from '../dashboard/js/groups-mini-live.js';

installFastClock(0.05);

function view(nodes, { name = 'Ship it', hash = 'h1', rev = 'a' } = {}) {
  const ids = Object.keys(nodes);
  const edges = [{ from: '', outcome: 'start', to: 'start' }];
  for (let i = 0; i < ids.length - 1; i += 1) {
    if (nodes[ids[i]].type !== 'end') edges.push({ from: ids[i], outcome: 'next', to: ids[i + 1] });
  }
  return {
    template: { id: 'tpl_1', name, start: 'start', nodes: structuredClone(nodes) },
    edges,
    layout: { nodes: Object.fromEntries(ids.map((id, i) => [id, { x: i * 160, y: 0 }])) },
    sourceHash: hash, currentRef: `tpl_1@sha256:${rev}`,
  };
}

const agentStep = (prompt, extra = {}) => ({ type: 'task', performer: { kind: 'agent', prompt, role: 'dev' }, ...extra });
const BASE_NODES = { start: { type: 'start' }, build: agentStep('Build it'), done: { type: 'end', result: 'success' } };

test('a version that changes other steps merges cleanly; one that changes the same step waits for a choice', () => {
  const base = view(BASE_NODES);
  const theirs = view({ ...BASE_NODES, build: agentStep('Build it', { name: 'Build' }) }, { hash: 'h2', rev: 'b' });
  const clean = mergeIncoming({ base, ours: base, theirs });
  assert.equal(clean.conflicts.length, 0);
  assert.equal(clean.merged.template.nodes.build.name, 'Build');
  assert.ok(clean.clean, 'nothing local: the draft is exactly theirs');

  const ours = view({ ...BASE_NODES, build: agentStep('Build it well') });
  const both = mergeIncoming({ base, ours, theirs });
  assert.equal(both.merged, null, 'both changed build: no silent pick');
  assert.deepEqual(both.conflicts.map((change) => change.nodeId), ['build']);
  assert.equal(mergeIncoming({ base, ours, theirs, choice: 'theirs' }).merged.template.nodes.build.name, 'Build');
  const mine = mergeIncoming({ base, ours, theirs, choice: 'mine' });
  assert.equal(mine.merged.template.nodes.build.performer.prompt, 'Build it well');
  assert.equal(mine.clean, false, 'keeping mine leaves something to save');
});

test('the operator\'s edit elsewhere survives the agent\'s new step', () => {
  const base = view(BASE_NODES);
  const ours = view({ ...BASE_NODES, build: agentStep('Build it with tests') });
  const theirs = view({ start: { type: 'start' }, build: agentStep('Build it'), review: agentStep('Review it'), done: { type: 'end', result: 'success' } }, { hash: 'h2', rev: 'b' });
  const result = mergeIncoming({ base, ours, theirs });
  assert.equal(result.conflicts.length, 0);
  assert.ok(result.merged.template.nodes.review, 'their new step lands');
  assert.equal(result.merged.template.nodes.build.performer.prompt, 'Build it with tests', 'and my edit stays');
  assert.equal(result.clean, false);
  assert.match(changeList(result.changes), /\+ review/);
});

test('the agent brief says the operator watches and that a moved hash is their edit, and names nothing from the template', () => {
  const note = inlineHelpNote();
  assert.match(note, /open in their group's inline editor/);
  assert.match(note, /moved sourceHash is usually their own edit/);
  assert.match(note, /Never revert what they changed/);
  assert.match(note, /add one step or one decision, validate, CAS-save, then the next/, 'it builds a piece at a time');
  assert.match(note, /attached file .* Read an attached file in full/, 'it reads an attached spec');
  assert.match(note, /list in your reply what you could not model/, 'it lists the gaps');
});

test('the steps a merged version added or changed are the ones lit up; a removed one is not', () => {
  const base = view(BASE_NODES);
  const theirs = view({ start: { type: 'start' }, build: agentStep('Build it', { name: 'Build the thing' }), review: agentStep('Review it'), done: { type: 'end', result: 'success' } }, { hash: 'h2' });
  const { changes } = mergeIncoming({ base, ours: base, theirs });
  assert.deepEqual([...freshNodeIds(changes)].sort(), ['build', 'review']);
  const gone = mergeIncoming({ base: theirs, ours: theirs, theirs: base }).changes;
  assert.deepEqual([...freshNodeIds(gone)], ['build'], 'review was removed: nothing to light up');
});

test('while an agent builds the process its new steps light up and the editor says it is editing, with a Stop', async (t) => {
  let head = view(BASE_NODES);
  const api = {
    getTemplateHead: async () => structuredClone(head),
    saveTemplate: async () => { throw new Error('nothing to save'); },
  };
  const interrupts = [];
  const previousFetch = globalThis.fetch;
  globalThis.fetch = async (path, init) => {
    interrupts.push({ path, method: init?.method });
    return { ok: true, status: 200, json: async () => ({ via: 'escape' }), text: async () => '' };
  };
  t.after(() => { globalThis.fetch = previousFetch; });
  const toasts = [];
  const { harness, root } = await mountEditor(t, api, { notify: (text) => toasts.push(text) });
  assert.equal(root.querySelector('[data-mini-editing]'), null, 'nobody is editing yet');

  const helper = 'agt_0123456789abcdef0123456789abcdef';
  const store = await harness.importDashboardModule('js/snapshot-store.js');
  store.dashboardState.snapshot.value = { ...(store.dashboardState.snapshot.value || {}), agents: [{ agent_id: helper, title: 'steward', online: true }] };
  head = {
    ...view({ start: { type: 'start' }, build: agentStep('Build it'), review: agentStep('Review it'), done: { type: 'end', result: 'success' } }, { hash: 'h2', rev: 'b' }),
    authorship: [{ ref: 'tpl_1@sha256:b', sourceHash: 'h2', actor: `agent:${helper}`, authoredAt: '2026-11-17T02:00:00Z' }],
  };
  await waitFor(harness, () => root.querySelector('[data-process-node="review"]'), 'the agent\'s new step lands on the canvas');
  assert.ok(root.querySelector('[data-process-node="review"]').classList.contains('fresh'), 'the new step is lit up');
  assert.ok(!root.querySelector('[data-process-node="build"]').classList.contains('fresh'), 'an untouched step is not');
  const editing = root.querySelector('[data-mini-editing]');
  assert.equal(editing?.getAttribute('data-mini-editing'), helper);
  assert.match(editing.textContent, /agent steward is editing this process/, 'it says who');

  await harness.act(async () => { root.querySelector('[data-mini-stop]').click(); });
  await waitFor(harness, () => !root.querySelector('[data-mini-editing]'), 'Stop hides the indicator');
  assert.deepEqual(interrupts, [{ path: `/api/agents/${helper}/interrupt`, method: 'POST' }], 'Stop interrupts that agent\'s turn');
  assert.match(toasts.at(-1), /Stopped agent steward/);
  await waitFor(harness, () => !root.querySelector('[data-process-node="review"]').classList.contains('fresh'), 'the highlight fades after a moment');
  assert.ok(root.querySelector('[data-process-node="review"]'), 'what it saved stays');
});

async function mountEditor(t, api, props = {}) {
  const harness = await createPreactHarness(t);
  const mod = await harness.importDashboardModule('js/groups-mini-editor.js');
  const stored = view(BASE_NODES);
  const mounted = await harness.mount(harness.html`<${mod.MiniGraphEditor} group=${{ name: 'webshop' }} roster=${[]}
    process=${{ templateId: 'tpl_1', name: 'Ship it' }} view=${stored} stored=${stored} api=${api} draft=${true}
    onClose=${() => {}} onSteps=${() => {}} ...${props} />`);
  return { harness, root: mounted.container };
}

const waitFor = (harness, condition, message) =>
  waitUntil(condition, message, () => harness.act(() => new Promise((resolve) => setTimeout(resolve, 20))));

test('an agent\'s save shows up in the open inline editor, says who, and undo takes it out and saves', async (t) => {
  let head = view(BASE_NODES);
  const saves = [];
  const api = {
    getTemplateHead: async () => structuredClone(head),
    saveTemplate: async (id, draft, meta) => {
      saves.push({ draft: structuredClone(draft), sourceHash: meta.sourceHash });
      if (meta.sourceHash !== head.sourceHash) throw new Error('process template head changed');
      head = { ...structuredClone(draft), sourceHash: `h${saves.length + 10}`, currentRef: `tpl_1@sha256:s${saves.length}` };
      return { ref: head.currentRef, sourceHash: head.sourceHash };
    },
  };
  const { harness, root } = await mountEditor(t, api);
  assert.ok(root.querySelector('.gm-get-help'), 'the inline editor offers ✨ With an agent');
  assert.match(root.querySelector('.gm-get-help .get-help-toggle').textContent, /With an agent/);

  const scribe = 'agt_0123456789abcdef0123456789abcdef';
  const store = await harness.importDashboardModule('js/snapshot-store.js');
  store.dashboardState.snapshot.value = { ...(store.dashboardState.snapshot.value || {}), agents: [{ agent_id: scribe, title: 'process-scribe', online: true }] };
  head = {
    ...view({ ...BASE_NODES, build: agentStep('Build it', { name: 'Build the thing' }) }, { hash: 'h2', rev: 'b' }),
    authorship: [{ ref: 'tpl_1@sha256:b', sourceHash: 'h2', actor: `agent:${scribe}`, authoredAt: '2026-11-16T02:00:00Z' }],
  };
  await waitFor(harness, () => root.querySelector('[data-mini-notice]'), 'the agent\'s version is merged in');
  assert.match(root.querySelector('[data-process-node="build"]').textContent, /Build the thing/, 'live on the canvas');
  assert.match(root.querySelector('[data-mini-notice]').textContent, /agent process-scribe changed Build the thing \(build\)/, 'it names the agent that saved');
  assert.equal(saves.length, 0, 'exactly theirs: nothing to save');

  await harness.act(async () => { root.querySelector('[data-mini-notice-undo]').click(); });
  assert.doesNotMatch(root.querySelector('[data-process-node="build"]').textContent, /Build the thing/, 'undo takes it out');
  await waitFor(harness, () => saves.length === 1, 'and the undo saves, over their version');
  assert.equal(saves[0].sourceHash, 'h2', 'against the agent\'s version, not a stale one');
  assert.equal(saves[0].draft.template.nodes.build.name, undefined);
});

test('an autosave refused because an agent saved first merges their version and saves again', async (t) => {
  let head = view(BASE_NODES);
  const saves = [];
  const api = {
    getTemplateHead: async () => structuredClone(head),
    saveTemplate: async (id, draft, meta) => {
      saves.push({ draft: structuredClone(draft), sourceHash: meta.sourceHash });
      if (meta.sourceHash !== head.sourceHash) throw new Error('process template head changed');
      head = { ...structuredClone(draft), sourceHash: `h${saves.length + 10}`, currentRef: `tpl_1@sha256:s${saves.length}` };
      return { ref: head.currentRef, sourceHash: head.sourceHash };
    },
  };
  const { harness, root } = await mountEditor(t, api);
  // The agent saves a new step; before the editor's next read the operator renames the process.
  head = view({ start: { type: 'start' }, build: agentStep('Build it'), review: agentStep('Review it'), done: { type: 'end', result: 'success' } }, { hash: 'h2', rev: 'b' });
  const title = root.querySelector('[data-mini-title]');
  await harness.act(async () => { title.value = 'Ship it fast'; harness.fireEvent(title, 'change'); });
  await waitFor(harness, () => saves.some((save) => save.sourceHash === 'h2'), 'it merges and saves on top of the agent\'s version');
  const last = saves.at(-1);
  assert.equal(last.draft.template.name, 'Ship it fast', 'my rename is kept');
  assert.ok(last.draft.template.nodes.review, 'and their step too');
  assert.equal(root.querySelector('[data-mini-autosave="failed"]'), null, 'never stuck as not saved');
});

test('when both change the same step the operator picks, and their other changes merge either way', async (t) => {
  let head = view(BASE_NODES);
  const api = {
    getTemplateHead: async () => structuredClone(head),
    saveTemplate: async (id, draft, meta) => {
      if (meta.sourceHash !== head.sourceHash) throw new Error('process template head changed');
      head = { ...structuredClone(draft), sourceHash: 'h9', currentRef: 'tpl_1@sha256:s9' };
      return { ref: head.currentRef, sourceHash: head.sourceHash };
    },
  };
  const { harness, root } = await mountEditor(t, api);
  head = view({ ...BASE_NODES, build: agentStep('Build it fast') }, { hash: 'h2', rev: 'b' });
  // The operator changes the same step's prompt before the merge lands.
  await harness.act(async () => { root.querySelector('[data-process-node="build"]').click(); });
  const asks = root.querySelector('.gm-card textarea');
  await harness.act(async () => { asks.value = 'Build it carefully'; harness.fireEvent(asks, 'input'); harness.fireEvent(asks, 'change'); });
  await waitFor(harness, () => root.querySelector('[data-mini-incoming]'), 'a conflict asks');
  assert.match(root.querySelector('[data-mini-incoming]').textContent, /also changes what you changed: build/);
  await harness.act(async () => { root.querySelector('[data-mini-keep-mine]').click(); });
  await waitFor(harness, () => head.sourceHash === 'h9', 'mine is saved over theirs');
  assert.equal(head.template.nodes.build.performer.prompt, 'Build it carefully');
});

function casApi(start) {
  const api = { head: start, saves: [], reads: 0 };
  api.getTemplateHead = async () => { api.reads += 1; if (api.readFails) throw new Error('404 not found'); return structuredClone(api.head); };
  api.saveTemplate = async (id, draft, meta) => {
    api.saves.push({ draft: structuredClone(draft), sourceHash: meta.sourceHash });
    if (meta.sourceHash !== api.head.sourceHash) throw new Error('process template head changed');
    api.head = { ...structuredClone(draft), sourceHash: `h${api.saves.length + 10}`, currentRef: `tpl_1@sha256:s${api.saves.length}` };
    return { ref: api.head.currentRef, sourceHash: api.head.sourceHash };
  };
  return api;
}

test('a starter that comes after an agent\'s first step does not replace it', async (t) => {
  const EMPTY = { start: { type: 'start' }, done: { type: 'end', result: 'success' } };
  const api = casApi(view(EMPTY));
  api.listBuiltins = async () => [{ id: 'ship', name: 'Ship a change' }];
  let answer;
  api.getBuiltin = () => new Promise((resolve) => { answer = resolve; });
  const said = [];
  const { harness, root } = await mountEditor(t, api, { view: view(EMPTY), stored: view(EMPTY), notify: (text) => said.push(text) });
  await waitFor(harness, () => root.querySelector('[data-mini-builtin="ship"]'), 'the starters are offered');
  await harness.act(async () => { root.querySelector('[data-mini-builtin="ship"]').click(); });
  api.head = view({ start: { type: 'start' }, review: agentStep('Review it'), done: { type: 'end', result: 'success' } }, { hash: 'h2', rev: 'b' });
  await waitFor(harness, () => root.querySelector('[data-process-node="review"]'), 'the agent\'s step comes in');
  await harness.act(async () => { answer(view(BASE_NODES)); });
  assert.ok(root.querySelector('[data-process-node="review"]'), 'it stays');
  assert.equal(root.querySelector('[data-process-node="build"]'), null);
  assert.match(said.at(-1), /got its first steps meanwhile/);
});

test('a merge waits while the operator is typing in a field, so nothing they typed is reset', async (t) => {
  const api = casApi(view(BASE_NODES));
  const { harness, root } = await mountEditor(t, api);
  await harness.act(async () => { root.querySelector('[data-process-node="build"]').click(); });
  const asks = root.querySelector('.gm-card textarea');
  asks.focus();
  await harness.act(async () => { asks.value = 'Build it, half typed'; harness.fireEvent(asks, 'input'); });
  api.head = view({ ...BASE_NODES, done: { type: 'end', result: 'success', name: 'Shipped' } }, { hash: 'h2', rev: 'b' });
  // Absence: let several poll intervals pass (on the fast clock).
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 3 * 2000)));
  assert.equal(root.querySelector('[data-mini-notice]'), null, 'no merge while typing');
  assert.equal(asks.value, 'Build it, half typed');
  asks.blur();
  await waitFor(harness, () => root.querySelector('[data-mini-notice]'), 'it merges once the field is left');
});

test('opened with unsaved step-list edits, an agent\'s save asks instead of merging over them', async (t) => {
  const stored = view(BASE_NODES);
  const api = casApi(stored);
  const harness = await createPreactHarness(t);
  const mod = await harness.importDashboardModule('js/groups-mini-editor.js');
  const edited = { ...view({ ...BASE_NODES, build: agentStep('Build it with tests') }), sourceHash: stored.sourceHash, currentRef: stored.currentRef };
  const mounted = await harness.mount(harness.html`<${mod.MiniGraphEditor} group=${{ name: 'webshop' }} roster=${[]}
    process=${{ templateId: 'tpl_1', name: 'Ship it' }} view=${edited} stored=${{ ...stored, sourceHash: 'older' }} changed=${true} api=${api} draft=${false}
    onClose=${() => {}} onSteps=${() => {}} />`);
  const root = mounted.container;
  api.head = view({ ...BASE_NODES, done: { type: 'end', result: 'success', name: 'Shipped' } }, { hash: 'h2', rev: 'b' });
  await waitFor(harness, () => root.querySelector('[data-mini-incoming]'), 'it asks');
  assert.match(root.querySelector('[data-mini-incoming]').textContent, /the whole process/);
  await harness.act(async () => { root.querySelector('[data-mini-keep-mine]').click(); });
  assert.equal(root.querySelector('[data-mini-incoming]'), null);
  await harness.act(async () => { root.querySelector('[data-mini-save]').click(); });
  await waitFor(harness, () => api.saves.length > 0, 'saved');
  assert.equal(api.saves.at(-1).sourceHash, 'h2', 'over the agent\'s version');
  assert.equal(api.saves.at(-1).draft.template.nodes.build.performer.prompt, 'Build it with tests', 'with the operator\'s edits');
});

test('a save refused for a version that cannot be read stops and says so, rather than retrying for ever', async (t) => {
  const api = casApi(view(BASE_NODES));
  const { harness, root } = await mountEditor(t, api);
  api.head = { ...api.head, sourceHash: 'gone' };
  api.readFails = true;
  const title = root.querySelector('[data-mini-title]');
  await harness.act(async () => { title.value = 'Ship it fast'; harness.fireEvent(title, 'change'); });
  await waitFor(harness, () => root.querySelector('[data-mini-autosave="failed"]') || root.querySelector('.gq-error'), 'it gives up and says so');
  const saves = api.saves.length;
  assert.ok(saves <= 4, `a bounded number of refused saves (${saves})`);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 3000)));
  assert.equal(api.saves.length, saves, 'and no more after it stopped');
});

// The dashboard re-renders the open editor on every snapshot poll (a new
// roster array each time). A field commits on change, so until then what the
// operator typed lives only in the field: a re-render must not reset it.
test('a re-render while the operator types in a step field keeps what they typed, and it saves', async (t) => {
  const api = casApi(view(BASE_NODES));
  const harness = await createPreactHarness(t);
  const mod = await harness.importDashboardModule('js/groups-mini-editor.js');
  const stored = view(BASE_NODES);
  const editor = (roster) => harness.html`<${mod.MiniGraphEditor} group=${{ name: 'webshop' }} roster=${roster}
    process=${{ templateId: 'tpl_1', name: 'Ship it', ran: true }} view=${stored} stored=${stored} api=${api} draft=${true}
    onClose=${() => {}} onSteps=${() => {}} />`;
  const mounted = await harness.mount(editor([]));
  const root = mounted.container;
  await harness.act(async () => { root.querySelector('[data-process-node="build"]').click(); });
  for (const [selector, typed] of [['[data-mini-text]', 'Build it, half typed'], ['[data-mini-name]', 'Build, half named']]) {
    const field = root.querySelector(`[data-mini-inspector="build"] ${selector}`);
    field.focus();
    await harness.act(async () => { field.value = typed; harness.fireEvent(field, 'input'); });
    // Snapshot polls re-render the editor; poll and autosave clocks pass.
    for (let i = 0; i < 3; i += 1) {
      await mounted.rerender(editor([]));
      await harness.act(() => new Promise((resolve) => setTimeout(resolve, 2000)));
    }
    assert.equal(root.querySelector(`[data-mini-inspector="build"] ${selector}`).value, typed, `${selector}: what was typed survives the re-renders`);
    await harness.act(async () => { harness.fireEvent(field, 'change'); field.blur(); });
  }
  await waitFor(harness, () => api.saves.at(-1)?.draft.template.nodes.build.name === 'Build, half named', 'the step name is saved');
  assert.equal(api.saves.at(-1).draft.template.nodes.build.performer.prompt, 'Build it, half typed', 'and the text');
});

const AUTOSAVE_DELAY_MS = 800; // groups-quickstart.js

// heldTimers keeps the timers of these delays from running by themselves: a test calls the last one.
function heldTimers(t, ...delays) {
  const real = globalThis.setTimeout;
  const held = new Map();
  globalThis.setTimeout = (run, ms, ...rest) => {
    if (!delays.includes(ms)) return real(run, ms, ...rest);
    held.set(ms, run);
    return real(() => {}, 0);
  };
  t.after(() => { globalThis.setTimeout = real; });
  return (ms) => held.get(ms)();
}

test('an autosave that is due as the agent\'s version comes in saves that version\'s steps too', async (t) => {
  const fire = heldTimers(t, AUTOSAVE_DELAY_MS, LIVE_POLL_MS);
  const api = casApi(view(BASE_NODES));
  const { harness, root } = await mountEditor(t, api);
  const title = root.querySelector('[data-mini-title]');
  await harness.act(async () => { title.value = 'Ship it fast'; harness.fireEvent(title, 'change'); });
  api.head = view({ start: { type: 'start' }, build: agentStep('Build it'), review: agentStep('Review it'), done: { type: 'end', result: 'success' } }, { hash: 'h2', rev: 'b' });
  // The read merges it in, and the timer from before runs ahead of the next render.
  await harness.act(async () => { await fire(LIVE_POLL_MS); fire(AUTOSAVE_DELAY_MS); });
  assert.deepEqual(api.saves.map((save) => save.sourceHash), ['h2']);
  assert.equal(api.head.template.name, 'Ship it fast', 'my rename');
  assert.ok(api.head.template.nodes.review, 'and their step, in what is stored');
  assert.ok(root.querySelector('[data-process-node="review"]'), 'and on the canvas');
});
