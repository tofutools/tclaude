import { announceNodeChanged, nodeFetch } from './node-api.js';
import { routedURL, trackedUpload } from './transfers.js';
import { withRule } from './permission-grant-list.js';

function errorMessage(body, status) {
  if (body && typeof body === 'object') return body.error || body.message || `HTTP ${status}`;
  return String(body || `HTTP ${status}`);
}

async function requestJSON(fetchImpl, url, options) {
  return readJSON(await fetchImpl(url, { credentials: 'same-origin', ...options }));
}

export async function readJSON(response) {
  const text = await response.text();
  let body = null;
  try { body = text ? JSON.parse(text) : {}; } catch (_) { body = text; }
  if (!response.ok) {
    const error = new Error(errorMessage(body, response.status));
    error.status = response.status;
    error.code = body && typeof body === 'object' ? body.code || '' : '';
    error.body = body;
    throw error;
  }
  return body || {};
}

// uploadAttachments sends files ahead of the message or the chat post they
// belong to, which then names them by the token this answers ('' for none).
export async function uploadAttachments(files, uploadTransport = trackedUpload) {
  if (!files?.length) return '';
  const form = new FormData();
  const names = files.map((file, index) => file.name || `pasted-image-${index + 1}.png`);
  files.forEach((file, index) => form.append('file', file, names[index]));
  const uploaded = await readJSON(await uploadTransport(routedURL('/api/spawn-attachments'), {
    body: form, files: files.map((file, index) => ({ name: names[index], size: file.size })),
    title: 'Uploading attachments',
  }));
  return uploaded.token || '';
}

export function createMessageAccessDialogActions({
  fetchImpl = fetch,
  // uploadTransport posts attachments with progress (transfers.js).
  uploadTransport = trackedUpload,
  refresh = async () => {},
  notify = () => {},
  words = (plain) => plain,
} = {}) {
  const uploadOperatorAttachments = (files) => uploadAttachments(files, uploadTransport);

  async function sendOperatorMessage(draft) {
    // Another node's agent: that node's operator-message route, text only.
    if (draft.node) {
      return requestJSON(on(draft.node), '/api/operator-message', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ to: draft.to, subject: draft.subject, body: draft.body }),
      });
    }
    const attachmentToken = await uploadOperatorAttachments(draft.files);
    return requestJSON(fetchImpl, '/api/operator-message', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(draft.allLive ? {
        to: '', subject: draft.subject, body: draft.body, all_live: true,
      } : {
        to: draft.to, subject: draft.subject, body: draft.body,
        attachment_token: attachmentToken,
      }),
    }).then((response) => {
      if (!draft.allLive) return response;
      const recipients = response.recipients || [];
      const queued = recipients.filter((item) => item.queued).length;
      const rejected = recipients.length - queued;
      notify(recipients.length
        ? `announcement saved for ${queued} live agent${queued === 1 ? '' : 's'}${rejected ? `; ${rejected} not queued` : ''}`
        : 'no live agents — nothing announced');
      return response;
    });
  }

  async function sendMessage(payload, node = '') {
    const response = await requestJSON(on(node), '/api/message', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    if (payload.to.startsWith('group:') || Array.isArray(response.recipients)) {
      const recipients = response.recipients || [];
      const queued = recipients.filter((item) => item.queued).length;
      const rejected = recipients.length - queued;
      const overloaded = recipients.filter((item) => item.queue_full).length;
      const failed = rejected - overloaded;
      const rejectionParts = [];
      if (overloaded) rejectionParts.push(`${overloaded} not queued (target backlog full)`);
      if (failed) rejectionParts.push(`${failed} not queued (delivery error)`);
      notify(recipients.length
        ? `message saved for ${queued} recipient${queued === 1 ? '' : 's'}${rejected ? `; ${rejectionParts.join('; ')}` : ''}`
        : `no recipients reached in ${response.via_group || payload.to} — nothing sent`);
    } else {
      const ahead = (response.pending || 0) - 1;
      notify(ahead > 0
        ? `message saved in recipient inbox (${ahead} earlier pending)`
        : 'message saved in recipient inbox');
    }
    return response;
  }

  // sendDirectMessages delivers one operator message per recipient on node,
  // as a peer that grants messaging (but not its unrestricted trust) takes
  // them: one agent at a time, from this node's operator.
  async function sendDirectMessages(recipients, { subject = '', body }, node = '') {
    const failed = [];
    for (const to of recipients) {
      try {
        await requestJSON(on(node), '/api/operator-message', {
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ to, subject, body }),
        });
      } catch (cause) {
        failed.push({ to, error: cause?.message || String(cause) });
      }
    }
    announceNodeChanged(node);
    const sent = recipients.length - failed.length;
    // The dialog shows what was refused and keeps the draft for a retry.
    if (sent) notify(`message saved for ${sent} recipient${sent === 1 ? '' : 's'}${failed.length ? `; ${failed.length} refused` : ''}`, failed.length > 0);
    return { sent, failed };
  }

  async function replyHuman({ id, body, files, label }) {
    const attachmentToken = await uploadOperatorAttachments(files);
    const payload = { id, body };
    if (attachmentToken) payload.attachment_token = attachmentToken;
    const response = await requestJSON(fetchImpl, '/api/human-messages/reply', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    notify(response.queued
      ? `reply queued for ${label}`
      : `reply sent to ${label}`);
    // The mutation is already accepted. Let the component close immediately;
    // a slow or stalled snapshot refresh must not leave this non-idempotent
    // reply surface busy and invite a duplicate retry.
    void refresh();
    return response;
  }

  // A save on another node (node) goes there and re-reads its copy too.
  const on = (node) => nodeFetch(node || '', { fetchImpl });
  const changedOn = (node) => { if (node) announceNodeChanged(node); return refresh(); };

  async function grantSudo({ agentID, slugs, duration, reason, scopes = {}, carry = [], uses = {}, node = '' }) {
    const response = await requestJSON(on(node), '/api/sudo', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ agent_id: agentID, slugs, duration, reason, ...(Object.keys(scopes).length ? { scopes } : {}), ...(carry.length ? { carry } : {}), ...(Object.keys(uses).length ? { uses } : {}) }),
    });
    const ok = (response.grants || []).filter((grant) => grant.id > 0).length;
    const failed = (response.grants || []).length - ok;
    notify(`Granted ${ok} slug${ok === 1 ? '' : 's'} to ${(response.agent_id || agentID).slice(0, 12)}` +
      (failed > 0 ? ` (${failed} failed)` : ''));
    // Match the legacy close-before-refresh behavior. Grant completion is
    // independent from the next dashboard snapshot arriving.
    void changedOn(node);
    return response;
  }

  // The limits the server holds this agent to. A node too old to say keeps the
  // editor on its defaults; the grant itself is checked there regardless.
  async function sudoPolicy({ agentID, node = '' }) {
    return requestJSON(on(node), `/api/sudo/policy?agent_id=${encodeURIComponent(agentID)}`, {});
  }

  async function extendSudo({ ids, duration, node = '' }) {
    const results = await Promise.allSettled(ids.map((id) => requestJSON(on(node), `/api/sudo/${encodeURIComponent(id)}/extend`, {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ duration }),
    })));
    void changedOn(node);
    const failed = results.find((result) => result.status === 'rejected');
    if (failed) throw failed.reason;
  }

  async function revokeSudo({ ids = [], agentID = '', node = '' }) {
    const urls = agentID ? [`/api/sudo?agent_id=${encodeURIComponent(agentID)}`] : ids.map((id) => `/api/sudo/${encodeURIComponent(id)}`);
    const results = await Promise.allSettled(urls.map((url) => requestJSON(on(node), url, { method: 'DELETE' })));
    void changedOn(node);
    const failed = results.find((result) => result.status === 'rejected');
    if (failed) throw failed.reason;
  }

  // Per-slug grant scopes use the same union wire shape in every mode. The
  // fourth argument is group-only owner-bypass narrowing, a distinct concept
  // from the scopes attached to the group's explicit grants.
  async function savePermissions(descriptor, selection, scopes = {}, ownerScopes = null, carry = {}, rules = {}) {
    if (descriptor.mode === 'agent') {
      const response = await requestJSON(on(descriptor.node), '/api/permissions', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ conv: descriptor.conv, overrides: selection, scopes, ...(Object.keys(rules).length ? { rules } : {}), ...(Object.keys(carry).length ? { carry } : {}) }),
      });
      const changed = response.changed || 0;
      notify(`Permissions saved — ${changed} change${changed === 1 ? '' : 's'}`);
      await changedOn(descriptor.node);
      return response;
    }
    if (descriptor.mode === 'group') {
      const permissions = Object.keys(selection).filter((slug) => selection[slug] === 'grant')
        .map((slug) => Object.hasOwn(scopes, slug) ? withRule({ slug, scope: scopes[slug] }, rules[slug]) : slug);
      // owner_scopes rides the same PATCH as the grants: both are permission
      // administration on the group and the endpoint gates them on the same
      // grant+revoke pair, so splitting them into two requests would only
      // create a window where one landed and the other did not. The caller
      // passes null when the box was not edited, and an omitted field means
      // "unchanged" — so a save that only flipped a grant can never clear a
      // narrowing. Note `{}` IS a meaningful value here (clear it), which is
      // why the test is against null rather than truthiness.
      const body = { permissions };
      if (ownerScopes !== null && ownerScopes !== undefined) body.owner_scopes = ownerScopes;
      const response = await requestJSON(on(descriptor.node), `/api/groups/${encodeURIComponent(descriptor.group)}`, {
        method: 'PATCH', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
      notify(words(
        `${descriptor.group}: ${permissions.length} group permission grant${permissions.length === 1 ? '' : 's'} saved`,
        `${descriptor.group}: ${permissions.length} party boon${permissions.length === 1 ? '' : 's'} bound`,
      ));
      await changedOn(descriptor.node);
      return response;
    }
    const kept = {};
    for (const [slug, effect] of Object.entries(selection)) {
      if (effect === 'grant' || (!descriptor.grantOnly && effect === 'deny')) {
        kept[slug] = effect === 'grant' && Object.keys(scopes[slug] || {}).length
          ? withRule({ effect, scope: scopes[slug] }, rules[slug]) : effect;
      }
    }
    await descriptor.onSave?.(kept);
    return { overrides: kept };
  }

  // loadScopeValues reads a scope dimension's catalogue that the snapshot
  // does not carry (the resource= picker's drawing boards and templates), from the
  // node whose permissions the editor is editing. It is read when a drawer
  // opens, not polled.
  async function loadScopeValues(descriptor, dim) {
    const response = await requestJSON(on(descriptor.node), `/api/permissions/scope-values?dim=${encodeURIComponent(dim)}`);
    return response.items || [];
  }

  // limitSays is what the daemon says of a number typed for an agent, '' when it
  // limits something. A linked node answers its own operator only.
  async function limitSays(descriptor, slug, scope, rule) {
    if (descriptor.node || !descriptor.conv) return '';
    const query = new URLSearchParams({ conv: descriptor.conv, slug, scope: JSON.stringify(scope), rule });
    return (await requestJSON(on(''), `/api/permissions/limit?${query}`)).says || '';
  }

  // permissionSources is what the agent may do and where each permission comes
  // from, with draft ({overrides, scopes, rules}, its changed rows) as if saved.
  async function permissionSources(descriptor, draft = {}) {
    return requestJSON(on(''), '/api/permissions/sources', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ conv: descriptor.conv, ...draft }),
    });
  }

  return Object.freeze({ limitSays, permissionSources, sendMessage, sendDirectMessages, sendOperatorMessage, replyHuman, grantSudo, sudoPolicy, extendSudo, revokeSudo, savePermissions, loadScopeValues });
}
