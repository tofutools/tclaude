// A link to a task's card (task-route.js, docs/taskboard.md "A link to a task's card"):
// /groups?card=<task-id>[@<node>]:<group> shows the card on its board, outlined and focused,
// and opens nothing. What the operator has remembered as folded or filtered is not written.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const ago = (minutes) => new Date(Date.now() - minutes * 60_000).toISOString();
const row = (id, title, extra = {}) => ({ id, group: 'crew', title, stage: 'next', status: 'open', depends_on: [], created_at: ago(5), updated_at: ago(2), attachments: [], ...extra });

globalThis.requestAnimationFrame ??= (fn) => setTimeout(() => fn(Date.now()), 16);
globalThis.cancelAnimationFrame ??= (id) => clearTimeout(id);

// Every element that no closed fold is around has a box, and scrollIntoView is recorded.
function layout(t, harness) {
  const proto = harness.window.HTMLElement.prototype;
  const saved = ['getClientRects', 'getBoundingClientRect', 'scrollIntoView'].map((name) => [name, Object.getOwnPropertyDescriptor(proto, name)]);
  const scrolled = [];
  proto.getClientRects = function getClientRects() { return this.closest?.('[hidden]') ? [] : [{}]; };
  proto.getBoundingClientRect = () => ({ top: 100, bottom: 120, left: 10, right: 110, width: 100, height: 20 });
  proto.scrollIntoView = function scrollIntoView() { scrolled.push(this.dataset?.taskId || this.dataset?.epic || this.className); };
  t.after(() => { for (const [name, desc] of saved) { if (desc) Object.defineProperty(proto, name, desc); else delete proto[name]; } });
  return scrolled;
}

const until = async (harness, check, what) => {
  for (let i = 0; i < 150; i += 1) {
    if (check()) return;
    await harness.act(() => new Promise((r) => setTimeout(r, 20)));
  }
  assert.fail(`timed out waiting for ${what}`);
};

const KEY = (name) => `tclaude.dash.groups.taskboard.${name}.crew`;

async function mountBoard(t, { prefs = {}, tasks = [row('tk_1', 'Notes')], closed = [], entry = {}, api = true, late = null, group = { name: 'crew', members: [] } } = {}) {
  const harness = await createPreactHarness(t);
  const [{ TaskboardSection }, { dashPrefs }, route, routes, { dashboardState }] = await Promise.all(['groups-taskboard', 'prefs', 'task-route', 'overlay-routes', 'snapshot-store']
    .map((name) => harness.importDashboardModule(`js/${name}.js`)));
  const before = { 'tclaude.dash.groups.fused.taskboard.crew': '0', ...prefs };
  for (const [key, value] of Object.entries(before)) dashPrefs.setItem(key, value);
  const writes = [];
  const setItem = dashPrefs.setItem;
  const removeItem = dashPrefs.removeItem;
  dashPrefs.setItem = (key, value) => { writes.push(key); return setItem.call(dashPrefs, key, value); };
  dashPrefs.removeItem = (key) => { writes.push(key); return removeItem.call(dashPrefs, key); };
  t.after(() => { dashPrefs.setItem = setItem; dashPrefs.removeItem = removeItem; route.leaveCard(); for (const key of Object.keys(before)) dashPrefs.removeItem(key); });
  const board = { group: 'crew', group_id: 1, counts: { live: tasks.length, backlog: 0 }, tasks, closed, ...entry };
  const source = { context: harness.signals.signal({ groups: [board] }), status: harness.signals.signal('ready'), attach: () => () => {},
    refresh: async () => { if (late) source.context.value = { groups: [{ ...board, tasks: [...tasks, late] }] }; } };
  const read = async (id) => row(id, 'archived');
  const calls = { task: read, activity: async (id) => ({ id, entries: [] }), edit: async () => ({}), status: async () => ({}), move: async () => ({}), stage: async () => ({}), backlog: async () => ({}) };
  const { container } = await harness.mount(harness.html`<${TaskboardSection} group=${group} snapshot=${{ groups: [group] }} source=${source} api=${api ? calls : null} />`);
  const scrolled = layout(t, harness);
  // The router restores a location's overlays after the tab is shown.
  const go = (params) => harness.act(async () => { dashboardState.activeTab.value = 'groups'; routes.restoreOverlays(params); });
  const card = (id) => container.querySelector(`[data-task-id="${id}"]`);
  const modal = () => harness.document.querySelector('#taskboard-edit-modal');
  return { harness, source, c: container, go, card, modal, scrolled, writes, route, routes, dashboardState, dashPrefs };
}

const shown = async (m, id = 'tk_1') => {
  await m.go({ card: `${id}:crew` });
  await until(m.harness, () => m.scrolled.includes(id), `the scroll to ${id}`);
  return m.card(id);
};

test('a link to a card unfolds the board for it, outlines it and gives it the focus, and opens and stores nothing', async (t) => {
  const m = await mountBoard(t);
  assert.equal(m.card('tk_1'), null, 'the board is folded');
  // The page has dialogs that are closed.
  const closed = m.harness.document.createElement('div');
  closed.innerHTML = '<div hidden><div aria-modal="true"></div></div>';
  m.harness.document.body.append(closed);
  t.after(() => closed.remove());
  const card = await shown(m);
  assert.ok(m.harness.document.querySelector('#drop-landing-layer .card-shown'), 'outlined');
  assert.equal(m.harness.document.activeElement, card.querySelector('.tb-title'), 'Enter opens it');
  assert.equal(m.modal(), null);
  assert.deepEqual(m.writes, []);
  assert.equal(m.routes.overlayParams().card, 'tk_1:crew', 'a reload shows it again');
  await until(m.harness, () => !m.harness.document.querySelector('.card-shown'), 'the end of the outline');
});

test('another tab ends it, and the board is folded as it was', async (t) => {
  const m = await mountBoard(t);
  await shown(m);
  await m.harness.act(async () => { m.dashboardState.activeTab.value = 'chat'; });
  assert.equal(m.routes.overlayParams().card, '');
  assert.equal(m.card('tk_1'), null);
  assert.deepEqual(m.writes, []);
});

test('the operator folds the board while the card is shown: that holds', async (t) => {
  const m = await mountBoard(t);
  await shown(m);
  await m.harness.act(async () => { m.harness.fireEvent(m.c.querySelector('.gf-section-toggle'), 'click'); });
  assert.equal(m.card('tk_1'), null);
  assert.deepEqual(m.writes, ['tclaude.dash.groups.fused.taskboard.crew']);
});

const EPIC = row('tk_e', 'Epic', { kind: 'epic', progress: {} });
const HIDING = {
  'a cell past its cap': { tasks: [...'abcdefg'].map((n) => row(`tk_0${n}`, n)).concat(row('tk_1', 'last')) },
  'a cell past its cap, by agent': { prefs: { [KEY('lanes-by')]: 'agent' }, tasks: [...'abcdefg'].map((n) => row(`tk_0${n}`, n)).concat(row('tk_1', 'last')) },
  'the lanes of offline agents': { prefs: { [KEY('lanes-by')]: 'agent' }, tasks: [row('tk_1', 'x', { assignee: { agent_id: 'agt_gone', name: 'gone' } })] },
  'the backlog': { tasks: [row('tk_1', 'parked', { stage: 'backlog' })], entry: { counts: { live: 0, backlog: 1 } } },
  'the backlog, in the list': { prefs: { [KEY('view')]: 'list' }, tasks: [row('tk_1', 'parked', { stage: 'backlog' })], entry: { counts: { live: 0, backlog: 1 } } },
  'a column hidden for me': { prefs: { [KEY('columns-hidden')]: '["ideas"]' }, tasks: [row('tk_1', 'idea', { stage: 'idea' })] },
  'a column the board hides': { tasks: [row('tk_1', 'reviewed', { column: 'review' })], entry: { columns: [{ slug: 'review', label: 'Review', state: 'hidden' }] } },
  'the epic filter': { prefs: { [KEY('epic-filter')]: '{"epic":"tk_e","hide":true}' }, tasks: [EPIC, row('tk_1', 'in no epic')] },
  'a state the list hides': { prefs: { [KEY('view')]: 'list', [KEY('list-hidden')]: '["open","done","dropped"]' } },
  'the history of the list': { prefs: { [KEY('view')]: 'list' }, tasks: [], closed: [row('tk_1', 'done', { status: 'done', closed_at: ago(60) })] },
  'done longer ago than the lanes show': { tasks: [], closed: [row('tk_1', 'done', { status: 'done', closed_at: ago(60 * 24 * 9) }), row('tk_2', 'done', { status: 'done', closed_at: ago(60 * 24 * 9) })] },
  'a dropped task': { tasks: [], closed: [row('tk_1', 'dropped', { status: 'dropped', closed_at: ago(60) })] },
};
for (const [what, how] of Object.entries(HIDING)) {
  test(`shown and nothing stored: ${what}`, async (t) => {
    const m = await mountBoard(t, how);
    assert.ok(await shown(m));
    assert.equal(m.card('tk_2'), null, 'no other one comes with it');
    assert.deepEqual(m.writes, []);
    assert.equal(m.modal(), null);
  });
}

test('an epic is shown in the strip', async (t) => {
  const m = await mountBoard(t, { tasks: [EPIC, row('tk_1', 'x', { parent_id: 'tk_e' })] });
  await m.go({ card: 'tk_e:crew' });
  await until(m.harness, () => m.scrolled.includes('tk_e'), 'the scroll to the epic');
  assert.equal(m.harness.document.activeElement.className, 'tb-epic-name');
});

test('a cell that opened for the card is not stored when another one is opened by hand', async (t) => {
  const many = (stage, letter) => [...'abcdefg'].map((n) => row(`tk_${letter}${n}`, n, { stage }));
  const m = await mountBoard(t, { tasks: [...many('next', 'n'), row('tk_1', 'last'), ...many('idea', 'i')] });
  await shown(m);
  await m.harness.act(async () => { m.harness.fireEvent(m.c.querySelector('.tb-cell-more[aria-expanded="false"]'), 'click'); });
  const stored = Object.keys(JSON.parse(m.dashPrefs.getItem(m.writes[0])));
  assert.deepEqual(stored, ['|ideas']);
  m.dashPrefs.removeItem(m.writes[0]);
});

test('the operator hides the backlog while its card is shown: that holds', async (t) => {
  const m = await mountBoard(t, HIDING['the backlog']);
  await shown(m);
  await m.harness.act(async () => { m.harness.fireEvent(m.c.querySelector('.tb-backlog-hide'), 'click'); });
  assert.equal(m.card('tk_1'), null);
});

test('the board folded and unfolded again stays where it is', async (t) => {
  const m = await mountBoard(t);
  await shown(m);
  await until(m.harness, () => !m.harness.document.querySelector('.card-shown'), 'the end of the outline');
  const fold = () => m.harness.act(async () => { m.harness.fireEvent(m.c.querySelector('.gf-section-toggle'), 'click'); });
  await fold();
  await fold();
  await m.harness.act(() => new Promise((r) => setTimeout(r, 60)));
  assert.ok(m.card('tk_1'));
  assert.equal(m.scrolled.filter((id) => id === 'tk_1').length, 1);
  assert.equal(m.harness.document.querySelector('.card-shown'), null);
});

test('the history closed by hand closes over the card too', async (t) => {
  const m = await mountBoard(t, HIDING['the history of the list']);
  await shown(m);
  const toggle = () => m.harness.act(async () => { m.harness.fireEvent(m.c.querySelector('.tb-history-toggle'), 'click'); });
  await toggle();
  assert.ok(m.card('tk_1'));
  await toggle();
  assert.equal(m.card('tk_1'), null);
});

test('a task that is newer than what the board has read is shown once it is read', async (t) => {
  const m = await mountBoard(t, { late: row('tk_3', 'new') });
  assert.ok(await shown(m, 'tk_3'));
  assert.equal(m.modal(), null);
});

test('under a form that is open nothing moves', async (t) => {
  const m = await mountBoard(t, { tasks: [...'abcdefg'].map((n) => row(`tk_0${n}`, n)).concat(row('tk_1', 'last')) });
  await m.go({ card: 'tk_1:crew', task: 'tk_0a:crew' });
  await until(m.harness, m.modal, 'the form');
  await m.harness.act(() => new Promise((r) => setTimeout(r, 80)));
  assert.equal(m.harness.document.querySelector('.card-shown'), null);
  assert.ok(m.modal().contains(m.harness.document.activeElement) || m.harness.document.activeElement === m.harness.document.body);
});

test('the view of several machines has this one\'s boards, and a link is for the board that is seen', async (t) => {
  const fleet_node = { id: 'inst_l', name: 'laptop', local: true, page: true };
  const m = await mountBoard(t, { prefs: { 'tclaude.dash.groups.fused.taskboard.crew@laptop': '1' }, group: { name: 'crew@laptop', members: [], fleet_node } });
  assert.ok(m.card('tk_1'), 'drawn');
  const { documentElement } = m.harness.document;
  t.after(() => { documentElement.classList.remove('scope-fused'); m.c.removeAttribute('id'); });
  documentElement.classList.add('scope-fused');
  await m.go({ card: 'tk_1:crew' });
  await m.harness.act(() => new Promise((r) => setTimeout(r, 60)));
  assert.deepEqual(m.scrolled, [], 'the page\'s own view is out of sight');
  await m.go({ card: '' });
  m.c.id = 'fleetview-fused-groups-root';
  await shown(m);
  assert.equal(m.modal(), null);
});

test('a task that the board has no card for opens, in place of the card', async (t) => {
  const m = await mountBoard(t);
  const announced = [];
  m.harness.document.addEventListener(m.routes.OVERLAY_EVENT, (event) => announced.push(event.detail));
  await m.go({ card: 'tk_9:crew' });
  await until(m.harness, m.modal, 'the form');
  assert.deepEqual([m.routes.overlayParams().card, m.routes.overlayParams().task], ['', 'tk_9:crew']);
  assert.deepEqual(announced, [{ closed: false, replace: true }], 'no step of its own in the history');
});

test('a card on another group\'s board, or another machine\'s, is not this one\'s', async (t) => {
  const m = await mountBoard(t, { prefs: { 'tclaude.dash.groups.fused.taskboard.crew': '1' } });
  await m.go({ card: 'tk_1:other' });
  await m.go({ card: 'tk_1@inst_x:crew' });
  assert.equal(m.harness.document.querySelector('.card-shown'), null);
  assert.deepEqual(m.scrolled, []);
});

test('the address is of the Groups tab alone; on the phone it names the Board', async (t) => {
  const harness = await createPreactHarness(t);
  const { cardPath } = await harness.importDashboardModule('js/task-route.js');
  const { fromPath, normalizeLocation } = await harness.importDashboardModule('js/nav-history-core.js');
  assert.equal(cardPath({ taskId: 'tk_1', group: 'my:crew' }), '/groups?card=tk_1%3Amy%3Acrew');
  assert.equal(fromPath('/groups', '?card=tk_1%3Acrew').params.card, 'tk_1:crew');
  assert.equal(fromPath('/groups', '?card=x').params, undefined);
  assert.equal(normalizeLocation({ tab: 'chat', params: { card: 'tk_1:crew' } }).params, undefined);
  harness.document.documentElement.dataset.layout = 'phone';
  t.after(() => { delete harness.document.documentElement.dataset.layout; });
  assert.deepEqual(fromPath(...cardPath({ taskId: 'tk_1', group: 'crew' }).split('?')).params, { card: 'tk_1:crew', own: 'board' });
});

for (const kind of ['task', 'card']) {
  test(`a link to a ${kind} in a group with no Task board says so, and leaves the address`, async (t) => {
    const m = await mountBoard(t);
    const { shellState } = await m.harness.importDashboardModule('js/shell-state.js');
    m.source.refresh = async () => {};
    await m.harness.act(() => { m.source.context.value = { groups: [] }; });
    const before = shellState.toast.value.id;
    await m.go({ [kind]: 'tk_1:crew' });
    await until(m.harness, () => shellState.toast.value.id !== before, 'the notice');
    assert.equal(shellState.toast.value.message, 'There is no Task board of “crew” to show here.');
    assert.equal(m.routes.overlayParams()[kind], '');
  });
}

test('a linked node that does not let its boards be read has none to show either', async (t) => {
  const harness = await createPreactHarness(t);
  const { createTaskboardContextSource } = await harness.importDashboardModule('js/taskboard-context.js');
  let status = 403;
  const source = createTaskboardContextSource({ fetchImpl: async () => ({ ok: status === 200, status, json: async () => ({ groups: [] }) }) });
  await source.refresh();
  assert.deepEqual([source.status.value, source.refused.value], ['error', true]);
  status = 502;
  await source.refresh();
  assert.deepEqual([source.status.value, source.refused.value], ['error', false]);
});
