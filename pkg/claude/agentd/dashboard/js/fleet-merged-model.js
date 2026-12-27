// fleet-merged-model.js — DOM-free merge of several nodes' dashboard
// snapshots into one Groups listing for the top-level "Groups · all nodes"
// view. Every node keeps its own snapshot schema (a restricted peer's is the
// peer-view projection), so the existing Groups renderer draws the result.

import { fmtAge } from './fleet-model.js';

// MERGED_POLL_MS paces each peer's snapshot read while the merged view is on
// screen: slower than a per-node view (2 s), faster than the map's summaries.
export const MERGED_POLL_MS = 5000;
// MERGED_IDLE_POLL_MS re-checks peers that are offline or share no groups.
export const MERGED_IDLE_POLL_MS = 20000;

// STALE_AFTER_MS is how old a node's last good snapshot may get before its
// groups read as stale even without a failed read.
export const STALE_AFTER_MS = 30000;

function suffix(name, node) {
  return name ? `${name}@${node.name}` : name;
}

// fleetOwnName is a merged-view group's name as its own node names it.
export function fleetOwnName(group) {
  const at = `@${group.fleet_node?.name}`;
  return group.fleet_node && group.name.endsWith(at) ? group.name.slice(0, -at.length) : group.name;
}

// nodeState describes one node's data for the merged view.
export function nodeState(node, entry, now = Date.now()) {
  const receivedAt = entry?.receivedAt ?? null;
  const ageMs = receivedAt != null ? Math.max(0, now - receivedAt) : null;
  const failed = !!entry?.failure;
  const stale = !node.local && (failed || (ageMs != null && ageMs > STALE_AFTER_MS));
  // A peer the hub reports offline that never answered: say so, rather than
  // "loading…" before its first poll or a bare "stale" after it fails.
  if (!node.local && !entry?.snapshot && node.online === false) return { stale: true, ageMs, label: 'offline', loaded: false };
  let label = '';
  if (stale) label = ageMs != null ? `stale · data ${fmtAge(ageMs)} old` : 'stale';
  return { stale, ageMs, label, loaded: !!entry?.snapshot };
}

// uniqueNodeNames gives every node a distinct display name for the @node
// suffix. A peer's name can be self-reported and so can collide with this
// node's or another peer's; a collision gets a short instance ID appended so
// two nodes' groups never share a name (the Groups tree keys on it). An '@'
// in a node name is replaced, so 'ops@a' on node 'b' and 'ops' on node 'a@b'
// cannot both become 'ops@a@b'.
export function uniqueNodeNames(nodes) {
  const base = (node) => String(node.name || node.id).replace(/@/g, '_');
  const count = new Map();
  for (const { node } of nodes) count.set(base(node), (count.get(base(node)) || 0) + 1);
  const out = new Map();
  for (const { node } of nodes) {
    const dup = count.get(base(node)) > 1 && !node.local;
    out.set(node.id, dup ? `${base(node)}~${String(node.id).replace(/^inst_/, '').slice(0, 6)}` : base(node));
  }
  return out;
}

// mergeSnapshots returns a snapshot-shaped object whose groups and agents come
// from every node. Group names (and parent references) carry @node so names
// never collide across nodes; each group also carries fleet_node for the
// renderer's node colour and stale treatment, and home for the node whose
// groups this page acts on directly (the Groups actions), and page for the node
// this page reads (its snapshot's lists page with it). The page's own snapshot (base,
// else this node's) provides the presentation settings (theme, attachments
// mode, …).
//
// notifications maps a node id to its unread human notifications (read from
// its mailbox, fleet-merged-island.js): a peer's snapshot never carries them.
// Every node's join the page's own, each naming its node (fleet_node), so a
// member's amber ! and the quick reader find another node's agents' too.
export function mergeSnapshots(input, now = Date.now(), base = null, notifications = {}) {
  const names = uniqueNodeNames(input);
  const nodes = input.map(({ node, entry }) => ({ node: { ...node, name: names.get(node.id) }, entry }));
  const local = base || nodes.find((n) => n.node.local)?.entry?.snapshot || {};
  const groups = [];
  const agents = [];
  const pending = [];
  const links = [];
  const queued = [];
  const seenAgents = new Set();
  const status = [];
  const virtualNodes = [];
  const messages = [...(local.messages || [])];
  for (const { node, entry } of nodes) {
    const snap = entry?.snapshot;
    // This node read from a peer's page sends its own in its snapshot.
    const own = snap && snap !== local ? (notifications[node.id] || (node.local ? snap.messages : null)) : null;
    for (const m of own || []) if (m && m.id != null) messages.push({ ...m, fleet_node: node.id });
    const st = nodeState(node, entry, now);
    status.push({ node, ...st, failure: entry?.failure || null, failures: entry?.failures || 0, receivedAt: entry?.receivedAt ?? 0 });
    if (!snap) continue;
    const fleetNode = { id: node.id, name: node.name, color: node.color, local: !!node.local, home: !!node.home, page: !!node.page, stale: st.stale, label: st.label };
    // A node's virtual groups (Ungrouped, Retired, …): the page's own, and a
    // peer's that trusts this node unrestricted (a restricted snapshot keeps
    // them). A peer's paged lists join later (fleet-merged-island.js).
    if (!snap.peer_view || snap.peer_view.level === 'unrestricted') virtualNodes.push({ node: fleetNode, lists: snap });
    for (const g of snap.groups || []) {
      groups.push({
        ...g,
        name: suffix(g.name, node),
        key: `${node.id}/${g.key || g.name}`,
        parent: g.parent ? suffix(g.parent, node) : g.parent,
        fleet_node: fleetNode,
        // Members name their node too, so an action on an agent alone (a
        // rename) reaches the node it is on (fleet-merged-island.js).
        ...(Array.isArray(g.members) ? { members: g.members.map((m) => ({ ...m, fleet_node: fleetNode })) } : {}),
        // A link to another node's group (federation_links) names that
        // node's own configuration; the merged overview does not carry it.
        federation_links: undefined,
      });
    }
    // A node's pending spawns sit in its own groups, under their merged
    // names (one without a group would mix nodes in the Pending lens).
    for (const p of snap.pending || []) if (p?.group) pending.push({ ...p, group: suffix(p.group, node) });
    // A node's queued spawns head its own groups' member tables; each names
    // its node (fleet_node) and its own group name, which its dialog takes.
    for (const q of snap.queued_spawns || []) if (q?.group) queued.push({ ...q, group: suffix(q.group, node), own_group: q.group, fleet_node: node.id, fleet_node_name: node.name });
    // A node's links join its own groups, under their merged names.
    for (const l of snap.links || []) links.push({ ...l, from: suffix(l.from, node), to: suffix(l.to, node) });
    for (const a of snap.agents || []) {
      const id = a.agent_id || a.conv_id;
      if (!id || seenAgents.has(`${node.id}/${id}`)) continue;
      seenAgents.add(`${node.id}/${id}`);
      agents.push(a);
    }
  }
  return {
    ...local,
    groups,
    agents,
    ungrouped: [],
    virtual_nodes: virtualNodes,
    pending,
    links,
    queued_spawns: queued,
    messages,
    peer_view: undefined,
    fleet_nodes: status,
  };
}

// ownGroupData maps a control in the fused Groups view back to its node's own
// names: there this page's own groups read group@node, and their controls run
// the ordinary Groups actions, which take the plain group name. Values naming
// a group (and the group names inside a JSON prefill) lose the @node suffix.
export function ownGroupData(dataset, node) {
  const at = `@${node}`;
  const own = (v) => (node && typeof v === 'string' && v.endsWith(at) ? v.slice(0, -at.length) : v);
  const data = {};
  for (const [key, value] of Object.entries(dataset)) {
    if (key === 'prefill') {
      try {
        const prefill = JSON.parse(value);
        data[key] = prefill && typeof prefill === 'object'
          ? JSON.stringify(Object.fromEntries(Object.entries(prefill).map(([k, v]) => [k, own(v)])))
          : value;
      } catch (_) { data[key] = value; }
    } else {
      data[key] = own(value);
    }
  }
  return data;
}
