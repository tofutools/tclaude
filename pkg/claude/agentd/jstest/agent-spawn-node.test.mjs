import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';
import { comboKeys } from './combobox-helpers.mjs';
import { holdClock, pass } from './held-clock.mjs';

const NODE = 'inst_forge0001';
const harnesses = [{
  name: 'claude', display_name: 'Claude Code',
  models: ['sonnet', 'opus'], effort_levels: ['low', 'high'],
  can_sandbox: true, sandbox_modes: ['inherit', 'on'], default_sandbox: 'inherit', sandbox_mode_help: {},
  can_approval: true, approval_modes: ['inherit', 'plan'], default_approval: 'inherit', approval_mode_help: {},
  can_tools: false, tools_modes: [], default_tools: '', tools_mode_help: {},
  can_ask_timeout: false, ask_timeout_modes: [], default_ask_timeout: '',
  can_remote_control: true, can_auto_memory: true, can_dir_trust: true, dir_trust_store: '~/.claude.json',
}];
const respond = (body, status = 200) => ({ ok: status < 300, status, json: async () => body, text: async () => JSON.stringify(body) });

async function flush(harness, turns = 8) {
  await harness.act(async () => {
    for (let turn = 0; turn < turns; turn += 1) await Promise.resolve();
  });
}

test("a node's spawn actions send every request to that node and keep this machine's tools here", async (t) => {
  const harness = await createPreactHarness(t);
  const { createAgentSpawnActions } = await harness.importDashboardModule('js/agent-spawn-actions.js');
  const calls = []; const terminals = []; const notes = [];
  const fetchImpl = async (url, init = {}) => {
    calls.push([String(url), init.method || 'GET', init.body ? JSON.parse(init.body) : null]);
    if (String(url).endsWith('/spawn-profiles')) return respond([{ name: 'fast' }]);
    if (String(url).endsWith('/spawn-profile-default')) return respond({ name: 'fast' });
    return respond({ agent_id: 'agt_new1', conv_id: 'c1' });
  };
  const editors = [];
  const local = createAgentSpawnActions({ fetchImpl, notify: (m) => notes.push(m), openNodeTerminal: async (o) => { terminals.push(o); }, openProfileEditor: (seed, options) => editors.push([seed, options]) });
  const actions = local.forNode({ node: NODE, nodeId: NODE, name: 'forge' });
  const nodes = [{ id: NODE, name: 'forge', operatorOnly: false }, { id: '', name: 'this node', operatorOnly: false }];
  const onSaved = () => {};
  actions.openProfileEditor({ name: 'seed' }, onSaved, nodes);
  assert.deepEqual(editors, [[{ name: 'seed' }, { editExisting: false, onSaved, nodes }]], 'the profile editor offers where to save');
  assert.deepEqual((await actions.loadProfiles()).map((p) => p.name), ['fast']);
  assert.equal(actions.dashboardDefaultProfile(), 'fast', "the node's global default profile pre-fills");
  assert.match((await actions.pickDirectory({})).error, /forge's folders/);
  await actions.spawn({ url: '/api/groups/build/spawn', body: { name: 'w', auto_focus: true, auto_focus_web: true } });
  await actions.complete({ agent_id: 'agt_new1' }, { name: 'w', group: 'build', autoFocus: true });
  assert.deepEqual(calls.map(([url]) => url), [
    `/api/peer/${NODE}/spawn-profiles`, `/api/peer/${NODE}/spawn-profile-default`, `/api/peer/${NODE}/groups/build/spawn?as=local`,
  ]);
  assert.deepEqual(calls[2][2], { name: 'w', auto_focus: false }, "no window opens on the node's desktop");
  assert.deepEqual(terminals, [{ instance: NODE, agent: 'agt_new1', peerLabel: 'forge', wait: 20000 }], 'the browser terminal opens the new agent');
  assert.match(notes[0], /spawned w → build/);
});

test("the spawn dialog on another node is the local dialog over that node's snapshot", async (t) => {
  holdClock(t);
  const harness = await createPreactHarness(t);
  const [{ AgentSpawnApp }, { createAgentSpawnState }] = await Promise.all([
    harness.importDashboardModule('js/agent-spawn-island.js'),
    harness.importDashboardModule('js/agent-spawn-state.js'),
  ]);
  const urls = [];
  const fetchImpl = async (url) => {
    urls.push(String(url));
    if (String(url).includes('/saved-prompts')) return respond([{ name: 'house-rules', body: 'Follow the house rules.' }]);
    if (String(url).includes('/spawn-profiles') || String(url).includes('/sandbox-profiles')) return respond([]);
    if (String(url).includes('/worktrees')) return respond({ is_repo: false, worktrees: [], branches: [] });
    if (String(url) === '/api/federation/claude-subscription') return respond({ set: true });
    return respond({});
  };
  const prevFetch = harness.window.fetch;
  harness.window.fetch = fetchImpl; globalThis.fetch = fetchImpl;
  t.after(() => { harness.window.fetch = prevFetch; });
  const { createAgentSpawnActions } = await harness.importDashboardModule('js/agent-spawn-actions.js');
  const actions = createAgentSpawnActions({ fetchImpl, loadProfiles: () => { throw new Error("this node's profiles must not load"); } });
  const state = createAgentSpawnState({ getSnapshot: () => ({ groups: [{ name: 'local-only' }], harnesses }) });
  harness.window.HTMLElement.prototype.scrollIntoView = () => {};
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${AgentSpawnApp} state=${state} actions=${actions} confirmDiscard=${async () => true} notify=${() => {}} />`, host);
  state.open({ groupName: 'build', target: { node: NODE, nodeId: NODE, name: 'forge', snapshot: { groups: [{ name: 'build' }], harnesses: [...harnesses, { ...harnesses[0], name: 'codex', display_name: 'Codex', not_found: true }] } } });
  await flush(harness);
  await harness.act(() => pass(300));
  await flush(harness);
  const q = (sel) => host.querySelector(sel);
  assert.match(q('#agent-spawn-title').textContent, /on forge/);
  assert.equal(q('#agent-spawn-remote-intro'), null, 'no request-mode banner');
  assert.deepEqual(await comboKeys(harness, q('#agent-spawn-group')), ['build'], "the node's groups, not this node's");
  assert.deepEqual([...q('#agent-spawn-harness').querySelectorAll('option')].map((o) => o.textContent), ['Claude Code', 'Codex (not installed)']);
  assert.ok(q('.saved-prompt-chip-manage'), 'Manage… saved prompts is there, as locally');
  assert.ok((await comboKeys(harness, q('.saved-prompt-chip-add'))).includes('house-rules'), "the node's prompt library");
  for (const id of ['agent-spawn-cwd-browse', 'agent-spawn-wt-repo-browse']) {
    assert.equal(q(`#${id}`).disabled, true, `${id} stays with this machine`);
  }
  for (const id of ['agent-spawn-save-profile', 'agent-spawn-cwd', 'agent-spawn-harness', 'agent-spawn-queue', 'agent-spawn-attach-btn', 'agent-spawn-focus']) {
    assert.equal(q(`#${id}`).disabled, false, `${id} works as locally`);
  }
  // The Claude login row offers this operator's own subscription, asked of
  // this node: the token is this node's, never forge's.
  const login = q('#agent-spawn-claude-login');
  assert.ok(login, 'a spawn elsewhere offers your own Claude subscription');
  assert.match(login.textContent, /forge's own login.*Your Claude subscription/s);
  Object.defineProperty(login, 'value', { configurable: true, writable: true, value: 'mine' });
  await harness.act(() => harness.fireEvent(login, 'change'));
  assert.match(q('#agent-spawn-claude-login-hint').textContent, /forge holds the token in memory only/);
  const elsewhere = urls.filter((u) => u !== '/api/federation/claude-subscription');
  assert.ok(elsewhere.length > 0 && elsewhere.every((u) => u.startsWith(`/api/peer/${NODE}/`)), `every other request reaches forge: ${urls.join(', ')}`);
  await mounted.unmount();
});

test('a spawn on an unrestricted peer or on this node opens the local dialog there; a restricted peer takes a request', async (t) => {
  const harness = await createPreactHarness(t);
  const [controller, nodeApi] = await Promise.all([
    harness.importDashboardModule('js/agent-spawn-controller.js'),
    harness.importDashboardModule('js/node-api.js'),
  ]);
  const opened = [];
  t.after(controller.registerAgentSpawnController({ open: (o) => opened.push(o) }));
  nodeApi.setSelfNode('inst_desk0001');
  const snap = { groups: [{ name: 'build' }], peer_view: { level: 'unrestricted' } };
  await controller.openRemoteAgentSpawn({ nodeId: NODE, node: 'forge', groupName: 'build', snapshot: snap });
  assert.deepEqual(opened.pop(), { groupName: 'build', profileName: '', role: '', fastMode: false, target: { node: NODE, nodeId: NODE, name: 'forge', snapshot: snap } });
  await controller.openRemoteAgentSpawn({ nodeId: NODE, node: 'forge', groupName: 'build', snapshot: snap, profileName: 'heavy', role: 'reviewer', fastMode: true });
  assert.deepEqual([opened.at(-1).profileName, opened.at(-1).role, opened.pop().fastMode], ['heavy', 'reviewer', true], 'a palette or dock spawn keeps its profile and role');
  await controller.openRemoteAgentSpawn({ nodeId: 'inst_desk0001', node: 'desk', groupName: 'ops', snapshot: { groups: [] } });
  assert.equal(opened.pop().target.nodeId, '', "this node's own agent opens no peer terminal");
  const prepared = [];
  await controller.openRemoteAgentSpawn({ nodeId: NODE, node: 'forge', groupName: 'build', snapshot: { peer_view: { level: 'restricted' } },
    prepare: async (o) => { prepared.push(o.group); return { options: { defaults: {} } }; } });
  assert.deepEqual(prepared, ['build']);
  assert.ok(opened.pop().remote, 'a restricted peer opens request mode');
  const restricted = { peer_view: { level: 'restricted' } };
  await controller.openRemoteAgentSpawn({ nodeId: NODE, node: 'forge', groupName: 'build', snapshot: restricted, profileName: 'heavy', role: 'reviewer',
    prepare: async () => ({ options: { defaults: {} } }) });
  assert.deepEqual([opened.at(-1).chosenProfile, opened.pop().role], ['heavy', 'reviewer'], 'a restricted peer\'s request keeps them too, the profile as a pick');
  await controller.openRemoteAgentSpawn({ nodeId: NODE, node: 'forge', groupName: 'build', snapshot: restricted, profileName: 'heavy',
    prepare: async () => ({ options: { defaults: { profile: 'pinned' } } }) });
  assert.deepEqual([opened.at(-1).profileName, opened.pop().chosenProfile], ['pinned', ''], 'the grant\'s pinned profile still outranks, as on the peer');

  // Without a spawn grant the operator is asked first: declining opens nothing.
  const asked = [];
  const operator = async () => ({ options: { approval: 'operator', defaults: {} } });
  assert.equal(await controller.openRemoteAgentSpawn({ nodeId: NODE, node: 'forge', groupName: 'build', snapshot: restricted, prepare: operator,
    confirm: async (o) => { asked.push(o); return false; } }), null);
  assert.equal(opened.length, 0, 'a declined request opens no dialog');
  assert.match(asked[0].title, /Request an agent on forge/);
  assert.match(asked[0].body, /spawn permission in build on forge.*Fleet config → Spawn requests/s);
  await controller.openRemoteAgentSpawn({ nodeId: NODE, node: 'forge', groupName: 'build', snapshot: restricted, prepare: operator, confirm: async () => true });
  assert.equal(opened.pop().remote.options.approval, 'operator', 'an accepted request opens request mode');
  await controller.openRemoteAgentSpawn({ nodeId: NODE, node: 'forge', groupName: 'build', snapshot: restricted,
    prepare: async () => ({ options: { approval: 'automatic', defaults: {} } }), confirm: async () => assert.fail('a spawn grant asks nothing') });
  assert.ok(opened.pop().remote);
});

test("a node's spawn attachments go to it through this node, in chunks past the peer view's request limit", async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createAgentSpawnActions }, nodeApi] = await Promise.all([harness.importDashboardModule('js/agent-spawn-actions.js'), harness.importDashboardModule('js/node-api.js')]);
  nodeApi.setSelfNode('inst_desk0001');
  const calls = [];
  const fetchImpl = async (url, init = {}) => { calls.push([String(url), init.method || 'GET']); return respond({ files: [{ path: '/tmp/x/a.png' }] }); };
  const actions = createAgentSpawnActions({ fetchImpl, uploadTransport: fetchImpl }).forNode({ node: NODE, nodeId: NODE, name: 'forge' });
  const paths = await actions.uploadAttachments([{ file: new Blob(['png']), name: 'a.png' }]);
  assert.deepEqual(paths, ['/tmp/x/a.png'], "the node's own staged paths, for its spawn");
  assert.deepEqual(calls, [[`/api/peer-upload/${NODE}?path=${encodeURIComponent('/api/spawn-attachments')}`, 'POST']]);
});

test('Save as profile offers the nodes this operator may create profiles on', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ profileSaveNodes }, nodeApi] = await Promise.all([
    harness.importDashboardModule('js/profile-save-nodes.js'),
    harness.importDashboardModule('js/node-api.js'),
  ]);
  nodeApi.setSelfNode('inst_desk0001');
  const views = {
    inst_full0001: { level: 'unrestricted' },
    inst_slug0001: { level: 'restricted', included: ['spawn.profiles.create'], omitted: [] },
    inst_none0001: { level: 'restricted', included: [], omitted: [{ feature: 'spawn.profiles.create', requires: 'node.spawn.profiles.create' }] },
  };
  t.after(nodeApi.setNodeSnapshotSource((node) => (views[node] ? { peer_view: views[node] } : null)));
  const here = { id: '', name: 'this node', operatorOnly: false };
  assert.deepEqual(profileSaveNodes('inst_full0001', 'full'), [{ id: 'inst_full0001', name: 'full', operatorOnly: false }, here], 'unrestricted trust saves as its own operator');
  assert.deepEqual(profileSaveNodes('inst_slug0001', 'slug'), [{ id: 'inst_slug0001', name: 'slug', operatorOnly: true }, here], 'the grant saves operator-only');
  assert.deepEqual(profileSaveNodes('inst_none0001', 'none'), [here], 'without either only this node is offered');
});

test("a failed sandbox preview says why on submit and loads again", async (t) => {
  const harness = await createPreactHarness(t);
  const [{ AgentSpawnApp }, { createAgentSpawnState }] = await Promise.all([
    harness.importDashboardModule('js/agent-spawn-island.js'),
    harness.importDashboardModule('js/agent-spawn-state.js'),
  ]);
  const P = `/api/peer/${NODE}/`;
  let busy = 1;
  const spawned = [];
  const fetchImpl = async (url, init = {}) => {
    const path = String(url).startsWith(P) ? String(url).slice(P.length).split('?')[0] : '';
    if (path === 'sandbox-profile-default' && busy > 0) {
      busy -= 1;
      return respond({ code: 'peer_busy', error: 'peer view concurrency limit reached' }, 503);
    }
    if (path === 'groups/build/spawn') { spawned.push(path); return respond({ agent_id: 'agt_new1' }); }
    if (['saved-prompts', 'roles', 'spawn-profiles', 'sandbox-profiles'].includes(path)) return respond([]);
    if (path === 'worktrees') return respond({ is_repo: false, worktrees: [], branches: [] });
    return respond({});
  };
  const prevFetch = harness.window.fetch;
  harness.window.fetch = fetchImpl; globalThis.fetch = fetchImpl;
  t.after(() => { harness.window.fetch = prevFetch; });
  const { createAgentSpawnActions } = await harness.importDashboardModule('js/agent-spawn-actions.js');
  const actions = createAgentSpawnActions({ fetchImpl, uploadTransport: fetchImpl });
  const state = createAgentSpawnState({ getSnapshot: () => ({ groups: [], harnesses }) });
  harness.window.HTMLElement.prototype.scrollIntoView = () => {};
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${AgentSpawnApp} state=${state} actions=${actions} confirmDiscard=${async () => true} notify=${() => {}} />`, host);
  state.open({ groupName: 'build', target: { node: NODE, nodeId: NODE, name: 'forge', snapshot: { groups: [{ name: 'build' }], harnesses } } });
  const q = (sel) => host.querySelector(sel);
  // until polls the dialog until cond holds (debounced loads land on timers).
  const until = async (cond, what) => {
    for (let attempt = 0; attempt < 500; attempt += 1) {
      await flush(harness);
      if (cond()) return;
      await harness.act(() => new Promise((r) => setTimeout(r, 10)));
    }
    assert.fail(`timed out waiting for ${what}`);
  };
  const preview = () => q('#agent-spawn-sandbox-profile-preview')?.textContent || '';
  const worktreesLoading = () => {
    const box = q('#agent-spawn-worktree-input');
    return !box || /loading…/.test(box.value || box.getAttribute('placeholder') || '');
  };
  await until(() => !worktreesLoading() && /Could not preview sandbox policy/.test(preview()), 'the worktrees and the failed preview');
  const name = q('#agent-spawn-name');
  Object.defineProperty(name, 'value', { configurable: true, writable: true, value: 'w' });
  await harness.act(() => harness.fireEvent(name, 'input'));
  await flush(harness);
  const submit = () => harness.act(() => q('#agent-spawn-submit').click());
  await submit();
  await until(() => /could not load the sandbox policy preview \(.*concurrency limit.*\) — reloading it/.test(q('#agent-spawn-error')?.textContent || ''), 'the preview failure on submit');
  assert.deepEqual(spawned, [], 'nothing spawns on a failed preview');
  await until(() => preview() && !/Could not preview/.test(preview()), 'the reloaded preview');
  await submit();
  await until(() => spawned.length > 0, 'the spawn');
  assert.deepEqual(spawned, ['groups/build/spawn'], 'the reloaded preview lets the spawn through');
  await mounted.unmount();
});

test("a node's own dialog asks it for the channels, and opens the thread there", async (t) => {
  const harness = await createPreactHarness(t);
  const { createAgentSpawnActions } = await harness.importDashboardModule('js/agent-spawn-actions.js');
  const places = { group: 'build', default: 'none', places: [{ id: 'ch_plans', name: 'plans', group: 'build', kind: 'topic' }] };
  const calls = []; const notes = [];
  let chat = places;
  const fetchImpl = async (url) => { calls.push(String(url)); return respond({ chat }); };
  const actions = createAgentSpawnActions({ fetchImpl, notify: (...note) => notes.push(note) }).forNode({ node: NODE, nodeId: NODE, name: 'forge' });
  assert.deepEqual(await actions.loadChatPlaces('build'), { ...places, there: true });
  assert.deepEqual(calls, [`/api/peer/${NODE}/spawn-options/build`]);
  chat = undefined;
  assert.equal(await actions.loadChatPlaces('build'), null, 'an older tclaude has none');
  await actions.complete({ agent_id: 'agt_new1', chat: { thread: 'po_1' } }, { name: 'w', group: 'build' });
  assert.equal(notes[0][2].action.label, 'Open the thread', 'though the answer has no address');
});

test('a second try on another node has the files again, and its thread only in the same group', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ AgentSpawnApp }, { createAgentSpawnState }, { selectSpawnGroup }] = await Promise.all([
    harness.importDashboardModule('js/agent-spawn-island.js'),
    harness.importDashboardModule('js/agent-spawn-state.js'),
    harness.importDashboardModule('js/agent-spawn-model.js'),
  ]);
  const sent = [];
  const fetchImpl = async (url) => respond(String(url).includes('/worktrees') ? { is_repo: false, worktrees: [], branches: [] } : /profiles|prompts/.test(String(url)) ? [] : {});
  const { createAgentSpawnActions } = await harness.importDashboardModule('js/agent-spawn-actions.js');
  const forge = createAgentSpawnActions({ fetchImpl, loadProfiles: async () => [] }).forNode({ node: NODE, nodeId: NODE, name: 'forge' });
  const own = { ...forge,
    uploadAttachments: async (files) => files.map((f) => `/tmp/${f.name}`),
    spawn: async (request) => { sent.push(request.body); throw Object.assign(new Error('cannot run it'), { body: { chat: { thread: 'po_first' } } }); } };
  const state = createAgentSpawnState({ getSnapshot: () => ({ groups: [], harnesses }) });
  harness.window.HTMLElement.prototype.scrollIntoView = () => {};
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${AgentSpawnApp} state=${state} actions=${{ forNode: () => own }} confirmDiscard=${async () => true} notify=${() => {}} />`, host);
  state.open({ groupName: 'build', name: 'w', initialMessage: 'port it', attachments: [{ id: 'a', name: 'plan.txt', size: 3, file: { name: 'plan.txt', size: 3 } }],
    target: { node: NODE, nodeId: NODE, name: 'forge', snapshot: { groups: [{ name: 'build' }], harnesses } } });
  const settle = async () => { await flush(harness); await harness.act(() => new Promise((r) => setTimeout(r, 300))); await flush(harness); };
  await settle();
  // A click before the form has loaded is refused with a word.
  for (let tries = 0; sent.length < 2 && tries < 20; tries += 1) {
    await harness.act(() => host.querySelector('#agent-spawn-submit').click());
    await settle();
  }
  assert.equal(sent.length, 2, host.querySelector('#agent-spawn-error')?.textContent);
  assert.equal(sent[1].chat_thread, 'po_first');
  assert.deepEqual(sent.map((body) => body.attachments), [['/tmp/plan.txt'], ['/tmp/plan.txt']], 'the files are not in that thread');
  const failed = { group: 'build', chatThread: 'po_first', chatIn: { id: 'po_first', sent: { text: 'port it', files: [] } }, cwd: '' };
  const other = selectSpawnGroup(failed, 'ops', { groups: [], chatAway: true });
  assert.deepEqual([other.chatThread, other.chatIn], ['', null], 'the task goes along whole');
  assert.equal(selectSpawnGroup(failed, 'ops', { groups: [] }).chatThread, 'po_first', 'here a thread is for every group');
  await mounted.unmount();
});

test('the dialog begins with what that node takes without a harness, and marks what is not installed', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');
  const row = (name, extra = {}) => ({ ...harnesses[0], name, display_name: name, ...extra });
  const groups = [{ name: 'build' }];
  const codexOnly = [row('claude', { not_found: true }), row('codex', { default: true })];
  const begins = (list) => model.createSpawnDraft({ groups, harnesses: list, groupName: 'build' }).harness;
  assert.equal(begins(codexOnly), 'codex');
  assert.equal(begins([row('claude', { default: true }), row('codex', { not_found: true })]), 'claude');
  assert.equal(begins([row('codex'), row('claude')]), 'claude', 'an older node marks none');

  const context = { groups, harnesses: codexOnly };
  const draft = model.createSpawnDraft({ groups, harnesses: codexOnly, groupName: 'build' });
  assert.equal(model.applySpawnProfile(draft, { name: 'p', harness: 'claude', model: 'opus' }, context).harness, 'claude', 'a profile wins');
  const sparse = model.applySpawnProfile(draft, { name: 'p', model: 'opus' }, context);
  assert.deepEqual([sparse.harness, sparse.model], ['claude', 'opus'], 'one without a harness is Claude Code\'s, as for the daemon');
});

test('a model typed by hand stays when a profile of the same harness names none', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');
  const context = { groups: [{ name: 'build' }], harnesses: [...harnesses, { ...harnesses[0], name: 'codex' }] };
  const draft = { ...model.createSpawnDraft({ ...context, groupName: 'build' }), model: 'my-own-model', customModel: true };
  const applied = (profile) => { const d = model.applySpawnProfile(draft, { name: 'p', ...profile }, context); return [d.harness, d.model, d.customModel]; };
  assert.deepEqual(applied({ harness: 'claude' }), ['claude', 'my-own-model', true]);
  assert.deepEqual(applied({ harness: 'claude', model: 'opus' }), ['claude', 'opus', false], 'the profile\'s own wins');
  assert.deepEqual(applied({ harness: 'codex' }), ['codex', '', false], 'it is not carried to another harness');
});
