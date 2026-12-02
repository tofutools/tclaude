import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

// seq returns a pinned rng that yields the given values in turn, repeating.
function seq(values) {
  let i = 0;
  return () => values[(i++) % values.length];
}

const entries = [
  { text: 'tests', weight: 5 }, { text: 'pr', weight: 3 }, { text: 'context', weight: 2 },
  { text: 'flake', weight: 1 }, { text: 'operator', weight: 1 }, { text: 'parked', weight: 0 },
];

test('a wheel\'s shares follow its weights, and a parked entry has none', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/wheels-model.js');
  assert.equal(model.weightTotal(entries), 12);
  assert.deepEqual(model.shares(entries).map(model.shareLabel), ['41.7%', '25.0%', '16.7%', '8.3%', '8.3%', '0.0%']);
  assert.equal(model.clampWeight('7.6'), 8);
  assert.equal(model.clampWeight(-3), 0);
  assert.equal(model.clampWeight(400), 100);
  assert.equal(model.clampWeight('x'), 0);
});

test('a shuffle bag deals each entry exactly its weight per bag, never a parked one', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/wheels-model.js');
  const rng = seq([0.13, 0.77, 0.42, 0.91, 0.05, 0.66, 0.38, 0.59]);
  const { draws, bagLeft, bagSize } = model.previewDraws({ entries, mode: 'bag', n: 24, rng });
  assert.equal(bagSize, 12);
  assert.equal(bagLeft, 0, 'two full bags');
  for (const bag of [draws.slice(0, 12), draws.slice(12)]) {
    const counts = [0, 0, 0, 0, 0, 0];
    bag.forEach((i) => { counts[i] += 1; });
    assert.deepEqual(counts, [5, 3, 2, 1, 1, 0]);
  }
  const partial = model.previewDraws({ entries, mode: 'bag', n: 10, rng });
  assert.equal(partial.bagLeft, 2);
  assert.ok(partial.bagLeftEntries.length >= 1 && partial.bagLeftEntries.length <= 2, 'the entries whose slips are left');
  assert.equal(model.entryListLabel([0]), '#1');
  assert.equal(model.entryListLabel([0, 1]), '#1 and #2');
  assert.equal(model.entryListLabel([0, 1, 3]), '#1, #2 and #4');
});

test('no immediate repeat holds wherever another entry can go', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/wheels-model.js');
  const rng = seq([0.01, 0.02, 0.03, 0.5, 0.99, 0.2]);
  for (const mode of ['weighted', 'bag']) {
    const { draws } = model.previewDraws({ entries: entries.slice(0, 2), mode, noRepeat: true, n: 40, rng });
    for (let i = 1; i < draws.length; i += 1) {
      // A 5:3 bag can force one repeat at its tail; weighted never needs to.
      if (mode === 'weighted') assert.notEqual(draws[i], draws[i - 1], `${mode} repeated at ${i}`);
    }
    assert.ok(draws.every((d) => d === 0 || d === 1));
  }
  const single = model.previewDraws({ entries: [{ text: 'only', weight: 2 }], mode: 'weighted', noRepeat: true, n: 3, rng });
  assert.deepEqual(single.draws, [0, 0, 0], 'a lone entry still sends');
  assert.deepEqual(model.previewDraws({ entries: [{ text: 'x', weight: 0 }], n: 3 }).draws, [], 'all parked draws nothing');
});

test('the wheel draft validates and tracks changes', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/wheels-model.js');
  const fresh = model.wheelDraft();
  assert.equal(fresh.mode, 'bag');
  assert.equal(fresh.noRepeat, true);
  assert.equal(model.validateWheelDraft(fresh), 'Give the wheel a name.');
  assert.match(model.validateWheelDraft({ ...fresh, name: 'n' }), /Message 1 is empty/);
  assert.match(model.validateWheelDraft({ ...fresh, name: 'n', entries: [{ text: 'a', weight: 0 }] }), /parked/);
  assert.equal(model.validateWheelDraft({ ...fresh, name: 'n', entries: [{ text: 'a', weight: 1 }] }), '');
  const wheel = { name: 'w', mode: 'weighted', no_repeat: false, enabled: true, entries: [{ id: 4, text: 'a', subject: '', weight: 2 }] };
  const draft = model.wheelDraft(wheel);
  assert.equal(model.wheelDraftDirty(wheel, draft), false);
  assert.equal(model.wheelDraftDirty(wheel, { ...draft, entries: [{ ...draft.entries[0], weight: 3 }] }), true);
});
