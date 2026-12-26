import test from 'node:test';
import assert from 'node:assert/strict';
import { assertAbsent } from './assertions.mjs';
import { createPreactHarness } from './preact-harness.mjs';

// The shared type-to-filter dropdown (filter-combobox.js). It has to stay
// usable over hundreds of values: ranked like the Ctrl-K palette, cut at a cap
// with the true count, grouped by kind and group, and never a flat list.

function catalogue(count) {
  const groups = ['crew', 'infra', 'web'];
  return Array.from({ length: count }, (_, i) => ({
    key: `${i % 2 ? 'drawing_board' : 'process_template'}:item-${i}`,
    label: `${i % 5 === 0 ? 'Release' : 'Roadmap'} ${i}`,
    kind: i % 2 ? 'drawing_board' : 'process_template',
    group: i % 7 === 0 ? '' : groups[i % groups.length],
  }));
}

async function mountCombobox(harness, props) {
  const { FilterCombobox } = await harness.importDashboardModule('js/filter-combobox.js');
  const changes = [];
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  // The value is held the way a caller holds it, so a choice re-renders.
  function Holder() {
    const [value, setValue] = harness.hooks.useState(props.value);
    return harness.html`<${FilterCombobox} ...${props} value=${value}
      onChange=${(next) => { changes.push(next); setValue(next); }} />`;
  }
  const mounted = await harness.mount(harness.html`<${Holder} />`, host);
  return { host, mounted, changes, input: host.querySelector('input[role="combobox"]') };
}

test('query prefixes narrow by kind and group, and ranking follows the palette', async (t) => {
  const harness = await createPreactHarness(t);
  const { filterComboItems, parseComboQuery } = await harness.importDashboardModule('js/filter-combobox.js');
  assert.deepEqual(parseComboQuery('drawing_board:rel group:infra x', ['drawing_board']), { kind: 'drawing_board', group: 'infra', text: 'rel x' });
  assert.deepEqual(parseComboQuery('nokind:rel', ['drawing_board']), { kind: '', group: '', text: 'nokind:rel' },
    'a prefix that names no kind is searched as typed');

  const items = catalogue(60);
  const drawingBoards = filterComboItems(items, 'drawing_board:release');
  assert.ok(drawingBoards.length > 0);
  assert.ok(drawingBoards.every((item) => item.kind === 'drawing_board' && /Release/.test(item.label)));
  assert.ok(filterComboItems(items, 'group:infra').every((item) => item.group === 'infra'));
  const ranked = filterComboItems([{ key: 'a', label: 'Unrelease' }, { key: 'b', label: 'Release notes' }], 'release');
  assert.deepEqual(ranked.map((item) => item.key), ['b', 'a'], 'a prefix hit outranks a mid-word one');
});

test('a long catalogue opens to a group summary and cuts results at the cap', async (t) => {
  const harness = await createPreactHarness(t);
  const { host, input } = await mountCombobox(harness, {
    items: catalogue(300), value: [], cap: 8, kindLabels: { drawing_board: 'Drawing boards', process_template: 'Process templates' },
  });
  assertAbsent(host.querySelector('[role="listbox"]'), 'closed until focused');
  await harness.act(() => harness.fireEvent(input, 'focus'));
  assert.equal(input.getAttribute('aria-expanded'), 'true');
  assert.equal(host.querySelectorAll('[role="option"]').length, 0, 'nothing typed: a summary, not rows');
  assert.ok(host.querySelectorAll('.filter-combobox-group-sum').length <= 5);
  assert.match(host.querySelector('.filter-combobox-tip').textContent, /300/);

  await harness.act(() => harness.fireEvent(host.querySelector('.filter-combobox-group-sum[data-group="crew"]'), 'mousedown'));
  assert.equal(input.value, 'group:crew ', 'a group in the summary narrows the search to it');

  await harness.input(input, 'roadmap');
  const options = host.querySelectorAll('[role="option"]');
  assert.equal(options.length, 8, 'at most cap rows render');
  assert.match(host.querySelector('.filter-combobox-foot').textContent, /Showing 8 of \d+ matches\. Refine your search/);
  const kinds = [...host.querySelectorAll('.filter-combobox-kind')].map((node) => node.textContent);
  assert.deepEqual([...new Set(kinds)], kinds, 'each kind heads one section');
  assert.ok(kinds.every((kind) => ['Drawing boards', 'Process templates'].includes(kind)));
});

test('the keyboard moves, picks, toggles and completes; a disabled row is not choosable', async (t) => {
  const harness = await createPreactHarness(t);
  const items = [
    { key: 'drawing_board:plan', label: 'Plan', kind: 'drawing_board' },
    { key: 'drawing_board:planning', label: 'Planning', kind: 'drawing_board' },
    { key: 'drawing_board:locked', label: 'Planet', kind: 'drawing_board', disabled: true, reason: 'locked by the operator' },
  ];
  const { host, input, changes } = await mountCombobox(harness, { items, value: [] });
  await harness.act(() => harness.fireEvent(input, 'focus'));
  await harness.input(input, 'plan');
  assert.equal(input.getAttribute('aria-activedescendant'), host.querySelector('[role="option"]').id);
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'ArrowDown' }));
  assert.equal(host.querySelector('.highlighted').dataset.key, 'drawing_board:planning');
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'Tab' }));
  assert.equal(input.value, 'Planning', 'Tab completes to the highlighted row');
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'Enter' }));
  assert.deepEqual(changes.at(-1), ['drawing_board:planning']);
  assert.equal(input.value, '', 'choosing clears the search');

  const disabled = host.querySelector('[data-key="drawing_board:locked"]');
  assert.equal(disabled.getAttribute('aria-disabled'), 'true');
  assert.match(disabled.textContent, /locked by the operator/);
  await harness.act(() => harness.fireEvent(disabled, 'mousedown'));
  assert.equal(changes.length, 1, 'a disabled row changes nothing');

  await harness.act(() => harness.fireEvent(host.querySelector('[data-key="drawing_board:planning"]'), 'mousedown'));
  assert.deepEqual(changes.at(-1), [], 'choosing a chosen row again removes it');
});

test('single-select and the opt-in free-text commit', async (t) => {
  const harness = await createPreactHarness(t);
  const items = [{ key: 'alpha', label: 'alpha' }, { key: 'beta', label: 'beta' }];
  let opened = await mountCombobox(harness, { items, value: '', multi: false });
  await harness.act(() => harness.fireEvent(opened.input, 'focus'));
  await harness.act(() => harness.fireEvent(opened.host.querySelector('[data-key="beta"]'), 'mousedown'));
  assert.deepEqual(opened.changes, ['beta']);
  assertAbsent(opened.host.querySelector('[role="listbox"]'), 'a single pick closes the list');
  await harness.input(opened.input, 'gamma');
  await harness.act(() => harness.fireEvent(opened.input, 'keydown', { key: 'Enter' }));
  assert.deepEqual(opened.changes, ['beta'], 'no free text unless opted in');
  await opened.mounted.unmount();

  opened = await mountCombobox(harness, { items, value: ['alpha'], freeText: (text) => (text.startsWith('g') ? text : '') });
  await harness.act(() => harness.fireEvent(opened.input, 'focus'));
  await harness.input(opened.input, 'gamma');
  assert.match(opened.host.querySelector('.filter-combobox-empty').textContent, /Enter.*adds “gamma”/);
  await harness.act(() => harness.fireEvent(opened.input, 'keydown', { key: 'Enter' }));
  assert.deepEqual(opened.changes.at(-1), ['alpha', 'gamma']);
  await harness.input(opened.input, 'zeta');
  assert.doesNotMatch(opened.host.querySelector('.filter-combobox-empty').textContent, /adds/,
    'a value the hook refuses is not promised');
  await harness.act(() => harness.fireEvent(opened.input, 'keydown', { key: 'Enter' }));
  assert.equal(opened.changes.length, 1, 'the free-text hook may refuse a value');
});

test('Enter only adds: an exact entry wins, a literal one is taken as typed, a chosen row stays', async (t) => {
  const harness = await createPreactHarness(t);
  const items = [
    { key: 'drawing_board:planning', label: 'Planning', kind: 'drawing_board' },
    { key: 'drawing_board:roadmap', label: 'Roadmap', kind: 'drawing_board' },
  ];
  const { input, changes } = await mountCombobox(harness, {
    items, value: ['drawing_board:roadmap'], freeText: (text) => text, literal: (text) => /^[a-z_]+:\S+$/.test(text),
  });
  await harness.act(() => harness.fireEvent(input, 'focus'));
  await harness.input(input, 'roadmap');
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'Enter' }));
  assert.equal(changes.length, 0, 'Enter on a chosen value does not take it away');
  await harness.input(input, 'roadm');
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'Enter' }));
  assert.equal(changes.length, 0, 'nor does Enter on a highlighted row that is already chosen');

  await harness.input(input, 'drawing_board:plan');
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'Enter' }));
  assert.deepEqual(changes.at(-1), ['drawing_board:roadmap', 'drawing_board:plan'],
    'a whole kind:id the catalogue lacks is added as typed, not as the fuzzy match drawing_board:planning');

  await harness.input(input, 'plan');
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'Enter' }));
  assert.deepEqual(changes.at(-1), ['drawing_board:roadmap', 'drawing_board:plan', 'drawing_board:planning'], 'otherwise the highlighted row');
});

test('the keyboard walks the rows in the order they show, section by section', async (t) => {
  const harness = await createPreactHarness(t);
  // Ranked a, b, c, d; shown in sections crew (a, c) then web (b, d).
  const items = [
    { key: 'a', label: 'a', group: 'crew' }, { key: 'b', label: 'b', group: 'web' },
    { key: 'c', label: 'c', group: 'crew' }, { key: 'd', label: 'd', group: 'web' },
  ];
  const { host, input } = await mountCombobox(harness, { items, value: '', multi: false, alwaysOpen: true });
  const shown = [...host.querySelectorAll('[role="option"]')].map((row) => row.dataset.key);
  assert.deepEqual(shown, ['a', 'c', 'b', 'd']);
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'ArrowDown' }));
  assert.equal(host.querySelector('.highlighted').dataset.key, 'c', '↓ goes to the row below, not the next-ranked one');
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'Escape' }));
  assert.ok(host.querySelector('[role="listbox"]'), 'an always-open list leaves Escape to its dialog');
});

test('Enter on a label two rows share takes the highlighted one', async (t) => {
  const harness = await createPreactHarness(t);
  const items = [{ key: 'agt_1', label: 'reviewer' }, { key: 'agt_2', label: 'reviewer' }];
  const { input, changes } = await mountCombobox(harness, { items, value: '', multi: false, alwaysOpen: true });
  await harness.input(input, 'reviewer');
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'ArrowDown' }));
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'Enter' }));
  assert.deepEqual(changes, ['agt_2']);
});

test('commitOnBlur keeps what was typed when the box is left', async (t) => {
  const harness = await createPreactHarness(t);
  const items = [{ key: 'alpha', label: 'Alpha' }, { key: 'beta', label: 'Beta' }];
  let opened = await mountCombobox(harness, { items, value: [], freeText: (text) => text, commitOnBlur: true });
  await harness.act(() => harness.fireEvent(opened.input, 'focus'));
  await harness.input(opened.input, 'beta');
  await harness.act(() => harness.fireEvent(opened.input, 'blur'));
  assert.deepEqual(opened.changes.at(-1), ['beta'], 'a typed row is taken by its key');
  await harness.act(() => harness.fireEvent(opened.input, 'focus'));
  await harness.input(opened.input, 'gamma');
  await harness.act(() => harness.fireEvent(opened.input, 'blur'));
  assert.deepEqual(opened.changes.at(-1), ['beta', 'gamma'], 'free text is taken as typed');
  assert.equal(opened.input.value, '', 'the box empties once it commits');
  await harness.act(() => harness.fireEvent(opened.input, 'focus'));
  await harness.input(opened.input, 'alp');
  await harness.act(() => harness.fireEvent(opened.input, 'blur'));
  assert.deepEqual(opened.changes.at(-1), ['beta', 'gamma'], 'a fragment of a row is a search, not a value');
  assert.equal(opened.input.value, 'alp', 'the fragment stays in the box');
  await harness.act(() => harness.fireEvent(opened.input, 'keydown', { key: 'Escape' }));
  assert.equal(opened.input.value, '', 'Escape backs out of what was typed');
  await harness.act(() => harness.fireEvent(opened.input, 'blur'));
  assert.equal(opened.changes.length, 2, 'so leaving the box then adds nothing');
  await opened.mounted.unmount();

  opened = await mountCombobox(harness, { items, value: [], freeText: (text) => text });
  await harness.input(opened.input, 'gamma');
  await harness.act(() => harness.fireEvent(opened.input, 'blur'));
  assert.deepEqual(opened.changes, [], 'without commitOnBlur, leaving the box commits nothing');
  await opened.mounted.unmount();
});

test('leaving a list in the flow waits for the end of the press, so that nothing moves under it', async (t) => {
  const harness = await createPreactHarness(t);
  const { mounted, input, changes } = await mountCombobox(harness, { items: catalogue(3), value: [], commitOnBlur: true, freeText: (text) => text });
  const opened = () => input.getAttribute('aria-expanded');
  const press = (what) => harness.act(() => harness.document.dispatchEvent(new harness.window.Event(what)));
  const type = async (text) => {
    await harness.act(() => harness.fireEvent(input, 'focus'));
    await harness.act(() => { input.value = text; harness.fireEvent(input, 'input'); });
  };
  await type('mine');
  await press('mousedown');
  await harness.act(() => harness.fireEvent(input, 'blur'));
  assert.equal(opened(), 'true', 'the button below is still where it was pressed');
  assert.equal(input.value, 'mine');
  assert.deepEqual(changes, []);
  await press('mouseup');
  assert.equal(opened(), 'false');
  assert.deepEqual(changes, [['mine']], 'and what was typed is there before the click');
  // The keyboard leaves it at once.
  await type('yours');
  await harness.act(() => harness.fireEvent(input, 'blur'));
  assert.equal(opened(), 'false');
  assert.deepEqual(changes.at(-1), ['mine', 'yours']);
  await mounted.unmount();
});

test('a tap beside the open list keeps its place too: the box is left after the finger is up', async (t) => {
  const harness = await createPreactHarness(t);
  const { mounted, input } = await mountCombobox(harness, { items: catalogue(3), value: [] });
  const send = (what) => harness.act(() => harness.document.dispatchEvent(new harness.window.Event(what)));
  await harness.act(() => harness.fireEvent(input, 'focus'));
  for (const what of ['pointerdown', 'pointerup', 'mousedown']) await send(what); // a browser's order for a tap
  await harness.act(() => harness.fireEvent(input, 'blur'));
  assert.equal(input.getAttribute('aria-expanded'), 'true');
  await send('mouseup');
  assert.equal(input.getAttribute('aria-expanded'), 'false');
  await mounted.unmount();
});
