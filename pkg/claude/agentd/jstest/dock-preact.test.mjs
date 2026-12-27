import test from 'node:test';
import assert from 'node:assert/strict';
import { assertAbsent, assertSameNode } from './assertions.mjs';
import { createPreactHarness, getByRole } from './preact-harness.mjs';
import { holdClock, pass } from './held-clock.mjs';

function section(calls) {
  return {
    key: 'profiles',
    icon: () => '⚙',
    title: () => 'Agent profiles',
    empty: () => 'no profiles yet',
    items: (snapshot) => snapshot?.profiles || [],
    name: (item) => item.name,
    chips: (item) => [{ text: item.model, more: false }],
    drag: true,
    onManageItem: (item) => calls.push(['edit', item.name]),
    onCloneItem: (item) => calls.push(['clone', item.name]),
    onDeleteItem: (item) => calls.push(['delete', item.name]),
    onManageAll: () => calls.push(['manage']),
  };
}

test('Dock keeps keyed cards, disclosure and an open menu stable across snapshot publishes', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createDockState }, { Dock }] = await Promise.all([
    harness.importDashboardModule('js/dock-state.js'),
    harness.importDashboardModule('js/dock-island.js'),
  ]);
  const state = createDockState();
  const calls = [];
  const persisted = [];
  state.publish({ profiles: [{ name: 'review', model: 'sonnet' }] });
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  host.getBoundingClientRect = () => ({ top: 0, bottom: 800 });
  const mounted = await harness.mount(harness.html`
    <${Dock}
      host=${host}
      state=${state}
      sections=${[section(calls)]}
      isSectionOpen=${() => true}
      setSectionOpen=${(key, open) => persisted.push([key, open])}
    />
  `, host);

  const details = host.querySelector('div.dock-section');
  const card = host.querySelector('.dock-card');
  const cog = getByRole(card, 'button', { name: 'Actions for review' });
  assert.equal(details.classList.contains('open'), true);
  assert.equal(details.querySelector('.dock-section-head button[aria-expanded]').getAttribute('aria-expanded'), 'true', 'the title is the fold button');
  assert.equal(card.hasAttribute('draggable'), true);
  assert.equal(card.dataset.dockKind, 'profiles');
  assert.equal(card.dataset.dockName, 'review');
  assert.equal(details.querySelector('.dock-section-icon').textContent, '⚙', 'the category icon stays in the section heading');
  assertAbsent(card.querySelector('.dock-card-icon'), 'cards do not repeat the category icon on every row');

  await harness.act(() => harness.fireEvent(cog, 'click'));
  const menu = getByRole(card, 'menu', { name: 'review' });
  assert.ok(menu.classList.contains('open'));
  assert.equal(cog.getAttribute('aria-expanded'), 'true');

  await harness.act(() => state.publish({ profiles: [{ name: 'review', model: 'opus' }] }));
  assertSameNode(host.querySelector('.dock-card'), card, 'stable item key preserves the drag source');
  assertSameNode(host.querySelector('.dock-card-menu'), menu, 'open menu node survives the poll');
  assert.ok(menu.classList.contains('open'));
  assert.equal(card.querySelector('.dock-chip').textContent, 'opus');

  const edit = getByRole(menu, 'menuitem', { name: 'Edit' });
  edit.focus();
  await harness.act(() => harness.fireEvent(harness.document.body, 'keydown', { key: 'Escape' }));
  await Promise.resolve();
  assert.equal(cog.getAttribute('aria-expanded'), 'false');
  assertSameNode(harness.document.activeElement, cog, 'Escape restores focus to the owning cog');

  await harness.act(() => harness.fireEvent(details.querySelector('.dock-section-title'), 'click'));
  assert.deepEqual(persisted.at(-1), ['profiles', false]);
  assert.equal(details.classList.contains('open'), false);
  assert.equal(details.querySelector('.dock-section-items').hidden, true, 'a folded section keeps its cards mounted, hidden');
  await harness.act(() => harness.fireEvent(details.querySelector('.dock-section-head'), 'click'));
  assert.deepEqual(persisted.at(-1), ['profiles', true], 'the rest of the heading folds too, as the summary did');
  await harness.act(() => harness.fireEvent(details.querySelector('.dock-section-head'), 'click'));

  await harness.act(() => harness.fireEvent(cog, 'click'));
  await harness.act(() => harness.fireEvent(getByRole(menu, 'menuitem', { name: 'Edit' }), 'click'));
  await harness.act(() => harness.fireEvent(cog, 'click'));
  await harness.act(() => harness.fireEvent(getByRole(menu, 'menuitem', { name: 'Clone' }), 'click'));
  await harness.act(() => harness.fireEvent(cog, 'click'));
  await harness.act(() => harness.fireEvent(getByRole(menu, 'menuitem', { name: 'Delete' }), 'click'));
  await harness.act(() => harness.fireEvent(details.querySelector('.dock-section-manage'), 'click'));
  assert.deepEqual(calls, [
    ['edit', 'review'], ['clone', 'review'], ['delete', 'review'], ['manage'],
  ]);

  await harness.act(() => harness.fireEvent(cog, 'click'));
  assert.ok(menu.classList.contains('open'));
  getByRole(menu, 'menuitem', { name: 'Edit' }).focus();
  await harness.act(() => harness.fireEvent(harness.document.body, 'pointerdown'));
  await Promise.resolve();
  assert.equal(cog.getAttribute('aria-expanded'), 'false', 'outside click closes the menu');
  assertSameNode(harness.document.activeElement, cog, 'outside click restores focus when it remained in the hidden menu');

  await mounted.unmount();
  host.remove();
});

test('Profile cards show complete details in a non-reflowing tooltip', async (t) => {
  holdClock(t);
  const harness = await createPreactHarness(t);
  const [{ createDockState }, { Dock }] = await Promise.all([
    harness.importDashboardModule('js/dock-state.js'),
    harness.importDashboardModule('js/dock-island.js'),
  ]);
  const state = createDockState();
  state.publish({ profiles: [
    { name: 'review', model: 'sonnet' },
    { name: 'foo bar', model: 'sonnet' },
    { name: 'foo_20bar', model: 'sonnet' },
  ] });
  const rich = section([]);
  rich.chips = () => [
    { text: 'aka codex-reviewer', more: false },
    { text: '+3', more: true },
  ];
  rich.fullChips = () => [
    { text: 'aka codex-reviewer', more: false },
    { text: 'aka cold-reviewer', more: false },
    { text: 'sonnet', more: false },
    { text: 'effort high', more: false },
    { text: 'sandbox on', more: false },
  ];
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`
    <${Dock}
      host=${host}
      state=${state}
      sections=${[rich]}
      isSectionOpen=${() => true}
      setSectionOpen=${() => {}}
    />
  `, host);

  const card = host.querySelector('[data-dock-name="review"]');
  const compact = card.querySelector('.dock-chips-compact');
  const tooltip = getByRole(card, 'region', { name: 'Full details for review' });
  const full = tooltip.querySelector('.dock-chips-full');
  const cog = getByRole(card, 'button', { name: 'Actions for review' });
  assert.ok(card.classList.contains('dock-card-has-details'));
  assert.equal(card.getAttribute('title') || null, null, 'the rich panel replaces the card native tooltip');
  assert.equal(card.querySelector('.dock-grip').getAttribute('title') || null, null,
    'the profile drag grip does not add a second native tooltip');
  assert.equal(cog.getAttribute('title') || null, null,
    'the profile action button does not add a second native tooltip');
  assert.equal(tooltip.classList.contains('open'), false, 'details start hidden without changing card layout');
  const description = tooltip.querySelector('.dock-card-details-description');
  assert.equal(cog.getAttribute('aria-describedby'), description.id);
  assert.equal(tooltip.getAttribute('aria-describedby'), description.id);
  assert.equal(description.textContent.trim(),
    'aka codex-reviewer, aka cold-reviewer, sonnet, effort high, sandbox on');
  assert.equal(tooltip.getAttribute('tabIndex'), '0', 'overflowed details can be keyboard-scrolled');
  assert.equal(tooltip.querySelector('.dock-card-details-name').textContent, 'review');
  const detailIDs = [...host.querySelectorAll('.dock-card-details')].map((details) => details.id);
  assert.equal(new Set(detailIDs).size, detailIDs.length, 'valid profile names cannot collide in ARIA ids');
  assert.deepEqual([...compact.querySelectorAll('.dock-chip')].map((chip) => chip.textContent), [
    'aka codex-reviewer', '+3',
  ]);
  assert.deepEqual([...full.querySelectorAll('.dock-chip')].map((chip) => chip.textContent), [
    'aka codex-reviewer', 'aka cold-reviewer', 'sonnet', 'effort high', 'sandbox on',
  ]);
  assert.equal(full.getAttribute('aria-label'), 'All aliases and settings');
  assertAbsent(full.querySelector('.dock-chip-more'), 'the tooltip list is never truncated');

  host.getBoundingClientRect = () => ({ top: 0, bottom: 100 });
  card.getBoundingClientRect = () => ({ top: 80, bottom: 100, left: 300, width: 220 });
  tooltip.getBoundingClientRect = () => ({
    height: tooltip.style.width === '100px' ? 90 : 60,
  });
  await harness.act(() => harness.fireEvent(card, 'mouseenter'));
  assert.ok(tooltip.classList.contains('open'), 'hover opens the tooltip');
  assert.equal(tooltip.style.left, '80px');
  assert.equal(tooltip.style.width, '220px');
  assert.equal(tooltip.style.top, '40px', 'the left panel stays within the dock vertical bounds');
  assert.equal(Number.parseFloat(tooltip.style.left) + Number.parseFloat(tooltip.style.width), 300,
    'the details panel ends where the hovered card begins');
  assert.deepEqual([...compact.querySelectorAll('.dock-chip')].map((chip) => chip.textContent), [
    'aka codex-reviewer', '+3',
  ], 'the compact card stays unchanged while its tooltip is open');

  card.getBoundingClientRect = () => ({ top: 80, bottom: 100, left: 108, width: 220 });
  await harness.act(() => harness.fireEvent(harness.window, 'resize'));
  assert.equal(tooltip.style.left, '8px');
  assert.equal(tooltip.style.width, '100px', 'a narrow viewport shrinks the panel before the card column');
  assert.equal(tooltip.style.top, '10px', 'placement is remeasured after the narrower panel wraps taller');
  assert.equal(Number.parseFloat(tooltip.style.left) + Number.parseFloat(tooltip.style.width), 108,
    'the narrowed panel still ends where the hovered card begins');

  card.getBoundingClientRect = () => ({ top: 10, bottom: 30, left: 280, width: 220 });
  await harness.act(() => harness.fireEvent(host, 'scroll'));
  assert.equal(tooltip.style.left, '60px', 'an open tooltip follows horizontal geometry changes');
  assert.equal(tooltip.style.top, '10px', 'an open tooltip follows dock scrolling');

  await harness.act(() => harness.fireEvent(card, 'dragstart'));
  assert.equal(tooltip.classList.contains('open'), false, 'starting a card drag hides its details');
  await harness.act(() => harness.fireEvent(card, 'mouseenter'));
  assert.equal(tooltip.classList.contains('open'), false, 'details stay hidden throughout the drag');
  await harness.act(() => harness.fireEvent(card, 'dragend'));
  assert.ok(tooltip.classList.contains('open'),
    'ending a canceled drag over the same card restores its hover details');

  await harness.act(() => harness.fireEvent(card, 'dragstart'));
  await harness.act(() => harness.fireEvent(card, 'dragleave', {
    relatedTarget: harness.document.body,
  }));
  await harness.act(() => harness.fireEvent(card, 'dragend'));
  assert.equal(tooltip.classList.contains('open'), false,
    'ending a drag away from the card leaves its details hidden');
  await harness.act(() => harness.fireEvent(card, 'mouseenter'));
  assert.ok(tooltip.classList.contains('open'), 'normal hover details resume on the next entry');

  await harness.act(() => harness.fireEvent(card, 'mouseleave'));
  assert.ok(tooltip.classList.contains('open'), 'the details outlive a brief slip off the card');
  const { HOVER_CLOSE_MS } = await harness.importDashboardModule('js/hover-popover.js');
  await harness.act(() => pass(HOVER_CLOSE_MS + 20));
  assert.equal(tooltip.classList.contains('open'), false, 'leaving the card closes the tooltip after the grace');
  await harness.act(() => harness.fireEvent(card, 'focusin'));
  assert.ok(tooltip.classList.contains('open'), 'keyboard focus opens the same details region');
  await harness.act(() => harness.fireEvent(card, 'focusout', {
    relatedTarget: harness.document.body,
  }));
  assert.equal(tooltip.classList.contains('open'), false, 'focus leaving the card closes the details region');
  await harness.act(() => harness.fireEvent(card, 'mouseenter'));
  await harness.act(() => harness.fireEvent(cog, 'click'));
  assert.equal(tooltip.classList.contains('open'), false, 'the actions menu takes precedence over the tooltip');

  await mounted.unmount();
  host.remove();
});

test('Dock removes its document listeners when the island unmounts', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createDockState }, { Dock }] = await Promise.all([
    harness.importDashboardModule('js/dock-state.js'),
    harness.importDashboardModule('js/dock-island.js'),
  ]);
  const state = createDockState();
  const added = [];
  const removed = [];
  const add = harness.document.addEventListener.bind(harness.document);
  const remove = harness.document.removeEventListener.bind(harness.document);
  harness.document.addEventListener = (type, listener, options) => {
    added.push([type, listener]);
    add(type, listener, options);
  };
  harness.document.removeEventListener = (type, listener, options) => {
    removed.push([type, listener]);
    remove(type, listener, options);
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`
    <${Dock}
      host=${host}
      state=${state}
      sections=${[section([])]}
      isSectionOpen=${() => true}
      setSectionOpen=${() => {}}
    />
  `, host);
  await harness.act(() => state.publish({ profiles: [{ name: 'review' }] }));
  await harness.act(() => harness.fireEvent(host.querySelector('.dock-card-manage'), 'click'));

  await mounted.unmount();
  for (const type of ['pointerdown', 'keydown']) {
    const installed = added.find(([candidate]) => candidate === type);
    assert.ok(installed, `${type} listener installed`);
    assert.ok(removed.some(([candidate, listener]) =>
      candidate === type && listener === installed[1]), `${type} listener removed`);
  }
  host.remove();
});

test('Dock renders structured badge metadata natively with stable badge keys', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createDockState }, { Dock }] = await Promise.all([
    harness.importDashboardModule('js/dock-state.js'),
    harness.importDashboardModule('js/dock-island.js'),
  ]);
  const state = createDockState();
  const native = section([]);
  native.chips = (item) => [{
    key: 'waves', className: 'tc-count', title: 'staged-spawn waves', text: `🌊 ${item.waves} waves`,
  }];
  state.publish({ profiles: [{ name: 'circle', waves: 2 }] });
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`
    <${Dock} host=${host} state=${state} sections=${[native]}
      isSectionOpen=${() => true} setSectionOpen=${() => {}} />
  `, host);
  const badge = host.querySelector('.tc-count');
  assert.equal(badge.textContent, '🌊 2 waves');
  assert.equal(badge.title, 'staged-spawn waves');
  assertAbsent(host.querySelector('.dock-chip'), 'the source class survives native rendering');

  await harness.act(() => state.publish({ profiles: [{ name: 'circle', waves: 3 }] }));
  assertSameNode(host.querySelector('.tc-count'), badge, 'the structured badge key retains DOM identity');
  assert.equal(badge.textContent, '🌊 3 waves');
  await mounted.unmount();
  host.remove();
});

function memoryPrefs() {
  const values = new Map();
  return {
    getItem: (key) => (values.has(key) ? values.get(key) : null),
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

test('Dock search filters cards and sections; the card menu carries the library rows and pins', async (t) => {
  const harness = await createPreactHarness(t);
  // Processes always has a dock section; give it an empty library.
  t.mock.method(globalThis, 'fetch', async () => ({ ok: true, json: async () => ({ templates: [] }) }));
  const [{ createDockState }, { Dock }] = await Promise.all([
    harness.importDashboardModule('js/dock-state.js'),
    harness.importDashboardModule('js/dock-island.js'),
  ]);
  const state = createDockState();
  const calls = [];
  const profiles = {
    ...section(calls),
    isDefault: (item, snap) => snap?.spawn_profile_default === item.name,
    onToggleDefault: (item, isDefault) => calls.push(['default', item.name, isDefault]),
    onRenameItem: (item) => calls.push(['rename', item.name]),
    onExportItem: (item) => calls.push(['export', item.name]),
    onExportAll: () => calls.push(['export-all']),
    onImportFile: (file) => calls.push(['import', file.name]),
    onNew: () => calls.push(['new']),
  };
  const sandbox = {
    key: 'sandbox_profiles',
    icon: () => '🛡',
    title: () => 'Sandbox profiles',
    empty: () => 'none',
    load: { fetch: async () => { calls.push(['fetch']); return [{ name: 'base', filesystem: [{ path: '/opt/data', access: 'read' }] }]; }, version: (snap) => snap?.sandbox_profiles_rev },
    name: (item) => item.name,
    drag: false,
    onManageItem: () => {}, onCloneItem: () => {}, onDeleteItem: () => {}, onManageAll: () => {},
  };
  state.publish({
    profiles: [{ name: 'alpha', model: 'sonnet' }, { name: 'beta', model: 'opus' }, { name: 'gamma', model: 'opus' }],
    spawn_profile_default: 'beta',
    sandbox_profiles_rev: 'r1',
  });
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  host.getBoundingClientRect = () => ({ top: 0, bottom: 800 });
  await harness.mount(harness.html`
    <${Dock} host=${host} state=${state} sections=${[profiles, sandbox]} prefs=${memoryPrefs()}
      isSectionOpen=${(key) => key === 'profiles'} setSectionOpen=${() => {}} />
  `, host);
  const names = (key) => [...host.querySelectorAll(`.dock-section[data-key="${key}"] .dock-card`)].map((card) => card.dataset.dockName);
  assert.deepEqual(names('profiles'), ['alpha', 'beta', 'gamma']);
  assert.deepEqual(calls, [], 'a closed self-loading section does not fetch');
  assert.equal(host.querySelector('[data-dock-name="beta"] .dock-chip-default')?.textContent, 'default');

  // Pin gamma: it leads the section.
  const menuFor = (name) => host.querySelector(`.dock-card[data-dock-name="${name}"] .dock-card-menu`);
  const choose = async (name, label) => {
    await harness.act(() => harness.fireEvent(host.querySelector(`.dock-card[data-dock-name="${name}"] .dock-card-manage`), 'click'));
    await harness.act(() => harness.fireEvent(getByRole(menuFor(name), 'menuitem', { name: label }), 'click'));
  };
  assert.deepEqual([...menuFor('alpha').querySelectorAll('[role="menuitem"]')].map((item) => item.textContent),
    ['Edit', 'Clone', 'Rename…', 'Set as default', 'Pin to top', 'Copy name', 'Export', 'Delete']);
  await choose('gamma', 'Pin to top');
  assert.deepEqual(names('profiles'), ['gamma', 'alpha', 'beta']);
  assert.ok(host.querySelector('[data-dock-name="gamma"] .dock-card-pin'));
  await choose('beta', 'Clear default');
  await choose('alpha', 'Rename…');
  await choose('alpha', 'Export');
  assert.deepEqual(calls, [['default', 'beta', true], ['rename', 'alpha'], ['export', 'alpha']]);

  // A search opens and loads the sandbox section, and hides what does not match.
  const search = host.querySelector('input[aria-label="Filter the library"]');
  search.value = 'opus';
  await harness.act(() => harness.fireEvent(search, 'input'));
  await harness.act(async () => { await Promise.resolve(); await Promise.resolve(); });
  assert.deepEqual(names('profiles'), ['gamma', 'beta']);
  assert.equal(host.querySelector('.dock-section[data-key="profiles"] .dock-section-count').textContent, '2/3');
  assert.equal(host.querySelector('.dock-section[data-key="sandbox_profiles"]'), null, 'no match hides the section');
  assert.deepEqual(calls.at(-1), ['fetch']);

  search.value = '/opt/data';
  await harness.act(() => harness.fireEvent(search, 'input'));
  assert.deepEqual(names('sandbox_profiles'), ['base'], 'a sandbox profile matches on a path');
  assert.equal(host.querySelector('.dock-section[data-key="profiles"]'), null);

  search.value = 'sandbox';
  await harness.act(() => harness.fireEvent(search, 'input'));
  assert.deepEqual(names('sandbox_profiles'), ['base'], 'the section title keeps the whole section');

  search.value = 'nothing-here';
  await harness.act(() => harness.fireEvent(search, 'input'));
  assert.match(host.querySelector('.dock-search-empty').textContent, /No matches/);

  search.value = '';
  await harness.act(() => harness.fireEvent(search, 'input'));
  await harness.act(() => harness.fireEvent(host.querySelector('.dock-section[data-key="profiles"] [data-dock-act="new-item"]'), 'click'));
  await harness.act(() => harness.fireEvent(host.querySelector('.dock-section[data-key="profiles"] [data-dock-act="section-menu"]'), 'click'));
  await harness.act(() => harness.fireEvent(getByRole(host.querySelector('.dock-section[data-key="profiles"]'), 'menuitem', { name: 'Export all' }), 'click'));
  assert.deepEqual(calls.slice(-2), [['new'], ['export-all']]);
});

test('Dock draws Processes after the snapshot sections and an afterProcesses section last', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createDockState }, { Dock }] = await Promise.all([
    harness.importDashboardModule('js/dock-state.js'),
    harness.importDashboardModule('js/dock-island.js'),
  ]);
  const state = createDockState();
  state.publish({ profiles: [] });
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  host.getBoundingClientRect = () => ({ top: 0, bottom: 800 });
  const last = { ...section([]), key: 'sandbox_profiles', afterProcesses: true };
  await harness.mount(harness.html`
    <${Dock} host=${host} state=${state} sections=${[last, section([])]} prefs=${memoryPrefs()}
      isSectionOpen=${() => false} setSectionOpen=${() => {}} />
  `, host);
  assert.deepEqual([...host.querySelectorAll('.dock-section')].map((details) => details.dataset.key),
    ['profiles', 'processes', 'sandbox_profiles']);
});

test("On a peer's page the dock reads no catalog the peer keeps, and says so in place of an empty or failed section", async (t) => {
  const harness = await createPreactHarness(t);
  t.mock.method(globalThis, 'fetch', async () => ({ ok: true, json: async () => ({ templates: [] }) }));
  const [{ createDockState }, { Dock }] = await Promise.all([
    harness.importDashboardModule('js/dock-state.js'),
    harness.importDashboardModule('js/dock-island.js'),
  ]);
  globalThis.__tclaudeRemoteNode = { id: 'inst_forge' };
  harness.document.documentElement.dataset.remoteNodeName = 'forge';
  t.after(() => { delete globalThis.__tclaudeRemoteNode; delete harness.document.documentElement.dataset.remoteNodeName; });
  const state = createDockState();
  const fetched = [];
  const profiles = {
    key: 'profiles', icon: () => '👤', title: () => 'Agent profiles', empty: () => 'no profiles yet',
    items: (snap) => snap?.profiles || [], name: (item) => item.name, drag: false,
    onManageItem: () => {}, onCloneItem: () => {}, onDeleteItem: () => {}, onManageAll: () => {},
  };
  const sandbox = {
    key: 'sandbox_profiles', icon: () => '🛡', title: () => 'Sandbox profiles', empty: () => 'none',
    load: { fetch: async () => { fetched.push('sandbox'); return [{ name: 'base' }]; }, version: (snap) => snap?.sandbox_profiles_rev },
    name: (item) => item.name, drag: false,
    onManageItem: () => {}, onCloneItem: () => {}, onDeleteItem: () => {}, onManageAll: () => {},
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  host.getBoundingClientRect = () => ({ top: 0, bottom: 800 });
  await harness.mount(harness.html`
    <${Dock} host=${host} state=${state} sections=${[profiles, sandbox]} prefs=${memoryPrefs()}
      isSectionOpen=${() => true} setSectionOpen=${() => {}} />
  `, host);
  const flush = async () => harness.act(async () => { for (let i = 0; i < 6; i += 1) await Promise.resolve(); });
  const body = (key) => host.querySelector(`.dock-section[data-key="${key}"] .dock-section-items`);
  await flush();
  assert.deepEqual(fetched, [], 'nothing is read before the peer snapshot arrives');

  await harness.act(() => state.publish({ peer_view: { level: 'restricted', included: ['groups'], omitted: [{ feature: 'spawn.catalog', requires: 'node.spawn.read' }] } }));
  await flush();
  assert.deepEqual(fetched, [], 'a restricted peer keeping its catalogs is not asked');
  for (const key of ['profiles', 'sandbox_profiles']) {
    assert.match(body(key).textContent, /forge keeps its catalogs to itself: it needs node\.spawn\.read/, key);
    assert.equal(body(key).querySelector('[role="alert"]'), null, `${key}: no error`);
    assert.doesNotMatch(body(key).textContent, /no profiles yet|none/, `${key}: not an empty catalog`);
    assert.ok(host.querySelector(`.dock-section[data-key="${key}"] .dock-section-withheld`), `${key}: the header carries the lock`);
  }

  await harness.act(() => state.publish({ peer_view: { level: 'restricted', included: ['groups', 'spawn.catalog'], omitted: [] }, profiles: [{ name: 'alpha' }], sandbox_profiles_rev: 'r1' }));
  await flush();
  assert.deepEqual(fetched, ['sandbox'], 'shared: read as on this node');
  assert.equal(host.querySelector('[data-dock-withheld]'), null);
  assert.ok(host.querySelector('.dock-card[data-dock-name="alpha"]'));
  assert.ok(host.querySelector('.dock-card[data-dock-name="base"]'));
});
