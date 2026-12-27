// js/chat-tab-tree.js: the groups in the chat's list as a tree, and what is folded in it.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const main = (group, posts = 0, named = 0) => ({ id: `ch_${group}`, kind: 'main', group, name: group, unread: { posts, named } });
const topic = (group, name, posts = 0, named = 0) => ({ id: `ch_${group}_${name}`, kind: 'topic', group, name, unread: { posts, named } });
const memory = (kept = {}) => ({ kept, getItem: (key) => kept[key] ?? null, setItem(key, value) { kept[key] = String(value); this.told?.(key, String(value)); }, mergeItem(key, patch) { this.setItem(key, JSON.stringify({ ...JSON.parse(kept[key] || '{}'), ...patch })); }, syncItem(key, value) { kept[key] = value; }, watch(fn) { this.told = fn; return () => { this.told = null; }; } });
const OPEN = 'tclaude.dash.group.';
const SUB = 'tclaude.dash.groups.fused.subgroups.';

const groups = [{ name: 'shop', members: [{}] }, { name: 'api', parent: 'shop' }, { name: 'old', archived: true }, { name: 'left', parent: 'old' }, { name: 'empty' }, { name: 'db', parent: 'api' }];
const channels = [main('left'), main('db', 2, 1), topic('api', 'keys', 1, 1), main('api'), main('shop', 5, 2), topic('shop', 'plan'), topic('gone', 'x')];

async function load(t) {
  const harness = await createPreactHarness(t);
  return { harness, ...await harness.importDashboardModule('js/chat-tab-tree.js') };
}
const shape = (nodes) => nodes.map((node) => [node.group, ...(node.children.length ? [shape(node.children)] : [])]);
const names = (rows) => rows.map(({ depth, node, channel, hidden }) => `${'-'.repeat(depth)}${channel?.name || node.group}${hidden?.posts ? ` ${hidden.posts}/${hidden.named}` : ''}`);

test('groups stand as in the Groups tab, and only where there is a channel to see', async (t) => {
  const { groupNodes } = await load(t);
  assert.deepEqual(shape(groupNodes({ channels, groups, prefs: memory() })), [['shop', [['api', [['db']]]]], ['old', [['left']]], ['gone']], 'an archived parent has a row, an empty group none');
  const ordered = memory({ 'tclaude.dash.groupOrder': '["old","shop"]' });
  assert.deepEqual(shape(groupNodes({ channels, groups, prefs: ordered })).map(([name]) => name), ['old', 'shop', 'gone']);
  const loop = [{ name: 'shop', parent: 'api' }, { name: 'api', parent: 'shop' }];
  assert.equal(groupNodes({ channels: [main('shop'), main('api')], groups: loop, prefs: memory() }).length, 1, 'a circle ends');
});

test('a folded row says what is new under it, and the open channel stays in sight', async (t) => {
  const { groupNodes, treeRows } = await load(t);
  const [shop] = groupNodes({ channels, groups, prefs: memory() });
  const rows = (open, current) => names(treeRows(shop, { isOpen: ({ group }) => open.includes(group), current }));
  assert.deepEqual(rows([]), ['shop 3/2'], 'its own is not in the sum');
  assert.deepEqual(rows(['shop']), ['shop', '-plan', '-api 3/2']);
  assert.deepEqual(rows(['shop', 'api']), ['shop', '-plan', '-api', '--keys', '--db']);
  assert.deepEqual(rows([], 'ch_db'), ['shop 1/1', '-db'], 'what the open one has is said on its own row');
  assert.deepEqual(rows(['shop'], 'ch_api_keys'), ['shop', '-plan', '-api 2/1', '--keys']);
});

test('folding is the Groups tab’s, or the chat’s own from what is folded then', async (t) => {
  const { createFolds, groupNodes } = await load(t);
  const prefs = memory({ [`${OPEN}shop`]: '1' });
  let redrawn = 0;
  const folds = createFolds({ prefs, Channel: null, redraw: () => { redrawn += 1; } });
  const roots = groupNodes({ channels, groups, prefs });
  const [shop, old, gone] = roots;
  assert.equal(folds.isOpen(shop), false, 'open there, but its subgroups are folded');
  assert.equal(folds.isOpen(old), false);
  folds.setOpen(shop, true);
  assert.deepEqual([folds.isOpen(shop), prefs.kept[`${SUB}shop`], redrawn], [true, '1', 1]);
  folds.setSynced(false, roots);
  assert.equal(folds.isOpen(shop), true, 'as it was');
  folds.setOpen(shop, false);
  folds.setOpen(gone, true);
  assert.deepEqual([folds.isOpen(shop), folds.isOpen(gone), prefs.kept[`${OPEN}shop`], redrawn], [false, true, '1', 1], 'the Groups tab keeps its own');
  let read = 0;
  prefs.refreshAll = async (matches) => { await null; read += 1; prefs.kept[`${OPEN}shop`] = '0'; return matches(`${OPEN}shop`); };
  folds.setSynced(true, roots);
  assert.equal(folds.isOpen(shop), true);
  await new Promise((done) => { setTimeout(done); });
  assert.deepEqual([read, folds.isOpen(shop)], [1, false], 'and what another page folded meanwhile is read');
});

test('pages of the same browser fold together', async (t) => {
  const { createFolds, groupNodes } = await load(t);
  const pages = [];
  class Channel {
    constructor() { pages.push(this); }
    postMessage(data) { for (const page of pages) if (page !== this) page.onmessage({ data }); }
    close() { pages.splice(pages.indexOf(this), 1); }
  }
  const doc = new EventTarget();
  const make = () => { const prefs = memory(); const page = { prefs, drawn: 0 }; page.folds = createFolds({ prefs, doc, Channel, redraw: () => { page.drawn += 1; } }); page.stop = page.folds.start(); return page; };
  const [one, two] = [make(), make()];
  const [shop] = groupNodes({ channels, groups, prefs: one.prefs });
  one.folds.setOpen(shop, true);
  assert.equal(two.folds.isOpen(shop), true);
  assert.ok(two.drawn > 0, 'and its Groups tab is drawn again');
  one.prefs.setItem('tclaude.dash.group.offline.shop', '1');
  assert.equal(two.prefs.getItem('tclaude.dash.group.offline.shop'), null, 'nothing else goes over');
  two.folds.setSynced(false, [shop]);
  assert.equal(one.folds.synced(), false);
  one.prefs.setItem(`${OPEN}shop`, '0');
  assert.equal(two.prefs.getItem(`${OPEN}shop`), '1', 'off: each Groups tab is by itself');
  one.stop();
  two.stop();
  assert.equal(pages.length, 0);
});

test('left and right fold, unfold and go through the tree', async (t) => {
  const { harness } = await load(t);
  const { ChannelList } = await harness.importDashboardModule('js/chat-tab-list.js');
  const { createFolds } = await harness.importDashboardModule('js/chat-tab-tree.js');
  const prefs = memory();
  const folds = createFolds({ prefs, Channel: null, redraw: () => {} });
  const { container: root, unmount } = await harness.mount(harness.html`<${ChannelList} list=${{ phase: 'ready', channels }} current="" waiting=${0} online=${new Set()} hrefOf=${(id) => id} onOpen=${() => {}} snapshot=${{ groups, agents: [] }} folds=${folds} prefs=${prefs} />`);
  const rows = () => [...root.querySelectorAll('[role="treeitem"]')];
  const text = () => rows().map((row) => `${row.getAttribute('aria-level')} ${row.querySelector('.chat-channel-name').textContent} ${row.getAttribute('aria-expanded')}`);
  const press = async (name) => { await harness.act(() => harness.window.document.activeElement.dispatchEvent(Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), { key: name }))); return harness.window.document.activeElement.querySelector('.chat-channel-name').textContent; };
  assert.deepEqual(text(), ['1 shop false', '1 old false', '1 gone false']);
  assert.match(rows()[0].getAttribute('aria-label'), /new posts, 4 new for you, 2 in what is folded here/);
  rows()[0].focus();
  await press('ArrowRight');
  assert.deepEqual(text(), ['1 shop true', '2 plan null', '2 api false', '1 old false', '1 gone false']);
  assert.equal(await press('ArrowRight'), 'plan');
  assert.equal(await press('ArrowDown'), 'api');
  assert.equal(await press('ArrowLeft'), 'shop', 'from a folded one to the one above it in the tree');
  await press('ArrowLeft');
  assert.equal(rows().length, 3);
  await unmount();
});

test('only groups with somebody online', async (t) => {
  const { createFolds, groupNodes, withSomebody, ONLINE } = await load(t);
  const on = { members: [{ online: false }, { online: true }] };
  const off = { members: [{ online: false }] };
  const all = [{ name: 'a', ...on }, { name: 'b', ...off }, { name: 'c', ...off }, { name: 'c1', parent: 'c', ...on }, { name: 'c2', parent: 'c', ...off }, { name: 'd', ...off }, { name: 'd1', parent: 'd', ...off }, { name: 'e', ...on }];
  const rooms = (news = {}) => all.map(({ name }) => main(name, ...(news[name] || [])));
  const prefs = memory();
  const kept = (news, current) => { const { roots, away } = withSomebody(groupNodes({ channels: rooms(news), groups: all, prefs }), current); return [shape(roots), away]; };
  assert.deepEqual(kept(), [[['a'], ['c', [['c1']]], ['e']], ['b', 'c2', 'd']], 'with the groups above it; what goes with its subgroups counts once');
  assert.deepEqual(kept({ b: [1, 0], d1: [2, 1] })[0].map(([name]) => name), ['a', 'b', 'c', 'd', 'e'], 'with something new');
  assert.deepEqual(kept({}, 'ch_d1')[1], ['b', 'c2'], 'with an open channel');
  const folds = createFolds({ prefs, Channel: null, redraw() {} });
  const show = () => folds.shows({ channels: rooms(), groups: all }, all, '');
  const up = () => folds.moves({ group: 'e' })[0].run();
  const order = () => groupNodes({ channels: rooms(), groups: all, prefs }).map(({ group }) => group);
  show();
  assert.equal(folds.onlineOnly(), false, 'off by itself');
  folds.setOnlineOnly(true);
  assert.equal(prefs.kept[ONLINE], '1');
  up();
  assert.deepEqual(order(), ['a', 'b', 'e', 'c', 'd'], 'before the one above it in the list, past the hidden one');
  folds.setOnlineOnly(false);
  up();
  assert.deepEqual(order(), ['a', 'e', 'b', 'c', 'd'], 'and by all of them while they are shown');
  assert.deepEqual(withSomebody(groupNodes({ channels: rooms().filter(({ group }) => group !== 'c1'), groups: all, prefs })).away, ['b', 'c2', 'd'], 'a subgroup counts whose channel is not in the list');
  const free = ['x', 'y'].map((name) => ({ id: `ch_${name}`, kind: 'topic', group: '', no_group: true, name }));
  folds.setOnlineOnly(true);
  folds.shows({ channels: [...rooms(), ...free], groups: all }, all, '');
  assert.equal(folds.moves({ channel: free[1] }).length, 2, 'channels in no group are moved as before');
});

test('the line at the end of the list and the button beside it are one switch', async (t) => {
  const { harness, AwayLine, createFolds, OnlineButton, useGroupTree, ONLINE } = await load(t);
  const { html } = harness;
  const groups = [{ name: 'a', members: [{ online: true }] }, { name: 'b', members: [{ online: false }] }, { name: 'c', members: [] }];
  const channels = ['a', 'b', 'c'].map((name) => main(name));
  const prefs = memory();
  const mutes = { channels: [], groups: [], threads: [] };
  const List = ({ folds, some }) => {
    const { away, trees } = useGroupTree({ channels, mutes, snapshot: { groups: some }, folds, prefs });
    return html`<${OnlineButton} folds=${folds} /><ul>${trees.map(({ key }) => html`<li>${key}</li>`)}</ul><${AwayLine} folds=${folds} away=${away} />`;
  };
  let folds;
  let container;
  let unmount;
  const open = async (some = groups) => { folds = createFolds({ prefs, Channel: null, redraw() {} }); ({ container, unmount } = await harness.mount(html`<${List} folds=${folds} some=${some} />`)); };
  const shown = () => [[...container.querySelectorAll('li')].map((row) => row.textContent).join(''), container.querySelector('.chat-online-only').getAttribute('aria-pressed'), container.querySelector('.chat-away')?.textContent];
  const ALL = ['abc', 'false', '2 with nobody online · Hide'];
  const SOME = ['a', 'true', '2 more, nobody online · Show'];
  const press = (what) => harness.act(() => container.querySelector(what).click());
  await open();
  assert.deepEqual(shown(), ALL);
  await press('.chat-away button');
  assert.deepEqual(shown(), SOME, 'Hide switches the button on');
  assert.equal(folds.moves({ group: 'a' }).length, 0, 'the menu goes by what is shown');
  await press('.chat-online-only');
  assert.deepEqual(shown(), ALL);
  assert.equal(folds.moves({ group: 'a' }).length, 2);
  await press('.chat-online-only');
  assert.deepEqual(shown(), SOME);
  await press('.chat-away button');
  assert.deepEqual(shown(), ALL, 'Show switches it off');
  assert.equal(prefs.kept[ONLINE], '0');
  await press('.chat-away button');
  await unmount();
  await open();
  assert.deepEqual(shown(), SOME, 'after a reload too');
  await unmount();
  await open(groups.map((group) => ({ ...group, members: [{ online: true }] })));
  assert.equal(shown()[2], undefined, 'no line without such a group');
  await unmount();
});
