import test from 'node:test';
import assert from 'node:assert/strict';
import { contextualCommands } from '../dashboard/js/palette-context.js';
import { rankCommands } from '../dashboard/js/palette-score.js';

const agents = ['other', 'shop', 'shop', 'qa'].map((group, i) => ({
  agent_id: 'agt_12345678' + i, title: 'lead', groups: [group],
}));
function build(context) {
  const commands = [{ label: 'Waiting', chatContext: context },
    ...agents.map(({ agent_id, groups }) => ({
      label: 'DM lead', names: ['lead', groups[0] + ' lead'], prefix: 'dm', agentTarget: agent_id, lead: true,
    })),
    { label: 'DM leader', names: ['leader'], prefix: 'dm', agentTarget: 'longer', lead: true },
    ...agents.map(({ agent_id }) => ({ label: 'Resume agent: lead', agentTarget: agent_id, hint: 'restart', keywords: 'resume' })),
    { label: 'Message group: other', groupTarget: 'other' },
    { label: 'Message group: shop', groupTarget: 'shop' },
    { label: 'Message group: shop@peer', groupTarget: 'shop', node: 'peer' }];
  return contextualCommands(commands, { agents });
}

test('thread, channel, group and global agents rank by identity across verbs', () => {
  const rows = build({ channel: 'ch_room', group: 'shop', members: [{ id: agents[2].agent_id }], writers: [{ id: agents[3].agent_id }] });
  const targets = (q) => rankCommands(rows, q).map((cmd) => cmd.agentTarget);
  const order = [3, 2, 1, 0].map((i) => agents[i].agent_id);
  assert.deepEqual(targets('resume'), order);
  assert.deepEqual(targets('dm lead').slice(0, 4), order);
  assert.deepEqual(targets('lead').slice(0, 2), [order[0], order[1]]);
  assert.equal(rankCommands(rows, 'lead')[0].label, 'DM lead');
  assert.equal(rankCommands(rows, 'message group')[0].groupTarget, 'shop');
  assert.equal(rankCommands(rows, 'other lead')[0].agentTarget, agents[0].agent_id);
  assert.equal(rankCommands(rows, 'resume other')[0].agentTarget, agents[0].agent_id);
  assert.equal(rankCommands(rows, 'resume')[1].hint.startsWith('shop · agt_123456782'), true);
});

test('direct message outranks the group and leaving chat drops its context', () => {
  const rows = build({ direct: agents[3].agent_id, members: [], writers: [], group: 'shop' });
  assert.equal(rows[1].agentTarget, agents[3].agent_id);
  assert.equal(rankCommands(rows, 'resume')[0].agentTarget, agents[3].agent_id);
  assert.equal(rankCommands(build(null), 'resume')[0].agentTarget, agents[0].agent_id);
});

test('lead in #tclaude puts an online local lead2, offline lead and their actions above five outside leads', () => {
  const people = ['bork', 'counterslop', 'dungeonslop', 'handyman', 'starslop', 'tclaude', 'tclaude'].map((group, i) => ({
    agent_id: 'agt_0000000' + i, title: i === 6 ? 'lead2' : 'lead', groups: [group], online: i === 6,
  }));
  const rows = contextualCommands([
    { label: 'Waiting', chatContext: { channel: 'ch_room', group: 'tclaude', members: [{ id: people[5].agent_id }] } },
    ...people.map(({ agent_id, title, groups }) => ({ label: 'DM ' + title, names: [title, groups[0] + ' ' + title],
      prefix: 'dm', agentTarget: agent_id, ids: [agent_id], lead: true })),
    ...people.flatMap(({ agent_id, title, online }) => (online ? ['Focus window', 'Hide window', 'Stop agent'] : ['Resume agent', 'Retire agent'])
      .map((verb) => ({ label: verb + ': ' + title, agentTarget: agent_id, hint: verb, keywords: verb }))),
  ], { agents: people });
  const result = rankCommands(rows, 'lead');
  assert.deepEqual(result.slice(0, 2).map((cmd) => cmd.label), ['DM lead2', 'DM lead']);
  assert.ok(result.slice(0, 7).every((cmd) => cmd.priority));
  assert.equal(result[7].label, 'DM lead');
  assert.equal(rankCommands(rows, 'bork lead')[0].agentTarget, people[0].agent_id);
  assert.equal(rankCommands(rows, 'resume lead')[0].agentTarget, people[5].agent_id);
  assert.equal(rankCommands(rows, people[1].agent_id)[0].agentTarget, people[1].agent_id);
});
