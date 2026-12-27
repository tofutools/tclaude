// js/chat-tab-search-row.js: the search in a channel, its switch and its shortcut.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';
import { holdClock, pass } from './held-clock.mjs';

// A channel's row as the Chat tab has it, with a field to write in. stored is what is remembered.
async function row(t, { item = '', stored = {}, phone = false, counts = { matched: 3, total: 72 } } = {}) {
  const harness = await createPreactHarness(t);
  const { useFilter } = await harness.importDashboardModule('js/chat-tab-filter.js');
  const { ChannelSearch, SearchButton, useSearchKey, useSearchSwitch } = await harness.importDashboardModule('js/chat-tab-search-row.js');
  const { signal } = harness.signals || await harness.importDashboardModule('vendor/signals.js').catch(() => import('@preact/signals'));
  const { h } = harness.preact;
  harness.window.HTMLElement.prototype.select ??= () => {};
  const state = { filter: signal(item), filtering: signal(false), searching: signal(false), open: signal({ channel: 'ch_a' }), setFilter: (next) => { state.filter.value = next; } };
  const prefs = { getItem: (key) => stored[key] ?? null, setItem: (key, value) => { stored[key] = value; } };
  const channel = { address: 'ch:g/a', name: 'a', version: 1 };
  function Page({ shown = true, there = true }) {
    const filter = useFilter(state, { row: useSearchSwitch(prefs, phone) });
    useSearchKey(shown, there ? () => filter.onSearch(true) : null);
    return h('section', { class: 'chat-channel-pane' }, there && h(SearchButton, { filter }), there && h(ChannelSearch, { filter, channel, counts, phone }),
      h('div', { class: 'chat-composer' }, h('textarea', {})), h('div', { class: 'chat-composer' }, h('textarea', {})));
  }
  let props = {};
  const mounted = await harness.mount(h(Page, props));
  const { container } = mounted;
  const again = (more = {}) => { props = { ...props, ...more }; return mounted.rerender(h(Page, props)); };
  const field = () => container.querySelector('.chat-channel-search input');
  const press = async (on, init) => {
    const event = Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), init);
    await harness.act(() => on.dispatchEvent(event));
    await again();
    return event.defaultPrevented;
  };
  const click = async (selector) => { await harness.act(() => container.querySelector(selector).click()); await again(); };
  const type = async (value) => { field().value = value; await harness.act(() => field().dispatchEvent(new harness.window.Event('input', { bubbles: true }))); };
  return { harness, state, stored, container, field, press, click, type, again, find: (on) => press(on, { key: 'f', code: 'KeyF', ctrlKey: true }) };
}

test('the switch shows the row and puts it away, each layout remembers its own, and the words go with it', async (t) => {
  const { state, stored, container, field, click, again } = await row(t);
  assert.ok(field(), 'on at the computer');
  assert.equal(container.querySelector('.chat-search-count').textContent, '');
  state.filter.value = 'q=menu&open=1';
  await again();
  await click('.chat-search-button');
  assert.equal(field(), null);
  assert.equal(state.filter.value, 'open=1', 'nothing is hidden by a search that is not seen');
  assert.deepEqual(stored, { 'tclaude.dash.chat.search': 'off' });
  await click('.chat-search-button');
  assert.ok(field());
  assert.equal(stored['tclaude.dash.chat.search'], 'on');
});

test('off at first on the phone, and an address with words shows the row without remembering that', async (t) => {
  const { state, stored, container, field, click, again } = await row(t, { phone: true });
  assert.equal(field(), null);
  state.filter.value = 'q=menu';
  await again();
  assert.equal(field().value, 'menu');
  assert.equal(container.querySelector('.chat-search-count').textContent, '3 of 72');
  assert.deepEqual(stored, {});
  await click('.chat-search-empty');
  assert.equal(state.filter.value, '');
  assert.ok(field(), 'it stays under the hand');
  await click('.chat-search-button');
  assert.equal(field(), null);
  await click('.chat-search-button');
  assert.deepEqual(stored, { 'tclaude.dash.chat.search.phone': 'on' });
});

test('the number at the filter is without the words, and its Clear leaves them', async (t) => {
  const { state, container, click } = await row(t, { item: 'q=menu&open=1&files=1' });
  assert.match(container.querySelector('.chat-filter-button').textContent, /· 2$/);
  assert.ok(container.querySelector('.chat-filter'), 'files is not remembered, so the menus stay');
  assert.equal(container.querySelector('.chat-filter input'), null);
  await click('.chat-filter-clear');
  assert.equal(state.filter.value, 'q=menu');
  assert.equal(container.querySelector('.chat-filter-clear'), null);
});

test('Ctrl+F goes to the field, a second one is the browser’s, and Escape leads back', async (t) => {
  const { harness, state, container, field, press, find, type } = await row(t);
  const writing = container.querySelector('textarea');
  writing.focus();
  assert.equal(await find(writing), true);
  assert.equal(harness.document.activeElement, field());
  assert.equal(await find(field()), false, 'the second press is not taken');
  await type('menu');
  await press(field(), { key: 'Enter' });
  assert.equal(state.filter.value, 'q=menu');
  await press(field(), { key: 'Escape' });
  assert.equal(state.filter.value, '');
  assert.equal(field().value, '');
  assert.equal(harness.document.activeElement, field());
  assert.equal(await press(field(), { key: 'Escape' }), true, 'it closes no thread');
  assert.equal(harness.document.activeElement, writing);
});

test('Ctrl+F switches the row on, and is the browser’s where there is no channel or tab', async (t) => {
  const { harness, stored, field, find, again } = await row(t, { stored: { 'tclaude.dash.chat.search': 'off' } });
  await again({ there: false });
  assert.equal(await find(harness.document.body), false);
  await again({ there: true, shown: false });
  assert.equal(await find(harness.document.body), false);
  await again({ shown: true });
  assert.equal(field(), null);
  assert.equal(await find(harness.document.body), true);
  assert.equal(harness.document.activeElement, field());
  assert.equal(stored['tclaude.dash.chat.search'], 'on');
});

test('words that were typed just now do not bring back a row that was put away', async (t) => {
  holdClock(t);
  const { state, field, click, type, again } = await row(t);
  await type('menu');
  await click('.chat-search-button');
  await pass(350);
  await again();
  assert.equal(field(), null);
  assert.equal(state.filter.value, '');
  await click('.chat-search-button');
  assert.equal(field().value, '');
});

test('Escape leads back to where one was writing, whatever had the focus since', async (t) => {
  const { harness, container, field, press, find, click, type } = await row(t);
  const own = container.querySelectorAll('textarea')[1];
  own.focus();
  await find(own);
  await type('menu');
  container.querySelector('.chat-search-empty').focus();
  await click('.chat-search-empty');
  assert.equal(harness.document.activeElement, field());
  await press(field(), { key: 'Escape' });
  assert.equal(harness.document.activeElement, own, 'the answer in the thread, not the channel');
});
