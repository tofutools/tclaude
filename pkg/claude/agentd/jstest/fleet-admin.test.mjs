import test from 'node:test'; import assert from 'node:assert/strict';
import { comboKeys, comboChoose, comboLabels, comboPick } from './combobox-helpers.mjs';
import { createPreactHarness } from './preact-harness.mjs';
import { holdClock, pass } from './held-clock.mjs';

const FP_FORGE = 'k7q2-mx9d-4hpa-zz31-0e8c';
const FP_NEW = 'w5ze-a3nq-9c1b-77f0-d2aa';
let s_transition = null;
let s_hubAdmin = true;
let s_hubGenFails = 0;
// s_hubOthers: the hub has admins, none of them this node.
let s_hubOthers = false;
// s_hubRun is the hub's script status: off by default, like a fresh hub.
let s_hubRun = { accept_remote_scripts: false, switch_source: 'flag', can_exec: true, service_user: 'tclaude-hub', limits: { max_script_bytes: 16384, max_timeout_seconds: 3600 } };
const s_hubEcho = () => !!globalThis.window?.__hubEchoOther;
let s_rotation = { hop_count: 1, pending: false };
// s_remote, when set, is the peers' catalogs (status.remote).
let s_remote = null;
const status = () => ({
  enabled: true, instance_id: 'inst_self', name: 'desk', fingerprint: 'self-fp-0000', hub_url: 'wss://hub.example', hub: { state: 'connected' },
  peers: [
    { instance_id: 'inst_forge', label: 'forge', name: 'forge', fingerprint: FP_FORGE, trusted: true, online: true, level: 'restricted', last_seen: '0001-01-01T00:00:00Z', ...(s_transition ? { identity_transition: s_transition } : {}) },
    { instance_id: 'inst_lab', label: 'lab', trusted: true, online: false, level: 'unrestricted', last_seen: '2026-10-09T20:00:00Z' },
    { instance_id: 'inst_carol', name: 'Carol@Buildbox', fingerprint: FP_NEW, trusted: false, online: true },
  ],
  peer_grants: [{ peer: 'inst_forge', slug: 'message.direct' }, { peer: 'inst_forge', slug: 'groups.roster.read', scope: 'ops' }],
  ...(s_remote ? { remote: s_remote } : {}),
});

test('adminView splits trusted from waiting instances, with grants and pools per peer', async (t) => {
  const harness = await createPreactHarness(t);
  const m = await harness.importDashboardModule('js/fleet-admin-model.js');
  const v = m.adminView(status(), { pools: [{ name: 'rigs', members: [{ instance_id: 'inst_lab' }] }] });
  assert.equal(v.self.fingerprint, 'self-fp-0000'); assert.equal(v.self.hubState, 'connected');
  assert.deepEqual(v.trusted.map((r) => r.id), ['inst_forge', 'inst_lab']);
  assert.deepEqual(v.waiting.map((r) => r.id), ['inst_carol']);
  assert.deepEqual(v.trusted[0].grants, { total: 2, nodeWide: 1, scoped: 1 });
  assert.equal(v.trusted[0].lastSeen, null, 'a zero time is not a last-seen time');
  assert.deepEqual(v.trusted[1].pools, ['rigs']);
  assert.equal(m.adminView(null), null);
  assert.deepEqual(m.trustBody({ instance: 'i', profile: 'p', level: 'unrestricted', previewToken: 't' }), { instance: 'i', profile: 'p', preview_token: 't' }, 'a profile decides the level');
  assert.deepEqual(m.trustBody({ instance: 'i', level: 'unrestricted', confirmFingerprint: FP_NEW }), { instance: 'i', level: 'unrestricted', confirm_fingerprint: FP_NEW });
  assert.match(m.UNRESTRICTED_CONSEQUENCE, /every peer permission on all groups/);
  assert.match(m.UNRESTRICTED_CONSEQUENCE, /created later/);
});

test('actions call the local /api/federation routes and surface the daemon error code', async (t) => {
  const harness = await createPreactHarness(t);
  const { createFleetAdminActions, FleetAdminError } = await harness.importDashboardModule('js/fleet-admin-actions.js');
  const calls = [];
  const fetchImpl = async (url, init) => {
    calls.push([init.method, url, init.body ? JSON.parse(init.body) : null]);
    if (url.endsWith('untrust')) return { ok: false, status: 404, json: async () => ({ error: 'no such peer', code: 'not_found' }) };
    return { ok: true, status: 200, json: async () => ({ ok: true }) };
  };
  const a = createFleetAdminActions({ fetchImpl });
  await a.previewTrust({ instance: 'inst_carol', noDefaultProfile: true });
  await a.setHubEnabled(false);
  await assert.rejects(a.untrust('inst_x'), (e) => e instanceof FleetAdminError && e.code === 'not_found' && e.status === 404);
  assert.deepEqual(calls, [
    ['POST', '/api/federation/peers/trust', { instance: 'inst_carol', no_default_profile: true, preview: true }],
    ['POST', '/api/federation/config', { enabled: false }],
    ['POST', '/api/federation/peers/untrust', { instance: 'inst_x' }],
  ]);
});

function fakeTimers() {
  const queue = []; let seq = 0;
  return { queue, setTimeout(fn, ms) { const id = ++seq; queue.push({ id, fn, ms }); return id; }, clearTimeout(id) { const i = queue.findIndex((q) => q.id === id); if (i >= 0) queue.splice(i, 1); } };
}

let s_output = [];
let s_viewers = [];
// s_landing, when set, answers an agent import with the landing it resolves.
let s_landing = null;
let s_subscription = { set: false };

async function setup(t, { preview = { instance_id: 'inst_carol', fingerprint: FP_NEW, level: 'restricted', profile: null, plan: null }, statusFn = status } = {}) {
  const harness = await createPreactHarness(t);
  const [stateMod, island] = await Promise.all([harness.importDashboardModule('js/fleet-state.js'), harness.importDashboardModule('js/fleet-admin-island.js')]);
  const activeTab = harness.signals.signal('groups');
  const state = stateMod.createFleetState({ activeTab });
  const log = []; const toasts = []; const confirms = [];
  const actions = {
    status: async () => { log.push(['status']); return statusFn(); },
    pools: async () => [],
    previewTrust: async (o) => { log.push(['preview', o]); return preview; },
    trust: async (o) => { log.push(['trust', o]); return { ok: true }; },
    messagesOnly: async (link) => { log.push(['messagesOnly', link.id]); return { ok: true }; },
    untrust: async (id) => { log.push(['untrust', id]); return { ok: true }; },
    previewUntrust: async (id) => { log.push(['previewUntrust', id]); return { stops: { items: [], older: false } }; },
    setHubEnabled: async (on) => { log.push(['hub', on]); return { ok: true }; },
    grants: async (target) => { log.push(['grants', target]); return target === 'inst_forge' ? [
      { peer: 'inst_forge', slug: 'groups.presence.read', scope: '' },
      { peer: 'inst_forge', slug: 'groups.roster.read', scope: 'group=ops' },
      { peer: 'inst_forge', slug: 'routes.consume', scope: '', pool_id: 'p1', pool_name: 'rigs' },
    ] : []; },
    grant: async (body) => { log.push(['grant', body]); return { ok: true, warnings: ['WARNING: unscoped peer grant covers every active group, including future groups'] }; },
    revoke: async (body) => { log.push(['revoke', body]); return { ok: true }; },
    profiles: async () => ({ profiles: [{ id: 'prof_1', name: 'test-rig', revision: 3, definition: { trust_level: 'restricted' } }, { id: 'prof_2', name: 'ops-full', revision: 1, definition: { trust_level: 'unrestricted' } }], default: null }),
    tokens: async () => [
      { id: 'tok_live', used: 0, max_uses: 2, revoked: false, expires_at: '2099-01-01T00:00:00Z' },
      { id: 'tok_old', used: 1, max_uses: 1, revoked: false, expires_at: '2099-01-01T00:00:00Z' },
    ],
    enrollments: async () => [{ direction: 'issuer', token_id: 'tok_old', peer: 'inst_forge', retired: false }],
    createToken: async (o) => { log.push(['createToken', o]); return { token: 'tcle1.SECRET', claims: { profile_name: 'test-rig', expires_at: '2099-01-02T00:00:00Z' }, master_fingerprint: 'self-fp-0000', uses: o.uses }; },
    revokeToken: async (id) => { log.push(['revokeToken', id]); return { ok: true }; },
    enrollPreview: async (o) => { log.push(['enrollPreview', o]); return { claims: { master: 'inst_carol', profile_name: 'worker', profile_id: 'prof_x', profile_revision: 2, trust_level: 'unrestricted', expires_at: '2099-01-01T00:00:00Z' }, preview_token: 'pv1', master_fingerprint: FP_NEW, node_fingerprint: 'self-fp-0000', consent: 'Running enroll trusts the pinned master.' }; },
    enroll: async (o) => { log.push(['enroll', o]); return { accepted: true }; },
    becomeNode: async (o) => { log.push(['becomeNode', o]); return { accepted: true }; },
    moves: async () => { log.push(['moves']); return [
      { id: 'm1', direction: 'out', teleport: false, peer: 'inst_forge', source_agent: 'agt_aaaaaaaaaaaaaaaa', group: 'ops', state: 'awaiting_confirmation', expires_at: '2099-01-01T00:00:00Z' },
      { id: 'm2', direction: 'in', teleport: true, peer: 'inst_forge', source_agent: 'agt_bbbbbbbbbbbbbbbb', target_agent: 'agt_cccccccccccccccc', group: 'rigs', state: 'complete', expires_at: '2026-10-09T00:00:00Z' },
      { id: 'm3', direction: 'out', teleport: true, peer: 'inst_lab', source_agent: 'agt_dddddddddddddddd', group: 'ops', state: 'retiring', expires_at: '2099-01-01T00:00:00Z' },
    ]; },
    moveAgent: async (body) => { log.push(['moveAgent', body]); if (!body.allow_flagged) { const e = new Error('suspected credentials'); e.status = 422; e.code = 'flagged_credentials'; e.body = { findings: [{ kind: 'aws_key', count: 1 }] }; throw e; } return { offer: { offer: { id: 'off_mv', move: {} } } }; },
    abandonMove: async (id) => { log.push(['abandon', id]); return { id, state: 'abandoned' }; },
    teleport: async () => ({ disabled: false }),
    setTeleport: async (disabled) => { log.push(['teleport', disabled]); return { disabled }; },
    audit: async (o) => { log.push(['audit', o]); return Array.from({ length: o.limit === 200 ? 200 : 3 }, (_, i) => ({ id: `a${i}`, at: '2026-10-10T10:00:00Z', source: 'remote', direction: i % 2 ? 'out' : 'in', peer: 'inst_forge', kind: 'mail.send', actor: 'agt_x', status: i === 0 ? 403 : 200 })); },
    createPool: async (n) => { log.push(['createPool', n]); return { ok: true }; },
    deletePool: async (n) => { log.push(['deletePool', n]); return { ok: true }; },
    addPoolMember: async (n, p) => { log.push(['addPoolMember', n, p]); return { ok: true }; },
    removePoolMember: async (n, p) => { log.push(['removePoolMember', n, p]); return { ok: true }; },
    setDefaultProfile: async (n) => { log.push(['setDefaultProfile', n]); return { profile_id: n }; },
    deleteProfile: async (n) => { log.push(['deleteProfile', n]); return { ok: true }; },
    spawnRequests: async () => { log.push(['spawnRequests']); return [
      { id: 7, from: 'ada@forge', instance: 'inst_forge', group: 'ops', name: 'fixer', role: 'dev', brief: 'Fix the flaky deploy test', status: 'pending', chat: { channel: 'ch:ops/main', by: 'ada@forge' }, credentials: 'proxy:claude@inst_forge', model_lease: 'lease_1', overrides: { harness: 'codex', model: 'gpt-5', effort: 'high' }, would_drop: ['model'], overrides_allowed: ['effort', 'harness'], created_at: '2026-10-10T09:00:00Z', expires_at: '2099-01-01T00:00:00Z' },
      { id: 6, from: 'ada@forge', instance: 'inst_forge', group: 'ops', brief: 'Bench run', status: 'launching', result_agent: 'agt_late1', created_at: '2026-10-10T08:00:00Z', expires_at: '2099-01-01T00:00:00Z' },
      { id: 5, from: 'bob@lab', instance: 'inst_lab', group: 'ops', brief: 'Old', status: 'denied', reason: 'busy', created_at: '2026-10-09T08:00:00Z', expires_at: '2026-10-12T08:00:00Z' },
    ]; },
    approveSpawn: async (id, o) => { log.push(['approveSpawn', id, o]); return { id, group: 'ops', agent_id: 'agt_new', label: 'fixer', dropped_overrides: ['model'] }; },
    denySpawn: async (id, reason) => { log.push(['denySpawn', id, reason]); return { ok: true }; },
    abandonSpawn: async (id) => { log.push(['abandonSpawn', id]); return { id, status: 'pending', warning: 'a late worker may still appear' }; },
    sendSpawnRequest: async (body) => { log.push(['sendSpawn', body]); return { envelope_id: 'env1', to: 'ops@forge', state: 'queued', hub_connected: true }; },
    outbox: async () => [{ envelope_id: 'env0', to: 'ops@forge', from: 'human operator', subject: 'spawn request', preview: 'Bench run', state: 'failed', attempts: 3, last_error: 'peer offline', updated_at: '2026-10-10T09:00:00Z' }],
    profile: async (n) => { log.push(['profile', n]); return { profile: {}, applied_peers: ['inst_forge'] }; },
    createProfile: async (o) => { log.push(['createProfile', o]); return { id: 'prof_new', name: o.name, revision: 1, definition: o.definition }; },
    saveProfile: async (o) => { log.push(['saveProfile', o]); if (o.revision === 99) { const e = new Error('reload the current profile revision'); e.status = 409; e.code = 'stale_profile'; throw e; } return { ...o, revision: o.revision + 1 }; },
    setHubConfig: async (b) => { log.push(['hubConfig', b]); return { ok: true }; },
    joinPreview: async (code) => {
      log.push(['joinPreview', code]);
      if (code.includes('BAD')) { const e = new Error('invalid join code: it is cut short or altered'); e.code = 'invalid_join_code'; throw e; }
      return {
        hub_url: 'wss://hub.home:8470', space: 'home', invite: true, expires_at: '2026-10-18T12:00:00Z', expired: code.includes('OLD'),
        ca: [{ subject: 'hub.home', sha256: 'AB:CD:EF', not_after: '2027-01-01T00:00:00Z', self_signed: true }],
        current: code.includes('MOVE') ? { hub_url: 'wss://hub.example', enabled: true, name: 'desk' } : { enabled: false, name: 'desk' },
      };
    },
    join: async (code, name) => { log.push(['join', code, name]); return { joined: true }; },
    peerReach: async () => ({ rows: [{ kind: 'group', group: 'ops', slug: 'message.direct', peers: ['inst_forge/builders', 'inst_lab/ci'] }, { kind: 'agent', agent_id: 'agt_x', title: 'scout', slug: 'message.direct', peers: ['inst_forge'] }] }),
    setPeerReach: async (b) => {
      log.push(['peerReach', b]);
      if (b.target === 'agt_a1') { const e = new Error('ada holds message.direct everywhere on this node, and one grant of a slug holds either local or peer scope; give the peer reach to a group it is in instead'); e.code = 'peer_reach_conflict'; e.status = 409; throw e; }
      return { rows: [], warnings: b.group === 'build' ? ['ada has its own grant of message.direct, which takes precedence over group build\'s; give it this peer group directly'] : [] };
    },
    nodeLabels: async () => ['gpu', 'ci'],
    hubStatus: async () => {
      if (s_hubGenFails > 0) { s_hubGenFails -= 1; const e = new Error('admin generation changed; retry explicitly'); e.code = 'admin_generation'; e.status = 409; throw e; }
      return ({ hub_id: 'hub_7k', hub_url: 'wss://hub.example', hub_version: 'v0.43.0', connected: true, admin: s_hubAdmin, admin_count: s_hubAdmin ? 2 : s_hubOthers ? 1 : 0, my_capabilities: ['hub.admissions.manage', 'hub.settings.manage', 'hub.admins.manage'], bootstrap_claimable: !s_hubAdmin && !s_hubOthers })
    },
    hubClaim: async (token) => { log.push(['hubClaim', token]); s_hubAdmin = true; return { ok: true }; },
    hubHealth: async () => ({ connected_instances: 3, streams: 7, goroutines: 140, heap_bytes: 52428800, recent_errors: [{ at: '2026-10-10T09:00:00Z', code: 'stream_reset', message: 'peer inst_lab reset stream 4' }] }),
    hubAdmissions: async () => [
      { instance: 'inst_self', name: 'desk', fingerprint: 'self-fp-0000', spaces: ['ops'], connected: true },
      { instance: 'inst_forge', name: 'forge', fingerprint: FP_FORGE, spaces: ['ops', 'ci'], last_seen: '2026-10-10T08:00:00Z' },
    ],
    admitToHub: async (i, sp) => { log.push(['admit', i, sp]); return { ok: true }; },
    revokeHubAdmission: async (i) => { log.push(['revokeAdmission', i]); return { ok: true }; },
    setHubSpaces: async (i, sp) => { log.push(['spaces', i, sp]); return { ok: true }; },
    hubInvites: async () => [{ token_hash: 'abcdef0123456789', space: 'ops', created_at: '2026-10-10T08:00:00Z', expires_at: '2026-10-11T08:00:00Z', used: false }],
    createHubInvite: async (space, ttl) => { log.push(['invite', space, ttl]); return { token: 'hubinv-SECRET-1', join_code: 'tchj_CODE-1', token_hash: 'ffff', space, expires_at: '2026-10-11T09:00:00Z' }; },
    revokeHubInvite: async (hash) => { log.push(['revokeInvite', hash]); return { ok: true }; },
    hubAdmins: async () => [{ instance: 'inst_self', name: 'desk', fingerprint: 'self-fp-0000', capabilities: ['hub.admissions.manage', 'hub.settings.manage', 'hub.admins.manage'], added_at: '2026-10-01T00:00:00Z' }, { instance: 'inst_lab', name: 'lab', fingerprint: 'lab-fp', capabilities: ['hub.admissions.manage'] }],
    addHubAdmin: async (i, caps) => { log.push(['addAdmin', i, caps]); return { ok: true }; },
    removeHubAdmin: async (i) => { log.push(['removeAdmin', i]); return { ok: true }; },
    hubSettings: async () => [
      { key: 'rotation_window', type: 'duration', unit: 's', min: 60, max: 604800, effective: 600, source: 'flag', boot: 600, restart_required: false, flag_overridden: false },
      { key: 'max_streams_per_instance', type: 'int', min: 1, max: 64, effective: 16, source: 'remote', boot: 8, restart_required: false, flag_overridden: true },
      { key: 'bytes_per_minute', type: 'integer', unit: 'bytes/minute', min: 1024, max: 1 << 30, effective: 8388608, source: 'default', boot: 8388608, restart_required: false, flag_overridden: false },
    ],
    hubRunStatus: async () => s_hubRun,
    hubAudit: async (cursor) => { log.push(['audit', cursor]); return cursor ? { entries: [] } : { entries: [
      { id: 'a1', at: '2026-10-10T09:30:00Z', actor: 'inst_self', kind: 'exec', outcome: 'completed', detail: { exit_code: 0, script: 'uptime\n<b>not markup</b>', script_sha256: 'ab'.repeat(32) } },
      { id: 'a2', at: '2026-10-10T09:20:00Z', actor: 'inst_lab', kind: 'exec', outcome: 'failed', detail: { exit_code: 1, script_sha256: 'cd'.repeat(32), redacted: true } },
      { id: 'a3', at: '2026-10-10T09:10:00Z', actor: 'inst_self', kind: 'update', outcome: 'rolled_back', detail: { from_version: 'v0.43.0', to_version: 'v0.44.0' } },
    ], next_cursor: 'a3' }; },
    patchHubSettings: async (o) => { log.push(['settings', o]); return { ok: true }; },
    recoverHubIdentity: async (old, nw, fp) => { log.push(['recover', old, nw, fp]); return { old: { instance: old, name: 'lost', fingerprint: 'old-fp', spaces: ['ops'] }, replacement: null, new: nw, new_fingerprint: s_hubEcho() ? 'aaaa-bbbb-cccc-dddd-eeee-ffff-gg' : 'abcd-efgh-ijkl-mnop-qrst-uvwx-yz', applied: !!fp, warning: 'The old instance held admin; it is not transferred.' }; },
    revokeOldHubIdentity: async (i, fp) => { log.push(['revokeOld', i, fp]); return { instance: i, fingerprint: 'zyxw-vuts-rqpo-nmlk-jihg-fedc-ba', applied: !!fp, warning: '' }; },
    hubLogs: async (cursor) => { log.push(['logs', cursor]); return cursor === 'c2' ? { entries: [], next_cursor: 'c2' } : cursor ? { entries: [{ at: '2026-10-10T09:02:00Z', level: 'info', message: 'later line' }], next_cursor: 'c2' }
      : { entries: [{ at: '2026-10-10T09:01:00Z', level: 'warn', message: '<script>alert(1)</script> admission refused' }], next_cursor: 'c1' }; },
    healthPolicy: async (peer) => { log.push(['healthPolicy', peer]); return peer ? { presence: false, resources: true, failures: false, debounce_seconds: 15, disk_free_percent: 5, ram_free_percent: 10, memory_seconds: 120, failure_count: 3, failure_window_seconds: 600, cooldown_seconds: 600 }
      : { presence: true, resources: false, failures: false, debounce_seconds: 15, disk_free_percent: 10, ram_free_percent: 10, memory_seconds: 120, failure_count: 3, failure_window_seconds: 600, cooldown_seconds: 600 }; },
    setHealthPolicy: async (peer, body) => { log.push(['setHealth', peer, body]); return { ...body, presence: body.presence }; },
    setNodeLabels: async (o) => { log.push(['labels', o]); return { ok: true }; },
    identityRotations: async () => { log.push(['rotations']); return { local: s_rotation.pending
      ? { pending: true, chain: [{ new_id: 'inst_old' }, { new_id: 'inst_succ', new_fingerprint: 'succ-fp-1111', activate_at: new Date(Date.now() + 26 * 3600e3).toISOString() }] }
      : { pending: false, chain: [{ new_id: 'inst_old' }] } }; },
    previewRotateIdentity: async () => { log.push(['rotatePreview']); return { instance_id: 'inst_self', fingerprint: 'self-fp-0000', window_seconds: 172800, hop_count: s_rotation.hop_count, hop_limit: 4, pending: s_rotation.pending,
      effects: { successor_linked: true, streams_reconnect: true, pending_sealed_mail_requires_resend: true, issued_model_credentials_revoked: true, requester_paid_leases_revoked: true } }; },
    rotateIdentity: async () => { log.push(['rotate']); s_rotation = { hop_count: s_rotation.hop_count + 1, pending: true }; return { old_id: 'inst_self', new_id: 'inst_succ' }; },
    viewers: async () => s_viewers,
    kickViewer: async (id) => { log.push(['kick', id]); s_viewers = s_viewers.filter((v) => v.id !== id); return { ok: true }; },
    offers: async (dir) => { log.push(['offers', dir]); return dir === 'in' ? [
      { offer: { id: 'off_cfg', type: 'config', bytes: 2048, sha256: 'ab'.repeat(32), expires_at: '2099-01-01T00:00:00Z', summary: 'Config bundle: 3 items' }, peer: 'inst_forge', direction: 'in', state: 'pending' },
      { offer: { id: 'off_mv', type: 'agent', bytes: 9000, sha256: 'cd'.repeat(32), expires_at: '2099-01-01T00:00:00Z', summary: 'Agent ada', group: 'ops', move: { source_agent: 'agt_src' } }, peer: 'inst_forge', direction: 'in', state: 'ready', sender_agent: 'agt_src' },
      { offer: { id: 'off_old', type: 'config', summary: 'old' }, peer: 'inst_lab', direction: 'in', state: 'applied' },
    ] : [{ offer: { id: 'off_out', type: 'config', summary: 'Config bundle: 1 items', expires_at: '2099-01-01T00:00:00Z' }, peer: 'inst_lab', direction: 'out', state: 'declined' }]; },
    fetchOffer: async (o) => { log.push(['fetchOffer', o.offer.id, o.peer]); return { ok: true }; },
    offerContents: async (o) => { log.push(['contents', o.offer.id]); return { type: o.offer.type, entries: [
      { path: 'manifest.json', size: 120, kind: 'json' }, { path: 'history/transcript.jsonl', size: 600000, kind: 'jsonl' }, { path: 'assets/logo.png', size: 2048, kind: 'binary' }, { path: 'notes.md', size: 40, kind: 'text' },
    ] }; },
    offerEntry: async (o, path, offset) => { log.push(['entry', path, offset]);
      if (path === 'manifest.json') return { path, kind: 'json', size: 120, text: '{"name":"ada","harness":"claude"}', truncated: false };
      if (path === 'notes.md') return { path, kind: 'text', size: 40, text: '<img src=x onerror="window.__pwned=1">hi', truncated: false };
      if (path === 'assets/logo.png') return { path, kind: 'binary', size: 2048 };
      return offset === 0 ? { path, kind: 'jsonl', size: 600000, text: '{"role":"user","text":"one"}\n', truncated: true, offset: 0, next_offset: 262144 }
        : { path, kind: 'jsonl', size: 600000, text: '{"role":"assistant","text":"two"}\n', truncated: false, offset };
    },
    downloadOffer: async (o) => { log.push(['download', o.offer.id, o.peer]); },
    importOffer: async (o, body) => {
      log.push(['import', o.offer.id, body]);
      if (o.offer.type === 'agent') {
        const preview = { agent: { name: 'ada', harness: 'claude' }, cwd: body.cwd || '/srv/ada', group: body.group, history: true, unresolved: body.values?.REPO ? [] : [{ name: 'REPO', item: 'paths', field: 'cwd', original: '/home/x/repo' }], warnings: [], security: 'Permissions and ownership are advisory only.', findings: [{ kind: 'api_key', count: 1, locations: ['turn 3'] }], applied: !!body.apply,
          ...(s_landing ? { landing: s_landing(body) } : {}) };
        if (body.apply) return { ...preview, spawn: { agent_id: 'agt_new' } };
        return preview;
      }
      const all = [{ item: 'roles/reviewer', action: 'create', security: true }, { item: 'config/theme', action: 'replace' }, { item: 'templates/t', action: 'unchanged', security: true }];
      const changes = all.filter((c) => !(body.skip || []).includes(c.item));
      return { changes, applied: body.apply ? changes.filter((c) => c.action !== 'unchanged').map((c) => c.item) : [], security_changes: 1 };
    },
    declineOffer: async (o) => { log.push(['decline', o.offer.id, o.peer]); return { state: 'declined' }; },
    offerConfig: async (body) => { log.push(['offerConfig', body]); if (!body.allow_flagged) { const e = new Error('suspected credentials'); e.code = 'flagged_credentials'; e.status = 422; e.body = { flags: [{ item: 'roles/reviewer', field: 'prompt', hint: 'looks like a token' }] }; throw e; } return { offer: {} }; },
    shareAgent: async (body) => { log.push(['shareAgent', body]); return { offer: {}, receiver_decides: true, source_repo: 'git@github.com:tofutools/tclaude.git' }; },
    offerProfile: async (n, peer) => { log.push(['offerProfile', n, peer]); const e = new Error('profile not applied to peer'); e.status = 409; throw e; },
    jobs: async () => { log.push(['jobs']); return [
      { id: 'job_in1', direction: 'in', peer: 'inst_forge', state: 'pending', request: { repo: 'tclaude', ref: 'main', group: 'ops', command: 'go test ./pkg/...', timeout_seconds: 600 }, created_at: '2026-10-10T09:00:00Z' },
      { id: 'job_in2', direction: 'in', peer: 'inst_forge', state: 'unknown', request: { repo: 'tclaude', ref: 'main', group: 'ops', command: 'make' }, result: { state: 'unknown', code: 'daemon_interrupted', exit_code: 1 }, created_at: '2026-10-10T08:00:00Z' },
      { id: 'job_out1', direction: 'out', peer: 'inst_lab', state: 'submitted', request: JSON.stringify({ repo: 'site', ref: 'v2', group: 'web', harness: 'codex', command: 'fix the flaky test' }), created_at: '2026-10-10T07:00:00Z' },
      { id: 'job_out2', direction: 'out', peer: 'inst_lab', state: 'completed', request: { repo: 'site', ref: 'v2', group: 'web', command: 'ls' }, result: { state: 'completed', exit_code: 0, commit: 'abcdef1234567890', logs: { id: 'l1' } }, created_at: '2026-10-10T06:00:00Z' },
    ]; },
    runJob: async (body) => { log.push(['runJob', body]); return body.nodes ? { results: [{ peer: 'inst_forge', status: 200, delivered: true }, { peer: 'inst_lab', status: 403, error: 'peer does not export this group for jobs' }] } : { job: {}, delivered: false }; },
    approveJob: async (id) => { log.push(['approveJob', id]); return { id }; },
    cancelJob: async (id) => { log.push(['cancelJob', id]); return { id }; },
    retryJob: async (id) => { log.push(['retryJob', id]); return { id, delivered: true }; },
    acknowledgeJobStopped: async (id) => { log.push(['ackJob', id]); return { id }; },
    jobOutput: async (id, cursor) => { log.push(['jobOutput', id, cursor]); const r = s_output.shift(); if (r instanceof Error) throw r; return r; },
    jobLogs: async (id) => { log.push(['jobLogs', id]); return { stdout: 'index.html\n', stderr: '', exit_code: 0 }; },
    repos: async () => [{ id: 'r1', name: 'tclaude', revision: 2, enabled: true, definition: { url: 'git@github.com:tofutools/tclaude.git', clone: '/home/me/git/tclaude', groups: [7] } }, { id: 'r2', name: 'old', revision: 4, enabled: false, group_names: ['ops'], definition: { url: 'git@x:old.git', clone: '/srv/old', groups: [1] } }],
    addRepo: async (body) => { log.push(['addRepo', body]); return body; },
    updateRepo: async (name, body) => { log.push(['updateRepo', name, body]); return body; },
    disableRepo: async (name) => { log.push(['disableRepo', name]); return { ok: true }; },
    models: async () => { log.push(['models']); return { disabled: false, gateways: {
      claude: { enabled: true, dialect: 'anthropic', models: ['claude-sonnet-5-5'], daily_requests: 500, daily_tokens: 2000000, peer_daily_requests: 100, peer_daily_tokens: 500000, session_daily_requests: 50, session_daily_tokens: 100000, max_input_tokens: 100000, max_output_tokens: 8000, max_concurrent: 4, requests_per_minute: 30, blocked_peers: ['inst_lab'] },
      openai: { enabled: false, models: [] },
    } }; },
    setModelSwitch: async (o) => { log.push(['modelSwitch', o]); return o; },
    modelGateway: async (name) => { log.push(['modelGateway', name]); return { name, url: 'https://api.anthropic.com', header: 'x-api-key', credential: 'managed', policy: { enabled: true, models: ['claude-sonnet-5-5'], daily_requests: 500, daily_tokens: 2000000, peer_daily_requests: 100, peer_daily_tokens: 500000, session_daily_requests: 50, session_daily_tokens: 100000, max_input_tokens: 100000, max_output_tokens: 8000, max_concurrent: 4, requests_per_minute: 30, max_request_bytes: 1048576, blocked_peers: ['inst_lab'] } }; },
    saveModelGateway: async (name, body) => { log.push(['saveGateway', name, body]); return body; },
    removeModelGateway: async (name) => { log.push(['removeGateway', name]); return { removed: true }; },
    claudeSubscription: async () => { log.push(['claudeSubscription']); return s_subscription; },
    setClaudeSubscription: async (token) => { log.push(['setSubscription', token]); if (!token.startsWith('sk-ant-oat')) throw new Error('paste the token that claude setup-token printed'); s_subscription = { set: true, set_at: '2026-10-19T09:00:00Z' }; return s_subscription; },
    forgetClaudeSubscription: async () => { log.push(['forgetSubscription']); s_subscription = { set: false }; return s_subscription; },
    testModelGateway: async (body) => { log.push(['testGateway', body]); return { ok: true, status: 200, message: 'The key works: the provider lists 2 models.', models: ['claude-haiku-5-5', 'claude-sonnet-5-5'] }; },
    modelLeases: async () => [
      { id: 'lease_aaaaaaaaaaaa1', peer: 'inst_forge', proxy: 'claude', kind: 'requester_paid', worker: 'agt_w1', revoked: false, idle_seconds: 7200, touched_at: '2026-10-10T09:00:00Z' },
      { id: 'lease_bbbbbbbbbbbb2', peer: 'inst_forge', proxy: 'claude', worker: 'agt_w0', revoked: true, touched_at: '2026-10-09T09:00:00Z' },
    ],
    revokeModelLease: async (id) => { log.push(['revokeLease', id]); return { revoked: true }; },
    modelUsage: async (day) => { log.push(['usage', day]); return [
      { proxy: 'claude', peer: 'inst_forge', model: 'claude-sonnet-5-5', charged_tokens: 1200, input_tokens: 1000, output_tokens: 200, status: 200, complete: true },
      { proxy: 'claude', peer: 'inst_forge', model: 'claude-sonnet-5-5', charged_tokens: 300, input_tokens: 300, output_tokens: 0, status: 429, complete: false },
      { proxy: 'claude', peer: 'inst_forge', model: 'claude-sonnet-5-5', charged_tokens: 108000, input_tokens: 0, output_tokens: 0, status: 0, complete: false },
    ]; },
    applyProfile: async (n, o) => { log.push(['applyProfile', n, o]); return { preview_token: 'ptok', changes: [{ item: 'trust_level', before: 'restricted', after: 'unrestricted', security: true }, { item: 'pool/pool_r', before: false, after: true, security: true }], pools: [{ id: 'pool_r', name: 'rigs', live_grants: [{ slug: 'groups.members.spawn', scope: '' }] }], security_changes: 2, conflicts: [] }; },
  };
  const snapshot = harness.signals.signal({ groups: [{ name: 'ops' }, { name: 'build' }], agents: [{ agent_id: 'agt_a1', title: 'ada', online: true }, { conv_id: 'c-no-id', title: 'legacy' }] });
  // Like shellConfirm: a confirmed action resolves to the action's result.
  const confirm = async (opts) => { confirms.push(opts); return opts.action ? opts.action() : true; };
  const timers = fakeTimers();
  const harnessLog = [];
  let workersBusy = false;
  const avail = (name) => ({ schema: 1, harnesses: [
    { name: 'claude', display_name: 'Claude Code', installed: true, version: '2.1.0', latest_version: '2.2.0', update_available: true, version_status: 'known', credential_present: true, usable: true },
    { name: 'codex', display_name: 'Codex', installed: name !== 'inst_forge', version: '0.9.0', update_available: false, version_status: name === 'inst_forge' ? 'not_installed' : 'known', credential_present: null, usable: null },
    { name: 'copilot', display_name: 'Copilot', installed: false, version_status: 'not_installed' },
  ] });
  const scripts = (id) => {
    if (id === 'inst_lab') { const e = new Error('not shared'); e.status = 403; e.code = 'permission_denied'; throw e; }
    if (id === 'inst_forge') return { scripts: [], jobs: [] };
    return { scripts: [
      { name: 'apt', label: 'System packages', has_status: true, has_update: true, update_command: 'sudo apt upgrade -y', state: 'ok', summary: '12 packages pending', update_available: true, checked_at: '2026-10-10T09:00:00Z',
        items: [{ name: 'openssl', current: '3.0.1', latest: '3.0.2', update_available: true }] },
      { name: 'dotfiles', label: 'dotfiles', has_status: true, has_update: false, state: 'ok', summary: '', update_available: false, items: [] },
    ], jobs: [] };
  };
  const harnessActions = {
    availability: async (node, o) => { harnessLog.push(['availability', node.id, o]); if (node.id === 'inst_lab') { const e = new Error('not shared'); e.status = 403; e.code = 'permission_denied'; throw e; } return avail(node.id); },
    operations: async (node) => { harnessLog.push(['operations', node.id]); return { recipes: [{ harness: 'codex', install_command: 'npm install -g @openai/codex@latest', update_command: 'npm install -g @openai/codex@latest' }, { harness: 'claude', install_command: 'npm i claude', update_command: 'claude update' }], modes: ['now', 'when_idle'] }; },
    start: async (node, req) => { harnessLog.push(['start', node.id, req]); if (workersBusy && !req.mode) { const e = new Error('busy'); e.status = 409; e.code = 'harness_workers_busy'; throw e; } return { id: 'job1', action: req.action, harnesses: [req.harness || 'all'], state: 'running', phase: 'installing', started_at: '2026-10-10T10:00:00Z', log: [], results: [] }; },
    job: async (node, id) => { harnessLog.push(['job', node.id, id]); return { id, action: 'install', harnesses: ['codex'], state: 'succeeded', phase: 'done', started_at: '2026-10-10T10:00:00Z', log: [], results: [{ harness: 'codex', state: 'succeeded', credentials: { backup_id: 'b'.repeat(32), copied: true } }], availability: avail('') }; },
    backups: async (node, h) => { harnessLog.push(['backups', node.id, h]); return [{ id: 'a'.repeat(32), harness: h, created_at: '2026-10-09T10:00:00Z', location: '/x' }]; },
    backup: async (node, h) => { harnessLog.push(['backup', node.id, h]); return { receipt: {} }; },
    restore: async (node, h, b) => { harnessLog.push(['restore', node.id, h, b]); return { receipt: {}, availability: avail('') }; },
    push: async (node, h) => { harnessLog.push(['push', node.id, h]); return { receipt: {}, availability: avail('') }; },
    updateScripts: async (node) => { harnessLog.push(['updateScripts', node.id]); return scripts(node.id); },
    checkUpdateScripts: async (node, name) => { harnessLog.push(['checkUpdateScripts', node.id, name]); return scripts(node.id); },
    runUpdateScript: async (node, name) => { harnessLog.push(['runUpdateScript', node.id, name]); return { id: 'sjob1', script: name, state: 'running', started_at: '2026-10-10T10:00:00Z' }; },
  };
  const runLog = [];
  let runSettings = { accept_remote_scripts: false, resource_limits: { memory: '1GiB', pids: 256 }, warning: 'Full remote code execution' };
  const runActions = {
    status: async (node) => { runLog.push(['status', node.id]); return node.hub ? s_hubRun : { accept_remote_scripts: true, resource_limits: {} }; },
    settings: async () => runSettings,
    saveSettings: async (body) => { runLog.push(['save', body]); runSettings = { ...runSettings, ...body }; return runSettings; },
    start: async (node, script, secs) => { runLog.push(['start', node.id, script, secs]); return { id: `j-${node.id}`, node: node.id, state: 'running', exit_code: -1 }; },
    job: async (node, id) => { runLog.push(['job', node.id, id]); return node.id === 'inst_forge'
      ? { id, state: 'failed', exit_code: 2, duration_ms: 1500, stdout_tail: '', stderr_tail: 'no such file' }
      : { id, state: 'completed', exit_code: 0, duration_ms: 320, stdout_tail: 'hello from desk\n', stderr_tail: '' }; },
    fullLog: async (node, id, stream) => { runLog.push(['log', node.id, id, stream]); return 'line 1\nline 2'; },
  };
  const mounted = await harness.mount(harness.html`<${island.FleetAdmin} state=${state} actions=${actions} harnessActions=${harnessActions} runActions=${runActions} confirm=${confirm} toast=${(m) => toasts.push(m)} timers=${timers} remote="" copy=${async () => {}} snapshot=${snapshot} />`);
  const q = (sel) => mounted.container.querySelector(sel);
  const check = async (el) => { el.checked = true; await harness.act(() => harness.fireEvent(el, 'change')); };
  const settle = () => new Promise((r) => setTimeout(r, 25));
  const click = async (el) => { await harness.act(() => el.click()); await harness.act(settle); };
  // Effects run when an act ends, so the first read settles in a second one.
  const show = async () => { await harness.act(() => { activeTab.value = 'fleet-admin'; }); await harness.act(settle); };
  t.after(() => state.dispose());
  return { runLog, harnessLog, harnessActions, setWorkersBusy: (v) => { workersBusy = v; }, harness, show, state, activeTab, actions, log, toasts, confirms, timers, mounted, q, check, click };
}

test('the admin view reads status only while shown and lists trusted and waiting peers', async (t) => {
  // The status poll's jitter must not land on the viewers poll's 5 s, or the
  // count below mistakes one for the other: pin it to its low end (4 s).
  const random = Math.random;
  Math.random = () => 0;
  t.after(() => { Math.random = random; });
  const s = await setup(t);
  assert.equal(s.log.length, 0, 'hidden view reads nothing');
  await s.show();
  assert.deepEqual(s.log, [['status'], ['spawnRequests']], 'the status poll also counts pending spawn requests');
  assert.match(s.mounted.container.textContent, /self-fp-0000/, 'this node\'s fingerprint is shown whole');
  const self = s.q('#fleet-self tbody tr');
  assert.equal(self.dataset.self, 'inst_self');
  assert.match(self.textContent, /desk.*this node/);
  assert.equal(self.querySelectorAll('button').length, 0, 'self has no trust or grants actions');
  assert.equal(s.q('#fleet-trusted').querySelectorAll('tbody tr').length, 2);
  assert.equal(s.q('#fleet-waiting').querySelectorAll('tbody tr').length, 1);
  // The status poll; the live-viewers poll (5 s) runs alongside on Peers.
  assert.equal(s.timers.queue.filter((q) => q.ms !== 5000).length, 1);
  assert.equal(s.timers.queue.find((q) => q.ms !== 5000).ms, 4000, 'the status poll, jittered');
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  await s.harness.act(() => { s.activeTab.value = 'groups'; });
  assert.equal(s.timers.queue.length, 0, 'leaving the view stops both polls');
});

test('Trust previews, shows the full fingerprint, and needs the out-of-band check; unrestricted repeats the consequence', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click(s.q('[data-fa="trust"]'));
  assert.deepEqual(s.log.at(-1), ['preview', { instance: 'inst_carol', noDefaultProfile: false }]);
  assert.match(s.q('#fleet-trust-modal').textContent, new RegExp(FP_NEW), 'the fingerprint the daemon will pin, in full');
  assert.equal(s.q('#fleet-trust-label').value, 'carol-buildbox', 'a valid label is suggested from the reported name');
  assert.equal(s.q('#fleet-trust-submit').disabled, true, 'not before the fingerprint check is confirmed');
  assert.equal(s.q('.fa-consequence'), null);
  await s.check(s.q('input[name="fa-level"]:not(:checked)'));
  assert.match(s.q('.fa-consequence').textContent, /every peer permission on all groups.*created later/);
  await s.check(s.q('#fleet-trust-ack'));
  assert.equal(s.q('#fleet-trust-submit').disabled, false);
  await s.click(s.q('#fleet-trust-submit'));
  assert.deepEqual(s.log.find((l) => l[0] === 'trust'), ['trust', { instance: 'inst_carol', label: 'carol-buildbox', level: 'unrestricted', noDefaultProfile: false, previewToken: '', confirmFingerprint: FP_NEW }]);
  assert.equal(s.q('#fleet-trust-modal'), null, 'closes when done');
});

test('a default profile decides the level and its preview token is sent back', async (t) => {
  const s = await setup(t, { preview: { instance_id: 'inst_carol', fingerprint: FP_NEW, level: 'restricted', profile: { name: 'worker' }, plan: { preview_token: 'tok1', changes: [{}], security_changes: 1 } } });
  await s.show();
  await s.click(s.q('[data-fa="trust"]'));
  assert.match(s.q('#fleet-trust-modal').textContent, /Default profile worker applies/);
  assert.equal(s.q('input[name="fa-level"]'), null, 'no level choice while a profile applies');
  await s.check(s.q('#fleet-trust-ack'));
  await s.click(s.q('#fleet-trust-submit'));
  const sent = s.log.find((l) => l[0] === 'trust')[1];
  assert.equal(sent.previewToken, 'tok1'); assert.equal(sent.level, ''); assert.equal(sent.confirmFingerprint, '');
});

test('Unrestrict and Untrust confirm with the consequence before acting', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="unrestrict"]'));
  assert.match(s.q('#fleet-level-modal').textContent, new RegExp(FP_FORGE));
  assert.match(s.q('#fleet-level-modal .fa-consequence').textContent, /created later/);
  assert.equal(s.q('#fleet-level-submit').disabled, true);
  await s.check(s.q('#fleet-level-ack'));
  await s.click(s.q('#fleet-level-submit'));
  assert.deepEqual(s.log.find((l) => l[0] === 'trust'), ['trust', { instance: 'inst_forge', level: 'unrestricted', confirmFingerprint: FP_FORGE }]);
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="untrust"]'));
  assert.match(s.q('#fleet-untrust-modal').textContent, /grant you gave it \(2\).*as soon as you share the group with it.*Nothing here is known to be set up by forge/s);
  assert.ok(!s.log.some((l) => l[0] === 'untrust'), 'not before it is confirmed');
  await s.click(s.q('#fleet-untrust-submit'));
  assert.equal(s.toasts.at(-1), 'Untrusted forge');
  assert.deepEqual(s.log.find((l) => l[0] === 'untrust'), ['untrust', 'inst_forge']);
  await s.click([...s.mounted.container.querySelectorAll('.fa-identity button')].find((b) => b.textContent === 'Disconnect'));
  assert.match(s.confirms.at(-1).body, /no peer can reach this node/);
  assert.deepEqual(s.log.find((l) => l[0] === 'hub'), ['hub', false]);
});

const ALL = { messages: true, channels: true }; const MAIL = { messages: true, channels: false };
const LINKS = [
  { id: 'xlink_a', group: 'web', remote_group: 'plans', direction: 'in', restricted: ALL, unrestricted: ALL },
  { id: 'xlink_b', group: 'web', remote_group: 'plans', direction: 'out', restricted: ALL, unrestricted: ALL },
  { id: 'xlink_c', group: 'db', remote_group: 'plans', direction: 'in', restricted: MAIL, unrestricted: MAIL },
  { id: 'xlink_d', group: 'docs', remote_group: 'plans', direction: 'in', restricted: ALL, unrestricted: ALL },
  { id: 'xlink_e', group: 'ops', remote_group: 'plans', direction: 'in', restricted: { why: 'unshared' }, unrestricted: ALL },
  { id: 'xlink_f', group: 'ops', remote_group: 'plans', direction: 'out', restricted: { why: 'unconfirmed' }, unrestricted: { why: 'unconfirmed' } },
];

test('Restrict names the links that still open channels here, and sets the ticked ones to messages only', async (t) => {
  const s = await setup(t, { preview: { instance_id: 'inst_lab', level: 'restricted', was: 'unrestricted', links: LINKS } });
  await s.show();
  const open = () => s.click(s.q('[data-peer="inst_lab"] [data-fa="restrict"]'));
  const named = () => [...s.mounted.container.querySelectorAll('#fleet-restrict-modal .fa-links:not(.fa-links-ending) [data-link]')].map((li) => li.dataset.link);
  await open();
  assert.deepEqual(named(), ['xlink_a', 'xlink_d'], 'those into a group here');
  assert.match(s.q('[data-link="xlink_a"]').textContent, /plans on lab → web\s*messages only/);
  assert.match(s.q('.fa-links-ending').textContent, /carry nothing from now on, messages neither.*plans on lab → ops$/s);
  await s.check(s.q('[data-link="xlink_a"] input'));
  await s.click([...s.mounted.container.querySelectorAll('#fleet-restrict-modal button')].find((b) => b.textContent === 'Cancel'));
  assert.equal(s.log.some((l) => ['trust', 'messagesOnly'].includes(l[0])), false, 'cancelled, nothing is changed');

  const lower = s.actions.trust;
  s.actions.trust = async () => { throw new Error('no answer'); };
  await open();
  await s.check(s.q('[data-link="xlink_a"] input'));
  await s.click(s.q('#fleet-restrict-submit'));
  assert.equal(s.q('#fleet-restrict-modal [role="alert"]').textContent, 'no answer');
  assert.equal(s.log.some((l) => l[0] === 'messagesOnly'), false, 'not restricted, so no link is touched');
  s.actions.trust = lower;
  const good = s.actions.messagesOnly;
  await s.check(s.q('[data-link="xlink_d"] input'));
  // The one that is gone is done, and the other is tried all the same.
  s.actions.messagesOnly = async (link) => { throw link.id === 'xlink_d' ? Object.assign(new Error('no link in this group'), { status: 404 }) : new Error('busy'); };
  await s.click(s.q('#fleet-restrict-submit'));
  assert.match(s.q('#fleet-restrict-modal [role="alert"]').textContent, /lab is restricted, but a link still opens chat channels: busy/);
  assert.deepEqual(named(), ['xlink_a']);
  s.actions.messagesOnly = good;
  await s.click(s.q('#fleet-restrict-submit'));
  assert.deepEqual(s.log.filter((l) => ['trust', 'messagesOnly'].includes(l[0])), [['trust', { instance: 'inst_lab', level: 'restricted' }], ['messagesOnly', 'xlink_a']], 'restricted once, before the link');
  assert.equal(s.q('#fleet-restrict-modal'), null);
  assert.equal(s.toasts.at(-1), 'lab is now restricted, 1 link set to messages only');
});

test('a change that brings old links back names them, each with a way to change or remove it', async (t) => {
  const again = [
    { id: 'xlink_a', machine: 'lab', group: 'web', remote_group: 'plans', direction: 'in', messages: true, channels: true },
    { id: 'xlink_b', machine: 'lab', group: 'web', remote_group: 'plans', direction: 'out', messages: true, channels: false },
  ];
  const s = await setup(t);
  s.actions.removeLink = async (link) => { s.log.push(['removeLink', link.id]); };
  const { withLinksAgain } = await s.harness.importDashboardModule('js/fleet-links-again.js');
  const told = [];
  const wrapped = withLinksAgain(Object.freeze({ grant: async () => ({ ok: true }), enroll: async () => ({ links_again: again }), grants: async () => ['as before'] }), (links) => told.push(links.length), (fn) => fn());
  await wrapped.grant({}); await wrapped.enroll({});
  assert.deepEqual([told, await wrapped.grants()], [[2], ['as before']], 'only what came back is told');

  s.actions.trust = async (o) => { s.log.push(['trust', o]); return { ok: true, links_again: again }; };
  await s.show();
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="unrestrict"]'));
  await s.check(s.q('#fleet-level-ack'));
  await s.click(s.q('#fleet-level-submit'));
  assert.equal(s.q('#fleet-level-modal'), null, 'the change itself is done');
  for (let i = 0; i < 200 && !s.q('#fleet-links-again-modal'); i++) await s.harness.act(() => new Promise((go) => { setTimeout(go, 5); }));
  assert.equal(s.q('#fleet-links-again-modal').ownerDocument.activeElement, s.q('#fleet-links-again-done'));
  const row = (id) => s.q(`#fleet-links-again-modal [data-link="${id}"]`);
  assert.match(row('xlink_a').textContent, /plans on lab → web\s*messages and open chat channels/);
  assert.match(row('xlink_b').textContent, /web → plans on lab\s*messages only/);
  assert.equal(row('xlink_b').querySelector('[data-fa="messages-only"]'), null);
  await s.click(row('xlink_a').querySelector('[data-fa="messages-only"]'));
  assert.match(row('xlink_a').textContent, /messages only/);
  await s.click(row('xlink_b').querySelector('[data-fa="remove-link"]'));
  assert.match(row('xlink_b').textContent, /removed$/);
  s.actions.removeLink = async () => { throw new Error('busy'); };
  await s.click(row('xlink_a').querySelector('[data-fa="remove-link"]'));
  assert.equal(s.q('#fleet-links-again-modal [role="alert"]').textContent, 'busy');
  assert.deepEqual(s.log.filter((l) => /Link|Only/.test(l[0])), [['messagesOnly', 'xlink_a'], ['removeLink', 'xlink_b']]);
  await s.click(s.q('#fleet-links-again-done'));
  assert.equal(s.q('#fleet-links-again-modal'), null);
});

test('Restrict works without links, and when they cannot be read', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click(s.q('[data-peer="inst_lab"] [data-fa="restrict"]'));
  assert.equal(s.q('#fleet-restrict-modal [data-link]'), null);
  await s.click(s.q('#fleet-restrict-submit'));
  assert.equal(s.toasts.at(-1), 'lab is now restricted');
  s.actions.previewTrust = async () => { throw new Error('no answer'); };
  await s.click(s.q('[data-peer="inst_lab"] [data-fa="restrict"]'));
  assert.match(s.q('#fleet-restrict-modal').textContent, /links could not be read \(no answer\)/);
  assert.equal(s.q('#fleet-restrict-submit').disabled, false);
});

test('Trust says which old links are live again with it', async (t) => {
  const answer = { instance_id: 'inst_carol', fingerprint: FP_NEW, level: 'restricted', was: '', links: LINKS, profile: null, plan: null };
  const s = await setup(t, { preview: answer });
  await s.show();
  await s.click(s.q('[data-fa="trust"]'));
  assert.match(s.q('.fa-links-again').textContent, /trusted before.*still there\. When you trust it, they carry:/);
  const said = () => [...s.mounted.container.querySelectorAll('.fa-links-again li')].map((li) => [...li.children].map((one) => one.textContent));
  const open = 'messages and open chat channels';
  assert.deepEqual(said(), [
    ['plans on carol-buildbox → web', open], ['web → plans on carol-buildbox', open], ['plans on carol-buildbox → db', 'messages only'], ['plans on carol-buildbox → docs', open],
    ['plans on carol-buildbox → ops', `nothing until you share ops with it, then ${open}`], ['ops → plans on carol-buildbox', 'nothing until it confirms the link'],
  ]);
  await s.check(s.q('input[name="fa-level"]:not(:checked)'));
  assert.equal(said()[4][1], open, 'an unrestricted peer sees every group');
});

test('a peer view hands fleet administration back to this node', async (t) => {
  const harness = await createPreactHarness(t);
  const [stateMod, island] = await Promise.all([harness.importDashboardModule('js/fleet-state.js'), harness.importDashboardModule('js/fleet-admin-island.js')]);
  const state = stateMod.createFleetState({ activeTab: harness.signals.signal('fleet-admin') });
  const homes = []; const reads = [];
  const actions = { status: async () => { reads.push(1); return status(); }, pools: async () => [] };
  const mounted = await harness.mount(harness.html`<${island.FleetAdmin} state=${state} actions=${actions} remote="inst_forge" switchHome=${() => homes.push(1)} timers=${fakeTimers()} />`);
  assert.equal(homes.length, 1); assert.equal(reads.length, 0, 'never reads this node\'s federation state into a peer page');
  await mounted.unmount(); state.dispose();
});

const STOPS = [
  { kind: 'schedule', id: '4', name: 'nightly', act: 'made' }, { kind: 'schedule', id: '5', name: 'weekly', act: 'changed', off: true },
  { kind: 'standing_order', id: '2', name: 'triage', act: 'enabled' }, { kind: 'run', id: 'run_1', name: `release@sha256:${'5f'.repeat(32)}`, act: 'made' }, { kind: 'spawn', id: '9', name: 'fixer', act: 'made' },
];
const words = (el) => el.textContent.replace(/\s+/g, ' ');

test('Untrust and Restrict say what stops, and list it afterwards', async (t) => {
  const s = await setup(t, { preview: { links: [], stops: { items: STOPS, older: true } } });
  await s.show();
  s.actions.previewUntrust = async () => ({ stops: { items: STOPS, older: false } });
  s.actions.untrust = async () => ({ stopped: STOPS });
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="untrust"]'));
  const before = words(s.q('#fleet-untrust-modal .fa-stops'));
  assert.match(before, /stops what forge set up here: 2 schedules, 1 standing order, 1 run, 1 agent waiting to start\./);
  assert.match(before, /nightly.*weekly ?changed by forge \(off already\).*triage ?switched on by forge.*paused, not deleted.*Agents that it started stay\. ?$/);
  assert.match(before, /run release \(run_1\)/);
  assert.doesNotMatch(before, /sha256/);
  await s.click(s.q('#fleet-untrust-submit'));
  assert.match(words(s.q('#fleet-untrust-modal')), /no longer trusted.*Off now: what forge set up here.*release.*Switch on in Automations.*Not started any more:.*fixer/);
  await s.click(s.q('#fleet-untrust-close'));
  assert.equal(s.toasts.at(-1), 'Untrusted forge');

  s.actions.trust = async () => ({ ok: true, stopped: [STOPS[0]] });
  await s.click(s.q('[data-peer="inst_lab"] [data-fa="restrict"]'));
  assert.match(words(s.q('#fleet-restrict-modal .fa-stops')), /from before it was kept who set it up/);
  await s.click(s.q('#fleet-restrict-submit'));
  assert.match(words(s.q('#fleet-restrict-modal')), /lab is now restricted.*Off now: what lab set up here.*nightly/);
  await s.click(s.q('#fleet-restrict-close'));
  assert.equal(s.toasts.at(-1), 'lab is now restricted');

  s.actions.previewTrust = async () => ({ links: LINKS, stops: { items: STOPS } });
  await s.click(s.q('[data-peer="inst_lab"] [data-fa="restrict"]'));
  await s.check(s.q('[data-link="xlink_a"] input'));
  await s.click(s.q('#fleet-restrict-submit'));
  await s.click(s.q('#fleet-restrict-close'));
  assert.equal(s.toasts.at(-1), 'lab is now restricted, 1 link set to messages only');
});

test('Untrust works when what stops cannot be read', async (t) => {
  const s = await setup(t);
  await s.show();
  s.actions.previewUntrust = async () => { throw new Error('no answer'); };
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="untrust"]'));
  assert.match(words(s.q('.fa-stops-unread')), /could not be read \(no answer\)\. It is paused all the same/);
  await s.click(s.q('#fleet-untrust-submit'));
  assert.equal(s.toasts.at(-1), 'Untrusted forge');
});

test('a level change refuses a peer untrusted elsewhere since the last poll', async (t) => {
  const s = await setup(t);
  await s.show();
  s.actions.status = async () => ({ ...status(), peers: status().peers.filter((p) => p.instance_id !== 'inst_forge') });
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="unrestrict"]'));
  await s.check(s.q('#fleet-level-ack'));
  await s.click(s.q('#fleet-level-submit'));
  assert.equal(s.log.some((l) => l[0] === 'trust'), false, 'never re-trusts it');
  assert.match(s.q('#fleet-level-modal').textContent, /no longer trusted/);
});

test('grant rows mark all-groups and pool-inherited grants; the consequence names future groups', async (t) => {
  const harness = await createPreactHarness(t);
  const m = await harness.importDashboardModule('js/fleet-admin-model.js');
  const rows = m.grantRows([
    { slug: 'routes.consume', scope: '', pool_name: 'rigs' },
    { slug: 'message.direct', scope: '' },
    { slug: 'node.read', scope: '' },
    { slug: 'groups.members.spawn', scope: 'group=ops', spawn_policy: { max_live: 3 } },
  ]);
  assert.deepEqual(rows.map((r) => [r.slug, r.allGroups, r.group, r.pool]), [
    ['groups.members.spawn', false, 'ops', ''], ['message.direct', true, '', ''], ['node.read', false, '', ''], ['routes.consume', true, '', 'rigs'],
  ]);
  assert.equal(rows[0].maxLive, 3); assert.equal(rows[0].sensitive, true);
  assert.match(m.grantConsequence({ target: 'forge', slug: 'message.direct', group: '' }), /EVERY group.*created later/);
  assert.match(m.grantConsequence({ target: 'forge', slug: 'message.direct', group: 'ops' }), /in group ops\./);
  assert.match(m.grantConsequence({ target: 'forge', slug: 'node.read', group: 'ops' }), /node-wide/);
});

// openAddGrant opens the add-grants dialog and ticks slugs (and groups).
async function openAddGrant(s, { slugs = [], groups = [], allGroups = false } = {}) {
  await s.click(s.q('#fleet-grant-add'));
  for (const slug of slugs) await s.check(s.q(`[data-grant-slug="${slug}"] input`));
  for (const g of groups) await s.check(s.q(`[data-grant-group="${g}"] input`));
  if (allGroups) await s.check(s.q('#fleet-grant-all-groups'));
}
async function pickOption(s, sel, value) {
  await chooseIn(s, s.q(sel), value);
}
// chooseIn sets a choice box (ChoiceCombobox) or a <select> to value.
async function chooseIn(s, el, value) {
  if (el.classList.contains('choice-combobox')) { await comboChoose(s.harness, el, value); return; }
  for (const o of el.querySelectorAll('option')) { if (o.value === value) o.setAttribute('selected', ''); else o.removeAttribute('selected'); }
  await s.harness.act(() => s.harness.fireEvent(el, 'change'));
}

test('the grants page lists, grants with a spelled-out confirm, and revokes direct grants only', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="grants"]'));
  assert.deepEqual(s.log.at(-1), ['grants', 'inst_forge']);
  const rows = s.q('#fleet-grants').querySelectorAll('tbody tr');
  assert.equal(rows.length, 3);
  assert.match(s.q('#fleet-grants').textContent, /all groups, incl\. future/);
  assert.equal(rows[2].querySelector('[data-fa="revoke"]'), null, 'a pool grant is revoked on the pool');
  assert.match(rows[2].textContent, /via pool rigs/);
  // The dialog opens on this peer: message.direct on all groups.
  await openAddGrant(s, { slugs: ['message.direct'], allGroups: true });
  await s.click(s.q('#fleet-grant-submit'));
  assert.match(s.confirms.at(-1).body, /EVERY group.*created later/);
  assert.deepEqual(s.log.find((l) => l[0] === 'grant'), ['grant', { peer: 'inst_forge', slug: 'message.direct', scope: '' }]);
  assert.ok(s.toasts.some((m) => /future groups/.test(m)), 'daemon warnings are shown');
  assert.equal(s.q('#fleet-grant-dialog'), null, 'a granted dialog closes');
  // A spawn grant scoped to a group carries its live cap.
  await openAddGrant(s, { slugs: ['groups.members.spawn'], groups: ['ops'] });
  await s.click(s.q('#fleet-grant-submit'));
  assert.match(s.confirms.at(-1).body, /in group ops\. Live cap: 2\. This lets it act on this node/);
  assert.deepEqual(s.log.filter((l) => l[0] === 'grant').at(-1)[1], { peer: 'inst_forge', slug: 'groups.members.spawn', scope: 'group=ops', spawn_policy: { max_live: 2 } });
  // A slug that requires a group cannot be granted without one.
  await openAddGrant(s, { slugs: ['agents.receive'] });
  assert.equal(s.q('#fleet-grant-submit').disabled, true);
  assert.match(s.q('#fleet-grant-plan').textContent, /Pick a group for agents\.receive/);
  await s.click([...s.q('#fleet-grant-dialog').querySelectorAll('button')].find((b) => b.textContent === 'Cancel'));
  await s.click(s.q('#fleet-grants [data-slug="groups.roster.read"] [data-fa="revoke"]'));
  assert.match(s.confirms.at(-1).body, /loses groups\.roster\.read .* in group ops/);
  assert.deepEqual(s.log.find((l) => l[0] === 'revoke'), ['revoke', { peer: 'inst_forge', slug: 'groups.roster.read', scope: 'group=ops' }]);
});

test('the grants page lists every peer under All and revokes all of one peer\'s own grants', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="grants"]'));
  // One peer: the header revokes its two direct grants, never the pool one.
  const all = s.q('[data-fa="revoke-all"]');
  assert.match(all.textContent, /Revoke all 2 from forge/);
  await s.click(all);
  assert.match(s.confirms.at(-1).title, /Revoke all 2 grants from forge\?/);
  assert.match(s.confirms.at(-1).body, /groups\.presence\.read in every group; groups\.roster\.read in group ops/);
  assert.match(s.confirms.at(-1).body, /keeps routes\.consume through pool rigs/);
  assert.deepEqual(s.log.filter((l) => l[0] === 'revoke').map((l) => l[1]), [
    { peer: 'inst_forge', slug: 'groups.presence.read', scope: '' },
    { peer: 'inst_forge', slug: 'groups.roster.read', scope: 'group=ops' },
  ]);
  assert.ok(s.toasts.some((m) => /Revoked 2 grants from forge/.test(m)));

  // All: every target is read; each gets a header row, its direct grants
  // carry its name, and pool-inherited grants are left to the pool.
  const sel = s.q('#fleet-grant-target');
  await chooseIn(s, sel, '*all');
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.ok(s.log.some((l) => l[0] === 'grants' && l[1] === 'inst_lab'));
  const table = s.q('#fleet-grants');
  assert.equal(table.querySelectorAll('tr.fa-grant-peer').length, 2);
  assert.equal(table.querySelectorAll('tbody tr[data-slug]').length, 2);
  assert.equal(table.querySelector('[data-slug="routes.consume"]'), null);
  assert.match(table.querySelector('tr.fa-grant-peer[data-peer="inst_lab"]').textContent, /unrestricted.*no grants/);
  assert.equal(table.querySelector('tr.fa-grant-peer[data-peer="inst_lab"] [data-fa="revoke-all"]'), null);
  assert.equal(s.q('#fleet-grant-submit'), null, 'grants are added on one peer\'s page');
  const filter = s.q('#fleet-grant-filter'); filter.value = 'roster';
  await s.harness.act(() => s.harness.fireEvent(filter, 'input'));
  assert.equal(s.q('#fleet-grants').querySelectorAll('tbody tr[data-slug]').length, 1);
  assert.equal(s.q('#fleet-grants').querySelectorAll('tr.fa-grant-peer').length, 1);
  // A failed revoke part-way names what remains.
  s.actions.revoke = async (b) => { if (b.slug === 'groups.roster.read') throw new Error('daemon down'); return { ok: true }; };
  await s.click(s.q('tr.fa-grant-peer[data-peer="inst_forge"] [data-fa="revoke-all"]'));
  assert.match(s.confirms.at(-1).body, /keeps routes\.consume through pool rigs/);
  assert.ok(s.toasts.some((m) => /revoked 1 of 2; groups\.roster\.read in group ops and the rest remain: daemon down/.test(m)));
});

test('the grants page opens on All; the add dialog searches, plans per group and grants several at once', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Peer grants/.test(b.textContent)));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.equal(s.q('#fleet-grants').querySelectorAll('tr.fa-grant-peer').length, 2, 'All is the default');
  // The page filter narrows the list in either view.
  const filter = s.q('#fleet-grant-filter'); filter.value = 'presence';
  await s.harness.act(() => s.harness.fireEvent(filter, 'input'));
  assert.equal(s.q('#fleet-grants').querySelectorAll('tbody tr[data-slug]').length, 1);
  assert.match(s.q('.fa-grants-head').textContent, /1 of 2 grants/);

  // A header's + Add preselects that peer; search and category narrow the list.
  await s.click(s.q('tr.fa-grant-peer[data-peer="inst_forge"] [data-fa="add-grant"]'));
  const search = s.q('#fleet-grant-search'); search.value = 'roster';
  await s.harness.act(() => s.harness.fireEvent(search, 'input'));
  assert.deepEqual([...s.q('#fleet-grant-list').querySelectorAll('[data-grant-slug]')].map((x) => x.dataset.grantSlug), ['groups.roster.read']);
  assert.match(s.q('[data-grant-slug="groups.roster.read"]').textContent, /held: ops/);
  search.value = '';
  await s.harness.act(() => s.harness.fireEvent(search, 'input'));
  await s.click(s.q('[data-cat="Routes"]'));
  assert.deepEqual([...s.q('#fleet-grant-list').querySelectorAll('[data-grant-slug]')].map((x) => x.dataset.grantSlug), ['routes.consume']);
  await s.click(s.q('[data-cat="Messaging"]'));
  assert.ok(!s.q('#fleet-grant-list [data-grant-slug="routes.consume"]'), 'routes are not messaging');
  await s.click(s.q('[data-cat="Terminals"]'));
  assert.deepEqual([...s.q('#fleet-grant-list').querySelectorAll('[data-grant-slug]')].map((x) => x.dataset.grantSlug), ['sessions.watch', 'sessions.attach', 'sessions.takeover', 'sessions.shell']);
  await s.check(s.q('#fleet-grant-hide-sensitive'));
  assert.deepEqual([...s.q('#fleet-grant-list').querySelectorAll('[data-grant-slug]')].map((x) => x.dataset.grantSlug), ['sessions.watch']);
  await s.click(s.q('[data-cat=""]'));

  // Two permissions over two groups: four grants, the held one skipped.
  for (const slug of ['groups.roster.read', 'message.direct', 'node.read']) await s.check(s.q(`[data-grant-slug="${slug}"] input`));
  for (const g of ['ops', 'build']) await s.check(s.q(`[data-grant-group="${g}"] input`));
  const plan = s.q('#fleet-grant-plan').textContent;
  assert.match(plan, /forge gets 4 grants/);
  assert.match(plan, /groups\.roster\.read in group ops — already granted/);
  assert.match(plan, /node\.read node-wide/);
  assert.match(s.q('#fleet-grant-submit').textContent, /Grant 4…/);
  // A failure part-way says what was not granted.
  s.actions.grant = async (b) => { s.log.push(['grant', b]); if (b.slug === 'message.direct' && b.scope === 'group=build') throw new Error('daemon down'); return { ok: true }; };
  await s.click(s.q('#fleet-grant-submit'));
  assert.match(s.confirms.at(-1).title, /^Grant 4 permissions to forge\?/);
  assert.deepEqual(s.log.filter((l) => l[0] === 'grant').map((l) => `${l[1].slug} ${l[1].scope}`), ['groups.roster.read group=build', 'message.direct group=ops', 'message.direct group=build']);
  assert.ok(s.toasts.some((m) => /granted 2 of 4; message\.direct in group build and the rest were not: daemon down/.test(m)));
  assert.ok(s.q('#fleet-grant-dialog'), 'a failed grant keeps the dialog open');
  // Until the target's grants load, nothing is planned; a failed read says so.
  s.actions.grants = async () => { throw new Error('peer gone'); };
  await pickOption(s, '#fleet-grant-to', 'inst_lab');
  assert.equal(s.q('#fleet-grant-submit').disabled, true);
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.equal(s.q('#fleet-grant-submit').disabled, true);
  assert.match(s.q('#fleet-grant-plan').textContent, /Could not read lab's grants: peer gone/);
});

test('a pool page revokes its own grants; re-granting keeps CLI launch settings and only changes the cap', async (t) => {
  const s = await setup(t);
  const m = await s.harness.importDashboardModule('js/fleet-admin-model.js');
  const own = m.grantRows([{ slug: 'routes.consume', scope: '', pool_id: 'p1', pool_name: 'rigs' }], { ownPool: 'rigs' });
  assert.equal(own[0].pool, '', 'direct on its own pool page');
  const gone = m.grantRows([{ slug: 'message.direct', scope: 'group=12' }], { groups: ['ops'] });
  assert.equal(gone[0].deletedGroup, true);
  assert.deepEqual(m.extraPolicy({ max_live: 2, job_approval: 'manual', allowed_profiles: [] }), ['job_approval']);

  s.actions.grants = async () => [{ peer: 'inst_forge', slug: 'jobs.run', scope: 'group=ops', spawn_policy: { max_live: 2, job_approval: 'manual', profile: 'safe' } }];
  await s.show();
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="grants"]'));
  await openAddGrant(s, { slugs: ['jobs.run'], groups: ['ops'] });
  assert.match(s.q('[data-grant-slug="jobs.run"]').textContent, /held: ops/);
  const cap = s.q('#fleet-grant-cap'); cap.value = '5';
  await s.harness.act(() => s.harness.fireEvent(cap, 'input'));
  await s.click(s.q('#fleet-grant-submit'));
  assert.match(s.confirms.at(-1).title, /^Update jobs\.run/);
  assert.match(s.confirms.at(-1).body, /cap 2 → 5\); its other launch settings \(job_approval, profile\) are kept/);
  assert.deepEqual(s.log.find((l) => l[0] === 'grant')[1].spawn_policy, { max_live: 5, job_approval: 'manual', profile: 'safe' });
});

test('grants scoped by stable group ID label by group_name and keep deleted-group grants revocable', async (t) => {
  const s = await setup(t);
  const m = await s.harness.importDashboardModule('js/fleet-admin-model.js');
  const rows = m.grantRows([
    { slug: 'message.direct', scope: 'group_id=7', group_id: 7, group_name: 'ops', group_deleted: false },
    { slug: 'sessions.watch', scope: 'group_id=12', group_id: 12, group_name: '', group_deleted: true },
    { slug: 'routes.consume', scope: 'group=12' },
  ], { groups: ['ops'] });
  const by = Object.fromEntries(rows.map((r) => [r.slug, r]));
  assert.equal(by['message.direct'].group, 'ops'); assert.equal(by['message.direct'].revocable, true);
  assert.equal(by['sessions.watch'].deletedGroup, true); assert.equal(by['sessions.watch'].revocable, true, 'a newer daemon revokes by stable ID');
  assert.equal(by['routes.consume'].deletedGroup, true); assert.equal(by['routes.consume'].revocable, false, 'an older daemon would resolve the id as a name');

  s.actions.grants = async () => [{ peer: 'inst_forge', slug: 'sessions.watch', scope: 'group_id=12', group_id: 12, group_name: '', group_deleted: true }];
  await s.show();
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="grants"]'));
  assert.match(s.q('#fleet-grants').textContent, /deleted group #12/);
  await s.click(s.q('#fleet-grants [data-fa="revoke"]'));
  assert.match(s.confirms.at(-1).body, /in a deleted group/);
  assert.deepEqual(s.log.find((l) => l[0] === 'revoke')[1], { peer: 'inst_forge', slug: 'sessions.watch', scope: 'group_id=12' }, 'the scope goes back unchanged');
});

test('an unscoped grant the daemon marks inert shows as inert, not all groups', async (t) => {
  const s = await setup(t);
  const m = await s.harness.importDashboardModule('js/fleet-admin-model.js');
  const [row] = m.grantRows([{ slug: 'agents.receive', scope: '', inert: 'needs a group scope: grant it per group' }]);
  assert.equal(row.inert, 'needs a group scope: grant it per group');
  s.actions.grants = async () => [{ peer: 'inst_forge', slug: 'agents.receive', scope: '', inert: 'needs a group scope: grant it per group' }];
  await s.show();
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="grants"]'));
  assert.match(s.q('#fleet-grants').textContent, /inert: needs a group/);
  assert.doesNotMatch(s.q('#fleet-grants').textContent, /all groups, incl\. future/);
  await s.click(s.q('#fleet-grants [data-fa="revoke"]'));
  assert.match(s.confirms.at(-1).body, /with no group \(it applies nowhere\)/);
});

test('an all-groups grant is new even when the peer holds the same permission on a deleted group', async (t) => {
  const s = await setup(t);
  s.actions.grants = async () => [{ peer: 'inst_forge', slug: 'message.direct', scope: 'group_id=12', group_id: 12, group_deleted: true }];
  await s.show();
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="grants"]'));
  await openAddGrant(s, { slugs: ['message.direct'], allGroups: true });
  await s.click(s.q('#fleet-grant-submit'));
  assert.match(s.confirms.at(-1).title, /^Grant message\.direct/);
  assert.deepEqual(s.log.find((l) => l[0] === 'grant')[1], { peer: 'inst_forge', slug: 'message.direct', scope: '' });
});

test('invites: create confirms the terms and shows the bearer once; revoke keeps enrolled nodes', async (t) => {
  const s = await setup(t);
  const m = await s.harness.importDashboardModule('js/fleet-admin-model.js');
  assert.equal(m.tokenState({ used: 1, max_uses: 1 }), 'used up');
  assert.equal(m.tokenState({ used: 0, max_uses: 1, expires_at: '2000-01-01T00:00:00Z' }), 'expired');
  assert.equal(m.joinCommand('inst_self'), 'tclaude federation enroll inst_self --token-stdin');
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Invites/.test(b.textContent)));
  assert.equal(s.q('#fleet-tokens').querySelectorAll('[data-fa="revoke-token"]').length, 1, 'only the active token is revocable');
  assert.match(s.q('#fleet-enrollments').textContent, /forge/);
  await s.click(s.q('#fleet-invite-create'));
  assert.match(s.confirms.at(-1).body, /one node within 24 hours.*profile test-rig.*restricted trust/);
  assert.deepEqual(s.log.find((l) => l[0] === 'createToken')[1], { profile: 'test-rig', uses: 1, ttlSeconds: 86400, trustLevel: 'restricted' });
  assert.equal(s.q('#fleet-token-bearer').value || s.q('#fleet-token-bearer').textContent, 'tcle1.SECRET');
  assert.match(s.q('#fleet-token-modal').textContent, /--token-stdin/);
  await s.click(s.q('#fleet-token-close'));
  assert.equal(s.q('#fleet-token-modal'), null);
  assert.equal(s.mounted.container.textContent.includes('tcle1.SECRET'), false, 'the bearer is gone once closed');
  await s.click(s.q('#fleet-tokens [data-fa="revoke-token"]'));
  assert.match(s.confirms.at(-1).body, /stay trusted/);
  assert.deepEqual(s.log.find((l) => l[0] === 'revokeToken'), ['revokeToken', 'tok_live']);
});

test('an invite for an unrestricted profile repeats the consequence', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Invites/.test(b.textContent)));
  await comboPick(s.harness, s.q('#fleet-invite-profile'), 'ops-full');
  await s.click(s.q('#fleet-invite-create'));
  assert.match(s.confirms.at(-1).body, /at unrestricted trust — .*created later/);
});

test('joining previews the master fingerprint, gives restricted only, shows the requested trust as a request, and needs the check', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Invites/.test(b.textContent)));
  await s.click(s.q('#fleet-join-open'));
  const tok = s.q('#fleet-join-token'); tok.value = ' tcle1.FROMCAROL ';
  await s.harness.act(() => s.harness.fireEvent(tok, 'input'));
  await s.click(s.q('#fleet-join-preview'));
  assert.deepEqual(s.log.find((l) => l[0] === 'enrollPreview')[1], { master: 'inst_carol', token: 'tcle1.FROMCAROL' });
  const modal = s.q('#fleet-join-modal').textContent;
  assert.match(modal, new RegExp(FP_NEW)); assert.match(modal, /restricted trust, no grants/); assert.match(modal, /unrestricted trust \(a request; Enroll gives it nothing\)/); assert.match(modal, /Become a worker node/);
  assert.equal(s.q('#fleet-join-submit').disabled, true);
  await s.check(s.q('#fleet-join-ack'));
  await s.click(s.q('#fleet-join-submit'));
  assert.deepEqual(s.log.find((l) => l[0] === 'enroll')[1], { master: 'inst_carol', token: 'tcle1.FROMCAROL', previewToken: 'pv1' });
  assert.equal(s.q('#fleet-join-modal'), null);
});

test('become-node gives exactly what is ticked, preselects nothing, warns, and needs the fingerprint', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Invites/.test(b.textContent)));
  await s.click(s.q('#fleet-become-open'));
  const tok = s.q('#fleet-become-token'); tok.value = 'tcle1.FROMCAROL';
  await s.harness.act(() => s.harness.fireEvent(tok, 'input'));
  await s.click(s.q('#fleet-become-preview'));
  const modal = () => s.q('#fleet-become-modal').textContent;
  assert.match(modal(), /unrestricted trust \(a request: only what you tick below is given\)/);
  assert.equal([...s.q('#fleet-become-perms').querySelectorAll('input[type=checkbox]')].some((c) => c.checked), false, 'nothing is preselected');
  assert.ok(!s.q('#fleet-become-unrestricted').checked, 'unrestricted is never preselected');
  assert.equal(s.q('#fleet-become-warning'), null);
  assert.equal(s.q('#fleet-become-submit').disabled, true);
  assert.equal(s.q('[data-become-slug="models.proxy"]'), null, 'a gateway grant takes its own policy');

  await s.check(s.q('[data-become-slug="host.read"] input[type=checkbox]'));
  await s.check(s.q('[data-become-slug="groups.members.spawn"] input[type=checkbox]'));
  await s.check(s.q('[data-become-slug="sessions.shell"] input[type=checkbox]'));
  const fpEarly = s.q('#fleet-become-fp'); fpEarly.value = FP_NEW;
  await s.harness.act(() => s.harness.fireEvent(fpEarly, 'input'));
  assert.equal(s.q('#fleet-become-submit').disabled, true, 'a group permission needs its group chosen: never every group by default');
  assert.doesNotMatch(s.q('#fleet-become-warning').textContent, /sessions\.shell/, 'an unchosen group permission is not given');
  await pickOption(s, '[data-become-group="groups.members.spawn"]', 'build');
  await pickOption(s, '[data-become-group="sessions.shell"]', '*');
  fpEarly.value = '';
  await s.harness.act(() => s.harness.fireEvent(fpEarly, 'input'));
  const warning = s.q('#fleet-become-warning').textContent;
  assert.match(warning, /You are handing this machine to/);
  assert.match(warning, /host\.read \(this node\) Sensitive/);
  assert.match(warning, /groups\.members\.spawn \(group build\)/);
  assert.match(warning, /at most 2 live workers/);
  assert.match(warning, /sessions\.shell \(every group, including future ones\) Sensitive/);
  assert.match(warning, /A shell runs any command here/, 'a permission\'s own caution is in the warning');
  assert.equal(s.q('#fleet-become-submit').disabled, true, 'no fingerprint yet');

  const fp = s.q('#fleet-become-fp'); fp.value = 'not-it';
  await s.harness.act(() => s.harness.fireEvent(fp, 'input'));
  assert.equal(s.q('#fleet-become-submit').disabled, true, 'a wrong fingerprint');
  fp.value = ` ${FP_NEW.toUpperCase()} `;
  await s.harness.act(() => s.harness.fireEvent(fp, 'input'));
  assert.equal(s.q('#fleet-become-submit').disabled, false);
  await s.click(s.q('#fleet-become-submit'));
  assert.deepEqual(s.log.find((l) => l[0] === 'becomeNode')[1], { master: 'inst_carol', token: 'tcle1.FROMCAROL', previewToken: 'pv1', confirmFingerprint: FP_NEW,
    givePermissions: [{ slug: 'groups.members.spawn', scope: 'group=build' }, { slug: 'host.read', scope: '' }, { slug: 'sessions.shell', scope: '' }] });
  assert.equal(s.q('#fleet-become-modal'), null);
});

test('become-node unrestricted disables the list and sends no permissions; a scoped grant needs its group', async (t) => {
  const s = await setup(t);
  const inv = await s.harness.importDashboardModule('js/fleet-admin-invites.js');
  assert.deepEqual(inv.becomeNodeGives({ 'agents.receive': '', 'message.direct': '', 'sessions.read': '*', 'host.read': '' }), [{ slug: 'host.read', scope: '' }, { slug: 'sessions.read', scope: '' }], 'a group permission without its choice is not given; every group is chosen explicitly');
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Invites/.test(b.textContent)));
  await s.click(s.q('#fleet-become-open'));
  const tok = s.q('#fleet-become-token'); tok.value = 'tcle1.FROMCAROL';
  await s.harness.act(() => s.harness.fireEvent(tok, 'input'));
  await s.click(s.q('#fleet-become-preview'));
  await s.check(s.q('[data-become-slug="agents.receive"] input[type=checkbox]'));
  const fp = s.q('#fleet-become-fp'); fp.value = FP_NEW;
  await s.harness.act(() => s.harness.fireEvent(fp, 'input'));
  assert.equal(s.q('#fleet-become-submit').disabled, true, 'agents.receive needs a group');
  await s.check(s.q('#fleet-become-unrestricted'));
  assert.match(s.q('#fleet-become-warning').textContent, /every group created later/);
  assert.equal(s.q('[data-become-slug="host.read"] input[type=checkbox]').disabled, true);
  await s.click(s.q('#fleet-become-submit'));
  assert.deepEqual(s.log.find((l) => l[0] === 'becomeNode')[1], { master: 'inst_carol', token: 'tcle1.FROMCAROL', previewToken: 'pv1', confirmFingerprint: FP_NEW, unrestricted: true });
});

async function openProfiles(s, pools) {
  s.actions.pools = async () => pools;
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Profiles/.test(b.textContent)));
}

test('pools: adding a member names the grants it gains; deleting and removing confirm the loss', async (t) => {
  const s = await setup(t);
  const m = await s.harness.importDashboardModule('js/fleet-admin-model.js');
  assert.equal(m.changeText({ item: 'level', before: 'a', after: 'b' }), 'level: a → b');
  assert.equal(m.changeText({ item: 'pool rigs', after: 'member' }), 'pool rigs: add member');
  assert.equal(m.POOL_NAME_RE.test('Rigs'), false);
  s.actions.grants = async () => [{ slug: 'routes.consume', scope: '' }, { slug: 'message.direct', scope: 'group_id=7', group_name: 'ops' }];
  s.actions.profiles = async () => ({ profiles: [{ id: 'prof_1', name: 'test-rig', revision: 3, definition: { trust_level: 'restricted', pools: ['pool_r'] } }], default: { id: 'prof_1' } });
  await openProfiles(s, [{ id: 'pool_r', name: 'rigs', members: [{ instance_id: 'inst_lab' }] }]);
  assert.match(s.q('#fleet-profiles [data-profile="test-rig"]').textContent, /rigs/, 'profile pools are named, not shown by ID');
  const row = s.q('#fleet-pools [data-pool="rigs"]');
  assert.match(row.textContent, /lab/);
  const pick = row.querySelector('[data-fa="member-pick"]');
  await chooseIn(s, pick, 'inst_forge');
  await s.click(row.querySelector('[data-fa="add-member"]'));
  assert.match(s.confirms.at(-1).body, /forge gains its 2 grant\(s\): routes\.consume \(EVERY group, including future ones\), message\.direct \(group ops\) — and any grant added to the pool later/);
  assert.deepEqual(s.log.find((l) => l[0] === 'addPoolMember'), ['addPoolMember', 'rigs', 'inst_forge']);
  await s.click(s.q('#fleet-pools [data-fa="remove-member"]'));
  assert.deepEqual(s.log.find((l) => l[0] === 'removePoolMember'), ['removePoolMember', 'rigs', 'inst_lab']);
  await s.click(s.q('#fleet-pools [data-fa="delete-pool"]'));
  assert.match(s.confirms.at(-1).body, /1 member\(s\) lose its 2 grant/);
  assert.match(s.confirms.at(-1).body, /Profiles test-rig include this pool: applying them, trusting new peers with the default profile and enrolling with their invites fail/);
  assert.deepEqual(s.log.find((l) => l[0] === 'deletePool'), ['deletePool', 'rigs']);
  await s.click(s.q('#fleet-pools [data-fa="pool-grants"]'));
  assert.match(s.q('.fa-grants').textContent, /A pool's grants apply to every member node/, 'Grants… opens the pool on the grants page');
});

test('profiles: default and apply preview the effect; applying unrestricted confirms the fingerprint', async (t) => {
  const s = await setup(t);
  s.actions.grants = async () => [{ slug: 'jobs.run', scope: '' }];
  await openProfiles(s, [{ id: 'pool_r', name: 'rigs', members: [] }]);
  assert.equal(s.q('#fleet-profiles').querySelectorAll('tbody tr').length, 2);
  await s.click(s.q('#fleet-profiles [data-profile="ops-full"] [data-fa="make-default"]'));
  assert.match(s.confirms.at(-1).body, /Every peer trusted from now on .* ops-full: unrestricted trust.*created later/);
  assert.deepEqual(s.log.find((l) => l[0] === 'setDefaultProfile'), ['setDefaultProfile', 'ops-full']);
  await s.click(s.q('#fleet-profiles [data-profile="ops-full"] [data-fa="apply-profile"]'));
  assert.deepEqual(s.log.find((l) => l[0] === 'applyProfile'), ['applyProfile', 'ops-full', { peer: 'inst_forge' }], 'previews for the first peer');
  const modal = s.q('#fleet-apply-modal');
  assert.match(modal.textContent, /2 change\(s\), 2 security-relevant/);
  assert.match(modal.textContent, /joins pool rigs/);
  assert.match(modal.textContent, /Via pool rigs it gets: groups\.members\.spawn \(EVERY group, including future ones\)/);
  assert.match(modal.textContent, /trust_level: restricted → unrestricted/);
  assert.match(modal.textContent, /forge becomes unrestricted.*created later/);
  assert.equal(s.q('#fleet-apply-submit').disabled, true);
  await s.check(s.q('#fleet-apply-ack'));
  await s.click(s.q('#fleet-apply-submit'));
  assert.deepEqual(s.log.filter((l) => l[0] === 'applyProfile').at(-1), ['applyProfile', 'ops-full', { peer: 'inst_forge', apply: true, previewToken: 'ptok', confirmFingerprint: FP_FORGE }]);
  await s.click(s.q('#fleet-profiles [data-profile="test-rig"] [data-fa="delete-profile"]'));
  assert.deepEqual(s.log.find((l) => l[0] === 'deleteProfile'), ['deleteProfile', 'test-rig']);
});

test('applying a restricted profile to an unrestricted peer says what stops', async (t) => {
  const s = await setup(t);
  await openProfiles(s, []);
  s.actions.applyProfile = async () => ({ preview_token: 'ptok', changes: [{ item: 'trust_level', before: 'unrestricted', after: 'restricted', security: true }], security_changes: 1, stops: [STOPS[0]] });
  await s.click(s.q('#fleet-profiles [data-profile="test-rig"] [data-fa="apply-profile"]'));
  assert.equal(s.q('#fleet-apply-modal .fa-stops'), null, 'forge is restricted already');
  await comboPick(s.harness, s.q('#fleet-apply-peer'), 'inst_lab');
  for (let i = 0; i < 200 && !s.q('#fleet-apply-modal .fa-stops'); i++) await s.harness.act(() => new Promise((go) => { setTimeout(go, 5); }));
  assert.match(words(s.q('#fleet-apply-modal .fa-stops')), /stops what lab set up here: 1 schedule\..*nightly/);
  await s.click(s.q('#fleet-apply-submit'));
  assert.match(words(s.q('#fleet-apply-modal')), /lab is now restricted.*Off now: what lab set up here.*nightly/);
  await s.click(s.q('#fleet-apply-close'));
  assert.equal(s.toasts.at(-1), 'Applied test-rig to lab');
  s.actions.applyProfile = async () => { throw Object.assign(new Error('conflict'), { body: { plan: { changes: [], conflicts: ['x'] } } }); };
  await s.click(s.q('#fleet-profiles [data-profile="test-rig"] [data-fa="apply-profile"]'));
  await comboPick(s.harness, s.q('#fleet-apply-peer'), 'inst_lab');
  for (let i = 0; i < 200 && !s.q('.fa-stops-unread'); i++) await s.harness.act(() => new Promise((go) => { setTimeout(go, 5); }));
  assert.match(words(s.q('.fa-stops-unread')), /could not be read \(conflict\)/, 'nothing found is not said when nothing was looked up');
});

test('audit reads newest-first metadata by peer and time window, and pages up to 1000', async (t) => {
  const s = await setup(t);
  const m = await s.harness.importDashboardModule('js/fleet-admin-model.js');
  assert.equal(m.auditSince(0), '');
  assert.equal(m.auditSince(3600e3, Date.parse('2026-10-10T12:00:00Z')), '2026-10-10T11:00:00.000Z');
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Audit/.test(b.textContent)));
  const first = s.log.find((l) => l[0] === 'audit')[1];
  assert.equal(first.peer, ''); assert.equal(first.limit, 200); assert.ok(first.since, 'defaults to the last 24 hours');
  assert.equal(s.q('#fleet-audit').querySelectorAll('tbody tr').length, 200);
  assert.match(s.q('#fleet-audit tbody tr').textContent, /forge/);
  assert.ok(s.q('#fleet-audit tbody tr .fa-danger'), 'a refused request reads as an error');
  await s.click(s.q('#fleet-audit-more'));
  assert.equal(s.log.filter((l) => l[0] === 'audit').at(-1)[1].limit, 400);
  const sel = s.q('#fleet-audit-peer');
  await chooseIn(s, sel, 'inst_forge');
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  const last = s.log.filter((l) => l[0] === 'audit').at(-1)[1];
  assert.equal(last.peer, 'inst_forge'); assert.equal(last.limit, 200, 'a new filter starts from the first page');
});

test('audit actions build the query', async (t) => {
  const harness = await createPreactHarness(t);
  const { createFleetAdminActions } = await harness.importDashboardModule('js/fleet-admin-actions.js');
  const urls = [];
  const a = createFleetAdminActions({ fetchImpl: async (url) => { urls.push(url); return { ok: true, status: 200, json: async () => [] }; } });
  await a.audit({ peer: 'inst_forge', since: '2026-10-10T11:00:00.000Z', limit: 400 });
  assert.equal(urls[0], '/api/federation/audit?limit=400&peer=inst_forge&since=2026-10-10T11%3A00%3A00.000Z');
});

test('audit marks state-only failures red, keeps rows on a failed read, and clears them on a new filter', async (t) => {
  const s = await setup(t);
  let fail = false;
  s.actions.audit = async (o) => { s.log.push(['audit', o]); if (fail) throw new Error('federation audit unavailable'); return [
    { id: 'o1', at: '2026-10-10T10:00:00Z', source: 'outbox', direction: 'out', peer: 'inst_forge', kind: 'mail', state: 'failed' },
    { id: 'o2', at: '2026-10-10T09:00:00Z', source: 'inbound', direction: 'in', peer: 'inst_forge', kind: 'mail', state: 'delivered' },
  ]; };
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Audit/.test(b.textContent)));
  const rows = s.q('#fleet-audit').querySelectorAll('tbody tr');
  assert.ok(rows[0].querySelector('.fa-danger'), 'a failed outbox row is red without an HTTP status');
  assert.equal(rows[1].querySelector('.fa-danger'), null);
  fail = true;
  await s.click(s.q('#fleet-audit-refresh'));
  assert.match(s.mounted.container.textContent, /federation audit unavailable/);
  assert.equal(s.q('#fleet-audit').querySelectorAll('tbody tr').length, 2, 'a failed read keeps the rows shown');
  assert.doesNotMatch(s.mounted.container.textContent, /No federation activity/);
});

async function openHarnesses(s) {
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Harnesses/.test(b.textContent)));
}

test('harness matrix: one row per node, versions and updates per cell, an unshared peer explained', async (t) => {
  const s = await setup(t);
  const m = await s.harness.importDashboardModule('js/fleet-harness-model.js');
  assert.equal(m.nodeBase({ local: true }), '/api');
  assert.equal(m.nodeBase({ id: 'inst_a/b' }), '/api/peer/inst_a%2Fb');
  assert.equal(m.cellView({ name: 'x', installed: false }).text, 'not installed');
  assert.equal(m.cellView({ name: 'x', installed: true, version: '1', update_available: true, usable: true }).state, 'update');
  await openHarnesses(s);
  assert.deepEqual(s.harnessLog.filter((l) => l[0] === 'availability').map((l) => l[1]).sort(), ['inst_forge', 'inst_lab', 'inst_self']);
  const self = s.q('#fleet-harnesses [data-node="inst_self"]');
  assert.match(self.querySelector('[data-cell="claude"]').textContent, /2\.1\.0.*↑/);
  assert.ok(self.querySelector('[data-fa="update-all"]'), 'a node with an update offers Update all');
  assert.match(s.q('#fleet-harnesses [data-node="inst_lab"]').textContent, /not shared with you \(needs node\.harnesses\.read\)/);
  await s.click(s.q('#fleet-harness-refresh'));
  assert.deepEqual(s.harnessLog.filter((l) => l[0] === 'availability').at(-1)[2], { refresh: true });
  await s.click(self.querySelector('[data-fa="update-all"]'));
  assert.deepEqual(s.harnessLog.find((l) => l[0] === 'start'), ['start', 'inst_self', { action: 'update', all: true, mode: 'when_idle' }]);
  assert.ok(s.q('#fleet-harness-jobs [data-job="job1"]'), 'the job is tracked');
});

test('custom updates: each node lists its own scripts with what is pending; update confirms and runs by name', async (t) => {
  const s = await setup(t);
  const m = await s.harness.importDashboardModule('js/fleet-admin-update-scripts.js');
  assert.equal(m.scriptView({ has_status: true, state: 'ok', update_available: false, items: [] }).text, 'up to date');
  assert.equal(m.scriptView({ has_status: true, state: 'ok', update_available: true, items: [{ update_available: true }, { update_available: true }] }).text, '2 pending');
  assert.equal(m.scriptView({ has_status: true, state: 'failed', error: 'status script exited 2' }).text, 'status script exited 2');
  assert.equal(m.overviewBusy({ scripts: [{ state: 'checking' }] }), true);
  await openHarnesses(s);
  const box = s.q('#fleet-update-scripts');
  const apt = box.querySelector('[data-script="apt"]');
  assert.match(apt.textContent, /System packages.*↑ 12 packages pending/);
  assert.match(apt.textContent, /openssl.*3\.0\.1.*3\.0\.2.*pending/);
  assert.match(box.querySelector('[data-script="dotfiles"]').textContent, /up to date/);
  assert.equal(box.querySelector('[data-script="dotfiles"] [data-fa="script-update"]'), null, 'no update script, no Update button');
  assert.match(box.querySelector('[data-node="inst_forge"]').textContent, /no update scripts configured/);
  assert.match(box.querySelector('[data-node="inst_lab"]').textContent, /node\.update is not shared with you/);
  await s.click(apt.querySelector('[data-fa="script-update"]'));
  assert.match(s.confirms.at(-1).body, /own update command for System packages.*sudo apt upgrade -y/);
  assert.deepEqual(s.harnessLog.find((l) => l[0] === 'runUpdateScript'), ['runUpdateScript', 'inst_self', 'apt']);
  await s.click(box.querySelector('[data-fa="script-check-all"]'));
  assert.deepEqual(s.harnessLog.find((l) => l[0] === 'checkUpdateScripts'), ['checkUpdateScripts', 'inst_self', '']);
});

test('remote install can copy my login with the share warning; busy workers ask now or when idle; job polling', async (t) => {
  const s = await setup(t);
  await openHarnesses(s);
  await s.click(s.q('#fleet-harnesses [data-node="inst_forge"] [data-cell="codex"]'));
  assert.match(s.q('#fleet-harness-modal').textContent, /Runs npm install -g @openai\/codex@latest/);
  await s.check(s.q('#fleet-harness-copy'));
  assert.match(s.q('#fleet-harness-modal .fa-consequence').textContent, /act as you/);
  s.setWorkersBusy(true);
  await s.click(s.q('#fleet-harness-run'));
  assert.match(s.confirms.at(-1).body, /login files are copied there too\. Agents on the target node will act as you.*If a login already exists there, it is kept/);
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.deepEqual(s.harnessLog.filter((l) => l[0] === 'start')[0][2], { action: 'install', harness: 'codex', copy_credentials: true });
  assert.ok(s.q('#fleet-harness-idle'), 'busy workers offer when-idle');
  await s.click(s.q('#fleet-harness-idle'));
  assert.deepEqual(s.harnessLog.filter((l) => l[0] === 'start').at(-1)[2], { action: 'install', harness: 'codex', mode: 'when_idle', copy_credentials: true });
  assert.equal(s.q('#fleet-harness-modal'), null);
  const tick = s.timers.queue.find((q) => q.ms === 1000);
  assert.ok(tick, 'an active job is polled every second');
  await s.harness.act(async () => { s.timers.queue.splice(s.timers.queue.indexOf(tick), 1); await tick.fn(); });
  assert.match(s.q('#fleet-harness-jobs').textContent, /succeeded/);
  assert.match(s.q('#fleet-harness-jobs').textContent, /login copied/);
});

test('login files: push to a peer confirms the share; restore confirms and backs up first', async (t) => {
  const s = await setup(t);
  await openHarnesses(s);
  await s.click(s.q('#fleet-harnesses [data-node="inst_forge"] [data-cell="claude"]'));
  assert.deepEqual(s.harnessLog.find((l) => l[0] === 'backups'), ['backups', 'inst_forge', 'claude']);
  await s.click(s.q('#fleet-harness-push'));
  assert.match(s.confirms.at(-1).body, /act as you.*backed up first, then replaced/);
  assert.deepEqual(s.harnessLog.find((l) => l[0] === 'push'), ['push', 'inst_forge', 'claude']);
  await s.click(s.q('#fleet-harness-backups [data-fa="restore"]'));
  assert.match(s.confirms.at(-1).body, /current files are backed up first/);
  assert.deepEqual(s.harnessLog.find((l) => l[0] === 'restore'), ['restore', 'inst_forge', 'claude', 'a'.repeat(32)]);
  await s.click([...s.q('#fleet-harness-modal').querySelectorAll('button')].find((b) => b.textContent === 'Close'));
  await s.click(s.q('#fleet-harnesses [data-node="inst_self"] [data-cell="claude"]'));
  assert.equal(s.q('#fleet-harness-push'), null, 'no push to this node itself');
});

test('run scripts: pick ready nodes, run with a confirm, one pane per node, full log, re-run only the failed', async (t) => {
  const s = await setup(t);
  const m = await s.harness.importDashboardModule('js/fleet-admin-run.js');
  assert.equal(m.readiness({ id: 'p', online: true }, { error: { status: 403 } }).text, 'not granted (needs node.exec)');
  assert.equal(m.readiness({ id: 'p', online: true }, { data: { accept_remote_scripts: false } }).text, 'does not accept remote scripts');
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Run scripts/.test(b.textContent)));
  assert.deepEqual(s.runLog.filter((l) => l[0] === 'status').map((l) => l[1]), ['inst_forge', 'hub'], 'only online peers and the connected hub are probed');
  assert.match(s.q('#fleet-run-nodes [data-node="hub"]').textContent, /hub hub\.example.*does not accept remote scripts/);
  assert.match(s.q('#fleet-run-nodes [data-node="inst_lab"]').textContent, /offline/);
  assert.equal(s.q('#fleet-run-nodes [data-node="inst_lab"] input').disabled, true);
  await s.click(s.q('#fleet-run-all'));
  const area = s.q('#fleet-run-script');
  area.value = 'echo hello';
  await s.harness.act(() => s.harness.fireEvent(area, 'input'));
  assert.match(s.q('#fleet-run-submit').textContent, /Run on 2 nodes/);
  await s.click(s.q('#fleet-run-submit'));
  assert.match(s.confirms.at(-1).body, /\/bin\/sh as the tclaude user on desk, forge, with a 3600 s timeout/);
  assert.deepEqual(s.runLog.filter((l) => l[0] === 'start').map((l) => [l[1], l[2], l[3]]), [['inst_self', 'echo hello', 3600], ['inst_forge', 'echo hello', 3600]]);
  const tick = s.timers.queue.find((x) => x.ms === 1000);
  assert.ok(tick, 'running jobs are polled every second');
  await s.harness.act(async () => { s.timers.queue.splice(s.timers.queue.indexOf(tick), 1); await tick.fn(); });
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  const self = s.q('#fleet-run-results [data-node="inst_self"]');
  assert.match(self.textContent, /completed.*exit 0.*320 ms.*hello from desk/s);
  assert.match(s.q('#fleet-run-results [data-node="inst_forge"]').textContent, /failed.*exit 2.*no such file/s);
  await s.click(self.querySelector('[data-fa="log-stdout"]'));
  assert.match(self.querySelector('.fa-run-full').textContent, /line 1\s*line 2/);
  await s.click(s.q('#fleet-run-rerun'));
  assert.match(s.confirms.at(-1).title, /Re-run the script on 1 node/);
  assert.deepEqual(s.runLog.filter((l) => l[0] === 'start').at(-1).slice(1), ['inst_forge', 'echo hello', 3600]);
  assert.ok(s.q('#fleet-run-results [data-node="inst_self"]'), 'a re-run keeps the other panes');
  // A new run replaces every pane, so a later re-run never sends it to old failures.
  const tick2 = s.timers.queue.find((x) => x.ms === 1000);
  await s.harness.act(async () => { s.timers.queue.splice(s.timers.queue.indexOf(tick2), 1); await tick2.fn(); });
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  const forgeBox = s.q('#fleet-run-nodes [data-node="inst_forge"] input');
  forgeBox.checked = false;
  await s.harness.act(() => s.harness.fireEvent(forgeBox, 'change'));
  area.value = 'uptime';
  await s.harness.act(() => s.harness.fireEvent(area, 'input'));
  await s.click(s.q('#fleet-run-submit'));
  assert.equal(s.q('#fleet-run-results [data-node="inst_forge"]'), null, 'a new run drops the previous panes');
  assert.deepEqual(s.runLog.filter((l) => l[0] === 'start').at(-1).slice(1), ['inst_self', 'uptime', 3600]);
});

test('accepting remote scripts confirms full remote code execution; node.exec grants repeat it', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Run scripts/.test(b.textContent)));
  assert.match(s.q('#fleet-run-settings').textContent, /does not accept remote scripts/);
  await s.click(s.q('#fleet-run-accept'));
  assert.match(s.confirms.at(-1).body, /^Full remote code execution\. Any peer granted node\.exec — and every unrestricted peer — can then run any shell command.*memory 1GiB, 256 processes/);
  assert.deepEqual(s.runLog.find((l) => l[0] === 'save'), ['save', { accept_remote_scripts: true }]);
  assert.match(s.q('#fleet-run-settings').textContent, /accepts remote scripts from peers with node\.exec/);
  const model = await s.harness.importDashboardModule('js/fleet-admin-model.js');
  assert.match(model.slugInfo('node.exec').warning, /Full remote code execution/);
  const pids = s.q('#fleet-run-pids');
  pids.value = '';
  await s.harness.act(() => s.harness.fireEvent(pids, 'input'));
  await s.click(s.q('#fleet-run-limits'));
  assert.match(s.confirms.at(-1).body, /no processes limit any more.*peers' scripts may use that much/);
  assert.deepEqual(s.runLog.filter((l) => l[0] === 'save').at(-1), ['save', { resource_limits: { memory: '1GiB' } }]);
  const cpu = s.q('#fleet-run-cpu');
  cpu.value = 'lots';
  await s.harness.act(() => s.harness.fireEvent(cpu, 'input'));
  const saves = s.runLog.filter((l) => l[0] === 'save').length;
  await s.click(s.q('#fleet-run-limits'));
  assert.equal(s.runLog.filter((l) => l[0] === 'save').length, saves, 'a non-numeric cpu is rejected, never sent');
});

test('spawn requests: approve with overrides, deny with a reason, abandon an unconfirmed launch, and ask a peer for a worker', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Spawn requests/.test(b.textContent)));
  const doc = s.harness.document;
  const fill = async (sel, v, ev = 'input') => { const el = doc.querySelector(sel); el.value = v; await s.harness.act(() => s.harness.fireEvent(el, ev)); };
  assert.deepEqual([...s.mounted.container.querySelectorAll('#fleet-spawn-requests tbody tr')].map((r) => r.dataset.spawn), ['7', '6'], 'decided requests are hidden by default');
  assert.match(s.q('[data-spawn="7"]').textContent, /requester-paid/);
  assert.match(s.q('#fleet-outbox').textContent, /failed.*peer offline/s);
  assert.match(s.q('[data-spawn="7"] [data-requested]').textContent, /harness codex · model gpt-5 \(dropped\) · effort high$/, 'the listing shows the requested launch settings');
  await s.click(s.q('[data-spawn="7"] [data-fa="approve"]'));
  assert.equal(doc.querySelector('#fleet-spawn-chat').textContent, 'The brief starts a chat thread in ch:ops/main, under the name of ada@forge. Everybody in that channel can read it.');
  const setting = (k) => doc.querySelector(`#fleet-spawn-requested [data-setting="${k}"]`).textContent;
  assert.match(setting('harness'), /harness codex$/);
  assert.match(setting('model'), /gpt-5 — dropped on approval: the peer may no longer choose it/);
  assert.match(setting('effort'), /effort high$/);
  assert.equal(doc.querySelector('#fleet-spawn-harness').placeholder, 'requested: codex', 'the placeholder names what will actually apply');
  assert.equal(doc.querySelector('#fleet-spawn-model').placeholder, 'profile default (requested gpt-5 is dropped)');
  assert.equal(doc.querySelector('#fleet-spawn-effort').placeholder, 'requested: high');
  assert.equal(doc.querySelector('#fleet-spawn-cwd').placeholder, 'group default');
  // Naming another harness drops the effort the peer chose for codex.
  await fill('#fleet-spawn-harness', 'claude');
  assert.match(setting('harness'), /codex — replaced by your value/);
  assert.match(setting('effort'), /high — dropped on approval: chosen for another harness/);
  assert.equal(doc.querySelector('#fleet-spawn-effort').placeholder, 'profile default (requested high is dropped)');
  await fill('#fleet-spawn-harness', 'codex');
  assert.match(setting('effort'), /effort high$/, 'the requested harness by hand keeps the effort chosen for it');
  await fill('#fleet-spawn-harness', 'claude');
  await fill('#fleet-spawn-cwd', '/srv/ops');
  await fill('#fleet-spawn-effort', 'low');
  assert.match(setting('effort'), /high — replaced by your value/);
  await s.click(doc.querySelector('#fleet-spawn-approve-go'));
  assert.match(s.confirms.at(-1).body, /starts in your group ops on this node, as you.*ada@forge's model gateway \(requester-paid.*worker permissions in the node profile.*Everybody in that channel can read it\./);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'approveSpawn'), ['approveSpawn', 7, { cwd: '/srv/ops', harness: 'claude', effort: 'low' }], 'unchanged requested fields are not sent as overrides');
  assert.match(s.toasts.at(-1), /Started fixer in ops — requested model not applied/);
  await s.click(s.q('[data-spawn="7"] [data-fa="deny"]'));
  await fill('#fleet-spawn-deny-reason', ' no capacity ');
  await s.click(doc.querySelector('#fleet-spawn-deny-go'));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'denySpawn'), ['denySpawn', 7, 'no capacity']);
  await s.click(s.q('[data-spawn="6"] [data-fa="abandon"]'));
  assert.match(s.confirms.at(-1).body, /original worker may still appear late \(agt_late1\)/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'abandonSpawn'), ['abandonSpawn', 6]);
  await s.click(s.q('#fleet-spawn-new'));
  assert.equal(doc.querySelector('#fleet-spawn-send-go').disabled, true, 'a brief and group are needed');
  await fill('#fleet-spawn-group', 'ops');
  await fill('#fleet-spawn-brief', 'Review the release notes');
  await s.click(doc.querySelector('#fleet-spawn-send-go'));
  assert.match(s.confirms.at(-1).body, /forge's operator gets your brief for its group ops.*starts right away without its operator deciding/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'sendSpawn'), ['sendSpawn', { brief: 'Review the release notes', group: 'ops', peer: 'inst_forge' }]);
  const all = s.q('.fa-spawns input[type=checkbox]');
  await s.check(all);
  assert.equal(s.mounted.container.querySelectorAll('#fleet-spawn-requests tbody tr').length, 3);
});

test('grant launch settings and model gateway scopes reach the grant body and the confirm', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="grants"]'));
  const pick = (sel, value) => pickOption(s, sel, value);
  const type = async (sel, v) => { const el = s.q(sel); el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  await openAddGrant(s, { slugs: ['groups.members.spawn'], groups: ['ops'] });
  await s.click(s.q('#fleet-grant-launch-toggle'));
  await type('[data-launch="profile"]', 'opus-fast');
  await type('[data-launch="allowed_profiles"]', 'opus-fast, sonnet-review');
  await type('[data-launch="cwd"]', '/srv/ops');
  await pick('[data-launch="requester_pays"]', 'required');
  await s.click(s.q('#fleet-grant-submit'));
  assert.match(s.confirms.at(-1).body, /Workers start with profile opus-fast; selectable opus-fast, sonnet-review; directory \/srv\/ops; requester pays: required\. Its workers must use its own model gateway/);
  assert.deepEqual(s.log.filter((l) => l[0] === 'grant').at(-1)[1], { peer: 'inst_forge', slug: 'groups.members.spawn', scope: 'group=ops',
    spawn_policy: { profile: 'opus-fast', allowed_profiles: ['opus-fast', 'sonnet-review'], cwd: '/srv/ops', requester_pays: 'required', max_live: 2 } });
  // Spawn and jobs picked together: a spawn-only setting never rides along
  // on the job grant.
  await openAddGrant(s, { slugs: ['groups.members.spawn', 'jobs.run'], groups: ['ops'] });
  await s.click(s.q('#fleet-grant-launch-toggle'));
  await pick('[data-launch="requester_pays"]', 'allowed');
  await pick('[data-launch="job_approval"]', 'manual');
  await s.click(s.q('#fleet-grant-submit'));
  assert.match(s.confirms.at(-1).title, /^Grant 2 permissions to forge\?/);
  assert.match(s.confirms.at(-1).body, /Each job waits for your approval/);
  const [spawnBody, jobBody] = s.log.filter((l) => l[0] === 'grant').slice(-2).map((l) => l[1]);
  assert.equal(spawnBody.spawn_policy.requester_pays, 'allowed');
  assert.equal(spawnBody.spawn_policy.job_approval, undefined);
  assert.equal(jobBody.spawn_policy.requester_pays, undefined, 'a spawn-only setting never rides along');
  assert.equal(jobBody.spawn_policy.job_approval, 'manual');
  await openAddGrant(s, { slugs: ['models.proxy'] });
  await type('#fleet-grant-gateway', 'claude');
  await s.click(s.q('#fleet-grant-submit'));
  assert.match(s.confirms.at(-1).body, /on gateway claude only/);
  assert.deepEqual(s.log.filter((l) => l[0] === 'grant').at(-1)[1], { peer: 'inst_forge', slug: 'models.proxy', scope: 'http_proxy=claude' });
});

test('profile editor: create and edit confirm the effect, keep advanced fields, and explain a stale revision', async (t) => {
  const s = await setup(t);
  s.actions.profiles = async () => ({ profiles: [{ id: 'prof_1', name: 'test-rig', revision: 3, definition: { trust_level: 'restricted', pools: ['pool_r'], labels: ['gpu'], peer_grants: [{ slug: 'jobs.run', scope: 'group=7', spawn_policy: { max_live: 3, job_approval: 'manual' } }], worker_permissions: { 'tasks.read': { allow: true } } } }], default: null });
  await openProfiles(s, [{ id: 'pool_r', name: 'rigs', members: [] }, { id: 'pool_b', name: 'builders', members: [] }]);
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  const type = async (sel, v) => { const el = q(sel); el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  await s.click(s.q('#fleet-profile-new'));
  await type('#fleet-profile-name', 'Bad Name');
  await s.click(q('#fleet-profile-save'));
  assert.match(q('#fleet-profile-editor [role=alert]').textContent, /lowercase/);
  await type('#fleet-profile-name', 'ci-workers');
  await type('#fleet-profile-labels', 'ci, linux');
  await s.check(q('[data-pool="pool_b"]'));
  await s.click(q('#fleet-profile-add-grant'));
  await s.click(q('#fleet-profile-save'));
  assert.match(s.confirms.at(-1).body, /restricted trust, 1 peer grant\(s\) and 1 pool membership.*Nothing changes for any peer until you apply it/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'createProfile')[1], { name: 'ci-workers', definition: { trust_level: 'restricted', pools: ['pool_b'], labels: ['ci', 'linux'], peer_grants: [{ slug: 'message.direct', scope: '' }] } });
  await s.click(s.q('#fleet-profiles [data-profile="test-rig"] [data-fa="edit-profile"]'));
  assert.match(q('#fleet-profile-grants').textContent, /jobs\.run.*group #7/s);
  assert.match(q('#fleet-profile-advanced').value, /tasks\.read/);
  const lvl = q('#fleet-profile-level');
  await chooseIn(s, lvl, 'unrestricted');
  await s.click(q('#fleet-profile-save'));
  assert.match(s.confirms.at(-1).title, /revision 3 → 4/);
  assert.match(s.confirms.at(-1).body, /unrestricted trust.*created later.*applied to 1 peer\(s\); they keep their current settings until you apply it again.*Invites already issued for test-rig pin revision 3 and stop working/);
  const saved = s.log.findLast((l) => l[0] === 'saveProfile')[1];
  assert.deepEqual(saved, { id: 'prof_1', name: 'test-rig', revision: 3, definition: { trust_level: 'unrestricted', pools: ['pool_r'], labels: ['gpu'],
    peer_grants: [{ slug: 'jobs.run', scope: 'group=7', spawn_policy: { max_live: 3, job_approval: 'manual' } }], worker_permissions: { 'tasks.read': { allow: true } } } }, 'launch settings and advanced fields survive');
});

test('node settings: moving to another hub and changing labels confirm the consequence and send only changes', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click(s.q('#fleet-node-settings-open'));
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  const type = async (sel, v) => { const el = q(sel); el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  assert.equal(q('#fleet-hub-url').value, 'wss://hub.example');
  await s.click(q('#fleet-hub-save'));
  assert.match(q('#fleet-node-settings [role=alert]').textContent, /Nothing changed/);
  await type('#fleet-hub-url', 'wss://hub2.example:8470');
  await type('#fleet-hub-ca', 'certs/ca.pem');
  await s.click(q('#fleet-hub-save'));
  assert.match(q('#fleet-node-settings [role=alert]').textContent, /absolute path/);
  await type('#fleet-hub-ca', '/etc/tclaude/hub-ca.pem');
  await type('#fleet-hub-invite', 'inv-123');
  await s.click(q('#fleet-hub-save'));
  assert.match(s.confirms.at(-1).title, /Move this node to the hub at wss:\/\/hub2\.example:8470/);
  assert.match(s.confirms.at(-1).body, /nothing here is shared with a peer until you trust it.*current hub connection drops.*single-use.*\/etc\/tclaude\/hub-ca\.pem/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'hubConfig')[1], { hub_url: 'wss://hub2.example:8470', invite: 'inv-123', hub_ca_file: '/etc/tclaude/hub-ca.pem' });
  await s.click(s.q('#fleet-node-settings-open'));
  await type('#fleet-hub-url', 'wss://hub3.example');
  await s.click(q('#fleet-hub-save'));
  assert.match(s.confirms.at(-1).body, /pinned hub CA file is kept/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'hubConfig')[1], { hub_url: 'wss://hub3.example', invite: '' }, 'a move never resends the old invite');
  await s.click(s.q('#fleet-node-settings-open'));
  await type('#fleet-hub-url', 'wss://hub4.example');
  const clear = q('#fleet-hub-ca-clear'); clear.checked = true;
  await s.harness.act(() => s.harness.fireEvent(clear, 'change'));
  await s.click(q('#fleet-hub-save'));
  assert.match(s.confirms.at(-1).body, /CA file is cleared/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'hubConfig')[1], { hub_url: 'wss://hub4.example', invite: '', hub_ca_file: '' });
  await s.click(s.q('#fleet-node-settings-open'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  await type('#fleet-node-labels', 'gpu linux, bad label!');
  await s.click(q('#fleet-labels-save'));
  assert.match(q('#fleet-node-settings [role=alert]').textContent, /label!/);
  await type('#fleet-node-labels', 'gpu, linux');
  await s.click(q('#fleet-labels-save'));
  assert.match(s.confirms.at(-1).body, /Adds linux\. Removes ci\..*stops landing here/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'labels')[1], { add: ['linux'], remove: ['ci'] });
});

test('node settings: the fleet health policy reads per scope, validates, and confirms what it replaces', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click(s.q('#fleet-node-settings-open'));
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  const type = async (sel, v) => { const el = q(sel); el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'healthPolicy'), ['healthPolicy', '']);
  assert.equal(q('#fleet-health [data-signal="presence"]').hasAttribute('checked'), true);
  assert.equal(q('[data-num="debounce_seconds"]').value, '15');
  const sel = q('#fleet-health-peer');
  assert.deepEqual(await comboKeys(s.harness, sel), ['inst_forge', 'inst_lab'], 'the defaults are the box\'s none');
  await chooseIn(s, sel, 'inst_forge');
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'healthPolicy'), ['healthPolicy', 'inst_forge']);
  assert.equal(q('#fleet-health [data-signal="presence"]').hasAttribute('checked'), false);
  assert.equal(q('[data-num="disk_free_percent"]').value, '5');
  await type('[data-num="failure_count"]', '2.5');
  await s.click(q('#fleet-health-save'));
  assert.match(q('#fleet-health [role=alert]').textContent, /failures: a whole number from 0 to 256/);
  await type('[data-num="failure_count"]', '');
  const f = q('[data-signal="failures"]'); f.checked = true;
  await s.harness.act(() => s.harness.fireEvent(f, 'change'));
  await s.click(q('#fleet-health-save'));
  assert.match(s.confirms.at(-1).title, /Replace forge's fleet health policy\?/);
  assert.match(s.confirms.at(-1).body, /forge no longer follows the defaults.*Notices on: low disk, sustained high memory; repeated job \/ spawn failures\./);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'setHealth'), ['setHealth', 'inst_forge', { presence: false, resources: true, failures: true,
    disk_free_percent: 5 }], 'emptied numbers and built-in default values are left out, so they keep following the default');
  assert.match(s.toasts.at(-1), /Fleet health policy saved/);
});

test('health policy actions hit the local nodes/health route', async (t) => {
  const harness = await createPreactHarness(t);
  const { createFleetAdminActions } = await harness.importDashboardModule('js/fleet-admin-actions.js');
  const calls = [];
  const a = createFleetAdminActions({ fetchImpl: async (url, init) => { calls.push([init.method, url, init.body ? JSON.parse(init.body) : null]); return { ok: true, status: 200, json: async () => ({}) }; } });
  await a.healthPolicy();
  await a.setHealthPolicy('inst forge', { presence: true });
  assert.deepEqual(calls, [
    ['GET', '/api/federation/nodes/health?peer=', null],
    ['POST', '/api/federation/nodes/health?peer=inst%20forge', { presence: true }],
  ]);
});

test('live terminal viewers show on Peers only while someone watches, and disconnecting one says it can come back', async (t) => {
  const s = await setup(t);
  s_viewers = [{ id: 'v1', peer: 'inst_forge', agent: 'agt_a1', session: 'ada', group: 'ops', read_only: false, started: '2026-10-10T09:00:00Z', incoming: true }];
  t.after(() => { s_viewers = []; });
  await s.show();
  assert.match(s.q('#fleet-viewers').textContent, /forge.*ada.*ops.*interactive/s);
  await s.click(s.q('[data-viewer="v1"] [data-fa="kick"]'));
  assert.match(s.confirms.at(-1).body, /interactive session \(it can type, including answering harness prompts\) of ada closes now.*(any sessions\.watch \(read-only\) or sessions\.attach \(typing\) grant covers group ops — direct, all-groups or through a pool)/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'kick'), ['kick', 'v1']);
  assert.equal(s.q('#fleet-viewers'), null, 'nobody watching: nothing shown');
});

test('offers: preview then apply a config offer item by item, start a moved agent, decline, and send offers with flagged-credential handling', async (t) => {
  const s = await setup(t);
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  const type = async (el, v) => { el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  const tick = async (el, on) => { el.checked = on; await s.harness.act(() => s.harness.fireEvent(el, 'change')); };
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => b.textContent === 'Offers'));
  assert.equal(s.q('#fleet-offers-in').querySelectorAll('tbody tr').length, 3);
  assert.equal(s.q('[data-offer="off_old"] [data-fa]'), null, 'a finished offer has no actions');
  assert.match(s.q('[data-offer="off_mv"]').textContent, /agent move.*→ group ops/);
  assert.match(s.q('#fleet-offers-out').textContent, /lab.*declined/);

  // Config: a conflicting item blocks apply until it is unticked (or replaced).
  await s.click(s.q('[data-offer="off_cfg"] [data-fa="preview"]'));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'import'), ['import', 'off_cfg', { apply: false }]);
  assert.equal(q('#fleet-offer-changes').querySelectorAll('tbody tr').length, 3);
  assert.match(q('[data-item="roles/reviewer"]').textContent, /new.*security/);
  assert.match(q('[data-item="config/theme"]').textContent, /overwrites yours/);
  assert.equal(q('#fleet-offer-apply').disabled, true, 'a conflict needs replace or exclusion');
  await tick(q('[data-item="config/theme"] input'), false);
  assert.equal(q('#fleet-offer-apply').disabled, true, 'a changed selection needs a fresh preview');
  await s.click(q('#fleet-offer-preview'));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'import')[2], { apply: false, skip: ['config/theme'] });
  assert.ok(q('[data-item="config/theme"]'), 'a skipped item stays listed so it can be re-included');
  assert.equal(q('#fleet-offer-apply').disabled, false);
  await s.click(q('#fleet-offer-apply'));
  assert.match(s.confirms.at(-1).body, /^Applies 1 item from forge.*take effect immediately: 1 new\. Security-relevant: roles\/reviewer.*forge is told the offer was applied/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'import')[2], { apply: true, skip: ['config/theme'] });
  assert.equal(q('#fleet-offer-import'), null);
  assert.match(s.toasts.at(-1), /Applied 1 items from forge/);

  // Agent move: a placeholder needs a value; the confirm names the move.
  await s.click(s.q('[data-offer="off_mv"] [data-fa="preview"]'));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'import')[2], { apply: false }, 'the group bound on receipt applies unless overridden');
  assert.equal(q('#fleet-offer-skip-history'), null, 'a move always carries history');
  assert.match(q('#fleet-offer-import').textContent, /Suspected credentials in the history: api_key ×1/);
  assert.equal(q('#fleet-offer-apply').disabled, true, 'an unresolved placeholder blocks apply');
  await type(q('[data-placeholder="REPO"]'), '/srv/repo');
  await s.click(q('#fleet-offer-preview'));
  await s.click(q('#fleet-offer-apply'));
  assert.match(s.confirms.at(-1).title, /Start ada from forge/);
  assert.match(s.confirms.at(-1).body, /new agent ada on this node in \/srv\/ada.*shared conversation history.*suspected credentials: api_key ×1.*not copied\. This is a move: once it runs here, forge retires its source agent/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'import')[2], { apply: true, values: { REPO: '/srv/repo' } });
  assert.match(s.toasts.at(-1), /Started agt_new/);

  await s.click(s.q('[data-offer="off_cfg"] [data-fa="decline"]'));
  assert.match(s.confirms.at(-1).body, /payload is deleted and forge is told it was declined/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'decline'), ['decline', 'off_cfg', 'inst_forge']);

  // Offer config: flagged items are shown and need an explicit send-anyway.
  await s.click(s.q('#fleet-offer-config-open'));
  await tick(q('[data-section="roles"]'), true);
  await s.click(q('#fleet-offer-config-send'));
  assert.match(s.confirms.at(-1).body, /Sends roles to forge's operator.*free text .* is sent as written/);
  assert.match(q('#fleet-offer-config').textContent, /roles\/reviewer prompt: looks like a token/);
  assert.equal(q('#fleet-offer-config-send').disabled, true);
  await tick(q('#fleet-offer-config-allow'), true);
  await s.click(q('#fleet-offer-config-send'));
  assert.match(s.confirms.at(-1).body, /includes 1 item flagged as possible credentials/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'offerConfig')[1], { peer: 'inst_forge', only: ['roles'], allow_flagged: true });

  // Share an agent: only agents with a stable ID; the receiving group is required.
  await s.click(s.q('#fleet-share-agent-open'));
  assert.deepEqual(await comboKeys(s.harness, q('#fleet-share-agent-agent')), ['agt_a1']);
  await s.click(q('#fleet-share-agent-send'));
  assert.match(q('#fleet-share-agent [role=alert]').textContent, /receiving group/);
  await type(q('#fleet-share-agent-group'), 'team');
  await tick(q('#fleet-share-agent-history'), true);
  await s.click(q('#fleet-share-agent-send'));
  assert.match(s.confirms.at(-1).body, /and a copy of its conversation history.*group team\. ada \(agt_a1\) keeps running here/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'shareAgent')[1], { agent: 'agt_a1', peer: 'inst_forge', group: 'team', history: true, carry_permissions: false, allow_flagged: false });

  await s.click(s.q('#fleet-offer-profile-open'));
  await s.click(q('#fleet-offer-profile-send'));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'offerProfile'), ['offerProfile', 'ops-full', 'inst_forge']);
  assert.match(q('#fleet-offer-profile [role=alert]').textContent, /apply the profile to forge first/);
  assert.match(s.confirms.at(-1).body, /as one config offer/);
  s.actions.offerProfile = async () => ({ unchanged: true, offer_id: 'off_p' });
  await s.click(q('#fleet-offer-profile-send'));
  assert.match(q('#fleet-offer-profile [role=alert]').textContent, /Nothing sent: an identical offer \(off_p\)/);
  assert.ok(q('#fleet-offer-profile'), 'nothing sent: the dialog stays open');

  const m = await s.harness.importDashboardModule('js/fleet-admin-offers.js');
  const tp = { offer: { type: 'agent', teleport: { credentials: 'peer-proxy' } } };
  assert.match(m.agentConsequence('forge', tp, { agent: { name: 'ada' }, credentials: 'peer-proxy' }), /credential mode peer-proxy \(arranged with forge, not this node's own harness login\).*teleport/);
  assert.match(m.agentConsequence('forge', { offer: { type: 'agent' } }, { agent: { name: 'ada' } }), /this node's harness credentials.*keeps running there/);
});

test('offer actions address an incoming offer by ID and source peer', async (t) => {
  const harness = await createPreactHarness(t);
  const { createFleetAdminActions } = await harness.importDashboardModule('js/fleet-admin-actions.js');
  const calls = [];
  const a = createFleetAdminActions({ fetchImpl: async (url, init) => { calls.push([init.method, url, init.body ? JSON.parse(init.body) : null]); return { ok: true, status: 200, json: async () => [] }; } });
  const o = { offer: { id: 'off 1' }, peer: 'inst_forge' };
  await a.offers('in');
  await a.importOffer(o, { apply: false });
  await a.declineOffer(o);
  await a.offerProfile('rig', 'inst_forge');
  await a.moveAgent({ agent: 'agt_a1', peer: 'inst_forge', group: 'team' });
  assert.deepEqual(calls, [
    ['GET', '/api/federation/bundle-offers?direction=in', null],
    ['POST', '/api/federation/bundle-offers/off%201/import?peer=inst_forge', { apply: false }],
    ['POST', '/api/federation/bundle-offers/off%201/decline?peer=inst_forge', {}],
    ['POST', '/api/federation/profiles/rig/offer', { peer: 'inst_forge' }],
    ['POST', '/api/federation/move-agent', { agent: 'agt_a1', peer: 'inst_forge', group: 'team' }],
  ]);
});

test('moves: both directions listed, only abandonable outgoing moves offer Abandon, and the teleport freeze confirms', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Moves/.test(b.textContent)));
  const rows = [...s.mounted.container.querySelectorAll('#fleet-moves tbody tr')];
  assert.equal(rows.length, 3);
  assert.match(s.q('[data-move="m1"]').textContent, /⇢.*move.*forge.*ops.*awaiting_confirmation/s);
  assert.match(s.q('[data-move="m2"]').textContent, /⇠.*teleport.*→/s);
  assert.deepEqual(rows.filter((r) => r.querySelector('[data-fa="abandon"]')).map((r) => r.dataset.move), ['m1'], 'arriving and retiring moves cannot be abandoned');
  await s.click(s.q('[data-move="m1"] [data-fa="abandon"]'));
  assert.match(s.confirms.at(-1).body, /does not retire it here.*copy stays there as an independent agent/);
  assert.ok(s.log.some((l) => l[0] === 'abandon' && l[1] === 'm1'));
  await s.click(s.q('#fleet-teleport-toggle'));
  assert.match(s.confirms.at(-1).body, /can no longer teleport to a peer, and teleports from peers can no longer land here/);
  assert.ok(s.log.some((l) => l[0] === 'teleport' && l[1] === true));
  assert.match(s.q('#fleet-teleport').textContent, /frozen/);
});

test('moves: the move dialog spells out that the source retires and surfaces refusals', async (t) => {
  const s = await setup(t);
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Moves/.test(b.textContent)));
  await s.click(s.q('#fleet-move-open'));
  assert.deepEqual(await comboKeys(s.harness, q('#fleet-move-agent-agent')), ['agt_a1'], 'only agents with a stable ID can move');
  await s.click(q('#fleet-move-agent-send'));
  assert.match(q('#fleet-move-agent [role=alert]').textContent, /receiving group/);
  const g = q('#fleet-move-agent-group'); g.value = 'team';
  await s.harness.act(() => s.harness.fireEvent(g, 'input'));
  await s.click(q('#fleet-move-agent-send'));
  const c = s.confirms.at(-1);
  assert.match(c.title, /^Move ada to forge\?$/);
  assert.match(c.body, /^Sends ada \(agt_a1\)'s config and full conversation history .* to group team on forge\. Once forge runs its copy, ada is retired here; until then you can abandon the move on this page, but what was sent stays there\. forge picks the starting directory\.$/);
  assert.match(q('#fleet-move-agent [role=alert]').textContent, /contains credentials/);
  assert.equal(q('#fleet-move-agent-send').disabled, true, 'flagged history needs an explicit choice');
  await s.check(q('#fleet-move-agent-allow'));
  await s.click(q('#fleet-move-agent-send'));
  assert.match(s.confirms.at(-1).body, /suspected credentials \(aws_key ×1\)/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'moveAgent')[1], { agent: 'agt_a1', peer: 'inst_forge', group: 'team', allow_flagged: true });
  assert.equal(q('#fleet-move-agent'), null, 'closes when the move starts');
  assert.match(s.toasts.at(-1), /Move of ada \(agt_a1\) to forge started/);

  // With the peer's catalog, the group is picked from the groups that receive
  // agents; "another group" falls back to typing.
  s_remote = [{ peer: 'inst_forge', groups: [{ name: 'intake', caps: ['mail', 'agents_receive'] }, { name: 'ops', caps: ['mail'] }] }];
  try {
    const m = await s.harness.importDashboardModule('js/fleet-admin-model.js');
    assert.deepEqual(m.adminView({ instance_id: 'x', peers: [{ instance_id: 'inst_forge', trusted: true }], remote: s_remote }).trusted[0].receiving, ['intake']);
  } finally { s_remote = null; }
  const { moveErrorText } = await s.harness.importDashboardModule('js/fleet-admin-moves.js');
  const e = new Error('peer has not advertised agent move support'); e.code = 'unsupported_peer';
  assert.match(moveErrorText(e, 'forge'), /^forge has not advertised agent move support.*Offer a copy/);
  assert.equal(moveErrorText(new Error('boom'), 'forge'), 'boom');
});

test('jobs & repos: approve, cancel, resend and acknowledge with spelled-out consequences; send jobs; allow repositories', async (t) => {
  const s = await setup(t);
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  const type = async (el, v) => { el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  const tick = async (el, on) => { el.checked = on; await s.harness.act(() => s.harness.fireEvent(el, 'change')); };
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => b.textContent === 'Jobs & repos'));
  assert.equal(s.q('#fleet-jobs').querySelectorAll('tbody tr').length, 4);
  assert.match(s.mounted.container.textContent, /1 waiting for your approval/);
  assert.ok(s.timers.queue.some((x) => x.ms === 5000), 'the job list polls while shown');
  const acts = (id) => [...s.q(`[data-job="${id}"]`).querySelectorAll('[data-fa]')].map((b) => b.dataset.fa);
  assert.deepEqual(acts('job_in1'), ['approve', 'cancel']);
  assert.deepEqual(acts('job_in2'), ['ack']);
  assert.deepEqual(acts('job_out1'), ['cancel', 'retry', 'follow']);
  assert.deepEqual(acts('job_out2'), ['logs']);
  assert.match(s.q('[data-job="job_out1"]').textContent, /site@v2.*fix the flaky test.*codex/);

  await s.click(s.q('[data-job="job_in1"] [data-fa="approve"]'));
  assert.match(s.confirms.at(-1).body, /one-shot worker runs this shell command in tclaude@main \(group ops\) on this node, as the user tclaude runs as, for up to 600 s.*logins and network.*Command: go test \.\/pkg\/\.\.\./);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'approveJob'), ['approveJob', 'job_in1']);
  await s.click(s.q('[data-job="job_in1"] [data-fa="cancel"]'));
  assert.match(s.confirms.at(-1).body, /refused without running/);
  await s.click(s.q('[data-job="job_out1"] [data-fa="retry"]'));
  assert.match(s.confirms.at(-1).body, /same job ID.*will not run twice/);
  await s.click(s.q('[data-job="job_in2"] [data-fa="ack"]'));
  assert.match(s.confirms.at(-1).body, /Only confirm after checking that its worker and anything it started have stopped/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'ackJob'), ['ackJob', 'job_in2']);
  await s.click(s.q('[data-job="job_out2"] [data-fa="logs"]'));
  assert.match(q('#fleet-job-logs').textContent, /abcdef123456.*exit 0.*index\.html/s);
  await s.click([...q('#fleet-job-logs').querySelectorAll('button')].find((b) => b.textContent === 'Close'));

  // Fan-out: per-node refusals are reported.
  await s.click(s.q('#fleet-job-open'));
  await s.click(q('#fleet-job-send'));
  assert.match(q('#fleet-run-job [role=alert]').textContent, /at least one node/);
  await tick(q('[data-node="inst_forge"]'), true);
  await tick(q('[data-node="inst_lab"]'), true);
  await type(q('#fleet-job-repo'), 'tclaude');
  await type(q('#fleet-job-ref'), 'main');
  await type(q('#fleet-job-group'), 'ops');
  await type(q('#fleet-job-command'), 'go vet ./...');
  await s.click(q('#fleet-job-send'));
  assert.match(s.confirms.at(-1).body, /to forge, lab: a one-shot worker runs it in a checkout of tclaude at main in group ops, for up to 3600 s\. It runs as soon as a node admits it — unless that node's jobs\.run grant to you asks for manual approval/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'runJob')[1], { repo: 'tclaude', ref: 'main', group: 'ops', command: 'go vet ./...', timeout_seconds: 3600, nodes: ['inst_forge', 'inst_lab'] });
  assert.match(s.toasts.at(-1), /1 job sent; 1 refused \(lab: peer does not export this group for jobs\)/);

  // Repositories: group IDs show until names come; editing re-picks groups.
  assert.match(s.q('[data-repo="tclaude"]').textContent, /group #7/);
  await s.click(s.q('#fleet-repo-add'));
  await type(q('#fleet-repo-name'), 'site');
  await type(q('#fleet-repo-url'), 'git@example:site.git');
  await type(q('#fleet-repo-clone'), 'src/site');
  await tick(q('[data-group="ops"]'), true);
  await s.click(q('#fleet-repo-save'));
  assert.match(q('#fleet-repo [role=alert]').textContent, /absolute path/);
  await type(q('#fleet-repo-clone'), '/srv/site');
  await s.click(q('#fleet-repo-save'));
  assert.match(s.confirms.at(-1).body, /Peers granted jobs\.run in ops can ask to run commands in a checkout of \/srv\/site.*any ref they name\. Jobs run as soon as they arrive.*job_approval=manual/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'addRepo')[1], { name: 'site', url: 'git@example:site.git', clone: '/srv/site', groups: ['ops'] });
  await s.click(s.q('[data-repo="tclaude"] [data-fa="edit"]'));
  assert.match(q('#fleet-repo').textContent, /Currently group #7; tick the groups to keep/);
  await tick(q('[data-group="build"]'), true);
  await s.click(q('#fleet-repo-save'));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'updateRepo'), ['updateRepo', 'tclaude', { name: 'tclaude', url: 'git@github.com:tofutools/tclaude.git', clone: '/home/me/git/tclaude', groups: ['build'], revision: 2 }]);
  await s.click(s.q('[data-repo="tclaude"] [data-fa="disable"]'));
  assert.match(s.confirms.at(-1).body, /still waiting for approval can no longer run: approving one fails it.*Re-enable… allows it again/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'disableRepo'), ['disableRepo', 'tclaude']);
  await s.click(s.q('[data-repo="old"] [data-fa="enable"]'));
  assert.match(q('#fleet-repo-title').textContent, /Re-enable repository old/);
  await s.click(q('#fleet-repo-save'));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'updateRepo'), ['updateRepo', 'old', { name: 'old', url: 'git@x:old.git', clone: '/srv/old', groups: ['ops'], revision: 4 }], 're-enabling is a PUT with the revision');

  await s.harness.act(() => { s.activeTab.value = 'groups'; });
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.equal(s.timers.queue.filter((x) => x.ms === 5000).length, 0, 'leaving Fleet stops the job poll');
});

test('jobs: live output polls while the dialog is open and shown, waits out a 409, then switches to the stored logs', async (t) => {
  const s = await setup(t);
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  const notYet = new Error('job has not started'); notYet.status = 409; notYet.code = 'follow';
  s_output = [notYet,
    { chunks: [{ stream: 'stdout', data: btoa('building\n'), encoding: 'base64' }, { stream: 'stderr', data: btoa('warn: slow\n'), encoding: 'base64' }], cursor: 'c1', done: false, state: 'running' },
    { chunks: [{ stream: 'stdout', data: btoa('tests ok\n'), encoding: 'base64' }], cursor: 'c2', done: true, state: 'completed' }];
  t.after(() => { s_output = []; });
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => b.textContent === 'Jobs & repos'));
  await s.click(s.q('[data-job="job_out1"] [data-fa="follow"]'));
  assert.match(q('#fleet-job-wait').textContent, /Waiting for output: job has not started/);
  const step = async () => {
    const tick = s.timers.queue.find((x) => x.ms === 2000);
    assert.ok(tick, 'a follow read is scheduled');
    await s.harness.act(async () => { s.timers.queue.splice(s.timers.queue.indexOf(tick), 1); await tick.fn(); await new Promise((r) => setTimeout(r, 10)); });
  };
  await step();
  assert.match(q('#fleet-job-logs').textContent, /● live.*building.*warn: slow/s);
  assert.deepEqual(s.log.filter((l) => l[0] === 'jobOutput').map((l) => l[2]), ['', '']);
  await s.harness.act(() => { s.activeTab.value = 'groups'; });
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.equal(s.timers.queue.filter((x) => x.ms === 2000).length, 0, 'hiding Fleet stops the live output poll');
  await s.harness.act(() => { s.activeTab.value = 'fleet-admin'; });
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'jobOutput'), ['jobOutput', 'job_out1', 'c1'], 'showing it again resumes from the last cursor');
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'jobLogs'), ['jobLogs', 'job_out1'], 'done switches to the stored logs');
  assert.match(q('#fleet-job-logs').textContent, /finished.*index\.html/s);
  assert.equal(s.timers.queue.filter((x) => x.ms === 2000).length, 0, 'no more follow reads');
});

test('decodeChunks keeps a character split across reads intact, per stream', async (t) => {
  const harness = await createPreactHarness(t);
  const { decodeChunks, outputDecoders } = await harness.importDashboardModule('js/fleet-admin-jobs.js');
  const b64 = (bytes) => btoa(String.fromCharCode(...bytes));
  const euro = [0xe2, 0x82, 0xac];
  const d = outputDecoders();
  const first = decodeChunks(d, [{ stream: 'stdout', data: b64([0x31, ...euro.slice(0, 2)]), encoding: 'base64' }, { stream: 'stderr', data: b64([euro[0]]), encoding: 'base64' }]);
  assert.deepEqual(first.map((c) => c.data), ['1', '']);
  const second = decodeChunks(d, [{ stream: 'stdout', data: b64([euro[2], 0x32]), encoding: 'base64' }]);
  assert.deepEqual(second, [{ stream: 'stdout', data: '€2' }]);
  const done = decodeChunks(d, [], true);
  assert.deepEqual(done, [{ stream: 'stderr', data: '\ufffd' }], 'flush releases a dangling partial character');
});

test('appendOutput keeps each stream separately and only its newest text', async (t) => {
  const harness = await createPreactHarness(t);
  const { appendOutput, OUTPUT_KEEP, canFollow } = await harness.importDashboardModule('js/fleet-admin-jobs.js');
  let o = appendOutput({ stdout: '', stderr: '', trimmed: false }, [{ stream: 'stdout', data: 'a' }, { stream: 'stderr', data: 'b' }, { data: 'c' }]);
  assert.deepEqual(o, { stdout: 'ac', stderr: 'b', trimmed: false });
  o = appendOutput(o, [{ stream: 'stdout', data: 'x'.repeat(OUTPUT_KEEP) }]);
  assert.equal(o.stdout.length, OUTPUT_KEEP);
  assert.equal(o.trimmed, true);
  assert.equal(canFollow({ incoming: false, terminal: false, state: 'running' }), true);
  assert.equal(canFollow({ incoming: true, terminal: false, state: 'running' }), false);
  assert.equal(canFollow({ incoming: false, terminal: true, state: 'completed' }), false);
});

test('job actions hit the local job and repo routes', async (t) => {
  const harness = await createPreactHarness(t);
  const { createFleetAdminActions } = await harness.importDashboardModule('js/fleet-admin-actions.js');
  const calls = [];
  const a = createFleetAdminActions({ fetchImpl: async (url, init) => { calls.push([init.method, url, init.body ? JSON.parse(init.body) : null]); return { ok: true, status: 200, json: async () => ({}) }; } });
  await a.acknowledgeJobStopped('j1');
  await a.jobLogs('j1');
  await a.jobOutput('j1', 'c/1');
  await a.updateRepo('my repo', { revision: 3 });
  await a.disableRepo('r');
  assert.deepEqual(calls, [
    ['POST', '/api/federation/jobs/j1/acknowledge-stopped', { acknowledge_stopped: true }],
    ['GET', '/api/federation/jobs/j1/logs', null],
    ['GET', '/api/federation/jobs/j1/output?cursor=c%2F1&max_bytes=65536', null],
    ['PUT', '/api/federation/repos/my%20repo', { revision: 3 }],
    ['DELETE', '/api/federation/repos/r', null],
  ]);
});

test('model gateways: switches confirm what they revoke, leases revoke, and usage sums per gateway, peer and model', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Model gateways/.test(b.textContent)));
  assert.match(s.q('#fleet-models-master').textContent, /on \(1 of 2 enabled\)/);
  assert.match(s.q('[data-gateway="claude"]').textContent, /claude-sonnet-5-5.*500 req \/ 2M tok · 100 req \/ 500k tok · 50 req \/ 100k tok.*4 at once.*lab/s);
  assert.match(s.q('[data-gateway="openai"]').textContent, /disabled.*none/s);
  await s.click(s.q('#fleet-models-master-toggle'));
  assert.match(s.confirms.at(-1).body, /every active lease is revoked at once/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'modelSwitch'), ['modelSwitch', { disabled: true }]);
  await s.click(s.q('[data-gateway="openai"] [data-fa="gateway"]'));
  assert.match(s.confirms.at(-1).body, /charged to this node's provider account.*missing model allowlist, daily budget.*still refuses every request/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'modelSwitch'), ['modelSwitch', { name: 'openai', disabled: false }]);
  await s.click(s.q('[data-gateway="claude"] [data-fa="unblock"]'));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'modelSwitch'), ['modelSwitch', { name: 'claude', peer: 'inst_lab', disabled: false }]);
  const sel = s.q('[data-gateway="claude"] .fa-model-block');
  assert.deepEqual(await comboLabels(s.harness, sel), ['forge'], 'a blocked peer is not offered again');
  await chooseIn(s, sel, 'inst_forge');
  await s.click(s.q('[data-gateway="claude"] [data-fa="block"]'));
  assert.match(s.confirms.at(-1).body, /forge can no longer use claude.*leases on claude are revoked/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'modelSwitch'), ['modelSwitch', { name: 'claude', peer: 'inst_forge', disabled: true }]);
  assert.equal(s.mounted.container.querySelectorAll('#fleet-model-leases [data-fa="revoke-lease"]').length, 1, 'a revoked lease offers nothing');
  await s.click(s.q('[data-lease="lease_aaaaaaaaaaaa1"] [data-fa="revoke-lease"]'));
  assert.match(s.confirms.at(-1).body, /forge worker agt_w1 using this lease loses model access through claude/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'revokeLease'), ['revokeLease', 'lease_aaaaaaaaaaaa1']);
  const usage = [...s.mounted.container.querySelectorAll('#fleet-model-usage tbody tr')].map((r) => [...r.querySelectorAll('td')].map((c) => c.textContent.trim()).join('|'));
  assert.deepEqual(usage, ['claude|forge|claude-sonnet-5-5|3 (1 in progress) (1 failed)|109.5k|1.3k · 200|$0.00 (3 unpriced)']);
});

test('model gateways: add one with a pasted key, test it, edit keeping the stored key, and remove it', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Model gateways/.test(b.textContent)));
  const q = (x) => s.harness.document.querySelector(x);
  const type = async (sel, v) => { const el = q(sel); el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  await s.click(s.q('#fleet-models-add'));
  assert.equal(q('#fleet-mg-url').value, 'https://api.anthropic.com', 'the Anthropic preset fills the URL');
  assert.equal(q('#fleet-mg-header'), null, 'a preset hides the header fields');
  await s.click(q('#fleet-mg-save'));
  assert.match(q('#fleet-model-gateway [role=alert]').textContent, /name is 1-64/);
  await type('#fleet-mg-name', 'anthropic');
  await s.click(q('#fleet-mg-save'));
  assert.match(q('#fleet-model-gateway [role=alert]').textContent, /Paste the provider API key/);
  await type('#fleet-mg-key', 'sk-ant-oat01-example');
  await s.click(q('#fleet-mg-save'));
  assert.match(q('#fleet-model-gateway [role=alert]').textContent, /Claude subscription token.*needs a provider API key/);
  await type('#fleet-mg-key', '  sk-ant-test  ');
  await s.click(q('#fleet-mg-test'));
  assert.equal(s.log.findLast((l) => l[0] === 'testGateway')[1].key, 'sk-ant-test');
  assert.match(q('#fleet-mg-test-result').textContent, /lists 2 models/);
  await s.click(q('#fleet-mg-offered [data-model="claude-haiku-5-5"]'));
  assert.equal(q('#fleet-mg-models').value, 'claude-*, claude-haiku-5-5');
  await s.click(q('#fleet-mg-save'));
  assert.match(s.confirms.at(-1).body, /trusts unrestricted, and peers granted models\.proxy for anthropic.*claude-\*, claude-haiku-5-5, up to 250,000,000 tokens.*never shown again/);
  const [, name, body] = s.log.findLast((l) => l[0] === 'saveGateway');
  assert.equal(name, 'anthropic');
  assert.deepEqual(body, { name: 'anthropic', url: 'https://api.anthropic.com', header: 'x-api-key', header_prefix: '', key: 'sk-ant-test', create: true, policy: { dialect: 'anthropic', enabled: true, models: ['claude-*', 'claude-haiku-5-5'], daily_requests: 5000, daily_tokens: 250e6, peer_daily_requests: 2500, peer_daily_tokens: 125e6, session_daily_requests: 1000, session_daily_tokens: 50e6, max_input_tokens: 200000, max_output_tokens: 64000, max_concurrent: 4, requests_per_minute: 60 } });
  assert.equal(q('#fleet-model-gateway'), null, 'saving closes the dialog');

  await s.click(s.q('[data-gateway="claude"] [data-fa="edit-gateway"]'));
  assert.equal(q('#fleet-mg-name').disabled, true);
  assert.match(q('#fleet-model-gateway').textContent, /A key is stored for this gateway/);
  await type('[data-limit="max_concurrent"]', '0');
  await s.click(q('#fleet-mg-save'));
  assert.match(q('#fleet-model-gateway [role=alert]').textContent, /requests at once to a whole number above 0/);
  await type('[data-limit="max_concurrent"]', '6');
  await s.click(q('#fleet-mg-save'));
  const edited = s.log.findLast((l) => l[0] === 'saveGateway')[2];
  assert.equal(edited.key, undefined, 'a blank key keeps the stored one');
  assert.equal(edited.create, undefined);
  assert.equal(edited.policy.max_concurrent, 6);
  assert.equal(edited.policy.max_request_bytes, 1048576, 'fields the dialog does not edit round-trip');
  assert.equal(edited.policy.blocked_peers, undefined, 'blocks are not sent from a form');

  await s.click(s.q('[data-gateway="claude"] [data-fa="remove-gateway"]'));
  assert.match(s.confirms.at(-1).body, /leases are revoked.*key pasted here is deleted/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'removeGateway'), ['removeGateway', 'claude']);
});

test('my Claude subscription: set up a pasted token write-only, replace it, and forget it with a confirm', async (t) => {
  s_subscription = { set: false };
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Model gateways/.test(b.textContent)));
  const q = (x) => s.harness.document.querySelector(x);
  const type = async (sel, v) => { const el = q(sel); el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  assert.match(q('#fleet-claude-subscription-state').textContent, /not set up/);
  assert.equal(q('#fleet-claude-subscription-forget'), null);
  await s.click(q('#fleet-claude-subscription-edit'));
  assert.equal(q('#fleet-claude-subscription-token').type, 'password');
  assert.match(q('#fleet-claude-subscription').textContent, /claude setup-token.*revoke it at claude\.ai/s);
  await type('#fleet-claude-subscription-token', 'sk-ant-api03-key');
  await s.click(q('#fleet-claude-subscription-save'));
  assert.match(q('#fleet-claude-subscription [role=alert]').textContent, /setup-token/);
  await type('#fleet-claude-subscription-token', '  sk-ant-oat01-example ');
  await s.click(q('#fleet-claude-subscription-save'));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'setSubscription'), ['setSubscription', 'sk-ant-oat01-example']);
  assert.equal(q('#fleet-claude-subscription-token'), null, 'saving closes the form; the token is never shown again');
  assert.match(q('#fleet-claude-subscription-state').textContent, /stored/);
  assert.match(q('#fleet-claude-subscription-edit').textContent, /Replace/);
  await s.click(q('#fleet-claude-subscription-forget'));
  assert.match(s.confirms.at(-1).body, /Agents already running on it keep running.*revoke the token at claude\.ai/);
  assert.ok(s.log.some((l) => l[0] === 'forgetSubscription'));
  assert.match(q('#fleet-claude-subscription-state').textContent, /not set up/);
});

test('a pending key transition is information only, with no recovery command', async (t) => {
  t.after(() => { s_transition = null; });
  s_transition = { state: 'pending', old_id: 'inst_forge', new_id: 'inst_forge2', new_fingerprint: FP_NEW, received_at: '2026-10-10T09:00:00Z', accept_after: '2026-10-10T09:10:00Z' };
  const s = await setup(t);
  await s.show();
  const q = (x) => s.harness.document.querySelector(x);
  assert.match(s.q('[data-peer="inst_forge"] [data-fa="key"]').textContent, /new key pending/);
  assert.equal(s.q('[data-peer="inst_lab"] [data-fa="key"]'), null);
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="key"]'));
  assert.match(q('#fleet-key-transition').textContent, new RegExp(`inst_forge2.*${FP_NEW}.*earliest acceptance.*nothing needs doing now.*Acceptance is not guaranteed`, 's'));
  assert.equal(q('#fleet-key-preview'), null, 'pending offers no recovery command');
  assert.equal(/needs recovery|recover-peer/.test(q('#fleet-key-transition').textContent), false);
});

test('a conflicted key transition shows the recover-peer preview and, separately, the verified apply', async (t) => {
  t.after(() => { s_transition = null; });
  s_transition = { state: 'conflict', old_id: 'inst_forge', new_id: 'inst_forge2', new_fingerprint: FP_NEW, received_at: '2026-10-10T09:00:00Z', reason: 'competing successors' };
  const s = await setup(t);
  await s.show();
  const q = (x) => s.harness.document.querySelector(x);
  assert.match(s.q('[data-peer="inst_forge"] [data-fa="key"]').textContent, /competing keys/);
  await s.click(s.q('[data-peer="inst_forge"] [data-fa="key"]'));
  assert.equal(q('#fleet-key-preview').textContent, 'tclaude federation identity recover-peer inst_forge inst_forge2');
  assert.equal(q('#fleet-key-apply').textContent, `tclaude federation identity recover-peer inst_forge inst_forge2 --fingerprint ${FP_NEW} --apply`);
  assert.match(q('#fleet-key-transition').textContent, /one candidate.*others.*identity rotations.*out of band.*Only if the operator confirmed this exact candidate's fingerprint/s);
});

test('keyTransition shows only pending and conflict, and recoverCommands refuses odd IDs', async (t) => {
  const harness = await createPreactHarness(t);
  const { keyTransition, recoverCommands, normalizeFleet } = await harness.importDashboardModule('js/fleet-model.js');
  assert.equal(keyTransition({ identity_transition: { state: 'accepted' } }), null);
  assert.equal(keyTransition({}), null);
  const t1 = keyTransition({ identity_transition: { state: 'conflict', old_id: 'inst_a', new_id: 'inst_b', new_fingerprint: 'ab-cd' } });
  assert.equal(t1.state, 'conflict');
  assert.equal(recoverCommands({ ...t1, newID: 'inst_b; rm -rf ~' }), null);
  assert.equal(recoverCommands({ ...t1, newFingerprint: '$(x)' }).apply, '');
  assert.equal(recoverCommands({ ...t1, newID: '--apply' }), null, 'a flag-shaped ID never lands in a command');
  assert.equal(recoverCommands({ ...t1, newFingerprint: '--x' }).apply, '');
  const fleet = normalizeFleet({ instance_id: 'inst_self', peers: [{ instance_id: 'inst_a', trusted: true, identity_transition: { state: 'pending', old_id: 'inst_a', new_id: 'inst_b' } }] });
  assert.equal(fleet.peers[0].keyTransition.state, 'pending');
});


test('identity rotation: the consequence names every effect and the hop limit; pending and the limit block it', async (t) => {
  const harness = await createPreactHarness(t);
  const m = await harness.importDashboardModule('js/fleet-admin-identity.js');
  const p = { instance_id: 'inst_self', fingerprint: 'fp', window_seconds: 86400, hop_count: 3, hop_limit: 4, effects: { successor_linked: true, streams_reconnect: true, pending_sealed_mail_requires_resend: true, issued_model_credentials_revoked: true, requester_paid_leases_revoked: true } };
  assert.match(m.rotateConsequence(p), /preview generated nothing.*linking it to this identity.*1 d detection window.*streams.*reconnect.*must be resent.*Model credentials this node issued to peers and requester-paid model leases are revoked.*last linked rotation \(4 of 4\).*re-pairing every peer/);
  assert.match(m.rotateConsequence({ ...p, hop_count: 0 }), /linked rotation 1 of at most 4; rotation 5 needs re-pairing every peer/);
  assert.match(m.rotateConsequence({ instance_id: 'i' }), /streams.*resent.*revoked/, 'a missing flag still states the consequence');
  assert.equal(m.rotateBlock(p), '');
  assert.match(m.rotateBlock({ ...p, pending: true }), /already pending/);
  assert.match(m.rotateBlock({ ...p, hop_count: 4 }), /reached 4 linked rotations.*Re-pair/);
  assert.equal(m.localRotation({ local: { pending: false, chain: [{}] } }), null);
  assert.equal(m.localRotation({ local: { pending: true, chain: [{ new_id: 'a' }, { new_id: 'b', new_fingerprint: 'f', activate_at: '2026-10-11T00:00:00Z' }] } }).newID, 'b');
  assert.equal(m.fmtSpan(26 * 3600e3), '1 d 2 h'); assert.equal(m.fmtSpan(90 * 60e3), '1 h 30 min'); assert.equal(m.fmtSpan(5e3), '1 min');
});

test('node settings: rotate identity previews, confirms every consequence, applies, then shows the pending countdown', async (t) => {
  s_rotation = { hop_count: 1, pending: false };
  const s = await setup(t);
  await s.show();
  await s.click(s.q('#fleet-node-settings-open'));
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.match(q('#fleet-identity').textContent, /No rotation pending/);
  assert.equal(q('#fleet-rotate-open').disabled, false);
  await s.click(q('#fleet-rotate-open'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  const c = s.confirms.at(-1);
  assert.equal(c.title, 'Rotate this node\'s identity?');
  assert.equal(c.okLabel, 'Rotate identity');
  assert.equal('focusCancel' in c, false, 'Enter confirms, like every other confirm');
  assert.match(c.body, /inst_self \(self-fp-0000\).*2 d detection window.*reconnect.*resent.*revoked.*linked rotation 2 of at most 4/);
  assert.deepEqual(s.log.filter((l) => /rotat/.test(l[0])).map((l) => l[0]), ['rotations', 'rotatePreview', 'rotatePreview', 'rotate', 'rotations', 'rotatePreview']);
  assert.match(s.toasts.at(-1), /inst_succ is pending/);
  assert.match(q('#fleet-rotation-pending').textContent, /inst_succ.*succ-fp-1111.*no earlier than.*\(in 1 d 2 h\)/);
  assert.equal(q('#fleet-rotate-open').disabled, true, 'the daemon refuses a second pending rotation');
});

test('node settings: at the hop limit rotation is disabled with the re-pairing guidance', async (t) => {
  s_rotation = { hop_count: 4, pending: false };
  const s = await setup(t);
  await s.show();
  await s.click(s.q('#fleet-node-settings-open'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  const q = (x) => s.harness.document.querySelector(x);
  assert.match(q('#fleet-rotation-blocked').textContent, /reached 4 linked rotations.*Re-pair offline peers/);
  assert.equal(q('#fleet-rotate-open').disabled, true);
  s_rotation = { hop_count: 1, pending: false };
});

test('fleet dialogs close on Escape', async (t) => {
  const s = await setup(t);
  await s.show();
  const q = (x) => s.harness.document.querySelector(x);
  const esc = () => s.harness.act(() => s.harness.fireEvent(s.harness.document, 'keydown', { key: 'Escape' }));
  await s.click(s.q('#fleet-node-settings-open'));
  assert.ok(q('#fleet-node-settings'));
  await esc();
  assert.equal(q('#fleet-node-settings'), null);
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Moves/.test(b.textContent)));
  await s.click(s.q('#fleet-move-open'));
  assert.ok(q('#fleet-move-agent'));
  await esc();
  assert.equal(q('#fleet-move-agent'), null);
});

test('hub: after an admin reset the page retries once by itself', async (t) => {
  t.after(() => { s_hubGenFails = 0; });
  s_hubAdmin = false; s_hubGenFails = 1;
  const s = await setup(t);
  await openHub(s);
  const q = (x) => s.harness.document.querySelector(x);
  assert.match(q('#fleet-hub').textContent, /no admin yet/, 'one refusal: lands on the claim page');
});

test('hub: a refusal that persists past the automatic retry shows Retry', async (t) => {
  t.after(() => { s_hubGenFails = 0; });
  s_hubAdmin = false; s_hubGenFails = 2;
  const s = await setup(t);
  await openHub(s);
  const q = (x) => s.harness.document.querySelector(x);
  assert.match(q('[role=alert]').textContent, /admin generation changed/);
  await s.click(q('#fleet-hub-retry'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 30)));
  assert.match(q('#fleet-hub').textContent, /no admin yet/, 'Retry recovers');
});

async function openHub(s) {
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => b.textContent === 'Hub'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 30)));
}

test('hub: a non-admin node claims admin with the pasted token, confirming what it binds', async (t) => {
  s_hubAdmin = false;
  const s = await setup(t);
  await openHub(s);
  const q = (x) => s.harness.document.querySelector(x);
  assert.match(q('#fleet-hub').textContent, /no admin yet/);
  assert.equal(q('#fleet-hub-admissions'), null, 'nothing but the claim without admin');
  await s.click(q('#fleet-hub-claim-open'));
  await s.click(q('#fleet-hub-claim-send'));
  assert.match(q('#fleet-hub-claim [role=alert]').textContent, /Paste the claim token/);
  const tok = q('#fleet-hub-claim-token'); tok.value = '  claim-123  ';
  await s.harness.act(() => s.harness.fireEvent(tok, 'input'));
  // Enter in the token field confirms, like the Claim button.
  await s.harness.act(() => s.harness.fireEvent(tok, 'keydown', { key: 'Enter' }));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
  const c = s.confirms.at(-1);
  assert.match(c.body, /desk \(inst_self, fingerprint self-fp-0000\).*single-use.*no access to any node's content/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'hubClaim'), ['hubClaim', 'claim-123']);
  s_hubAdmin = true;
});

test('hub: admin sees health, admissions, invites, admins; admit checks ID and fingerprint; every change confirms', async (t) => {
  s_hubAdmin = true;
  const s = await setup(t);
  await openHub(s);
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  const type = async (sel, v) => { const el = q(sel); el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  assert.match(q('#fleet-hub-health').textContent, /3.*7.*140.*50\.0 MiB.*stream_reset/);
  assert.match(q('#fleet-hub-admissions [data-instance="inst_forge"]').textContent, new RegExp(FP_FORGE), 'full fingerprints');
  assert.equal(q('#fleet-hub-admissions [data-instance="inst_self"] [data-hub="revoke"]'), null, 'this node cannot revoke itself from the admissions');
  // admit
  await s.click(q('#fleet-hub-admit-open'));
  await type('#fleet-hub-admit-instance', 'forge');
  await s.click(q('#fleet-hub-admit-send'));
  assert.match(q('#fleet-hub-admit [role=alert]').textContent, /inst_/);
  const NEW_ID = 'inst_abcdefghijklmnopqrstuvwxyz';
  await type('#fleet-hub-admit-instance', NEW_ID);
  await type('#fleet-hub-admit-fp', 'abcd-efgh-ijkl-mnop-qrst-uvwx-yy');
  await s.click(q('#fleet-hub-admit-send'));
  assert.match(q('#fleet-hub-admit [role=alert]').textContent, /does not belong to inst_abcdefghijklmnopqrstuvwxyz; its fingerprint is abcd-efgh-ijkl-mnop-qrst-uvwx-yz/, 'the fingerprint is checked against the ID, not only for known peers');
  await type('#fleet-hub-admit-fp', 'ABCD EFGH IJKL MNOP QRST UVWX YZ');
  await type('#fleet-hub-admit-spaces', 'ops ci');
  await s.click(q('#fleet-hub-admit-send'));
  assert.match(s.confirms.at(-1).body, new RegExp(`${NEW_ID} with fingerprint abcd-efgh-ijkl-mnop-qrst-uvwx-yz.*spaces ops, ci`));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'admit'), ['admit', NEW_ID, ['ops', 'ci']]);
  // revoke + spaces
  await s.click(q('#fleet-hub-admissions [data-instance="inst_forge"] [data-hub="revoke"]'));
  assert.match(s.confirms.at(-1).body, /disconnected from the hub.*trust relationships on each node are unchanged/);
  const sp = q('#fleet-hub-admissions [data-instance="inst_forge"] .fa-hub-spaces'); sp.value = 'ops';
  await s.harness.act(() => s.harness.fireEvent(sp, 'change'));
  assert.match(s.confirms.at(-1).body, /in ops \(was ops, ci\)/);
  // invite shown once
  await s.click(q('#fleet-hub-invite-create'));
  assert.match(s.confirms.at(-1).body, /shown only once/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'invite'), ['invite', '', 86400]);
  assert.match(q('#fleet-hub-new-token').textContent, /hubinv-SECRET-1/);
  assert.equal(q('#fleet-hub-join-code').textContent, 'tchj_CODE-1', 'the join code leads, for the node to paste');
  assert.match(q('#fleet-hub-new-token').textContent, /Setup guide.*tclaude federation join/);
  assert.doesNotMatch(q('#fleet-hub-invites').textContent, /SECRET/, 'listings show only the hash');
  await s.click(q('#fleet-hub-invites [data-hub="revoke-invite"]'));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'revokeInvite'), ['revokeInvite', 'abcdef0123456789']);
  // admins
  await s.click(q('#fleet-hub-admins [data-instance="inst_self"] [data-hub="remove-admin"]'));
  assert.equal(s.confirms.at(-1).title, 'Give up hub admin for this node?');
  assert.match(s.confirms.at(-1).body, /1 admin\(s\) remain/);
  await s.click(q('#fleet-hub-admissions [data-instance="inst_forge"] [data-hub="make-admin"]'));
  assert.match(s.confirms.at(-1).body, new RegExp(`inst_forge \\(fingerprint ${FP_FORGE}\\) gets these hub admin capabilities: hub.admissions.manage, hub.settings.manage, hub.admins.manage.*including this node`));
  assert.ok(s.confirms.every((c) => typeof c.action === 'function'), 'every mutation runs inside a confirmation');
});

test('hub settings: effective value, source and flag-overridden marker; validated edits confirm each change; revert sends null', async (t) => {
  s_hubAdmin = true;
  const s = await setup(t);
  await openHub(s);
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  const row = (k) => q(`#fleet-hub-settings [data-setting="${k}"]`);
  assert.match(row('rotation_window').textContent, /10 min.*flag/);
  assert.match(row('bytes_per_minute').textContent, /8 MiB\/min/, 'bytes read as MiB per minute');
  assert.equal(row('bytes_per_minute').querySelector('td[title]').getAttribute('title'), '8,388,608 bytes/minute', 'the exact value stays in a tooltip');
  assert.ok(row('max_streams_per_instance').querySelector('[data-flag-overridden]'), 'flag overridden by a remote setting is marked');
  assert.equal(row('rotation_window').querySelector('[data-flag-overridden]'), null);
  const set = async (k, v) => { const el = row(k).querySelector('input'); el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  await s.click(q('#fleet-hub-settings-save'));
  assert.match(doc.querySelector('#fleet-hub [role=alert]').textContent, /Nothing changed/);
  await set('rotation_window', '30');
  await s.click(q('#fleet-hub-settings-save'));
  assert.match(doc.querySelector('#fleet-hub [role=alert]').textContent, /at least 1 min/);
  await set('rotation_window', '');
  await s.click(q('#fleet-hub-settings-save'));
  assert.match(doc.querySelector('#fleet-hub [role=alert]').textContent, /Nothing changed/, 'a cleared field drops its edit');
  await set('rotation_window', '1800');
  await set('bytes_per_minute', '16777216');
  assert.match(row('bytes_per_minute').querySelector('[data-setting-typed]').textContent, /= 16 MiB\/min/);
  await s.click(row('max_streams_per_instance').querySelector('[data-revert]'));
  await s.click(q('#fleet-hub-settings-save'));
  assert.match(s.confirms.at(-1).body, /rotation_window: 10 min → 30 min \(overrides the serve flag\).*max_streams_per_instance: back to the serve flag or default \(8\).*bytes_per_minute: 8 MiB\/min → 16 MiB\/min/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'settings'), ['settings', { rotation_window: 1800, bytes_per_minute: 16777216, max_streams_per_instance: null }], 'the hub\'s integer settings are sent as numbers');
});

test('hub log tail is text only and pages with the cursor', async (t) => {
  s_hubAdmin = true;
  const s = await setup(t);
  await openHub(s);
  const q = (x) => s.harness.document.querySelector(x);
  assert.equal(q('#fleet-hub-logs script'), null, 'log lines never become markup');
  assert.match(q('#fleet-hub-logs pre').textContent, /WARN.*<script>alert\(1\)<\/script> admission refused/);
  await s.click(q('#fleet-hub-logs-more'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
  assert.deepEqual(s.log.filter((l) => l[0] === 'logs').map((l) => l[1]), ['', 'c1']);
  assert.match(q('#fleet-hub-logs pre').textContent, /admission refused[\s\S]*later line/);
  assert.equal(q('#fleet-hub-logs-end'), null, 'a short page is not the end (the hub may stop on its byte budget)');
  await s.click(q('#fleet-hub-logs-more'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
  assert.deepEqual(s.log.filter((l) => l[0] === 'logs').map((l) => l[1]), ['', 'c1', 'c2']);
  assert.ok(q('#fleet-hub-logs-end'), 'an empty page says nothing newer yet');
  assert.ok(q('#fleet-hub-logs-more'), 'the resume cursor is kept for the next look');
});

test('hub actions use resource paths and the agreed bodies', async (t) => {
  const harness = await createPreactHarness(t);
  const { createFleetAdminActions } = await harness.importDashboardModule('js/fleet-admin-actions.js');
  const calls = [];
  const a = createFleetAdminActions({ fetchImpl: async (url, init) => { calls.push([init.method, url, init.body ? JSON.parse(init.body) : null]); return { ok: true, status: 200, json: async () => ({}) }; } });
  await a.hubClaim('t'); await a.removeHubAdmin('inst_x'); await a.revokeHubAdmission('inst_x'); await a.revokeHubInvite('h/1');
  await a.patchHubSettings({ k: null }); await a.setHubSpaces('inst_x', ['ops']); await a.hubLogs('c', 50); await a.createHubInvite('ops', 3600);
  assert.deepEqual(calls, [
    ['POST', '/api/federation/hub/claim', { token: 't' }],
    ['DELETE', '/api/federation/hub/admins/inst_x', null],
    ['DELETE', '/api/federation/hub/admissions/inst_x', null],
    ['DELETE', '/api/federation/hub/invites/h%2F1', null],
    ['PATCH', '/api/federation/hub/settings', { overrides: { k: null } }],
    ['PUT', '/api/federation/hub/spaces', { instance: 'inst_x', spaces: ['ops'] }],
    ['GET', '/api/federation/hub/logs?cursor=c&max_entries=50', null],
    ['POST', '/api/federation/hub/invites', { space: 'ops', ttl_seconds: 3600 }],
  ]);
});

test('hub identity recovery previews, confirms with the hub warning, and applies with the exact fingerprint', async (t) => {
  s_hubAdmin = true;
  const s = await setup(t);
  await openHub(s);
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  const type = async (sel, v) => { const el = q(sel); el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  await s.click(q('#fleet-hub-identity-open'));
  await type('#fleet-hub-identity-old', 'inst_zyxwvutsrqponmlkjihgfedcba');
  await type('#fleet-hub-identity-new', 'inst_abcdefghijklmnopqrstuvwxyz');
  await type('#fleet-hub-identity-fp', 'zyxw-vuts-rqpo-nmlk-jihg-fedc-ba');
  await s.click(q('#fleet-hub-identity-send'));
  assert.match(q('#fleet-hub-identity [role=alert]').textContent, /does not belong to inst_abcdefghijklmnopqrstuvwxyz/, 'recover checks the replacement fingerprint');
  await type('#fleet-hub-identity-fp', 'abcd-efgh-ijkl-mnop-qrst-uvwx-yz');
  await s.click(q('#fleet-hub-identity-send'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
  const c = s.confirms.at(-1);
  assert.match(c.body, /Revokes the old admission inst_zyxwvutsrqponmlkjihgfedcba \(fingerprint zyxw-vuts-rqpo-nmlk-jihg-fedc-ba\).*fingerprint abcd-efgh-ijkl-mnop-qrst-uvwx-yz.*old spaces \(ops\).*not transferred.*Hub: The old instance held admin/);
  assert.deepEqual(s.log.filter((l) => l[0] === 'recover'), [['recover', 'inst_zyxwvutsrqponmlkjihgfedcba', 'inst_abcdefghijklmnopqrstuvwxyz', undefined], ['recover', 'inst_zyxwvutsrqponmlkjihgfedcba', 'inst_abcdefghijklmnopqrstuvwxyz', 'abcd-efgh-ijkl-mnop-qrst-uvwx-yz']]);
  // A preview naming another identity never reaches a confirm.
  const n = s.confirms.length;
  s.harness.window.__hubEchoOther = true;
  await s.click(q('#fleet-hub-identity-open'));
  await type('#fleet-hub-identity-old', 'inst_zyxwvutsrqponmlkjihgfedcba');
  await type('#fleet-hub-identity-new', 'inst_abcdefghijklmnopqrstuvwxyz');
  await type('#fleet-hub-identity-fp', 'abcd-efgh-ijkl-mnop-qrst-uvwx-yz');
  await s.click(q('#fleet-hub-identity-send'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
  assert.equal(s.confirms.length, n);
  assert.match(q('#fleet-hub-identity [role=alert]').textContent, /previewed a different identity/);
  s.harness.window.__hubEchoOther = false;
  await s.click([...doc.querySelectorAll('#fleet-hub-identity button')].find((b) => b.textContent === 'Cancel'));
  await s.click(q('#fleet-hub-identity-open'));
  await s.click(q('#fleet-hub-identity-revoke'));
  await type('#fleet-hub-identity-old', 'inst_zyxwvutsrqponmlkjihgfedcba');
  await type('#fleet-hub-identity-fp', 'ZYXW VUTS RQPO NMLK JIHG FEDC BA');
  await s.click(q('#fleet-hub-identity-send'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
  assert.match(s.confirms.at(-1).body, /inst_zyxwvutsrqponmlkjihgfedcba \(fingerprint zyxw-vuts-rqpo-nmlk-jihg-fedc-ba\) is revoked as a rotated predecessor.*pending automatic rotation from it is cancelled/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'revokeOld'), ['revokeOld', 'inst_zyxwvutsrqponmlkjihgfedcba', 'zyxw-vuts-rqpo-nmlk-jihg-fedc-ba']);
});

test('hub lists follow next_cursor, settings come as a map, and a bodiless success counts as done', async (t) => {
  const harness = await createPreactHarness(t);
  const { createFleetAdminActions } = await harness.importDashboardModule('js/fleet-admin-actions.js');
  const urls = [];
  const body = (url) => (url.includes('hub/admissions') ? (url.includes('cursor=p2') ? { admissions: [{ instance: 'inst_b' }] } : { admissions: [{ instance: 'inst_a' }], next_cursor: 'p2' })
    : url.includes('hub/settings') ? { settings: { rotation_window: { effective: 600, source: 'flag' } } } : null);
  const a = createFleetAdminActions({ fetchImpl: async (url, init) => { urls.push([init.method, url, init.body ? JSON.parse(init.body) : null]); const b = body(url); return { ok: true, status: b ? 200 : 204, json: async () => { if (!b) throw new SyntaxError('no body'); return b; } }; } });
  assert.deepEqual((await a.hubAdmissions()).map((x) => x.instance), ['inst_a', 'inst_b']);
  assert.deepEqual(urls.slice(0, 2).map((u) => u[1]), ['/api/federation/hub/admissions?max_entries=250', '/api/federation/hub/admissions?max_entries=250&cursor=p2']);
  assert.deepEqual(await a.hubSettings(), [{ key: 'rotation_window', effective: 600, source: 'flag' }]);
  assert.equal(await a.removeHubAdmin('inst_x'), true);
  await a.recoverHubIdentity('inst_o', 'inst_n'); await a.recoverHubIdentity('inst_o', 'inst_n', 'fp-n'); await a.revokeOldHubIdentity('inst_o', 'fp-o');
  assert.deepEqual(urls.slice(-3), [
    ['POST', '/api/federation/hub/identity/recover', { old: 'inst_o', new: 'inst_n' }],
    ['POST', '/api/federation/hub/identity/recover', { old: 'inst_o', new: 'inst_n', apply: true, fingerprint: 'fp-n' }],
    ['POST', '/api/federation/hub/identity/revoke-old', { instance: 'inst_o', apply: true, fingerprint: 'fp-o' }],
  ]);
});

test('offers: inspect fetches and lists a bundle, shows entries as text only, pages a transcript, and downloads', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Offers/.test(b.textContent)));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  await s.click(q('[data-offer="off_cfg"] [data-fa="inspect"]'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.deepEqual(s.log.filter((l) => ['fetchOffer', 'contents'].includes(l[0])), [['fetchOffer', 'off_cfg', 'inst_forge'], ['contents', 'off_cfg']], 'fetch and verify before listing');
  assert.deepEqual([...doc.querySelectorAll('#fleet-bundle-entries [data-path]')].map((b) => b.dataset.path), ['manifest.json', 'history/transcript.jsonl', 'assets/logo.png', 'notes.md']);
  await s.click(q('#fleet-bundle-inspect .modal-buttons button:last-child'));
  await s.click(q('[data-offer="off_mv"] [data-fa="inspect"]'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.equal(s.log.filter((l) => l[0] === 'fetchOffer').length, 1, 'a ready offer is already fetched and verified');
  await s.click(q('#fleet-bundle-inspect .modal-buttons button:last-child'));
  await s.click(q('[data-offer="off_cfg"] [data-fa="inspect"]'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  const open = async (path) => { await s.click(q(`#fleet-bundle-entries [data-path="${path}"]`)); await s.harness.act(() => new Promise((r) => setTimeout(r, 10))); };
  await open('manifest.json');
  assert.equal(q('#fleet-bundle-text').textContent, '{\n  "name": "ada",\n  "harness": "claude"\n}', 'complete JSON is pretty-printed');
  await open('notes.md');
  assert.equal(q('#fleet-bundle-text img'), null, 'bundle content never becomes markup');
  assert.match(q('#fleet-bundle-text').textContent, /^<img src=x onerror=/);
  await open('assets/logo.png');
  assert.match(q('#fleet-bundle-binary').textContent, /binary.*not shown/);
  await open('history/transcript.jsonl');
  assert.match(q('#fleet-bundle-inspect').textContent, /Showing .* of 585\.9 KiB/);
  await s.click(q('#fleet-bundle-more'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
  assert.deepEqual(s.log.filter((l) => l[0] === 'entry' && l[1] === 'history/transcript.jsonl').map((l) => l[2]), [0, 262144]);
  assert.match(q('#fleet-bundle-text').textContent, /"one"[\s\S]*"two"/, 'the next page continues the entry');
  assert.equal(q('#fleet-bundle-more'), null);
  await s.click(q('#fleet-bundle-download'));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'download'), ['download', 'off_cfg', 'inst_forge']);
  await s.click(q('#fleet-bundle-import'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.equal(q('#fleet-bundle-inspect'), null);
  assert.ok(q('#fleet-offer-import'), 'Import… continues to the import preview');
});

test('bundle entry text: JSON lines pretty per line, partial JSON left as is', async (t) => {
  const harness = await createPreactHarness(t);
  const m = await harness.importDashboardModule('js/fleet-admin-bundle.js');
  assert.equal(m.entryText('jsonl', '{"a":1}\nnot json\n', true), '{\n  "a": 1\n}\nnot json\n');
  assert.equal(m.entryText('json', '{"a":', false), '{"a":', 'a truncated JSON entry is not reparsed');
  assert.equal(m.entryText('text', '<b>x</b>', true), '<b>x</b>');
});

test('bundle actions address the incoming offer by ID and peer, and preflight the download', async (t) => {
  const harness = await createPreactHarness(t);
  const { createFleetAdminActions } = await harness.importDashboardModule('js/fleet-admin-actions.js');
  const calls = [];
  const fetchImpl = async (url, init) => { calls.push([init.method, url]); return url.includes('download') ? { ok: false, status: 410 } : { ok: true, status: 200, json: async () => ({}) }; };
  const a = createFleetAdminActions({ fetchImpl });
  const o = { offer: { id: 'off 1' }, peer: 'inst_forge' };
  await a.fetchOffer(o); await a.offerContents(o); await a.offerEntry(o, 'history/transcript.jsonl', 262144);
  await assert.rejects(a.downloadOffer(o), /download unavailable \(HTTP 410\)/);
  assert.deepEqual(calls, [
    ['POST', '/api/federation/bundle-offers/off%201/fetch?peer=inst_forge'],
    ['GET', '/api/federation/bundle-offers/off%201/contents?peer=inst_forge'],
    ['GET', '/api/federation/bundle-offers/off%201/contents?peer=inst_forge&path=history%2Ftranscript.jsonl&offset=262144&max_bytes=262144'],
    ['HEAD', '/api/federation/bundle-offers/off%201/download?peer=inst_forge'],
  ]);
});

test('bundle inspect: a slow earlier read never replaces the entry picked after it', async (t) => {
  const harness = await createPreactHarness(t);
  const m = await harness.importDashboardModule('js/fleet-admin-bundle.js');
  const pending = new Map();
  const actions = {
    fetchOffer: async () => ({}),
    offerContents: async () => ({ entries: [{ path: 'history/transcript.jsonl', kind: 'jsonl', size: 9 }, { path: 'manifest.json', kind: 'json', size: 9 }] }),
    offerEntry: (o, path) => new Promise((resolve) => { pending.set(path, resolve); }),
  };
  const mounted = await harness.mount(harness.html`<${m.BundleInspectDialog} offer=${{ offer: { id: 'o1', type: 'agent' }, peer: 'inst_f', state: 'ready' }} label=${(x) => x} actions=${actions} toast=${() => {}} onImport=${() => {}} onDecline=${() => {}} onClose=${() => {}} />`);
  await harness.act(() => new Promise((r) => setTimeout(r, 10)));
  const q = (s) => harness.document.querySelector(s);
  await harness.act(() => q('[data-path="history/transcript.jsonl"]').click());
  await harness.act(() => q('[data-path="manifest.json"]').click());
  await harness.act(async () => { pending.get('manifest.json')({ kind: 'json', size: 9, text: '{"name":"ada"}', truncated: false }); });
  await harness.act(async () => { pending.get('history/transcript.jsonl')({ kind: 'jsonl', size: 9, text: '{"late":true}', truncated: false }); });
  await harness.act(() => new Promise((r) => setTimeout(r, 0)));
  assert.match(q('#fleet-bundle-text').textContent, /"name": "ada"/, 'the later pick stays shown');
  await mounted.unmount();
});

test('hub as a run target: readiness, the hub threat note in the confirm, and the Hub page sends the operator there', async (t) => {
  const s = await setup(t);
  const m = await s.harness.importDashboardModule('js/fleet-admin-run.js');
  const hub = { id: 'hub', hub: true, online: true };
  assert.equal(m.readiness({ ...hub, online: false }, null).text, 'not connected');
  assert.equal(m.readiness(hub, { error: { status: 403 } }).text, 'needs hub.exec');
  assert.equal(m.readiness(hub, { data: { accept_remote_scripts: true, can_exec: false } }).text, 'needs hub.exec');
  assert.equal(m.readiness(hub, { data: { accept_remote_scripts: true, can_exec: true } }).text, 'ready');
  assert.deepEqual(m.hubTarget({ hubURL: 'wss://hub.example:8470', hubState: 'connected' }), { id: 'hub', label: 'hub hub.example:8470', hub: true, online: true });
  assert.equal(m.hubTarget({ hubURL: '' }), null);
  s_hubRun = { ...s_hubRun, accept_remote_scripts: true };
  try {
    await openHub(s);
    const q = (x) => s.harness.document.querySelector(x);
    assert.match(q('#fleet-hub-scripts').textContent, /accepts scripts from admins with hub\.exec \(set by flag\).*holds hub\.exec.*can never be switched from here.*tclaude-hub.*cannot read or forge end-to-end node content/s);
    await s.click(q('#fleet-hub-run-open'));
    await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
    assert.equal(q('#fleet-run-nodes [data-node="hub"] input').getAttribute('checked'), 'true', 'the hub arrives preselected');
    const area = q('#fleet-run-script'); area.value = 'df -h';
    await s.harness.act(() => s.harness.fireEvent(area, 'input'));
    const to = q('#fleet-run-timeout'); to.value = '7200';
    await s.harness.act(() => s.harness.fireEvent(to, 'input'));
    assert.match(q('.fa-run-bar').textContent, /1–3600 s \(hub limit\)/, 'the hub\'s own timeout cap applies');
    assert.equal(q('#fleet-run-submit').disabled, true);
    to.value = '3600';
    await s.harness.act(() => s.harness.fireEvent(to, 'input'));
    assert.match(q('#fleet-run-submit').textContent, /Run on 1 node/);
    await s.click(q('#fleet-run-submit'));
    const c = s.confirms.at(-1);
    assert.equal(c.title, 'Run the script on 1 hub?');
    assert.match(c.body, /on the hub \(hub\.example\) as its service user tclaude-hub, with a 3600 s timeout.*disrupt every node's connectivity.*cannot read or forge.*full script in its audit/);
    assert.deepEqual(s.runLog.filter((l) => l[0] === 'start').at(-1).slice(1), ['hub', 'df -h', 3600]);
    // Hub jobs are read on every second 1 s tick: hub admin calls share a control budget.
    const hubReads = () => s.runLog.filter((l) => l[0] === 'job' && l[1] === 'hub').length;
    for (const expected of [0, 1]) {
      const tk = s.timers.queue.find((x) => x.ms === 1000);
      await s.harness.act(async () => { s.timers.queue.splice(s.timers.queue.indexOf(tk), 1); await tk.fn(); });
      assert.equal(hubReads(), expected);
    }
    await s.click(s.q('#fleet-run-all'));
    await s.click(q('#fleet-run-submit'));
    assert.match(s.confirms.at(-1).title, /on 3 nodes including the hub/);
    assert.match(s.confirms.at(-1).body, /tclaude user on desk, forge, and on the hub/);
  } finally {
    s_hubRun = { ...s_hubRun, accept_remote_scripts: false };
  }
});

test('hub audit: exec scripts as text for hub.exec holders, redacted otherwise; remote scripts switch is read-only', async (t) => {
  const s = await setup(t);
  await openHub(s);
  const q = (x) => s.harness.document.querySelector(x);
  const rows = [...s.harness.document.querySelectorAll('#fleet-hub-audit tbody tr')];
  assert.equal(rows.length, 3);
  assert.equal(rows[0].querySelector('details b'), null, 'script text never becomes markup');
  assert.match(rows[0].querySelector('details pre').textContent, /uptime\n<b>not markup<\/b>/);
  assert.match(rows[1].textContent, /exit 1.*the script needs hub\.exec.*sha256 cdcdcdcdcdcd…/);
  assert.equal(rows[1].querySelector('details'), null);
  assert.match(rows[2].textContent, /rolled_back.*v0\.43\.0 → v0\.44\.0/);
  await s.click(q('#fleet-hub-audit-more'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
  assert.deepEqual(s.log.filter((l) => l[0] === 'audit').map((l) => l[1]), ['', 'a3']);
  assert.equal(q('#fleet-hub-audit-more'), null, 'an empty page ends the audit');
  assert.match(q('#fleet-hub-scripts').textContent, /^\s*off/);
  assert.equal(q('#fleet-hub-scripts button, #fleet-hub-scripts input'), null, 'the switch is never toggled from here');
});

test('hub update: confirms the restart and automatic rollback, polls through the restart, shows a rollback, refuses when unsupervised', async (t) => {
  const harness = await createPreactHarness(t);
  const { NodeUpdateDialog, updateBase } = await harness.importDashboardModule('js/node-update.js');
  assert.equal(updateBase({ hub: true }), '/api/federation/hub/update');
  const queue = [];
  const timers = { setTimeout: (fn, ms) => { queue.push({ fn, ms }); return queue.length; }, clearTimeout: () => {} };
  const reads = [
    { current_version: 'v0.43.0', latest_version: 'v0.44.0', update_available: true, supervisor: 'systemd', rollback_available: false },
    new Error('hub restarting'),
    { current_version: 'v0.43.0', latest_version: 'v0.44.0', update_available: true, supervisor: 'systemd', rollback_available: false,
      job: { id: 'u1', action: 'apply', from_version: 'v0.43.0', version: 'v0.44.0', state: 'rolled_back', phase: 'rolled_back', rolled_back: true, error: 'health check failed: no hello within 60 s' } },
  ];
  const calls = [];
  const actions = {
    status: async () => { const r = reads.length > 1 ? reads.shift() : reads[0]; calls.push('status'); if (r instanceof Error) throw r; return r; },
    start: async (node, action, version) => { calls.push(['start', node.id, action, version]); return { id: 'u1', action, from_version: 'v0.43.0', version, state: 'restarting', phase: 'health_check', deadline: '2026-10-10T12:01:00Z' }; },
  };
  const confirms = [];
  const confirm = async (o) => { confirms.push(o); return true; };
  await harness.mount(harness.html`<${NodeUpdateDialog} node=${{ id: 'hub', label: 'the hub', hub: true }} actions=${actions} confirm=${confirm} toast=${() => {}} timers=${timers} onClose=${() => {}} />`);
  await harness.act(() => new Promise((r) => setTimeout(r, 10)));
  const q = (x) => harness.document.querySelector(x);
  assert.match(q('#fleet-node-update-title').textContent, /tclaude-hub/);
  assert.match(q('#fleet-hub-supervisor').textContent, /systemd/);
  await harness.act(() => q('#fleet-node-update-apply').click());
  await harness.act(() => new Promise((r) => setTimeout(r, 10)));
  assert.equal(confirms[0].title, 'Update the hub to v0.44.0?');
  assert.match(confirms[0].body, /verifies its checksum.*restarts under systemd.*Every node's hub connection drops.*not healthy by the deadline it rolls back to v0\.43\.0 automatically/);
  assert.deepEqual(calls.find((c) => Array.isArray(c)), ['start', 'hub', 'apply', 'v0.44.0']);
  await harness.act(() => new Promise((r) => setTimeout(r, 20)));
  // The read right after the start fails: the hub is restarting.
  assert.match(q('#fleet-node-update-job').textContent, /v0\.43\.0 → v0\.44\.0: restarting… \(not answering yet\) \(health check\).*or it rolls back/, 'a failed read during the restart is not an error');
  assert.equal(q('#fleet-node-update-modal [role=alert]'), null);
  const next = queue.shift();
  assert.equal(next.ms, 2000, 'the hub is re-read every 2 s through the restart (shared control budget)');
  await harness.act(async () => { next.fn(); await new Promise((r) => setTimeout(r, 10)); });
  await harness.act(() => new Promise((r) => setTimeout(r, 20)));
  const job = q('#fleet-node-update-job');
  assert.match(job.className, /fa-danger/);
  assert.match(job.textContent, /rolled back — health check failed/, 'a phase equal to the state is not repeated');
});

test('hub update: an unsupervised hub refuses with a clear reason and no update button works', async (t) => {
  const harness = await createPreactHarness(t);
  const { NodeUpdateDialog } = await harness.importDashboardModule('js/node-update.js');
  const actions = { status: async () => ({ current_version: 'v0.43.0', latest_version: 'v0.44.0', update_available: true, supervisor: null, blocked: { code: 'not_supervised', message: 'host must run serve --supervised under a verified systemd/launchd restart policy' } }), start: async () => { throw new Error('must not start'); } };
  await harness.mount(harness.html`<${NodeUpdateDialog} node=${{ id: 'hub', label: 'the hub', hub: true }} actions=${actions} confirm=${async () => true} toast=${() => {}} timers=${globalThis} onClose=${() => {}} />`);
  await harness.act(() => new Promise((r) => setTimeout(r, 10)));
  const q = (x) => harness.document.querySelector(x);
  assert.match(q('#fleet-hub-supervisor').textContent, /none/);
  assert.match(q('#fleet-hub-update-blocked').textContent, /not running under systemd or launchd.*update refused.*serve --supervised/);
  assert.equal(q('#fleet-node-update-apply').disabled, true);
});

test('hub update: opened while the hub is not answering, the dialog retries until it reads the outcome', async (t) => {
  const harness = await createPreactHarness(t);
  const { NodeUpdateDialog } = await harness.importDashboardModule('js/node-update.js');
  const queue = [];
  const timers = { setTimeout: (fn, ms) => { queue.push({ fn, ms }); return queue.length; }, clearTimeout: () => {} };
  const down = Object.assign(new Error('hub unreachable'), { status: 503 });
  const reads = [down, { current_version: 'v0.44.0', latest_version: 'v0.44.0', update_available: false, supervisor: 'launchd', job: { id: 'u2', action: 'apply', from_version: 'v0.43.0', version: 'v0.44.0', state: 'completed', phase: 'complete' } }];
  const actions = { status: async () => { const r = reads.length > 1 ? reads.shift() : reads[0]; if (r instanceof Error) throw r; return r; }, start: async () => { throw new Error('no'); } };
  await harness.mount(harness.html`<${NodeUpdateDialog} node=${{ id: 'hub', label: 'the hub', hub: true }} actions=${actions} confirm=${async () => true} toast=${() => {}} timers=${timers} onClose=${() => {}} />`);
  await harness.act(() => new Promise((r) => setTimeout(r, 20)));
  const q = (x) => harness.document.querySelector(x);
  assert.match(q('#fleet-node-update-modal [role=alert]').textContent, /not answering right now \(it may be restarting\); retrying/);
  const next = queue.shift();
  assert.equal(next.ms, 2000);
  await harness.act(async () => { next.fn(); await new Promise((r) => setTimeout(r, 20)); });
  await harness.act(() => new Promise((r) => setTimeout(r, 20)));
  assert.match(q('#fleet-node-update-job').textContent, /v0\.43\.0 → v0\.44\.0: completed\s*$/, 'no "(complete)" after completed');
  assert.equal(q('#fleet-node-update-modal [role=alert]'), null);
});

test('hub remote scripts: without hub.exec the page says it is granted on the hub host, and shows the hub warning as text', async (t) => {
  const prev = s_hubRun;
  s_hubRun = { ...s_hubRun, can_exec: false, warning: '<i>Full remote code execution</i> as tclaude-hub' };
  try {
    const s = await setup(t);
    await openHub(s);
    const box = s.harness.document.querySelector('#fleet-hub-scripts');
    assert.match(box.textContent, /does not hold hub\.exec.*hub-config\.json beside the hub database.*tclaude-hub serve --accept-remote-scripts.*tclaude-hub admin grant-exec <instance>/s);
    assert.equal(box.querySelector('i'), null, 'the hub warning never becomes markup');
    assert.match(box.textContent, /<i>Full remote code execution<\/i>/);
    assert.equal(box.querySelector('#fleet-hub-run-open'), null);
  } finally {
    s_hubRun = prev;
  }
});

test('hub phase 2 features absent from this build degrade to a plain note, never an error', async (t) => {
  const s = await setup(t);
  const run = await s.harness.importDashboardModule('js/fleet-admin-run.js');
  const missing = { status: 404, code: '' };
  const oldHub = { status: 400, code: 'operation' };
  for (const error of [missing, oldHub]) {
    assert.equal(run.readiness({ id: 'hub', hub: true, online: true }, { error }).text, 'hub scripts not available on this build');
  }
  const { NodeUpdateDialog } = await s.harness.importDashboardModule('js/node-update.js');
  for (const error of [missing, oldHub]) {
    const host = s.harness.document.createElement('div');
    s.harness.document.body.appendChild(host);
    const actions = { status: async () => { throw Object.assign(new Error('nope'), error); }, start: async () => { throw new Error('no'); } };
    const queue = [];
    const timers = { setTimeout: (fn, ms) => { queue.push({ fn, ms }); return 1; }, clearTimeout: () => {} };
    const m = await s.harness.mount(s.harness.html`<${NodeUpdateDialog} node=${{ id: 'hub', label: 'the hub', hub: true }} actions=${actions} confirm=${async () => true} toast=${() => {}} timers=${timers} onClose=${() => {}} />`, host);
    await s.harness.act(() => new Promise((r) => setTimeout(r, 20)));
    assert.match(host.querySelector('[role=alert]').textContent, /^Hub update is not available on this build of tclaude or the hub\.$/);
    assert.equal(queue.length, 0, 'an absent feature is not retried');
    await m.unmount();
  }
  const prevRun = s.actions.hubRunStatus; const prevAudit = s.actions.hubAudit;
  s.actions.hubRunStatus = async () => { throw Object.assign(new Error('404 page not found'), missing); };
  s.actions.hubAudit = async () => { throw Object.assign(new Error('unknown hub operation'), oldHub); };
  try {
    await openHub(s);
    const q = (x) => s.harness.document.querySelector(x);
    assert.match(q('#fleet-hub-scripts').textContent, /not available on this build/);
    assert.match(q('#fleet-hub-audit').textContent, /hub audit is not available on this build/);
    assert.equal(q('#fleet-hub-audit [role=alert]'), null);
  } finally {
    s.actions.hubRunStatus = prevRun; s.actions.hubAudit = prevAudit;
  }
});

test('a viewer badge opens Peers with the viewers panel filtered to its agent, until show all', async (t) => {
  const s = await setup(t);
  const rv = await s.harness.importDashboardModule('js/remote-viewers.js');
  s_viewers = [
    { id: 'v1', peer: 'inst_forge', agent: 'agt_a1', session: 'ada', group: 'ops', read_only: true, incoming: true },
    { id: 'v2', peer: 'inst_lab', agent: 'agt_b2', session: 'bob', group: 'ops', read_only: false, incoming: true },
  ];
  t.after(() => { s_viewers = []; rv.resetViewersForTest(); });
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => b.textContent === 'Offers'));
  assert.equal(s.q('#fleet-viewers'), null, 'not on Peers');
  await s.harness.act(() => { rv.viewersFocus.value = 'agt_a1'; });
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.match(s.q('#fleet-viewers-focus').textContent, /Showing who views ada now/);
  assert.ok(s.q('[data-viewer="v1"]')); assert.equal(s.q('[data-viewer="v2"]'), null, 'another agent\'s viewer is filtered out');
  await s.click(s.q('#fleet-viewers-focus button'));
  assert.equal(rv.viewersFocus.value, '');
  assert.ok(s.q('[data-viewer="v2"]'), 'show all lists every viewer again');
});


test('an arriving agent shows where it will start and why, offers the other candidates and a free path, and warns on a missing one', async (t) => {
  const s = await setup(t);
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  const type = async (el, v) => { el.value = v; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };
  const candidates = [
    { id: 'repo:r1', cwd: '/srv/checkouts/tclaude-ada', reason: 'repo_match', exists: false, checkout_required: true, repo: { id: 'r1', name: 'tclaude', ref: 'main' } },
    { id: 'same_path', cwd: '/home/x/repo', reason: 'same_path', exists: true },
    { id: 'group_default', cwd: '/work/ops', reason: 'group_default', exists: true },
  ];
  const source = { source_cwd: '/home/x/repo', source_repo: 'git@github.com:tofutools/<b>tclaude</b>.git' };
  // Like the daemon: a refused directory answers with a landing_* error that
  // carries the landing, on preview as on apply.
  const refuse = (code, status, msg, landing) => { const e = new Error(msg); e.status = status; e.code = code; e.body = { code, landing: { ...landing, candidates, ...source } }; throw e; };
  s_landing = (body) => {
    if (body.cwd) {
      if (body.cwd === '/nope' || (body.apply && body.cwd === '/srv/gone')) refuse('landing_missing', 409, 'selected receiving directory does not exist', { cwd: body.cwd, reason: 'explicit', exists: false });
      if (body.cwd === '/home/other') refuse('landing_unowned', 403, 'receiving directory is not owned by the operator', { cwd: body.cwd, reason: 'explicit', exists: true });
      return { cwd: body.cwd, reason: 'explicit', exists: true, candidates, ...source };
    }
    const c = candidates.find((x) => x.id === (body.landing || 'repo:r1'));
    return { ...c, candidates, ...source };
  };
  t.after(() => { s_landing = null; });
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => b.textContent === 'Offers'));
  await s.click(s.q('[data-offer="off_mv"] [data-fa="preview"]'));
  await type(q('[data-placeholder="REPO"]'), '/srv/repo');
  await s.click(q('#fleet-offer-preview'));

  assert.match(q('#fleet-landing-resolved').textContent, /Will start in \/srv\/checkouts\/tclaude-ada \(matched repo tclaude\) — a new isolated checkout of tclaude at main/);
  assert.equal(q('#fleet-landing-missing'), null, 'a checkout the start creates is not a missing directory');
  assert.match(q('#fleet-landing-source').textContent, /\/home\/x\/repo · repo git@github\.com:tofutools\/<b>tclaude<\/b>\.git — a hint only/);
  assert.equal(q('#fleet-landing-source b'), null, 'the sender\'s hint is text');
  assert.deepEqual([...q('#fleet-landing-choice').querySelectorAll('option')].map((o) => o.textContent),
    ['automatic (first match)', '/srv/checkouts/tclaude-ada — matched repo tclaude (new checkout)', '/home/x/repo — same path exists here', '/work/ops — group default dir']);
  assert.equal(q('#fleet-offer-apply').disabled, false);
  assert.equal(q('#fleet-offer-keep-paths'), null, 'keep-paths would silently override the picker');

  // Picking a candidate previews at once with it.
  const sel = q('#fleet-landing-choice');
  await chooseIn(s, sel, 'group_default'); await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.equal(s.log.findLast((l) => l[0] === 'import')[2].landing, 'group_default');
  assert.match(q('#fleet-landing-resolved').textContent, /Will start in \/work\/ops \(group default dir\)/);

  // A typed path wins over the picked candidate; a missing one warns and blocks.
  await type(q('#fleet-offer-cwd'), '/nope');
  await s.click(q('#fleet-offer-preview'));
  const body = s.log.findLast((l) => l[0] === 'import')[2];
  assert.equal(body.cwd, '/nope'); assert.equal(body.landing, undefined, 'cwd wins, as --cwd over --landing');
  assert.match(q('#fleet-landing-resolved').textContent, /\/nope does not exist on this node/);
  assert.equal(q('#fleet-offer-apply').disabled, true, 'a missing directory cannot start the agent');

  // A directory another user owns is refused, not shown as where it starts.
  await type(q('#fleet-offer-cwd'), '/home/other');
  await s.click(q('#fleet-offer-preview'));
  assert.match(q('#fleet-landing-resolved').textContent, /\/home\/other is not usable: it must be an absolute directory this node's operator owns/);
  assert.doesNotMatch(q('#fleet-offer-landing').textContent, /Will start in/);
  assert.equal(q('#fleet-offer-apply').disabled, true, 'an unowned directory cannot start the agent');

  // A directory that vanished before apply comes back as a landing refusal to pick from.
  await type(q('#fleet-offer-cwd'), '/srv/gone');
  await s.click(q('#fleet-offer-preview'));
  await s.click(q('#fleet-offer-apply'));
  assert.match(s.confirms.at(-1).body, /new agent ada on this node in \/srv\/gone \(your choice\)/);
  assert.match(q('#fleet-offer-import .fa-danger[role="alert"]').textContent, /selected receiving directory does not exist/);
  assert.match(q('#fleet-landing-resolved').textContent, /\/srv\/gone does not exist/);
  assert.equal(q('#fleet-offer-apply').disabled, true, 'a refused apply needs a new preview');
  assert.match(q('#fleet-offer-import').textContent, /--cwd … \| --landing ID/);
});

test('sending an agent says the receiver picks its directory, and names the repo hint once sent', async (t) => {
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => b.textContent === 'Offers'));
  await s.click(s.q('#fleet-share-agent-open'));
  assert.match(s.q('#fleet-share-agent-landing').textContent, /the receiver chooses on accept/);
  const g = s.q('#fleet-share-agent-group'); g.value = 'ops'; await s.harness.act(() => s.harness.fireEvent(g, 'input'));
  await s.click(s.q('#fleet-share-agent-send'));
  assert.match(s.confirms.at(-1).body, /picks the starting directory when it accepts: a matching repo from its own allowlist/);
  assert.match(s.toasts.at(-1), /chooses the directory on accept \(repo hint git@github\.com:tofutools\/tclaude\.git\)/);
});

test('moves: the group is picked from the peer\'s receiving groups, with typing as the fallback', async (t) => {
  const harness = await createPreactHarness(t);
  const { MoveAgentDialog } = await harness.importDashboardModule('js/fleet-admin-moves.js');
  const sent = []; const confirms = [];
  const actions = { moveAgent: async (b) => { sent.push(b); return {}; } };
  const confirm = async (o) => { confirms.push(o); return o.action(); };
  const peers = [{ id: 'inst_forge', label: 'forge', receiving: ['intake', 'labs'] }, { id: 'inst_lab', label: 'lab', receiving: [] }];
  const mounted = await harness.mount(harness.html`<${MoveAgentDialog} peers=${peers} agents=${[{ id: 'agt_a1', label: 'ada' }]} actions=${actions} confirm=${confirm} onClose=${() => {}} onDone=${() => {}} />`);
  const q = (x) => harness.document.querySelector(x);
  assert.equal(q('#fleet-move-agent-group-pick input').value, 'pick a group that receives agents…');
  assert.deepEqual(await comboLabels(harness, q('#fleet-move-agent-group-pick')), ['intake', 'labs', 'another group (type its name)…']);
  await comboPick(harness, q('#fleet-move-agent-group-pick'), 'labs');
  await harness.act(() => q('#fleet-move-agent-send').click());
  await harness.act(() => new Promise((r) => setTimeout(r, 10)));
  assert.equal(sent.at(-1).group, 'labs');
  await comboPick(harness, q('#fleet-move-agent-group-pick'), '\u0000other');
  assert.ok(q('#fleet-move-agent-group'), 'typing is the fallback');
  await comboPick(harness, q('#fleet-move-agent-peer'), 'inst_lab');
  assert.equal(q('#fleet-move-agent-peer').dataset.value, 'inst_lab');
  assert.equal(q('#fleet-move-agent-group-pick'), null, 'a peer listing no receiving group gets the text field');
  await mounted.unmount();
});

test('hub numbers read in human units with thousands separators', async (t) => {
  const harness = await createPreactHarness(t);
  const { settingValue, settingExact, settingPrecise, uptime } = await harness.importDashboardModule('js/fleet-admin-hub.js');
  const v = (unit, n, type = 'integer') => settingValue({ type, unit }, n);
  assert.equal(v('bytes/minute', 8388608), '8 MiB/min');
  assert.equal(v('bytes/second', 1536), '1.5 KiB/s');
  assert.equal(v('bytes/minute', 1 << 30), '1 GiB/min');
  assert.equal(v('bytes/second', 512), '512 B/s');
  assert.equal(v('seconds', 45), '45 s');
  assert.equal(v('seconds', 5400), '1 h 30 min');
  assert.equal(v('frames/minute', 100000), '100,000 frames/minute');
  assert.equal(v('', 12345), '12,345');
  assert.equal(settingValue({ type: 'bool' }, true), 'true');
  assert.equal(settingValue({ type: 'string', unit: '' }, 'x'), 'x');
  assert.equal(settingExact({ type: 'integer', unit: 'bytes/second' }, 1048576), '1,048,576 bytes/second');
  assert.equal(v('bytes/minute', 8390000), '≈ 8 MiB/min', 'a rounded figure says so');
  assert.equal(v('bytes/minute', 1048575), '≈ 1024 KiB/min');
  assert.equal(settingPrecise({ type: 'integer', unit: 'bytes/minute' }, 8390000), '≈ 8 MiB/min (8,390,000 bytes/minute)');
  assert.equal(settingPrecise({ type: 'integer', unit: 'bytes/minute' }, 8388608), '8 MiB/min');
  assert.equal(uptime(59), '0 min');
  assert.equal(uptime(3 * 3600 + 120), '3 h 2 min');
  assert.equal(uptime(2 * 86400 + 3600), '2 d 1 h');
});

test('the Boards sub-tab counts kept items with a newer version', async (t) => {
  const s = await setup(t);
  const reads = [];
  s.actions.boardUpdates = async (refresh) => { reads.push(refresh); return { notify: false, updates: [{ board: 'b', item: 'i1', name: 'x' }, { board: 'b', item: 'i2', name: 'y' }] }; };
  assert.equal(s.q('#fleet-boards-update-count'), null);
  await s.show();
  assert.deepEqual(reads, [false], 'read once when shown, without forcing a check');
  const tab = [...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Boards/.test(b.textContent));
  assert.equal(tab.querySelector('#fleet-boards-update-count').textContent, '2');
});

test('permission carry decisions are text, with explicit receiver options and confirmation', async (t) => {
  const s = await setup(t);
  const doc = s.harness.document; const q = (x) => doc.querySelector(x);
  const hostile = '<img src=x onerror=alert(1)>';
  s.actions.importOffer = async (o, body) => {
    s.log.push(['carry', body]);
    return { agent: { name: 'ada', carry_permissions: true }, cwd: '/srv/project', group: 'ops', unresolved: [],
      permissions: [{ slug: hostile, effect: 'grant', source_scope: { group: [hostile] }, scope: { group: ['ops'] }, decision: 'remap', reason: hostile }],
      ...(body.apply ? { spawn: { agent_id: 'agt_new' } } : {}) };
  };
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => b.textContent === 'Offers'));
  await s.click(s.q('[data-offer="off_mv"] [data-fa="preview"]'));
  assert.match(q('#fleet-offer-permissions').textContent, /onerror=alert\(1\)/);
  assert.equal(q('#fleet-offer-permissions img'), null);
  const sensitive = q('#fleet-offer-sensitive-permissions'); sensitive.checked = true;
  await s.harness.act(() => s.harness.fireEvent(sensitive, 'change'));
  assert.equal(q('#fleet-offer-apply').disabled, true, 'changing authority requires a fresh preview');
  await s.click(q('#fleet-offer-preview'));
  await s.click(q('#fleet-offer-apply'));
  assert.match(s.confirms.at(-1).body, /explicitly authorize carried permission administration, sandbox administration, human interaction and federation administration/);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'carry')[1], { apply: true, allow_sensitive_permissions: true });
});

test('hub: stale cleanup previews exact IDs before applying, defaults to 30 days', async (t) => {
  s_hubAdmin = true;
  const s = await setup(t);
  const calls = [];
  s.actions.cleanupHubAdmissions = async (body) => {
    calls.push(body);
    return body.apply ? { revoked: ['inst_old'], skipped: [] } : { days: 30, cutoff: '2026-09-01T00:00:00Z', instances: [{ instance: 'inst_old', name: 'old laptop', last_seen: '2026-08-01T00:00:00Z' }], more: false };
  };
  await openHub(s);
  await s.click(s.harness.document.querySelector('#fleet-hub-stale-preview'));
  assert.deepEqual(calls, [{ days: 30 }, { days: 30, cutoff: '2026-09-01T00:00:00Z', instances: ['inst_old'], apply: true }]);
  assert.match(s.confirms.at(-1).body, /old laptop inst_old/);
  assert.match(s.confirms.at(-1).body, /Admins, this node and connected instances are excluded/);
  assert.equal(s.confirms.at(-1).preformatted, true);
});

// A node that has never been set up, and the same node at later setup stages.
const freshStatus = () => ({ enabled: false, instance_id: 'inst_self', name: 'desk', fingerprint: 'self-fp-0000', peers: [] });
const joinedStatus = (extra = {}) => ({ ...freshStatus(), enabled: true, hub_url: 'wss://hub.example', hub: { state: 'connected', spaces: ['home'] }, ...extra });
const typeInto = async (s, el, value) => { el.value = value; await s.harness.act(() => s.harness.fireEvent(el, 'input')); };

test('setup progress: joining, trusting and sharing are the setup; agents using a peer is optional', async (t) => {
  const harness = await createPreactHarness(t);
  const [m, g] = await Promise.all([harness.importDashboardModule('js/fleet-admin-model.js'), harness.importDashboardModule('js/fleet-admin-setup.js')]);
  const fresh = m.adminView(freshStatus());
  let p = g.setupProgress(fresh);
  assert.deepEqual([p.current, p.done, p.total, p.complete], ['hub', 0, 3, false]);
  assert.equal(g.hubProblem(fresh.self), null, 'a node never set up has nothing to fix yet');
  const joined = m.adminView(joinedStatus());
  assert.deepEqual(joined.self.spaces, ['home']);
  assert.equal(g.setupProgress(joined).current, 'trust');
  const forge = { instance_id: 'inst_forge', label: 'forge', trusted: true, level: 'restricted' };
  assert.equal(g.setupProgress(m.adminView(joinedStatus({ peers: [forge] }))).current, 'share', 'a trusted peer with no grants has nothing shared');
  assert.equal(g.setupProgress(m.adminView(joinedStatus({ peers: [{ ...forge, level: 'unrestricted' }] }))).complete, true, 'an unrestricted peer already holds everything');
  assert.deepEqual(p.steps.map((st) => st.id), ['runhub', 'hubadmin', 'hub', 'trust', 'share', 'agents'], 'running a hub and claiming it lead, both optional');
  assert.deepEqual(g.setupProgress(joined).steps.slice(0, 2).map((st) => st.done), [true, false]);
  assert.equal(g.setupProgress(joined, { hubAdmin: true }).steps[1].done, true);
  assert.equal(g.setupProgress(fresh, { hubAdmin: true }).steps[1].done, false, 'admin of no hub is not done');
  p = g.setupProgress(m.adminView(status()));
  assert.deepEqual([p.current, p.done, p.complete], ['agents', 3, true]);
  assert.equal(p.steps.find((st) => st.id === 'agents').optional, true);

  assert.match(g.hubProblem(m.adminView({ ...joinedStatus(), hub: { state: 'refused', last_error: 'invite already used' } }).self).title, /refused/);
  assert.equal(g.hubProblem(m.adminView({ ...joinedStatus(), hub: { state: 'refused' } }).self).invite, true, 'a refusal asks for a new invite');
  assert.equal(g.hubProblem(m.adminView({ ...joinedStatus(), hub: { state: 'disconnected' } }).self).settings, true);
  assert.match(g.hubProblem(m.adminView({ ...joinedStatus(), enabled: false, hub: null }).self).title, /Federation is off/);

  const rows = m.grantRows([{ peer: 'inst_forge', slug: 'message.direct', scope: 'group=ops' }, { peer: 'inst_forge', slug: 'groups.roster.read', scope: '' }]);
  const mail = g.SHARE_PRESETS.find((x) => x.id === 'mail');
  assert.equal(g.presetHeld(mail, rows, 'ops'), false, 'an unscoped grant does not make a group preset held');
  assert.deepEqual(g.shareGrants({ peer: 'inst_forge', group: 'ops', presets: ['mail', 'spawn'], rows }), [
    { peer: 'inst_forge', slug: 'groups.roster.read', scope: 'group=ops' },
    { peer: 'inst_forge', slug: 'groups.presence.read', scope: 'group=ops' },
    { peer: 'inst_forge', slug: 'groups.members.spawn', scope: 'group=ops', spawn_policy: { max_live: 2 } },
  ], 'what the peer holds on the group is not granted again');
  assert.deepEqual(g.agentSlugs(['mail', 'roster', 'spawn', 'routes']), ['message.direct', 'groups.members.spawn', 'routes.consume']);
  assert.deepEqual(g.agentSlugs(['sessions_watch', 'sessions_attach', 'jobs']), ['sessions.watch', 'sessions.attach', 'jobs.run'], 'every shared terminal and job cap pairs with an agent grant');
  assert.deepEqual(g.capWords(['sessions_watch', 'presence', 'mail']), ['mail', 'presence', 'watch terminals']);
  assert.deepEqual(g.capWords(['future_cap']), ['future_cap'], 'a cap this build does not know is shown as is');
  assert.equal(g.sharedAlike([{ caps: ['mail', 'roster'] }, { caps: ['roster', 'mail'] }]), 'mail, roster', 'groups sharing the same are said once');
  assert.equal(g.sharedAlike([{ caps: ['mail'] }, { caps: [] }]), '');
  assert.equal(g.sharedAlike([{ caps: ['mail'] }]), '', 'a single group keeps its own column');
});

test('a node never set up opens Fleet on the setup guide and joins a hub from it', async (t) => {
  const s = await setup(t, { statusFn: freshStatus });
  await s.show();
  assert.ok(s.q('#fleet-setup'), 'the guide is the landing page');
  assert.equal(s.q('.fa-subtab[aria-selected="true"]').textContent.trim(), 'Setup guide 0/3');
  assert.equal(s.state.view.value.setupSeen, true, 'opening the guide retires the chip hint');
  assert.equal(s.q('.fs-step.on').dataset.step, 'hub');
  assert.match(s.q('.fs-identity').textContent, /inst_self.*self-fp-0000/, 'the identity a hub admin can admit by');
  const join = s.q('#fleet-setup-join');
  assert.equal(join.disabled, true, 'nothing to join without an address');
  await typeInto(s, s.q('#fleet-setup-hub'), 'http://hub.home');
  await s.click(join);
  assert.match(s.q('.fs-body [role="alert"]').textContent, /wss:\/\/host/);
  assert.equal(s.log.some((l) => l[0] === 'hubConfig'), false);
  await typeInto(s, s.q('#fleet-setup-hub'), 'wss://hub.home:8470');
  await typeInto(s, s.q('#fleet-setup-invite'), 'tchi_abc');
  await s.click(join);
  assert.match(s.confirms.at(-1).title, /Connect to the hub at wss:\/\/hub\.home:8470/);
  assert.match(s.confirms.at(-1).body, /single-use/);
  assert.deepEqual(s.log.find((l) => l[0] === 'hubConfig'), ['hubConfig', { hub_url: 'wss://hub.home:8470', invite: 'tchi_abc', enabled: true }]);
  assert.match(s.toasts.at(-1), /connecting/);
});

// The preview is debounced; give it its timer and the daemon's answer.
const settle = (s) => s.harness.act(() => pass(200));

test('a pasted join code previews what the daemon would apply and joins in one confirmation', async (t) => {
  holdClock(t);
  const s = await setup(t, { statusFn: freshStatus });
  await s.show();
  assert.equal(s.q('#fleet-setup-code-join'), null, 'no join-code button before a code');
  await typeInto(s, s.q('#fleet-setup-code'), 'tchj_BAD');
  await settle(s);
  assert.match(s.q('#fleet-setup-code-preview').textContent, /cut short or altered/);
  assert.equal(s.q('#fleet-setup-code-join').disabled, true, 'a code the daemon refuses cannot be joined');
  await typeInto(s, s.q('#fleet-setup-code'), 'tchj_OLD');
  await settle(s);
  assert.match(s.q('#fleet-setup-code-preview').textContent, /expired/);
  assert.equal(s.q('#fleet-setup-code-join').disabled, true, 'an expired code cannot be joined');

  await typeInto(s, s.q('#fleet-setup-code'), 'tchj_GOOD\nWRAPPED');
  await typeInto(s, s.q('#fleet-setup-name'), 'laptop');
  await settle(s);
  const card = s.q('#fleet-setup-code-preview').textContent;
  assert.match(card, /wss:\/\/hub\.home:8470.*home.*single-use.*self-signed hub\.home.*AB:CD:EF/);
  assert.doesNotMatch(card, /Replaces/, 'a node with no hub replaces nothing');
  assert.ok(!s.q('#fleet-setup-join').classList.contains('ui-btn-primary'), 'the code, not the manual form, is the primary action');
  await s.click(s.q('#fleet-setup-code-join'));
  assert.equal(s.confirms.at(-1).title, 'Join the hub at wss://hub.home:8470?');
  assert.match(s.confirms.at(-1).body, /as laptop, in space home.*single-use.*SHA-256 AB:CD:EF/);
  assert.deepEqual(s.log.find((l) => l[0] === 'join'), ['join', 'tchj_GOOD\nWRAPPED', 'laptop'], 'the daemon gets the code as pasted');
  assert.equal(s.log.some((l) => l[0] === 'hubConfig'), false, 'a join code is one route, not a config write from the page');
  assert.match(s.toasts.at(-1), /Joined/);
});

test('a bare invite pasted as a join code moves to the invite field', async (t) => {
  const s = await setup(t, { statusFn: freshStatus });
  await s.show();
  await typeInto(s, s.q('#fleet-setup-code'), ' tchi_abc ');
  assert.equal(s.q('#fleet-setup-code').value, '');
  assert.equal(s.q('#fleet-setup-invite').getAttribute('value') ?? s.q('#fleet-setup-invite').value, 'tchi_abc');
  assert.match(s.toasts.at(-1), /bare invite.*hub address/);
});

test('a refused node can rejoin with a new join code, which names the hub it replaces', async (t) => {
  holdClock(t);
  const s = await setup(t, { statusFn: () => ({ ...joinedStatus(), hub: { state: 'refused', last_error: 'invite already used' } }) });
  await s.show();
  await typeInto(s, s.q('#fleet-setup-reinvite'), 'tchj_MOVE');
  await settle(s);
  assert.match(s.q('#fleet-setup-code-preview').textContent, /Replaces.*wss:\/\/hub\.example.*connected now/);
  await s.click([...s.mounted.container.querySelectorAll('.fs-actions button')].find((b) => /Join with this code/.test(b.textContent)));
  assert.match(s.confirms.at(-1).body, /replaces the connection to wss:\/\/hub\.example, which drops now/);
  assert.deepEqual(s.log.find((l) => l[0] === 'join'), ['join', 'tchj_MOVE', '']);
});

test('a refused join explains why and retries with a new invite', async (t) => {
  const s = await setup(t, { statusFn: () => ({ ...joinedStatus(), hub: { state: 'refused', last_error: 'hub refused: invite already used' } }) });
  await s.show();
  assert.match(s.q('[data-setup-step="hub"]').textContent, /The hub refused this node.*invite already used/);
  await typeInto(s, s.q('#fleet-setup-reinvite'), 'tchi_new');
  await s.click([...s.mounted.container.querySelectorAll('.fs-actions button')].find((b) => /Retry/.test(b.textContent)));
  assert.deepEqual(s.log.find((l) => l[0] === 'hubConfig'), ['hubConfig', { invite: 'tchi_new' }], 'only the invite changes');
});

test('the guide trusts from the waiting list, shares a group as presets and shows what peers share', async (t) => {
  const s = await setup(t, { statusFn: () => joinedStatus({
    peers: [
      { instance_id: 'inst_forge', label: 'forge', name: 'forge', fingerprint: FP_FORGE, trusted: true, online: true, level: 'restricted' },
      { instance_id: 'inst_carol', name: 'Carol@Buildbox', fingerprint: FP_NEW, trusted: false, online: true },
    ],
    remote: [{ peer: 'inst_forge', groups: [{ name: 'builders', caps: ['mail', 'roster'] }, { name: 'lobby', caps: [] }] }],
  }) });
  await s.show();
  assert.equal(s.q('.fs-step.on').dataset.step, 'share', 'opens on the first step not done');
  assert.equal(s.q('#fleet-setup-group').dataset.value, 'build', 'the first group is picked');
  assert.ok(s.q('[data-preset="mail"] input').hasAttribute('checked'), 'mail is the default share');
  await s.click(s.q('#fleet-setup-share'));
  assert.equal(s.confirms.at(-1).title, 'Share build with forge?');
  assert.match(s.confirms.at(-1).body, /forge gets message\.direct .* in group build\./);
  assert.deepEqual(s.log.filter((l) => l[0] === 'grant').map((l) => l[1]), [
    { peer: 'inst_forge', slug: 'message.direct', scope: 'group=build' },
    { peer: 'inst_forge', slug: 'groups.roster.read', scope: 'group=build' },
    { peer: 'inst_forge', slug: 'groups.presence.read', scope: 'group=build' },
  ]);
  assert.match(s.toasts.at(-1), /Shared build with forge/);

  await comboPick(s.harness, s.q('#fleet-setup-group'), 'ops');
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  await s.check(s.q('[data-preset="spawn"] input'));
  assert.match(s.q('[data-setup-step="share"] .fs-actions').textContent, /Grants message\.direct, groups\.presence\.read, groups\.members\.spawn in ops/, 'the roster grant forge holds on ops is not sent again');
  assert.match(s.q('[data-setup-step="share"] .fs-cli').textContent, /tclaude federation grant forge groups\.members\.spawn --scope group=ops --max-live 2/);

  await s.click(s.q('.fs-step[data-step="trust"]'));
  assert.match(s.q('#fleet-setup-waiting').textContent, new RegExp(FP_NEW), 'the full fingerprint to compare');
  assert.match(s.q('#fleet-setup-trusted').textContent, /forge.*restricted, online/);
  await s.click(s.q('#fleet-setup-waiting [data-fa="trust"]'));
  assert.ok(s.q('#fleet-trust-modal'), 'Trust… opens the same trust dialog as Peers');
  await s.click([...s.q('#fleet-trust-modal').querySelectorAll('button')].find((b) => b.textContent === 'Cancel'));

  await s.click(s.q('.fs-step[data-step="agents"]'));
  const row = s.q('[data-peer="inst_forge"] [data-remote-group="builders"]');
  assert.match(row.textContent, /mail, roster/);
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.deepEqual([...row.querySelectorAll('[data-holder]')].map((h) => h.dataset.holder), ['group:ops', 'agent:agt_x'], 'who already uses forge/builders, by group or the whole peer');
  assert.match(row.querySelector('[data-holder="agent:agt_x"]').textContent, /all of forge/, 'a whole-peer grant is not removable per group');
  assert.equal(row.querySelector('.fs-reach-cli').dataset.cli, 'tclaude agent permissions peer-reach add --group GROUP --peer forge/builders --slug message.direct', 'the guide gives messaging only');
  assert.equal(row.querySelector('[data-reach-give]').textContent, 'Allow messaging…');
  assert.match(s.q('[data-peer="inst_forge"] [data-remote-group="lobby"]').textContent, /visible only/);

  // Give the group build access in place, then take ops's away.
  const pick = row.querySelector('.fs-reach-pick');
  assert.deepEqual([...pick.querySelectorAll('option')].map((o) => o.getAttribute('value')).filter(Boolean), ['group:build', 'agent:agt_a1'], 'holders that already have it are not offered');
  assert.equal(row.querySelector('[data-reach-give]').disabled, true);
  for (const o of pick.querySelectorAll('option')) { if (o.getAttribute('value') === 'group:build') o.setAttribute('selected', ''); else o.removeAttribute('selected'); }
  await s.harness.act(() => s.harness.fireEvent(pick, 'change'));
  await s.click(row.querySelector('[data-reach-give]'));
  assert.equal(s.confirms.at(-1).title, "Let group build (every member) use forge's builders?");
  assert.match(s.confirms.at(-1).body, /message\.direct, scoped peer=forge\/builders\. Its other grants are kept\./);
  assert.deepEqual(s.log.findLast((l) => l[0] === 'peerReach')[1], { group: 'build', slugs: ['message.direct'], peer: 'inst_forge/builders' });
  assert.match(s.toasts.at(-1), /Not every member: ada has its own grant/, 'a member whose own grant wins is named');
  assert.match(row.querySelector('[data-holder="group:ops"] button').title, /add more, scoped peer=forge\/builders/, 'a holder opens its Permissions for more');
  await s.click(row.querySelector('[data-holder="group:ops"] [data-reach-take]'));
  assert.equal(s.confirms.at(-1).title, "Stop group ops using forge's builders?");
  assert.match(s.confirms.at(-1).body, /including any added in its Permissions/, 'stopping removes every reach on the peer group, not only messaging');
  assert.deepEqual(s.log.findLast((l) => l[0] === 'peerReach')[1], { group: 'ops', slugs: ['message.direct'], peer: 'inst_forge/builders', remove: true });

  // An agent whose grant is held for local use is refused with the way out.
  for (const o of pick.querySelectorAll('option')) { if (o.getAttribute('value') === 'agent:agt_a1') o.setAttribute('selected', ''); else o.removeAttribute('selected'); }
  await s.harness.act(() => s.harness.fireEvent(pick, 'change'));
  await s.click(row.querySelector('[data-reach-give]'));
  assert.match(s.toasts.at(-1), /a group it is in/);
});

test('setup guide: the optional hub steps explain running a hub and claim its admin; a done join keeps its instructions', async (t) => {
  s_hubAdmin = false;
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Setup guide/.test(b.textContent)));
  await s.click(s.q('.fs-step[data-step="runhub"]'));
  assert.match(s.q('[data-setup-step="runhub"]').textContent, /tclaude hub serve --listen 0\.0\.0\.0:8470.*tclaude hub invite --space/);
  await s.click(s.q('.fs-step[data-step="hubadmin"]'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
  assert.equal(s.q('.fs-step[data-step="hubadmin"]').classList.contains('done'), false);
  assert.match(s.q('[data-setup-step="hubadmin"]').textContent, /no admin yet/);
  await s.click(s.q('#fleet-setup-claim'));
  const tok = s.harness.document.querySelector('#fleet-hub-claim-token'); tok.value = 'claim-9';
  await s.harness.act(() => s.harness.fireEvent(tok, 'input'));
  await s.click(s.harness.document.querySelector('#fleet-hub-claim-send'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
  assert.deepEqual(s.log.findLast((l) => l[0] === 'hubClaim'), ['hubClaim', 'claim-9']);
  assert.ok(s.q('#fleet-setup-hub-admin'), 'the claimed admin shows in place');
  assert.equal(s.q('.fs-step[data-step="hubadmin"]').classList.contains('done'), true);
  await s.click(s.q('.fs-step[data-step="hub"]'));
  assert.match(s.q('#fleet-setup-hub-howto').textContent, /How joining works.*join code/, 'a joined node can still read how joining works');
  s_hubAdmin = true;
});

test('setup guide: claiming hub admin waits for the join', async (t) => {
  const s = await setup(t, { statusFn: freshStatus });
  await s.show();
  await s.click(s.q('.fs-step[data-step="hubadmin"]'));
  assert.match(s.q('[data-setup-step="hubadmin"]').textContent, /Join the hub first/);
  assert.equal(s.q('#fleet-setup-claim'), null);
});

test('setup guide: a hub that already has admins offers no claim, only who can add this node', async (t) => {
  s_hubAdmin = false; s_hubOthers = true;
  t.after(() => { s_hubAdmin = true; s_hubOthers = false; });
  const s = await setup(t);
  await s.show();
  await s.click([...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Setup guide/.test(b.textContent)));
  await s.click(s.q('.fs-step[data-step="hubadmin"]'));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 10)));
  assert.equal(s.q('#fleet-setup-claim'), null, 'no claim token exists while the hub has admins');
  assert.match(s.q('#fleet-setup-hub-admin-other').textContent, /already has 1 admin\. An existing admin adds this node.*hub admin reset/);
});

test('a set-up node opens Fleet on Peers; the guide stays one tab away, all done', async (t) => {
  const s = await setup(t);
  await s.show();
  assert.ok(s.q('#fleet-trusted'), 'Peers is the landing page once set up');
  const tab = [...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Setup guide/.test(b.textContent));
  assert.equal(tab.textContent, 'Setup guide', 'no progress badge when done');
  await s.click(tab);
  assert.equal(s.mounted.container.querySelectorAll('.fs-step.done').length, 5, 'the hub steps, done here too: connected, and this node is a hub admin');
  assert.match(s.q('.fs-progress').textContent, /Set up/);
  assert.match(s.q('[data-setup-step="agents"]').textContent, /Let your agents use peers/);
  await s.click(s.q('.fs-step[data-step="trust"]'));
  await s.click(s.q('[data-setup-next="share"]'));
  assert.ok(s.q('[data-setup-step="share"]'), 'a done step leads on to the next');
  assert.equal(s.q('[data-setup-next="agents"]') !== null, true);
});

test('the landing is decided once: finishing setup never swaps the guide away', async (t) => {
  let current = joinedStatus({ peers: [{ instance_id: 'inst_forge', label: 'forge', name: 'forge', fingerprint: FP_FORGE, trusted: true, online: true, level: 'restricted' }] });
  const s = await setup(t, { statusFn: () => current });
  await s.show();
  assert.ok(s.q('[data-setup-step="share"]'));
  current = { ...current, peer_grants: [{ peer: 'inst_forge', slug: 'message.direct', scope: 'group=build' }] };
  await s.click(s.q('#fleet-setup-share'));
  await s.harness.act(() => { s.timers.queue.shift()?.fn(); });
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  assert.equal(s.q('.fs-step[data-step="share"]').classList.contains('done'), true, 'the status read saw the share');
  assert.ok(s.q('#fleet-setup'), 'the guide stays open after the last required step');
  assert.ok(s.q('[data-setup-next="agents"]'), 'and leads on to step 4');
});

test('a set-up node whose hub drops keeps Peers on screen', async (t) => {
  const settled = await setup(t);
  await settled.show();
  assert.ok(settled.q('#fleet-trusted'));
  const dropped = status();
  settled.actions.status = async () => ({ ...dropped, hub: { state: 'disconnected' } });
  // Await the status poll itself: it is async, and a fixed real-time wait
  // after firing it raced its reads on a slow runner.
  const poll = settled.timers.queue.find((q) => q.ms !== 5000);
  assert.ok(poll, 'the status poll is queued');
  await settled.harness.act(async () => { settled.timers.queue.splice(settled.timers.queue.indexOf(poll), 1); await poll.fn(); });
  assert.match(settled.q('.fa-identity').textContent, /disconnected/, 'the status read saw the drop');
  assert.ok(settled.q('#fleet-trusted'), 'Peers stays while the hub is down');
});

test('a request whose grant lets the peer choose nothing previews typed values as replacing it', async (t) => {
  const harness = await createPreactHarness(t);
  const { requestedSettings } = await harness.importDashboardModule('js/fleet-admin-spawns.js');
  const r = { overrides: { harness: 'codex', model: 'gpt-5' }, would_drop: ['harness', 'model'], overrides_allowed: [] };
  assert.deepEqual(requestedSettings(r).map((s) => [s.key, !!s.dropped]), [['harness', true], ['model', true]]);
  assert.deepEqual(requestedSettings(r, { harness: 'claude' }).map((s) => [s.key, !!s.replaced, !!s.dropped]), [['harness', true, false], ['model', false, true]]);
  const old = { overrides: { harness: 'codex' }, would_drop: ['harness'] };
  assert.equal(requestedSettings(old, { harness: 'claude' })[0].dropped, true, 'an older daemon without overrides_allowed falls back to would_drop');
  const launch = { overrides: { launch: { is_owner: true, approval: 'plan', tools: 'x', prompt_refs: [] } }, overrides_allowed: ['owner'] };
  assert.deepEqual(requestedSettings(launch).map((s) => [s.key, s.value, !!s.dropped]),
    [['launch:permissions', 'approval "plan", tools "x"', true], ['launch:owner', 'is_owner true', false], ['launch:prompts', 'prompt_refs []', true]],
    'launch settings preview per field that opens them, with their values');
  const switched = { overrides: { harness: 'codex', launch: { approval: 'never' } }, overrides_allowed: ['harness', 'permissions'] };
  assert.deepEqual(requestedSettings(switched, { harness: 'claude' }).map((s) => [s.key, !!s.dropped]), [['harness', false], ['launch:permissions', true]],
    'another harness drops the settings chosen for the requested one');
});

test('a section chosen on screen becomes a history entry; Back restores it', async (t) => {
  const s = await setup(t);
  const [page, core] = await Promise.all([s.harness.importDashboardModule('js/fleet-admin-page.js'), s.harness.importDashboardModule('js/nav-history-core.js')]);
  const island = await s.harness.importDashboardModule('js/fleet-admin-island.js');
  assert.deepEqual(new Set(island.SUB_PAGES.map((p) => p.id)),
    core.KNOWN_SUBTABS['fleet-admin'], 'every section has a route');
  const navigated = [];
  const onNav = (e) => navigated.push(e.detail.location);
  s.harness.document.addEventListener('tclaude:navigated', onNav);
  t.after(() => s.harness.document.removeEventListener('tclaude:navigated', onNav));
  await s.show();
  const tab = (re) => [...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => re.test(b.textContent));
  await s.click(tab(/Invites/));
  assert.deepEqual(navigated, [{ tab: 'fleet-admin', subtab: 'invites' }]);
  await s.click(tab(/Invites/));
  assert.equal(navigated.length, 1, 're-selecting the shown section records nothing');
  await s.harness.act(() => s.harness.document.dispatchEvent(new s.harness.window.CustomEvent('tclaude:restore-location', { detail: { location: { tab: 'fleet-admin', subtab: 'audit' } } })));
  assert.equal(tab(/^Audit/).getAttribute('aria-selected'), 'true', 'Back/Forward shows the section');
  assert.equal(navigated.length, 1, 'a restore is not a navigation');
  await s.harness.act(() => s.harness.document.dispatchEvent(new s.harness.window.CustomEvent('tclaude:restore-location', { detail: { location: { tab: 'fleet-admin' } } })));
  assert.equal(page.fleetAdminPage.value, '', 'the bare path is the landing');
  // Off screen, a section asked for waits for the nav click to record it.
  await s.harness.act(() => { s.activeTab.value = 'groups'; });
  const drop = await s.harness.importDashboardModule('js/fleet-move-drop.js');
  await s.harness.act(() => drop.requestFleetPage('moves'));
  assert.equal(page.fleetAdminPage.value, 'moves');
  assert.equal(navigated.length, 1);
});

test('picking whose grants Peer grants shows is a history entry; Back restores it', async (t) => {
  const s = await setup(t);
  const page = await s.harness.importDashboardModule('js/fleet-admin-page.js');
  const navigated = [];
  const onNav = (e) => navigated.push(e.detail.location);
  s.harness.document.addEventListener('tclaude:navigated', onNav);
  t.after(() => s.harness.document.removeEventListener('tclaude:navigated', onNav));
  await s.show();
  const tab = (re) => [...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => re.test(b.textContent));
  await s.click(tab(/Peer grants/));
  await s.harness.act(() => new Promise((r) => setTimeout(r, 25)));
  const pick = async (value) => {
    const sel = s.q('#fleet-grant-target');
    await chooseIn(s, sel, value);
  };
  await pick('inst_forge');
  assert.deepEqual(navigated.at(-1), { tab: 'fleet-admin', subtab: 'grants', selection: 'inst_forge' });
  await pick('*all');
  assert.deepEqual(navigated.at(-1), { tab: 'fleet-admin', subtab: 'grants' });
  const count = navigated.length;
  await s.harness.act(() => s.harness.document.dispatchEvent(new s.harness.window.CustomEvent('tclaude:restore-location', {
    detail: { location: { tab: 'fleet-admin', subtab: 'grants', selection: 'inst_forge' } },
  })));
  assert.equal(page.fleetGrantTarget.value, 'inst_forge');
  assert.equal(navigated.length, count, 'a restore is not a navigation');
});

test('the Spawn requests sub-tab counts the requests waiting for a decision', async (t) => {
  const s = await setup(t);
  await s.show();
  const tab = [...s.mounted.container.querySelectorAll('.fa-subtab')].find((b) => /Spawn requests/.test(b.textContent));
  assert.equal(tab.querySelector('#fleet-spawns-pending-count').textContent, '1', 'pending only: not launching, decided or expired');
  const { pendingSpawnCount } = await s.harness.importDashboardModule('js/fleet-admin-island.js');
  assert.equal(pendingSpawnCount([{ status: 'pending', expires_at: '2000-01-01T00:00:00Z' }]), 0, 'an expired request no longer waits');
  assert.equal(pendingSpawnCount(null), 0);
});

test('node update: the job says whether the restart kept the daemon\'s flags and environment', async (t) => {
  const harness = await createPreactHarness(t);
  const { NodeUpdateDialog, launchView } = await harness.importDashboardModule('js/node-update.js');
  assert.equal(launchView(null), null);
  assert.deepEqual(launchView({ state: 'identical' }), { ok: true, text: 'Kept flags and environment ✓' });
  const vsProfile = launchView({ state: 'identical', expected: { baseline: 'profile', state: 'differs', differences: [{ kind: 'env', change: 'changed', name: 'LANG' }] } });
  assert.equal(vsProfile.ok, false);
  assert.match(vsProfile.text, /Kept flags and environment ✓, but agentd does not run as its launch profile says/);
  assert.deepEqual(vsProfile.details, ['environment LANG changed (vs the launch profile)']);
  assert.match(launchView({ state: 'recorded', args_check: 'failed', args_check_detail: 'unknown flag: --wizard' }).text, /rejects the daemon's flags: unknown flag: --wizard/);
  const differs = { state: 'differs', differences: [
    { kind: 'flag', change: 'removed', name: '--no-tray', before: '--no-tray' },
    { kind: 'flag', change: 'changed', name: '--dashboard-port', before: '--dashboard-port=1', after: '--dashboard-port=2' },
    { kind: 'env', change: 'changed', name: 'ANTHROPIC_API_KEY' },
  ] };
  const actions = { status: async () => ({ current_version: 'v0.44.0', latest_version: 'v0.44.0', update_available: false, job: { id: 'u1', action: 'apply', version: 'v0.44.0', state: 'succeeded', phase: 'restarted', launch: differs } }), start: async () => { throw new Error('no'); } };
  await harness.mount(harness.html`<${NodeUpdateDialog} node=${{ id: 'local', label: 'this node', local: true }} actions=${actions} confirm=${async () => true} toast=${() => {}} timers=${globalThis} onClose=${() => {}} />`);
  await harness.act(() => new Promise((r) => setTimeout(r, 10)));
  const line = harness.document.querySelector('#fleet-node-update-launch');
  assert.match(line.className, /fa-warn/);
  assert.match(line.textContent, /3 differences in flags and environment after the restart/);
  assert.match(line.textContent, /--no-tray removed.*--dashboard-port changed: --dashboard-port=1 → --dashboard-port=2.*environment ANTHROPIC_API_KEY changed/s);
});
