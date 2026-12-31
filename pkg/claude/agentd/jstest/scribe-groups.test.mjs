import test from 'node:test';
import assert from 'node:assert/strict';
import { scribeGroupVisible } from '../dashboard/js/scribe-groups.js';

test('ordinary groups are always visible', () => {
  assert.equal(scribeGroupVisible({ scribe: false, online: 0 }), true);
});

test('a scribe group with an online member is always visible', () => {
  assert.equal(scribeGroupVisible({ scribe: true, online: 1 }), true);
  assert.equal(scribeGroupVisible({ scribe: true, online: 2 }, { scribe: false }), true);
});

test('an offline scribe group follows the opt-in preference', () => {
  assert.equal(scribeGroupVisible({ scribe: true, online: 0 }), false);
  assert.equal(scribeGroupVisible({ scribe: true, online: 0 }, { scribe: true }), true);
});

test('offline stewards have their own setting, including on a fused node', () => {
  const steward = { name: 'steward', scribe: true, online: 0 };
  const peer = { ...steward, name: 'steward@forge', fleet_node: { name: 'forge' } };
  const scribe = { name: 'process-scribe', scribe: true, online: 0 };
  for (const options of [{}, { scribe: true }, { steward: true }, { scribe: true, steward: true }]) {
    assert.equal(scribeGroupVisible(steward, options), !!options.steward);
    assert.equal(scribeGroupVisible(peer, options), !!options.steward);
    assert.equal(scribeGroupVisible(scribe, options), !!options.scribe);
  }
  assert.equal(scribeGroupVisible({ ...steward, online: 1 }), true);
  assert.equal(scribeGroupVisible({ ...steward, scribe: false }), true, 'an ordinary group with the same name');
});
