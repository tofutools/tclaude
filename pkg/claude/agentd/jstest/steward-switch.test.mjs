import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const active = { name: 'Stewie', agent_id: 'agt_1', harness: 'claude', online: true };
const target = { name: 'Astra', agent_id: 'agt_2', harness: 'codex', online: true };
const checks = { agt_2: { state: 'ready' } };

test('the roster hides the active alternative and separates agents with retained access', async (t) => {
  const harness = await createPreactHarness(t);
  const { stewardPeople } = await harness.importDashboardModule('js/steward-switch-model.js');
  const profile = { id: 's1', profile: 'codex', name: 'Alt' };
  const saved = { id: 's2', ...target };
  const old = { seat: 'alongside', agent_id: 'agt_3' };
  const data = stewardPeople({ active, alternatives: [profile, saved, active, old] }, [old, { ...target, seat: 'standby' }]);
  assert.deepEqual(data.alternatives.map(a => a.id), ['s1', 's2']);
  assert.deepEqual(data.retained, [old]);
});

async function roster(t, fetchImpl, overrides = {}) {
  const harness = await createPreactHarness(t);
  const { StewardRosterPanel } = await harness.importDashboardModule('js/steward-switch.js');
  const model = { active, alternatives: [target], retained: [], checks, reload: async () => {}, fetchImpl, ...overrides };
  const panel = (current) => harness.html`<${StewardRosterPanel} model=${current} compact=${!!current.compact} />`;
  const { container, rerender } = await harness.mount(panel(model));
  const click = async (label, index = 0) => {
    const button = [...harness.document.querySelectorAll('button')].filter((item) => item.textContent.includes(label))[index];
    assert.ok(button, label + ': ' + container.textContent);
    await harness.act(async () => { button.click(); await new Promise(resolve => setImmediate(resolve)); });
    await harness.act(async () => { await new Promise(resolve => setImmediate(resolve)); });
  };
  return { harness, container, click, refresh: (agent) => rerender(panel({ ...model, active: agent })) };
}

test('saving a profile does not invent an agent ID and failed start never moves the role', async (t) => {
  const requests = [];
  const { container, click } = await roster(t, async (url, init) => {
    requests.push([url, JSON.parse(init.body)]);
    return new Response(JSON.stringify({ error: 'Check sign-in' }), { status: 400 });
  }, { compact: true, alternatives: [{ id: 'p1', profile: 'codex', name: 'Astra', dir: '/home/demo/git', online: false }] });
  assert.doesNotMatch(container.querySelectorAll('.st-switch-person')[1].textContent, /agt_/);
  assert.match(container.textContent, /Start directory · \/home\/demo\/git/);
  await click('Start and check');
  assert.match(container.textContent, /Check sign-in/);
  assert.deepEqual(requests, [['/api/steward/start', { id: 'p1' }]]);
});

test('a switch reviews the actual work and requires confirmation with a fresh token', async (t) => {
  const calls = [];
  const { click, harness } = await roster(t, async (url, init = {}) => {
    calls.push([url, init.body && JSON.parse(init.body)]);
    if (init.method === 'POST') return new Response(JSON.stringify({ error: 'Review changed' }), { status: 409 });
    return new Response(JSON.stringify({
      review_token: 'fresh', agent_id: target.agent_id, name: target.name, previous: active,
      readiness: 'ready', jobs: { pause: [{ kind: 'cron', id: 1, name: 'Morning' }] },
    }));
  });
  await click('Make current');
  assert.equal(calls.length, 1);
  assert.match(harness.document.body.textContent, /Morning/);
  await click('Switch to Astra');
  assert.deepEqual(calls[1], ['/api/steward/switch', { agent: 'agt_2', review_token: 'fresh' }]);
  assert.match(harness.document.body.textContent, /Review changed/);
  await click('Review again');
  assert.equal(calls[2][0], '/api/steward/handover?agent=agt_2');
});

test('retained permissions require acknowledgement before sending the reviewed switch', async (t) => {
  const posts = [];
  const { click, harness, refresh } = await roster(t, async (url, init = {}) => {
    if (init.method === 'POST') {
      posts.push(JSON.parse(init.body));
      return Response.json({ name: target.name, agent_id: target.agent_id, warnings: ['Brief queued'] });
    }
    return Response.json({ review_token: 'fresh', agent_id: target.agent_id, name: target.name,
      previous: active, readiness: 'ready', extra: { standing: ['repo.update'] } });
  });
  await click('Make current');
  await click('Switch to Astra');
  assert.equal(posts.length, 0);
  assert.match(harness.document.body.textContent, /repo.update/);
  const ack = harness.document.querySelector('.st-switch-warn input[type=checkbox]');
  await harness.act(() => { ack.checked = true; harness.fireEvent(ack, 'change'); });
  await click('Switch to Astra');
  assert.deepEqual(posts, [{ agent: target.agent_id, review_token: 'fresh', accept_extra: true }]);
  await refresh(target);
  assert.match(harness.document.body.textContent, /Brief queued/);
  await refresh(active);
  assert.doesNotMatch(harness.document.body.textContent, /Brief queued/);
});

test('retained access cleanup uses the active review and identifies both sides', async (t) => {
  const previous = { name: 'Former', agent_id: 'agt_3' };
  const writes = [];
  const { click, harness } = await roster(t, async (url, init = {}) => {
    if (init.method === 'POST') {
      writes.push([url, JSON.parse(init.body)]);
      return Response.json(active);
    }
    assert.equal(url, '/api/steward/handover?agent=agt_1');
    return Response.json({ review_token: 'remove', agent_id: active.agent_id, already_active: true,
      retained_access: [{ ...previous, loses: ['role.temp'] }] });
  }, { retained: [previous] });
  await click('Review access');
  assert.match(harness.document.body.textContent, /role.temp/);
  await click('Remove retained access');
  assert.deepEqual(writes, [['/api/steward/switch/cleanup', { agent: 'agt_3', active_agent: 'agt_1', review_token: 'remove' }]]);
});

test('Config starts a stopped standby without checking or switching it', async (t) => {
  const calls = [];
  const { click } = await roster(t, async (path, init) => {
    calls.push([path, JSON.parse(init.body)]);
    return Response.json(target);
  }, { alternatives: [{ ...target, online: false }] });
  await click('Start');
  assert.deepEqual(calls, [['/api/steward/start', { agent_id: target.agent_id }]]);
});

test('Stop confirms the named active agent and does not give the role to someone else', async (t) => {
  const calls = [];
  const { click, harness } = await roster(t, async (path, init) => {
    calls.push([path, JSON.parse(init.body)]);
    return Response.json({ ...active, online: false });
  });
  await click('Stop');
  assert.match(harness.document.body.textContent, /stays the active Steward/);
  assert.deepEqual(calls, []);
  await click('Stop session');
  assert.deepEqual(calls, [['/api/steward/stop', { agent_id: active.agent_id }]]);
});

test('unsupported directory changes explain the restriction before any stop', async (t) => {
  const { click, harness } = await roster(t, () => assert.fail('no session operation expected'), {
    active: { ...active, directory_error: 'Resume only in the original folder.' },
  });
  await click('Edit');
  const dialog = harness.document.querySelector('#steward-session');
  assert.match(dialog.textContent, /Resume only in the original folder/);
  assert.match(dialog.textContent, /Add Steward/);
  assert.equal(dialog.querySelector('input'), null);
});

test('edits use the agent ID after binding, and the saved key before any launch', async (t) => {
  const calls = [];
  const { click, harness } = await roster(t, async (url, init) => {
    calls.push([url, init.method, JSON.parse(init.body)]);
    return Response.json({});
  }, {
    active: { ...active, online: false, dir: '/original' }, defaultDir: '/main',
    alternatives: [{ id: 'alternative', name: 'Saved', dir: '/main', online: false }],
  });
  await click('Edit');
  const input = () => harness.document.querySelector('#steward-alternative-dir');
  assert.equal(input().value, '/original');
  await harness.input(input(), '/new');
  await click('Save directory');
  await click('Edit', 1);
  assert.equal(input().value, '');
  assert.equal(input().placeholder, '/main');
  await harness.input(input(), '~/git');
  await click('Save directory');
  assert.deepEqual(calls, [
    ['/api/steward/directory', 'POST', { agent_id: active.agent_id, dir: '/new' }],
    ['/api/steward/alternatives/alternative', 'PATCH', { dir: '~/git' }],
  ]);
});

test('Make current reviews an offline agent without starting it or polling its provider', async (t) => {
  const calls = [];
  const { click, harness } = await roster(t, async (url, init = {}) => {
    calls.push([url, init.body && JSON.parse(init.body)]);
    return Response.json({ previous: active, agent_id: target.agent_id, offline: true, review_token: 'offline' });
  }, { active: { ...active, online: false }, alternatives: [{ ...target, online: false }] });
  await click('Make current');
  assert.match(harness.document.body.textContent, /will stay offline/);
  await click('Make current', 1);
  assert.deepEqual(calls, [
    ['/api/steward/handover?agent=agt_2&offline=true', undefined],
    ['/api/steward/switch', { agent: 'agt_2', offline: true, review_token: 'offline' }],
  ]);
});

test('a live preview cannot confirm a stopped selection', async (t) => {
  const { click, harness } = await roster(t, async () => Response.json({
    previous: active, agent_id: target.agent_id, readiness: 'ready', review_token: 'online',
  }), { alternatives: [{ ...target, online: false }] });
  await click('Make current');
  assert.match(harness.document.body.textContent, /Review again/);
});

test('removing a former Steward needs confirmation and discards a stale token', async (t) => {
  const calls = [];
  let reloads = 0;
  const { click, harness } = await roster(t, async (url, init) => {
    calls.push([url, JSON.parse(init.body)]);
    return Response.json({ error: 'Roster changed' }, { status: 409 });
  }, { alternatives: [{ ...target, online: false, removal_token: 'reviewed' }], reload: async () => { reloads++; } });
  await click('Remove from roster');
  assert.equal(calls.length, 0);
  assert.match(harness.document.body.textContent, /conversation, files and jobs/);
  await click('Remove from roster', 1);
  assert.deepEqual(calls, [['/api/steward/remove', { agent_id: target.agent_id, removal_token: 'reviewed' }]]);
  assert.equal(reloads, 1);
  assert.match(harness.document.body.textContent, /Roster changed/);
  assert.ok(harness.document.querySelector('#steward-remove button.ui-btn-primary').disabled);
});

test('removal handles a bound choice and a never-started saved profile by their matching keys', async (t) => {
  const calls = [];
  const { click } = await roster(t, async (url, init) => {
    calls.push(JSON.parse(init.body));
    return Response.json({ removed: true });
  }, { alternatives: [
    { ...target, id: 'a', removal_token: 'both' },
    { name: 'Backup', id: 'b', removal_token: 'profile' },
  ] });
  await click('Remove from roster');
  await click('Remove from roster', 2);
  await click('Remove from roster', 1);
  await click('Remove from roster', 2);
  assert.deepEqual(calls, [
    { agent_id: target.agent_id, id: 'a', removal_token: 'both' },
    { id: 'b', removal_token: 'profile' },
  ]);
});

test('a slow Start blocks only that row and a failure leaves the roster usable', async t => {
  let finish;
  const pending = new Promise(resolve => { finish = resolve; });
  let calls = 0;
  const { click, container, harness } = await roster(t, () => { calls++; return pending; }, {
    active: { ...active, online: false }, alternatives: [{ ...target, online: false }],
  });
  const [first, second] = container.querySelectorAll('.st-switch-person');
  await click('Start', 1);
  assert.match(second.textContent, /Starting…/);
  assert.equal(first.querySelector('button').disabled, false);
  assert.equal(second.querySelector('button').disabled, true);
  await click('Refresh');
  assert.equal(calls, 1);
  await harness.act(async () => {
    finish(Response.json({ message: 'Cannot resume' }, { status: 409 }));
    await new Promise(resolve => setImmediate(resolve));
  });
  assert.match(second.textContent, /Cannot resume/);
  assert.equal(second.querySelector('button').disabled, false);
});

test('the fresh roster wins over a stale dashboard snapshot after switch or removal', async t => {
  const harness = await createPreactHarness(t);
  const { stewardPeople } = await harness.importDashboardModule('js/steward-switch-model.js');
  const stale = [{ ...active, seat: 'active' }, { ...target, seat: 'standby' }];
  const current = { ...target, seat: 'active' };
  const data = { active: target, agents: { agt_1: active, agt_2: target }, roster: [current, { ...active, seat: 'standby' }] };
  assert.deepEqual(stewardPeople(data, stale).alternatives.map(a => a.name), ['Stewie']);
  assert.deepEqual(stewardPeople({ ...data, roster: [current] }, stale).alternatives, []);
});

test('Start and check posts the started agent ID and waits without holding the other rows', async t => {
  const calls = [];
  const { click, container } = await roster(t, async (url, init) => {
    calls.push([url, JSON.parse(init.body)]);
    return Response.json(url.endsWith('/start') ? target : { state: 'waiting' });
  }, { compact: true, checks: {}, alternatives: [{ ...target, online: false }] });
  await click('Start and check');
  assert.deepEqual(calls, [
    ['/api/steward/start', { agent_id: target.agent_id }],
    ['/api/steward/check', { agent_id: target.agent_id }],
  ]);
  assert.equal(container.querySelector('[role=alert]'), null);
});

test('the offline assignment receipt stops suggesting Start after the selected agent comes online', async t => {
  const { click, container, refresh } = await roster(t, async (_, init) => Response.json(init.method === 'POST'
    ? { ...target, offline: true }
    : { previous: active, agent_id: target.agent_id, offline: true, review_token: 'offline' }),
  { alternatives: [{ ...target, online: false }] });
  await click('Make current');
  await click('Make current', 1);
  await refresh({ ...target, online: false });
  assert.match(container.textContent, /Start Astra when you want a reply/);
  await refresh(target);
  assert.doesNotMatch(container.textContent, /Start Astra when you want a reply/);
});

test('a failed Start belongs only to the current identity at the time of the request', async t => {
  const { click, container, refresh } = await roster(t, async () => Response.json({ message: 'First failed' }, { status: 409 }),
    { active: { ...active, online: false }, alternatives: [] });
  await click('Start');
  assert.match(container.textContent, /First failed/);
  await refresh(target);
  assert.doesNotMatch(container.textContent, /First failed/);
});

test('running standby can be made current without a provider request, after explicit review', async t => {
  const calls = [];
  const { click, container, harness } = await roster(t, async (url, init = {}) => {
    calls.push([url, init.body && JSON.parse(init.body)]);
    return Response.json({ previous: active, agent_id: target.agent_id, online: true, manual: true, review_token: 'running' });
  }, { checks: {}, alternatives: [{ ...target, created_at: '2026-03-08T12:34:56Z' }] });
  const row = container.querySelectorAll('.st-switch-person')[1];
  assert.equal(row.querySelector('button').textContent.trim(), 'Make current');
  assert.match(row.textContent, /Check readiness/);
  assert.match(row.textContent, /Created · .*2026/);
  assert.equal(row.querySelector('time').getAttribute('datetime'), '2026-03-08T12:34:56.000Z');
  await click('Make current');
  assert.match(harness.document.body.textContent, /without a confirmed reply/);
  assert.equal(calls.length, 1);
  await click('Switch to Astra');
  assert.deepEqual(calls, [
    ['/api/steward/handover?agent=agt_2&manual=true', undefined],
    ['/api/steward/switch', { agent: 'agt_2', manual: true, review_token: 'running' }],
  ]);
});

test('an expired check stays optional in Settings', async t => {
  const { container } = await roster(t, assert.fail, { checks: { agt_2: { state: 'expired' } } });
  const row = container.querySelectorAll('.st-switch-person')[1];
  assert.match(row.textContent, /make this agent current now or check again/);
  assert.equal(row.querySelector('button').disabled, false);
});

test('a running assignment cannot confirm a stopped or unsupported preview', async t => {
  const { click, harness } = await roster(t, async () => Response.json({
    previous: active, agent_id: target.agent_id, offline: true, review_token: 'stopped',
  }), { checks: {} });
  await click('Make current');
  assert.match(harness.document.body.textContent, /Review again/);
});

test('roster shortens bound names only and keeps full names and distinct IDs available', async t => {
  const { harness, container, refresh } = await roster(t, assert.fail);
  const { stewardPeople } = await harness.importDashboardModule('js/steward-switch-model.js');
  const current = { ...active, name: 'Stewie-c9a6bc94' };
  const saved = { id: 's1', name: 'Plan-12345678' };
  const model = stewardPeople({ active: current, alternatives: [saved],
    agents: { [target.agent_id]: { ...target, name: 'Stewie-AABBCCDD' } },
  }, [{ ...target, seat: 'standby' }]);
  assert.equal(model.active.name, 'Stewie');
  assert.equal(model.alternatives[0].name, saved.name);
  assert.equal(model.alternatives[1].name, 'Stewie');
  assert.equal(model.alternatives[1].agent_id, target.agent_id);
  assert.equal(model.alternatives[1].fullName, 'Stewie-AABBCCDD');
  await refresh(model.active);
  const row = container.querySelector('.st-switch-person');
  assert.equal(row.querySelector('strong').textContent, 'Stewie');
  assert.equal(row.querySelector('details').hasAttribute('open'), false);
  assert.equal(row.querySelector('details code').textContent, current.name);
  assert.match(row.textContent, /agt_1/);
});

test('a same-name transfer identifies the incoming agent in the review and receipt', async t => {
  const next = { ...target, name: active.name, online: false };
  const { click, container, harness, refresh } = await roster(t, async (_, init) => Response.json(init.method === 'POST'
    ? { ...next, offline: true }
    : { previous: active, agent_id: next.agent_id, offline: true, review_token: 'offline' }),
  { alternatives: [next] });
  await click('Make current');
  assert.match(harness.document.body.textContent, /Incoming agent · agt_2/);
  await click('Make current', 1);
  await refresh(next);
  assert.match(container.textContent, /Current agent · agt_2/);
});
