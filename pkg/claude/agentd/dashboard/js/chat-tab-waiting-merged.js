// chat-tab-waiting-merged.js -- what waits for the operator in the chats of their other machines,
// for the one list in Waiting for you. Which machines those are is given: the ticked ones, on the
// phone all.
//
// Each machine is asked by itself, so that one that is away holds up nobody. While the list is
// looked at it gives its rows, and else only how many there are.
//
// All of it comes from another machine: every id in it gets that machine's, "po_…@inst_…", so
// that none is taken for one of here.

import { computed, signal } from '@preact/signals';
import { UNSURE, createReading, plainThread } from './chat-tab-elsewhere.js';
import { OPERATOR } from './chat-tab-model.js';
import { randomUUID } from './insecure-origin.js';

export const LIST_MS = 5_000;
export const COUNT_MS = 20_000;
const SILENT_MS = [10_000, 20_000, 40_000, 60_000];
const REFUSED_MS = 60_000;
const AT_ONCE = 4;
// A machine that missed this many readings in a row does not count any more.
const MISSES = 3;
const PARTS = ['questions', 'confirm'];

// countThere is what the machines add to the number on Chat.
export const countThere = signal(0);

const idAt = (id, node) => (id ? `${id}@${node.id}` : id);
// partsOf takes such an id apart.
export const partsOf = (id = '') => { const at = id.indexOf('@'); return at < 0 ? { id, node: '' } : { id: id.slice(0, at), node: id.slice(at + 1) }; };
// Its operator is who sits here.
const who = (id, node) => (!id || id === OPERATOR || id.startsWith('peer:') ? id : idAt(id, node));
const person = (one, node) => (one ? { ...one, id: who(one.id, node) } : one);

const stateHere = (state, node) => ({ ...state, waits_for: person(state.waits_for, node), tasks: undefined,
  ...(state.proposed ? { proposed: { ...state.proposed, by: person(state.proposed.by, node), to: person(state.proposed.to, node) } } : {}) });

export function postHere(post, node, answerable) {
  return { ...post, id: idAt(post.id, node), thread: idAt(post.thread, node), author: who(post.author, node), channels: undefined, reactions: undefined,
    mentions: post.mentions?.map((one) => person(one, node)),
    ...(post.state ? { state: stateHere(post.state, node) } : {}),
    // One that is older doesn't say can_dismiss, and takes no dismissal from here. To ask again is for that machine alone.
    ...(post.question ? { question: { ...post.question, can_end: !!post.question.can_dismiss && answerable, can_dismiss: !!post.question.can_dismiss && answerable, can_reopen: false,
      ...(post.question.ended ? { ended: { ...post.question.ended, by: person(post.question.ended.by, node) } } : {}) } } : {}),
    ...(post.choices ? { choices: { ...post.choices, can_pick: !!post.choices.can_pick && answerable, picked_by: who(post.choices.picked_by, node) } } : {}) };
}

function rowHere(row, node) {
  const post = (one) => (one ? postHere(one, node, !!row.answerable) : undefined);
  return { ...stateHere(row, node), node, thread: idAt(row.thread, node), channel: { ...row.channel, id: idAt(row.channel.id, node) },
    first: post(row.first), question: post(row.question), proposal: post(row.proposal), last: post(row.last), answerable: !!row.answerable };
}

// asked is the post that an answer is to, and seen the version that was read.
export const askedIn = (row) => (row.proposed ? row.proposal : row.question) || row.first;
const seenOf = (row) => Math.max(...[row, row.first, row.proposal].map((one) => one?.version || 0));

// whyClosed is what a machine says that shows nothing: { kind, text }. away can be over with the next
// reading, and what it showed stays.
export function whyClosed({ status = 0, code = '', message = '' }, name) {
  if (code === 'not_trusted') return { kind: 'closed', text: 'does not trust this machine any more.' };
  if (code === 'permission' || status === 403) return { kind: 'closed', text: 'doesn’t show you what waits there. Its operator can grant ', right: 'human.chat.read' };
  if (status === 404 || code === 'not_found') return { kind: 'old', text: 'runs a tclaude that is too old for this.' };
  if (!status) return { kind: 'away', text: 'can’t be asked: no connection to tclaude.' };
  if (status === 429) return { kind: 'away', text: 'is asked too often at the moment.' };
  return { kind: 'away', text: [...UNSURE, 'peer_busy'].includes(code) || status >= 500 ? 'doesn’t answer.' : `says: ${message || name}` };
}

// listed are the totals as the rows were read: with others the rows are not those of now.
const NONE = { rows: { questions: [], confirm: [] }, totals: { questions: 0, confirm: 0 }, listed: null, next: {}, pages: { questions: 1, confirm: 1 }, tags: {}, at: 0, misses: 0, closed: null, answers: true };

export function createWaitingMerged({ fetchImpl = (...args) => globalThis.fetch(...args), now = Date.now, timers = globalThis, uuid = randomUUID, doc = globalThis.document } = {}) {
  const nodes = signal([]);
  const looking = signal(false);
  const self = signal(null); // this machine, among them
  const entries = signal({});
  const item = signal('');
  // mine are the notices here of posts there (chat-tab-there.js): what a machine lists itself is not there twice.
  const mine = signal([]);
  const plans = new Map(); // node → { due, busy, turn }
  const keys = new Map(); // an answer that was not confirmed, and its key
  let timer = 0;

  const entryOf = (id) => entries.peek()[id] || NONE;
  const put = (id, patch) => { entries.value = { ...entries.peek(), [id]: { ...entryOf(id), ...patch } }; };
  const request = async (node, path, { body, keepalive, tag } = {}) => {
    const response = await fetchImpl(`/api/peer/${encodeURIComponent(node.id)}/human-chat${path}`, { credentials: 'same-origin', cache: 'no-store', ...(keepalive ? { keepalive } : {}),
      headers: { ...(tag ? { 'If-None-Match': tag } : {}), ...(body ? { 'Content-Type': 'application/json' } : {}) }, ...(body ? { method: 'POST', body: JSON.stringify(body) } : {}) });
    if (response.status === 304) return null;
    const answer = await response.json().catch(() => ({}));
    if (!response.ok) throw Object.assign(new Error(answer.error || `HTTP ${response.status}`), { status: response.status, code: answer.code || '' });
    return { answer, tag: response.headers?.get?.('ETag') || '' };
  };
  const totalsOf = (answer) => ({ questions: answer.questions_total || 0, confirm: answer.confirm_total || 0 });
  // A list can have changed between two pages: a thread is there once.
  const joined = (rows, more) => [...rows, ...more.filter((row) => !rows.some(({ thread }) => thread === row.thread))];

  const readList = async (node, plan) => {
    const { turn } = plan;
    const { pages, tags } = entryOf(node.id);
    // An unchanged first page says nothing of those behind it.
    const got = await request(node, '', { tag: PARTS.some((part) => pages[part] > 1) ? '' : tags.list });
    if (!got) return { at: now() };
    const rows = {};
    const next = {};
    for (const part of PARTS) {
      rows[part] = got.answer[part] || [];
      next[part] = got.answer[`${part}_next`] || '';
      for (let page = 1; page < pages[part] && next[part]; page += 1) {
        const { answer } = await request(node, `?part=${part}&after=${encodeURIComponent(next[part])}`);
        rows[part] = joined(rows[part], answer[part] || []);
        next[part] = answer[`${part}_next`] || '';
      }
      rows[part] = rows[part].map((row) => rowHere(row, node));
    }
    // What was answered meanwhile is not in it yet.
    if (turn !== plan.turn) return null;
    const features = got.answer.peer_view?.included;
    return { at: now(), rows, next, listed: totalsOf(got.answer), totals: totalsOf(got.answer), tags: { list: got.tag }, answers: !features || features.includes('human.chat.answer') };
  };
  const readCount = async (node, plan) => {
    const { turn } = plan;
    const { tags } = entryOf(node.id);
    const got = await request(node, '?count=1', { tag: tags.count });
    if (turn !== plan.turn) return null;
    return got ? { totals: totalsOf(got.answer), tags: { ...tags, count: got.tag } } : {};
  };
  const read = async (node, plan) => {
    const list = looking.peek();
    plan.busy = true;
    try {
      const patch = node.online === false ? await Promise.reject(Object.assign(new Error('offline'), { status: 424, code: 'peer_unreachable' })) : await (list ? readList : readCount)(node, plan);
      if (!plans.has(node.id)) return;
      if (patch) put(node.id, { ...patch, misses: 0, closed: null });
      plan.due = patch ? now() + (list ? LIST_MS : COUNT_MS) : now();
    } catch (error) {
      if (!plans.has(node.id)) return;
      const closed = whyClosed(error, node.name);
      const misses = entryOf(node.id).misses + 1;
      if (closed.kind === 'away') put(node.id, { closed, misses });
      else put(node.id, { ...NONE, closed, misses });
      plan.due = now() + (closed.kind === 'away' ? Math.max(SILENT_MS[Math.min(misses, SILENT_MS.length) - 1], list ? 0 : 2 * COUNT_MS) : REFUSED_MS);
    } finally {
      plan.busy = false;
      // It began to be looked at meanwhile.
      if (looking.peek() !== list) plan.due = now();
    }
  };
  const tick = () => {
    if (doc?.visibilityState === 'hidden') return;
    let busy = [...plans.values()].filter((plan) => plan.busy).length;
    for (const node of nodes.peek()) {
      const plan = plans.get(node.id);
      if (busy >= AT_ONCE) return;
      if (plan.busy || plan.due > now()) continue;
      busy += 1;
      void read(node, plan);
    }
  };
  const again = (id = '') => { for (const [of, plan] of plans) if (!id || id === of) plan.due = now(); tick(); };

  const nodeOf = (id) => nodes.peek().find((node) => node.id === partsOf(id).node);
  const rowOf = (thread) => { const { rows } = entryOf(partsOf(thread).node); return PARTS.flatMap((part) => rows[part]).find((row) => row.thread === thread) || null; };

  const reading = createReading({ now, plain: (answer, people) => ({ ...plainThread(answer, people), answerable: answer.answerable }),
    read: async (address, part) => {
      const node = nodeOf(address);
      if (!node) throw Object.assign(new Error('This machine is not in the list'), { status: 404, code: 'not_found' });
      const query = new URLSearchParams({ post: partsOf(address).id, ...Object.fromEntries(['limit', 'before', 'after'].filter((key) => part[key]).map((key) => [key, part[key]])) });
      const { answer } = await request(node, `/thread?${query}`);
      const here = (post) => postHere(post, node, !!answer.answerable);
      return { channel: { ...answer.channel, id: idAt(answer.channel.id, node), read_only: !answer.answerable || answer.channel.read_only }, first: here(answer.first), posts: (answer.replies || []).map(here),
        older: answer.older, newer: answer.newer, more: answer.older, answerable: !!answer.answerable };
    } });

  // answer sends what is said in a thread there. The same said again after a failure has the same
  // key, so that it is there once.
  async function answer(thread, question, says, { key = '', keepalive = false } = {}) {
    const node = nodeOf(thread);
    if (!node) throw new Error('This machine is not in the list any more');
    const what = JSON.stringify([thread, question, says]);
    if (!key && !keys.has(what)) keys.set(what, uuid());
    try {
      const { answer: sent } = await request(node, '/answer', { keepalive, body: { thread: partsOf(thread).id, question: partsOf(question).id, key: key || keys.get(what), ...says } });
      keys.delete(what);
      const plan = plans.get(node.id);
      if (plan) plan.turn += 1;
      const entry = entryOf(node.id);
      const rows = {};
      const totals = {};
      for (const part of PARTS) {
        rows[part] = entry.rows[part].filter((row) => row.thread !== thread);
        totals[part] = entry.totals[part] - (entry.rows[part].length - rows[part].length);
      }
      put(node.id, { rows, totals, listed: totals, tags: {} });
      return { ...sent, id: idAt(sent.id, node), thread };
    } catch (error) {
      if (!error.status || error.status >= 500 || UNSURE.includes(error.code)) {
        throw Object.assign(new Error(`${error.status ? `${node.name} didn’t answer, so it may have arrived or not` : 'No connection'}. It’s safe to send it again: it is posted only once.`), { status: error.status, code: error.code, unsure: true, said: error.status ? `${node.name} didn’t answer, so your answer may have arrived or not.` : 'No connection.' });
      }
      put(node.id, { tags: {} });
      if (error.code === 'changed_meanwhile') throw Object.assign(new Error('Something else is asked there by now. Look at it first.'), { status: error.status, code: error.code });
      throw error;
    } finally {
      again(node.id);
      if (reading.address.peek() === thread) void reading.check();
    }
  }

  // once leaves out of the notices here what a machine lists itself. now: only by rows that are
  // those of now, for the number, as nobody reads the rows while the list is not looked at.
  const once = (rows, now = false) => rows.filter(({ instance, post }) => {
    const entry = instance && entries.value[instance];
    const id = `${partsOf(post).id}@${instance}`;
    return !entry || (now && !PARTS.every((part) => entry.listed?.[part] === entry.totals[part])) || !PARTS.some((part) => entry.rows[part].some((row) => [row.first, row.question, row.proposal].some((one) => one?.id === id)));
  });
  const shownNodes = computed(() => nodes.value.map((node) => ({ node, ...(entries.value[node.id] || NONE) })));
  // One that shows nothing is not counted, nor one that was away too long.
  const count = computed(() => shownNodes.value.reduce((sum, { closed, misses, totals }) => (closed && (closed.kind !== 'away' || misses >= MISSES) ? sum : sum + totals.questions + totals.confirm), 0) - (mine.value.length - once(mine.value, true).length));

  return {
    nodes, self, looking, item, shownNodes, count, reading, once, again, answer, rowOf,
    on: computed(() => nodes.value.length > 0),
    setMine: (rows) => { mine.value = rows; },
    // setNodes takes the machines. What is known of one that stays is kept.
    setNodes(next) {
      const ids = new Set(next.map(({ id }) => id));
      for (const id of plans.keys()) if (!ids.has(id)) plans.delete(id);
      next.forEach(({ id, online }, index) => {
        const was = nodes.peek().find((node) => node.id === id);
        if (!plans.has(id)) plans.set(id, { due: now() + index * 250, busy: false, turn: 0 });
        else if (was && was.online === false && online !== false) plans.get(id).due = now();
      });
      entries.value = Object.fromEntries(Object.entries(entries.peek()).filter(([id]) => ids.has(id)));
      const before = nodes.peek().find(({ id }) => id === partsOf(item.peek()).node);
      nodes.value = next;
      if (!next.length) { timers.clearInterval(timer); timer = 0; } else timer ||= timers.setInterval(tick, 1000);
      // A link to a thread can be there before the machines are.
      if (reading.feed.peek()?.view.peek().error && (!before || before.online === false) && nodeOf(item.peek())?.online !== false) void reading.check();
    },
    look(now) {
      if (looking.peek() === now) return;
      looking.value = now;
      if (now) again();
    },
    async more(id, part) {
      const { pages } = entryOf(id);
      if (plans.has(id)) plans.get(id).turn += 1; // what is on its way has too few
      put(id, { pages: { ...pages, [part]: pages[part] + 1 }, tags: {} });
      again(id);
    },
    confirm: (row) => answer(row.thread, askedIn(row).id, { confirm: true, seen: seenOf(row) }),
    notYet: (row, body) => answer(row.thread, askedIn(row).id, { not_yet: true, ...(body ? { body } : {}) }),
    // open, stop and item are what a page of the chat has that shows one of several things.
    open(next) { item.value = next; reading.open(next); if (next) reading.tick(); },
    stop() { item.value = ''; reading.stop(); },
    tick: () => { if (item.peek()) reading.tick(); },
    close() { timers.clearInterval(timer); plans.clear(); reading.stop(); },
  };
}
