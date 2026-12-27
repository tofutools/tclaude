// What the permission editor says of one agent, out of the sources that the
// daemon names (POST /api/permissions/sources): which count, and what holds the
// others back, is the daemon's word. Nothing here works it out.
import { scopeChips, slugArea } from './message-access-dialog-model.js';

const NOUNS = {
  remote: ['repository', 'repositories'], resource: ['resource', 'resources'], http_proxy: ['HTTP proxy', 'HTTP proxies'],
  linear_team: ['Linear team', 'Linear teams'], awb_workspace: ['AWB workspace', 'AWB workspaces'], peer: ['machine', 'machines'],
};

// scopeWords is a scope as it reads in a tag: "group webshop", "2 repositories".
export function scopeWords(scope) {
  return scopeChips(scope).map(({ dim, values, number }) => {
    if (number) return number;
    const name = dim.replaceAll('_', ' ');
    const [one, many] = NOUNS[dim] || [name, `${name}s`];
    return values.length === 1 ? `${one} ${values[0]}` : `${values.length} ${many}`;
  }).join(', ');
}

// scopeText names all of a scope, for a tooltip.
export const scopeText = (scope) => scopeChips(scope).map(({ label }) => label).join('\n');

// shortDescription is what a slug's description begins with: its first sentence,
// without the command in brackets and what is only explained after a colon or dash.
export function shortDescription(text) {
  const whole = String(text || '');
  const first = (/^(.*?[^.\s])\.(?=\s|$)/s.exec(whole)?.[1] || whole).replace(/\s*\([^()]*tclaude [^()]*\)/g, '');
  return /^(.{12,}?)(?::|;| —)\s/s.exec(first)?.[1] || first;
}

export const names = (list) => (list.length > 1 ? `${list.slice(0, -1).join(', ')} and ${list.at(-1)}` : list[0] || '');

// sourceName is who gives a permission, as its tag says it.
export function sourceName(source, answer) {
  const by = source.slug ? ` through ${source.slug}` : '';
  switch (source.source) {
    case 'override': return `its own${by}`;
    case 'group': return `group ${source.group}${by}`;
    case 'default': return `every agent${by}`;
    case 'sudo': return `sudo${by}`;
    case 'owner': return `owner of ${names(answer?.owned_groups || []) || 'a group'}`;
    case 'member': return `member of ${names(answer?.groups || []) || 'a group'}`;
    case 'link': return 'a linked group';
    default: return source.source;
  }
}

const own = (source) => source.source === 'override' && !source.slug;

// ownRows is what is stored on the agent itself, as the editor's draft starts from it.
export function ownRows(answer) {
  const out = { effects: {}, scopes: {}, rules: {}, unreadable: [] };
  for (const [slug, sources] of Object.entries(answer?.sources || {})) {
    const row = sources.find(own);
    if (!row) continue;
    out.effects[slug] = row.effect;
    if (row.unreadable) out.unreadable.push(slug);
    if (row.scope) { out.scopes[slug] = row.scope; out.rules[slug] = row.rule || ''; }
  }
  return out;
}

// sourcesOf sorts the sources of one slug by what the daemon says of each.
export function sourcesOf(answer, slug) {
  const all = answer?.sources?.[slug] || [];
  const grants = all.filter((source) => source.effect === 'grant');
  const gives = grants.filter((source) => !source.held_back && !source.unreadable);
  return {
    gives,
    held: grants.filter((source) => source.held_back),
    unreadable: grants.filter((source) => source.unreadable && !source.held_back),
    holder: gives.find((source) => source.holds_back) || null,
    deny: all.find((source) => source.effect === 'deny') || null,
    others: grants.filter((source) => !own(source)),
    may: gives.length > 0,
  };
}

// Who a permission is counted under when more than one gives it, first one first.
const COUNTED = ['override', 'group', 'owner', 'member', 'link', 'default', 'sudo'];

// permissionSummary counts what the agent may do by where it comes from:
// [[23, 'from the group webshop'], …].
export function permissionSummary(answer) {
  const by = new Map(COUNTED.map((kind) => [kind, []]));
  let may = 0;
  for (const slug of Object.keys(answer?.sources || {})) {
    const { gives } = sourcesOf(answer, slug);
    if (!gives.length) continue;
    may += 1;
    const kind = COUNTED.find((name) => gives.some((source) => source.source === name));
    by.get(kind)?.push(gives.filter((source) => source.source === kind));
  }
  const groups = [...new Set((by.get('group') || []).flat().map((source) => source.group))];
  const says = {
    override: 'of its own', group: groups.length === 1 ? `from the group ${groups[0]}` : 'from its groups',
    owner: `as the owner of ${names(answer?.owned_groups || []) || 'a group'}`,
    member: `as a member of ${names(answer?.groups || []) || 'a group'}`,
    link: 'from a linked group', default: 'that every agent may', sudo: 'by sudo, for a while',
  };
  return { may, parts: COUNTED.filter((kind) => by.get(kind).length).map((kind) => [by.get(kind).length, says[kind]]) };
}

export const AGENT_PERMISSION_VIEWS = Object.freeze(['may', 'own', 'denied', 'all']);

// inPermissionView is whether a row belongs under a tab. "What it may do" keeps
// what the draft changed and what is held back in sight too, but counts neither.
export function inPermissionView(view, { effect, changed, sources }) {
  if (view === 'own') return effect === 'grant';
  if (view === 'denied') return effect === 'deny';
  if (view === 'may') return changed || sources.may || sources.held.length > 0 || sources.unreadable.length > 0;
  return true;
}

// addableItems are the choices of ＋ Add a permission: all that the agent hasn't of its own.
export function addableItems(rows, effectOf, answer) {
  return rows.filter((row) => effectOf(row.slug) !== 'grant').map((row) => {
    const has = effectOf(row.slug) === 'deny' ? 'denied now' : sourcesOf(answer, row.slug).may ? 'it has this' : '';
    return {
      key: row.slug, label: row.slug, group: slugArea(row.slug), title: row.description || row.descr || row.slug,
      hint: [has, shortDescription(row.description || row.descr)].filter(Boolean).join(' · '),
    };
  });
}
