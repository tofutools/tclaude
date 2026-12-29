// chat-tab-api.js -- the chat's requests, as the operator (docs/chat-reference.md).

import { directWith, OPERATOR } from './chat-tab-model.js';
import { ARCHIVED_FIRST, DIRECT_FIRST, MORE, PAIRS_FIRST } from './chat-tab-pages.js';
import { requestJSON } from './request-json.js';

export const PAGE = 50;

const url = (path, params) => `/v1/chat/${path}?${new URLSearchParams(params)}`;

const rowsThere = (answer) => ({ rows: answer.there || [], more: answer.there_more || 0, next: answer.there_next || '' });

export function createChatAPI({ fetchImpl } = {}) {
  const get = (path, params = {}, rest = {}) => requestJSON(url(path, params), { ...rest, fetchImpl });
  const send = (method, path, body) => requestJSON(`/v1/chat/${path}`, { method, body, fetchImpl });
  // A page is the newest one, the one before, after or around a post's number, the
  // first post since a time, or what changed after a version.
  const page = ({ before, after, around, since, changedAfter } = {}) => ({
    limit: since !== undefined ? 1 : PAGE,
    ...(before !== undefined ? { before } : {}),
    ...(after !== undefined ? { after } : {}),
    ...(around !== undefined ? { around } : {}),
    ...(since !== undefined ? { since } : {}),
    ...(changedAfter !== undefined ? { changed_after: changedAfter } : {}),
  });
  return {
    // The operator's own are asked for by themselves: a page holds only so many.
    waiting: async () => {
      const [mine, all] = await Promise.all([get('waiting', { on: 'me' }), get('waiting')]);
      return { confirm: mine.confirm || [], rows: [...(mine.waiting || []), ...(all.waiting || []).filter((row) => row.waits_for?.id !== OPERATOR)], more: !!(mine.more || all.more), moreConfirm: !!mine.confirm_more, there: rowsThere(mine), back: { rows: mine.back || [], more: mine.back_more || 0, last: mine.back_last || 0 } };
    },
    // waitingThere is what waits on linked machines, read there now, in pages: after is the
    // `next` of the page before. dropThere takes a post out of it, on this machine alone, and
    // seenThere says that posts there were shown.
    waitingThere: async (after = '') => rowsThere(await get('waiting', { machines: 'only', ...(after ? { there_after: after } : {}) })),
    dropThere: (post) => send('POST', 'waiting/drop', { post }),
    seenThere: (posts) => send('POST', 'read', { posts }),
    // threads are the open or the done ones, in pages: before is the `next` of the page before.
    // later has those too that are muted until a time, and noGood leaves out those muted for good;
    // muted is how many there are of both, { until, for_good }.
    threads: async ({ state, channel, along, before, later, noGood }) => {
      const answer = await get('threads', { state, limit: PAGE, ...(channel ? { channel } : {}), ...(along ? { along: 1 } : {}), ...(before ? { before } : {}), ...(later ? { muted_until: 1 } : {}), ...(noGood ? { muted_for_good: 0 } : {}) });
      return { rows: answer.threads || [], more: !!answer.more, next: answer.next || '', muted: answer.muted || null };
    },
    // read tells what was read: a channel up to a number, { channel, seq }, or a
    // thread up to an answer, { post }. It answers the channel as it is then.
    read: async (what) => (await send('POST', 'read', what)).channel,
    createChannel: (channel) => send('POST', 'channels', channel),
    // The operator joins and leaves as 'me'. Whoever is added is in at once, whoever is
    // invited is asked. post is the one that named the agent: it is told of that then.
    add: (channel, agent, post) => send('POST', 'members', { channel, agent, ...(post ? { post } : {}) }),
    invite: (channel, agent, post) => send('POST', 'invitations', { channel, agent, ...(post ? { post } : {}) }),
    takeBack: (channel, agent) => requestJSON(url('invitations', { channel, agent }), { method: 'DELETE', fetchImpl }),
    setAdmin: (channel, agent, on) => (on ? send('POST', 'admins', { channel, agent }) : requestJSON(url('admins', { channel, agent }), { method: 'DELETE', fetchImpl })),
    takeOut: (channel, agent) => requestJSON(url('members', { channel, agent }), { method: 'DELETE', fetchImpl }),
    // editChannel changes { name, description }, or { archived }.
    editChannel: (channel, change) => send('PATCH', 'channels', { channel, ...change }),
    // archived are the channels that can only be read, those of an archived group too, in pages:
    // after is the last one of the page before.
    archived: async (after = '') => {
      const answer = await get('channels', { along: 1, archived: 'only', archived_max: after ? MORE : ARCHIVED_FIRST, ...(after ? { archived_after: after } : {}) });
      return { rows: answer.channels || [], total: answer.totals?.archived || 0 };
    },
    // unread is what is new in a group: its newest conversations, and the channels
    // with the number to mark each read up to.
    unread: (group) => get('unread', { group }),
    leave: (channel) => requestJSON(url('members', { channel, agent: 'me' }), { method: 'DELETE', fetchImpl }),
    // With along, also the channels that the operator is not in.
    // It has only so many of what grows: direct is how many of the operator's own direct
    // messages, and open is what is open, which is always there. onRest hears of the groups and
    // threads that are muted themselves, and of how many there are: { groups, threads, totals }.
    channels: async (along = false, onRest = () => {}, { direct = DIRECT_FIRST, open = '' } = {}) => {
      const answer = await get('channels', { direct, ...(along ? { along: 1, pairs: PAIRS_FIRST } : {}), ...(open ? { open } : {}) });
      onRest({ groups: answer.muted_groups || [], threads: answer.muted_threads || [], machines: answer.muted_machines || [], totals: answer.totals || {} });
      return answer.channels || [];
    },
    // morePairs are the direct messages between agents that come after one.
    morePairs: async (after) => {
      const answer = await get('channels', { along: 1, pairs: MORE, pairs_after: after });
      return { rows: answer.channels || [], total: answer.totals?.pairs || 0 };
    },
    // channelsThere are those that links open on other machines, and which machines are silent.
    channelsThere: async () => {
      const answer = await get('channels', { machines: 'only' });
      return { channels: (answer.channels || []).filter(({ machine }) => machine), silent: answer.machines_silent || [] };
    },
    // refs says what ids are, { id: thing }, and findRefs which tasks and threads have these words.
    refs: async (ids) => (await get('refs', { ids: ids.join(',') })).refs || {},
    findRefs: async (words, kind = '') => (await get('refs', { find: words, ...(kind ? { kind, limit: 20 } : { limit: 8 }) })).things || [],
    // mute takes { channel }, { thread } or { group }, with { for } or { until }, or neither.
    mute: (what) => send('POST', 'mutes', what),
    // muteSeen takes { id } of what is back, or { up_to } for all up to it.
    muteSeen: (what) => send('POST', 'mutes/seen', what),
    unmute: (what) => requestJSON(url('mutes', what), { method: 'DELETE', fetchImpl }),
    // closeDirect takes a direct message out of the list, up to a post, and openDirect notes
    // that it was opened, which has it back.
    closeDirect: (channel, seq) => send('POST', 'direct', { channel, closed: true, seq }),
    openDirect: (channel) => send('POST', 'direct', { channel }),
    // everything is each channel there is, and the newest of what grows without end.
    everything: async () => (await get('channels', { along: 1, archived: 1, direct: DIRECT_FIRST, pairs: PAIRS_FIRST, archived_max: MORE })).channels || [],
    // members are who is in a channel, [{ id, name, online }], and who is invited and has
    // not answered (pending).
    members: async (channel) => { const { members = [], pending = [], steward = false } = await get('members', { channel }); return { members, pending, steward }; },
    // membersThere are those whom a post in a channel on another machine can name, [{ id, name }].
    membersThere: async (channel) => (await get('members', { channel })).members || [],
    // retired are the retired agents that a text fits; their first prompts count too.
    retired: async (text) => (await requestJSON(`/api/retired?${new URLSearchParams({ limit: 200, q: text })}`, { fetchImpl })).rows || [],
    // filter is filterParams of chat-tab-filter.js. signal ends it.
    history: async (channel, at, filter = {}, signal = undefined) => {
      const answer = await get('history', { channel, ...page(at), ...filter }, { signal }).catch((error) => {
        // A direct message with an agent that nobody has written in yet.
        if (error.status !== 404 || !directWith(channel).startsWith('agt_')) throw error;
        return { channel: { id: channel, address: channel, kind: 'direct', private: true, name: '', version: 0, last_seq: 0 } };
      });
      return { ...answer, posts: answer.posts || [] };
    },
    thread: async (post, at) => {
      const answer = await get('threads', { post, ...page(at) });
      return { ...answer, posts: answer.replies || [] };
    },
    // post answers { id, thread, unresolved }: the names nobody goes by. The
    // same key posts once, however often it is sent. Who writes has read the channel, but only
    // to readTo if that is given.
    // later: one with files to another machine is answered at once, { sending, key, size_bytes }.
    post: ({ channel, thread, body, replyTo, ask, done, token, key, readTo, later }) => send('POST', 'posts', {
      body, key, ...(thread ? { thread } : { channel }), ...(replyTo ? { reply_to: replyTo } : {}), ...(ask ? { ask } : {}), ...(done ? { done } : {}), ...(token ? { attachment_token: token } : {}), ...(later ? { later } : {}), ...(readTo !== undefined ? { read_to: readTo } : {}),
    }),
    // newThread makes a thread of copies of posts: { posts, channel, name, body, fold, key }.
    newThread: (what) => send('POST', 'copies', what),
    // fold folds the posts that the thread was made of where they came from, or unfolds them.
    fold: (thread, folded) => send('POST', 'folds', { thread, folded }),
    // sending says how far such a post is.
    sending: (key) => get('sending', { key }),
    // search finds names, and with params.messages what was written. signal ends it.
    search: (params, signal) => get('search', params, { signal }),
    // endQuestion ends a question without an answer, or with end false opens it again.
    endQuestion: ({ keepalive, ...body }) => requestJSON('/v1/chat/questions', { method: 'PATCH', body, keepalive, fetchImpl }),
    // pick answers a question with options by their numbers, from 1.
    pick: ({ keepalive, ...pick }) => requestJSON('/v1/chat/posts', { method: 'POST', body: pick, keepalive, fetchImpl }),
    // react adds the operator's reaction or takes it back, and answers the post as it is then.
    react: async (post, emoji, on) => (await (on ? send('POST', 'reactions', { post, emoji }) : requestJSON(url('reactions', { post, emoji }), { method: 'DELETE', fetchImpl }))).post,
    // mailboxes is how much waits for the agents, or for one in detail.
    mailboxes: (agent = '') => get('mailboxes', agent ? { agent } : {}),
    // wakes tells whom such a post would reach, and stores nothing.
    wakes: (post) => send('POST', 'wakes', post),
    edit: (post, body) => send('PATCH', 'posts', { post, body }),
    remove: (post) => requestJSON(url('posts', { post }), { method: 'DELETE', fetchImpl }),
    renameThread: (thread, name) => send('PATCH', 'threads', { thread, name }),
    setDone: (thread, done, body = '') => send('PATCH', 'threads', { thread, done, ...(body ? { body } : {}) }),
    linkTask: (thread, task, on) => send('PATCH', 'threads', { thread, [on ? 'link_task' : 'unlink_task']: task }),
    // threadPRs says how the pull requests of threads stand now.
    threadPRs: (ids) => get('threads', { prs: ids.join(',') }),
    linkPR: (thread, { url: address, summary = '' }, on) => send('PATCH', 'threads', { thread, ...(on ? { link_pr: address, ...(summary ? { pr_summary: summary } : {}) } : { unlink_pr: address }) }),
    // confirm closes it only while somebody still thinks that it is done.
    confirm: (thread) => send('PATCH', 'threads', { thread, done: true, confirm: true }),
    // confirmSeen does so only while nothing is newer than what was read.
    confirmSeen: (thread, seen, keepalive = false) => requestJSON('/v1/chat/threads', { method: 'PATCH', body: { thread, done: true, confirm: true, seen }, keepalive, fetchImpl }),
    // becomes says what becomes of a thread on another machine: done, confirm with seen, or propose.
    becomes: (thread, change) => send('PATCH', 'threads', { thread, ...change }),
    propose: (thread, body = '') => send('PATCH', 'threads', { thread, propose: true, ...(body ? { body } : {}) }),
  };
}
