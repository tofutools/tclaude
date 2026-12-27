import { trustBody } from './fleet-admin-model.js';
import { downloadURL } from './download.js';
import { RequestError, requestJSON } from './request-json.js';

// FleetAdminError carries the daemon's stable error code so dialogs can react
// (e.g. confirmation_required, stale_preview) instead of string-matching.
// A refused profile apply returns its plan (conflicts) in the error's body.
export class FleetAdminError extends RequestError {}

// createFleetAdminActions wraps the local-only /api/federation routes (the
// cookie-authenticated mirrors of /v1/federation; never peer-proxied).
export function createFleetAdminActions({ fetchImpl = (...a) => globalThis.fetch(...a) } = {}) {
  const call = (method, path, body) => requestJSON(`/api/federation/${path}`, { method, body, fetchImpl, ErrorClass: FleetAdminError });
  const enc = encodeURIComponent;
// rows reads a hub list response, bare or wrapped in its named field.
const rows = (v, key) => (Array.isArray(v) ? v : v?.[key] || []);
// done makes a hub mutation that succeeded without a body (204) truthy, since
// the confirm treats a falsy action result as cancelled.
const done = async (p) => (await p) ?? true;
// settingRows turns the hub's {settings:{key: descriptor}} map into rows.
const settingRows = (v) => {
  const m = v?.settings ?? v;
  return Array.isArray(m) ? m : Object.entries(m || {}).map(([key, d]) => ({ ...d, key }));
};
  // hubList reads a cursor-paged hub list whole, a bounded number of pages.
  const hubList = async (path, key) => {
    const out = [];
    let cursor = '';
    for (let page = 0; page < 40; page++) {
      const q = new URLSearchParams({ max_entries: '250' });
      if (cursor) q.set('cursor', cursor);
      const v = await call('GET', `${path}?${q}`);
      out.push(...rows(v, key));
      cursor = Array.isArray(v) ? '' : v?.next_cursor || '';
      if (!cursor) break;
    }
    return out;
  };
  const boardVersion = (board, item, version) => `boards/${enc(board)}/items/${enc(item)}/versions/${enc(version)}`;
  // pages reads a cursor-paged board list whole, a bounded number of pages.
  const pages = async (path, key) => {
    const out = [];
    let cursor = '';
    for (let page = 0; page < 20; page++) {
      const v = await call('GET', cursor ? `${path}?cursor=${enc(cursor)}` : path);
      out.push(...rows(v, key));
      cursor = v?.next_cursor || '';
      if (!cursor) break;
    }
    return out;
  };
  return Object.freeze({
    status: () => call('GET', 'status'),
    // Hub administration (tclaude federation hub …): signed requests this
    // node's daemon relays to the hub over its authenticated connection. Every
    // mutation is confirmed in the UI first.
    hubStatus: () => call('GET', 'hub/status'),
    hubClaim: (token) => done(call('POST', 'hub/claim', { token })),
    hubAdmins: async () => rows(await call('GET', 'hub/admins'), 'admins'),
    addHubAdmin: (instance, capabilities) => done(call('POST', 'hub/admins', { instance, capabilities })),
    removeHubAdmin: (instance) => done(call('DELETE', `hub/admins/${enc(instance)}`)),
    cleanupHubAdmissions: (body) => call('POST', 'hub/admissions/cleanup', body),
    hubAdmissions: () => hubList('hub/admissions', 'admissions'),
    admitToHub: (instance, spaces) => done(call('POST', 'hub/admissions', { instance, spaces })),
    revokeHubAdmission: (instance) => done(call('DELETE', `hub/admissions/${enc(instance)}`)),
    hubInvites: () => hubList('hub/invites', 'invites'),
    createHubInvite: (space, ttlSeconds) => call('POST', 'hub/invites', { space, ttl_seconds: ttlSeconds }),
    revokeHubInvite: (tokenHash) => done(call('DELETE', `hub/invites/${enc(tokenHash)}`)),
    hubSpaces: () => hubList('hub/spaces', 'spaces'),
    setHubSpaces: (instance, spaces) => done(call('PUT', 'hub/spaces', { instance, spaces })),
    hubSettings: async () => settingRows(await call('GET', 'hub/settings')),
    patchHubSettings: (overrides) => done(call('PATCH', 'hub/settings', { overrides })),
    // Identity recovery replaces a lost instance's admission with a new one;
    // revoke-old drops a rotated predecessor. Without a fingerprint they only
    // preview; apply needs the exact replacement or predecessor fingerprint.
    recoverHubIdentity: (old, nw, fingerprint = '') => call('POST', 'hub/identity/recover', fingerprint ? { old, new: nw, apply: true, fingerprint } : { old, new: nw }),
    revokeOldHubIdentity: (instance, fingerprint = '') => call('POST', 'hub/identity/revoke-old', fingerprint ? { instance, apply: true, fingerprint } : { instance }),
    hubHealth: () => call('GET', 'hub/health'),
    // Remote scripts on the hub: its accept switch (host-set, read-only here)
    // and whether this node holds hub.exec. Runs go through fleet-run-actions.
    hubRunStatus: () => call('GET', 'hub/run'),
    // The hub's audit. Exec entries carry the script only for hub.exec holders.
    hubAudit: (cursor = '', maxEntries = 100) => call('GET', `hub/audit?${new URLSearchParams({ cursor, max_entries: String(maxEntries) })}`),
    hubLogs: (cursor = '', maxEntries = 200) => call('GET', `hub/logs?${new URLSearchParams({ cursor, max_entries: String(maxEntries) })}`),
    pools: async () => (await call('GET', 'nodes/groups'))?.groups || [],
    // A preview names no level: a default profile decides it, and an explicit
    // level that differs from the profile's is refused.
    previewTrust: (opts) => call('POST', 'peers/trust', trustBody({ ...opts, level: '', preview: true })),
    trust: (opts) => call('POST', 'peers/trust', trustBody(opts)),
    // messagesOnly takes the chat channels out of a link between a group here and one of a peer
    // (a link of the trust preview's); messages go on.
    messagesOnly: (link) => requestJSON(`/api/groups/${enc(link.group)}/links/${enc(link.id)}`, { method: 'PATCH', body: { channels: false }, fetchImpl, ErrorClass: FleetAdminError }),
    removeLink: (link) => requestJSON(`/api/groups/${enc(link.group)}/links/${enc(link.id)}`, { method: 'DELETE', fetchImpl, ErrorClass: FleetAdminError }),
    untrust: (instance) => call('POST', 'peers/untrust', { instance }),
    previewUntrust: (instance) => call('POST', 'peers/untrust', { instance, preview: true }),
    setHubEnabled: (enabled) => call('POST', 'config', { enabled }),
    // Hub setup: only the fields sent change (enabled, hub_url, name, invite,
    // hub_ca_file — a path on this node).
    setHubConfig: (body) => call('POST', 'config', body),
    // Join codes (tchj_…, from a hub admin): a preview decodes one and says
    // what joining replaces; a join points this node at its hub and connects.
    joinPreview: (code) => call('POST', 'join', { code, preview: true }),
    join: (code, name = '') => call('POST', 'join', name ? { code, name } : { code }),
    // Peer reach (tclaude agent permissions peer-reach): which local agents
    // and groups may use what peers share; a change merges one peer group
    // into or out of their grants.
    peerReach: () => call('GET', 'peer-reach'),
    setPeerReach: (body) => call('POST', 'peer-reach', body),
    nodeLabels: async () => (await call('GET', 'node-labels'))?.labels || [],
    // Fleet health notice policy: the defaults ('' peer) or one peer's (the
    // effective policy, built-in defaults filled in); a save replaces it.
    healthPolicy: (peer = '') => call('GET', `nodes/health?peer=${encodeURIComponent(peer)}`),
    setHealthPolicy: (peer, policy) => call('POST', `nodes/health?peer=${encodeURIComponent(peer || '')}`, policy),
    setNodeLabels: ({ add = [], remove = [] }) => call('POST', 'node-labels', { add, remove }),
    // This node's identity rotation (tclaude federation identity rotate): the
    // preview is read-only and generates no key; apply signs the successor.
    identityRotations: () => call('GET', 'identity/rotations'),
    previewRotateIdentity: () => call('POST', 'identity/rotate', {}),
    rotateIdentity: () => call('POST', 'identity/rotate', { apply: true }),
    // Peers viewing this node's agent terminals now; kick closes one view.
    viewers: async () => (await call('GET', 'viewers')) || [],
    kickViewer: (id) => call('POST', `viewers/${encodeURIComponent(id)}/kick`, {}),
    // target is a peer instance ID or group:<pool name>.
    grants: async (target) => (await call('GET', `grants?peer=${encodeURIComponent(target)}`))?.grants || [],
    grant: (body) => call('POST', 'grants', body),
    revoke: ({ peer, slug, scope }) => call('DELETE', 'grants', { peer, slug, scope }),
    extend: ({ peer, slug, scope, expires_at: expiresAt }) => call('PATCH', 'grants', { peer, slug, scope, expires_at: expiresAt || null }),
    profiles: () => call('GET', 'profiles'),
    tokens: async () => (await call('GET', 'enroll-tokens'))?.tokens || [],
    // The bearer is in this response only; callers show it once and drop it.
    createToken: ({ profile, uses, ttlSeconds, trustLevel }) => call('POST', 'enroll-tokens', { profile, uses, ttl_seconds: ttlSeconds, trust_level: trustLevel }),
    revokeToken: (id) => call('POST', `enroll-tokens/${encodeURIComponent(id)}/revoke`, {}),
    enrollments: async () => (await call('GET', 'enrollments'))?.enrollments || [],
    enrollPreview: ({ master, token }) => call('POST', 'enroll/preview', { master, token }),
    // Newest first; peer is an instance ID ('' = all), since an ISO time.
    audit: ({ peer = '', since = '', limit = 200 } = {}) => {
      const q = new URLSearchParams({ limit: String(limit) });
      if (peer) q.set('peer', peer);
      if (since) q.set('since', since);
      return call('GET', `audit?${q}`).then((rows) => (Array.isArray(rows) ? rows : []));
    },
    // Durable agent moves (both directions) and this node's teleport freeze.
    moves: async () => (await call('GET', 'moves'))?.moves || [],
    abandonMove: (id) => call('POST', `moves/${encodeURIComponent(id)}/abandon`, {}),
    // Moves a local agent to a peer with its history; the source retires
    // here once the peer confirms its copy is running (move-agent).
    moveAgent: (body) => call('POST', 'move-agent', body),
    moveDetail: (id) => call('GET', `moves/${encodeURIComponent(id)}`),
    teleport: () => call('GET', 'teleport'),
    setTeleport: (disabled) => call('PUT', 'teleport', { disabled }),
    createPool: (name) => call('POST', 'nodes/groups', { name }),
    deletePool: (name) => call('DELETE', `nodes/groups/${encodeURIComponent(name)}`),
    addPoolMember: (name, peer) => call('POST', `nodes/groups/${encodeURIComponent(name)}/members`, { peer }),
    removePoolMember: (name, peer) => call('DELETE', `nodes/groups/${encodeURIComponent(name)}/members`, { peer }),
    setDefaultProfile: (profile) => call('PUT', 'default-peer-profile', { profile }),
    deleteProfile: (name) => call('DELETE', `profiles/${encodeURIComponent(name)}`),
    // One profile with the peers it is applied to; create; save a new
    // revision of the exact record read (a stale revision is refused).
    profile: (name) => call('GET', `profiles/${encodeURIComponent(name)}`),
    createProfile: ({ name, definition }) => call('POST', 'profiles', { name, definition }),
    saveProfile: (record) => call('PUT', `profiles/${encodeURIComponent(record.name)}`, record),
    // Preview (apply: false) returns the plan and its preview_token; apply
    // commits exactly that plan.
    applyProfile: (name, { peer, apply = false, previewToken = '', confirmFingerprint = '' }) => call('POST', `profiles/${encodeURIComponent(name)}/apply`,
      { peer, apply, preview_token: previewToken, confirm_fingerprint: confirmFingerprint }),
    enroll: ({ master, token, previewToken }) => call('POST', 'enroll', { master, token, preview_token: previewToken }),
    // Gives the master exactly givePermissions ([{ slug, scope }]) or unrestricted
    // trust on this node; the fingerprint is the one the operator pasted.
    becomeNode: ({ master, token, previewToken, confirmFingerprint, givePermissions, unrestricted }) => call('POST', 'become-node', { master, token, preview_token: previewToken, confirm_fingerprint: confirmFingerprint, give_permissions: givePermissions, unrestricted: !!unrestricted }),
    // Bundle offers. An incoming offer is addressed by ID plus its source peer
    // (the same ID can come from two peers); import defaults to a preview.
    offers: async (direction) => (await call('GET', `bundle-offers?direction=${direction}`)) || [],
    importOffer: (o, body) => call('POST', `bundle-offers/${encodeURIComponent(o.offer.id)}/import?peer=${encodeURIComponent(o.peer)}`, body),
    declineOffer: (o) => call('POST', `bundle-offers/${encodeURIComponent(o.offer.id)}/decline?peer=${encodeURIComponent(o.peer)}`, {}),
    // Inspect: fetch spools and verifies the payload on this node; contents
    // lists its entries and reads one as bounded text (never raw bytes).
    fetchOffer: (o) => call('POST', `bundle-offers/${encodeURIComponent(o.offer.id)}/fetch?peer=${encodeURIComponent(o.peer)}`, {}),
    offerContents: (o) => call('GET', `bundle-offers/${encodeURIComponent(o.offer.id)}/contents?peer=${encodeURIComponent(o.peer)}`),
    offerEntry: (o, path, offset = 0, maxBytes = 262144) => call('GET', `bundle-offers/${encodeURIComponent(o.offer.id)}/contents?${new URLSearchParams({ peer: o.peer, path, offset: String(offset), max_bytes: String(maxBytes) })}`),
    // The download is an attachment: preflight for a readable error, then let
    // the browser stream it to disk (downloadURL).
    downloadOffer: async (o, doc = globalThis.document) => {
      const href = `/api/federation/bundle-offers/${encodeURIComponent(o.offer.id)}/download?peer=${encodeURIComponent(o.peer)}`;
      const res = await fetchImpl(href, { method: 'HEAD', credentials: 'same-origin', cache: 'no-store' });
      if (!res.ok) throw new FleetAdminError(res.status, { error: `download unavailable (HTTP ${res.status})` });
      downloadURL(href, { documentRef: doc });
    },
    offerConfig: (body) => call('POST', 'offer-config', body),
    shareAgent: (body) => call('POST', 'share-agent', body),
    offerProfile: (name, peer) => call('POST', `profiles/${encodeURIComponent(name)}/offer`, { peer }),
    // Remote jobs (sent and received) and the repositories peers may use here.
    jobs: async () => (await call('GET', 'jobs'))?.jobs || [],
    runJob: (body) => call('POST', 'jobs', body),
    approveJob: (id) => call('POST', `jobs/${encodeURIComponent(id)}/approve`, {}),
    cancelJob: (id) => call('POST', `jobs/${encodeURIComponent(id)}/cancel`, {}),
    retryJob: (id) => call('POST', `jobs/${encodeURIComponent(id)}/retry`, {}),
    acknowledgeJobStopped: (id) => call('POST', `jobs/${encodeURIComponent(id)}/acknowledge-stopped`, { acknowledge_stopped: true }),
    jobLogs: (id) => call('GET', `jobs/${encodeURIComponent(id)}/logs`),
    // Live output of an active outbound job: the chunks after cursor ('' =
    // from the start), the next cursor, and done once the job is terminal.
    jobOutput: (id, cursor = '', maxBytes = 65536) => call('GET', `jobs/${encodeURIComponent(id)}/output?cursor=${encodeURIComponent(cursor)}&max_bytes=${maxBytes}`),
    repos: async () => (await call('GET', 'repos'))?.repos || [],
    addRepo: (body) => call('POST', 'repos', body),
    updateRepo: (name, body) => call('PUT', `repos/${encodeURIComponent(name)}`, body),
    disableRepo: (name) => call('DELETE', `repos/${encodeURIComponent(name)}`),
    // Model gateways: policy and switches (no provider URLs or credentials),
    // requester-paid leases, and daily usage (UTC day, '' = today).
    models: () => call('GET', 'models/control'),
    setModelSwitch: ({ name = '', peer = '', disabled }) => call('POST', 'models/control', { ...(name ? { name } : {}), ...(peer ? { peer } : {}), disabled }),
    modelLeases: async () => (await call('GET', 'models/leases')) || [],
    // Usage sharing: what this node shares, and what peers share with it.
    modelSharesGiven: () => call('GET', 'models/shares'),
    modelSharesReceived: () => call('GET', 'models/shares/received'),
    revokeModelLease: (id) => call('POST', 'models/leases', { id }),
    // Gateway setup: the editable view (never the key), save (key is
    // write-only), remove, and a no-token connection test of a draft.
    modelGateway: (name) => call('GET', `models/gateways/${encodeURIComponent(name)}`),
    saveModelGateway: (name, body) => call('PUT', `models/gateways/${encodeURIComponent(name)}`, body),
    removeModelGateway: (name) => call('DELETE', `models/gateways/${encodeURIComponent(name)}`),
    testModelGateway: (body) => call('POST', 'models/gateway-test', body),
    // This operator's own Claude subscription token for running agents on
    // other nodes as themselves: whether it is set (never the token itself),
    // store or replace it (write-only), and forget it.
    claudeSubscription: () => call('GET', 'claude-subscription'),
    setClaudeSubscription: (token) => call('PUT', 'claude-subscription', { token }),
    forgetClaudeSubscription: () => call('DELETE', 'claude-subscription'),
    modelUsage: async (day = '') => (await call('GET', `models/usage${day ? `?day=${encodeURIComponent(day)}` : ''}`)) || [],
    // Spawn requests: incoming ones peers sent to this node's groups (all
    // states, newest first), and asking a peer for a worker.
    spawnRequests: async () => (await call('GET', 'spawn-requests')) || [],
    sendSpawnRequest: (body) => call('POST', 'spawn-requests', body),
    approveSpawn: (id, overrides = {}) => call('POST', `spawn-requests/${encodeURIComponent(id)}/approve`, overrides),
    denySpawn: (id, reason = '') => call('POST', `spawn-requests/${encodeURIComponent(id)}/deny`, reason ? { reason } : {}),
    abandonSpawn: (id) => call('POST', `spawn-requests/${encodeURIComponent(id)}/abandon`, { acknowledge_late_worker: true }),
    // Delivery state of what this node sent peers (spawn requests, mail).
    outbox: async (limit = 100) => (await call('GET', `outbox?limit=${limit}`)) || [],
    // Content boards (tclaude federation boards …): this node's memberships,
    // run over the hub's separate board connection. The hub is authoritative
    // for membership; joining grants no peer access.
    boards: () => pages('boards', 'boards'),
    createBoard: (name) => call('POST', 'boards', { name }),
    joinBoard: (token) => call('POST', 'boards/join', { token }),
    deleteBoard: (board) => done(call('DELETE', `boards/${enc(board)}`)),
    leaveBoard: (board) => done(call('DELETE', `boards/${enc(board)}/membership`)),
    boardMembers: (board) => pages(`boards/${enc(board)}/members`, 'members'),
    setBoardMember: (board, instance, role) => done(call('PUT', `boards/${enc(board)}/members/${enc(instance)}`, { role })),
    removeBoardMember: (board, instance) => done(call('DELETE', `boards/${enc(board)}/members/${enc(instance)}`)),
    createBoardInvite: (board, role, ttlSeconds) => call('POST', `boards/${enc(board)}/invites`, { role, ttl_seconds: ttlSeconds }),
    // Owner only: invitation metadata (role, expiry, who used it), never the
    // invite itself.
    boardInvites: (board) => pages(`boards/${enc(board)}/invites`, 'invites'),
    revokeBoardInvite: (board, tokenID) => done(call('DELETE', `boards/${enc(board)}/invites/${enc(tokenID)}`)),
    rotateBoardKey: (board) => call('POST', `boards/${enc(board)}/rotate-key`, {}),
    // Board items: signed config versions. Fetch verifies and scans a version
    // into a private spool on this node; nothing is imported until import,
    // which needs the preview's token and the same choices.
    boardItems: (board) => pages(`boards/${enc(board)}/items`, 'items'),
    // Kept (pinned) items with a newer version, and the Messages-note opt-in.
    boardUpdates: (refresh = false) => call('GET', `boards/updates${refresh ? '?refresh=1' : ''}`),
    setBoardUpdateNotify: (notify) => call('PUT', 'boards/updates', { notify }),
    boardItemVersions: (board, item) => pages(`boards/${enc(board)}/items/${enc(item)}/versions`, 'versions'),
    publishBoardItem: (board, body) => call('POST', `boards/${enc(board)}/items`, body),
    pinBoardItem: (board, item, version) => done(call('PUT', `boards/${enc(board)}/items/${enc(item)}/pin`, { version })),
    fetchBoardItem: (board, item, version) => call('POST', `${boardVersion(board, item, version)}/fetch`, {}),
    boardItemContents: (board, item, version) => call('GET', `${boardVersion(board, item, version)}/contents`),
    boardItemEntry: (board, item, version, path, offset = 0, maxBytes = 262144) => call('GET', `${boardVersion(board, item, version)}/contents?${new URLSearchParams({ path, offset: String(offset), max_bytes: String(maxBytes) })}`),
    previewBoardItem: (board, item, version, choices) => call('POST', `${boardVersion(board, item, version)}/preview`, choices),
    importBoardItem: (board, item, version, previewToken, choices) => call('POST', `${boardVersion(board, item, version)}/import`, { ...choices, preview_token: previewToken }),
    // Like downloadOffer: preflight for a readable error, then downloadURL.
    downloadBoardItem: async (board, item, version, doc = globalThis.document) => {
      const href = `/api/federation/${boardVersion(board, item, version)}/download`;
      const res = await fetchImpl(href, { method: 'HEAD', credentials: 'same-origin', cache: 'no-store' });
      if (!res.ok) throw new FleetAdminError(res.status, { error: res.status === 409 ? 'fetch this version first' : `download unavailable (HTTP ${res.status})` });
      downloadURL(href, { documentRef: doc });
    },
    // The native archive (a skill directory as tar.gz; config as bundle.json)
    // of a fetched version. Executable bits are kept only on explicit opt-in.
    downloadBoardItemArchive: async (board, item, version, { preserveExecutable = false } = {}, doc = globalThis.document) => {
      const href = `/api/federation/${boardVersion(board, item, version)}/archive${preserveExecutable ? '?preserve_executable=1' : ''}`;
      const res = await fetchImpl(href, { method: 'HEAD', credentials: 'same-origin', cache: 'no-store' });
      if (!res.ok) throw new FleetAdminError(res.status, { error: res.status === 404 ? 'this node cannot export archives yet' : res.status === 409 ? 'fetch this version first' : `download unavailable (HTTP ${res.status})` });
      downloadURL(href, { documentRef: doc });
    },
    // Hub moderation (hub.boards.manage): metadata only, never content or keys.
    hubBoards: () => pages('hub/boards', 'boards'),
    patchHubBoard: (board, patch) => done(call('PATCH', `hub/boards/${enc(board)}`, patch)),
    deleteHubBoard: (board) => done(call('DELETE', `hub/boards/${enc(board)}`)),
  });
}
