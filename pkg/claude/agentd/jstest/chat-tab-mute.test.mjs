// js/chat-tab-mute.js: what the operator muted, until when, and the form for it.
import { readFile } from 'node:fs/promises';
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const load = async (t, file = 'mute') => (await createPreactHarness(t)).importDashboardModule(`js/chat-tab-${file}.js`);

const at = (day, hour, minute = 0) => new Date(2026, 11, day, hour, minute);
const channel = (more = {}) => ({ id: 'ch_1', group: 'web', name: 'web', kind: 'main', address: 'ch:web/main', version: 2, ...more });

test('until when is said with the day, unless it is today', async (t) => {
  const mute = await load(t);
  const now = at(26, 22).getTime();
  assert.match(mute.untilText({ until: at(26, 23, 30).toISOString() }, now), /^until \d/);
  assert.match(mute.untilText({ until: at(27, 8).toISOString() }, now), /^until tomorrow /);
  assert.match(mute.untilText({ until: new Date(2027, 0, 5, 8).toISOString() }, now), /2027/);
  assert.equal(mute.untilText({}, now), 'until you unmute it');
  assert.equal(mute.tomorrowAt8(at(31, 23).getTime()), new Date(2027, 0, 1, 8).toISOString());
  assert.equal(mute.muteText({ from: 'group', group: 'shop' }), 'Muted with shop until you unmute it');
});

test('the menu offers the form, and Unmute for what the mute is from', async (t) => {
  const mute = await load(t);
  const taken = [];
  const actions = { mute: true, unmute: (target) => taken.push(target) };
  const items = (of) => mute.muteItems({ channel: of, actions, onMute: () => {} });
  assert.deepEqual(items(channel()).map(({ label }) => label), ['Mute…']);
  assert.equal(items(channel({ version: 0 })).length, 1, 'a channel nobody has written in');
  assert.deepEqual(items({ id: 'dm:agt_1', kind: 'direct', address: 'dm:agt_1', version: 0 }), [], 'a direct message without a post has no channel');
  assert.deepEqual(items(channel({ along: 'private' })), []);
  items(channel({ mute: { from: 'channel' } }))[0].run();
  const [un] = items(channel({ mute: { from: 'group', group: 'shop' } }));
  assert.equal(un.label, 'Unmute shop');
  un.run();
  assert.deepEqual(taken, [{ kind: 'channel', id: 'ch_1', name: 'web' }, { kind: 'group', id: 'shop', name: 'All of shop' }]);
});

test('the form mutes the channel or its group, and names the group that has it muted', async (t) => {
  const mute = await load(t);
  const of = (what, mutes) => mute.targetsOf(what, mutes).map(({ kind, id, mute: has }) => [kind, id, !!has]);
  assert.deepEqual(of({ channel: channel() }), [['channel', 'ch_1', false], ['group', 'web', false]]);
  assert.deepEqual(of({ channel: channel({ mute: { from: 'group', group: 'shop' } }) }, { groups: [{ group: 'shop' }], threads: [] }), [['channel', 'ch_1', false], ['group', 'shop', true]]);
  assert.deepEqual(of({ thread: 'po_1' }, { groups: [], threads: [{ thread: 'po_1' }] }), [['thread', 'po_1', true]]);
  assert.deepEqual(of({ group: 'shop' }), [['group', 'shop', false]]);
});

test('a group has the longest mute of its own and of those above it', async (t) => {
  const { groupNodes } = await load(t, 'tree');
  const channels = [channel({ id: 'ch_a', group: 'a', name: 'a' }), channel({ id: 'ch_b', group: 'b', name: 'b' })];
  const nodes = (groups) => groupNodes({ channels, groups: [{ name: 'a' }, { name: 'b', parent: 'a' }], mutes: { groups, threads: [] }, prefs: { getItem: () => null } });
  const soon = at(27, 8).toISOString();
  const [a] = nodes([{ group: 'a', until: soon }, { group: 'b' }]);
  assert.equal(a.mute.until, soon);
  assert.equal(a.children[0].mute.group, 'b');
  assert.equal(nodes([{ group: 'a' }, { group: 'b', until: soon }])[0].children[0].mute.group, 'a');
  assert.equal(nodes([{ group: 'b' }])[0].mute, null, 'not upwards');
});

test('after an unmute it is said when the group still mutes it', async (t) => {
  const { createChatActions } = await load(t, 'actions');
  const said = [];
  const channels = [channel({ mute: { from: 'group', group: 'web' } })];
  const actions = createChatActions({ api: { unmute: async () => {} }, state: { refresh: async () => {}, list: { peek: () => ({ channels }) } }, notify: (text) => said.push(text) });
  await actions.setMute({ kind: 'channel', id: 'ch_1', name: 'web' }, null);
  delete channels[0].mute;
  await actions.setMute({ kind: 'channel', id: 'ch_1', name: 'web' }, null);
  assert.deepEqual(said, ['web: still muted with web until you unmute it.', 'web is no longer muted.']);
  channels.splice(0, 1, channel({ id: 'ch_1', group: '@team', mute: { from: 'channel' } }), channel({ id: 'ch_2', group: '@team', mute: { from: 'group', group: 'web' } }));
  await actions.setMute({ kind: 'group', id: '@team', name: 'All of @team' }, null);
  assert.equal(said.at(-1), 'All of @team: still muted with web until you unmute it.', 'a group of this machine, whatever its name');
});

test('a written time is read as the command reads it', async (t) => {
  const { readTime } = await load(t, 'mute-time');
  const cases = JSON.parse(await readFile(new URL('../../agentwire/testdata/mute_times.json', import.meta.url), 'utf8'));
  const now = new Date(cases.now).getTime();
  for (const [words, at] of cases.times) assert.equal(readTime(words, now)?.at.getTime(), new Date(at).getTime(), words);
  for (const words of cases.not) assert.equal(readTime(words, now), null, words);
  assert.deepEqual(readTime(' 3H 45m', now).when, { for: '3h45m' });
  assert.deepEqual(readTime('16:30', now).when, { until: new Date('2026-12-31T16:30').toISOString() });
  assert.equal(readTime('9999w', now), null, 'the daemon refuses it');
  const { TZ } = process.env;
  t.after(() => { if (TZ === undefined) delete process.env.TZ; else process.env.TZ = TZ; });
  process.env.TZ = 'Europe/Stockholm';
  assert.equal(readTime('2:30', Date.parse('2027-03-28T12:00:00Z')).at.toISOString(), '2027-03-29T00:30:00.000Z', 'today has no 2:30');
});

test('the field has the cursor, says what is written means, and Enter mutes', async (t) => {
  const harness = await createPreactHarness(t);
  const { MuteDialog } = await harness.importDashboardModule('js/chat-tab-mute.js');
  const muted = [];
  await harness.mount(harness.html`<${MuteDialog} of=${{ thread: 'po_1' }} mutes=${{ groups: [], threads: [] }} actions=${{ setMute: async (...what) => { muted.push(what[1]); } }} onClose=${() => muted.push('closed')} />`);
  const field = harness.document.querySelector('[name="chat-mute-time"]');
  const means = () => harness.document.querySelector('#chat-mute-means').textContent;
  const write = (words) => harness.act(() => { field.value = words; field.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  const enter = () => harness.act(async () => { field.dispatchEvent(Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), { key: 'Enter' })); });
  await harness.act(async () => { await Promise.resolve(); });
  assert.equal(harness.document.activeElement, field);
  await write('3h45');
  assert.match(means(), /^Not understood/);
  await enter();
  assert.deepEqual(muted, []);
  await write('tomorrow 9:00');
  assert.match(means(), /^Muted until tomorrow /);
  await write('3h 45m');
  assert.match(means(), /^Muted until /);
  await enter();
  assert.deepEqual(muted, [{ for: '3h45m' }, 'closed']);
});

test('the cursor is in the field whatever stands above it, and goes back to where it was', async (t) => {
  const harness = await createPreactHarness(t);
  const { MuteDialog } = await harness.importDashboardModule('js/chat-tab-mute.js');
  const shown = harness.signals.signal(null);
  const Page = () => harness.html`<button id="from">x</button>${shown.value && harness.html`<${MuteDialog} ...${shown.value} actions=${{}} onClose=${() => { shown.value = null; }} />`}`;
  await harness.mount(harness.html`<${Page} />`);
  const settle = () => harness.act(async () => { for (let i = 0; i < 20; i += 1) await Promise.resolve(); });
  const from = harness.document.querySelector('#from');
  for (const of of [{ of: { thread: 'po_1' }, mutes: { groups: [], threads: [{ thread: 'po_1' }] } }, { of: { channel: channel() }, mutes: { groups: [], threads: [] } }]) {
    from.focus();
    await harness.act(() => { shown.value = of; });
    await settle();
    assert.equal(harness.document.activeElement.name, 'chat-mute-time');
    await harness.act(() => { shown.value = null; });
    await settle();
    assert.equal(harness.document.activeElement, from);
  }
});
