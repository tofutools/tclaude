import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const own = { kind: 'linked', path: '/r-w', branch: 'w', shared: false, removable: true, unsaved: false };
const none = { kind: 'none', path: '', branch: '', shared: false, removable: false, unsaved: false };
const x = { id: 'id-x', path: '/r-x', branch: 'x', why: 'edited', shared: false, unsaved: true, removable: true };
const s = { id: 'id-s', path: '/r-s', branch: 's', why: 'started', shared: true, unsaved: false, removable: false };

async function open(t, kind, answers, reply) {
  const harness = await createPreactHarness(t);
  const [{ createTransactionDialogState }, { createTransactionDialogActions }, island] = await Promise.all(
    ['state', 'actions', 'island'].map((part) => harness.importDashboardModule(`js/transaction-dialog-${part}.js`)));
  const state = createTransactionDialogState();
  const sent = [], notices = [];
  const actions = createTransactionDialogActions({
    state, notify: (message) => notices.push(message),
    fetchImpl: async (path, { method = 'GET' } = {}) => {
      if (/\/worktree(\?|$)/.test(path)) return Response.json(answers.length > 1 ? answers.shift() : answers[0]);
      if (method === 'GET' || /dependents/.test(path)) return Response.json({});
      sent.push(new URL(path, 'http://here').searchParams);
      return reply(sent.length);
    },
  });
  const { container: root } = await harness.mount(harness.html`<${island.TransactionDialogApp} state=${state} actions=${actions} confirmDiscard=${async () => true} />`);
  const settle = async () => { for (let i = 0; i < 8; i++) await harness.act(() => new Promise((done) => setTimeout(done, 0))); };
  await harness.act(() => { void state.open({ kind: `${kind}-agent`, conv: 'conv-1', agent: 'agt_1', label: 'ann' }); });
  await settle();
  const box = (id) => root.querySelector(id);
  const set = async (input, checked) => { input.checked = checked; await harness.act(() => input.dispatchEvent(new harness.window.Event('change', { bubbles: true }))); };
  const submit = async () => { await harness.act(() => box(kind === 'retire' ? '#retire-ok' : '#delete-agent-ok').click()); await settle(); };
  return { root, box, set, submit, sent, notices, others: () => [...root.querySelectorAll('.wt-other')], error: () => box(kind === 'retire' ? '#retire-error' : '#delete-agent-error')?.textContent || '' };
}

const done = () => Response.json({ worktree: { action: 'pending', detail: 'what became of it' } });

for (const kind of ['retire', 'delete']) {
  test(`${kind}: a worktree that was not created for the agent goes only when it is ticked`, async (t) => {
    const at = await open(t, kind, [{ ...own, others: [x, s] }], done);
    const [first, second] = at.others();
    assert.match(first.textContent, /edited in.*\/r-x · x.*Not created for this agent.*Its branch stays; files that git ignores go too.*unsaved changes/s);
    assert.ok(!first.querySelector('input').checked);
    assert.match(second.textContent, /started in stays.*\/r-s · s.*Another agent works there/s);
    assert.equal(second.querySelector('input'), null, 'where another agent works there is nothing to tick');
    await at.submit();
    assert.equal(at.sent[0].get('delete_worktree'), '1');
    assert.equal(at.sent[0].get('expected_unsaved'), '0');
    assert.deepEqual(at.sent[0].getAll('other_worktree'), []);
  });

  test(`${kind}: only another worktree, ticked`, async (t) => {
    const at = await open(t, kind, [{ ...none, others: [x] }], done);
    assert.equal(at.box(kind === 'retire' ? '#retire-wt' : '#delete-agent-wt'), null, 'it has none of its own');
    await at.set(at.others()[0].querySelector('input'), true);
    await at.submit();
    assert.equal(at.sent[0].get('delete_worktree'), null);
    assert.equal(at.sent[0].get('expected_unsaved'), null);
    assert.deepEqual(at.sent[0].getAll('other_worktree'), ['id-x']);
    if (kind === 'retire') assert.match(at.notices.join(), /what became of it/);
  });

  test(`${kind}: what changed since is shown anew, with nothing ticked`, async (t) => {
    const at = await open(t, kind, [{ ...own, others: [x] }, { ...own, others: [{ ...x, id: 'id-y', branch: 'y' }] }],
      (n) => (n > 1 ? done() : kind === 'retire'
        ? Response.json({ code: 'conflict', error: 'a worktree changed since it was shown; look again and retry' }, { status: 409 })
        : new Response('a worktree changed since it was shown; look again and retry', { status: 409 })));
    await at.set(at.others()[0].querySelector('input'), true);
    await at.submit();
    assert.match(at.error(), /Nothing was done yet/);
    const input = at.others()[0].querySelector('input');
    assert.match(at.others()[0].textContent, /\/r-x · y/);
    assert.ok(!input.checked);
    assert.ok(!input.disabled);
    await at.set(input, true);
    await at.submit();
    assert.deepEqual(at.sent[1].getAll('other_worktree'), ['id-y']);
  });
}

for (const [name, shown, says] of [
  ['unsaved changes', { unsaved: true, unsaved_id: 'u-1' }, 'u-1'],
  ['none', { unsaved: false, unsaved_id: '' }, '0'],
  ['unsaved changes on an older machine, which has no id', { unsaved: true }, '1'],
  ['nothing said about them', { unsaved: undefined }, null],
]) for (const kind of ['retire', 'delete']) {
  test(`${kind}: its own worktree with ${name}`, async (t) => {
    const at = await open(t, kind, [{ ...own, ...shown }], done);
    await at.submit();
    assert.equal(at.sent[0].get('expected_worktree'), '/r-w');
    assert.equal(at.sent[0].get('expected_unsaved'), says);
  });
}

test('retire without the shutdown keeps every worktree', async (t) => {
  const at = await open(t, 'retire', [{ ...own, unsaved: true, others: [x] }], done);
  assert.match(at.box('#retire-wt-row').textContent, /unsaved changes/, 'its own says so as well');
  await at.set(at.others()[0].querySelector('input'), true);
  await at.set(at.box('#retire-shutdown'), false);
  const input = at.others()[0].querySelector('input');
  assert.ok(input.disabled && !input.checked);
  await at.submit();
  assert.deepEqual([...at.sent[0]], [['shutdown', '0']]);
});
