// js/chat-tab-order.js: the order of the groups and channels in the chat's list.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const ORDER = 'tclaude.dash.groupOrder';
const main = (group) => ({ id: `ch_${group}`, kind: 'main', group, name: group });
const topic = (group, name) => ({ id: `ch_${name}`, kind: 'topic', group, name });
const memory = (kept = {}) => ({ kept, getItem: (key) => kept[key] ?? null, setItem(key, value) { kept[key] = String(value); }, mergeItem(key, patch) { this.setItem(key, JSON.stringify({ ...JSON.parse(kept[key] || '{}'), ...patch })); } });
const groups = [{ name: 'a' }, { name: 'quiet' }, { name: 'b' }, { name: 'b1', parent: 'b' }, { name: 'b2', parent: 'b' }, { name: 'c' }];
const channels = [main('a'), topic('a', 'one'), topic('a', 'two'), topic('a', 'three'), main('b'), main('b1'), main('b2'), main('c'), topic('gone', 'x')];

async function list(t, prefs = memory(), has = channels) {
  const harness = await createPreactHarness(t);
  const { createFolds, groupNodes, treeRows } = await harness.importDashboardModule('js/chat-tab-tree.js');
  const { dropFor } = await harness.importDashboardModule('js/chat-tab-order.js');
  let redrawn = 0;
  const folds = createFolds({ prefs, Channel: null, redraw: () => { redrawn += 1; } });
  const roots = () => { const now = groupNodes({ channels: has, groups, prefs }); folds.shows({ channels: has, groups }, groups); return now; };
  roots();
  const rows = () => roots().flatMap((root) => treeRows(root, { isOpen: () => true }));
  const names = () => rows().map(({ node, channel }) => channel?.name || node.group).join(' ');
  const press = (of, key) => { folds.moves(of).find((item) => item.key === key).run(); return names(); };
  return { folds, prefs, roots, rows, names, press, dropFor, redrawn: () => redrawn };
}

test('a group moves with all that is in it, in one order with the Groups tab', async (t) => {
  const { press, prefs, names, redrawn, folds } = await list(t);
  assert.equal(names(), 'a one three two b b1 b2 c gone x');
  assert.equal(press({ group: 'c' }, 'up'), 'a one three two c b b1 b2 gone x');
  assert.deepEqual(JSON.parse(prefs.kept[ORDER]), ['a', 'quiet', 'c', 'b', 'b1', 'b2'], 'one without a row keeps its place');
  assert.equal(redrawn(), 1);
  assert.equal(press({ channel: main('b2') }, 'up'), 'a one three two c b b2 b1 gone x', 'a main channel is its group');
  prefs.setItem(ORDER, '["b","a"]');
  assert.match(names(), /^b /, 'and the other way round');
  assert.deepEqual(folds.moves({ group: 'gone' }), [], 'what is no group of the Groups tab has no place in it');
});

test('switched off the order is the chat’s own, from what is there, and on again that of the Groups tab', async (t) => {
  const { folds, press, prefs, names, roots } = await list(t, memory({ [ORDER]: '["c","b","a"]' }));
  folds.setSynced(false, roots());
  assert.match(names(), /^c b b1 b2 a/);
  assert.match(press({ group: 'a' }, 'up'), /^c a one three two b/);
  assert.equal(prefs.kept[ORDER], '["c","b","a"]');
  folds.setSynced(true, roots());
  assert.match(names(), /^c b b1 b2 a/);
});

test('channels move within their group, and one that is new stands last', async (t) => {
  const { press, prefs, folds } = await list(t);
  assert.match(press({ channel: topic('a', 'two') }, 'up'), /^a one two three/);
  assert.equal(prefs.kept[ORDER], undefined, 'the Groups tab has none of it');
  assert.deepEqual(folds.moves({ channel: topic('a', 'one') }).map(({ key, disabled }) => [key, disabled]), [['up', true], ['down', false]]);
  const later = await list(t, prefs, [...channels, topic('a', 'about')]);
  assert.match(later.names(), /^a one two three about b/);
});

test('what is dragged lands before or after another one beside it, and nowhere else', async (t) => {
  const { rows, roots, dropFor } = await list(t);
  const all = rows();
  const row = (name) => all.find(({ node, channel }) => (channel?.name || node.group) === name);
  const over = (what, on, upper) => { const to = dropFor(row(what), row(on), all, roots(), () => upper); return to && [to.anchor, to.before, to.key]; };
  assert.deepEqual(over('a', 'b1', false), ['b', false, 'group b2'], 'after all of it, over any of its rows');
  assert.equal(over('a', 'b', true), null, 'there it stands already');
  assert.deepEqual(over('c', 'two', true), ['a', true, 'group a']);
  assert.deepEqual(over('b2', 'b1', true), ['b1', true, 'group b1']);
  for (const on of ['b', 'a', 'c']) assert.equal(over('b1', on, true), null, 'not out of its group');
  assert.equal(over('b', 'b1', true), null);
  assert.deepEqual(over('two', 'one', true), ['ch_one', true, 'ch_one']);
  for (const on of ['a', 'b', 'x']) assert.equal(over('two', on, true), null, 'nor a channel');
  assert.equal(over('x', 'a', true), null);
});

test('a group that is renamed keeps its place and its channels’ order', async (t) => {
  const { migrateGroupRenamePrefs } = await (await createPreactHarness(t)).importDashboardModule('js/group-rename-prefs.js');
  const kept = memory({ 'tclaude.dash.chat.groupOrder': '["b","a"]', 'tclaude.dash.chat.channelOrder': '{"a":["ch_two"],"b":[]}' });
  migrateGroupRenamePrefs('a', 'z', { ...kept, removeItem: (key) => { delete kept.kept[key]; } });
  assert.deepEqual([JSON.parse(kept.kept['tclaude.dash.chat.groupOrder']), JSON.parse(kept.kept['tclaude.dash.chat.channelOrder'])], [['b', 'z'], { b: [], z: ['ch_two'] }]);
});
