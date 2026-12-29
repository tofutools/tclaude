import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const candidate = (n, more = {}) => ({ conv_id: `conv-${n}`, agent_id: `agt_${n}`, title: `agent ${n}`, status: 'offline', kind: 'agent', category: 'agent', groups: [], ...more });
const lost = (n, more = {}) => ({ id: `id-${n}`, conv_id: `conv-${n}`, agent_id: `agt_${n}`, title: `agent ${n}`, path: `/r-${n}`, branch: `b${n}`, count: 7, files: ['a.js', 'b.js', 'c.js', 'd.js', 'e.js'], ...more });

async function open(t, descriptor, unsavedOf) {
  const harness = await createPreactHarness(t);
  const [{ createTransactionDialogState }, { createTransactionDialogActions }, island] = await Promise.all(
    ['state', 'actions', 'island'].map((part) => harness.importDashboardModule(`js/transaction-dialog-${part}.js`)));
  const state = createTransactionDialogState();
  const asked = [], sent = [];
  let answer = { outcomes: [] };
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const actions = createTransactionDialogActions({
    state,
    fetchImpl: async (path, { method = 'GET', body } = {}) => {
      if (method === 'GET') return Response.json({});
      const said = JSON.parse(body);
      if (path === '/api/cleanup/unsaved') { asked.push(said); return unsavedOf(said, asked.length); }
      sent.push({ path, ...said });
      return Response.json(answer);
    },
  });
  const { container: root } = await harness.mount(harness.html`<${island.TransactionDialogApp} state=${state} actions=${actions} confirmDiscard=${async () => true} />`);
  const settle = async () => { for (let i = 0; i < 12; i++) await harness.act(() => new Promise((done) => setImmediate(done))); };
  const rest = async () => { await harness.act(() => t.mock.timers.tick(300)); await settle(); };
  await harness.act(() => { void state.open(descriptor); });
  await rest();
  const set = async (input, checked) => { input.checked = checked; await harness.act(() => input.dispatchEvent(new harness.window.Event('change', { bubbles: true }))); };
  const click = async (id) => { await harness.act(() => root.querySelector(id).click()); await settle(); };
  return { answers: (next) => { answer = next; }, root, asked, sent, set, click, rest, row: () => root.querySelector('.unsaved-choice'), tick: () => root.querySelector('.unsaved-choice input'),
    ticked: () => { const box = root.querySelector('.unsaved-choice input'); return box.checked ?? box.hasAttribute('checked'); } };
}
const answers = (...ns) => ({ agents }) => Response.json({ unsaved: ns.map((n) => lost(n)).filter((one) => agents.includes(one.agent_id)) });

const three = [1, 2, 3].map((n) => candidate(n));
const DIALOGS = [
  { name: 'retire a group', descriptor: { kind: 'retire-group-preview', group: 'alpha', status: 'offline', candidates: three }, ok: '#retire-preview-submit', worktrees: '#retire-preview-wt', mode: 'retire', path: '/api/groups/alpha/retire' },
  { name: 'retire agents', descriptor: { kind: 'retire-all-preview', status: 'offline', candidates: three }, ok: '#retire-preview-submit', worktrees: '#retire-preview-wt', mode: 'retire', path: '/api/cleanup/agents' },
  { name: 'delete retired agents', descriptor: { kind: 'delete-retired-preview', candidates: three.map((one) => ({ ...one, retired_at: '' })) }, ok: '#delete-retired-submit', worktrees: '#delete-retired-wt', mode: 'delete', path: '/api/cleanup/agents', off: true },
];

for (const { name, descriptor, ok, worktrees, mode, path, off } of DIALOGS) {
  const start = async (t, unsavedOf) => {
    const at = await open(t, descriptor, unsavedOf);
    if (off) { assert.equal(at.asked.length, 0, 'not asked while the worktrees stay'); await at.set(at.root.querySelector(worktrees), true); await at.rest(); }
    assert.deepEqual(at.asked, [{ agents: ['agt_1', 'agt_2', 'agt_3'], mode }]);
    return at;
  };

  test(`${name}: unsaved changes are named, and go only with a tick`, async (t) => {
    const at = await start(t, answers(2));
    assert.match(at.row().textContent, /One worktree has unsaved changes.*agent 2.*7 files: a\.js, b\.js, c\.js, d\.js, e\.js and 2 more.*\/r-2 · b2/s);
    assert.ok(!at.ticked());
    await at.click(ok);
    assert.equal(at.sent[0].path, path);
    assert.ok(!('discard_changes' in at.sent[0]));
  });

  test(`${name}: with the tick those that were shown are sent`, async (t) => {
    const at = await start(t, answers(1, 3));
    await at.set(at.tick(), true);
    await at.click(ok);
    assert.deepEqual(at.sent[0].discard_changes, ['id-1', 'id-3']);
  });

  test(`${name}: nothing is offered or sent when it can't be asked`, async (t) => {
    const at = await start(t, () => new Response('no', { status: 500 }));
    assert.match(at.row().textContent, /Couldn’t check/);
    assert.equal(at.tick(), null);
    await at.click(ok);
    assert.ok(!('discard_changes' in at.sent[0]));
  });
}

test('the tick holds for what was shown, not for an agent that comes later', async (t) => {
  const at = await open(t, DIALOGS[1].descriptor, answers(1, 2));
  const pick = (n) => [...at.root.querySelectorAll('input[type=checkbox]')].find((one) => one.closest('label')?.textContent.includes(`agent ${n}`));
  await at.set(pick(2), false);
  assert.match(at.row().textContent, /Checking/);
  assert.equal(at.tick(), null, 'no tick while it is asked');
  await at.rest();
  assert.deepEqual(at.asked.at(-1).agents, ['agt_1', 'agt_3']);
  await at.set(at.tick(), true);
  assert.ok(at.ticked());
  await at.set(pick(3), false);
  await at.rest();
  assert.ok(at.ticked(), 'the same changes');
  await at.set(pick(2), true);
  await at.rest();
  assert.ok(!at.ticked(), 'others came');
  await at.click('#retire-preview-submit');
  assert.ok(!('discard_changes' in at.sent[0]));
});

test('the worktrees off and on again: it is asked anew, and nothing is agreed to', async (t) => {
  const at = await open(t, DIALOGS[1].descriptor, answers(1));
  await at.set(at.tick(), true);
  const worktrees = () => at.root.querySelector('#retire-preview-wt');
  await at.set(worktrees(), false);
  assert.equal(at.row(), null);
  await at.set(worktrees(), true);
  assert.match(at.row().textContent, /Checking/);
  assert.equal(at.tick(), null);
  await at.rest();
  assert.equal(at.asked.length, 2);
  assert.ok(!at.ticked());
  await at.click('#retire-preview-submit');
  assert.ok(!('discard_changes' in at.sent[0]));
});

test('another file since is something else than what was agreed to', async (t) => {
  const at = await open(t, DIALOGS[1].descriptor, (said, n) => Response.json({ unsaved: [lost(1, { id: n > 1 ? 'id-new' : 'id-1' })] }));
  await at.set(at.tick(), true);
  await at.set([...at.root.querySelectorAll('input[type=checkbox]')].find((one) => one.closest('label')?.textContent.includes('agent 3')), false);
  await at.rest();
  assert.ok(!at.ticked());
});

test('more than a few fold, and what is unknown says so', async (t) => {
  const many = [1, 2, 3, 4, 5].map((n) => candidate(n));
  const at = await open(t, { kind: 'retire-all-preview', status: 'offline', candidates: many },
    () => Response.json({ unsaved: [lost(1, { count: 0, files: [], unknown: true }), lost(2, { count: 1, files: ['a.js'] }), lost(3), lost(4), lost(5)] }));
  assert.match(at.row().textContent, /5 worktrees have unsaved changes.*can’t be told.*1 file: a\.js/s);
  assert.equal(at.row().querySelector('summary').textContent, 'Show 2 more');
  assert.equal(at.row().querySelectorAll('details li').length, 2);
  await at.set(at.root.querySelector('#retire-preview-wt'), false);
  assert.equal(at.row(), null, 'the worktrees stay');
});

test('the cleanup asks when it deletes, not when it retires', async (t) => {
  const at = await open(t, { kind: 'cleanup', mode: 'agents', tier: 'delete', categories: ['agent'], candidates: three }, answers(1));
  const all = [...at.root.querySelectorAll('input[type=checkbox]')].find((one) => one.closest('label')?.textContent.includes('agent 1'));
  await at.set(all, true);
  await at.rest();
  assert.equal(at.asked.at(-1).mode, 'delete');
  await at.set(at.tick(), true);
  await at.click('#cleanup-submit');
  assert.deepEqual(at.sent[0].discard_changes, ['id-1']);
});

test('why a worktree is still there can be read whole in the results', async (t) => {
  const kept = 'worktree kept — /r-1 has unsaved changes that weren’t there when it was asked: 1 file (later.md)';
  for (const { descriptor, ok, path } of DIALOGS) {
    await t.test(path + descriptor.kind, async (t) => {
      const at = await open(t, descriptor, answers());
      const row = (n, detail) => ({ conv_id: `conv-${n}`, title: `agent ${n}`, action: 'retired', result: 'retired', detail });
      at.answers(descriptor.group
        ? { members: [{ ...row(1, 'left 1 group'), worktree: { action: 'kept', detail: kept } }, { ...row(2, 'left 1 group'), worktree: { action: 'removed', detail: 'worktree removed' } }] }
        : { outcomes: [row(1, `left 1 group · ${kept}`), row(2, 'left 1 group · worktree removed (branch b2 kept)')] });
      await at.click(ok);
      const why = [...at.root.querySelectorAll('.cleanup-why')];
      assert.equal(why.length, 1);
      assert.ok(why[0].textContent.endsWith(kept));
      assert.match(why[0].closest('.cleanup-row').textContent, /agent 1/);
      assert.match([...at.root.querySelectorAll('.cleanup-row')][1].querySelector('.meta').getAttribute('title'), /left 1 group/);
    });
  }
});
