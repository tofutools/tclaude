// nav-history-core.test.mjs — pure-logic unit tests for the dashboard
// back/forward navigation core (TCL-317 / TCL-333). Run with Node's built-in
// test runner via the Go wrapper (TestDashboardJS globs this package's suites),
// so it executes under the repo's single `go test ./...` entry point — no
// bundler, no npm install. To run just this suite directly:
//
//   node --test pkg/claude/agentd/jstest/nav-history-core.test.mjs
//
// Like the other jstest suites, it imports the SAME raw ES module the browser
// loads (../dashboard/js/nav-history-core.js) and lives outside dashboard/ so
// `//go:embed dashboard` doesn't ship the test inside the agentd binary.
//
// Covers TCL-317 acceptance criteria at the logic layer: history creation and
// traversal order (#1), duplicate suppression (#4), stale-target fallback
// (#5/#7), plus path <-> location round-tripping.

import test from 'node:test';
import assert from 'node:assert/strict';
import {
  DEFAULT_TAB, defaultLocation, normalizeLocation, locEquals,
  initialState, current, push, go, indexOf,
  toPath, toQuery, fromPath, isKnownPath, resolveStale, resolvePopstate,
  serializeStack, reviveState, NAV_STATE_VERSION, replaceCurrent,
  OVERLAY_PARAMS, TAB_PARAMS,
} from '../dashboard/js/nav-history-core.js';

// A location is only ever compared through the module's own helpers, so tests
// build them with plain object literals matching the { tab, subtab?, selection? }
// model.
const groups = { tab: 'groups' };
const jobs = { tab: 'jobs' };
const standingOrders = { tab: 'jobs', subtab: 'standing-orders' };
const config = { tab: 'config' };
const accessSudo = { tab: 'diagnostics', subtab: 'access', selection: 'sudo' };
const run = { tab: 'processes', subtab: 'runs', selection: 'run-42' };
// The template editor open on `release-train` — /processes/templates/<id>.
const editingTemplate = { tab: 'processes', subtab: 'templates', selection: 'release-train' };

test('A -> B -> C browser traversal visits B, A, B, C (AC #1)', () => {
  let s = initialState(groups);      // A
  s = push(s, jobs);                 // B
  s = push(s, config);               // C
  assert.equal(current(s).tab, 'config');

  s = resolvePopstate(s, jobs, 1);
  assert.equal(current(s).tab, 'jobs', 'Back from C lands on B');
  s = resolvePopstate(s, groups, 0);
  assert.equal(current(s).tab, 'groups', 'Back from B lands on A');

  s = resolvePopstate(s, jobs, 1);
  assert.equal(current(s).tab, 'jobs', 'Forward from A lands on B');
  s = resolvePopstate(s, config, 2);
  assert.equal(current(s).tab, 'config', 'Forward from B lands on C');
});

test('duplicate selection of the current location is suppressed (AC #4)', () => {
  let s = initialState(groups);
  s = push(s, jobs);
  const before = s;
  const after = push(s, { tab: 'jobs' }); // same location again
  assert.equal(after, before, 'push of the current location returns the same state ref');
  assert.equal(after.entries.length, 2, 'no new entry appended');
});

test('duplicate suppression also holds for subtab/selection equality', () => {
  let s = initialState(accessSudo);
  const after = push(s, { tab: 'access', subtab: 'sudo' });
  assert.equal(after, s, 'identical tab+subtab is a no-op push');

  let r = initialState(run);
  const rAfter = push(r, { tab: 'processes', subtab: 'runs', selection: 'run-42' });
  assert.equal(rAfter, r, 'identical selection is a no-op push');
});

// Opening the template editor and closing it again are two distinct locations,
// which is what makes browser Back walk back INTO the editor.
test('opening then closing the template editor is a real back/forward step', () => {
  const list = { tab: 'processes', subtab: 'templates' };
  let s = initialState(list);
  s = push(s, editingTemplate);
  s = push(s, list); // the "← templates" back button
  assert.equal(s.entries.length, 3, 'open and close each recorded an entry');

  s = go(s, s.index - 1);
  assert.ok(locEquals(current(s), editingTemplate), 'Back re-enters the editor');
  assert.equal(toPath(current(s)), '/automations/processes/templates/release-train');
});

test('push after Back truncates the forward tail (browser semantics)', () => {
  let s = initialState(groups);
  s = push(s, jobs);
  s = push(s, config);              // A,B,C  index 2
  s = go(s, 1);                     // index 1 (B), forward tail = [C]
  s = push(s, accessSudo);          // new nav erases C
  assert.deepEqual(current(s), accessSudo);
  assert.equal(s.entries.length, 3, 'A,B,new — C truncated');
  // Confirm C is really gone, not just hidden.
  assert.ok(!s.entries.some(e => e.tab === 'config'));
});

test('replaceCurrent swaps the current entry in place without changing depth', () => {
  let s = initialState(groups);
  s = push(s, jobs);
  s = push(s, config);            // [groups, jobs, config] @2
  const r = replaceCurrent(s, accessSudo);
  assert.equal(r.index, 2, 'index unchanged');
  assert.equal(r.entries.length, 3, 'no entry added or removed');
  assert.ok(locEquals(current(r), accessSudo), 'current entry swapped');
  assert.ok(locEquals(r.entries[1], jobs), 'other entries untouched');
  // Replacing with the same location is a no-op (same ref) — a reconcile with no
  // drift must not churn history.
  assert.equal(replaceCurrent(r, { tab: 'access', subtab: 'sudo' }), r);
});

test('isKnownPath tells real routes from the ones fromPath only defaults', () => {
  for (const path of ['/', '/dashboard', '/groups', '/jobs', '/automations/processes', '/fleet', '/costs', '/activity/logs', '/config/nope', '/usage?period=7d']) {
    assert.equal(isKnownPath(path), true, path);
  }
  for (const path of ['/not-a-tab', '/not-a-tab/groups', '/constructor', '/__proto__']) {
    assert.equal(isKnownPath(path), false, path);
    assert.equal(fromPath(path).tab, 'groups', 'fromPath alone cannot tell');
  }
});

test('toPath / fromPath round-trip includes the terminals tab', () => {
  const terminals = { tab: 'terminals' };
  assert.equal(toPath(terminals), '/terminals');
  assert.deepEqual(fromPath('/terminals'), { tab: 'terminals' });
});

test('a terminals deep link carries the agent id in the SECOND segment', () => {
  // Terminals has no subtab, so /terminals/<agent-id> puts the entity where
  // other tabs put a subtab. Parsing it as a subtab would silently drop it.
  const viewing = { tab: 'terminals', selection: 'agt_abc123' };
  assert.equal(toPath(viewing), '/terminals/agt_abc123');
  assert.deepEqual(fromPath('/terminals/agt_abc123'), viewing);
  // A pre-identity agent is addressed by its conv-id — same shape, no
  // special-casing.
  assert.deepEqual(fromPath('/terminals/conv-42'), { tab: 'terminals', selection: 'conv-42' });
});

test('a terminals selection is a location distinct from the bare tab', () => {
  const bare = { tab: 'terminals' };
  const one = { tab: 'terminals', selection: 'agt_one' };
  const two = { tab: 'terminals', selection: 'agt_two' };
  assert.ok(!locEquals(bare, one));
  assert.ok(!locEquals(one, two));
  // Switching between two terminals is a real navigation, not a duplicate.
  const stack = push(push(initialState(bare), one), two);
  assert.equal(stack.entries.length, 3);
  // Re-selecting the terminal already being viewed still suppresses (AC #4).
  assert.equal(push(stack, two), stack);
});

test('a dead terminals deep link falls back to the bare tab', () => {
  // resolveStale drops the selection, not the tab: the operator asked for the
  // Terminals tab and an agent that is gone — the tab is still the right place.
  const loc = { tab: 'terminals', selection: 'agt_retired' };
  assert.deepEqual(resolveStale(loc, () => false), { tab: 'terminals' });
  assert.deepEqual(resolveStale(loc, () => true), loc);
});

test('a stray third segment under terminals is dropped', () => {
  // Only one entity is addressable, so /terminals/<agent>/junk degrades to the
  // agent rather than yielding an invalid location (AC #5).
  assert.deepEqual(fromPath('/terminals/agt_abc/junk'), { tab: 'terminals', selection: 'agt_abc' });
});

test('a tab-level selection is refused on tabs that cannot show one', () => {
  // Only terminals has a tab-level selection; elsewhere a bare tab + selection
  // is meaningless and must not survive normalization into the URL.
  assert.deepEqual(normalizeLocation({ tab: 'config', selection: 'x' }), { tab: 'config' });
  assert.deepEqual(normalizeLocation({ tab: 'groups', selection: 'x' }), { tab: 'groups' });
  // /config/x parses its second segment as a subtab, which config does not have.
  assert.deepEqual(fromPath('/config/x'), { tab: 'config' });
});

test('toPath / fromPath round-trip the Usage tab and its subtabs', () => {
  const usage = { tab: 'usage' };
  assert.equal(toPath(usage), '/usage');
  assert.deepEqual(fromPath('/usage'), usage);
  for (const subtab of ['quota', 'costs']) {
    const loc = { tab: 'usage', subtab };
    assert.equal(toPath(loc), `/usage/${subtab}`);
    assert.deepEqual(fromPath(`/usage/${subtab}`), loc);
  }
  // An unknown Usage view degrades to the Overview.
  assert.deepEqual(fromPath('/usage/nope'), usage);
  assert.ok(!locEquals({ tab: 'usage' }, { tab: 'usage', subtab: 'costs' }), 'Overview and Costs are distinct entries');
});

test('the retired Costs tab heals to the Usage tab costs view', () => {
  // Old bookmarks, ?tab=costs links, and persisted history stacks all name the
  // retired tab; each must land on the same view and serialize to the new path.
  assert.deepEqual(fromPath('/costs'), { tab: 'usage', subtab: 'costs' });
  assert.deepEqual(fromPath('/costs/x'), { tab: 'usage', subtab: 'costs' });
  assert.deepEqual(normalizeLocation({ tab: 'costs' }), { tab: 'usage', subtab: 'costs' });
  assert.equal(toPath({ tab: 'costs' }), '/usage/costs');
  const revived = reviveState(serializeStack(push(initialState(groups), { tab: 'costs' })), fromPath('/usage/costs'));
  assert.ok(revived, 'a stack persisted before the merge revives on the healed URL');
  assert.deepEqual(current(revived), { tab: 'usage', subtab: 'costs' });
});

test('go() jumps to an absolute index and clamps-ignores out-of-range', () => {
  let s = initialState(groups);
  s = push(s, jobs);
  s = push(s, config);              // indices 0,1,2
  assert.equal(current(go(s, 0)).tab, 'groups');
  assert.equal(current(go(s, 1)).tab, 'jobs');
  assert.equal(go(s, 2), s, 'go to the current index is a no-op (same ref)');
  assert.equal(go(s, 9), s, 'out-of-range index is ignored');
  assert.equal(go(s, -1), s, 'negative index is ignored');
  assert.equal(go(s, 1.5), s, 'non-integer index is ignored');
});

test('indexOf finds the last matching entry, or -1 (popstate-recovery helper)', () => {
  let s = initialState(groups);   // A(groups)
  s = push(s, jobs);              // B(jobs)
  s = push(s, config);           // C(config)
  s = push(s, groups);           // D(groups) — groups appears twice now
  assert.equal(indexOf(s, jobs), 1);
  assert.equal(indexOf(s, config), 2);
  assert.equal(indexOf(s, groups), 3, 'returns the LAST occurrence (browser Back moves toward the most recent)');
  assert.equal(indexOf(s, accessSudo), -1, 'absent location -> -1');
  // Normalizes the query location, so a raw/looser input still matches.
  assert.equal(indexOf(s, { tab: 'jobs', subtab: 'ignored' }), 1);
});

test('normalizeLocation drops unknown tab / subtab / misplaced selection', () => {
  assert.deepEqual(normalizeLocation({ tab: 'nope' }), { tab: DEFAULT_TAB });
  assert.deepEqual(
    normalizeLocation({ tab: 'access', subtab: 'bogus' }),
    { tab: 'diagnostics', subtab: 'access' },
    'unknown subtab dropped',
  );
  assert.deepEqual(
    normalizeLocation({ tab: 'groups', selection: 'x' }),
    { tab: 'groups' },
    'selection dropped where no detail view applies',
  );
  assert.deepEqual(
    normalizeLocation({ tab: 'processes', subtab: 'worklist', selection: 'x' }),
    { tab: 'processes' },
    'removed runtime subtabs are dropped',
  );
});

// The open template editor is addressable as /processes/templates/<id>, so the
// URL names the template being edited and the view can be deep-linked.
test('normalizeLocation keeps a template id under the templates subtab', () => {
  assert.deepEqual(
    normalizeLocation({ tab: 'processes', subtab: 'templates', selection: 'release-train' }),
    { tab: 'processes', subtab: 'templates', selection: 'release-train' },
  );
  // A selection needs its subtab: without one the location is just the tab.
  assert.deepEqual(
    normalizeLocation({ tab: 'processes', selection: 'release-train' }),
    { tab: 'processes' },
    'a bare tab cannot carry a selection',
  );
});

test('locEquals is structural and normalizes both sides', () => {
  assert.ok(locEquals({ tab: 'groups' }, { tab: 'groups', subtab: 'ignored' }));
  assert.ok(!locEquals(groups, jobs));
  assert.ok(locEquals({ tab: 'bad' }, defaultLocation()), 'both collapse to default');
});

test('toPath / fromPath round-trip for tab, subtab and selection', () => {
  // Default location is the bare root.
  assert.equal(toPath(groups), '/');
  assert.deepEqual(fromPath('/'), { tab: 'groups' });
  assert.deepEqual(fromPath('/dashboard'), { tab: 'groups' });

  assert.equal(toPath(jobs), '/automations');
  assert.equal(toPath(standingOrders), '/automations/standing-orders');
  assert.deepEqual(fromPath('/automations/standing-orders'), standingOrders);
  assert.deepEqual(fromPath('/automations/cron-jobs'),
    { tab: 'jobs', subtab: 'cron-jobs' });
  assert.deepEqual(fromPath('/automations/exports'),
    { tab: 'jobs', subtab: 'exports' });
  // Historical links remain reload-safe, but every serialization is canonical.
  assert.deepEqual(fromPath('/jobs'), { tab: 'jobs' });
  assert.equal(toPath(fromPath('/jobs')), '/automations');

  // Audit, Logs and Debug merged into Diagnostics; their old top-level paths
  // heal onto the matching subtab, and a stack persisted with an old tab
  // revives onto it too.
  assert.equal(toPath({ tab: 'diagnostics', subtab: 'logs' }), '/diagnostics/logs');
  assert.deepEqual(fromPath('/diagnostics'), { tab: 'diagnostics' });
  assert.deepEqual(fromPath('/diagnostics/performance'), { tab: 'diagnostics', subtab: 'performance' });
  assert.deepEqual(fromPath('/diagnostics/bogus'), { tab: 'diagnostics' });
  assert.deepEqual(fromPath('/audit'), { tab: 'diagnostics', subtab: 'audit' });
  assert.deepEqual(fromPath('/logs/extra'), { tab: 'diagnostics', subtab: 'logs' });
  assert.deepEqual(fromPath('/debug'), { tab: 'diagnostics', subtab: 'performance' });
  assert.equal(toPath(fromPath('/debug')), '/diagnostics/performance');
  // Doctor was briefly a top-level tab before joining Diagnostics.
  assert.deepEqual(fromPath('/doctor'), { tab: 'diagnostics', subtab: 'doctor' });
  assert.equal(toPath(fromPath('/doctor')), '/diagnostics/doctor');
  assert.deepEqual(fromPath('/diagnostics/doctor'), { tab: 'diagnostics', subtab: 'doctor' });
  assert.deepEqual(normalizeLocation({ tab: 'audit' }), { tab: 'diagnostics', subtab: 'audit' });
  // Diagnostics was called Activity; its old paths keep their subtab.
  assert.deepEqual(fromPath('/activity'), { tab: 'diagnostics' });
  assert.deepEqual(fromPath('/activity/logs'), { tab: 'diagnostics', subtab: 'logs' });
  assert.equal(toPath(fromPath('/activity/performance')), '/diagnostics/performance');
  assert.deepEqual(normalizeLocation({ tab: 'activity', subtab: 'audit' }), { tab: 'diagnostics', subtab: 'audit' });

  // Config sections.
  assert.equal(toPath({ tab: 'config', subtab: 'daemon' }), '/config/daemon');
  assert.deepEqual(fromPath('/config/notifications'), { tab: 'config', subtab: 'notifications' });
  assert.deepEqual(fromPath('/config/bogus'), { tab: 'config' });

  // Messages: the folder, then the open message; a group folder keeps its colon.
  assert.equal(toPath({ tab: 'messages', selection: 'group:ops', item: 42 }), '/messages/group:ops/42');
  assert.deepEqual(fromPath('/messages/group:ops/42'), { tab: 'messages', selection: 'group:ops', item: '42' });
  assert.deepEqual(fromPath('/messages/group%3Aops'), { tab: 'messages', selection: 'group:ops' });
  assert.deepEqual(fromPath('/messages'), { tab: 'messages' });
  assert.equal(locEquals({ tab: 'messages', selection: 'human', item: '1' }, { tab: 'messages', selection: 'human', item: '2' }), false);
  // An item needs a folder, and only Messages has items.
  assert.deepEqual(normalizeLocation({ tab: 'messages', item: '3' }), { tab: 'messages' });
  assert.deepEqual(fromPath('/terminals/agt_a/extra'), { tab: 'terminals', selection: 'agt_a' });
  assert.deepEqual(resolveStale({ tab: 'messages', selection: 'gone', item: '3' }, () => false), { tab: 'messages' });
  // The Groups single-run focus: a group and a run under the runs subtab.
  const runFocus = { tab: 'groups', subtab: 'runs', selection: 'ops team', item: 'run_1' };
  assert.equal(toPath(runFocus), '/groups/runs/ops%20team/run_1');
  assert.deepEqual(fromPath('/groups/runs/ops%20team/run_1'), runFocus);
  assert.deepEqual(fromPath('/groups/routes/rte_1/stray'), { tab: 'groups', subtab: 'routes', selection: 'rte_1' });
  assert.deepEqual(fromPath('/groups/routes', '?group=ops'), { tab: 'groups', subtab: 'routes', params: { group: 'ops' } });
  // A search, sender, page and folder filter ride on the location as params.
  const searched = { tab: 'messages', selection: 'human', params: { q: 'deploy failed', from: 'agt_1', page: '3', box: 'ops' } };
  assert.equal(toPath(searched), '/messages/human');
  assert.equal(toQuery(searched), 'q=deploy+failed&from=agt_1&page=3&box=ops');
  assert.deepEqual(fromPath('/messages/human', '?box=ops&page=3&q=deploy+failed&from=agt_1&slop=1'), searched);
  assert.deepEqual(fromPath('/messages/human?q=x'), { tab: 'messages', selection: 'human', params: { q: 'x' } });
  // Page 1, empty values and other tabs' params are not part of a location.
  assert.deepEqual(normalizeLocation({ tab: 'messages', params: { page: '1', q: '' } }), { tab: 'messages' });
  assert.deepEqual(fromPath('/config/daemon', '?q=x'), { tab: 'config', subtab: 'daemon' });
  assert.equal(locEquals(searched, { ...searched, params: { ...searched.params, page: '4' } }), false);
  assert.equal(locEquals({ tab: 'messages', params: { page: 1 } }, { tab: 'messages' }), true);
  // Fleet config sections; the bare tab is its landing.
  assert.equal(toPath({ tab: 'fleet-admin', subtab: 'grants' }), '/fleet-admin/grants');
  assert.deepEqual(fromPath('/fleet-admin'), { tab: 'fleet-admin' });
  assert.deepEqual(fromPath('/fleet-admin/hub'), { tab: 'fleet-admin', subtab: 'hub' });
  assert.deepEqual(fromPath('/fleet-admin/bogus'), { tab: 'fleet-admin' });

  assert.equal(toPath(accessSudo), '/diagnostics/access/sudo');
  assert.deepEqual(fromPath('/access/sudo'), accessSudo);
  assert.deepEqual(fromPath('/access'), { tab: 'diagnostics', subtab: 'access' });
  assert.equal(toPath(fromPath('/access/slugs')), '/diagnostics/access/slugs');
  assert.equal(toPath(fromPath('/access/permissions')), '/diagnostics/access/permissions');
  assert.equal(toPath(fromPath('/diagnostics/access/bogus')), '/diagnostics/access');

  // Processes is an Automations subtab: canonical routes nest under
  // /automations/processes, while the old /processes/... links still parse
  // (and heal to the canonical form on the next serialization).
  assert.equal(toPath(run), '/automations/processes');
  assert.deepEqual(fromPath('/automations/processes/runs/run-42'), { tab: 'processes' });
  assert.deepEqual(fromPath('/processes/runs/run-42'), { tab: 'processes' });
  assert.deepEqual(fromPath('/automations/processes'), { tab: 'processes' });

  assert.equal(toPath(editingTemplate), '/automations/processes/templates/release-train');
  assert.deepEqual(fromPath('/automations/processes/templates/release-train'),
    { tab: 'processes', subtab: 'templates', selection: 'release-train' });
  assert.deepEqual(fromPath('/processes/templates/release-train'),
    { tab: 'processes', subtab: 'templates', selection: 'release-train' });
  assert.equal(toPath(fromPath('/processes/templates/release-train')),
    '/automations/processes/templates/release-train');
  assert.equal(toPath({ tab: 'processes', subtab: 'templates' }), '/automations/processes/templates');

  // Round-trip every fixture.
  for (const loc of [groups, jobs, standingOrders, config, accessSudo, run, editingTemplate]) {
    assert.ok(locEquals(fromPath(toPath(loc)), loc), `round-trip ${JSON.stringify(loc)}`);
  }
});

test('fromPath tolerates query, hash, trailing slashes and unknown paths (AC #5)', () => {
  assert.deepEqual(fromPath('/automations/standing-orders?slop=1'),
    standingOrders, 'query stripped');
  assert.deepEqual(fromPath('/access/sudo#frag'), accessSudo);
  assert.deepEqual(fromPath('//automations//'), { tab: 'jobs' }, 'empty segments ignored');
  assert.deepEqual(fromPath('/totally/unknown'), { tab: 'groups' }, 'unknown tab -> default');
  assert.deepEqual(fromPath(''), { tab: 'groups' });
  assert.deepEqual(fromPath(null), { tab: 'groups' });
});

test('toPath percent-encodes an exotic selection id and fromPath decodes it', () => {
  const loc = { tab: 'processes', subtab: 'runs', selection: 'a/b c' };
  const path = toPath(loc);
  assert.ok(!path.includes(' '), 'space encoded');
  assert.ok(locEquals(fromPath(path), loc), 'decodes back to the same selection');
});

test('resolveStale falls back to the parent list when the selection is gone (AC #7)', () => {
  const gone = () => false;   // predicate: nothing is valid anymore
  const resolved = resolveStale(run, gone);
  assert.deepEqual(resolved, { tab: 'processes' },
    'dead selection dropped, parent list kept');
  assert.ok(!('selection' in resolved));
});

test('resolveStale keeps a still-valid selection, and is a no-op without one', () => {
  const alive = (sel) => sel === 'run-42';
  assert.ok(locEquals(resolveStale(run, alive), run), 'valid selection preserved');
  // No predicate -> treated as valid (no snapshot to check against).
  assert.ok(locEquals(resolveStale(run), run));
  // No selection -> returned normalized, unchanged.
  assert.deepEqual(resolveStale(accessSudo, alive), accessSudo);
});

test('resolveStale never throws on a malformed location', () => {
  assert.doesNotThrow(() => resolveStale(undefined, () => false));
  assert.deepEqual(resolveStale({ tab: 'bad', selection: 'x' }, () => false), { tab: 'groups' });
});

test('resolvePopstate trusts a stamped index only when it matches the popped URL', () => {
  // Normal in-instance traversal: A,B,C at index 2, Back to B carries navIndex 1.
  let s = initialState(groups);
  s = push(s, jobs);
  s = push(s, config);          // [groups, jobs, config] @2
  const toB = resolvePopstate(s, jobs, 1);
  assert.equal(toB.index, 1, 'a matching in-range index is trusted');
  assert.equal(current(toB).tab, 'jobs');
});

test('resolvePopstate ignores a stale cross-instance index (reload + double Back)', () => {
  // The reviewer scenario: Groups -> Jobs -> Costs, RELOAD at Costs (fresh stack
  // of just [costs]), then Back, Back. The older browser entries still carry
  // their pre-reload navIndex (jobs=1, groups=0), which must NOT be trusted
  // against the smaller fresh stack.
  let s = initialState({ tab: 'costs' });        // fresh post-reload stack: [costs] @0

  // Back → URL /automations, stale navIndex 1 (out of range for size-1 stack).
  s = resolvePopstate(s, jobs, 1);
  assert.equal(current(s).tab, 'jobs', 'lands on the popped URL, not a stale index');
  assert.ok(locEquals(current(s), fromPath('/automations')), 'tab matches URL');

  // Back → URL /, stale navIndex 0. It is now IN RANGE for the [jobs] stack, but
  // entries[0] is jobs, not groups — so it must be rejected (this is the bug the
  // pre-fix code hit: it trusted index 0 and stayed on jobs while the URL was /).
  s = resolvePopstate(s, groups, 0);
  assert.equal(current(s).tab, 'groups', 'rejects the in-range-but-mismatched index');
  assert.ok(locEquals(current(s), fromPath('/')), 'tab matches URL after the second Back');
});

test('serializeStack + reviveState round-trip reconstructs the full stack (reload)', () => {
  // Groups -> Jobs -> Costs, then a reload lands on Costs with the persisted
  // history.state. reviveState must rebuild [groups, jobs, costs] @2 instead of
  // reseeding to one.
  let s = initialState(groups);
  s = push(s, jobs);
  s = push(s, config);                 // config stands in for "Costs" here
  const persisted = serializeStack(s);
  assert.equal(persisted.v, NAV_STATE_VERSION);

  const revived = reviveState(persisted, config); // URL on reload = the current entry
  assert.ok(revived, 'a matching payload revives');
  assert.equal(revived.index, 2);
  assert.equal(revived.entries.length, 3, 'full depth restored');
  assert.ok(locEquals(current(revived), config));
});

test('reviveState rejects a stale, cross-URL, out-of-range, or wrong-version payload', () => {
  const good = serializeStack(push(push(initialState(groups), jobs), config)); // @2 = config
  // URL doesn't match the addressed entry → reject (don't restore onto the wrong entry).
  assert.equal(reviveState(good, jobs), null, 'payload index points at config, URL is jobs → reject');
  // Index out of range for the payload's own array.
  assert.equal(reviveState({ v: NAV_STATE_VERSION, navIndex: 9, navStack: [groups] }, groups), null);
  // Wrong / missing version.
  assert.equal(reviveState({ v: 999, navIndex: 0, navStack: [groups] }, groups), null);
  assert.equal(reviveState({ navIndex: 0, navStack: [groups] }, groups), null, 'no version → reject');
  // Malformed / empty.
  assert.equal(reviveState(null, groups), null);
  assert.equal(reviveState({ v: NAV_STATE_VERSION, navIndex: 0, navStack: [] }, groups), null);
  // A revived entry with an unknown tab is normalized, not trusted verbatim.
  const revived = reviveState({ v: NAV_STATE_VERSION, navIndex: 0, navStack: [{ tab: 'bogus' }] }, defaultLocation());
  assert.ok(revived && locEquals(current(revived), defaultLocation()), 'unknown tab normalized to default');
});

test('resolvePopstate relocates within the stack by URL when the index is absent', () => {
  let s = initialState(groups);
  s = push(s, jobs);
  s = push(s, config);          // [groups, jobs, config] @2
  // No usable index (e.g. a clobbered entry) → relocate by URL, preserving depth.
  const r = resolvePopstate(s, jobs, -1);
  assert.equal(r.index, 1, 'found jobs in the existing stack');
  assert.equal(r.entries.length, 3, 'stack depth preserved (not reseeded)');
  // URL not in the stack at all → reseed to a single entry.
  const reseed = resolvePopstate(s, accessSudo, -1);
  assert.equal(reseed.entries.length, 1);
  assert.ok(locEquals(current(reseed), accessSudo));
});

test('no overlay key is also a tab param: withOverlays would strip it', () => {
  const tabKeys = new Set(Object.values(TAB_PARAMS).flat());
  assert.deepEqual(OVERLAY_PARAMS.filter((key) => tabKeys.has(key)), []);
});

test('the route map keeps its table view; the phone own view is validated', () => {
  const routes = fromPath('/groups/routes', '?group=g&view=list');
  assert.deepEqual(normalizeLocation(routes).params, { group: 'g', view: 'list' });
  assert.equal(normalizeLocation(fromPath('/messages', '?own=now')).params.own, 'now');
  assert.equal(normalizeLocation(fromPath('/messages', '?own=list')).params?.own, undefined);
});
