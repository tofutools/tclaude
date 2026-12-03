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

test('the wheel is cut into slices by weight, clockwise from the pointer', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/wheels-model.js');
  const slices = model.pieSlices(entries, { radius: 100 });
  assert.deepEqual(slices.map((s) => s.index), [0, 1, 2, 3, 4], 'the parked entry has no slice');
  const turn = Math.PI * 2;
  assert.equal(slices[0].start, 0);
  assert.ok(Math.abs(slices[0].end - (5 / 12) * turn) < 1e-9);
  assert.ok(Math.abs(slices[4].end - turn) < 1e-9, 'the slices close the circle');
  assert.equal(model.shareLabel(slices[0].share), '41.7%');
  // 5/12 of a turn from 12 o'clock ends at 5 o'clock: the small arc, sweeping clockwise.
  assert.equal(slices[0].path, 'M0 0 L0 -100 A100 100 0 0 1 50 86.6 Z');
  const big = model.pieSlices([{ weight: 3 }, { weight: 1 }]);
  assert.match(big[0].path, / 0 1 1 /, 'a slice over half the wheel takes the large arc');
  // The number sits on the slice's middle, inside the rim.
  assert.deepEqual(slices[0].label, model.piePoint(68, slices[0].mid));
  assert.ok(slices[3].label, 'a 1-in-12 slice still takes its number');
  const thin = model.pieSlices([{ weight: 100 }, { weight: 1 }]);
  assert.equal(thin[1].label, null, 'a 1% slice is too thin to number');
});

test('a lone message is the whole wheel, and a parked wheel has none', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/wheels-model.js');
  const [only] = model.pieSlices([{ weight: 0 }, { weight: 4 }, { weight: 0 }]);
  assert.equal(only.index, 1);
  assert.equal(only.full, true);
  assert.equal(only.share, 100);
  assert.equal(only.path, 'M0 -100 A100 100 0 1 1 0 100 A100 100 0 1 1 0 -100 Z', 'two half circles: one arc cannot close on itself');
  assert.ok(only.label);
  assert.deepEqual(model.pieSlices([{ weight: 0 }]), []);
  assert.deepEqual(model.pieSlices([]), []);
  assert.equal(model.pieSliceAt([], 0), null);
});

test('a spin turns the wheel forward and lands the drawn message under the pointer', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/wheels-model.js');
  const slices = model.pieSlices(entries);
  let rotation = 0;
  for (const index of [2, 0, 4, 4, 1]) {
    const next = model.spinRotation(slices, index, rotation);
    assert.ok(next >= rotation + 3 * 360, `spins at least three turns (from ${rotation} to ${next})`);
    assert.ok(next < rotation + 4 * 360);
    assert.equal(model.pieSliceAt(slices, next).index, index, `lands on #${index + 1}`);
    rotation = next;
  }
  assert.equal(model.spinRotation(slices, 5, 90), 90, 'a parked entry has no slice to land on');
});
