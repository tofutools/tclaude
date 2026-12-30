import test from 'node:test';
import assert from 'node:assert/strict';
import { assertAbsent } from './assertions.mjs';
import { createPreactHarness } from './preact-harness.mjs';
import { comboKeys, comboPick } from './combobox-helpers.mjs';

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((resolvePromise, rejectPromise) => {
    resolve = resolvePromise;
    reject = rejectPromise;
  });
  return { promise, resolve, reject };
}

async function mountDialogs(
  t,
  kind,
  descriptor,
  overrides = {},
  confirmDiscard = async () => false,
  snapshot = null,
) {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { ActionDialogApp }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-island.js'),
  ]);
  const state = createActionDialogState();
  if (kind === 'terminal-directory') state.openTerminalDirectory(descriptor);
  else state.dialog.value = { kind, ...descriptor };
  const calls = [];
  const actions = {
    openClone: state.openClone,
    openReincarnate: state.openReincarnate,
    openNest: state.openNest,
    finishChoice: state.finishChoice,
    close: state.close,
    nestModel: () => ({ currentParent: '', candidates: ['alpha', 'beta'] }),
    loadWorktrees: async () => ({
      is_repo: true,
      repo_root: '/repo',
      has_commits: true,
      default_branch: 'main',
      branches: ['main'],
      worktrees: [{ path: '/repo-wt', branch: 'feature', is_main: false }],
    }),
    createWorktree: async (value) => { calls.push(['create-worktree', value]); return { path: '/new-wt' }; },
    cloneAgent: async (value) => { calls.push(['clone', value]); },
    reincarnateAgent: async (value) => { calls.push(['reincarnate', value]); },
    nestGroup: async (value) => { calls.push(['nest', value]); },
    clonePreset: async (value) => { calls.push(['clone-preset', value]); },
    loadExportHistory: async () => [],
    startExport: async () => ({ id: 7 }),
    watchExport: () => () => {},
    downloadExport: (id) => calls.push(['download-export', id]),
    exportReady: (label) => calls.push(['export-ready', label]),
    exportStillRunning: () => calls.push(['export-running']),
    deleteExport: async () => {},
    clearExports: async () => {},
    ...overrides,
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`
    <${ActionDialogApp} state=${state} actions=${actions} confirmDiscard=${confirmDiscard} snapshot=${snapshot} />
  `, host);
  return { harness, host, state, actions, calls, cleanup: () => mounted.unmount() };
}

test('group settings emits complete wizard copy and browses for its default directory', async (t) => {
  const saves = [];
  const snapshot = { value: {
    groups: [{
      name: 'alpha', descr: 'builders', default_cwd: '/repo', default_context: 'shared lore',
      environment: [{ name: 'TEAM', value: 'alpha' }], notify_enabled: true,
      reinject_after_compact: 'identity',
    }],
    profiles: [{ name: 'reviewer' }], sandbox_profiles: [{ name: 'confined' }],
  } };
  const mounted = await mountDialogs(
    t, 'group-settings', { group: 'alpha' }, {
      saveGroupSettings: async (value) => { saves.push(value); },
      pickDirectory: async (options) => {
        assert.deepEqual(options, { startDir: '/repo', title: 'Select the default directory for alpha' });
        return { path: '/picked/repo' };
      },
    },
    async () => true, snapshot,
  );
  const { host } = mounted;

  assert.equal(host.querySelector('#group-settings-title .theme-copy-wizard').textContent,
    'Enchant party: alpha');
  assert.equal(host.querySelector('#group-settings-name').value, 'alpha');
  assert.equal(host.querySelector('#group-settings-name').previousElementSibling.querySelector('.theme-copy-wizard').textContent,
    'Party name');
  assert.equal(host.querySelector('#group-settings-environment-row .cron-create-label .theme-copy-wizard').textContent,
    'Summoning runes');
  assert.equal(host.querySelector('#group-settings-environment-row .sbx-add-row .theme-copy-wizard').textContent,
    '✦ bind rune');
  assert.match(host.querySelector('#group-settings-modal').textContent, /Sanctum/);
  assert.match(host.querySelector('#group-settings-modal').textContent, /Opening lore/);
  assert.match(host.querySelector('#group-settings-modal').textContent, /Loadout/);
  assert.match(host.querySelector('#group-settings-modal').textContent, /Scrying policy/);
  assert.match(host.querySelector('#group-settings-modal').textContent, /Memory ward/);
  assert.equal(host.querySelector('#group-settings-default-cwd-browse .theme-copy-wizard').textContent, 'Scry…');
  host.querySelector('#group-settings-default-cwd-browse').click();
  await mounted.harness.act(() => Promise.resolve());
  assert.equal(host.querySelector('#group-settings-default-cwd').value, '/picked/repo');
  assert.equal(host.querySelector('#group-settings-cancel .theme-copy-wizard').textContent, 'Dispel');
  assert.equal(host.querySelector('#group-settings-submit .theme-copy-wizard').textContent, '✦ Enchant party');
  await mounted.harness.input(host.querySelector('#group-settings-name'), 'beta');
  host.querySelector('#group-settings-submit').click();
  await mounted.harness.act(() => Promise.resolve());
  assert.equal(saves[0].group, 'alpha');
  assert.equal(saves[0].values.name, 'beta');
  assert.equal(saves[0].values.reinjectAfterCompact, 'identity');
  await mounted.cleanup();
});

test('group settings remote policy round-trips inherit, a set policy and a clear back to inherit', async (t) => {
  const saves = [];
  const snapshot = { value: { groups: [{ name: 'alpha', remote_control_policy: 'deny' }], profiles: [], sandbox_profiles: [] } };
  const mounted = await mountDialogs(t, 'group-settings', { group: 'alpha' }, {
    saveGroupSettings: async (value) => { saves.push(value); },
  }, async () => true, snapshot);
  const { host, harness } = mounted;
  const policy = host.querySelector('#group-settings-remote-policy');
  assert.ok(policy.hasAttribute('data-optional-select'));
  assert.deepEqual([...policy.options].map((option) => option.value), ['inherit', 'optin', 'deny']);
  assert.equal(policy.getAttribute('value') ?? policy.value, 'deny', 'the saved policy reopens');
  for (const option of policy.options) option.selected = option.value === 'inherit';
  Object.defineProperty(policy, 'value', { configurable: true, writable: true, value: 'inherit' });
  await harness.act(() => harness.fireEvent(policy, 'change'));
  host.querySelector('#group-settings-submit').click();
  await harness.act(() => Promise.resolve());
  assert.equal(saves[0].values.remoteControlPolicy, 'inherit', 'clearing sends the inherit value the API expects');
  assert.equal(saves[0].initial.remoteControlPolicy, 'deny');
  await mounted.cleanup();
});

test('dirty clone Cancel rejects and accepts through the overlay close transaction', async (t) => {
  let allowDiscard = false;
  let confirmations = 0;
  const mounted = await mountDialogs(
    t,
    'clone-agent',
    { conv: 'abcdefgh-1234', label: 'worker', cwd: '/repo' },
    {},
    async () => {
      confirmations += 1;
      return allowDiscard;
    },
  );
  const { harness, host } = mounted;
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  await harness.input(host.querySelector('#clone-agent-followup'), 'keep this draft');

  host.querySelector('#clone-agent-cancel').click();
  await harness.act(() => Promise.resolve());
  assert.equal(confirmations, 1);
  assert.ok(host.querySelector('#clone-agent-modal'));

  allowDiscard = true;
  host.querySelector('#clone-agent-cancel').click();
  await harness.act(() => Promise.resolve());
  assert.equal(confirmations, 2);
  assertAbsent(host.querySelector('#clone-agent-modal'));
  await mounted.cleanup();
});

test('clone dialog owns worktree state, dirty discard, and exact submit payload', async (t) => {
  const mounted = await mountDialogs(t, 'clone-agent', { conv: 'abcdefgh-1234', label: 'worker', cwd: '/repo' });
  const { harness, host, calls } = mounted;
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  assert.equal(host.querySelector('#clone-agent-meta').textContent.trim(), 'source: worker  ·  /repo');
  assert.equal(host.querySelector('#clone-agent-error').childNodes.length, 0,
    'the shared :empty rule must collapse an error banner before an error exists');
  const worktree = host.querySelector('#clone-agent-worktree');
  assert.ok((await comboKeys(harness, worktree)).includes('wt:/repo-wt'));

  const followUp = host.querySelector('#clone-agent-followup');
  followUp.value = 'continue\ncarefully';
  followUp.dispatchEvent(new harness.window.Event('input', { bubbles: true }));
  await harness.act(() => Promise.resolve());
  const escape = new harness.window.Event('keydown', { bubbles: true });
  Object.defineProperty(escape, 'key', { value: 'Escape' });
  harness.document.dispatchEvent(escape);
  await harness.act(() => Promise.resolve());
  assert.ok(host.querySelector('#clone-agent-modal'), 'discard rejection keeps a dirty dialog open');

  await comboPick(harness, worktree, 'wt:/repo-wt');
  host.querySelector('#clone-agent-submit').click();
  await harness.act(() => Promise.resolve());
  assert.deepEqual(calls[0], ['clone', {
    conv: 'abcdefgh-1234', label: 'worker', followUp: 'continue\ncarefully',
    copyConversation: true, copyOwnership: false, cwd: '/repo-wt', full: true, group: '',
  }]);
  await mounted.cleanup();
});

test("another node's group settings lock this machine's pickers with the reason", async (t) => {
  const snapshot = { value: { groups: [{ name: 'alpha', default_cwd: '/repo' }], peer_view: { level: 'unrestricted' } } };
  const mounted = await mountDialogs(t, 'group-settings', { group: 'alpha', node: 'inst_forge7' }, {}, async () => true, snapshot);
  const { host } = mounted;
  assert.equal(host.querySelector('#group-settings-default-cwd-browse').disabled, true);
  assert.match(host.querySelector('#group-settings-default-cwd-browse-lock').dataset.why, /this machine's folder picker/);
  assert.match(host.querySelector('#group-settings-prompts-lock').dataset.why, /its own node's dashboard/);
  await mounted.cleanup();
});

test("another node's clone shows ownership and worktree locked, with the reason", async (t) => {
  let probed = 0;
  const mounted = await mountDialogs(t, 'clone-agent', { conv: 'agt_ada1', label: 'ada', cwd: '/repo', node: 'inst_forge7' }, {
    loadWorktrees: async () => { probed += 1; return { is_repo: true, worktrees: [] }; },
  });
  const { harness, host, calls } = mounted;
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const ownership = host.querySelector('#clone-agent-copy-ownership');
  assert.equal(ownership.disabled, true);
  assert.equal(ownership.getAttribute('aria-disabled'), 'true');
  assert.match(host.querySelector('#clone-agent-copy-ownership-lock').dataset.why, /group ownership and worktrees[\s\S]*unrestricted trust/);
  assert.equal(host.querySelector('#clone-agent-worktree').disabled, true);
  assert.ok(host.querySelector('#clone-agent-worktree-lock'));
  assert.equal(probed, 0, "a locked worktree reads none of that node's worktrees");
  host.querySelector('#clone-agent-submit').click();
  await harness.act(() => Promise.resolve());
  assert.equal(calls[0][1].full, false);
  assert.equal(calls[0][1].copyOwnership, false);
  await mounted.cleanup();
});

test('reincarnate dialog gates force mode and preserves plain DOM hooks', async (t) => {
  const mounted = await mountDialogs(t, 'reincarnate-agent', { conv: 'abcdefgh-1234', label: 'worker' });
  const { harness, host, calls } = mounted;
  assert.ok(host.querySelector('#reincarnate-self-fields'));
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  assert.equal(harness.document.activeElement.id, 'reincarnate-agent-focus');
  const force = host.querySelector('input[value="force"]');
  force.checked = true;
  force.dispatchEvent(new harness.window.Event('change', { bubbles: true }));
  await harness.act(() => Promise.resolve());
  assertAbsent(host.querySelector('#reincarnate-self-fields'));
  assert.match(host.querySelector('#reincarnate-agent-modal').textContent, /keeps the agent's name; the replaced session is kept as <name>-x/,
    'HTM help copy must render angle brackets as text rather than encoded entities');
  assert.doesNotMatch(host.querySelector('#reincarnate-agent-modal').textContent, /-r-<N>/,
    'the successor keeps its name; it is not renamed to <prev>-r-<N>');
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  assert.equal(harness.document.activeElement.id, 'reincarnate-agent-followup');
  const submit = host.querySelector('#reincarnate-agent-submit');
  assert.equal(submit.disabled, true);
  const followUp = host.querySelector('#reincarnate-agent-followup');
  followUp.value = 'pick up here';
  followUp.dispatchEvent(new harness.window.Event('input', { bubbles: true }));
  await harness.act(() => Promise.resolve());
  assert.equal(submit.disabled, false);
  submit.click();
  await harness.act(() => Promise.resolve());
  assert.equal(calls[0][0], 'reincarnate');
  assert.equal(calls[0][1].mode, 'force');
  assert.equal(calls[0][1].followUp, 'pick up here');
  await mounted.cleanup();
});

test('reincarnate dialog shows an offline-agent error and stays open', async (t) => {
  const mounted = await mountDialogs(
    t,
    'reincarnate-agent',
    { conv: 'abcdefgh-1234', label: 'worker' },
    {
      reincarnateAgent: async () => {
        throw new Error('cannot reincarnate abcdefgh: the agent is offline. Reincarnation can only run on a live agent; resume it first.');
      },
    },
  );
  const { harness, host } = mounted;

  host.querySelector('#reincarnate-agent-submit').click();
  await harness.act(() => Promise.resolve());

  assert.match(host.querySelector('#reincarnate-agent-error').textContent, /agent is offline/);
  assert.match(host.querySelector('#reincarnate-agent-error').textContent, /resume it first/);
  assert.ok(host.querySelector('#reincarnate-agent-modal'),
    'a rejected request stays open so the operator can read the error');
  await mounted.cleanup();
});

test('nest dialog uses an explicit parent model and controlled selection', async (t) => {
  const mounted = await mountDialogs(t, 'nest-group', { group: 'child' }, {
    nestModel: () => ({ currentParent: 'alpha', candidates: ['alpha', 'beta'] }),
  });
  const { harness, host, calls } = mounted;
  const parent = host.querySelector('#group-nest-parent');
  assert.ok(parent.querySelector('option[value="alpha"]'));
  [...parent.options].forEach((option) => option.removeAttribute('selected'));
  parent.querySelector('option[value="beta"]').setAttribute('selected', '');
  await harness.act(() => parent.dispatchEvent(new harness.window.Event('change', { bubbles: true })));
  const enter = new harness.window.Event('keydown', { bubbles: true });
  Object.defineProperty(enter, 'key', { value: 'Enter' });
  host.querySelector('#group-nest-modal [role="dialog"]').dispatchEvent(enter);
  await harness.act(() => Promise.resolve());
  assert.deepEqual(calls[0], ['nest', { group: 'child', parent: 'beta', node: '' }]);
  await mounted.cleanup();
});

test('action model normalizes handoffs and excludes descendants from nesting', async (t) => {
  const harness = await createPreactHarness(t);
  const { descendantsOf, normaliseFollowUp } = await harness.importDashboardModule('js/action-dialog-actions.js');
  assert.equal(normaliseFollowUp(' one\n\ttwo  three '), 'one two three');
  assert.deepEqual([...descendantsOf('a', [
    { name: 'a' }, { name: 'b', parent: 'a' }, { name: 'c', parent: 'b' }, { name: 'x' },
  ])].sort(), ['a', 'b', 'c']);
});

test('group settings saves against the old name before renaming the group', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { createActionDialogActions }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-actions.js'),
  ]);
  const state = createActionDialogState();
  const requests = [];
  const notices = [];
  let refreshes = 0;
  const actions = createActionDialogActions({
    state,
    fetchImpl: async (url, options) => {
      requests.push([url, options]);
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    },
    notify: (message) => notices.push(message),
    refresh: async () => { refreshes += 1; },
  });
  state.openGroupSettings({ group: 'alpha' });
  const owner = state.dialog.value;

  await actions.saveGroupSettings({
    group: 'alpha',
    values: {
      name: ' beta ', descr: ' builders ', defaultCwd: ' /repo ', defaultContext: 'context',
      defaultProfile: 'reviewer', sandboxProfile: 'confined',
      environment: [{ name: ' TEAM ', value: 'alpha' }], maxMembers: '3',
      notifyEnabled: true, remoteControlPolicy: 'optin', reinjectAfterCompact: 'off',
      attachmentURL: ' https://example.com/task ', attachmentLabel: ' Task ',
    },
  }, owner);
  assert.equal(JSON.parse(requests[0][1].body).reinject_after_compact, 'off');

  assert.deepEqual(requests.map(([url]) => url), [
    '/api/groups/alpha',
    '/api/groups/alpha/sandbox-profile',
    '/api/groups/alpha/attachment',
    '/api/groups/alpha/rename',
  ]);
  assert.deepEqual(JSON.parse(requests.at(-1)[1].body), { new_name: 'beta' });
  assert.deepEqual(notices, ['beta: settings saved']);
  assert.equal(refreshes, 1);
  assert.equal(state.dialog.value, null);
});

test("group settings sends only the parts that changed, to the group's own node", async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { createActionDialogActions }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-actions.js'),
  ]);
  const state = createActionDialogState();
  const requests = [];
  const actions = createActionDialogActions({
    state,
    fetchImpl: async (url, options) => {
      requests.push([url, options]);
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    },
    notify: () => {},
    refresh: async () => {},
  });
  const initial = {
    name: 'alpha', descr: 'builders', defaultCwd: '/repo', defaultContext: 'context', defaultProfile: '',
    defaultPrompts: [], sandboxProfile: 'confined', environment: [{ name: 'TEAM', value: 'alpha' }], maxMembers: '3',
    notifyEnabled: true, remoteControlPolicy: 'inherit', reinjectAfterCompact: 'contexts', attachmentURL: '', attachmentLabel: '',
  };
  state.openGroupSettings({ group: 'alpha', node: 'inst_forge7' });
  await actions.saveGroupSettings({ group: 'alpha', node: 'inst_forge7', initial, values: { ...initial, maxMembers: '5', descr: ' builders ' } }, state.dialog.value);
  assert.deepEqual(requests.map(([url, options]) => [url, options.method]), [['/api/peer/inst_forge7/groups/alpha', 'PATCH']]);
  assert.deepEqual(JSON.parse(requests[0][1].body), { max_members: 5 }, 'an unchanged environment or directory is not sent');
});

test("another node's sandbox picker reads that node's posture and catalog and assigns there", async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { createActionDialogActions }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-actions.js'),
  ]);
  const state = createActionDialogState();
  const requests = [];
  const replies = {
    '/api/peer/inst_forge7/agents/c1/sandbox': { sandbox_implementation: 'harness-builtin', harness: 'codex' },
    '/api/peer/inst_forge7/spawn-launch-catalog': {
      harnesses: [{ name: 'codex', display_name: 'Codex', can_sandbox: true, sandbox_modes: ['workspace-write'] }],
      sandbox_impl: { options: [{ value: 'harness-builtin', label: 'harness' }] },
    },
  };
  const actions = createActionDialogActions({
    state,
    getSnapshot: () => ({ harnesses: [], sandbox_impl: {} }),
    fetchImpl: async (url, options = {}) => {
      requests.push([url, options.method || 'GET']);
      return new Response(JSON.stringify(replies[url] || { sandbox_implementation: 'tclaude-layer' }), { status: 200, headers: { 'Content-Type': 'application/json' } });
    },
    notify: () => {},
    refresh: async () => {},
  });
  const posture = await actions.loadSandboxImpl('c1', { node: 'inst_forge7' });
  assert.equal(posture.sandbox_implementation, 'harness-builtin');
  assert.deepEqual(actions.sandboxModes('codex', posture.catalog), ['workspace-write'], "the node's harness, not the page's");
  assert.equal(actions.sandboxImplOptions('codex', posture.catalog).length, 1);
  state.openSandboxImpl({ conv: 'c1', node: 'inst_forge7' });
  await actions.assignSandboxImpl({ conv: 'c1', node: 'inst_forge7', implementation: 'tclaude-layer' }, state.dialog.value);
  assert.deepEqual(requests.at(-1), ['/api/peer/inst_forge7/agents/c1/sandbox', 'POST']);
  assert.equal(state.dialog.value, null);
});

test("another node older than the /sandbox route is read and assigned through /sandbox-impl", async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { createActionDialogActions }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-actions.js'),
  ]);
  const state = createActionDialogState();
  const requests = [];
  const actions = createActionDialogActions({
    state,
    getSnapshot: () => ({ harnesses: [], sandbox_impl: {} }),
    fetchImpl: async (url, options = {}) => {
      requests.push([url, options.method || 'GET']);
      if (url.endsWith('/sandbox')) {
        return new Response(JSON.stringify({ error: 'not shared', code: 'forbidden' }), { status: 403, headers: { 'Content-Type': 'application/json' } });
      }
      return new Response(JSON.stringify({ sandbox_implementation: 'tclaude-layer' }), { status: 200, headers: { 'Content-Type': 'application/json' } });
    },
    notify: () => {},
    refresh: async () => {},
  });
  const posture = await actions.loadSandboxImpl('c1', { node: 'inst_old7' });
  assert.equal(posture.sandbox_implementation, 'tclaude-layer');
  state.openSandboxImpl({ conv: 'c1', node: 'inst_old7' });
  await actions.assignSandboxImpl({ conv: 'c1', node: 'inst_old7', implementation: 'tclaude-layer' }, state.dialog.value);
  assert.deepEqual(requests.slice(-2), [
    ['/api/peer/inst_old7/agents/c1/sandbox', 'POST'],
    ['/api/peer/inst_old7/agents/c1/sandbox-impl', 'POST'],
  ]);
});

test("an older node's real refusal on /sandbox-impl reaches the dialog", async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { createActionDialogActions }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-actions.js'),
  ]);
  const actions = createActionDialogActions({
    state: createActionDialogState(),
    getSnapshot: () => ({ harnesses: [], sandbox_impl: {} }),
    fetchImpl: async (url) => (url.endsWith('/sandbox')
      ? new Response(JSON.stringify({ error: 'not shared', code: 'forbidden' }), { status: 403, headers: { 'Content-Type': 'application/json' } })
      : new Response(JSON.stringify({ error: 'moving out deletes state', code: 'opencode_move_out_confirm' }), { status: 409, headers: { 'Content-Type': 'application/json' } })),
    notify: () => {},
    refresh: async () => {},
  });
  await assert.rejects(
    actions.assignSandboxImpl({ conv: 'c1', node: 'inst_old7', implementation: 'harness-builtin' }),
    (cause) => cause.code === 'opencode_move_out_confirm' && cause.status === 409,
    'the move-out confirm must survive the fallback',
  );
});

test("another node's clone sends only what that node's route takes", async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { createActionDialogActions }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-actions.js'),
  ]);
  const state = createActionDialogState();
  const requests = [];
  const actions = createActionDialogActions({
    state,
    fetchImpl: async (url, options) => {
      requests.push([url, JSON.parse(options.body)]);
      return new Response('{"new_conv":"c2"}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    },
    notify: () => {},
    refresh: async () => {},
  });
  state.openClone({ conv: 'agt_ada1', node: 'inst_forge7' });
  assert.equal(state.dialog.value.node, 'inst_forge7');
  await actions.cloneAgent({ conv: 'agt_ada1', node: 'inst_forge7', label: 'ada', followUp: 'go on', copyConversation: false, copyOwnership: true, cwd: '/x' }, state.dialog.value);
  assert.deepEqual(requests, [['/api/peer/inst_forge7/agents/agt_ada1/clone', { follow_up: 'go on', no_copy_conv: true }]]);
  // On the peer's own page the page fetch reaches the peer: the same fields.
  globalThis.__tclaudeRemoteNode = { id: 'inst_forge7' };
  t.after(() => { delete globalThis.__tclaudeRemoteNode; });
  state.openClone({ conv: 'agt_ada1' });
  await actions.cloneAgent({ conv: 'agt_ada1', label: 'ada', followUp: '', copyConversation: true, copyOwnership: true, cwd: '/x' }, state.dialog.value);
  assert.deepEqual(requests.at(-1), ['/api/agents/agt_ada1/clone', { follow_up: '', no_copy_conv: false }]);
});

test('action mutations preserve endpoint payloads, notifications, and refresh boundaries', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { createActionDialogActions }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-actions.js'),
  ]);
  const state = createActionDialogState();
  const requests = [];
  const notices = [];
  const refreshes = [];
  const fetchImpl = async (url, options) => {
    requests.push([url, options]);
    const payload = url.includes('/clone') ? { new_conv: '12345678-rest', warning: 'late status' }
      : url.includes('/reincarnate') ? { new_title: 'worker-r-2' } : {};
    return new Response(JSON.stringify(payload), { status: 200, headers: { 'Content-Type': 'application/json' } });
  };
  const actions = createActionDialogActions({
    state, fetchImpl,
    notify: (...args) => notices.push(args),
    refresh: async (options) => refreshes.push(options || null),
    getSnapshot: () => ({ groups: [{ name: 'parent' }, { name: 'child', parent: 'parent' }] }),
  });

  state.openClone({ conv: 'source', label: 'worker' });
  const cloneOwner = state.dialog.value;
  await actions.cloneAgent({ conv: 'source', label: 'worker', followUp: 'one\ntwo', copyConversation: false, cwd: '/wt', full: true, group: 'ops', keepEnvironment: true }, cloneOwner);
  assert.equal(requests[0][0], '/api/agents/source/clone');
  assert.deepEqual(JSON.parse(requests[0][1].body), { follow_up: 'one two', no_copy_conv: true, copy_ownership: false, cwd: '/wt', group: 'ops', keep_sandbox: false, keep_environment: true });
  assert.deepEqual(notices[0], ['cloned worker → 12345678 (warning: late status)', true]);
  assert.equal(state.dialog.value, null);

  state.openReincarnate({ conv: 'source', label: 'worker' });
  const reincarnateOwner = state.dialog.value;
  await actions.reincarnateAgent({ conv: 'source', label: 'worker', mode: 'force', focusHint: '', followUp: 'resume now' }, reincarnateOwner);
  assert.equal(requests[1][0], '/api/agents/source/reincarnate');
  assert.deepEqual(JSON.parse(requests[1][1].body), { mode: 'force', follow_up: 'resume now' });
  assert.deepEqual(notices[1], ['reincarnated worker → worker-r-2']);

  state.openNest({ group: 'child' });
  const nestOwner = state.dialog.value;
  await actions.nestGroup({ group: 'child', parent: '' }, nestOwner);
  assert.equal(requests[2][0], '/api/groups/child/parent');
  assert.deepEqual(JSON.parse(requests[2][1].body), { parent: '' });
  assert.deepEqual(refreshes, [null, null, null]);
});

test('preset clone dialog submits controlled names and surfaces create errors', async (t) => {
  const source = { name: 'writer', aliases: ['scribe'], model: 'opus' };
  const mounted = await mountDialogs(t, 'preset-clone', {
    presetKind: 'profile', kindWizard: 'loadout', source, create: async () => {},
  });
  const { harness, host, calls } = mounted;
  await harness.act(() => Promise.resolve());
  assert.equal(harness.document.activeElement.id, 'clone-modal-name');
  const input = host.querySelector('#clone-modal-name');
  input.value = 'writer-copy-2';
  input.dispatchEvent(new harness.window.Event('input', { bubbles: true }));
  await harness.act(() => Promise.resolve());
  host.querySelector('#clone-modal-submit').click();
  await harness.act(() => Promise.resolve());
  assert.deepEqual(calls[0], ['clone-preset', {
    source, create: mounted.state.dialog.value.create, name: 'writer-copy-2',
  }]);
  await mounted.cleanup();

  const failed = await mountDialogs(t, 'preset-clone', {
    presetKind: 'role', kindWizard: 'class', source, create: async () => {},
  }, { clonePreset: async () => { throw new Error('name already exists'); } });
  failed.host.querySelector('#clone-modal-submit').click();
  await failed.harness.act(() => Promise.resolve());
  assert.equal(failed.host.querySelector('#clone-modal-error').textContent, 'name already exists');
  assert.ok(failed.host.querySelector('#clone-modal'), 'failed clone stays open for correction/retry');
  await failed.cleanup();
});

test('preset clone submit is single-flight within one turn and releases after errors', async (t) => {
  const requests = [];
  const mounted = await mountDialogs(t, 'preset-clone', {
    presetKind: 'profile', kindWizard: 'loadout',
    source: { name: 'writer' }, create: async () => {},
  }, {
    clonePreset: () => {
      const request = deferred();
      requests.push(request);
      return request.promise;
    },
  });
  const { harness, host } = mounted;
  await harness.act(() => {
    host.querySelector('#clone-modal-submit').click();
    host.querySelector('#clone-modal-submit').click();
  });
  assert.equal(requests.length, 1, 'same-turn submits start one clone');

  await harness.act(async () => {
    requests[0].reject(new Error('try again'));
    await Promise.resolve();
  });
  assert.equal(host.querySelector('#clone-modal-submit').disabled, false);
  await harness.act(() => {
    host.querySelector('#clone-modal-submit').click();
    host.querySelector('#clone-modal-submit').click();
  });
  assert.equal(requests.length, 2, 'an error releases the guard for one retry');
  await harness.act(async () => {
    requests[1].resolve();
    await Promise.resolve();
  });
  await mounted.cleanup();
});

test('terminal-directory state resolves every result and cancellation path', async (t) => {
  const harness = await createPreactHarness(t);
  const { createActionDialogState } = await harness.importDashboardModule('js/action-dialog-state.js');
  const state = createActionDialogState();

  const worktree = state.openTerminalDirectory({ label: 'worker' });
  assert.equal(state.dialog.value.kind, 'terminal-directory');
  state.finishChoice(state.dialog.value, 'worktree');
  assert.equal(await worktree, 'worktree');

  const canceled = state.openTerminalDirectory({ label: 'worker' });
  state.close();
  assert.equal(await canceled, null);

  const unmounted = state.openTerminalDirectory({ label: 'worker' });
  state.dispose();
  assert.equal(await unmounted, null);
});

test('every action-dialog family refuses same-turn cross-family collisions and permits sequential reuse', async (t) => {
  const harness = await createPreactHarness(t);
  const { createActionDialogState } = await harness.importDashboardModule('js/action-dialog-state.js');
  const create = async () => {};
  const families = [
    ['clone', (state) => state.openClone({ conv: 'clone', label: 'clone' })],
    ['reincarnate', (state) => state.openReincarnate({ conv: 'reincarnate', label: 'reincarnate' })],
    ['nest', (state) => state.openNest({ group: 'nested' })],
    ['task-link', (state) => state.openTaskLink({ conv: 'task', agentLabel: 'task' })],
    ['preset', (state) => state.openPresetClone({ kind: 'profile', kindWizard: 'loadout', source: { name: 'source' }, create })],
    ['export', (state) => state.openExport({ conv: 'export', label: 'export' })],
    ['terminal-directory', (state) => state.openTerminalDirectory({ label: 'terminal' })],
  ];

  for (let index = 0; index < families.length; index += 1) {
    const [name, launch] = families[index];
    const [collisionName, collide] = families[(index + 1) % families.length];
    const state = createActionDialogState();
    const firstResult = launch(state);
    const firstOwner = state.dialog.value;
    assert.ok(firstOwner, `${name} becomes the owner`);

    const collisionResult = collide(state);
    assert.equal(state.dialog.value, firstOwner, `${collisionName} cannot replace ${name}`);
    if (collisionResult instanceof Promise) {
      assert.equal(await collisionResult, null, `${collisionName} reports a refused prompt collision`);
    } else {
      assert.equal(collisionResult, false, `${collisionName} reports a refused collision`);
    }

    assert.equal(state.close(firstOwner), true);
    if (firstResult instanceof Promise) assert.equal(await firstResult, null);
    const sequentialResult = collide(state);
    const sequentialOwner = state.dialog.value;
    assert.ok(sequentialOwner, `${collisionName} opens after ${name} closes`);
    assert.notEqual(sequentialOwner.launchID, firstOwner.launchID);
    state.close(sequentialOwner);
    if (sequentialResult instanceof Promise) assert.equal(await sequentialResult, null);
  }
});

test('a dirty draft retains ownership when another family launches in the same turn', async (t) => {
  const mounted = await mountDialogs(t, 'clone-agent', {
    conv: 'first-agent', label: 'first', cwd: '/repo', launchID: 41,
  });
  const { harness, host, state } = mounted;
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  await harness.input(host.querySelector('#clone-agent-followup'), 'unsaved handoff');
  const owner = state.dialog.value;

  assert.equal(state.openTaskLink({ conv: 'second-agent', agentLabel: 'second' }), false);
  await harness.act(() => Promise.resolve());
  assert.equal(state.dialog.value, owner);
  assert.equal(host.querySelector('#clone-agent-followup').value, 'unsaved handoff');
  assertAbsent(host.querySelector('#task-link-modal'));
  await mounted.cleanup();
});

test('stale owners cannot close or settle a later caller', async (t) => {
  const harness = await createPreactHarness(t);
  const { createActionDialogState } = await harness.importDashboardModule('js/action-dialog-state.js');
  const state = createActionDialogState();

  state.openClone({ conv: 'first' });
  const firstOwner = state.dialog.value;
  state.close(firstOwner);
  state.openClone({ conv: 'second' });
  const secondOwner = state.dialog.value;
  assert.equal(state.close(firstOwner), false);
  assert.equal(state.dialog.value, secondOwner);
  state.close(secondOwner);

  const firstPrompt = state.openTerminalDirectory({ label: 'first' });
  const firstPromptOwner = state.dialog.value;
  assert.equal(state.close(firstPromptOwner), true);
  assert.equal(await firstPrompt, null);
  const secondPrompt = state.openTerminalDirectory({ label: 'second' });
  const secondPromptOwner = state.dialog.value;
  assert.equal(state.finishChoice(firstPromptOwner, 'worktree'), false);
  assert.equal(state.dialog.value, secondPromptOwner);
  assert.equal(state.finishChoice(secondPromptOwner, 'current'), true);
  assert.equal(state.finishChoice(secondPromptOwner, 'start'), false);
  assert.equal(await secondPrompt, 'current');
});

test('a late action completion cannot close the next dialog owner', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { createActionDialogActions }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-actions.js'),
  ]);
  let completeRequest;
  const state = createActionDialogState();
  const actions = createActionDialogActions({
    state,
    fetchImpl: () => new Promise((resolve) => { completeRequest = resolve; }),
    refresh: async () => {},
    notify: () => {},
  });
  state.openClone({ conv: 'first', label: 'first' });
  const firstOwner = state.dialog.value;
  const pending = actions.cloneAgent({
    conv: 'first', label: 'first', followUp: '',
    copyConversation: true, cwd: '',
  }, firstOwner);
  state.close(firstOwner);
  state.openTaskLink({ conv: 'second', agentLabel: 'second' });
  const secondOwner = state.dialog.value;
  completeRequest(new Response('{}', {
    status: 200, headers: { 'Content-Type': 'application/json' },
  }));
  await pending;
  assert.equal(state.dialog.value, secondOwner);
  state.close(secondOwner);
});

test('terminal-directory component publishes choice and cancel without DOM listeners', async (t) => {
  const chosen = await mountDialogs(t, 'terminal-directory', { label: 'worker' });
  chosen.host.querySelector('#term-current').click();
  await chosen.harness.act(() => Promise.resolve());
  assert.equal(chosen.state.dialog.value, null);
  await chosen.cleanup();

  const canceled = await mountDialogs(t, 'terminal-directory', { label: 'worker' });
  canceled.host.querySelector('#term-cancel').click();
  await canceled.harness.act(() => Promise.resolve());
  assert.equal(canceled.state.dialog.value, null);
  await canceled.cleanup();
});

test('export dialog owns submit/error/retry UI and cancels its watcher on close', async (t) => {
  let watcherCleanup = 0;
  let callbacks;
  const mounted = await mountDialogs(t, 'agent-export', { conv: 'abcdefgh-rest', label: 'worker' }, {
    watchExport: (_id, value) => { callbacks = value; return () => { watcherCleanup++; }; },
  });
  const { harness, host, calls } = mounted;
  await harness.act(() => Promise.resolve());
  host.querySelector('#export-agent-submit').click();
  await harness.act(() => Promise.resolve());
  assert.ok(host.querySelector('#export-agent-status'));
  callbacks.onSlow();
  await harness.act(() => Promise.resolve());
  assert.match(host.querySelector('#export-agent-status-note').textContent, /Still working/);
  assert.match(host.querySelector('#export-agent-status-note').textContent, /Still inscribing/);
  callbacks.onFailed({});
  await harness.act(() => Promise.resolve());
  assert.match(host.querySelector('#export-agent-status-note').textContent, /agent did not deliver/);
  assert.match(host.querySelector('#export-agent-status-note').textContent, /hero did not deliver/);
  host.querySelector('#export-agent-retry').click();
  await harness.act(() => Promise.resolve());
  assert.ok(host.querySelector('#export-agent-form'));
  assert.equal(watcherCleanup, 1, 'leaving the working phase cancels the poll watcher');

  host.querySelector('#export-agent-submit').click();
  await harness.act(() => Promise.resolve());
  host.querySelector('#export-agent-cancel').click();
  await harness.act(() => Promise.resolve());
  assert.deepEqual(calls.at(-1), ['export-running']);
  assert.equal(watcherCleanup, 2, 'closing an active export cancels the watcher');
  await mounted.cleanup();
});

test('export submit is single-flight within one turn and releases after request errors', async (t) => {
  const requests = [];
  const mounted = await mountDialogs(t, 'agent-export', { conv: 'abcdefgh-rest', label: 'worker' }, {
    startExport: () => {
      const request = deferred();
      requests.push(request);
      return request.promise;
    },
  });
  const { harness, host } = mounted;
  await harness.act(() => {
    host.querySelector('#export-agent-submit').click();
    host.querySelector('#export-agent-submit').click();
  });
  assert.equal(requests.length, 1, 'same-turn submits start one export');

  await harness.act(async () => {
    requests[0].reject(new Error('export unavailable'));
    await Promise.resolve();
  });
  assert.equal(host.querySelector('#export-agent-submit').disabled, false);
  await harness.act(() => {
    host.querySelector('#export-agent-submit').click();
    host.querySelector('#export-agent-submit').click();
  });
  assert.equal(requests.length, 2, 'a request error releases the guard for one retry');
  await harness.act(async () => {
    requests[1].resolve({ id: 7 });
    await Promise.resolve();
  });
  await mounted.cleanup();
});

test('export polling owns timers and aborts an in-flight request on cleanup', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { createActionDialogActions }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-actions.js'),
  ]);
  const timers = [];
  const cleared = [];
  let aborted = false;
  const actions = createActionDialogActions({
    state: createActionDialogState(),
    refresh: async () => {}, notify: () => {},
    setTimer(fn) { timers.push(fn); return timers.length; },
    clearTimer(id) { cleared.push(id); },
    fetchImpl: (_url, options) => new Promise((_resolve, reject) => {
      options.signal.addEventListener('abort', () => {
        aborted = true;
        reject(Object.assign(new Error('aborted'), { name: 'AbortError' }));
      });
    }),
  });
  const cancel = actions.watchExport(9, {
    onStatus() {}, onReady() {}, onFailed() {}, onSlow() {},
  });
  assert.equal(timers.length, 1);
  const pending = timers[0]();
  cancel();
  await pending;
  assert.equal(aborted, true, 'cleanup aborts the request currently in flight');
  assert.ok(cleared.length >= 1, 'cleanup clears the scheduled poll timer');
});

test('export request errors prefer friendly JSON error fields and retain plain text', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { createActionDialogActions }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-actions.js'),
  ]);
  const responses = [
    new Response(JSON.stringify({ error: 'friendly collision' }), { status: 409 }),
    new Response('plain failure', { status: 400 }),
  ];
  const actions = createActionDialogActions({
    state: createActionDialogState(), refresh: async () => {}, notify: () => {},
    fetchImpl: async () => responses.shift(),
  });
  await assert.rejects(
    actions.startExport({ conv: 'agent', preset: 'summary' }),
    /friendly collision/,
  );
  await assert.rejects(
    actions.startExport({ conv: 'agent', preset: 'summary' }),
    /plain failure/,
  );
});

// The sandbox-implementation picker records durable RELAUNCH intent. Its whole
// correctness rests on two things the row cannot supply: the posture it edits
// comes from the server, and the value it sends is the one the operator picked.

function sandboxImplPosture(overrides = {}) {
  return {
    conv_id: 'agent-conv',
    harness: 'claude',
    sandbox_implementation: 'harness-builtin',
    sandbox: 'on',
    sandbox_source: 'group default profile "confined"',
    online: false,
    resource_cgroup: false,
    ...overrides,
  };
}

function sandboxImplActions(calls, overrides = {}) {
  return {
    loadSandboxImpl: async () => sandboxImplPosture(),
    assignSandboxImpl: async (value) => { calls.push(['assign', value]); },
    sandboxImplOptions: () => ([
      { value: 'harness-builtin', label: 'Claude Code built-in', descr: 'Claude Code owns OS-level containment.' },
      { value: 'resource-only', label: 'Resource limits only', descr: 'No access confinement; runs in its own cgroup.' },
      { value: 'tclaude-layer', label: 'tclaude layer', descr: 'bubblewrap namespace.' },
    ]),
    sandboxModes: () => ['inherit', 'on', 'off'],
    sandboxImplAvailability: () => '',
    ...overrides,
  };
}

function mountStatus(t, state, { online = true, peer, restart, ...options } = {}) {
  const member = { agent_id: 'agt_01', conv_id: 'old', title: 'builder', online, state };
  return mountDialogs(t, 'sandbox-status', { agent: member.agent_id, node: '', restart },
    sandboxImplActions([], options), async () => true,
    { value: { groups: [{ members: [member] }], peer_view: peer } });
}

test('sandbox status opens read-only, separating the recorded launch and next assignment', async (t) => {
  const requested = [];
  const { host, cleanup, harness, state } = await mountStatus(t, {
    harness: 'claude', os_sandbox_state: 'on', sandbox_implementation: 'tclaude-layer',
    sandbox_profiles: [{ scope: 'group', name: 'launch-only' }],
    resource_cgroup: true, resource_memory_limit: '2GB',
    sandbox_access_notices: [{ class: 'degradation', axis: 'filesystem', effect: 'enforced_wider', detail: 'Rule relaxed' }],
  }, {
    loadSandboxImpl: async (id) => { requested.push(id); return sandboxImplPosture({ sandbox_profile: 'new-setting', sandbox_profile_pending: true }); },
    restart: (direction) => requested.push(direction),
  });
  await harness.act(async () => {});
  assert.deepEqual(requested, ['agt_01']);
  assert.match(host.textContent, /Rule relaxed/);
  assert.match(host.textContent, /2GB/);
  assert.match(host.textContent, /launch-only/);
  assert.match(host.textContent, /new-setting/);
  assertAbsent(host.querySelector('pre'), 'raw details stay gated');
  await harness.act(() => host.querySelector('.sandbox-disable').click());
  assert.deepEqual(requested, ['agt_01', 'unlock']);
  assert.equal(state.dialog.value, null);
  await cleanup();
});

test('the status panel checks restart grants separately for restore and temporary disable', async (t) => {
  const peer = { agents: { agt_01: ['groups.members.stop', 'groups.members.resume'] } };
  const mounted = await mountStatus(t, { os_sandbox_state: 'on', sandbox_profiles: [{ name: 'private' }] }, {
    peer, loadSandboxImpl: () => assert.fail('denied agent settings should never be fetched'),
  });
  assert.match(mounted.host.textContent, /private/);
  assertAbsent(mounted.host.querySelector('.sandbox-disable'), 'no full machine access');
  assertAbsent(mounted.host.querySelector('.sandbox-change'), 'no assignment');
  assert.equal(mounted.host.textContent.includes('Current profile rules'), false);
  await mounted.cleanup();
  const calls = [];
  const restored = await mountStatus(t, { os_sandbox_state: 'off', sandbox_mode: 'off', temporary_sandbox_mode: 'off' },
    { peer, restart: (action) => calls.push(action) });
  await restored.harness.act(() => restored.host.querySelector('.ui-btn-primary').click());
  assert.deepEqual(calls, ['restore']);
  await restored.cleanup();
});

test('offline, Codex-owned, and unconfined launches can be inspected without offering a temporary disable', async (t) => {
  for (const [member, online] of [
    [{ os_sandbox_state: 'on' }, false],
    [{ os_sandbox_state: 'on', harness: 'codex', sandbox_implementation: 'harness-builtin' }, true],
    [{ os_sandbox_state: 'off', sandbox_mode: 'off' }, true],
  ]) {
    const { host, cleanup, harness } = await mountStatus(t, member, { online });
    assertAbsent(host.querySelector('.sandbox-disable'), 'no temporary disable');
    assert.ok(host.querySelector('.sandbox-change'));
    await harness.act(async () => {});
    await cleanup();
  }
});

test('sandbox-impl dialog renders the SERVER posture, not the row it was opened from', async (t) => {
  const calls = [];
  // The descriptor deliberately carries no implementation — a row's recorded
  // value describes the last launch, which is a different question.
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker', harness: 'claude' },
    sandboxImplActions(calls),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  assert.ok(host.querySelector('#sandbox-impl-modal'));
  assert.equal(host.querySelector('#sandbox-impl-meta').textContent.trim(), 'worker');
  const options = host.querySelectorAll('#sandbox-impl-options input[type=radio]');
  assert.equal(options.length, 3, 'every catalog option is offered');
  const selected = host.querySelectorAll('#sandbox-impl-options .sandbox-impl-option.selected');
  assert.equal(selected.length, 1, 'exactly one implementation reads as chosen');
  assert.equal(selected[0].querySelector('input[type=radio]').value, 'harness-builtin',
    'the dialog opens on the posture the server reported');
  assert.match(host.querySelector('#sandbox-impl-options').textContent, /current/,
    'the recorded implementation is marked so the operator can see what changes');
  assert.match(host.querySelector('#sandbox-impl-options').textContent, /own cgroup/,
    'each option carries its catalog description — the reason a picker was chosen');

  // Assign is inert until the operator actually moves off the recorded value.
  assert.equal(host.querySelector('#sandbox-impl-assign').disabled, true);
});

test('sandbox-impl dialog assigns the picked implementation and the optional mode pin', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker', harness: 'claude' },
    sandboxImplActions(calls),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  const resourceOnly = [...host.querySelectorAll('#sandbox-impl-options input[type=radio]')]
    .find((option) => option.value === 'resource-only');
  await harness.act(() => resourceOnly.dispatchEvent(
    new harness.window.Event('change', { bubbles: true })));
  const assign = host.querySelector('#sandbox-impl-assign');
  assert.equal(assign.disabled, false, 'a real change enables the action');

  assign.click();
  await harness.act(() => Promise.resolve());
  assert.deepEqual(calls, [['assign', {
    conv: 'agent-conv', label: 'worker', implementation: 'resource-only', sandbox: '', restart: false,
  }]], 'an unpinned mode is sent EMPTY so the server decides what to carry forward');
  assert.equal(assign.textContent.trim(), 'Assign', 'a stopped agent is only assigned');
});

test('sandbox-impl dialog restarts a running agent instead of refusing it', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker', harness: 'claude' },
    sandboxImplActions(calls, { loadSandboxImpl: async () => sandboxImplPosture({ online: true }) }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  assert.ok(host.querySelector('#sandbox-impl-restart'), 'the dialog says the agent will be restarted');
  const resourceOnly = [...host.querySelectorAll('#sandbox-impl-options input[type=radio]')]
    .find((option) => option.value === 'resource-only');
  await harness.act(() => resourceOnly.dispatchEvent(
    new harness.window.Event('change', { bubbles: true })));
  const assign = host.querySelector('#sandbox-impl-assign');
  assert.equal(assign.textContent.trim(), 'Assign & restart');
  assign.click();
  await harness.act(() => Promise.resolve());
  assert.equal(calls.length, 1);
  assert.equal(calls[0][1].restart, true);
});

test('sandbox-impl dialog asks before moving an OpenCode agent out of private state', async (t) => {
  const calls = [];
  const facts = 'This moves 2 conversations out of this OpenCode agent\u2019s private state.';
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls, {
      assignSandboxImpl: async (value) => {
        calls.push(['assign', value]);
        if (!value.confirmMoveOut) throw Object.assign(new Error(facts), { code: 'opencode_move_out_confirm' });
      },
    }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const pick = (value) => harness.act(() => [...host.querySelectorAll('#sandbox-impl-options input[type=radio]')]
    .find((option) => option.value === value)
    .dispatchEvent(new harness.window.Event('change', { bubbles: true })));

  await pick('resource-only');
  assert.equal(host.querySelector('#sandbox-impl-move-out'), null, 'nothing asks before the server does');
  host.querySelector('#sandbox-impl-assign').click();
  await harness.act(() => Promise.resolve());

  assert.ok(host.querySelector('#sandbox-impl-modal'), 'the dialog stays open to ask');
  assert.match(host.querySelector('#sandbox-impl-move-out').textContent, /2 conversations/);
  assert.equal(host.querySelector('#sandbox-impl-error').textContent, '', 'asking is not an error');
  assert.match(host.querySelector('#sandbox-impl-assign').textContent, /Move conversations/);

  // Another choice is another decision: what was shown does not confirm it.
  await pick('harness-builtin');
  assert.equal(host.querySelector('#sandbox-impl-move-out'), null);
  await pick('resource-only');
  host.querySelector('#sandbox-impl-assign').click();
  await harness.act(() => Promise.resolve());
  assert.equal(calls.length, 2);
  assert.equal(calls[1][1].confirmMoveOut, undefined);

  host.querySelector('#sandbox-impl-assign').click();
  await harness.act(() => Promise.resolve());
  assert.equal(calls[2][1].confirmMoveOut, true);
});

test('sandbox-impl dialog changes only the sandbox profile when only it moves', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls, {
      loadSandboxImpl: async () => sandboxImplPosture({
        sandbox_profile: 'loose',
        sandbox_profile_options: ['loose', 'strict'],
        sandbox_profile_tiers: [{ scope: 'group', name: 'crew-base' }, { scope: 'explicit', name: 'loose' }],
      }),
    }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  const select = host.querySelector('#sandbox-impl-profile');
  assert.match(select.querySelector('option[value="loose"]').textContent, /current/,
    'the server-reported profile is marked current');
  assert.match(select.querySelector('option[value=""]').textContent, /default \(global \+ group profiles\)/,
    'no explicit profile is the default, not a "none" that would read as omitting every tier');
  assert.match(select.options[0].textContent, /keep current \(loose\)/,
    'the first option, and the initial choice, keeps the current profile');
  assert.match(host.querySelector('#sandbox-impl-profile-hint').textContent, /group “crew-base”/,
    'the tiers the agent does not own are shown for context');
  assert.equal(host.querySelector('#sandbox-impl-assign').disabled, true);

  [...select.options].forEach((option) => option.removeAttribute('selected'));
  select.querySelector('option[value="strict"]').setAttribute('selected', '');
  await harness.act(() => select.dispatchEvent(new harness.window.Event('change', { bubbles: true })));
  const assign = host.querySelector('#sandbox-impl-assign');
  assert.equal(assign.disabled, false);
  assign.click();
  await harness.act(() => Promise.resolve());
  assert.deepEqual(calls, [['assign', {
    conv: 'agent-conv', label: 'worker', implementation: '', sandbox: '', sandboxProfile: 'strict', restart: false,
  }]], 'an untouched implementation is sent empty, so only the profile changes');
});

test('sandbox-impl dialog sends the default as no explicit profile, and keep as no change', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls, {
      loadSandboxImpl: async () => sandboxImplPosture({ sandbox_profile: 'loose', sandbox_profile_options: ['loose'] }),
    }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const select = host.querySelector('#sandbox-impl-profile');
  const choose = (value) => harness.act(() => {
    [...select.options].forEach((option) => option.removeAttribute('selected'));
    [...select.options].find((option) => option.value === value).setAttribute('selected', '');
    select.dispatchEvent(new harness.window.Event('change', { bubbles: true }));
  });
  await choose('');
  host.querySelector('#sandbox-impl-assign').click();
  await harness.act(() => Promise.resolve());
  assert.equal(calls.length, 1);
  assert.equal(calls[0][1].sandboxProfile, '', 'default clears the explicit profile');

  // Back to keep: nothing to change, so nothing can be assigned.
  await choose(select.options[0].value);
  assert.equal(host.querySelector('#sandbox-impl-assign').disabled, true);
});

test('sandbox-impl dialog lets an agent that omits profiles take one back', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls, {
      loadSandboxImpl: async () => sandboxImplPosture({
        sandbox_profiles_omitted: true,
        sandbox_profile_options: ['strict'],
      }),
    }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const select = host.querySelector('#sandbox-impl-profile');
  assert.equal(select.disabled, false, 'an omission is changeable');
  assert.match(select.options[0].textContent, /keep current \(none\)/);
  assert.match(host.querySelector('#sandbox-impl-profile-hint').textContent, /omit every tclaude sandbox profile/);
  const none = [...select.options].find((option) => /none \(omit all/.test(option.textContent));
  assert.match(none.textContent, /current/);

  [...select.options].forEach((option) => option.removeAttribute('selected'));
  select.querySelector('option[value="strict"]').setAttribute('selected', '');
  await harness.act(() => select.dispatchEvent(new harness.window.Event('change', { bubbles: true })));
  host.querySelector('#sandbox-impl-assign').click();
  await harness.act(() => Promise.resolve());
  assert.equal(calls.length, 1);
  assert.equal(calls[0][1].sandboxProfile, 'strict');
  assert.equal(calls[0][1].omitSandboxProfiles, undefined);
});

test('sandbox-impl dialog says that profiles return with a sandbox that can carry them', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls, {
      loadSandboxImpl: async () => sandboxImplPosture({ sandbox_profiles_omitted: true, sandbox_profiles_omitted_derived: true }),
    }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const select = host.querySelector('#sandbox-impl-profile');
  assert.match(select.options[0].textContent, /keep current \(default\)/);
  assert.match(host.querySelector('#sandbox-impl-profile-hint').textContent, /they apply again: the workspace's, its group's and its own/);

  // Leaving them out for good is a choice of its own, and is sent.
  const none = [...select.options].find((option) => /none \(omit all/.test(option.textContent));
  assert.doesNotMatch(none.textContent, /current/);
  [...select.options].forEach((option) => option.removeAttribute('selected'));
  none.setAttribute('selected', '');
  await harness.act(() => select.dispatchEvent(new harness.window.Event('change', { bubbles: true })));
  host.querySelector('#sandbox-impl-assign').click();
  await harness.act(() => Promise.resolve());
  assert.equal(calls.length, 1);
  assert.equal(calls[0][1].omitSandboxProfiles, true);
});

test('sandbox-impl dialog sends none as omitting every profile', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls, {
      loadSandboxImpl: async () => sandboxImplPosture({ sandbox_profile: 'loose', sandbox_profile_options: ['loose'] }),
    }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const select = host.querySelector('#sandbox-impl-profile');
  const none = [...select.options].find((option) => /none \(omit all/.test(option.textContent));
  [...select.options].forEach((option) => option.removeAttribute('selected'));
  none.setAttribute('selected', '');
  await harness.act(() => select.dispatchEvent(new harness.window.Event('change', { bubbles: true })));
  host.querySelector('#sandbox-impl-assign').click();
  await harness.act(() => Promise.resolve());
  assert.equal(calls.length, 1);
  assert.equal(calls[0][1].omitSandboxProfiles, true);
  assert.equal(calls[0][1].sandboxProfile, undefined, 'none is not sent as a profile name');
});

test('sandbox-impl dialog surfaces a refusal instead of closing', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls, {
      assignSandboxImpl: async () => {
        throw new Error('sandbox implementation resource-only needs a per-agent cgroup this host cannot create');
      },
    }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  const resourceOnly = [...host.querySelectorAll('#sandbox-impl-options input[type=radio]')]
    .find((option) => option.value === 'resource-only');
  await harness.act(() => resourceOnly.dispatchEvent(
    new harness.window.Event('change', { bubbles: true })));
  host.querySelector('#sandbox-impl-assign').click();
  await harness.act(() => Promise.resolve());

  assert.ok(host.querySelector('#sandbox-impl-modal'), 'a refused assignment keeps the dialog open');
  assert.match(host.querySelector('#sandbox-impl-error').textContent, /cannot create/,
    'the host-capability refusal is the operator’s next action — it must be readable');
  assert.equal(host.querySelector('#sandbox-impl-assign').disabled, false,
    'the operator can retry or pick another implementation');
});

test('sandbox-impl dialog reports a failed posture load rather than offering a guess', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls, {
      loadSandboxImpl: async () => { throw new Error('durable relaunch profile is missing'); },
    }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  assert.match(host.querySelector('#sandbox-impl-load-error').textContent, /profile is missing/);
  assertAbsent(host.querySelector('#sandbox-impl-options'),
    'with no known posture there is nothing to pick FROM — offering the catalog ' +
    'would invite an assignment made blind');
  assert.equal(host.querySelector('#sandbox-impl-assign').disabled, true);
});

test('sandbox-impl dialog pins a harness mode, and re-pinning alone is a real change', async (t) => {
  const calls = [];
  // Recorded as resource-only, so moving BACK to harness-builtin is what exposes
  // the pin: it is the one implementation whose launch keeps the mode it is given.
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls, {
      loadSandboxImpl: async () => sandboxImplPosture({
        sandbox_implementation: 'resource-only', sandbox: 'off',
      }),
    }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  assertAbsent(host.querySelector('#sandbox-impl-mode'),
    'resource-only derives its own mode; a pin beside it would be collected and discarded');

  const builtin = [...host.querySelectorAll('#sandbox-impl-options input[type=radio]')]
    .find((option) => option.value === 'harness-builtin');
  await harness.act(() => builtin.dispatchEvent(
    new harness.window.Event('change', { bubbles: true })));

  const mode = host.querySelector('#sandbox-impl-mode');
  assert.ok(mode, 'harness-builtin keeps the mode, so the pin appears with it');
  assert.equal(mode.querySelectorAll('option').length, 4,
    'the modes plus the leave-it-to-the-server default');
  [...mode.options].forEach((option) => option.removeAttribute('selected'));
  mode.querySelector('option[value="on"]').setAttribute('selected', '');
  await harness.act(() => mode.dispatchEvent(new harness.window.Event('change', { bubbles: true })));

  host.querySelector('#sandbox-impl-assign').click();
  await harness.act(() => Promise.resolve());
  assert.deepEqual(calls, [['assign', {
    conv: 'agent-conv', label: 'worker', implementation: 'harness-builtin', sandbox: 'on', restart: false,
  }]]);
});

test('sandbox-impl dialog treats a mode-only pin as assignable', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  // Already on harness-builtin, so the pin row is present from the start and
  // changing ONLY the mode is the whole edit. Leaving Assign disabled here would
  // strand the operator in a dirty dialog whose only exit is a discard prompt.
  const mode = host.querySelector('#sandbox-impl-mode');
  assert.ok(mode);
  assert.equal(host.querySelector('#sandbox-impl-assign').disabled, true);
  [...mode.options].forEach((option) => option.removeAttribute('selected'));
  mode.querySelector('option[value="off"]').setAttribute('selected', '');
  await harness.act(() => mode.dispatchEvent(new harness.window.Event('change', { bubbles: true })));

  assert.equal(host.querySelector('#sandbox-impl-assign').disabled, false);
  host.querySelector('#sandbox-impl-assign').click();
  await harness.act(() => Promise.resolve());
  assert.deepEqual(calls, [['assign', {
    conv: 'agent-conv', label: 'worker', implementation: 'harness-builtin', sandbox: 'off', restart: false,
  }]]);
});

test('sandbox-impl dialog hides the mode pin for a harness with no launch-time modes', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls, { sandboxModes: () => [] }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  assertAbsent(host.querySelector('#sandbox-impl-mode'),
    'a harness configured out of band has no mode to pin, so offering the row ' +
    'would invite a value the server refuses');
  assert.ok(host.querySelector('#sandbox-impl-options'), 'the implementation choice remains');
});

// The close path the first cut got wrong: ManagementOverlay's onClose is the
// TERMINAL step of its close transaction, so routing it back into requestClose
// no-ops — leaving a dialog that only a successful POST could dismiss, and, since
// the descriptor stays owned, blocking every other action dialog behind it.
test('sandbox-impl dialog closes on Cancel and frees the shared dialog slot', async (t) => {
  const calls = [];
  const { harness, host, state, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  host.querySelector('#sandbox-impl-cancel').click();
  await harness.act(() => Promise.resolve());
  assertAbsent(host.querySelector('#sandbox-impl-modal'), 'Cancel must actually close');
  assert.equal(state.dialog.value, null, 'the descriptor must be released');
  assert.equal(calls.length, 0, 'closing assigns nothing');

  assert.equal(state.openClone({ conv: 'other', label: 'peer' }), true,
    'a dialog left owned would silently block every other action dialog');
});

test('sandbox-impl dialog closes on Escape once nothing is dirty', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  const escape = new harness.window.Event('keydown', { bubbles: true });
  Object.defineProperty(escape, 'key', { value: 'Escape' });
  harness.document.dispatchEvent(escape);
  await harness.act(() => Promise.resolve());
  assertAbsent(host.querySelector('#sandbox-impl-modal'));
});

test('sandbox-impl dialog guards a real edit behind the discard prompt', async (t) => {
  const calls = [];
  let confirmations = 0;
  let allowDiscard = false;
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls),
    async () => { confirmations += 1; return allowDiscard; },
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  const resourceOnly = [...host.querySelectorAll('#sandbox-impl-options input[type=radio]')]
    .find((option) => option.value === 'resource-only');
  await harness.act(() => resourceOnly.dispatchEvent(
    new harness.window.Event('change', { bubbles: true })));

  host.querySelector('#sandbox-impl-cancel').click();
  await harness.act(() => Promise.resolve());
  assert.equal(confirmations, 1);
  assert.ok(host.querySelector('#sandbox-impl-modal'), 'a refused discard keeps the edit');

  allowDiscard = true;
  host.querySelector('#sandbox-impl-cancel').click();
  await harness.act(() => Promise.resolve());
  assertAbsent(host.querySelector('#sandbox-impl-modal'));
});

test('sandbox-impl dialog discloses a host that cannot run the selected implementation', async (t) => {
  const calls = [];
  const { harness, host, cleanup } = await mountDialogs(
    t, 'sandbox-impl', { conv: 'agent-conv', label: 'worker' },
    sandboxImplActions(calls, {
      sandboxImplAvailability: (_harness, implementation) => (
        implementation === 'tclaude-layer' ? 'bwrap is not installed on this host' : ''
      ),
    }),
  );
  t.after(cleanup);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  assertAbsent(host.querySelector('#sandbox-impl-availability'),
    'the recorded implementation runs here, so there is nothing to warn about');
  const layer = [...host.querySelectorAll('#sandbox-impl-options input[type=radio]')]
    .find((option) => option.value === 'tclaude-layer');
  await harness.act(() => layer.dispatchEvent(
    new harness.window.Event('change', { bubbles: true })));

  assert.match(host.querySelector('#sandbox-impl-availability').textContent, /bwrap is not installed/,
    'the option stays selectable — the launch refusal is the authority — but the ' +
    'operator must not have to learn this from a failed POST');
  assert.equal(host.querySelector('#sandbox-impl-assign').disabled, false);
});

test('reincarnate dialog offers Clear context with nothing to fill in', async (t) => {
  const mounted = await mountDialogs(t, 'reincarnate-agent', { conv: 'abcdefgh-1234', label: 'worker' });
  const { harness, host, calls } = mounted;
  const clear = host.querySelector('input[value="clear"]');
  clear.checked = true;
  clear.dispatchEvent(new harness.window.Event('change', { bubbles: true }));
  await harness.act(() => Promise.resolve());
  assert.ok(host.querySelector('#reincarnate-clear-fields'));
  assertAbsent(host.querySelector('#reincarnate-agent-followup'));
  const submit = host.querySelector('#reincarnate-agent-submit');
  assert.equal(submit.disabled, false);
  await harness.act(async () => { submit.click(); await Promise.resolve(); });
  assert.equal(calls.find(([name]) => name === 'reincarnate')[1].mode, 'clear');
});
