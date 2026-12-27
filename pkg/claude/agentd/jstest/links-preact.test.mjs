import test from 'node:test';
import assert from 'node:assert/strict';
import { assertAbsent, assertSameNode } from './assertions.mjs';
import { createPreactHarness, getByRole } from './preact-harness.mjs';
import { comboLabels, comboPick, comboKeys } from './combobox-helpers.mjs';

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((resolvePromise, rejectPromise) => {
    resolve = resolvePromise;
    reject = rejectPromise;
  });
  return { promise, resolve, reject };
}

function memoryPrefs(initial = {}) {
  const values = new Map(Object.entries(initial));
  return {
    values,
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

const sample = {
  groups: [{ name: 'alpha' }, { name: 'beta' }, { name: 'gamma' }],
  links: [
    { id: 1, from: 'alpha', to: 'beta', mode: 'members->members', created_at: '2026-07-13T12:00:00Z' },
    { id: 2, from: 'gamma', to: 'alpha', mode: 'owners->members', created_at: '2026-07-13T13:00:00Z' },
  ],
};

async function mountLinks(t, overrides = {}) {
  const harness = await createPreactHarness(t);
  const [{ createLinksState }, { mountLinksIsland }] = await Promise.all([
    harness.importDashboardModule('js/links-state.js'),
    harness.importDashboardModule('js/links-island.js'),
  ]);
  const state = createLinksState({ prefs: memoryPrefs(), readSort: () => null, writeSort: () => {} });
  const calls = [];
  const actions = {
    openManager: state.openManager,
    closeManager: state.closeManager,
    openCreate: state.openCreate,
    openEdit: state.openEdit,
    closeEditor: state.closeEditor,
    createLink: async (value) => { calls.push(['create', value]); },
    updateLink: async (value) => { calls.push(['update', value]); },
    deleteLink: async (value) => { calls.push(['delete', value]); },
    ...overrides.actions,
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const cleanups = [];
  await harness.act(() => mountLinksIsland({
    host, state, actions,
    confirmDiscard: overrides.confirmDiscard || (async () => true),
    registerCleanup: (cleanup) => cleanups.push(cleanup),
  }));
  await harness.act(() => state.publish(sample));
  return {
    harness, host, state, actions, calls,
    cleanup: async () => harness.act(() => cleanups.reverse().forEach((cleanup) => cleanup())),
  };
}

async function choose(harness, select, value) {
  [...select.options].forEach((option) => option.removeAttribute('selected'));
  const option = [...select.options].find((candidate) => candidate.value === value);
  assert.ok(option, `select contains option ${value}`);
  option.setAttribute('selected', '');
  await harness.act(() => harness.fireEvent(select, 'change'));
}

test('Links state owns persisted filtering, sorting and exclusive dialog descriptors', async (t) => {
  const harness = await createPreactHarness(t);
  const { createLinksState } = await harness.importDashboardModule('js/links-state.js');
  const prefs = memoryPrefs({ 'tclaude.dash.filter.links': 'alpha' });
  const writes = [];
  const state = createLinksState({
    prefs,
    readSort: () => ({ col: 'id', dir: 'desc' }),
    writeSort: (_table, value) => writes.push(value),
  });
  state.initialize();
  state.publish(sample);

  assert.equal(state.view.value.filtered, 2);
  assert.deepEqual(state.view.value.rows.map((row) => row.id), [2, 1]);
  assert.deepEqual(state.view.value.groups, ['alpha', 'beta', 'gamma']);
  state.setQuery('gamma');
  assert.equal(state.view.value.filtered, 1);
  assert.equal(prefs.values.get('tclaude.dash.filter.links'), 'gamma');

  state.cycleSort('from');
  state.cycleSort('from');
  state.cycleSort('from');
  assert.deepEqual(writes, [
    { col: 'from', dir: 'asc' },
    { col: 'from', dir: 'desc' },
    null,
  ]);

  assert.equal(state.openManager(), true);
  assert.equal(state.openManager(), false, 'one manager instance owns the listing');
  assert.equal(state.openCreate({ preset: { from: 'alpha' } }), true);
  assert.equal(state.openEdit({ id: 9, from: 'x', to: 'y' }), false, 'a repeated launcher cannot retarget a live draft');
  assert.equal(state.closeManager(), false, 'the manager cannot close underneath its child editor');
  state.closeEditor();
  assert.equal(state.closeManager(), true);
});

test('Links loader claims the one static feature host and registers its controller', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ mountLinksFeature }, controller] = await Promise.all([
    harness.importDashboardModule('js/preact-loader.js'),
    harness.importDashboardModule('js/links-controller.js'),
  ]);
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  host.id = 'links-feature-root';
  const cleanup = await mountLinksFeature({
    refresh: async () => {}, confirm: async () => true,
    confirmDiscard: async () => true, notify: () => {},
  });
  assert.equal(host.dataset.islandOwner, 'links');
  assert.equal(controller.openLinksManager(), true);
  await harness.act(() => Promise.resolve());
  assert.ok(host.querySelector('#links-manage-modal'));
  cleanup();
  assert.equal(host.childElementCount, 0);
});

test('Links manager owns keyed rows, filter/sort controls and direct actions', async (t) => {
  const mounted = await mountLinks(t);
  const { harness, host, state, calls } = mounted;
  await harness.act(() => state.openManager());
  await harness.act(() => Promise.resolve());

  const first = host.querySelector('tr[data-key="link-1"]');
  const edit = first.querySelector('button[title="Change this link\'s mode"]');
  assert.equal(edit.hasAttribute('data-act'), false, 'manager actions are direct component callbacks');
  edit.focus();
  await harness.act(() => state.publish({ ...sample, links: [sample.links[1], { ...sample.links[0], mode: 'owners->members' }] }));
  assertSameNode(host.querySelector('tr[data-key="link-1"]'), first);
  assertSameNode(harness.document.activeElement, edit);

  const filter = getByRole(host, 'textbox', { name: 'Filter inter-group links' });
  await harness.input(filter, 'gamma');
  assert.equal(host.querySelectorAll('#links-list tbody tr').length, 1);
  assert.equal(host.querySelector('#filter-links-count .theme-copy-regular').textContent, '1 / 2');
  const clear = getByRole(host, 'button', { name: 'Clear link filter' });
  await harness.act(() => harness.fireEvent(clear, 'click'));
  assertSameNode(harness.document.activeElement, filter);
  assert.equal(host.querySelectorAll('#links-list tbody tr').length, 2);

  const fromHeader = host.querySelector('th[data-sort-col="from"]');
  await harness.act(() => harness.fireEvent(fromHeader, 'click'));
  assert.ok(fromHeader.classList.contains('sort-active'));

  await harness.act(() => harness.fireEvent(edit, 'click'));
  assert.equal(host.querySelector('#link-modal-meta').textContent, '#1 · alpha → beta');
  await harness.act(() => harness.fireEvent(host.querySelector('#link-modal-cancel'), 'click'));
  const remove = first.querySelector('button.ui-btn-danger');
  await harness.act(() => harness.fireEvent(remove, 'click'));
  assert.deepEqual(calls[0], ['delete', { ...sample.links[0], mode: 'owners->members', scope: 'alpha' }]);
  await mounted.cleanup();
});

test('Links create form validates, controls bidirectional payload and exposes busy/error state', async (t) => {
  let rejectRequest;
  const payloads = [];
  const mounted = await mountLinks(t, {
    actions: {
      createLink: (value) => {
        payloads.push(value);
        return new Promise((_resolve, reject) => { rejectRequest = reject; });
      },
    },
  });
  const { harness, host, state } = mounted;
  await harness.act(() => state.openCreate());
  await harness.act(() => Promise.resolve());

  const from = host.querySelector('#link-modal-from');
  const to = host.querySelector('#link-modal-to');
  const mode = host.querySelector('#link-modal-mode');
  const bidir = host.querySelector('#link-modal-bidir');
  assertSameNode(harness.document.activeElement, from.querySelector('input'));
  await comboPick(harness, to, 'alpha');
  await harness.act(() => harness.fireEvent(host.querySelector('#link-modal-submit'), 'click'));
  assert.match(host.querySelector('#link-modal-error').textContent, /must differ/);
  assert.equal(payloads.length, 0);

  await comboPick(harness, to, 'beta');
  await choose(harness, mode, 'owners->members');
  assert.equal(bidir.hasAttribute('checked'), true, 'a new link is two-way by default');
  await harness.act(() => harness.fireEvent(host.querySelector('#link-modal-submit'), 'click'));
  assert.deepEqual(payloads[0], { from: 'alpha', to: 'beta', mode: 'owners->members', bidir: true, node: '' });
  assert.equal(host.querySelector('#link-modal-submit').disabled, true);
  assert.match(host.querySelector('#link-modal-submit .theme-copy-regular').textContent, /Creating/);
  assert.equal(from.querySelector('input').disabled, true);

  rejectRequest(new Error('permission denied'));
  await harness.act(() => Promise.resolve());
  assert.match(host.querySelector('#link-modal-error').textContent, /permission denied/);
  assert.equal(host.querySelector('#link-modal-submit').disabled, false);
  assert.ok(host.querySelector('#link-modal'), 'a failed create keeps the draft open');
  await mounted.cleanup();
});

test('Links create submit is single-flight within one turn and releases for retry', async (t) => {
  const requests = [];
  const mounted = await mountLinks(t, {
    actions: {
      createLink: () => {
        const request = deferred();
        requests.push(request);
        return request.promise;
      },
    },
  });
  const { harness, host, state } = mounted;
  await harness.act(() => state.openCreate());
  await harness.act(() => Promise.resolve());

  const submit = () => host.querySelector('#link-modal-submit').click();
  await comboPick(harness, host.querySelector('#link-modal-to'), 'alpha');
  await harness.act(() => { submit(); submit(); });
  assert.equal(requests.length, 0, 'validation does not start a mutation');

  await comboPick(harness, host.querySelector('#link-modal-to'), 'beta');
  await harness.act(() => { submit(); submit(); });
  assert.equal(requests.length, 1, 'same-turn valid submits create one link');
  await harness.act(async () => {
    requests[0].reject(new Error('try again'));
    await Promise.resolve();
  });
  await harness.act(() => { submit(); submit(); });
  assert.equal(requests.length, 2, 'validation and request errors both release the guard');
  await harness.act(async () => {
    requests[1].resolve();
    await Promise.resolve();
  });
  await mounted.cleanup();
});

test('Links edit form is immutable except for mode and submits the exact row identity', async (t) => {
  const mounted = await mountLinks(t);
  const { harness, host, state, calls } = mounted;
  await harness.act(() => state.openEdit({ id: 2, from: 'gamma', to: 'alpha', mode: 'owners->members' }));
  await harness.act(() => Promise.resolve());

  assert.equal(host.querySelector('#link-modal-meta').textContent, '#2 · gamma → alpha');
  assert.equal(host.querySelector('#link-modal-from-input').disabled, true);
  assert.equal(host.querySelector('#link-modal-to-input').disabled, true);
  assertAbsent(host.querySelector('#link-modal-bidir'));
  assertSameNode(harness.document.activeElement, host.querySelector('#link-modal-mode'));
  await choose(harness, host.querySelector('#link-modal-mode'), 'members->members');
  await harness.act(() => harness.fireEvent(host.querySelector('#link-modal-submit'), 'click'));
  assert.deepEqual(calls[0], ['update', { id: '2', from: 'gamma', to: 'alpha', mode: 'members->members', node: '' }]);
  await mounted.cleanup();
});

test('stacked Links focus, Escape and live snapshot refresh are deterministic', async (t) => {
  let discardChecks = 0;
  const mounted = await mountLinks(t, {
    confirmDiscard: async () => { discardChecks += 1; return true; },
  });
  const { harness, host, state } = mounted;
  const invoker = harness.document.body.appendChild(harness.document.createElement('button'));
  invoker.focus();
  await harness.act(() => state.openManager());
  await harness.act(() => Promise.resolve());
  assertSameNode(harness.document.activeElement, host.querySelector('#filter-links'));

  const create = host.querySelector('#link-new-open');
  create.focus();
  await harness.act(() => harness.fireEvent(create, 'click'));
  await harness.act(() => Promise.resolve());
  const form = {
    from: host.querySelector('#link-modal-from'),
    to: host.querySelector('#link-modal-to'),
    mode: host.querySelector('#link-modal-mode'),
    bidir: host.querySelector('#link-modal-bidir'),
  };
  await choose(harness, form.mode, 'owners->members');
  form.mode.focus();
  await harness.act(() => state.publish({ ...sample, links: [{ ...sample.links[0], mode: 'owners->members' }] }));
  assertSameNode(host.querySelector('#link-modal-mode'), form.mode, 'snapshot publish preserves the Preact-owned draft controls');
  assert.equal(form.mode.value, 'owners->members');
  assertSameNode(harness.document.activeElement, form.mode);
  assert.equal(host.querySelectorAll('#links-list tbody tr').length, 1, 'the underlying manager updates live');

  const escape = () => {
    const event = new harness.window.Event('keydown', { bubbles: true });
    Object.defineProperty(event, 'key', { value: 'Escape' });
    harness.document.dispatchEvent(event);
  };
  await harness.act(() => escape());
  await harness.act(() => Promise.resolve());
  assertAbsent(host.querySelector('#link-modal'));
  assert.ok(host.querySelector('#links-manage-modal'), 'the first Escape closes only the top editor');
  assertSameNode(harness.document.activeElement, create);
  assert.equal(discardChecks, 1);

  await harness.act(() => escape());
  await harness.act(() => Promise.resolve());
  assertAbsent(host.querySelector('#links-manage-modal'));
  assertSameNode(harness.document.activeElement, invoker);
  invoker.remove();
  await mounted.cleanup();
});

test('Links create dirty baseline survives live group membership changes', async (t) => {
  let discardChecks = 0;
  let allowDiscard = false;
  const mounted = await mountLinks(t, {
    confirmDiscard: async () => {
      discardChecks += 1;
      return allowDiscard;
    },
  });
  const { harness, host, state } = mounted;
  const escape = () => {
    const event = new harness.window.Event('keydown', { bubbles: true });
    Object.defineProperty(event, 'key', { value: 'Escape' });
    harness.document.dispatchEvent(event);
  };

  await harness.act(() => state.openCreate());
  await harness.act(() => Promise.resolve());
  const from = host.querySelector('#link-modal-from');
  const to = host.querySelector('#link-modal-to');
  // LinkEditor's default tuple: the first group, then the next one.
  assert.equal(from.dataset.value, 'alpha');
  assert.equal(to.dataset.value, 'beta');
  await comboPick(harness, from, 'beta');
  await comboPick(harness, to, 'gamma');

  await harness.act(() => state.publish({ ...sample, groups: [{ name: 'beta' }, { name: 'gamma' }] }));
  await harness.act(() => escape());
  await harness.act(() => Promise.resolve());
  assert.equal(discardChecks, 1, 'a publish cannot make a changed draft appear clean');
  assert.ok(host.querySelector('#link-modal'), 'denied discard retains the editor');
  assertSameNode(host.querySelector('#link-modal-from'), from, 'publish retains the controlled From element');
  assertSameNode(host.querySelector('#link-modal-to'), to, 'publish retains the controlled To element');
  assert.equal(from.dataset.value, 'beta');
  assert.equal(to.dataset.value, 'gamma');

  allowDiscard = true;
  await harness.act(() => escape());
  await harness.act(() => Promise.resolve());
  assert.equal(discardChecks, 2);
  assertAbsent(host.querySelector('#link-modal'));

  // The inverse remains clean: an untouched alpha→beta draft does not start
  // prompting just because a publish removes alpha from the live group list.
  await harness.act(() => state.publish(sample));
  await harness.act(() => state.openCreate());
  await harness.act(() => Promise.resolve());
  await harness.act(() => state.publish({ ...sample, groups: [{ name: 'beta' }, { name: 'gamma' }] }));
  await harness.act(() => escape());
  await harness.act(() => Promise.resolve());
  assert.equal(discardChecks, 2, 'a publish cannot make an untouched draft appear dirty');
  assertAbsent(host.querySelector('#link-modal'));
  await mounted.cleanup();
});

test('a failed link flag toggle is shown, not swallowed', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createLinksState }, { createLinksActions }] = await Promise.all([
    harness.importDashboardModule('js/links-state.js'),
    harness.importDashboardModule('js/links-actions.js'),
  ]);
  const notices = [];
  let refreshes = 0;
  const actions = createLinksActions({
    state: createLinksState({ prefs: memoryPrefs(), readSort: () => null, writeSort: () => {} }),
    fetchImpl: async () => new Response(JSON.stringify({ error: 'invalid_arg', message: 'no such link' }), { status: 404, headers: { 'Content-Type': 'application/json' } }),
    refresh: async () => { refreshes += 1; },
    notify: (...args) => notices.push(args),
    confirm: async () => true,
  });
  assert.equal(await actions.setMemberVisibility({ id: 'xlink_1', scope: 'alpha', visible: false }), false);
  assert.equal(await actions.setMessaging({ id: 'xlink_1', scope: 'alpha', enabled: false }), false);
  assert.equal(notices.length, 2);
  for (const [message, isError] of notices) {
    assert.match(message, /Changing link xlink_1 failed/);
    assert.equal(isError, true);
  }
  assert.equal(refreshes, 0, 'nothing changed, so nothing to refresh');
});

test('plain Links actions preserve mutation payloads, refresh and deletion feedback', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createLinksState }, { createLinksActions }] = await Promise.all([
    harness.importDashboardModule('js/links-state.js'),
    harness.importDashboardModule('js/links-actions.js'),
  ]);
  const state = createLinksState({ prefs: memoryPrefs(), readSort: () => null, writeSort: () => {} });
  const requests = [];
  const notices = [];
  const confirms = [];
  let refreshes = 0;
  const actions = createLinksActions({
    state,
    fetchImpl: async (url, options) => {
      requests.push([url, options]);
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    },
    refresh: async () => { refreshes += 1; },
    notify: (...args) => notices.push(args),
    confirm: async (descriptor) => { confirms.push(descriptor); return true; },
    words: (plain, wizard) => `wiz:${wizard || plain}`,
  });

  state.openCreate();
  await actions.createLink({ from: 'alpha', to: 'beta', mode: 'members->members', bidir: true });
  assert.equal(requests[0][0], '/api/groups/alpha/links');
  assert.deepEqual(JSON.parse(requests[0][1].body), { to: 'beta', mode: 'members->members', bidir: true });
  assert.equal(state.editor.value, null);

  state.openEdit({ id: 7, from: 'a/b', to: 'beta', mode: 'members->members' });
  await actions.updateLink({ id: 7, from: 'a/b', to: 'beta', mode: 'owners->members' });
  assert.equal(requests[1][0], '/api/groups/a%2Fb/links/7');
  assert.deepEqual(JSON.parse(requests[1][1].body), { mode: 'owners->members' });

  assert.equal(await actions.deleteLink({ id: 7, from: 'a/b', to: 'beta' }), true);
  assert.equal(requests[2][0], '/api/groups/a%2Fb/links/7');
  assert.equal(requests[2][1].method, 'DELETE');
  assert.equal(confirms[0].title, 'wiz:Sever this arcane channel?');
  assert.equal(refreshes, 3);
  assert.match(notices.at(-1)[0], /channel severed/);

  // A link on another node's group goes to that node.
  const node = 'inst_abcdefghijklmnop';
  await actions.createLink({ from: 'alpha', to: 'beta', mode: 'members->members', node });
  await actions.updateLink({ id: 2, from: 'alpha', to: 'beta', mode: 'owners->members', node });
  await actions.deleteLink({ id: 3, from: 'alpha', to: 'beta', node });
  assert.deepEqual(requests.slice(3).map(([url]) => url), [
    `/api/peer/${node}/groups/alpha/links`, `/api/peer/${node}/groups/alpha/links/2`, `/api/peer/${node}/groups/alpha/links/3`,
  ]);
});

const crossTargets = {
  hub_connected: true,
  peers: [
    { peer: 'inst_bob', label: 'bob', trust: 'trusted', link_capable: true, groups: [
      { id: 'grp_b1', name: 'builders', auto: true }, { id: 'grp_b2', name: 'docs', auto: false }] },
    { peer: 'inst_old', label: 'old', trust: 'limited', link_capable: false, groups: [] },
  ],
};

async function openCreateDialog(view) {
  const { harness, host, state } = view;
  await harness.act(() => state.openCreate());
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  return host.querySelector('#link-modal');
}

test('a node without cross-node links keeps the local-only dialog and columns', async (t) => {
  const view = await mountLinks(t, { actions: { loadLinkTargets: async () => null } });
  const dialog = await openCreateDialog(view);
  assertAbsent(dialog.querySelector('#link-modal-target-row'));
  assert.ok(dialog.querySelector('#link-modal-to'));
  await view.harness.act(() => view.state.closeEditor());
  await view.harness.act(() => view.state.openManager());
  const headers = [...view.host.querySelectorAll('#links-list th')].map((th) => th.textContent.replace(/[▾▲▼]/g, '').trim());
  assert.deepEqual(headers, ['ID', 'From', '', 'To', 'Mode', 'Created', '']);
  await view.cleanup();
});

test('the peer target is disabled with its reason while the hub is disconnected', async (t) => {
  const view = await mountLinks(t, { actions: { loadLinkTargets: async () => ({ hub_connected: false, reason: 'Connect in Fleet administration.', peers: [] }) } });
  const dialog = await openCreateDialog(view);
  const peerButton = dialog.querySelector('#link-modal-target-peer');
  assert.equal(peerButton.disabled, true);
  assert.equal(peerButton.title, 'Connect in Fleet administration.');
  assert.match(dialog.querySelector('#link-modal-peer-note').textContent, /need a hub connection/);
  assert.ok(dialog.querySelector('#link-modal-to'), 'local links still work');
  await view.cleanup();
});

test('a cross-node link picks a shared peer group and says auto vs request', async (t) => {
  const view = await mountLinks(t, { actions: { loadLinkTargets: async () => crossTargets } });
  const { harness, calls } = view;
  const dialog = await openCreateDialog(view);
  await harness.act(() => dialog.querySelector('#link-modal-target-peer').click());
  await comboKeys(harness, dialog.querySelector('#link-modal-peer'));
  const peers = [...dialog.querySelectorAll('#link-modal-peer [role="option"]')];
  assert.deepEqual(peers.map((o) => o.getAttribute('aria-disabled') === 'true'), [false, true], 'an older peer is listed but not selectable');
  assert.match(peers[1].title, /group links unsupported/);
  await harness.act(() => harness.fireEvent(dialog.querySelector('#link-modal-peer-input'), 'blur'));
  assert.deepEqual(await comboLabels(harness, dialog.querySelector('#link-modal-peer-group')), ['builders', 'docs']);
  assert.match(dialog.querySelector('#link-modal-peer-note').textContent, /No prompt for bob's operator.*connecting/);
  assert.match(dialog.querySelector('#link-modal-peer-note').textContent, /link back still needs bob's approval/, 'two-way by default: the reverse is a request');
  assert.equal(dialog.querySelector('#link-modal-submit .theme-copy-regular').textContent.trim(), 'Create link');
  await comboPick(harness, dialog.querySelector('#link-modal-peer-group'), 'grp_b2');
  assert.match(dialog.querySelector('#link-modal-peer-note').textContent, /Needs bob's approval.*24 hours/);
  assert.equal(dialog.querySelector('#link-modal-submit .theme-copy-regular').textContent.trim(), 'Send link request');
  const members = dialog.querySelector('#link-modal-member-visibility');
  assert.equal(members.hasAttribute('checked'), true, 'member visibility is on by default for a cross-node link');
  members.checked = false;
  await harness.act(() => harness.fireEvent(members, 'change'));
  const messaging = dialog.querySelector('#link-modal-messaging');
  assert.equal(messaging.hasAttribute('checked'), true, 'messaging is on by default for a cross-node link');
  messaging.checked = false;
  await harness.act(() => harness.fireEvent(messaging, 'change'));
  await harness.act(() => dialog.querySelector('#link-modal-submit').click());
  assert.deepEqual(calls.at(-1), ['create', { from: 'alpha', mode: 'members->members', bidir: true, memberVisibility: false, messaging: false, node: '',
    peer: { id: 'inst_bob', label: 'bob', groupID: 'grp_b2', groupName: 'docs' } }]);
  await view.cleanup();
});

test('a local link offers no member visibility choice', async (t) => {
  const view = await mountLinks(t, { actions: { loadLinkTargets: async () => crossTargets } });
  const dialog = await openCreateDialog(view);
  assert.equal(dialog.querySelector('#link-modal-member-visibility'), null);
  assert.equal(dialog.querySelector('#link-modal-messaging'), null);
  await view.cleanup();
});

test('a local row has a switch for the chat channels while the chat is on', async (t) => {
  const set = [];
  const view = await mountLinks(t, { actions: { setChannels: async (value) => { set.push(value); } } });
  const { harness, host, state } = view;
  const row = (id, more) => ({ id, from: 'alpha', to: 'builders', mode: 'members->members', ...more });
  await harness.act(() => state.publish({ ...sample, links: [row(1, { channels: true }), row(2, { channels: false }), row(3)] }));
  await harness.act(() => state.openManager());
  const button = (id) => host.querySelector(`[data-key="link-${id}"] .link-channels`);
  assert.deepEqual([button(1).textContent.trim(), button(2).textContent.trim(), button(3)], ['chat channels', 'messages only', null]);
  await harness.act(() => button(1).click());
  await harness.act(() => button(2).click());
  assert.deepEqual(set, [{ id: 1, scope: 'alpha', on: false }, { id: 2, scope: 'alpha', on: true }]);
  await view.cleanup();
});

test('a cross-node row names the machine at its switch for the chat channels', async (t) => {
  const set = [];
  const view = await mountLinks(t, { actions: { setChannels: async (value) => { set.push(value); } } });
  const { harness, host, state } = view;
  const row = (id, more) => ({ id, mode: 'members->members', peer: 'inst_bob', peer_label: 'bob', local_state: 'active', remote_state: 'active', ...more });
  await harness.act(() => state.publish({ ...sample, links: [
    row('xlink_1', { from: 'alpha', to: 'builders', direction: 'out', channels: true }),
    row('xlink_2', { from: 'builders', to: 'alpha', direction: 'in', channels: false }),
  ] }));
  await harness.act(() => state.openManager());
  const button = (id) => host.querySelector(`[data-key="link-${id}"] .link-channels`);
  assert.match(button('xlink_1').title, /^Agents of alpha also .* channels of bob:builders, and from a later version on open and send files there, react, and .*\. Click for messages only\.$/);
  assert.match(button('xlink_2').title, /channels of alpha to agents of bob:builders too/);
  await harness.act(() => button('xlink_2').click());
  assert.deepEqual(set, [{ id: 'xlink_2', scope: 'alpha', on: true }]);
  await view.cleanup();
});

test('a cross-node row toggles its member visibility', async (t) => {
  const toggled = [];
  const view = await mountLinks(t, { actions: {
    setMemberVisibility: async (value) => { toggled.push(value); },
    setMessaging: async (value) => { toggled.push({ messaging: value }); },
  } });
  const { harness, host, state } = view;
  await harness.act(() => state.publish({ ...sample, links: [
    { id: 'xlink_1', from: 'alpha', to: 'builders', mode: 'members->members', peer: 'inst_bob', peer_label: 'bob', direction: 'out', local_state: 'active', remote_state: 'active', member_visibility: true },
    { id: 'xlink_2', from: 'builders', to: 'alpha', mode: 'members->members', peer: 'inst_bob', peer_label: 'bob', direction: 'in', local_state: 'active', remote_state: 'active', member_visibility: false, messaging: false },
  ] }));
  await harness.act(() => state.openManager());
  const button = (id) => host.querySelector(`[data-key="link-${id}"] .link-members`);
  assert.equal(button('xlink_1').textContent.trim(), 'members visible');
  assert.match(button('xlink_1').title, /alpha's members can see the linked group's member list/);
  assert.equal(button('xlink_2').textContent.trim(), 'members hidden');
  assert.match(button('xlink_2').title, /alpha's member list is not shared over this link/);
  await harness.act(() => state.publish({ ...sample, links: [
    { id: 'xlink_1', from: 'alpha', to: 'builders', mode: 'members->members', peer: 'inst_bob', peer_label: 'bob', direction: 'out', local_state: 'active', remote_state: 'active', member_visibility: true },
    { id: 'xlink_2', from: 'builders', to: 'alpha', mode: 'members->members', peer: 'inst_bob', peer_label: 'bob', direction: 'in', local_state: 'active', remote_state: 'active', member_visibility: true, messaging: false },
  ] }));
  assert.match(button('xlink_2').title, /^bob:builders's members can see alpha's member list/, 'the title names the peer group as text');
  await harness.act(() => state.publish({ ...sample, links: [
    { id: 'xlink_1', from: 'alpha', to: 'builders', mode: 'members->members', peer: 'inst_bob', peer_label: 'bob', direction: 'out', local_state: 'active', remote_state: 'active', member_visibility: true },
    { id: 'xlink_2', from: 'builders', to: 'alpha', mode: 'members->members', peer: 'inst_bob', peer_label: 'bob', direction: 'in', local_state: 'active', remote_state: 'active', member_visibility: false, messaging: false },
  ] }));
  await harness.act(() => button('xlink_1').click());
  await harness.act(() => button('xlink_2').click());
  const messagingButton = (id) => host.querySelector(`[data-key="link-${id}"] .link-messaging`);
  assert.equal(messagingButton('xlink_1').textContent.trim(), 'messaging on');
  assert.equal(messagingButton('xlink_2').textContent.trim(), 'messaging off');
  assert.match(messagingButton('xlink_2').title, /alpha refuses messages over this link/);
  await harness.act(() => messagingButton('xlink_1').click());
  assert.deepEqual(toggled, [
    { id: 'xlink_1', scope: 'alpha', visible: false },
    { id: 'xlink_2', scope: 'alpha', visible: true },
    { messaging: { id: 'xlink_1', scope: 'alpha', enabled: false } },
  ]);
  await view.cleanup();
});

test('cross-node rows show each side, never call an offline peer revoked, and cancel instead of edit', async (t) => {
  const view = await mountLinks(t);
  const { harness, host, state, calls } = view;
  const future = new Date(Date.now() + 23.5 * 3600000).toISOString();
  await harness.act(() => state.publish({ ...sample, links: [
    sample.links[0],
    { id: 'xlink_1', from: 'alpha', to: 'builders', mode: 'members->members', peer: 'inst_bob', peer_label: 'bob', direction: 'out', local_state: 'active', remote_state: 'connecting' },
    { id: 'xlink_2', from: 'alpha', to: 'docs', mode: 'members->members', peer: 'inst_bob', peer_label: 'bob', direction: 'out', local_state: 'active', remote_state: 'pending', deadline: future },
    { id: 'xlink_3', from: 'ops', to: 'beta', mode: 'owners->members', peer: 'inst_dave', peer_label: 'dave', direction: 'in', local_state: 'active', remote_state: 'active', remote_stale: true, remote_state_at: '2026-07-12T00:00:00Z' },
  ] }));
  await harness.act(() => state.openManager());
  const headers = [...host.querySelectorAll('#links-list th')].map((th) => th.textContent.replace(/[▾▲▼]/g, '').trim());
  assert.deepEqual(headers, ['ID', 'From', '', 'To', 'Mode', 'This node', 'Peer side', 'Created', '']);
  const row = (id) => host.querySelector(`[data-key="link-${id}"]`);
  assert.match(row('xlink_1').textContent, /🌐 bob:builders/);
  assert.match(row('xlink_1').textContent, /connecting/);
  assert.match(row('xlink_2').textContent, /pending · 23h/);
  assert.match(row('xlink_3').textContent, /🌐 dave:ops/, 'an incoming edge names the peer on the FROM side');
  assert.match(row('xlink_3').textContent, /unknown · offline · last: active/);
  assert.doesNotMatch(row('xlink_3').textContent, /revoked/);
  assert.equal(row('xlink_1').querySelectorAll('button').length, 1, 'no mode edit for a cross-node edge');
  const cancel = row('xlink_2').querySelector('button.ui-btn-danger');
  assert.equal(cancel.textContent.trim(), 'cancel request');
  await harness.act(() => cancel.click());
  assert.deepEqual(calls.at(-1)[1].peerLabel, 'bob');
  assert.equal(calls.at(-1)[1].pending, true);
  await view.cleanup();
});

test('the cross-node toast distinguishes connecting from a sent request', async (t) => {
  const harness = await createPreactHarness(t);
  const { crossNodeLinkNotice } = await harness.importDashboardModule('js/links-actions.js');
  const peer = { label: 'bob', groupName: 'builders' };
  assert.equal(crossNodeLinkNotice('alpha', peer, [{ direction: 'out', state: 'connecting' }]),
    'linking alpha → bob:builders: connecting, waiting for bob to acknowledge');
  assert.match(crossNodeLinkNotice('alpha', peer, [{ direction: 'out', state: 'pending' }, { direction: 'in', state: 'pending' }]),
    /^link request sent to bob: alpha → bob:builders · pending \(reverse asked separately\)$/);
});

test('who asks for a link, or proposes some, reads in a dialog that they open chat channels', async (t) => {
  const harness = await createPreactHarness(t);
  const { createLinksActions } = await harness.importDashboardModule('js/links-actions.js');
  const said = [];
  const told = [];
  let answer = { edges: [{ direction: 'out', state: 'connecting', opens_channels: 'You can post there.' }, { direction: 'in', state: 'pending', opens_channels: 'They can post here.' }] };
  const actions = createLinksActions({ state: { closeEditor() {} }, notify: (text) => said.push(text), confirm: async (options) => { told.push(options); return true; },
    fetchImpl: async () => new Response(JSON.stringify(answer), { status: 202 }) });
  const ask = () => actions.createLink({ from: 'alpha', peer: { id: 'inst_bob', groupID: 'g_b', label: 'bob', groupName: 'builders' }, mode: 'members->members', bidir: true });
  const propose = () => actions.createProposal({ peer: 'inst_bob', peerLabel: 'bob', items: [] });
  await ask();
  assert.equal(said.at(-1), 'linking alpha → bob:builders: connecting, waiting for bob to acknowledge (reverse asked separately)');
  assert.equal(told.length, 1);
  assert.equal(told[0].informational, true);
  assert.equal(told[0].body, 'You can post there. They can post here. You can set it to messages only in the group’s Links once it is active.');
  answer = { items: [{ kind: 'share_visibility' }, { kind: 'group_link', opens_channels: 'They can post here.' }] };
  await propose();
  assert.match(said.at(-1), /^Proposal sent to bob/);
  assert.match(told[1].body, /^They can post here\. You can set it/);
  answer = { edges: [{ direction: 'out', state: 'connecting' }], items: [{ kind: 'group_link' }] };
  await ask();
  await propose();
  assert.equal(told.length, 2, 'messages only: nothing to say');
});

test('the link dialog hands a peer over to the proposal composer, which sends shares and edge pairs', async (t) => {
  const view = await mountLinks(t, { actions: { loadLinkTargets: async () => crossTargets } });
  const { harness, host, state, calls } = view;
  view.actions.openPropose = state.openPropose;
  view.actions.createProposal = async (value) => { calls.push(['propose', value]); };
  await harness.act(() => state.publish({ ...sample, groups: [{ name: 'alpha', members: [{}, {}] }, { name: 'beta', members: [{}] }] }));
  const dialog = await openCreateDialog(view);
  await harness.act(() => dialog.querySelector('#link-modal-target-peer').click());
  await harness.act(() => dialog.querySelector('#link-modal-propose').click());
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const composer = host.querySelector('#proposal-modal');
  assert.ok(composer, 'composer replaced the link dialog');
  assertAbsent(host.querySelector('#link-modal'));
  assert.match(composer.querySelector('#proposal-modal-title').textContent, /Propose to bob/);
  assert.deepEqual(await comboKeys(harness, composer.querySelector('#proposal-peer')), ['inst_bob'], 'only proposal-capable peers');
  await harness.act(() => harness.fireEvent(composer.querySelector('#proposal-peer-input'), 'blur'));
  assert.equal(composer.querySelector('#proposal-submit').disabled, true, 'nothing to send yet');
  const alpha = composer.querySelector('[data-group="alpha"]');
  assert.match(alpha.textContent, /alpha · 2 members/);
  const share = alpha.querySelector('.proposal-share');
  share.checked = true;
  await harness.act(() => harness.fireEvent(share, 'change'));
  const members = composer.querySelector('[data-group="alpha"] .proposal-share-members');
  assert.notEqual(members.checked, true, 'member list is opt-in');
  members.checked = true;
  await harness.act(() => harness.fireEvent(members, 'change'));
  await harness.act(() => composer.querySelector('#proposal-add-pair').click());
  await comboPick(harness, composer.querySelector('[data-pair-side="theirs"]'), 'grp_b2');
  assert.match(composer.querySelector('#proposal-preview').textContent, /bob sees the name and description of alpha, plus the member list of alpha/);
  assert.match(composer.querySelector('#proposal-preview').textContent, /link alpha ⇄ bob:docs/);
  await harness.act(() => composer.querySelector('#proposal-submit').click());
  assert.deepEqual(calls.at(-1), ['propose', { peer: 'inst_bob', peerLabel: 'bob', note: '', items: [
    { kind: 'share_visibility', host: 'us', group_id: 'alpha', include_members: true },
    { kind: 'group_link', host: 'them', group_id: 'grp_b2', source: 'us', source_group_id: 'alpha', mode: 'members->members' },
    { kind: 'group_link', host: 'us', group_id: 'alpha', source: 'them', source_group_id: 'grp_b2', mode: 'members->members' },
  ] }]);
  await view.cleanup();
});

test('the proposal composer never swaps a preset peer that cannot receive proposals for another', async (t) => {
  const view = await mountLinks(t, { actions: { loadLinkTargets: async () => crossTargets } });
  const { harness, host, state } = view;
  await harness.act(() => state.openPropose({ peer: 'inst_old' }));
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const composer = host.querySelector('#proposal-modal');
  assert.match(composer.querySelector('#proposal-no-peer').textContent, /old cannot receive proposals/);
  assert.doesNotMatch(composer.querySelector('#proposal-modal-title').textContent, /bob/);
  assert.equal(composer.querySelector('#proposal-submit').disabled, true);
  await view.cleanup();
});

test('a cross-node link that carries nothing rests, with the reason beside it', async (t) => {
  const view = await mountLinks(t);
  const link = { peer: 'inst_bob', peer_label: 'bob', direction: 'in', from: 'plans', to: 'alpha', mode: 'members->members', local_state: 'active', remote_state: 'active' };
  await view.harness.act(() => { view.state.publish({ ...sample, links: [{ ...link, id: 'xlink_a', rests: "alpha isn't shared with bob" }, { ...link, id: 'xlink_b' }] }); view.state.openManager(); });
  const pills = (id) => [...view.host.querySelectorAll(`tr[data-key="link-${id}"] .link-state`)].map((one) => one.textContent);
  assert.deepEqual(pills('xlink_a'), ['rests', 'active']);
  assert.equal(view.host.querySelector('tr[data-key="link-xlink_a"] .link-rests').textContent, "alpha isn't shared with bob");
  assert.deepEqual(pills('xlink_b'), ['active', 'active']);
  const { filterLinks } = await view.harness.importDashboardModule('js/links-state.js');
  const rows = [{ id: 'a', remote_state: 'active', rests: "alpha isn't shared with bob" }, { id: 'b', remote_state: 'active' }];
  assert.deepEqual(['rests', "isn't shared", 'active'].map((q) => filterLinks(rows, q).map((l) => l.id)), [['a'], ['a'], ['b']]);
  await view.cleanup();
});
