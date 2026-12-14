// group-automations-model.js -- which automations belong to a group, and to
// each of its members, for the Groups tab's Automations section and its ⏱
// chips. Pure, so the section, the chips and their tests share one answer.
//
// The scoping is the data's own (no new scoping):
//   - a cron job targets one agent (conv, in a group or none) or a whole
//     group (fan-out);
//   - a standing order targets one agent, a group (optionally a role in it,
//     plus extra groups it was attached to), or everything (global);
//   - a trigger rule is group- or global-scoped; none targets an agent;
//   - a wheel of context is linked to a group, or owned by an agent (its
//     memory); a wheel linked nowhere is in the Automations tab only.
// Global standing orders and triggers are listed in every group, labelled
// global, and never counted on a chip: they are not this group's.

import { formatJobInterval } from './jobs-format.js';

export const AUTOMATION_KINDS = Object.freeze(['cron', 'standing-order', 'trigger', 'wheel']);

function sameGroup(group, name, id) {
  if (!group) return false;
  if (name && name === group.name) return true;
  const gid = Number(group.id ?? group.group_id);
  return !!id && Number.isFinite(gid) && Number(id) === gid;
}

// memberKeys maps each key a job may name a member by (agent id or conv id)
// to that member's own key (memberAgentKey) and label, so a job naming only
// a conv counts on the member's chip like one naming its agent.
function memberKeys(group) {
  const agents = new Map();
  for (const m of group?.members || []) {
    const label = m.title || m.name || m.label || m.agent_id || m.conv_id || '';
    const own = memberAgentKey(m);
    if (m.agent_id) agents.set(`a:${m.agent_id}`, { key: own, label });
    if (m.conv_id) agents.set(`c:${m.conv_id}`, { key: own, label });
  }
  return agents;
}

// cronAgent is the agent key a member-targeted cron job addresses ('' for a
// group fan-out).
export function cronAgent(job) {
  if (job?.target_kind === 'group') return '';
  if (job?.target_agent) return `a:${job.target_agent}`;
  return job?.target_conv ? `c:${job.target_conv}` : '';
}

export function orderAgent(order) {
  const t = order?.target || {};
  if (t.kind !== 'conv') return '';
  if (t.agent) return `a:${t.agent}`;
  return t.conv ? `c:${t.conv}` : '';
}

// memberAgentKey is the key a member row's automations are counted under.
export function memberAgentKey(member) {
  if (member?.agent_id) return `a:${member.agent_id}`;
  return member?.conv_id ? `c:${member.conv_id}` : '';
}

// wheelMark ends a row's When with 🎡 when its message is drawn from a
// wheel of context.
const wheelMark = (when, drawn) => (drawn ? `${when}${when ? ' · ' : ''}🎡` : when);

function cronWhen(job) {
  const drawn = job.action_kind !== 'spawn' && !!job.body_wheel_id;
  if (job.cron_expr) return wheelMark(job.cron_desc || job.cron_expr, drawn);
  const every = formatJobInterval(Number(job.interval_seconds) || 0);
  return wheelMark(every ? `every ${every}` : '', drawn);
}

function orderWhen(order) {
  return order.trigger?.label || order.trigger?.event || '';
}

function triggerWhen(rule) {
  const drawn = (rule.actions || []).some((action) => action.type === 'message' && action.message?.wheel_id);
  return wheelMark(`${rule.source || ''}${rule.author_is_agent === true ? ' · agent PRs' : ''}`, drawn);
}

// triggerState is the trigger's compact state as the old Triggers fold
// showed it: armed, cooldown or off.
export function triggerState(rule, now = Date.now()) {
  if (!rule.enabled) return 'off';
  const finished = rule.firings?.[0]?.finished_at;
  const cooldown = Number(rule.cooldown_seconds || 0) * 1000;
  if (finished && cooldown && new Date(finished).getTime() + cooldown > now) return 'cooldown';
  return 'armed';
}

// groupAutomationRows are the automations shown in group's section:
// { kind, id, item, name, agentKey, agentLabel, when, last, next, enabled,
//   global, heavy }. agentKey is the member a row addresses ('' for the whole
// group or a global row); heavy marks the rows whose editor is more than a
// few fields (spawn crons, trigger rules, conditional standing orders).
export function groupAutomationRows(group, { crons = [], orders = [], triggers = [], wheels = [] } = {}) {
  if (!group) return [];
  const members = memberKeys(group);
  const labelOf = (key) => members.get(key)?.label || '';
  const ownKey = (key) => members.get(key)?.key || '';
  const rows = [];
  for (const job of crons) {
    // A job addressed to one agent need not belong to a group (group_id 0):
    // it is here when it addresses one of the members.
    const agentKey = cronAgent(job);
    if (!sameGroup(group, job.group_name, job.group_id) && !(agentKey && members.has(agentKey))) continue;
    rows.push({
      kind: 'cron', id: job.id, item: job, name: job.name || `cron #${job.id}`,
      agentKey: ownKey(agentKey), agentLabel: agentKey ? (labelOf(agentKey) || job.target_label || '') : '',
      when: cronWhen(job), last: job.last_run_at || '', lastStatus: job.last_run_status || '',
      // A disabled job keeps a computed due time; it is not due.
      next: job.enabled ? (job.next_due_at || '') : '', enabled: !!job.enabled, global: false,
      heavy: job.action_kind === 'spawn',
    });
  }
  for (const order of orders) {
    const t = order.target || {};
    const agentKey = orderAgent(order);
    const global = t.kind === 'global';
    const here = global
      || (t.kind === 'group' && sameGroup(group, t.group_name, t.group_id))
      || (order.additional_groups || []).some((g) => sameGroup(group, g.group_name, g.group_id))
      || (agentKey && members.has(agentKey));
    if (!here) continue;
    rows.push({
      kind: 'standing-order', id: order.id, item: order, name: order.name || `order #${order.id}`,
      agentKey: ownKey(agentKey), agentLabel: labelOf(agentKey) || (t.role ? `role ${t.role}` : ''),
      when: orderWhen(order), last: order.last_evaluation?.at || '', lastStatus: order.last_evaluation?.outcome || '',
      next: '', enabled: !!order.enabled, global,
      heavy: !!(order.trigger?.match_regex || (order.trigger?.selectors || []).length),
    });
  }
  for (const rule of triggers) {
    const global = rule.scope === 'global';
    if (!global && !(rule.scope === 'group' && sameGroup(group, rule.group, rule.group_id))) continue;
    rows.push({
      kind: 'trigger', id: rule.id, item: rule, name: rule.name || `trigger #${rule.id}`,
      agentKey: '', agentLabel: '', when: triggerWhen(rule),
      last: rule.firings?.[0]?.finished_at || rule.firings?.[0]?.started_at || '', lastStatus: triggerState(rule),
      next: '', enabled: !!rule.enabled, global, heavy: true,
    });
  }
  for (const wheel of wheels) {
    // A wheel is here when it is linked to the group, or when a member owns
    // it (that agent's memory, under its name).
    const agentKey = wheel.owner?.agent ? `a:${wheel.owner.agent}` : '';
    const mine = agentKey && members.has(agentKey);
    if (!sameGroup(group, wheel.group?.name, wheel.group?.id) && !mine) continue;
    const users = (wheel.used_by || []).length;
    rows.push({
      kind: 'wheel', id: wheel.id, item: wheel, name: wheel.name || wheel.id,
      // The owner names the row, but a wheel addresses no one: a member's
      // chip and filter count what acts on that member.
      agentKey: '', agentLabel: mine ? (labelOf(agentKey) || wheel.owner.title || '') : '',
      when: `${(wheel.entries || []).length} messages · ${users ? `used by ${users}` : 'unused'}`,
      last: '', lastStatus: '', next: '', enabled: !!wheel.enabled, global: false, heavy: true, locked: !!wheel.locked,
    });
  }
  return rows;
}

// automationCounts is what the ⏱ chips show: the group's own rows (not
// global ones) and, per member key, the rows that address that member;
// pausedByAgent counts those of them that are disabled, which the chip marks.
export function automationCounts(rows) {
  const byAgent = new Map();
  const pausedByAgent = new Map();
  let group = 0;
  for (const row of rows) {
    // A wheel sends nothing by itself: the chips count what acts.
    if (row.global || row.kind === 'wheel') continue;
    group++;
    if (!row.agentKey) continue;
    byAgent.set(row.agentKey, (byAgent.get(row.agentKey) || 0) + 1);
    if (!row.enabled) pausedByAgent.set(row.agentKey, (pausedByAgent.get(row.agentKey) || 0) + 1);
  }
  return { group, byAgent, pausedByAgent };
}

export function automationsSummary(rows) {
  const n = (kind) => rows.filter((r) => r.kind === kind).length;
  return [
    n('cron') && `${n('cron')} cron`,
    n('standing-order') && `${n('standing-order')} standing`,
    n('trigger') && `${n('trigger')} trigger${n('trigger') === 1 ? '' : 's'}`,
    n('wheel') && `${n('wheel')} wheel${n('wheel') === 1 ? '' : 's'}`,
  ].filter(Boolean).join(' · ');
}
