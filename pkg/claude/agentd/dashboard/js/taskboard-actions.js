// taskboard-actions.js -- the Task board section's writes (docs/taskboard.md).
// Each is the route its CLI verb uses, so every dashboard action has a CLI
// form:
//
//   capture / paste   add <group> "title" [--next]  · add --lines-file -
//   + New task ›      add <group> "title" --body … --ref … --resolve-ref
//   Write it myself   [--next] --after tk_…  (then assign --to, if picked)
//   + New task ›      ask <group> --to <agent> "request"
//   Ask an agent
//   + from awb/…      add <group> --from-awb / --from-linear / --from-github
//   edit              edit <task> --title … --ref …|--clear-ref
//   drag reorder      move <task> --before|--after|--top|--bottom
//   ✓ Next / demote   promote <task> · demote <task>
//   block / unblock   block <task> --reason … · unblock <task>
//   done / drop       done <task> · drop <task> [--reason …]
//   reopen            (route only: status open on a done or dropped task)
//   Assign ▾ / drag   assign <task> --to <agent>
//   onto an agent
//   Unassign / drag   unassign <task>
//   onto "unassign"
//   drag onto another move-to-group <task> <group> [--clone] [--stage next]
//   group (Ctrl/Cmd
//   clones)
//   … on another     transfer-in on that node, then moved-away here
//   node             (move-to-group <task> <group>@<peer>)
//   files            add --attach … · ask --attach … · attach <task> … ·
//                    detach <task> <name|#id>
//   drag onto / ⋯    move <task> --stage <column> (a custom column, such as
//   Move to a column In review; --stage next takes it out)
//   column head ⋯ /  columns add|rename|move|rm <group> …
//   ＋ column
//   ⚙ Board options  options show <group> · options set|reset <group> …
//   a full lane      the write's --over-limit, after the operator confirms
//                    (limitHooks: the board's limit_reached refusal, and
//                    the queued / over-limit note a write answers with)
//                    (the drawer saves the whole document at once)
//
// Every write carries an idempotency key, so a retried click never applies
// twice.

import { idempotentRequestHeaders } from './request-idempotency.js';
import { randomUUID } from './insecure-origin.js';
import { nodeUpload } from './node-api.js';
import { shellConfirm, shellToast } from './shell-state.js';

export class TaskboardRequestError extends Error {
  constructor(message, { status = 0, code = '', body = null } = {}) {
    super(message);
    this.status = status;
    this.code = code;
    // body is the refusal as the route sent it (a stale options save
    // carries the current options).
    this.body = body;
  }
}

async function request(fetchImpl, method, path, payload) {
  const body = payload === undefined ? undefined : JSON.stringify(payload);
  const init = { method, credentials: 'same-origin', cache: 'no-store' };
  if (body !== undefined) {
    init.body = body;
    init.headers = idempotentRequestHeaders(method, path, body, randomUUID());
  }
  return answer(await fetchImpl(path, init));
}

// answer reads a route's JSON reply, throwing its refusal.
async function answer(response) {
  const out = await response.json().catch(() => null);
  if (!response.ok) {
    throw new TaskboardRequestError(out?.message || out?.error || `${response.status} ${response.statusText || ''}`.trim(),
      { status: response.status, code: out?.error || out?.code || '', body: out });
  }
  return out;
}

// taskForm is a request with files, as the CLI's --attach sends it: a "task"
// part with the JSON body (none for a bare attach) and one "file" part per
// file.
export function taskForm(task, files, part = 'task') {
  const form = new FormData();
  if (task) form.append(part, new Blob([JSON.stringify(task)], { type: 'application/json' }));
  for (const file of files) form.append('file', file.file || file, file.name || file.file?.name || 'file');
  return form;
}

const taskPath = (id, suffix = '') => `/v1/taskboard/tasks/${encodeURIComponent(id)}${suffix}`;
const boardPath = (group) => `/v1/groups/${encodeURIComponent(group)}/taskboard/tasks`;
const columnsPath = (group, slug = '') => `/v1/groups/${encodeURIComponent(group)}/taskboard/columns${slug ? `/${encodeURIComponent(slug)}` : ''}`;

// TRACKER_ID is a line that is only a tracker id or link: such a line is an
// import (its title comes from the tracker), any other line is a title. A
// lower-case awb id needs a digit, so a one-word title such as "fix-flake"
// typed alone stays a title.
const TRACKER_ID = /^(?:(?:awb|linear):\S+|[a-z][a-z0-9]*-(?=[a-z0-9]*\d)[a-z0-9]{3,}|[A-Z][A-Z0-9]*-\d+|[\w.-]+\/[\w.-]+#\d+|https?:\/\/\S+)$/;

export function isTrackerLine(line) {
  return TRACKER_ID.test(String(line || '').trim());
}

// captureLines splits a capture into its non-empty lines.
export function captureLines(text) {
  return String(text || '').split(/\r?\n/).map((line) => line.trim()).filter(Boolean);
}

// IMPORT_PREFIX turns the import dialog's tracker choice into the refs'
// prefix, as the CLI's --from-awb / --from-linear do.
const IMPORT_PREFIX = { awb: 'awb:', linear: 'linear:', github: '' };

export function importRefs(kind, text) {
  const prefix = IMPORT_PREFIX[kind] ?? '';
  return String(text || '').split(/[\s,]+/).map((id) => id.trim()).filter(Boolean)
    .map((id) => (prefix && !id.includes(':') ? `${prefix}${id}` : id));
}

// IMPORT_BATCH is the most items one import request takes.
export const IMPORT_BATCH = 50;

// TASK_FILE_LIMITS are a task's file limits (docs/taskboard.md "Files on a
// task"): 10 files of 4 MiB each, of the types mail attachments may have.
export const TASK_FILE_MAX = 10;
export const TASK_FILE_MAX_BYTES = 4 << 20;
const TASK_FILE_TYPES = new Set(['.png', '.jpg', '.jpeg', '.gif', '.webp', '.txt', '.log', '.md', '.csv', '.json',
  '.yaml', '.yml', '.diff', '.patch', '.pdf']);

// taskFileRefusal is why the server would refuse a file's name, or ''.
export function taskFileRefusal(_file, name) {
  const dot = String(name || '').lastIndexOf('.');
  const ext = dot > 0 ? String(name).slice(dot).toLowerCase() : '';
  return TASK_FILE_TYPES.has(ext) ? '' : 'type not allowed: images, text, markdown, csv, json, yaml, diff/patch or pdf';
}

// taskFileLimits are the intake's limits (attachment-intake.js) for a task
// that already holds `held` files.
export function taskFileLimits(held = 0) {
  return { maxFiles: Math.max(0, TASK_FILE_MAX - held), maxBytes: TASK_FILE_MAX_BYTES, accept: taskFileRefusal };
}

// createTaskboardApi is the board's write client. upload posts a request
// with files: to this node directly, and to another node (the page's own on
// a peer's page) through this node's staged upload (node-api.js nodeUpload),
// since a peer view request carries 32 KiB. A node's board passes its own.
//
// limits are the hooks for a full lane (docs/taskboard.md "Work-in-progress
// limits"): confirm(message) asks whether to go over a limit the board
// refused at, and the refused request alone is sent again with over_limit;
// note(limit, task) hears of a write that met a full lane anyway (queued,
// warned or over).
export function createTaskboardApi({ fetchImpl = (...args) => fetch(...args), upload = null, limits = null } = {}) {
  const noted = (out) => {
    if (out?.limit && limits?.note) limits.note(out.limit, out);
    return out;
  };
  const overLimit = async (send, payload) => {
    try {
      return noted(await send(payload));
    } catch (cause) {
      if (!payload || typeof payload !== 'object' || !canGoOver(cause) || !limits?.confirm) throw cause;
      if (!(await limits.confirm(limitMessage(cause)))) throw cause;
      return noted(await send({ ...payload, over_limit: true }));
    }
  };
  const call = (method, path, payload) => overLimit((body) => request(fetchImpl, method, path, body), payload);
  const send = upload || ((path, init) => nodeUpload('', path, init, { fetchImpl }));
  const post = (path, task, files) => overLimit(async (body) => answer(await send(path, { body: taskForm(body, files) })), task);
  // importBatches sends a long import in batches of IMPORT_BATCH, one after
  // another, and merges the replies; the results stay in input order. When a
  // later batch fails, the batches already added stand: the merged result
  // carries `failed` with the error and the items not sent, so the caller
  // never sends the added ones again. A failing first batch throws.
  const importBatches = async (group, key, items, stage) => {
    const merged = { created: 0, results: [] };
    for (let i = 0; i < items.length; i += IMPORT_BATCH) {
      let out;
      try {
        out = await call('POST', boardPath(group), { [key]: items.slice(i, i + IMPORT_BATCH), stage });
      } catch (cause) {
        if (i === 0) throw cause;
        merged.failed = { message: cause?.message || String(cause), remaining: items.slice(i) };
        return merged;
      }
      merged.created += out?.created || 0;
      merged.results.push(...(out?.results || []));
    }
    return merged;
  };
  return {
    // local says the board is this page's node's own (no upload of its own):
    // its tasks' drawings name drawing boards this page can open.
    local: !upload,
    // capture adds the lines of a capture box: one plain line is one task;
    // several lines, or a line that is only a tracker id, go through the
    // import (`add --lines-file`), which resolves ids to titles. Returns
    // { created, results } either way.
    async capture(group, text, { next = false } = {}) {
      const lines = captureLines(text);
      if (!lines.length) return { created: 0, results: [] };
      const stage = next ? 'next' : undefined;
      if (lines.length === 1 && !isTrackerLine(lines[0])) {
        const task = await call('POST', boardPath(group), { title: lines[0], stage });
        return { created: 1, results: [{ input: lines[0], task }] };
      }
      return importBatches(group, 'lines', lines, stage);
    },
    // lookupRef says what a pasted ticket would be on the board, adding
    // nothing: { kind, url, label, title, status, resolved, note }, its title from
    // the tracker as an import takes it (the id, and a note, when the lookup
    // did not resolve). The "from a tracker" form fills its title with it.
    lookupRef(group, ref) {
      return call('POST', `/v1/groups/${encodeURIComponent(group)}/taskboard/ref-lookup`, { ref });
    },
    // importRefs adds one task per tracker ref (`add --from-awb` and kin).
    importRefs(group, refs, { next = false } = {}) {
      return importBatches(group, 'refs', refs, next ? 'next' : undefined);
    },
    // create adds one task from the New task form (`add` with its flags);
    // resolveRef links a bare awb or Linear id through its tracker
    // (`--resolve-ref`). Fields left empty are not sent.
    // create adds one task in its start state, in one call: status open
    // (the default), blocked (blockReason) or done, and `to` its assignee
    // (in progress, or who did it).
    // hold assigns `to` without starting the task: it waits in its stage in
    // their lane (tk_3826822a).
    // addRefs are its refs after the first (ref).
    // kind 'epic' makes an epic; parent puts the new task in an epic.
    create(group, { title, body = '', ref = '', refLabel = '', addRefs = [], stage = 'idea', after = [], resolveRef = false, status = '', blockReason = '', to = '', hold = false, files = [], kind = '', parent = '', thread = '' }) {
      const payload = { title };
      if (thread) payload.thread = thread;
      if (kind) payload.kind = kind;
      if (parent) payload.parent = parent;
      if (body) payload.body = body;
      if (ref) payload.ref = ref;
      if (ref && refLabel) payload.ref_label = refLabel;
      if (ref && addRefs.length) payload.add_refs = addRefs;
      if (ref && resolveRef) payload.resolve_ref = true;
      if (stage === 'next') payload.stage = 'next';
      if (after.length) payload.after = after;
      if (status && status !== 'open') payload.status = status;
      if (status === 'blocked') payload.block_reason = blockReason;
      if (to) payload.to = to;
      if (to && hold) { payload.start = false; payload.stage = stage === 'next' ? 'next' : 'idea'; }
      if (files.length) return post(boardPath(group), payload, files);
      return call('POST', boardPath(group), payload);
    },
    // ask mails a member a prose request to turn into tasks on the board;
    // files go with the mail.
    ask(group, to, prompt, files = []) {
      const path = `/v1/groups/${encodeURIComponent(group)}/taskboard/ask`;
      if (files.length) return post(path, { to, prompt }, files);
      return call('POST', path, { to, prompt });
    },
    // task reads one task in full (`show`): the board's context leaves the
    // brief out.
    task(id) {
      return call('GET', taskPath(id));
    },
    // activity is the task's stream, oldest first (`activity`): changes and
    // comments, each comment in its current state.
    activity(id) {
      return call('GET', taskPath(id, '/activity'));
    },
    // comment adds a comment (`comment add`), with its files as multipart.
    // key makes a retry safe: the same key and body return the first
    // comment, so a Send whose answer was lost is never a second comment.
    async comment(id, body, key, files = []) {
      const path = taskPath(id, '/comments');
      if (files.length) return answer(await send(path, { body: taskForm({ body, key }, files, 'comment') }));
      return call('POST', path, { body, key });
    },
    // editComment and deleteComment are the author's own (`comment edit` /
    // `comment rm`); a delete leaves a tombstone.
    editComment(id, commentId, body) {
      return call('PATCH', taskPath(id, `/comments/${encodeURIComponent(commentId)}`), { body });
    },
    deleteComment(id, commentId) {
      return call('DELETE', taskPath(id, `/comments/${encodeURIComponent(commentId)}`));
    },
    // attach adds files to a task (`attach`); detach removes one by id.
    attach(id, files) {
      return post(taskPath(id, '/attachments'), null, files);
    },
    detach(id, attachmentId) {
      return call('DELETE', taskPath(id, `/attachments/${encodeURIComponent(attachmentId)}`));
    },
    // fileData reads one file as { name, content_type, data (base64) }: the
    // form a peer view carries, so it works for any node's board.
    fileData(id, attachmentId) {
      return call('GET', taskPath(id, `/attachments/${encodeURIComponent(attachmentId)}?format=json`));
    },
    // resolveRef links a bare awb or Linear id through its tracker, as
    // create's does (`edit --resolve-ref`).
    // addRefs and rmRefs add refs after the first and take refs off (by
    // URL or label); a node from before tasks had several refs ignores them.
    // firstRef moves a ref (one of the task's, or of addRefs) to the front.
    // parent moves the task into an epic, clearParent takes it out.
    edit(id, { title, body, ref, refLabel, clearRef = false, resolveRef = false, addDeps, rmDeps, addRefs, rmRefs, firstRef, parent, clearParent = false, process }) {
      const payload = {};
      // process is the task's way of working: a template, 'none', or '' for the board's.
      if (process !== undefined) payload.process = process;
      if (clearParent) payload.clear_parent = true;
      else if (parent) payload.parent = parent;
      if (rmRefs?.length) payload.rm_refs = rmRefs;
      if (addRefs?.length) payload.add_refs = addRefs;
      if (firstRef) payload.first_ref = firstRef;
      if (title !== undefined) payload.title = title;
      if (body !== undefined) payload.body = body;
      if (addDeps !== undefined) payload.add_deps = addDeps;
      if (rmDeps !== undefined) payload.rm_deps = rmDeps;
      if (clearRef) payload.clear_ref = true;
      else if (ref !== undefined) payload.ref = ref;
      if (!clearRef && refLabel !== undefined) payload.ref_label = refLabel;
      if (resolveRef && (!clearRef || addRefs?.length)) payload.resolve_ref = true;
      return call('PATCH', taskPath(id), payload);
    },
    // move places a task before or after another (crossing the Ideas band
    // promotes or demotes it in the same write), or at the top or bottom.
    move(id, position) {
      return call('POST', taskPath(id, '/move'), position);
    },
    // stage promotes (next), demotes (idea), or puts the task in one of
    // the board's custom columns (its slug); next takes it out of one.
    stage(id, stage) {
      return call('POST', taskPath(id, '/stage'), { stage });
    },
    // The board's custom columns (`taskboard columns …`, taskboard.columns):
    // add one before another column (slug) or at the end; rename or move
    // one (before a slug, or toEnd); remove one (its tasks go back to next).
    addColumn(group, label, { before = '' } = {}) {
      return call('POST', columnsPath(group), before ? { label, before } : { label });
    },
    changeColumn(group, slug, { label = '', before = '', toEnd = false } = {}) {
      const body = {};
      if (label) body.label = label;
      if (before) body.before = before;
      if (toEnd) body.to_end = true;
      return call('PATCH', columnsPath(group, slug), body);
    },
    removeColumn(group, slug) {
      return call('DELETE', columnsPath(group, slug));
    },
    // setColumnState shows, hides or cordons a column for the whole board
    // (taskboard columns hide|show|cordon|uncordon, taskboard.columns): slug
    // is a custom column's, or ideas / done.
    setColumnState(group, slug, state) {
      return call('POST', `${columnsPath(group, slug)}/state`, { state });
    },
    // The board's options (taskboard options show|set|reset,
    // docs/taskboard.md "Board options"): read them, or set and reset keys
    // in one change at the version read. A newer version refuses with 409
    // code "stale" and the current options in the error's body.current.
    options(group) {
      return call('GET', `/v1/groups/${encodeURIComponent(group)}/taskboard/options`);
    },
    saveOptions(group, { set = {}, reset = [] }, version) {
      return call('PATCH', `/v1/groups/${encodeURIComponent(group)}/taskboard/options`, { set, reset, version });
    },
    // force closes an epic whose tasks are not all closed (they stay).
    status(id, status, reason = '', { force = false } = {}) {
      const payload = reason ? { status, reason } : { status };
      if (force) payload.force = true;
      return call('POST', taskPath(id, '/status'), payload);
    },
    // assign gives the task to a member (an idea is promoted first); the
    // assignee gets the brief in its inbox from the operator. With hold
    // ('idea' or 'next') it is assigned without being started, held in that
    // stage, and the assignee gets a short note instead.
    assign(id, agentId, { hold = '' } = {}) {
      return call('POST', taskPath(id, '/assign'), hold ? { to: agentId, start: false, stage: hold } : { to: agentId });
    },
    // start starts a task its assignee holds; hold(id, stage) puts a
    // started one back, held in stage (idea or next).
    start(id) {
      return call('POST', taskPath(id, '/start'), { start: true });
    },
    hold(id, stage) {
      return call('POST', taskPath(id, '/start'), { start: false, stage });
    },
    unassign(id) {
      return call('POST', taskPath(id, '/unassign'), {});
    },
    // reopen puts a done or dropped task back on the board (`taskboard
    // reopen`): where it was, or in stage, and with to as its assignee ('' takes
    // it off; undefined keeps it). A plain reopen goes through status, which
    // a node from before the reopen route answers too.
    reopen(id, { stage = '', to, before = '', after = '' } = {}) {
      if (!stage && to === undefined && !before && !after) return call('POST', taskPath(id, '/status'), { status: 'open' });
      const body = {};
      if (stage) body.stage = stage;
      if (to !== undefined) body.to = to;
      if (before) body.before = before;
      if (after) body.after = after;
      return call('POST', taskPath(id, '/reopen'), body);
    },
    // archive takes a task off every list and the history, kept and
    // recoverable (`taskboard archive`); a live one is dropped first.
    archive(id, reason = '') {
      return call('POST', taskPath(id, '/archive'), reason ? { reason } : {});
    },
    // archiveDone archives a board's done tasks, or only those closed longer
    // ago than olderThan ('7d'): `taskboard archive <group> --done`.
    archiveDone(group, olderThan = '') {
      return call('POST', `/v1/groups/${encodeURIComponent(group)}/taskboard/archive-done`, olderThan ? { older_than: olderThan } : {});
    },
    // archiveClosed archives a board's tasks in statuses (['done'],
    // ['dropped'] or both), or only those closed longer ago than olderThan:
    // `taskboard archive <group> --done --dropped`.
    archiveClosed(group, statuses, olderThan = '') {
      return call('POST', `/v1/groups/${encodeURIComponent(group)}/taskboard/archive-closed`,
        olderThan ? { statuses, older_than: olderThan } : { statuses });
    },
    // answer answers question n of a task (`taskboard answer`; n 0: its
    // only open question, as a question task's own route): picked option
    // keys and/or text.
    answer(id, picked = [], text = '', n = 0) {
      return call('POST', taskPath(id, n ? `/questions/${n}/answer` : '/answer'), { picked, text });
    },
    // dismissQuestion puts question n away without an answer; text may say why.
    dismissQuestion(id, text = '', n = 0) {
      return call('POST', taskPath(id, n ? `/questions/${n}/answer` : '/answer'), { dismiss: true, text });
    },
    // moveToGroup moves the task to another group of its node, or with
    // clone copies it there (groups-taskboard-transfer.js).
    moveToGroup(id, group, { clone = false, stage = '' } = {}) {
      return call('POST', taskPath(id, '/move-to-group'), { group, clone, ...(stage ? { stage } : {}) });
    },
    // transferIn creates, on this node's group, a task moved or cloned in
    // from another node; origin is { node, group, task } there.
    // addRefs are its refs after the first (ref).
    transferIn(group, { title, body = '', ref = '', refLabel = '', addRefs = [], stage = 'idea', clone = false, origin }) {
      return call('POST', `/v1/groups/${encodeURIComponent(group)}/taskboard/transfer-in`,
        { title, body, ref, ref_label: refLabel, ...(addRefs.length ? { add_refs: addRefs } : {}), stage, clone, origin });
    },
    // movedAway drops the original of a task moved to another node, noting
    // where it went: to is { node, group, task }.
    // With check, it only asks the gates, before the task is created
    // elsewhere.
    movedAway(id, to, { check = false } = {}) {
      return call('POST', taskPath(id, '/moved-away'), check ? { check: true } : { to });
    },
  };
}

// canGoOver says whether a refusal is a full lane the caller may go over:
// the board says so (only to the operator) in its limit_reached refusal.
export function canGoOver(cause) {
  return cause?.status === 409 && cause?.body?.code === 'limit_reached' && /over_limit/.test(cause?.message || '');
}

// limitMessage is a limit refusal without its hint for the CLI.
export function limitMessage(cause) {
  return String(cause?.message || '').replace(/\s*\(go over it with over_limit\)\s*$/, '');
}

// limitNoteText says what came of a write that met a full lane.
export function limitNoteText(limit) {
  const fill = `${limit.label} is full (${limit.count} / ${limit.max}${limit.per === 'assignee' ? ' each' : ''})`;
  if (limit.action === 'queued') return `Queued: ${fill}; ${ordinal(limit.position || 1)} in line, it goes in when a slot frees`;
  if (limit.action === 'warned') return `Over the limit: ${fill}, the board warns only`;
  return `Over the limit: ${fill}`;
}

// ordinal is 1st, 2nd, 3rd, 4th, … 11th, 12th, 13th, 21st.
export function ordinal(n) {
  const tens = n % 100;
  if (tens >= 11 && tens <= 13) return `${n}th`;
  return `${n}${['th', 'st', 'nd', 'rd'][n % 10] || 'th'}`;
}

export const taskboardApi = createTaskboardApi({ limits: localLimitHooks() });

// localLimitHooks are this page's: the operator confirms going over a
// limit, and a write that queued or went over says so in a toast.
export function localLimitHooks() {
  return {
    confirm: (message) => shellConfirm({ title: 'Go over the limit?', body: `${message}. Do it anyway, over the limit?`, okLabel: 'Go over' }),
    note: (limit) => shellToast(limitNoteText(limit)),
  };
}
