import { openMemberPRs, prReviewState } from './pr-review-model.js';

// What the sudo editor assumes until GET /api/sudo/policy answers, or when
// another node's older daemon has no such route. The server decides either way.
export const DEFAULT_SUDO_POLICY = Object.freeze({
  max_seconds: 3600, default_seconds: 300,
  refused: Object.freeze({
    'permissions.grant': 'Refused: it hands out permissions itself, so a grant made during the window would outlive it.',
    'permissions.revoke': 'Refused: it hands out permissions itself, so a grant made during the window would outlive it.',
  }),
});

export const SUDO_DURATION_PRESETS = Object.freeze(['5m', '15m', '30m', '1h']);

const DURATION_UNITS = { h: 3600, m: 60, s: 1 };

// sudoDurationSeconds reads the Go durations the server accepts, for the
// editor's own hints. null when it is not one the editor can read.
export function sudoDurationSeconds(text) {
  const value = String(text || '').trim();
  if (!/^(\d+(\.\d+)?[hms])+$/.test(value)) return null;
  let total = 0;
  for (const [, amount, unit] of value.matchAll(/(\d+(?:\.\d+)?)([hms])/g)) total += Number(amount) * DURATION_UNITS[unit];
  return total > 0 ? total : null;
}

// sudoDurationText writes whole seconds as the shortest Go duration.
export function sudoDurationText(seconds) {
  const total = Math.max(0, Math.round(seconds));
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const rest = total % 60;
  return `${hours ? `${hours}h` : ''}${minutes ? `${minutes}m` : ''}${rest || !total ? `${rest}s` : ''}`;
}

export function sudoSecondsLeft(grant, now) {
  const at = Date.parse(grant?.expires_at || '');
  if (Number.isFinite(at)) return Math.max(0, Math.round((at - now) / 1000));
  return Math.max(0, Number(grant?.remaining_seconds) || 0);
}

// sudoGrantScope reads a snapshot row's stored scope: {} when unscoped.
export function sudoGrantScope(grant) {
  try { return JSON.parse(grant?.scope_json || '{}') || {}; } catch (_) { return {}; }
}

const SLUG_AREAS = [
  ['groups.members', 'Group members'], ['groups.settings', 'Group settings'], ['groups', 'Groups'],
  ['agents', 'Agents'], ['agent', 'Agents'], ['self', 'The agent itself'],
  ['human', 'Operator'], ['approvals', 'Operator'], ['message', 'Messaging'],
  ['node', 'Node and host'], ['host', 'Node and host'], ['jobs', 'Node and host'], ['sessions', 'Sessions'],
  ['process', 'Processes'], ['templates', 'Processes'], ['triggers', 'Processes'],
  ['sandbox', 'Sandbox'], ['sandbox-profiles', 'Sandbox'], ['config', 'Config'], ['settings', 'Config'],
];

export function slugArea(slug) {
  const text = String(slug || '');
  const match = SLUG_AREAS.find(([prefix]) => text === prefix || text.startsWith(`${prefix}.`));
  if (match) return match[1];
  const head = text.split('.')[0];
  return head.charAt(0).toUpperCase() + head.slice(1);
}

// rowsByArea orders the rows area by area, keeping each area alphabetical.
export function rowsByArea(rows) {
  const areas = new Map();
  for (const row of rows) {
    const area = slugArea(row.slug);
    if (!areas.has(area)) areas.set(area, []);
    areas.get(area).push({ ...row, area });
  }
  return [...areas.keys()].sort((left, right) => left.localeCompare(right)).flatMap((area) => areas.get(area));
}

export function snapshotAgents(snapshot) {
  const seen = new Set();
  const rows = [];
  for (const agent of [...(snapshot?.agents || []), ...(snapshot?.ungrouped || [])]) {
    const key = agent.agent_id || agent.conv_id;
    if (!key || seen.has(key)) continue;
    seen.add(key);
    const memberships = [];
    for (const group of snapshot?.groups || []) {
      const member = (group.members || []).find((item) =>
        (agent.agent_id && item.agent_id === agent.agent_id) || item.conv_id === agent.conv_id);
      if (member) memberships.push({ group: group.name, role: member.role || '', descr: member.descr || '' });
    }
    rows.push({ ...agent, memberships });
  }
  return rows.sort((left, right) => {
    if (!!left.online !== !!right.online) return left.online ? -1 : 1;
    return (left.title || '').localeCompare(right.title || '');
  });
}

export function agentCandidates(snapshot, { includeOffline = false, query = '' } = {}) {
  const needle = String(query || '').trim().toLowerCase();
  return snapshotAgents(snapshot).filter((agent) => {
    if (!includeOffline && !agent.online) return false;
    if (!needle) return true;
    return [
      agent.title, agent.agent_id, agent.conv_id,
      ...(agent.groups || []),
      ...agent.memberships.flatMap((item) => [item.group, item.role, item.descr]),
    ].some((value) => String(value || '').toLowerCase().includes(needle));
  });
}

export function senderOnline(snapshot, agentID, convID) {
  const rows = [...(snapshot?.agents || []), ...(snapshot?.ungrouped || [])];
  return agentID
    ? rows.some((agent) => agent.online && agent.agent_id === agentID)
    : rows.some((agent) => agent.online && agent.conv_id === convID);
}

export function groupMembers(snapshot, groupName) {
  return ((snapshot?.groups || []).find((group) => group.name === groupName)?.members || [])
    .map((member) => ({ ...member, key: member.agent_id || member.conv_id }));
}

// RECIPIENT_PICKS are the group message dialog's quick selectors. Each names
// the members it matches; the dialog replaces, extends (OR) or narrows (AND)
// the ticked set with it. The PR picks look only at PRs still in flight.
export const RECIPIENT_PICKS = Object.freeze([
  { key: 'online', label: 'online', title: 'Members with a live session', test: (member) => !!member.online },
  { key: 'offline', label: 'offline', title: 'Members without a live session — a message waits in their inbox', test: (member) => !member.online },
  { key: 'pr', label: 'with PR', title: 'Members with an open or draft PR', test: (member) => openMemberPRs(member).length > 0 },
  { key: 'no-pr', label: 'no PR', title: 'Members without an open or draft PR', test: (member) => openMemberPRs(member).length === 0 },
  { key: 'ci-failing', label: 'CI failing', title: 'Members with an open PR whose checks are failing',
    test: (member) => openMemberPRs(member).some((pr) => pr.checks?.state === 'failing') },
  { key: 'changes', label: 'changes requested', title: 'Members with an open PR a reviewer asked to change',
    test: (member) => openMemberPRs(member).some((pr) => prReviewState(pr.reviews) === 'changes') },
  { key: 'approved', label: 'approved', title: 'Members with an approved open PR',
    test: (member) => openMemberPRs(member).some((pr) => prReviewState(pr.reviews) === 'approved') },
]);

// combinePick applies one quick selector to the current recipients: 'add'
// unions, 'narrow' intersects, anything else replaces.
export function combinePick(members, current, pick, how = 'only') {
  const has = new Set(current.map((member) => member.key));
  return members.filter((member) => {
    if (how === 'add') return has.has(member.key) || pick.test(member);
    if (how === 'narrow') return has.has(member.key) && pick.test(member);
    return pick.test(member);
  });
}

export function groupsForPicker(snapshot, scopeGroup = '') {
  if (scopeGroup) return [scopeGroup];
  return (snapshot?.groups || []).map((group) => group.name).sort();
}

export function sudoByAgent(snapshot) {
  const out = new Map();
  for (const grant of snapshot?.sudo || []) {
    const key = grant.agent_id || grant.conv_id;
    if (!out.has(key)) out.set(key, []);
    out.get(key).push(grant);
  }
  return out;
}

// stewardAccessFor is where a live Steward's access comes from, for its
// editors, or null for every other agent. The daemon names the live Stewards,
// so an agent that merely has the name gets the ordinary editor.
export function stewardAccessFor(snapshot, conv) {
  const access = snapshot?.steward_access;
  if (!conv || !access?.convs?.includes(conv)) return null;
  return {
    config: new Set(access.config || []),
    carried: access.carried || {},
  };
}

export function permissionSeed(snapshot, descriptor) {
  if (descriptor.mode === 'sudo') return {};
  if (descriptor.mode === 'agent') {
    return { ...((snapshot?.permissions?.overrides || {})[descriptor.conv] || {}) };
  }
  if (descriptor.mode === 'group') {
    return Object.fromEntries((descriptor.grants || []).map((grant) => [permissionGrantSlug(grant), 'grant']));
  }
  return Object.fromEntries(Object.entries(descriptor.overrides || {})
    .map(([slug, override]) => [slug, permissionOverrideEffect(override)]));
}

function copyScope(scope) {
  return Object.fromEntries(Object.entries(scope || {})
    .map(([dim, values]) => [dim, [...(values || [])]]));
}

function permissionGrantSlug(grant) {
  return typeof grant === 'string' ? grant : String(grant?.slug || '');
}

function permissionOverrideEffect(override) {
  return typeof override === 'string' ? override : String(override?.effect || 'default');
}

function permissionOverrideScope(override) {
  return typeof override === 'object' && override ? override.scope : null;
}

// permissionScopeSeed is the scope half of permissionSeed: slug → {dim:
// [matchers]}. Every launcher uses the same union wire shape, so the shared
// editor can read live-agent scopes, group grant scopes, and buffered spawn or
// profile override scopes without separate UI implementations.
export function permissionScopeSeed(snapshot, descriptor) {
  let stored = {};
  if (descriptor.mode === 'sudo') return {};
  if (descriptor.mode === 'agent') {
    stored = (snapshot?.permissions?.scopes || {})[descriptor.conv] || {};
  } else if (descriptor.mode === 'group') {
    stored = descriptor.scopes || {};
  } else {
    stored = Object.fromEntries(Object.entries(descriptor.overrides || {})
      .map(([slug, override]) => [slug, permissionOverrideScope(override)])
      .filter(([, scope]) => scope && Object.keys(scope).length));
  }
  const out = {};
  for (const [slug, scope] of Object.entries(stored)) {
    out[slug] = copyScope(scope);
  }
  return out;
}

// grantRules is the rule to send for each scope in scoped. A grant that had a
// scope when the editor opened keeps its rule: a buffered one carries it, and the
// daemon keeps that of an agent's or a group's when none is sent. A new one adds to
// what the agent's groups and the defaults give. held has the slugs that the operator chose to hold back.
export function grantRules(descriptor, scoped, effectBefore, scopesBefore, held = {}) {
  const out = {};
  for (const [slug, scope] of Object.entries(scoped || {})) {
    if (!Object.keys(scope || {}).length) continue;
    const had = effectBefore(slug) === 'grant' && Object.keys(scopesBefore[slug] || {}).length > 0;
    const rule = !had ? 'adds' : descriptor.mode === 'buffer' ? descriptor.overrides?.[slug]?.rule : '';
    if (held[slug]) out[slug] = 'instead';
    else if (rule) out[slug] = rule;
  }
  return out;
}

// knowsGrantRules is whether the machine that the snapshot is from stores the rule.
// An older one doesn't, and holds each grant with a scope to that scope.
export const knowsGrantRules = (snapshot) => !!snapshot?.permissions && 'rules' in snapshot.permissions;

// unreadableScopeSlugs is the set of this agent's grants whose stored scope
// the daemon could not decode. Such a grant authorizes NOTHING at the gate, so
// the editor must say exactly that: rendering it as unscoped would be the
// widest possible misreading, and saving the row would make the misreading
// true. The daemon refuses that overwrite too — this is the half that stops an
// operator walking into it.
export function unreadableScopeSlugs(snapshot, descriptor) {
  if (descriptor.mode === 'group') return new Set(descriptor.unreadable || []);
  if (descriptor.mode !== 'agent') return new Set();
  return new Set((snapshot?.permissions?.unreadable_scopes || {})[descriptor.conv] || []);
}

// All three launch modes persist the same scope shape: immediately for agents
// and groups, or into the buffered birth-time override for spawns/profiles.
export function scopeSupported(descriptor) {
  return ['agent', 'group', 'buffer', 'sudo'].includes(descriptor?.mode);
}

// scopeDimOptions answers the picker's "what can I choose here" for ONE
// dimension, from what the daemon advertised. A dimension the daemon knows but
// has no catalogue for answers with its selectors and no values, which the
// picker renders as free text — the same thing the CLI's --scope accepts. That
// is what lets a dimension introduced by a later phase become editable with no
// change here.
export function scopeDimOptions(snapshot, dim) {
  const advertised = (snapshot?.permissions?.scope_dim_options || {})[dim] || {};
  return {
    values: [...(advertised.values || [])],
    selectors: [...(advertised.selectors || [])],
  };
}

// SCOPE_COMBOBOX_DIMS are the dimensions whose catalogue the daemon serves on
// demand (GET /api/permissions/scope-values) rather than on the snapshot.
// Every dimension is edited in the same type-to-filter box either way.
export const SCOPE_COMBOBOX_DIMS = ['resource', 'peer'];
// SCOPE_NUMBER_DIMS are the dimensions that hold one whole number, a limit, where the
// others hold matchers: how each reads beside its field, and what no number means.
export const SCOPE_NUMBER_DIMS = Object.freeze({
  max: Object.freeze({
    before: 'At most', after: 'active channels per agent',
    hint: 'Archived and deleted ones do not count. Empty: no limit for each agent; the group\u2019s own limit stays.',
  }),
});
// scopeNumberValid says whether a number dimension's values can be saved: one whole
// number from 1, or none.
export const scopeNumberValid = (values) => !values?.length || (values.length === 1 && /^[1-9]\d*$/.test(values[0]));
// scopeNumberText is how such a limit reads wherever a scope is shown, '' for another
// dimension.
export const scopeNumberText = (dim, values) => (Object.hasOwn(SCOPE_NUMBER_DIMS, dim) ? `at most ${values.join(', ')}` : '');
// badScopeNumbers are the slugs whose limit cannot be saved as it is.
export const badScopeNumbers = (scopes, slugs) => slugs.filter((slug) => Object.keys(SCOPE_NUMBER_DIMS).some((dim) => !scopeNumberValid(scopes[slug]?.[dim])));

// SCOPE_CHIPS_SHOWN is how many matcher chips a dimension shows before the
// rest collapse into "+N more", which opens a searchable list of them.
export const SCOPE_CHIPS_SHOWN = 6;


// RESOURCE_KIND_LABELS heads the resource picker's sections.
export const RESOURCE_KIND_LABELS = { drawing_board: 'Drawing boards', process_template: 'Process templates', peer: 'Linked nodes' };

// scopeCatalogueKey is the matcher a served catalogue entry stands for: its
// value when the daemon gives one (peer=, stored as <instance id>[/<group>]),
// and kind:id otherwise (resource=).
function scopeCatalogueKey(entry) {
  return entry.value || `${entry.kind}:${entry.id}`;
}

// scopeComboItems is a dimension's catalogue as FilterCombobox items: the
// resource catalogue's entries ({kind, id, title, groups}) keyed by the
// kind:id a resource= matcher names, or a snapshot dimension's values and
// @selectors keyed by themselves.
export function scopeComboItems(dim, options, catalogue) {
  if (catalogue) {
    return catalogue.map((entry) => ({
      key: scopeCatalogueKey(entry), label: entry.title || entry.id, hint: scopeCatalogueKey(entry),
      kind: entry.kind, group: entry.node || (entry.groups || []).join(', '), keywords: entry.id,
    }));
  }
  return [...(options?.values || []), ...(options?.selectors || [])].map((value) => ({ key: value, label: value }));
}

// scopeValueLabel is how one matcher reads in a chip: a resource the
// catalogue knows by its title, anything else as stored.
export function scopeCatalogueIndex(catalogue) {
  return catalogue ? new Map(catalogue.map((entry) => [scopeCatalogueKey(entry), entry])) : null;
}

// scopeValueLabel takes the index scopeCatalogueIndex built, so a sheet of
// hundreds of chips over thousands of resources is a lookup per chip.
export function scopeValueLabel(value, index) {
  if (!index) return { kind: '', text: value };
  const entry = index.get(value);
  if (entry?.kind === 'peer') return { kind: '', text: entry.title || entry.id };
  return entry ? { kind: entry.kind === 'process_template' ? 'template' : entry.kind === 'drawing_board' ? 'drawing board' : entry.kind, text: entry.title || entry.id } : { kind: '', text: value };
}

const SCOPE_COUNT_NOUNS = { group: ['group', 'groups'], resource: ['resource', 'resources'] };

// scopeCountText says what a scope narrows to in counts, never names:
// "3 groups and 41 resources". A hint about an umbrella's reach has to stay
// one line however many resources the grant names.
export function scopeCountText(scope) {
  const parts = scopeChips(scope).map(({ dim, values, number }) => {
    if (number) return number;
    const [one, many] = SCOPE_COUNT_NOUNS[dim] || [`${dim} value`, `${dim} values`];
    return `${values.length} ${values.length === 1 ? one : many}`;
  });
  if (parts.length <= 1) return parts.join('');
  return `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`;
}

// umbrellaCover is the umbrella that covers a row the operator left at
// Default: the nearest slug up its umbrella chain (served per slug by the
// registry, so resources.write → resources.read → drawing-boards.read is never
// re-derived here) that is granted in this editor or held from a source.
// null when nothing covers it, or the row itself is decided: a Deny of the
// row wins over its umbrella, and a Grant needs no hint.
//
// row.effect is the STORED effect. In the sudo editor effectOf reads the sudo
// picks instead, and a stored Deny still stops the chain there unless that
// very slug is picked: sudo wins over a deny of its own slug only.
//
// An umbrella's global default is not a source: the resolver's umbrella step
// reads explicit, group, role and owner grants, never config defaults.
export function umbrellaCover(row, rowsBySlug, effectOf, scopeOf) {
  const denied = (slug) => effectOf(slug) === 'deny'
    || (rowsBySlug.get(slug)?.effect === 'deny' && effectOf(slug) !== 'grant');
  if (effectOf(row.slug) !== 'default' || denied(row.slug)) return null;
  const seen = new Set([row.slug]);
  for (let slug = row.umbrella; slug && !seen.has(slug); slug = rowsBySlug.get(slug)?.umbrella) {
    seen.add(slug);
    const umbrella = rowsBySlug.get(slug);
    if (!umbrella) return null;
    // A deny of a step in the chain stops the chain there, as the resolver does.
    if (denied(slug)) return null;
    if (effectOf(slug) === 'grant') return { slug, scope: scopeOf(slug), sources: [] };
    const sources = umbrella.granted ? umbrella.sources.filter((source) => source !== 'global default') : [];
    if (sources.length) return { slug, scope: null, sources };
  }
  return null;
}

// scopeChips flattens a scope into the row's read-at-a-glance chips, in the
// same dimension order the daemon's provenance line uses so the editor and
// `permissions ls` never disagree about what a grant says.
// scopeDimRows lists the dimensions the drawer must offer: the ones the slug
// declares, PLUS any the stored scope already carries. The second half is not
// decoration — a dimension a slug stopped declaring (a registry change under a
// live grant) would otherwise be visible in the chips, uneditable in the
// drawer, and rejected by the daemon on every save, leaving the operator with
// a dialog they cannot save and no way to fix it from the dashboard.
export function scopeDimRows(row, scope) {
  const declared = [...(row?.scope_dims || [])];
  const stored = Object.keys(scope || {}).filter((dim) => !declared.includes(dim)).sort();
  return [
    ...declared.map((dim) => ({ dim, declared: true })),
    ...stored.map((dim) => ({ dim, declared: false })),
  ];
}

export function scopeChips(scope) {
  return Object.entries(scope || {})
    .filter(([, values]) => (values || []).length)
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([dim, values]) => ({ dim, values: [...values], number: scopeNumberText(dim, values), label: scopeNumberText(dim, values) || `${dim}=${values.join(', ')}` }));
}

function membershipGroups(snapshot, descriptor) {
  if (descriptor.mode === 'agent' || descriptor.mode === 'sudo') {
    const agent = (snapshot?.agents || []).find((item) => item.conv_id === descriptor.conv);
    const groups = new Set(agent?.groups || []);
    for (const group of snapshot?.groups || []) {
      if ((group.members || []).some((member) =>
        (agent?.agent_id && member.agent_id === agent.agent_id) || member.conv_id === descriptor.conv)) {
        groups.add(group.name);
      }
    }
    return [...groups];
  }
  if (descriptor.mode === 'buffer' && descriptor.group && descriptor.group !== 'the spawn group') {
    return [descriptor.group];
  }
  return [];
}

export function ownerSource(scopeDims, ownedGroups) {
  if ((scopeDims || []).includes('group')) return `owner grant: ${ownedGroups.join(', ')}`;
  return 'owner grant: global';
}

// In the sudo editor the rows show what the agent holds now, so selection is
// its standing overrides rather than the slugs being elevated.
export function permissionRows(snapshot, descriptor, selection) {
  const defaults = new Set(snapshot?.permissions?.defaults || []);
  const stewardLevels = new Set(descriptor.stewardLevels || []);
  const groups = membershipGroups(snapshot, descriptor);
  const groupGrants = new Map();
  const roleGrants = new Map();
  for (const grant of descriptor.roleGrants || []) {
    const slug = permissionGrantSlug(grant);
    if (!slug) continue;
    if (!roleGrants.has(slug)) roleGrants.set(slug, []);
    roleGrants.get(slug).push({ role: String(grant?.role || ''), scope: String(grant?.scope || '') });
  }
  for (const groupName of groups) {
    const group = (snapshot?.groups || []).find((item) => item.name === groupName);
    for (const grant of group?.permissions || []) {
      const slug = permissionGrantSlug(grant);
      if (!groupGrants.has(slug)) groupGrants.set(slug, []);
      groupGrants.get(slug).push(groupName);
    }
  }
  const liveAgent = descriptor.mode === 'agent' || descriptor.mode === 'sudo';
  const ownedGroups = liveAgent
    ? ((snapshot?.agents || []).find((item) => item.conv_id === descriptor.conv)?.owned_groups || [])
    : descriptor.ownsGroup && descriptor.group ? [descriptor.group] : [];
  return [...(snapshot?.slugs || [])].sort((a, b) => a.slug.localeCompare(b.slug)).map((slug) => {
    const effect = selection[slug.slug] || 'default';
    const sources = [];
    if (effect === 'grant') sources.push(descriptor.stewardLevels ? 'stored' : 'agent override');
    if (effect === 'default' && stewardLevels.has(slug.slug)) sources.push('Reads and Writes');
    if (effect === 'default' && defaults.has(slug.slug)) sources.push('global default');
    if (effect === 'default' && groupGrants.has(slug.slug)) {
      sources.push(`group: ${groupGrants.get(slug.slug).join(', ')}`);
    }
    if (effect === 'default' && roleGrants.has(slug.slug)) {
      for (const grant of roleGrants.get(slug.slug)) {
        sources.push(`role: ${grant.role}${grant.scope ? ` [${grant.scope}]` : ''}`);
      }
    }
    if (effect === 'default' && slug.owner_implied && ownedGroups.length) {
      sources.push(ownerSource(slug.scope_dims, ownedGroups));
    }
    if (effect === 'default' && slug.member_implied && liveAgent && groups.length) {
      sources.push(`member: ${groups.join(', ')}`);
    }
    const byMembership = sources.length === 1 && sources[0].startsWith('member: ');
    const granted = descriptor.mode === 'group' ? effect === 'grant' : effect !== 'deny' && sources.length > 0;
    return { ...slug, effect, granted, sources, byMembership, ownedGroups, inDefault: defaults.has(slug.slug) };
  });
}

// PERMISSION_FILTER_FACETS are the permission editor's composable filters.
// Each facet picks one option; facets AND together, and with the text filter.
// "any" (the first option) leaves a facet out of the match.
export const PERMISSION_FILTER_FACETS = Object.freeze([
  Object.freeze({
    key: 'set', label: 'Set', options: Object.freeze([
      ['any', 'any', 'However it is set'],
      ['here', 'here', 'Set to Grant or Deny in this editor, not left at Default'],
      ['here-or-inherited', 'here or inherited', 'Set in this editor, or held through a default, group, role, ownership or umbrella'],
      ['unsaved', 'unsaved', 'Changed in this editor since it opened'],
    ]),
  }),
  Object.freeze({
    key: 'access', label: 'Holds', options: Object.freeze([
      ['any', 'any', 'Held or not'],
      ['yes', 'yes', 'Held now, as this editor would save it'],
      ['no', 'no', 'Not held, as this editor would save it'],
    ]),
  }),
  Object.freeze({
    key: 'kind', label: 'Kind', options: Object.freeze([
      ['any', 'any', 'Read and write slugs'],
      ['read', 'read', 'Slugs that only look and change nothing'],
      ['write', 'write', 'Slugs that change something'],
    ]),
  }),
]);

// PERMISSION_FILTER_FLAGS narrow to rows with a marker; on together they AND.
export const PERMISSION_FILTER_FLAGS = Object.freeze([
  Object.freeze({ key: 'risky', label: '⚠ risky', title: 'Only slugs marked risky', test: (row) => !!row.risky }),
  Object.freeze({ key: 'owner', label: '👑 owner', title: 'Only slugs group ownership can confer', test: (row) => !!row.owner_implied }),
]);

export const EMPTY_PERMISSION_FILTER = Object.freeze({ set: 'any', access: 'any', kind: 'any', flags: Object.freeze([]) });

export function permissionFilterActive(filter) {
  return PERMISSION_FILTER_FACETS.some((facet) => (filter?.[facet.key] || 'any') !== 'any') || !!filter?.flags?.length;
}

// permissionRowMatches tests one editor row against the facets. state says
// what the editor knows about the row beyond the catalogue: effect (the
// draft's Default/Grant/Deny), baseline (what it opened with), held (the row
// reads as held, umbrella cover included), scopeChanged, and fromLevels (a
// Steward's Reads and Writes grant: stored as an override, but set in Config,
// so it is inherited rather than set here).
export function permissionRowMatches(row, filter, {
  effect = 'default', baseline = 'default', held = false, scopeChanged = false, fromLevels = false,
} = {}) {
  const set = filter?.set || 'any';
  const setHere = effect !== 'default' && !fromLevels;
  if (set === 'here' && !setHere) return false;
  if (set === 'here-or-inherited' && !setHere && !held) return false;
  if (set === 'unsaved' && effect === baseline && !scopeChanged) return false;
  const access = filter?.access || 'any';
  if (access === 'yes' && !held) return false;
  if (access === 'no' && held) return false;
  const kind = filter?.kind || 'any';
  if (kind === 'read' && !row.read_only) return false;
  if (kind === 'write' && row.read_only) return false;
  return (filter?.flags || []).every((key) => PERMISSION_FILTER_FLAGS.find((flag) => flag.key === key)?.test(row) ?? true);
}
