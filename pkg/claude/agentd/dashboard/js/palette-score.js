// palette-score.js — the command palette's pure ranking logic, split out
// from palette.js so it can be unit-tested in isolation: it touches no
// DOM and imports nothing, so a node:test suite imports it directly while
// the DOM-bound rest of palette.js stays out of the test runner.
//
// The ranking has subtle rules — a prefix beats a mid-word hit, a curated
// keyword phrase beats scattered tokens, and synonyms map "hide"→"unfocus"
// / "show"→"focus" — which is exactly the kind of logic worth pinning with
// tests (see palette-score.test.mjs).

// SYNONYMS maps a word the human might TYPE to the word(s) the commands
// actually use, so search reads intent rather than literal strings: the
// bulk window ops are labelled "Unfocus all" / "Focus all", but a human
// thinks "hide" / "show". Bidirectional within each pair so either
// spelling finds the other. Extend by adding pairs here.
//
// The second block bridges the 🧙 wizard theme's arcane command labels to
// their plain verbs and back. Under body.wizard the palette PRESENTS "Summon
// a hero…" / "Slumber all heroes" / "Veil …" / "Banish …", but the plain
// words ("spawn", "shutdown", "hide", "retire") must still find them — and the
// arcane words must find the plain labels when the theme is off. Because this
// map feeds both directions of expandQuery, one entry per word bridges both
// themes at once. Every command also carries the arcane terms in its keywords,
// so this map is about RANKING (lifting a wizard word to a label prefix hit),
// not mere findability. Keep the value lists short — expandQuery is a capped
// cross-product, so a fat synonym list on a common word bloats it fast.
export const SYNONYMS = {
  hide: ['unfocus', 'veil'],
  unfocus: ['hide'],
  veil: ['hide'],
  show: ['focus', 'reveal'],
  focus: ['show', 'reveal'],
  reveal: ['focus', 'show'],
  // Wizard verb ↔ plain verb (JOH — wizard command-palette synonyms).
  spawn: ['summon'],
  summon: ['spawn'],
  shutdown: ['slumber'],
  stop: ['slumber'],
  slumber: ['shutdown', 'stop'],
  resume: ['awaken'],
  awaken: ['resume'],
  retire: ['banish'],
  banish: ['retire'],
  message: ['missive'],
  missive: ['message'],
  // A saved spawn "profile" is re-lettered a "loadout" in wizard mode,
  // so bridge the two nouns both ways (lifts the profiles-manager command to a
  // label hit whichever vocabulary the human types in either theme).
  profiles: ['loadouts'],
  loadouts: ['profiles'],
  profile: ['loadout'],
  loadout: ['profile'],
  templates: ['circles'],
  circles: ['templates'],
  template: ['circle'],
  circle: ['template'],
  roles: ['classes'],
  classes: ['roles'],
  role: ['class'],
  class: ['role'],
  sandbox: ['wards'],
  wards: ['sandbox'],
  ward: ['sandbox'],
  harness: ['realm'],
  realm: ['harness'],
  harnesses: ['realms'],
  realms: ['harnesses'],
  links: ['channels'],
  channels: ['links'],
  link: ['channel'],
  channel: ['link'],
  'import': ['unseal'],
  unseal: ['import'],
  cleanup: ['tidy', 'clean up'],
  tidy: ['cleanup', 'clean up'],
  delete: ['dispel'],
  dispel: ['delete'],
  retired: ['banished'],
  banished: ['retired'],
  // "Create new group…" presents as "⚔ Form a party…" in wizard mode, so
  // "party" must rank the plain label and "group" the arcane one.
  party: ['group'],
  group: ['party'],
  // The palette makes a group's resources (palette-resources.js): a drawing
  // board is also a "whiteboard", and 🧙 calls it a slate, a page a looking
  // glass and a process a rite. One way only: matching is by substring, so
  // process → rite would also find "write" and "favorite".
  whiteboard: ['drawing board'],
  slate: ['drawing board'],
  rite: ['process'],
};

// FILLER are the words a phrased query carries that no command needs to
// match ("open a drawing board in tclaude"): the scattered-token tiers skip
// them, so the phrasing does not hide the command.
const FILLER = new Set(['a', 'an', 'the', 'in', 'into', 'to', 'for', 'on', 'at', 'of']);

// scoreMatch ranks how directly a (possibly synonym-substituted) query
// answers one command's text. Ladder, high→low:
//
//   100 exact label
//    90 label starts with the query
//    80 query begins at a word boundary in the label
//    60 query anywhere in the label
//    50 query as a contiguous phrase in the hint / keywords
//    40 all tokens present (scattered) in the label
//    20 all tokens present (scattered) anywhere
//     0 no match (filtered out)
//
// The prefix / word-start tiers are what put "Focus all windows" (a
// prefix hit) above "Unfocus all windows" (query only mid-word,
// "un|focus all") for the query "focus all". hay includes the label, but
// the label tiers return first, so the phrase / token-in-hay tiers only
// fire on a hint/keyword-only hit.
export function scoreMatch(q, tokens, label, hay) {
  if (label === q) return 100;
  if (label.startsWith(q)) return 90;
  if (label.includes(' ' + q)) return 80;          // query at a non-first word start
  if (label.includes(q)) return 60;                // query somewhere in the label
  if (hay.includes(q)) return 50;                  // query as a phrase in hint/keywords
  const words = tokens.filter(t => !FILLER.has(t));
  const need = words.length ? words : tokens;
  if (need.every(t => label.includes(t))) return 40;
  if (need.every(t => hay.includes(t))) return 20;
  return 0;
}

// expandQuery returns the query plus every synonym-substituted variant —
// the cross-product of each token with its synonyms (the token itself
// first). "hide all" → ["hide all", "unfocus all"]; "show all" →
// ["show all", "focus all"]. Capped so a pathological query can't blow up
// the cross-product.
export function expandQuery(q) {
  const tokens = q.split(/\s+/);
  let variants = [[]];
  for (const t of tokens) {
    const opts = [t, ...(SYNONYMS[t] || [])];
    const next = [];
    for (const v of variants) {
      for (const o of opts) next.push(v.concat(o));
    }
    variants = next;
    if (variants.length > 16) { variants = variants.slice(0, 16); break; }
  }
  const seen = new Set();
  const out = [];
  for (const v of variants) {
    const s = v.join(' ');
    if (!seen.has(s)) { seen.add(s); out.push(s); }
  }
  return out;
}

// scoreCommand is the best score across the query's synonym variants, so
// "hide all" scores "Unfocus all windows" as if the human had typed
// "unfocus all" (its 90 prefix hit) instead of the weaker literal match.
export function scoreCommand(q, label, hay, variants = expandQuery(q)) {
  let best = 0;
  for (const variant of variants) {
    best = Math.max(best, scoreMatch(variant, variant.split(/\s+/), label, hay));
    if (best === 100) break;
  }
  return best;
}

// rankCommands filters + orders the command list for a query (empty → the
// whole list in build order). Each command exposes { label, hint?,
// keywords? }. Ties go to the more recently run command when recencyOf
// (command → rank, lower is more recent, Infinity for never) is given, and
// otherwise keep build order via a stable sort (modern engines).
//
// A command with names goes to a thing that is called so (chat-tab-commands.js), and ids are
// that thing's. nameScore says how well the query is its name.
export function rankCommands(commands, query, recencyOf = null) {
  return rankScored(commands, query, recencyOf).map(({ cmd }) => cmd);
}

// PREFIXES are the words before a name that ask for such a thing in every tab: "dm lead".
const PREFIXES = { dm: /^(?:dm|whisper)\s+/, ch: /^(?:ch|channel)\s+/ };
// #release is a channel, and @lead an agent.
const SIGNS = { dm: '@', ch: '#' };

// nameScore is 100 for the whole name or id, 90 for how a name begins and 60 for a part of
// it, on the ladder of scoreMatch. only is the one command whose id begins with the query.
function nameScore(cmd, q, only) {
  const prefix = PREFIXES[cmd.prefix];
  let text = prefix ? q.replace(prefix, '') : q;
  if (text.startsWith(SIGNS[cmd.prefix])) text = text.slice(1);
  if (!text) return 0;
  if (cmd === only || cmd.ids?.includes(text)) return 100;
  let best = 0;
  for (const name of cmd.names) {
    const its = name.toLowerCase();
    best = Math.max(best, its === text ? 100 : its.startsWith(text) ? 90 : its.includes(text) ? 60 : 0);
  }
  return best;
}

function onlyID(commands, q) {
  if (!/^(?:agt_|ch_)?[0-9a-f]{4,}$/.test(q)) return null;
  const has = commands.filter(({ ids }) => ids?.some((id) => id.startsWith(q) || id.replace(/^(?:agt|ch)_/, '').startsWith(q)));
  return has.length === 1 ? has[0] : null;
}

// rankScored is rankCommands with the scores: { cmd, score }.
//
// Where such commands lead (lead) the bare name is enough, and the one used last, which is
// the first of them, comes first. In other places (lead is false) a single word or a bare
// name keeps the first row that it has without them, and what is called exactly so stands
// right below it.
export function rankScored(commands, query, recencyOf = null) {
  const q = (query || '').trim().toLowerCase();
  if (!q) return commands.map((cmd) => ({ cmd, score: 0 }));
  const variants = expandQuery(q);
  const only = onlyID(commands, q);
  const scored = [];
  for (const cmd of commands) {
    const label = cmd.label.toLowerCase();
    const hay = (cmd.label + ' ' + (cmd.hint || '') + ' ' + (cmd.keywords || '')).toLowerCase();
    let score = scoreCommand(q, label, hay, variants);
    let exact = false;
    let named = false;
    if (cmd.names) {
      const its = nameScore(cmd, q, only);
      const asked = PREFIXES[cmd.prefix]?.test(q);
      if (cmd.lead || asked) { named = its > 0 && its >= score; score = Math.max(score, its); } else { exact = its === 100; if (exact) score = Math.max(score, 50); }
    }
    if (score > 0) scored.push({ cmd, score, exact, recency: named ? -1 : recencyOf ? recencyOf(cmd) : 0 });
  }
  // For a bare name, an online lead2 here should precede an offline
  // lead here, and both agents' actions should precede a distant DM lead.
  // Leave verbs, qualified names, explicit addresses and IDs on the usual
  // match ladder. Only raise people who actually match by name.
  const bare = !/\s|^[@#]|^(?:agt_|ch_)/.test(q)
    && !scored.some(({ cmd }) => cmd.label.toLowerCase().startsWith(q) || cmd.ids?.includes(q));
  if (bare) {
    const nearby = new Set();
    for (const hit of scored) {
      const { cmd } = hit;
      if (cmd.prefix !== 'dm' || !cmd.lead || !cmd.agentTarget || !cmd.priority || !cmd.names[0].toLowerCase().startsWith(q)) continue;
      nearby.add(cmd.agentTarget);
      // A prefix DM scores 90, an exact one 100. Availability bridges
      // that ten-point gap. Keep thread and DM participants ahead.
      hit.score += 30 + (cmd.targetOnline ? 11 : 0) + (cmd.priority === 4 ? 25 : 0);
    }
    for (const hit of scored) {
      const { cmd } = hit;
      // Word-start actions score 80. Lift them over a global exact
      // name (100), below even a local prefix DM (120).
      if (cmd.agentName?.startsWith(q) && nearby.has(cmd.agentTarget) && hit.score === 80) hit.score += 25;
    }
  }
  // The explicitly named target (resume lead) beats a local prefix
  // (resume leader) within the same textual match tier.
  const target = ({ cmd }) => cmd.agentName && q.endsWith(' ' + cmd.agentName) ? cmd.agentName.length : 0;
  scored.sort((a, b) => b.score - a.score
    || target(b) - target(a)
    || (b.cmd.priority || 0) - (a.cmd.priority || 0)
    || (a.recency === b.recency ? 0 : a.recency < b.recency ? -1 : 1));
  const below = scored.filter((one) => one.exact);
  if (!below.length && /\s/.test(q)) return scored;
  const first = scored.find(({ cmd }) => cmd.lead !== false);
  return [...(first ? [first] : []), ...below, ...scored.filter((one) => one !== first && !one.exact)];
}
