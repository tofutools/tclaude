import test from 'node:test';
import assert from 'node:assert/strict';
import { assertAbsent } from './assertions.mjs';
import { createPreactHarness } from './preact-harness.mjs';

// The permission editor as it opens on one agent. What counts is the daemon's
// answer, given here by hand: the page must show it and not judge it.

const slug = (name, more = {}) => ({ slug: name, description: `${name} does it. And more.`, scope_dims: [], ...more });
const SLUGS = [slug('chat.post'), slug('groups.members.stop'), slug('proxy.github.write', { scope_dims: ['remote'] }), slug('self.rename'), slug('agent.clone')];

const snapshotOf = ({ overrides = {}, scopes = {}, rules = {} } = {}) => ({
  agents: [{ agent_id: 'agt_ui', conv_id: 'conv-ui', title: 'checkout-ui', online: true, groups: ['webshop'] }],
  groups: [], sudo: [], slugs: SLUGS,
  permissions: { defaults: [], overrides: { 'conv-ui': overrides }, scopes: { 'conv-ui': scopes }, rules: { 'conv-ui': rules }, scope_dim_options: {} },
});
const OWN = { source: 'override', effect: 'grant' };
const GROUP = { source: 'group', group: 'webshop', effect: 'grant' };
const answerOf = (sources) => ({ sources, groups: ['webshop'], owned_groups: [] });

async function open(harness, { snapshot, answer, node = '', ask }) {
  const [{ createMessageAccessDialogState }, { MessageAccessDialogApp }] = await Promise.all([
    harness.importDashboardModule('js/message-access-dialog-state.js'), harness.importDashboardModule('js/message-access-dialog-island.js'),
  ]);
  const state = createMessageAccessDialogState(); const saved = []; const asked = [];
  state.openAgentPermissions({ conv: 'conv-ui', label: 'checkout-ui', node });
  const actions = {
    savePermissions: async (_, selection, scopes, owner, carry, rules) => { saved.push({ selection, scopes, rules }); },
    permissionSources: ask || (async (_, draft) => { asked.push(draft); return typeof answer === 'function' ? answer(draft) : answer; }),
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  await harness.mount(harness.html`<${MessageAccessDialogApp} state=${state} actions=${actions} snapshot=${snapshot} confirmDiscard=${async () => true}/>`, host);
  const until = async (what, met) => {
    for (let i = 0; i < 100 && !met(); i += 1) await harness.act(() => new Promise((done) => { setTimeout(done, 10); }));
    assert.ok(met(), what);
  };
  const row = (name) => host.querySelector(`.perm-may-row[data-slug="${name}"]`);
  const act = (name, what) => harness.act(() => row(name).querySelector(`[data-act="${what}"]`).click());
  const slugs = () => [...host.querySelectorAll('.perm-may-row')].map((item) => item.getAttribute('data-slug'));
  const tab = (view) => harness.act(() => host.querySelector(`[data-view="${view}"]`).click());
  const save = async () => { await harness.act(async () => { host.querySelector('#perm-edit-submit').click(); }); await until('saved', () => saved.length > 0 || !state.view.value.dialog); };
  return { host, state, saved, asked, until, row, act, slugs, tab, save };
}

test('it opens on what the agent may do, with the source of each and what a deny keeps out', async (t) => {
  const harness = await createPreactHarness(t);
  const page = await open(harness, {
    snapshot: snapshotOf({ overrides: { 'groups.members.stop': 'deny', 'proxy.github.write': 'grant' }, scopes: { 'proxy.github.write': { remote: ['a/b', 'a/c'] } }, rules: { 'proxy.github.write': 'adds' } }),
    answer: answerOf({
      'chat.post': [{ source: 'member', effect: 'grant' }],
      'groups.members.stop': [{ source: 'override', effect: 'deny' }, { ...GROUP, held_back: true }],
      'proxy.github.write': [{ ...OWN, scope: { remote: ['a/b', 'a/c'] }, rule: 'adds' }],
      'self.rename': [{ source: 'default', effect: 'grant' }],
    }),
  });
  await page.until('the view is there', () => page.row('chat.post'));
  assert.equal(page.host.querySelector('#perm-may-sum').textContent,
    'It may do 3 things now: 1 of its own, 1 as a member of webshop, 1 that every agent may. 1 is denied.');
  assert.deepEqual(page.slugs(), ['chat.post', 'groups.members.stop', 'proxy.github.write', 'self.rename'], 'by area, and nothing that it has not');
  assert.match(page.row('chat.post').textContent, /member of webshop/);
  assert.match(page.row('groups.members.stop').textContent, /denied here.*group webshop gives it/);
  assert.match(page.row('proxy.github.write').textContent, /2 repositories.*its own/);
  assert.match(page.row('self.rename').textContent, /every agent/);
  await page.tab('own'); assert.deepEqual(page.slugs(), ['proxy.github.write']);
  await page.tab('denied'); assert.deepEqual(page.slugs(), ['groups.members.stop']);
  await page.tab('all'); assert.equal(page.slugs().length, SLUGS.length);
});

test('one is denied, allowed again, added and removed, and only what changed is saved', async (t) => {
  const harness = await createPreactHarness(t);
  const has = { 'chat.post': [GROUP], 'groups.members.stop': [{ source: 'override', effect: 'deny' }, { ...GROUP, held_back: true }], 'proxy.github.write': [OWN] };
  const page = await open(harness, {
    snapshot: snapshotOf({ overrides: { 'groups.members.stop': 'deny', 'proxy.github.write': 'grant' } }),
    answer: ({ overrides }) => {
      const next = { ...has };
      if (overrides['chat.post'] === 'deny') next['chat.post'] = [{ source: 'override', effect: 'deny' }, { ...GROUP, held_back: true }];
      if (overrides['groups.members.stop'] === 'default') next['groups.members.stop'] = [GROUP];
      if (overrides['proxy.github.write'] === 'default') delete next['proxy.github.write'];
      if (overrides['agent.clone'] === 'grant') next['agent.clone'] = [OWN];
      return answerOf(next);
    },
  });
  await page.until('the view is there', () => page.row('chat.post'));
  await page.act('chat.post', 'deny');
  await page.until('the daemon is asked', () => /denied, not saved/.test(page.row('chat.post').textContent));
  await page.act('chat.post', 'allow');
  await page.until('it is as it was', () => !/denied/.test(page.row('chat.post').textContent));
  assert.equal(page.host.querySelector('#perm-may-changes').textContent, 'No changes');

  await page.act('groups.members.stop', 'allow');
  await page.act('proxy.github.write', 'remove');
  await page.tab('all');
  await page.act('agent.clone', 'add');
  await page.until('all three are in the answer', () => /added, not saved/.test(page.row('agent.clone').textContent) && page.row('proxy.github.write').textContent.includes('removed, not saved'));
  assert.equal(page.host.querySelector('#perm-may-changes').textContent, '3 changes');
  assert.match(page.row('groups.members.stop').textContent, /allowed again, not saved/);
  await page.until('the sum follows', () => /^It may do 3 things once this is saved/.test(page.host.querySelector('#perm-may-sum').textContent));
  await page.save();
  assert.deepEqual(page.saved, [{
    selection: { 'groups.members.stop': 'default', 'proxy.github.write': 'default', 'agent.clone': 'grant' }, scopes: {}, rules: {},
  }]);
});

test('a grant that holds the agent back says of what, and is let add', async (t) => {
  const harness = await createPreactHarness(t);
  const scope = { remote: ['a/b'] };
  const page = await open(harness, {
    snapshot: snapshotOf({ overrides: { 'proxy.github.write': 'grant' }, scopes: { 'proxy.github.write': scope }, rules: { 'proxy.github.write': '' } }),
    answer: ({ rules }) => answerOf({ 'proxy.github.write': rules['proxy.github.write'] === 'adds'
      ? [{ ...OWN, scope, rule: 'adds' }, GROUP] : [{ ...OWN, scope, holds_back: true }, { ...GROUP, held_back: true }] }),
  });
  await page.until('the view is there', () => page.row('proxy.github.write'));
  const row = () => page.row('proxy.github.write');
  assert.match(row().textContent, /in place of group webshop/);
  await page.act('proxy.github.write', 'edit');
  assert.ok(row().querySelector('input[value="instead"]').hasAttribute('checked'), 'the choice says so too');
  await harness.act(() => row().querySelector('.perm-let-add').click());
  await page.until('it adds', () => !/in place of group/.test(row().querySelector('.perm-from-list').textContent));
  assert.ok(row().querySelector('input[value="adds"]').hasAttribute('checked'));
  await page.save();
  assert.deepEqual(page.saved, [{ selection: { 'proxy.github.write': 'grant' }, scopes: { 'proxy.github.write': scope }, rules: { 'proxy.github.write': 'adds' } }]);
});

test('a daemon that gives no sources, and an agent of another machine, keep the list with Default, Grant and Deny', async (t) => {
  const harness = await createPreactHarness(t);
  const nodeAPI = await harness.importDashboardModule('js/node-api.js');
  assert.equal(nodeAPI.isPageNode('inst_other'), false);
  const older = await open(harness, { snapshot: snapshotOf(), ask: async () => { throw new Error('HTTP 404'); } });
  await older.until('the list is there', () => older.host.querySelector('.perm-tristate'));
  assertAbsent(older.host.querySelector('.perm-may'));
  let asked = 0;
  const other = await open(harness, { snapshot: snapshotOf(), node: 'inst_other', ask: async () => { asked += 1; return answerOf({}); } });
  assert.ok(other.host.querySelector('#perm-edit-banner'));
  assert.equal(asked, 0, 'it is not asked for an agent of another machine');
});

test('when the daemon does not answer for a draft, the list says that it is behind', async (t) => {
  const harness = await createPreactHarness(t);
  const page = await open(harness, { snapshot: snapshotOf(), ask: async (_, draft) => {
    if (Object.keys(draft.overrides).length) throw new Error('no connection');
    return answerOf({ 'chat.post': [GROUP] });
  } });
  await page.until('the view is there', () => page.row('chat.post'));
  await page.act('chat.post', 'deny');
  await page.until('it says so', () => /not up to date with your changes: no connection/.test(page.host.textContent));
  assert.ok(page.row('chat.post'), 'and stays');
});

test('the draft starts from what the daemon has now, not from an older snapshot', async (t) => {
  const harness = await createPreactHarness(t);
  const page = await open(harness, {
    snapshot: snapshotOf({ overrides: { 'self.rename': 'deny' } }),
    answer: answerOf({ 'chat.post': [{ source: 'override', effect: 'deny' }, { ...GROUP, held_back: true }], 'self.rename': [{ source: 'default', effect: 'grant' }] }),
  });
  await page.until('the view is there', () => page.row('chat.post')?.querySelector('[data-act="allow"]'));
  assert.ok(page.row('self.rename').querySelector('[data-act="deny"]'), 'the deny in the snapshot is gone since');
  assert.equal(page.host.querySelector('#perm-may-changes').textContent, 'No changes');
});

test('the list that opens when the daemon is away stays, with what is changed in it', async (t) => {
  const harness = await createPreactHarness(t);
  let asked = 0;
  const page = await open(harness, { snapshot: snapshotOf(), ask: async () => {
    asked += 1;
    if (asked === 1) throw new Error('no connection');
    return answerOf({ 'chat.post': [GROUP] });
  } });
  const deny = () => page.host.querySelector('.perm-row[data-slug="chat.post"] [data-effect="deny"]');
  await page.until('the list is there', deny);
  await harness.act(() => deny().click());
  await harness.act(() => new Promise((done) => { setTimeout(done, 250); }));
  assertAbsent(page.host.querySelector('.perm-may'));
  assert.ok(deny().classList.contains('active'), 'the change is still there');
  assert.equal(asked, 1);
  await page.save();
  assert.equal(page.saved[0].selection['chat.post'], 'deny');
});

test('allowing all again takes only the rows that the filter leaves', async (t) => {
  const harness = await createPreactHarness(t);
  const deny = [{ source: 'override', effect: 'deny' }];
  const page = await open(harness, { snapshot: snapshotOf(), answer: answerOf({ 'chat.post': deny, 'self.rename': deny, 'groups.members.stop': deny }) });
  await page.until('the view is there', () => page.host.querySelector('.perm-may'));
  await page.tab('denied');
  const shown = page.slugs();
  await harness.input(page.host.querySelector('#perm-edit-filter'), 'p');
  const some = page.slugs();
  assert.ok(some.length === 2 && shown.length === 3, 'the filter leaves two of three');
  const clear = page.host.querySelector('#perm-may-clear');
  assert.equal(clear.textContent, 'Allow these 2 again');
  await harness.act(() => clear.click());
  await page.save();
  assert.deepEqual(Object.keys(page.saved[0].selection).sort(), [...some].sort());
});
