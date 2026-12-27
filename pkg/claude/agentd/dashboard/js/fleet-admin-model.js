import { keyTransition, peerName } from './fleet-model.js';

// fleet-admin-model.js — DOM-free view helpers for Fleet administration: which
// nodes this node trusts and what they may do. The data is this node's own
// federation state (/api/federation/*, cookie-authenticated, never served to
// peers); every trust-widening or destructive action goes through a confirm
// that names its consequence.

// UNRESTRICTED_CONSEQUENCE is repeated verbatim wherever unrestricted trust is
// granted: it implies every peer permission on every group, including groups
// created later. (Wording follows the daemon's confirmation_required error.)
export const UNRESTRICTED_CONSEQUENCE = 'Unrestricted trust grants this peer every peer permission on all groups — every live group and every group created later — plus automatic spawn and local unscoped grants towards it. Interactive terminal attach includes answering harness approval prompts.';

// peerLabelFor names a peer by its trusted label. A peer this node has not
// labelled falls back to its instance ID: whole for a dialog, or shortened
// (shortID) with short, for a table cell.
export function peerLabelFor(peers, id, { short = false } = {}) {
  return (peers || []).find((p) => p.id === id)?.label || (short ? shortID(id) : id);
}

// shortID abbreviates an instance ID for tables; dialogs always show it whole.
export function shortID(id) {
  const s = String(id || '');
  return s.length > 14 ? `${s.slice(0, 9)}…${s.slice(-4)}` : s;
}

// shortFingerprint abbreviates a dash-grouped fingerprint for tables.
export function shortFingerprint(fp) {
  const parts = String(fp || '').split('-');
  return parts.length > 2 ? `${parts[0]}-…-${parts[parts.length - 1]}` : String(fp || '');
}

// grantsByPeer groups the status's peer_grants per peer: total, node-wide
// (unscoped) and group-scoped counts.
export function grantsByPeer(grants) {
  const out = new Map();
  for (const g of Array.isArray(grants) ? grants : []) {
    if (!g?.peer) continue;
    const row = out.get(g.peer) || { total: 0, nodeWide: 0, scoped: 0 };
    row.total += 1;
    if (g.scope) row.scoped += 1; else row.nodeWide += 1;
    out.set(g.peer, row);
  }
  return out;
}

// poolsByPeer maps instance ID -> pool names from /api/federation/nodes/groups.
export function poolsByPeer(pools) {
  const out = new Map();
  for (const pool of Array.isArray(pools) ? pools : []) {
    for (const m of pool?.members || []) {
      const id = m?.instance_id || m?.InstanceID || m;
      if (typeof id !== 'string') continue;
      out.set(id, [...(out.get(id) || []), pool.name]);
    }
  }
  return out;
}

// adminView splits a federation status into the identity strip, trusted peers
// and the hub-visible instances waiting to be trusted.
export function adminView(status, { pools = [] } = {}) {
  if (!status?.instance_id) return null;
  const grants = grantsByPeer(status.peer_grants);
  const poolMap = poolsByPeer(pools);
  const peers = Array.isArray(status.peers) ? status.peers : [];
  const row = (p) => ({
    id: p.instance_id,
    label: peerName(p),
    name: p.name || '',
    fingerprint: p.fingerprint || '',
    level: p.level === 'unrestricted' ? 'unrestricted' : 'restricted',
    online: !!p.online,
    lastSeen: p.last_seen && !String(p.last_seen).startsWith('0001-') ? p.last_seen : null,
    trustedAt: p.trusted_at && !String(p.trusted_at).startsWith('0001-') ? p.trusted_at : null,
    grants: grants.get(p.instance_id) || { total: 0, nodeWide: 0, scoped: 0 },
    pools: poolMap.get(p.instance_id) || [],
    keyTransition: keyTransition(p),
    // asks: an untrusted instance asked to be trusted (see the map).
    asks: !!p.trust_request,
  });
  const byLabel = (a, b) => a.label.localeCompare(b.label);
  // receiving names each peer's catalog groups that take agents from this
  // node (agents.receive), for the move dialog's group picker.
  const remote = Array.isArray(status.remote) ? status.remote : [];
  const receiving = new Map(remote.map((r) => [r?.peer,
    (r?.groups || []).filter((g) => g?.name && (g.caps || []).includes('agents_receive')).map((g) => g.name).sort()]));
  // catalog is each peer's catalog groups with what they allow this node.
  const catalog = new Map(remote.map((r) => [r?.peer,
    (r?.groups || []).filter((g) => g?.name).map((g) => ({ name: g.name, caps: Array.isArray(g.caps) ? g.caps : [] })).sort((a, b) => a.name.localeCompare(b.name))]));
  return {
    self: {
      id: status.instance_id,
      name: status.name || 'this node',
      fingerprint: status.fingerprint || '',
      enabled: !!status.enabled,
      hubURL: status.hub_url || '',
      hubState: status.hub?.state || (status.enabled ? 'connecting' : 'disabled'),
      hubError: status.hub?.last_error || '',
      spaces: Array.isArray(status.hub?.spaces) ? status.hub.spaces : [],
    },
    trusted: peers.filter((p) => p?.trusted && p.instance_id).map((p) => ({ ...row(p), receiving: receiving.get(p.instance_id) || [], catalog: catalog.get(p.instance_id) || [] })).sort(byLabel),
    waiting: peers.filter((p) => p && !p.trusted && p.instance_id).map(row).sort(byLabel),
  };
}

// LABEL_RE mirrors the daemon's validFedLabel.
export const LABEL_RE = /^[a-z0-9_.-]{1,32}$/;

// trustBody builds the peers/trust request. A profile requires a preview
// token from a prior preview; unrestricted requires the exact fingerprint.
export function trustBody({ instance, label = '', level = 'restricted', profile = '', noDefaultProfile = false, preview = false, previewToken = '', confirmFingerprint = '' }) {
  const body = { instance };
  if (label) body.label = label;
  if (profile) body.profile = profile;
  else if (level) body.level = level;
  if (noDefaultProfile) body.no_default_profile = true;
  if (preview) body.preview = true;
  if (previewToken) body.preview_token = previewToken;
  if (confirmFingerprint) body.confirm_fingerprint = confirmFingerprint;
  return body;
}

// PEER_SLUGS lists what a peer may be granted on this node (mirrors the
// daemon's federationPeerSlugs plus its instance-wide slugs). kind: 'group'
// slugs take an optional group scope (none = every group, including future
// ones), 'scoped' slugs require one, 'node' slugs are node-wide only.
// sensitive marks grants that let the peer act on this node, not just read.
export const PEER_SLUGS = Object.freeze([
  { slug: 'agents.status.read', kind: 'group', what: 'agent activity, model, task and context summaries' },
  { slug: 'groups.roster.read', kind: 'group', what: 'member names and roles' },
  { slug: 'groups.presence.read', kind: 'group', what: 'online/offline per member' },
  { slug: 'sessions.read', kind: 'group', what: 'live agent sessions, harness, state and waiting reason' },
  { slug: 'sessions.watch', kind: 'group', what: 'read-only terminal view of member agents' },
  { slug: 'sessions.attach', kind: 'group', sensitive: true, what: 'terminal view and full keyboard input, including answering harness approvals' },
  { slug: 'sessions.takeover', kind: 'group', sensitive: true, what: 'take over a member agent\'s terminal: disconnect its other viewers, including your local ones (with sessions.watch or sessions.attach)' },
  { slug: 'sessions.shell', kind: 'group', sensitive: true, what: 'open this node\'s tclaude shells from its dashboard: the group\'s default-directory shell and its member agents\' directory shells', warning: 'A shell runs any command here as the tclaude user: read and change your files and use your logins and keys.' },
  { slug: 'message.direct', kind: 'group', what: 'mail to members (shares their names and ids)' },
  { slug: 'message.attachments', kind: 'group', what: 'attachments, together with message.direct on the same group' },
  { slug: 'routes.consume', kind: 'group', what: 'list and open ready group routes' },
  { slug: 'groups.members.spawn', kind: 'group', sensitive: true, policy: true, what: 'spawn workers automatically, within your launch settings and live cap' },
  { slug: 'groups.members.spawn.cwd', kind: 'group', sensitive: true, what: 'choose the directory of a spawn (with groups.members.spawn)', warning: 'Any existing directory on this machine; the worker\'s sandbox usually grants its launch directory write access.' },
  { slug: 'groups.members.spawn.harness', kind: 'group', what: 'choose the harness of a spawn (with groups.members.spawn)' },
  { slug: 'groups.members.spawn.model', kind: 'group', what: 'choose the model of a spawn (with groups.members.spawn)' },
  { slug: 'groups.members.spawn.effort', kind: 'group', what: 'choose the effort of a spawn (with groups.members.spawn)' },
  { slug: 'groups.members.spawn.profile', kind: 'group', sensitive: true, what: 'pick any enabled, non-operator-only spawn profile (with groups.members.spawn)', warning: 'A profile brings its own roles, sandbox and approval modes, environment and gateway: picking one can open what .roles or .sandbox would. Mark a profile operator-only to keep it out.' },
  { slug: 'groups.members.spawn.roles', kind: 'group', sensitive: true, what: 'choose the roles of a spawn from yours (with groups.members.spawn)', warning: 'Roles carry permissions on this node.' },
  { slug: 'agent.sandbox-impl', kind: 'group', sensitive: true, what: 'read a member agent\'s sandbox implementation and, with groups.members.spawn.sandbox, add confinement to it (off to resource-only, either to an implementation that confines access), held in every group the agent is in; loosening one or switching between two that confine stays yours', warning: 'Changing the implementation relaunches the agent under it at its next launch.' },
  { slug: 'groups.members.spawn.sandbox', kind: 'group', sensitive: true, what: 'add one of your sandbox profiles to a spawn (with groups.members.spawn)', warning: 'A sandbox profile can widen what the worker may reach.' },
  { slug: 'groups.members.spawn.permissions', kind: 'group', sensitive: true, what: 'choose the permission, tool and sandbox modes and per-slug permissions of a spawn (with groups.members.spawn)', warning: 'Can run the worker with no approval prompts, with sandbox rules this machine cannot enforce, and with your permissions.' },
  { slug: 'groups.members.spawn.environment', kind: 'group', sensitive: true, what: 'set environment overrides on a spawn (with groups.members.spawn)', warning: 'Environment can redirect the harness: its endpoints, config and proxy.' },
  { slug: 'groups.members.spawn.owner', kind: 'group', sensitive: true, what: 'make a spawn a group owner at birth (with groups.members.spawn)', warning: 'Owners manage the group\'s members.' },
  { slug: 'groups.members.spawn.features', kind: 'group', what: 'choose the harness features, startup context, window settings, description and task link of a spawn (with groups.members.spawn)' },
  { slug: 'groups.members.spawn.prompts', kind: 'group', what: 'choose the saved prompts of a spawn from yours, replacing profile and group defaults (with groups.members.spawn)' },
  { slug: 'groups.members.spawn.worktree', kind: 'group', sensitive: true, what: 'launch a spawn in a git worktree it creates on this machine (with groups.members.spawn and .cwd)', warning: 'Lists and creates worktrees in any repository on this machine.' },
  { slug: 'groups.members.spawn.all', kind: 'group', sensitive: true, what: 'every groups.members.spawn.* launch setting: directory, harness, model, effort, profile, roles, sandbox profile, permissions, environment, owner, features, prompts, worktree (with groups.members.spawn)', warning: 'Includes the directory, roles, sandbox profile, permissions and environment: about what a local spawn can do.' },
  { slug: 'groups.settings', kind: 'group', sensitive: true, what: 'change the group\'s settings from its dashboard: description, startup context, member cap, notifications, remote-control policy, attachment, name and nesting (its default directory, profile, saved prompts and sandbox profile also need the matching groups.members.spawn.* grant)' },
  { slug: 'groups.members.manage', kind: 'group', what: 'change member agents\' settings from its dashboard: name, tags, task link, notifications, and role and description in the group (an agent\'s own settings need it in every group the agent is in)' },
  { slug: 'groups.resources.read', kind: 'group', what: 'list the group\'s processes, drawing boards and pages, with their agent locks, by name, and read its collab drawing boards (locking them takes groups.resources.lock)' },
  { slug: 'groups.resources.write', kind: 'group', sensitive: true, what: 'read and edit the group\'s collab drawing boards from its dashboard: their elements and titles, a new drawing board in the group, and moving one to another group you hold this in (reading takes groups.resources.read); deleting a drawing board, its live view and inviting agents stay yours', warning: 'Edits land on drawing boards your agents work from.' },
  { slug: 'groups.resources.lock', kind: 'group', what: 'lock and unlock the group\'s processes, boards and pages against agent changes, from its dashboard (a process pinned to several groups needs it in each)' },
  { slug: 'groups.settings.environment', kind: 'group', sensitive: true, what: 'change the group\'s spawn environment', warning: 'Its values reach every agent spawned into the group.' },
  { slug: 'jobs.run', kind: 'group', sensitive: true, policy: true, what: 'run one-shot jobs in your allowed repositories, within the live cap' },
  { slug: 'groups.members.stop', kind: 'group', sensitive: true, what: 'stop member agents\' sessions' },
  { slug: 'groups.members.resume', kind: 'group', sensitive: true, what: 'wake (resume) member agents; with groups.members.stop also restart them' },
  { slug: 'groups.members.retire', kind: 'group', sensitive: true, what: 'retire member agents (their sessions exit)' },
  { slug: 'groups.members.clone', kind: 'group', sensitive: true, what: 'clone member agents within the group' },
  { slug: 'groups.members.interrupt', kind: 'group', sensitive: true, what: 'interrupt a member Codex agent\'s running turn (app-server drive)', warning: 'Stops the agent mid-turn: work in progress in that turn is cut off.' },
  { slug: 'groups.members.compact', kind: 'group', sensitive: true, what: 'compact member agents\' context windows (no follow-up prompt)', warning: 'Compaction summarises and drops the agent\'s working context.' },
  { slug: 'groups.members.reincarnate', kind: 'group', sensitive: true, what: 'ask member agents to reincarnate themselves at a clean point, with their own handoff', warning: 'The agent replaces itself with a fresh successor; the request names your node, and you choose no mode or focus.' },
  { slug: 'groups.members.context-info', kind: 'group', what: 'read member agents\' context window usage' },
  { slug: 'groups.members.pr', kind: 'group', sensitive: true, what: 'list and present pull requests for member agents on this node\'s dashboard' },
  { slug: 'groups.members.process', kind: 'group', sensitive: true, what: 'start a process run bound to one member agent (no program steps; the run spawns no agents)', warning: 'The run tasks the agent with this node\'s template; your parameters reach it marked as remote content.' },
  { slug: 'groups.members.delete', kind: 'group', sensitive: true, what: 'permanently delete a member agent, holding this grant in every group the agent is in or owns; deleting its git worktree too stays this node\'s', warning: 'A delete cannot be undone: the agent\'s conversation, history and records on this node are gone.' },
  { slug: 'groups.members.debug-export', kind: 'group', sensitive: true, what: 'download a member agent\'s recorded launch and sandbox configuration, with environment values redacted', warning: 'The export shows this node\'s sandbox posture for the agent: its paths, grants and launch settings.' },
  { slug: 'groups.members.remote-control', kind: 'group', sensitive: true, what: 'turn a member agent\'s Claude Code Remote Access on or off', warning: 'Remote Access exposes the agent\'s session to this node\'s claude.ai account, reachable from its apps.' },
  { slug: 'process.runs.start', kind: 'group', sensitive: true, what: 'start a process run scoped to the group, of a template with no program steps; it tasks only the group\'s members and spawns none', warning: 'The run tasks the group\'s members with this node\'s template; your parameters reach them marked as remote content.' },
  { slug: 'process.advance', kind: 'group', sensitive: true, what: 'advance the group\'s advisory process to the next or a named phase (the nudge names your node)' },
  { slug: 'taskboard.read', kind: 'group', what: 'read the group\'s task board: its tasks, one task and its history' },
  { slug: 'taskboard.assign', kind: 'group', sensitive: true, what: 'assign the group\'s tasks to its members, unassign them, and close a task someone else holds' },
  { slug: 'taskboard.manage', kind: 'group', sensitive: true, what: 'lock the group\'s task board to listed writers, or open it to every member, and manage its columns and options' },
  { slug: 'taskboard.columns', kind: 'group', sensitive: true, what: 'add, rename, reorder and remove the group\'s task board columns, and hide or cordon them' },
  { slug: 'taskboard.options.read', kind: 'group', what: 'read the group\'s task board options: its idle check, messages and work-in-progress limits' },
  { slug: 'taskboard.options.write', kind: 'group', sensitive: true, what: 'change the group\'s task board options: its idle check, messages and work-in-progress limits' },
  { slug: 'taskboard.transfer', kind: 'group', sensitive: true, what: 'move or clone tasks into the group\'s task board from another group' },
  { slug: 'taskboard.write', kind: 'group', sensitive: true, what: 'change the group\'s task board: add and import tasks, edit, reorder, promote, block, drop and close them (history names your node)' },
  { slug: 'groups.messages.schedule', kind: 'group', sensitive: true, what: 'schedule recurring messages to the group as its own cron jobs (messages only, never spawns; rechecked at every fire), and list, read the runs of and disable the group\'s cron jobs', warning: 'Its jobs message the group\'s agents on schedule, marked as remote content; it can also pause this node\'s own scheduled group messages and spawns, including this node\'s operator\'s.' },
  { slug: 'groups.members.schedule', kind: 'group', sensitive: true, what: 'schedule recurring messages to member agents as its own cron jobs (messages only; rechecked at every fire), and list, read the runs of and disable cron jobs aimed at them', warning: 'Its jobs message the agents on schedule, marked as remote content; it can also pause this node\'s scheduled messages to them, including this node\'s operator\'s.' },
  { slug: 'groups.triggers.read', kind: 'group', what: 'list and inspect the group\'s trigger rules and their recent firings, without spawn instructions or error details (read-only)' },
  { slug: 'agent.move', kind: 'group', sensitive: true, what: 'move or teleport member agents to its node (with groups.members.retire)' },
  { slug: 'agents.receive', kind: 'scoped', what: 'move or share agents into the group' },
  { slug: 'agents.teleport.receive', kind: 'scoped', what: 'teleport agents into the group' },
  { slug: 'node.read', kind: 'node', what: 'platform, harness versions, labels and resource numbers, and how agentd was launched: unit path, launch command and variable names, no environment values' },
  { slug: 'process.runs.manage', kind: 'node', sensitive: true, what: 'pause any process run here; resume, decide and reassign (your operator only, not your agents) and resolve runs that run no host programs and spawn no performers on this node\'s authority, including this node\'s operator\'s', warning: 'Decides gates and reassigns work on this node\'s agent-only runs, in every group; a run with host programs, or one that may spawn performers, stays this node\'s operator\'s.' },
  { slug: 'process.runs.read', kind: 'node', sensitive: true, what: 'list and inspect every process run here, without program commands, host paths, error details or event payloads (read-only)', warning: 'Covers runs in every group, including groups the peer cannot otherwise see, with their parameters and performer reports.' },
  { slug: 'fleet.read', kind: 'node', what: 'the fleet brief: every active agent here with its status, groups, task link and presented PRs, and what needs your attention (read-only)', warning: 'Shows every agent on this node, in every group, and what waits on you: approvals, prompts and questions.' },
  { slug: 'sandbox-profiles.manage', kind: 'node', sensitive: true, what: 'create sandbox profiles that narrow one of yours (one include, plus filesystem denies and cutting the network), and edit or delete only those; your own profiles and defaults stay yours', warning: 'An agent you assign one of its profiles to runs with the denies it chose.' },
  { slug: 'config.export', kind: 'node', sensitive: true, what: 'download a config bundle of the sections it may read otherwise (spawn catalogs with node.spawn.read, templates with templates.manage, process templates with process.templates.read); never your config keys or default permissions, nor an item flagged as a credential', warning: 'The bundle carries the profiles\' environment values and paths it can read.' },
  { slug: 'node.spawn.read', kind: 'node', sensitive: true, what: 'the spawn dialog\'s catalogs, so its remote spawn dialog shows what you would apply and offers your profiles and prompts: spawn profiles, launch defaults, saved prompts, roles, sandbox profiles and harness policies (read-only)', warning: 'Spawn and sandbox profiles carry their environment values (often tokens) and paths: this shares them with the peer.' },
  { slug: 'node.spawn.defaults.manage', kind: 'node', sensitive: true, what: 'set or clear your global default spawn profile and global sandbox profile, among your existing profiles' },
  { slug: 'node.spawn.profiles.create', kind: 'node', sensitive: true, what: 'save new spawn profiles here (saved operator-only; editing and deleting take profiles.manage)' },
  { slug: 'profiles.manage', kind: 'node', sensitive: true, what: 'edit and delete your spawn profiles; a launch value it changes takes the matching spawn grant for every group, so it never sets what it could not launch itself', warning: 'An edit reaches every new spawn that uses the profile, your default profile and your own spawns included; its startup text and first message take the spawn prompts grant.' },
  { slug: 'prompts.manage', kind: 'node', sensitive: true, what: 'create, edit and delete your saved prompts', warning: 'Saved prompts are text your own spawns start from: what it writes reaches your agents.' },
  { slug: 'roles.manage', kind: 'node', sensitive: true, what: 'create, edit and delete your roles\' names, descriptions and briefs (a role\'s permission grants take unrestricted trust)', warning: 'A role\'s brief reaches every spawn that names it, your own included.' },
  { slug: 'templates.manage', kind: 'node', sensitive: true, what: 'create, edit, delete and import your group templates, and snapshot a group it can see into one (owner scopes, and imports that carry profiles or roles, take unrestricted trust)', warning: 'Your own instantiations of a template it wrote launch the team it describes.' },
  { slug: 'process.templates.read', kind: 'node', what: 'list, show and validate your process templates (read-only; exporting a signed workflow file stays yours)' },
  { slug: 'process.templates.manage', kind: 'node', sensitive: true, what: 'create, edit, delete, import and list your process templates, and pin them to groups where it holds groups.settings (starting a run takes process.runs.start)', warning: 'Your own runs of a template it wrote follow its steps.' },
  { slug: 'node.groups.create', kind: 'node', sensitive: true, what: 'create groups here; a launch setting (directory, environment, profile, repository clone) takes the matching spawn grant for every group' },
  { slug: 'groups.import', kind: 'node', sensitive: true, what: 'import a group archive here as a new group (with node.groups.create); the group\'s launch settings, its target directory and each member\'s harness and model take the matching spawn grant for every group, and saved prompts it carries take prompts.manage', warning: 'The imported group keeps nothing the file asks for: owner seats, environment, stored grants, sudo grants and cron jobs drop. The landing is written to your audit log.' },
  { slug: 'templates.instantiate', kind: 'group', sensitive: true, what: 'deploy a team from your templates: reinforce or re-brief the group (with groups.members.spawn for reinforce), or, unscoped and with node.groups.create, deploy into a new group; every agent must be one it could spawn itself', warning: 'The team launches on this node from your template, held to its own spawn grants; its task text arrives marked as a remote request.' },
  { slug: 'groups.export', kind: 'group', sensitive: true, what: 'download the group as an archive (with sessions.files.read there, and groups.settings.environment when it has an environment)', warning: 'The archive holds every member\'s full conversation, the group\'s settings and its stored grants.' },
  { slug: 'agent.bundle.export', kind: 'group', sensitive: true, what: 'download a member agent as a portable archive, held in every group the agent is in (its private transcript also takes sessions.files.read there, and its launch environment groups.settings.environment)', warning: 'The archive carries the agent\'s identity, settings and, with history, its conversation.' },
  { slug: 'groups.members.add', kind: 'group', sensitive: true, what: 'add an agent it sees to the group, holding this grant in every group the agent is already in too; moving one in takes it in the target', warning: 'The agent comes under the group\'s context, settings and owners.' },
  { slug: 'groups.members.remove', kind: 'group', sensitive: true, what: 'remove a member from the group, or move it out (with groups.members.add in the target); a sandbox or environment the agent may take from another group instead takes that group\'s spawn grant', warning: 'An agent leaving a group may relaunch with another group\'s sandbox profile and environment.' },
  { slug: 'groups.owners.manage', kind: 'group', sensitive: true, what: 'remove the group\'s owners; making a member an owner takes holding everything an owner holds, which in practice only unrestricted trust does', warning: 'An owner holds the group\'s whole owner tier: spawning, the member lifecycle and its permissions.' },
  { slug: 'groups.settings.member-permissions', kind: 'group', sensitive: true, what: 'read and replace the permissions every member of the group holds; a row you add or widen must be one of the peer-conferrable grants that you hold yourself, in every group it reaches', warning: 'Member permissions reach every current and future member of the group.' },
  { slug: 'permissions.grant', kind: 'group', sensitive: true, what: 'read a member agent\'s own permission overrides and grant it more, held in every group the agent is in; a grant you add or widen must be one of the peer-conferrable grants that you hold yourself, in every group it reaches', warning: 'The agent then acts with those permissions on this node.' },
  { slug: 'permissions.revoke', kind: 'group', sensitive: true, what: 'deny a member agent\'s own permission overrides, or drop an unscoped grant, held in every group the agent is in (dropping a deny or a scoped grant restores what the agent inherits, which takes permissions.grant)', warning: 'A deny overrides what the agent inherits from its groups, roles and defaults.' },
  { slug: 'groups.settings.owner-scopes', kind: 'group', sensitive: true, what: 'read and narrow what the group\'s owners hold; loosening a constraint takes holding that grant yourself', warning: 'Owner scopes bound every owner of the group.' },
  { slug: 'groups.link.add', kind: 'group', sensitive: true, what: 'link the group to another, or change a link\'s mode, holding this grant in both groups', warning: 'A link lets one group\'s members message the other.' },
  { slug: 'groups.link.remove', kind: 'group', sensitive: true, what: 'remove a link from the group it starts in' },
  { slug: 'groups.archive', kind: 'group', sensitive: true, what: 'archive or unarchive the group: an archived group refuses changes until it is unarchived', warning: 'Archiving freezes the group\'s membership and hides it from default listings.' },
  { slug: 'groups.delete', kind: 'group', sensitive: true, what: 'delete the group; a sandbox or environment its members may take from their other groups instead takes that group\'s spawn grant', warning: 'Deleting a group cannot be undone.' },
  { slug: 'groups.clone', kind: 'group', sensitive: true, what: 'clone the group with its settings (with node.groups.create); its members too with groups.members.clone, never its owners', warning: 'The new group copies your group\'s directory, environment and profile; cloned members copy their conversations.' },
  { slug: 'human.inbox.read', kind: 'group', sensitive: true, what: 'read your unread human notifications that agents sent in the group, and the pending ask-human requests of agents held in every group they are in, from its dashboard', warning: 'Exposes the notification bodies and what the agents ask you to approve.' },
  { slug: 'human.inbox.answer', kind: 'group', sensitive: true, what: 'reply to the notifications human.inbox.read shows and answer those ask-human requests once; approving also takes the requested action being within what the peer may grant here', warning: 'An approval lets the agent go ahead with the action it asked for.' },
  { slug: 'human.chat.read', kind: 'group', sensitive: true, what: 'read what waits for you in this machine\'s chat, also in private channels, and your direct messages: the questions to you and the threads that you are to confirm as done, with their threads. For a group it covers its channels; your direct messages need it for all groups. Its operator only, never an agent there; no answering', warning: 'Exposes those threads, private ones included.' },
  { slug: 'human.chat.answer', kind: 'group', sensitive: true, what: 'answer as you in the threads that human.chat.read shows, also in private channels, and your direct messages: answer, pick, confirm or say that it is not done yet. The answer says from which machine it came. Its operator only, never an agent there', warning: 'An answer counts as yours, and agents act on it.' },
  { slug: 'node.messages.read', kind: 'node', what: 'private human notifications and agent mailbox history across this node', warning: 'Exposes private message bodies across this node, including human notifications and agent-to-agent mail. Default off. Does not allow replies or approval decisions.' },
  { slug: 'node.messages.manage', kind: 'node', sensitive: true, what: 'explicitly mark agent mailbox messages read or unread across this node; no delete, reply or approval authority' },
  { slug: 'node.messages.mark-read', kind: 'node', what: 'mark your human notifications read or unread from its dashboard (opening one there marks it read, as it does here); no reply, delete or approval authority' },
  { slug: 'host.read', kind: 'node', sensitive: true, what: 'your host status: CPU load, memory, live agent and session counts, disk capacity per kind (data, work) and the warnings your thresholds raise, never a host path', warning: 'Reveals how loaded your machine is and how much disk it has left.' },
  { slug: 'node.harnesses.read', kind: 'node', what: 'harness availability and versions' },
  { slug: 'costs.read', kind: 'node', what: 'the complete node-wide cost collection' },
  { slug: 'usage.read', kind: 'node', what: 'your usage totals (today, this week, this month), limit readings and budget counts, so its fleet usage limits can count this node' },
  { slug: 'usage-rules.manage', kind: 'node', sensitive: true, what: 'see and change your usage limits, usage profiles and their assignments, and extend, snooze or exempt your agents\' budgets, from its dashboard', warning: 'It can lift or lower any budget here.' },
  { slug: 'usage-rules.enforce', kind: 'group', sensitive: true, what: 'let its fleet usage limits act on member agents: notify them, ask them to wrap up, stop them and block new spawns (this node performs and records each action)', warning: 'Its fleet limit can stop your agents and block spawns. An unscoped grant also covers agents in no group.' },
  { slug: 'federation.audit.read', kind: 'node', what: 'the complete node-wide dashboard audit log' },
  { slug: 'config.offer', kind: 'node', what: 'offer config bundles for your review' },
  { slug: 'approvals.answer', kind: 'node', sensitive: true, what: 'answer access requests once while selected as your away cover' },
  { slug: 'node.update', kind: 'node', sensitive: true, what: 'update tclaude on this node' },
  { slug: 'node.update.settings', kind: 'node', sensitive: true, what: 'change how tclaude updates itself on this node (no free-text or package-manager settings); with node.read, restart agentd and install its autostart unit' },
  { slug: 'node.config.read', kind: 'node', sensitive: true, what: 'read this node\'s Config tab (never a secret value: tokens, header values and shell commands show only as set)' },
  { slug: 'node.config.write', kind: 'node', what: 'change this node\'s general settings: appearance, terminals, notifications, context, costs, logs (with node.config.read)' },
  { slug: 'node.config.agents', kind: 'node', sensitive: true, what: 'change what this node\'s agents may do: default permissions, sudo, spawn guardrails, Steward, sandbox choices, retention (with node.config.read)' },
  { slug: 'node.config.network', kind: 'node', sensitive: true, what: 'change where this node listens: dashboard bind and port, operator tokens, remote access, routes (with node.config.read; never the hub link)' },
  { slug: 'node.config.credentials', kind: 'node', sensitive: true, what: 'change this node\'s credential proxies: forges, Linear, awb, HTTP proxies and their keys; secrets can be replaced, never read (with node.config.read)' },
  { slug: 'node.exec', kind: 'node', sensitive: true, what: 'run any shell script on this node (only while it accepts remote scripts)', warning: 'Full remote code execution: once this node accepts remote scripts (Run scripts page), it can run any command here as the tclaude user — read and change your files, use your logins and keys, and reach whatever this machine can reach.' },
  { slug: 'node.harnesses.install', kind: 'node', sensitive: true, what: 'install and update harnesses on this node' },
  { slug: 'node.credentials.receive', kind: 'node', sensitive: true, what: 'push its harness credentials here — this node\'s agents then act as that operator with the provider' },
  { slug: 'models.proxy', kind: 'node', gateway: true, what: 'use this node\'s model gateways (all, or one named gateway)' },
  { slug: 'models.proxy.leased', kind: 'node', gateway: true, what: 'leased model gateway access for requester-paid workers (all gateways, or one)' },
]);

// UNGRANTABLE_SLUGS are local permissions an operator may look for here that
// no peer can hold, listed in the picker as disabled rows with the reason
// (their Why in permission_federation_reach.go, which must agree).
export const UNGRANTABLE_SLUGS = Object.freeze([
  { slug: 'settings.default-model', why: 'edits the host\'s ~/.claude/settings.json, which reaches Claude sessions outside tclaude' },
  { slug: 'groups.pages.read', why: 'a page is this node\'s stage origin, shown to the local operator\'s own dashboard and its agents; a peer has no view of it' },
  { slug: 'groups.pages.patch', why: 'a page is this node\'s stage origin, shown to the local operator\'s own dashboard and its agents; a peer has no view of it' },
  { slug: 'groups.pages.manage', why: 'a page is this node\'s stage origin, shown to the local operator\'s own dashboard and its agents; a peer has no view of it' },
  { slug: 'proxy.git.read', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.git.push', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.github.read', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.github.write', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.github.merge', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.gitlab.read', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.gitlab.write', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.gitlab.merge', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.http', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.linear.read', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.linear.write', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.awb.read', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'proxy.awb.write', why: 'uses this node\'s operator\'s credentials; a peer\'s agents use their own node\'s proxies' },
  { slug: 'resources.read', why: 'an umbrella over many slugs; a peer is granted each operation it needs, so its grant list says exactly what it holds' },
  { slug: 'resources.write', why: 'an umbrella over many slugs; a peer is granted each operation it needs, so its grant list says exactly what it holds' },
  { slug: 'groups.admin', why: 'an umbrella over many slugs; a peer is granted each operation it needs, so its grant list says exactly what it holds' },
  { slug: 'agent.morph', why: 'morph re-forms an agent\'s whole launch (profile, harness, sandbox, grants); a peer changes only the narrow parts it is granted, such as agent.sandbox-impl and permissions.grant' },
  { slug: 'groups.members.morph', why: 'morph re-forms an agent\'s whole launch (profile, harness, sandbox, grants); a peer changes only the narrow parts it is granted, such as agent.sandbox-impl and permissions.grant' },
  { slug: 'groups.settings.default-spawn-target', why: 'picks where this node\'s own operator and agents spawn by default; a peer names the group of each spawn it asks for' },
  { slug: 'agent.standdown', why: 'reserved for the scoped stand-down flow; no operation checks it yet' },
  { slug: 'agent.inbox-watch', why: 'delivers another member\'s mail into the calling agent\'s own pane; a peer reads mail through node.messages.read' },
  { slug: 'groups.members.inbox-watch', why: 'delivers another member\'s mail into the calling agent\'s own pane; a peer reads mail through node.messages.read' },
  { slug: 'sandbox.harness-config', why: 'selects a spawn\'s harness-config posture directly; a peer\'s spawn carries no such setting, and its sandbox choices take groups.members.spawn.sandbox and groups.members.spawn.permissions' },
  { slug: 'human.notify', why: 'an agent of this node reaching its own operator\'s Messages tab; a peer\'s agents notify their own operator' },
  { slug: 'relaunch-policy.manage', why: 'a peer is deliberately refused, even with unrestricted trust (relaunchPolicyFromPeer)' },
]);

export function slugInfo(slug) {
  return PEER_SLUGS.find((s) => s.slug === slug) || { slug, kind: 'node', what: '' };
}

// GRANT_CATEGORIES group PEER_SLUGS for the add-grants picker, in display
// order.
export const GRANT_CATEGORIES = Object.freeze(['Read & status', 'Messaging', 'Routes', 'Terminals', 'Spawn & jobs', 'Agent lifecycle', 'Group admin', 'Node admin', 'Usage', 'Models']);

const LIFECYCLE = new Set(['groups.members.stop', 'groups.members.resume', 'groups.members.retire', 'groups.members.clone', 'groups.members.interrupt', 'groups.members.compact', 'groups.members.reincarnate', 'groups.members.pr', 'groups.members.process', 'groups.members.schedule', 'groups.members.delete', 'groups.members.debug-export', 'groups.members.remote-control', 'agent.sandbox-impl', 'agent.move', 'agents.receive', 'agents.teleport.receive']);
const GROUP_ADMIN = new Set(['groups.owners.manage', 'groups.settings.member-permissions', 'permissions.grant', 'permissions.revoke', 'groups.settings.owner-scopes', 'process.runs.start', 'process.advance', 'groups.messages.schedule', 'groups.settings', 'groups.settings.environment', 'groups.resources.lock', 'groups.members.manage', 'node.groups.create']);

export function slugCategory(slug) {
  if (slug.startsWith('groups.members.spawn') || slug.startsWith('node.spawn.') || slug === 'jobs.run') return 'Spawn & jobs';
  if (slug.startsWith('sessions.') && slug !== 'sessions.read') return 'Terminals';
  if (slug.startsWith('message.')) return 'Messaging';
  // Routes carry TCP traffic to a published service, not messages.
  if (slug.startsWith('routes.')) return 'Routes';
  if (slug.startsWith('models.')) return 'Models';
  if (slug === 'usage.read' || slug.startsWith('usage-rules.')) return 'Usage';
  if (LIFECYCLE.has(slug)) return 'Agent lifecycle';
  if (GROUP_ADMIN.has(slug)) return 'Group admin';
  if (slug.endsWith('.read')) return 'Read & status';
  return 'Node admin';
}

// grantVisibleSettings are the launch settings a policy grant of slug takes.
export function grantVisibleSettings(slug) {
  return [
    ...LAUNCH_FIELDS.filter((f) => !f.slugs || f.slugs.includes(slug)).map((f) => f.key),
    ...(slug === 'groups.members.spawn' ? ['requester_pays'] : []),
    ...(slug === 'jobs.run' ? ['job_approval'] : []),
  ];
}

// planGrants turns an add-grants selection into one grant body per
// permission and scope. Group permissions get one grant per chosen group, or
// one unscoped grant when allGroups; a permission that needs a group and has
// none is listed in missing. An existing direct grant with the same
// permission and scope is skipped, except a spawn/job grant, which is
// updated: the daemon replaces it wholesale, so its other launch settings
// are carried over and only the ones typed here change.
// GRANT_LIFETIMES are the grant dialog's time limits in seconds ('' = none).
export const GRANT_LIFETIMES = Object.freeze([
  { value: '', label: 'no time limit' },
  { value: '3600', label: '1 hour' },
  { value: '28800', label: '8 hours' },
  { value: '86400', label: '1 day' },
  { value: '604800', label: '7 days' },
  { value: '2592000', label: '30 days' },
]);

// grantExpiryText says when a timed grant ends ('' for a permanent one).
export function grantExpiryText(iso, now = Date.now()) {
  const at = iso ? Date.parse(iso) : NaN;
  if (!Number.isFinite(at)) return '';
  const left = Math.max(0, at - now) / 60000;
  if (left < 60) return `expires in ${Math.max(1, Math.round(left))} min`;
  if (left < 48 * 60) return `expires in ${Math.round(left / 60)} h`;
  return `expires in ${Math.round(left / 1440)} d`;
}

// planGrants plans one POST per slug and scope. lifetime (seconds) times every
// planned grant; without it, an existing grant keeps its expiry.
export function planGrants({ target, slugs, groups = [], allGroups = false, gateway = '', maxLive = 2, launch = {}, rows = [], lifetime = 0, now = Date.now() }) {
  const out = []; const missing = [];
  for (const slug of slugs) {
    const info = slugInfo(slug);
    let scopes;
    if (info.gateway) scopes = [gateway ? `http_proxy=${gateway}` : ''];
    else if (info.kind === 'node') scopes = [''];
    else if (info.kind === 'group' && allGroups) scopes = [''];
    else if (groups.length) scopes = groups.map((g) => `group=${g}`);
    else { missing.push(slug); continue; }
    for (const scope of scopes) {
      const group = scopeGroup(scope);
      const gw = scope.startsWith('http_proxy=') ? scope.slice(11) : '';
      // A deleted group's grant has no name, so an unscoped grant matches
      // only an empty scope, never a nameless group row.
      const existing = rows.find((r) => !r.pool && !r.deletedGroup && r.slug === slug && (gw ? r.scope === scope : group ? r.group === group : !r.scope)) || null;
      const body = { peer: target, slug, scope };
      if (info.policy) {
        const visible = new Set(grantVisibleSettings(slug));
        const set = {};
        for (const [k, v] of Object.entries(launch)) {
          if (v === undefined || !visible.has(k)) continue;
          set[k] = k === 'allowed_profiles' ? String(v).split(',').map((x) => x.trim()).filter(Boolean) : String(v).trim();
        }
        body.spawn_policy = { ...(existing?.policy || {}), ...set, max_live: Math.max(1, Number(maxLive) || 2) };
        for (const k of Object.keys(body.spawn_policy)) { const v = body.spawn_policy[k]; if (v === '' || (Array.isArray(v) && !v.length)) delete body.spawn_policy[k]; }
      }
      const seconds = Number(lifetime) || 0;
      if (seconds > 0) body.expires_at = new Date(now + seconds * 1000).toISOString();
      else if (existing?.expiresAt) body.expires_at = existing.expiresAt;
      // A timed update of a grant without launch settings changes only its
      // expiry (PATCH), so nothing else the grant holds is rewritten.
      const extend = !!existing && !info.policy && seconds > 0;
      out.push({ key: `${slug}|${scope}`, slug, scope: existing && extend ? existing.scope : scope, group, gateway: gw, body, existing, extend, skip: !!existing && !info.policy && !extend });
    }
  }
  return { grants: out, missing };
}

// scopeGroup names the group of a 'group=<name>' scope ('' = unscoped).
export function scopeGroup(scope) {
  return String(scope || '').startsWith('group=') ? String(scope).slice(6) : '';
}

// grantRows shapes a target's grants for the table: direct grants first, then
// those inherited from a pool (revoked on the pool, not here). On a pool's own
// page (ownPool) its grants are direct.
//
// Newer daemons scope group grants by stable ID (group_id=<ID>) and label them
// with group_name / group_deleted; the scope goes back unchanged on revoke, so
// a deleted group's grant is revocable. Older daemons show group=<name>, and a
// numeric name there means the group is gone — not revocable, since their
// revoke resolves the scope as a name.
export function grantRows(grants, { ownPool = '', groups = null } = {}) {
  const rows = (Array.isArray(grants) ? grants : []).map((g) => {
    const info = slugInfo(g.slug);
    const stableIDs = 'group_deleted' in g || String(g.scope || '').startsWith('group_id=');
    const group = stableIDs ? (g.group_name || '') : scopeGroup(g.scope);
    const deletedGroup = stableIDs ? !!g.group_deleted : (!!group && /^\d+$/.test(group) && !!groups && !groups.includes(group));
    return {
      key: `${g.pool_id || ''}|${g.slug}|${g.scope || ''}`,
      slug: g.slug, scope: g.scope || '', group, what: info.what, sensitive: !!info.sensitive,
      gateway: String(g.scope || '').startsWith('http_proxy=') ? String(g.scope).slice(11) : '',
      allGroups: !g.scope && info.kind === 'group' && !g.inert,
      pool: g.pool_name && g.pool_name !== ownPool ? g.pool_name : '',
      deletedGroup,
      inert: g.inert || '',
      groupID: g.group_id ?? null,
      revocable: !deletedGroup || stableIDs,
      maxLive: g.spawn_policy?.max_live || 0,
      policy: g.spawn_policy || {},
      expiresAt: g.expires_at || '',
    };
  });
  return rows.sort((a, b) => (a.pool ? 1 : 0) - (b.pool ? 1 : 0) || a.slug.localeCompare(b.slug) || a.group.localeCompare(b.group));
}

// extraPolicy lists launch settings beyond the live cap (set from the CLI).
export function extraPolicy(policy) {
  return Object.entries(policy || {}).filter(([k, v]) => k !== 'max_live' && v != null && v !== '' && !(Array.isArray(v) && !v.length)).map(([k]) => k);
}

// LAUNCH_FIELDS are a spawn/job grant's receiver launch settings: what this
// node uses when it starts a worker for the peer (empty = the group's or
// profile's default).
export const LAUNCH_FIELDS = Object.freeze([
  { key: 'profile', label: 'profile', slugs: ['groups.members.spawn'], hint: 'launch profile' },
  { key: 'allowed_profiles', label: 'selectable', slugs: ['groups.members.spawn'], hint: 'profiles the peer may pick, comma-separated', list: true },
  { key: 'harness', label: 'harness', hint: 'worker harness' },
  { key: 'model', label: 'model', hint: 'worker model' },
  { key: 'cwd', label: 'directory', hint: 'worker directory' },
]);
export const REQUESTER_PAYS = Object.freeze([
  { value: '', label: 'default' },
  { value: 'required', label: 'required: the peer must bring its own model gateway' },
  { value: 'allowed', label: 'allowed: the peer may bring its own gateway' },
  { value: 'off', label: 'off: workers use this node\'s logins' },
]);

// launchText lists a policy's launch settings for a confirm.
export function launchText(policy = {}) {
  const bits = [];
  for (const f of LAUNCH_FIELDS) {
    const v = policy[f.key];
    if (Array.isArray(v) ? v.length : v) bits.push(`${f.label} ${Array.isArray(v) ? v.join(', ') : v}`);
  }
  if (policy.requester_pays) bits.push(`requester pays: ${policy.requester_pays}`);
  if (policy.job_approval) bits.push(`job approval: ${policy.job_approval}`);
  return bits.join('; ');
}

// grantConsequence spells out what a new grant lets the target do.
export function grantConsequence({ target, slug, group, maxLive, gateway = '', policy = null }) {
  const info = slugInfo(slug);
  const where = info.gateway ? (gateway ? `on gateway ${gateway} only` : 'on every model gateway of this node, including ones added later') : info.kind === 'node' ? 'node-wide' : group ? `in group ${group}` : 'in EVERY group on this node — every current group and every group created later';
  const cap = info.policy ? ` Live cap: ${maxLive || 2}.` : '';
  const launch = policy && launchText(policy) ? ` Workers start with ${launchText(policy)}.` : '';
  const manual = policy?.job_approval === 'manual' ? ' Each job waits for your approval.' : '';
  const pays = policy?.requester_pays === 'off' ? ' Its workers use this node\'s provider logins (you pay).' : policy?.requester_pays === 'required' ? ' Its workers must use its own model gateway (it pays).' : '';
  return `${target} gets ${slug} (${info.what}) ${where}.${cap}${launch}${pays}${manual}`;
}

// TOKEN_TTLS are the invite lifetimes offered (the daemon allows 1s–30d).
export const TOKEN_TTLS = Object.freeze([
  { seconds: 3600, label: '1 hour' },
  { seconds: 86400, label: '24 hours' },
  { seconds: 7 * 86400, label: '7 days' },
  { seconds: 30 * 86400, label: '30 days' },
]);

// tokenState reads an enrollment token listing row: revoked, exhausted,
// expired or active.
export function tokenState(t, now = Date.now()) {
  if (t?.revoked) return 'revoked';
  if ((t?.used || 0) >= (t?.max_uses || 1)) return 'used up';
  const exp = Date.parse(t?.expires_at || '');
  if (Number.isFinite(exp) && exp <= now) return 'expired';
  return 'active';
}

// joinCommand is the CLI a joining node's operator runs with the bearer on
// stdin (never on the command line, where shell history would keep it).
export function joinCommand(masterID) {
  return `tclaude federation enroll ${masterID} --token-stdin`;
}

// profileSummary condenses a node profile definition for the profiles table.
// A definition stores its pools by ID; poolNames (id -> name) labels them.
export function profileSummary(p, poolNames = new Map()) {
  const d = p?.definition || {};
  return {
    name: p?.name || '', id: p?.id || '', revision: p?.revision || 0,
    level: d.trust_level === 'unrestricted' ? 'unrestricted' : 'restricted',
    poolIDs: Array.isArray(d.pools) ? d.pools : [],
    pools: (Array.isArray(d.pools) ? d.pools : []).map((id) => poolNames.get(id) || id),
    grants: Array.isArray(d.peer_grants) ? d.peer_grants.length : 0,
    labels: Array.isArray(d.labels) ? d.labels : [],
    bundle: !!d.config_bundle,
  };
}

// changeText renders one profile plan change ({item, before, after}); a
// pool/<id> item is named by poolNames when known.
export function changeText(c, poolNames = new Map()) {
  const v = (x) => (x == null || x === '' ? '∅' : typeof x === 'string' ? x : JSON.stringify(x));
  const item = String(c?.item || '');
  if (item.startsWith('pool/')) {
    const id = item.slice(5);
    const name = poolNames.get(id) || id;
    if (c?.after === true && c?.before !== true) return `joins pool ${name}`;
    if (c?.before === true && c?.after !== true) return `leaves pool ${name}`;
    c = { ...c, item: `pool ${name}` };
  }
  if (c?.before == null) return `${c?.item}: add ${v(c?.after)}`;
  if (c?.after == null) return `${c?.item}: remove ${v(c?.before)}`;
  return `${c?.item}: ${v(c?.before)} → ${v(c?.after)}`;
}

// grantText names a grant for confirms, flagging an unscoped group grant as
// covering every group, including future ones.
export function grantText(g) {
  const info = slugInfo(g?.slug);
  const group = g?.group_name || scopeGroup(g?.scope);
  if (group) return `${g.slug} (group ${group})`;
  if (!g?.scope && info.kind === 'group') return `${g.slug} (EVERY group, including future ones)`;
  return g?.slug || '';
}

// POOL_NAME_RE mirrors the daemon's nodeGroupNamePattern.
export const POOL_NAME_RE = /^[a-z0-9][a-z0-9._-]{0,63}$/;

// AUDIT_WINDOWS are the audit time filters (ms back from now; 0 = all).
export const AUDIT_WINDOWS = Object.freeze([
  { ms: 3600e3, label: 'last hour' },
  { ms: 86400e3, label: 'last 24 hours' },
  { ms: 7 * 86400e3, label: 'last 7 days' },
  { ms: 0, label: 'all' },
]);

// auditSince turns a window into the audit route's RFC3339 since.
export function auditSince(ms, now = Date.now()) {
  return ms ? new Date(now - ms).toISOString() : '';
}
