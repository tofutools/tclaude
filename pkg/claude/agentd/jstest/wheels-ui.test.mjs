import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

function prefs() {
  const values = new Map();
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

function setValue(element, value) {
  Object.defineProperty(element, 'value', { configurable: true, writable: true, value });
}

const settle = (harness) => harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

const wheels = [
  {
    id: 'whl_aaaaaaaaaaaa', name: 'dev-nudges', description: '', owner: null, group: { id: 3, name: 'webshop' },
    mode: 'bag', no_repeat: true, enabled: true, revision: 4, locked: false,
    entries: [
      { id: 41, position: 0, subject: 'test scope', text: 'Before you push, re-run only the tests you touched.', weight: 5 },
      { id: 42, position: 1, subject: '', text: 'Is your PR description still true?', weight: 3 },
    ],
    used_by: [{ kind: 'cron', id: '7', name: 'webshop-nudge' }],
  },
  {
    id: 'whl_bbbbbbbbbbbb', name: 'lessons', description: 'what I learned', owner: { agent: 'agt_lead', title: 'lead' }, group: null,
    mode: 'weighted', no_repeat: false, enabled: false, revision: 1, locked: true,
    entries: [{ id: 51, position: 0, subject: 'flakes', text: 'Fix flaky tests deterministically.', weight: 1 }],
    used_by: [],
  },
];

test('the Wheels view lists each wheel with its owner, scope, draw, users and lock, and refuses to delete one in use', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { JobsApp }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-island.js'),
  ]);
  const snapshot = harness.signals.signal({ jobs: [], paging: { jobs: { offset: 0, limit: 50, total: 0, total_unfiltered: 0 } } });
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  state.setKind('wheel');
  const calls = [];
  const actions = {
    refresh: () => {},
    loadWheels: async () => wheels,
    loadWheelDraws: async (id) => (id === wheels[0].id ? [{
      id: 9, wheel_id: id, entry_id: 41, entry_subject: 'test scope', entry_text: 'Before you push, re-run only the tests you touched.',
      recipient: 'agt_lead', source: 'cron', source_id: '7', drawn_at: '2026-12-02T10:00:00Z',
    }] : []),
    openWheelCreate: (...args) => { calls.push(['create', ...args]); },
    openWheelEdit: (wheel) => { calls.push(['edit', wheel.id]); },
    toggleWheel: async (wheel) => { calls.push(['toggle', wheel.id]); return true; },
    deleteWheel: async (wheel) => { calls.push(['delete', wheel.id]); return false; },
  };
  const mounted = await harness.mount(harness.html`<${JobsApp} state=${state} actions=${actions} />`);
  await settle(harness);
  const q = (sel) => mounted.container.querySelector(sel);
  assert.ok(q('[role="tab"][href="/automations/wheels"]'), 'Wheels is a kind in the Automations sub-navigation');
  assert.equal(q('#filter-jobs'), null, 'the Wheels view has its own filter');
  const row = (id) => q(`tr[data-wheel="${id}"]`);
  const dev = row('whl_aaaaaaaaaaaa');
  assert.match(dev.textContent, /dev-nudges/);
  assert.match(dev.textContent, /group:webshop/);
  assert.match(dev.textContent, /Shuffle bag · no repeat/);
  assert.match(dev.textContent, /1 cron/);
  assert.equal(dev.querySelectorAll('.wheel-bar > span').length, 2, 'one bar segment per drawn entry');
  const lessons = row('whl_bbbbbbbbbbbb');
  assert.match(lessons.textContent, /lead/);
  assert.match(lessons.textContent, /agent memory/);
  assert.match(lessons.querySelector('[data-resource-lock="wheel:whl_bbbbbbbbbbbb"]').textContent, /read-only/, 'the resource lock chip');
  assert.match(dev.querySelector('[data-resource-lock="wheel:whl_aaaaaaaaaaaa"]').textContent, /agents can edit/);

  // A row opens its messages, subject first, and its recent draws.
  await harness.act(() => harness.fireEvent(dev, 'click'));
  await settle(harness);
  const inspector = q('.wheel-inspector');
  assert.deepEqual([...inspector.querySelectorAll('.wheel-inspector-entries summary strong')].map((el) => el.textContent),
    ['test scope', 'Is your PR description still true?']);
  assert.match(inspector.querySelector('.wheel-draw-log').textContent, /#1 test scope/);
  assert.match(inspector.textContent, /cron webshop-nudge/);

  await harness.act(() => harness.fireEvent(dev.querySelector('.row-actions button'), 'click'));
  await harness.act(() => harness.fireEvent([...dev.querySelectorAll('.row-actions button')].find((b) => b.textContent === 'delete'), 'click'));
  assert.match([...dev.querySelectorAll('.row-actions button')].find((b) => b.textContent === 'delete').title, /In use by 1 cron/);
  await harness.act(() => harness.fireEvent(q('#wheel-create-open'), 'click'));
  assert.deepEqual(calls, [['edit', 'whl_aaaaaaaaaaaa'], ['delete', 'whl_aaaaaaaaaaaa'], ['create']]);
  await mounted.unmount();
});

test('the wheel editor makes a wheel: subject and body per message, weights and shares, a preview, and the saved payload', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { WheelDialogRoot }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/wheels-ui.js'),
  ]);
  const snapshot = harness.signals.signal({ groups: [{ name: 'webshop' }, { name: 'infra' }] });
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  const saved = [];
  const actions = {
    closeWheelDialog: state.closeWheelDialog,
    saveWheel: async (mutation) => { saved.push(mutation); return { name: mutation.payload.name }; },
  };
  assert.equal(state.openWheelCreate({ group: { name: 'webshop' } }, { drawer: true }), true);
  const mounted = await harness.mount(harness.html`<${WheelDialogRoot} state=${state} actions=${actions} confirmDiscard=${async () => true} />`);
  const doc = harness.document;
  const q = (sel) => doc.querySelector(sel);
  assert.ok(q('#wheel-modal'), 'the editor is open');
  const type = async (el, value) => { setValue(el, value); await harness.act(() => harness.fireEvent(el, 'input')); };
  await type(q('#wheel-name'), 'dev-nudges');
  // The first message starts open: a short subject and a resizable body.
  await type(q('[aria-label="Subject of message 1"]'), 'test scope');
  await type(q('[aria-label="Body of message 1"]'), 'Before you push, re-run only the tests you touched.');
  await type(q('[aria-label="Weight of message 1"]'), '3');
  await harness.act(() => harness.fireEvent(q('[data-wheel-add]'), 'click'));
  await type(q('[aria-label="Body of message 2"]'), 'Is your PR description still true?');
  assert.deepEqual([...doc.querySelectorAll('.wheel-share')].slice(1).map((el) => el.textContent.trim()), ['75.0%', '25.0%']);
  // Folding a message shows its subject and the start of its body.
  await harness.act(() => harness.fireEvent(q('[aria-label="Fold message 1"]'), 'click'));
  assert.equal(q('.wheel-entry-fold .wheel-entry-subj').textContent, 'test scope');
  assert.match(q('.wheel-entry-fold .wheel-entry-clamp').textContent, /Before you push/);
  // Mode, then a preview of ten draws from a bag of four slips.
  assert.equal(q('[data-wheel-mode="bag"]').getAttribute('aria-pressed'), 'true', 'a new wheel deals from a bag');
  await harness.act(() => harness.fireEvent(q('[data-wheel-preview]'), 'click'));
  assert.equal(doc.querySelectorAll('[data-wheel-draws] .wheel-draw').length, 10);
  assert.match(q('[data-wheel-draws]').textContent, /bag: 2 of 4 dealt · #\d( and #\d)? left/);
  assert.equal(doc.querySelectorAll('.wheel-draw-list li').length, 10, 'the drawn subjects, listed');
  await harness.act(() => harness.fireEvent(q('[data-wheel-mode="weighted"]'), 'click'));
  await harness.act(() => harness.fireEvent(q('#wheel-save'), 'click'));
  await settle(harness);
  assert.deepEqual(saved, [{ id: '', payload: {
    name: 'dev-nudges', mode: 'weighted', no_repeat: true, enabled: true, group: 'webshop',
    entries: [
      { text: 'Before you push, re-run only the tests you touched.', subject: 'test scope', weight: 3 },
      { text: 'Is your PR description still true?', subject: '', weight: 1 },
    ],
  } }]);
  assert.equal(state.wheelDialog.value, null, 'a save closes the editor');
  await mounted.unmount();
});

test('an edit sends the revision and keeps entry ids; an empty message keeps it from saving', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { WheelDialogRoot }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/wheels-ui.js'),
  ]);
  const state = createJobsState({ snapshot: harness.signals.signal({ groups: [] }), prefs: prefs() });
  state.initialize();
  const saved = [];
  const actions = { closeWheelDialog: state.closeWheelDialog, saveWheel: async (m) => { saved.push(m); return {}; } };
  state.openWheelEdit(wheels[0]);
  const mounted = await harness.mount(harness.html`<${WheelDialogRoot} state=${state} actions=${actions} confirmDiscard=${async () => true} />`);
  const doc = harness.document;
  assert.match(doc.querySelector('#wheel-modal').textContent, /used by 1 cron job/);
  assert.equal(doc.querySelector('[data-wheel-scope="group"]').getAttribute('aria-pressed'), 'true');
  assert.match(doc.querySelector('.wheel-owner').textContent, /operator/);
  assert.equal(doc.querySelectorAll('.wheel-entry-fold').length, 2, 'a saved wheel\'s messages start folded');
  await harness.act(() => harness.fireEvent(doc.querySelector('[data-wheel-add]'), 'click'));
  await harness.act(() => harness.fireEvent(doc.querySelector('#wheel-save'), 'click'));
  assert.match(doc.querySelector('#wheel-error').textContent, /Message 3 is empty/);
  await harness.act(() => harness.fireEvent(doc.querySelector('[aria-label="Remove message 3"]'), 'click'));
  await harness.act(() => harness.fireEvent(doc.querySelector('#wheel-save'), 'click'));
  await settle(harness);
  assert.equal(saved.length, 1);
  assert.equal(saved[0].id, 'whl_aaaaaaaaaaaa');
  assert.equal(saved[0].payload.revision, 4);
  assert.deepEqual(saved[0].payload.entries.map((e) => e.id), [41, 42]);
  assert.equal(saved[0].payload.group, 'webshop');
  await mounted.unmount();
});

test('a cron job\'s message can come from a wheel, with the body as its prefix', async (t) => {
  const harness = await createPreactHarness(t);
  const { MessageSource } = await harness.importDashboardModule('js/wheels-ui.js');
  const changes = [];
  let loads = 0;
  const load = async () => { loads += 1; return wheels; };
  const edits = [];
  const view = (source, wheelId) => harness.html`<${MessageSource} id="w" source=${source} wheelId=${wheelId} recipients=${4}
    loadWheels=${load} onChange=${(c) => changes.push(c)} onEditWheel=${(w) => edits.push(w.id)} />`;
  const mounted = await harness.mount(view('text', ''));
  assert.equal(loads, 0, 'fixed text reads no wheels');
  await harness.act(() => harness.fireEvent(mounted.container.querySelector('[data-source="wheel"]'), 'click'));
  assert.deepEqual(changes.pop(), { source: 'wheel', wheelId: '' });
  await mounted.rerender(view('wheel', 'whl_aaaaaaaaaaaa'));
  await settle(harness);
  assert.equal(loads, 1);
  const select = mounted.container.querySelector('#w');
  assert.match([...select.options].map((o) => o.textContent).join('|'), /dev-nudges · group:webshop · 2 messages · shuffle bag · no repeat/);
  assert.match(mounted.container.querySelector('[data-wheel-fanout]').textContent, /each of the 4 agents gets its own bag/);
  await harness.act(() => harness.fireEvent(mounted.container.querySelector('[data-wheel-edit]'), 'click'));
  assert.deepEqual(edits, ['whl_aaaaaaaaaaaa'], '✎ edit wheel opens the picked wheel');
  // A wheel saved meanwhile is read again.
  const { announceAutomationsChanged } = await harness.importDashboardModule('js/jobs-controller.js');
  await harness.act(() => announceAutomationsChanged(harness.document));
  await settle(harness);
  assert.equal(loads, 2);
  await mounted.unmount();
});

test('a trigger\'s message action from a wheel needs a wheel picked, and the source follows its action', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { TriggerDialogRoot }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-triggers.js'),
  ]);
  const state = createJobsState({ snapshot: harness.signals.signal({ groups: [] }), prefs: prefs() });
  state.initialize();
  state.openTriggerEdit({
    id: 3, name: 'nudge', enabled: true, row_version: 2, source: 'pr.opened', scope: 'global', draft_filter: 'exclude',
    actions: [
      { type: 'message', message: { target: 'pr.author_agent', subject_template: '', body_template: '', wheel_id: 'whl_aaaaaaaaaaaa', wheel_name: 'dev-nudges' } },
      { type: 'message', message: { target: 'pr.author_agent', subject_template: '', body_template: 'fixed' } },
    ],
  });
  let saved = null;
  const mounted = await harness.mount(harness.html`<${TriggerDialogRoot} state=${state} actions=${{
    saveTrigger: async (request) => { saved = request; return {}; }, loadWheels: async () => wheels,
  }} />`);
  const c = mounted.container;
  const then = [...c.querySelectorAll('.trigger-step-head')].find((button) => button.textContent.includes('THEN'));
  await harness.act(() => harness.fireEvent(then, 'click'));
  await settle(harness);
  const sources = () => [...c.querySelectorAll('[data-message-source]')].map((el) => el.dataset.messageSource);
  assert.deepEqual(sources(), ['wheel', 'text']);
  // Removing the first action leaves the second its own (fixed text) source.
  await harness.act(() => harness.fireEvent(c.querySelector('.trigger-action-editor-head .ui-btn'), 'click'));
  assert.deepEqual(sources(), ['text']);
  // From wheel with no wheel picked does not save, even with a prefix.
  await harness.act(() => harness.fireEvent(c.querySelector('[data-source="wheel"]'), 'click'));
  await harness.act(() => harness.fireEvent(c.querySelector('#trigger-modal form'), 'submit'));
  assert.equal(saved, null, 'a wheel must be picked');
  await harness.act(() => harness.fireEvent(c.querySelector('[data-source="text"]'), 'click'));
  await harness.act(() => harness.fireEvent(c.querySelector('#trigger-modal form'), 'submit'));
  assert.deepEqual(saved.payload.actions.map((a) => a.message), [
    { target: 'pr.author_agent', subject_template: '', body_template: 'fixed', wheel_id: '' },
  ], 'the editor\'s source choice is not sent');
  await mounted.unmount();
});

test('the editor\'s wheel view: slices select their message, steppers change weights, spin lands on a draw, and a stored view choice is read safely', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, ui] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/wheels-ui.js'),
  ]);
  const store = prefs();
  assert.equal(ui.readWheelView(store), 'table', 'the table is the default');
  store.setItem('tclaude.dash.wheelEditorView', 'bogus');
  assert.equal(ui.readWheelView(store), 'table');
  assert.equal(ui.readWheelView({ getItem: () => { throw new Error('blocked'); } }), 'table', 'blocked storage still renders');

  const state = createJobsState({ snapshot: harness.signals.signal({ groups: [] }), prefs: prefs() });
  state.initialize();
  const saved = [];
  const actions = { closeWheelDialog: state.closeWheelDialog, saveWheel: async (m) => { saved.push(m); return {}; } };
  state.openWheelEdit(wheels[0]);
  const mounted = await harness.mount(harness.html`<${ui.WheelDialogRoot} state=${state} actions=${actions} confirmDiscard=${async () => true} />`);
  const doc = harness.document;
  const q = (sel) => doc.querySelector(sel);
  await harness.act(() => harness.fireEvent(q('[data-wheel-view="wheel"]'), 'click'));
  assert.equal(q('[data-wheel-view="wheel"]').getAttribute('aria-pressed'), 'true');
  assert.equal(q('.wheel-entries'), null, 'the table gives way to the wheel');
  assert.equal(doc.querySelectorAll('[data-wheel-slice]').length, 2);
  assert.match(q('[data-wheel-slice="1"] title').textContent, /#2 Is your PR description still true\? · 37\.5%/);
  assert.equal(q('.wheel-pie-total').textContent, '8');

  // A slice opens its message's subject and body beside the wheel.
  assert.equal(q('[aria-label="Body of message 2"]'), null);
  // linkedom's SVG elements have no onclick property, so Preact registers
  // the handler under 'Click' (browsers have it, and get 'click').
  await harness.act(() => harness.fireEvent(q('[data-wheel-slice="1"]'), 'onclick' in q('[data-wheel-slice="1"]') ? 'click' : 'Click'));
  assert.ok(q('[data-wheel-slice="1"]').getAttribute('class').includes('selected'));
  const body = q('[aria-label="Body of message 2"]');
  setValue(body, 'Is your PR Background / Purpose still true?');
  await harness.act(() => harness.fireEvent(body, 'input'));

  // Steppers move a weight by one; parking takes the slice away.
  await harness.act(() => harness.fireEvent(q('[aria-label="Raise the weight of message 1"]'), 'click'));
  assert.equal(q('.wheel-pie-total').textContent, '9');
  for (let i = 0; i < 3; i += 1) await harness.act(() => harness.fireEvent(q('[aria-label="Lower the weight of message 2"]'), 'click'));
  assert.equal(q('[aria-label="Lower the weight of message 2"]').disabled, true, 'not below 0');
  assert.equal(doc.querySelectorAll('[data-wheel-slice]').length, 1, 'a parked message has no slice');
  assert.match(q('[data-wheel-list="1"]').textContent, /parked/);

  // Spin deals ten (all #1 now) and turns the wheel onto the first.
  await harness.act(() => harness.fireEvent(q('[data-wheel-spin]'), 'click'));
  assert.equal(doc.querySelectorAll('[data-wheel-draws] .wheel-draw').length, 10);
  const turn = q('.wheel-pie-turn').getAttribute('style');
  assert.match(turn, /rotate\((\d+(\.\d+)?)deg\)/);
  assert.ok(Number(turn.match(/rotate\(([\d.]+)deg\)/)[1]) >= 3 * 360, 'it spins');
  // The turn stays with the draws across a view switch.
  await harness.act(() => harness.fireEvent(q('[data-wheel-view="table"]'), 'click'));
  await harness.act(() => harness.fireEvent(q('[data-wheel-view="wheel"]'), 'click'));
  assert.equal(q('.wheel-pie-turn').getAttribute('style'), turn);

  await harness.act(() => harness.fireEvent(q('#wheel-save'), 'click'));
  await settle(harness);
  assert.deepEqual(saved[0].payload.entries.map((e) => [e.id, e.weight, e.text]),
    [[41, 6, 'Before you push, re-run only the tests you touched.'], [42, 0, 'Is your PR Background / Purpose still true?']]);
  await mounted.unmount();
});
