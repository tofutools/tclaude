// chat-tab-actions.js -- what the operator does in the chat: writing, changing
// and deleting posts, marking a thread done, making, joining and leaving a channel. Each fetches what
// it changed right after. One that fails throws for the form that asked,
// or says so in a toast where there is no form.

import { signal } from '@preact/signals';
import { canWrite, directAddress, isDirect, postLine, shownLine } from './chat-tab-model.js';
import { groupMembers } from './message-access-dialog-model.js';
import { muteText, mutesThere, withOf } from './chat-tab-mute.js';
import { threadAction } from './chat-start-model.js';
import { postText } from './chat-tab-drafts.js';
import { spawnFrom, spawnGroup } from './chat-tab-spawn.js';
import { isLoopbackDashboard } from './helpers.js';
import { toPath } from './nav-history-core.js';
import { uploadAttachments } from './message-access-dialog-actions.js';
import { prRef } from './pr-chain.js';
import { shellConfirm, shellToast } from './shell-state.js';
import { dashboardState } from './snapshot-store.js';

const quoted = (names) => names.map((name) => (name.startsWith('@') ? name : `@${name}`)).join(', ');

// unreached says which names of a post are nobody's, '' when there are none.
export const unreached = (answer, where = 'here') => (answer?.unresolved?.length ? `Sent, but nobody was reached as ${quoted(answer.unresolved)}: no such name ${where}, or several have it.` : '');

export function createChatActions({ api, state, notify = shellToast, confirm = shellConfirm, upload = uploadAttachments, takesFiles = false, openSpawn = null, snapshot = () => null, fetchImpl = (...args) => globalThis.fetch(...args) }) {
  const said = (answer) => {
    const text = unreached(answer);
    if (text) notify(text, true);
  };
  const orToast = async (run) => {
    try {
      await run();
      await state.refresh();
      return true;
    } catch (error) {
      notify(error.message, true);
      return false;
    }
  };
  const rowAction = (act, agent, group = '') => orToast(async () => (await import('./row-action-handler.js')).handleRowAction({ data: {
    act, agent: agent.agent_id, conv: agent.conv_id, label: agent.title, harness: agent.state?.harness || '', group } }));
  // setMute mutes a target of chat-tab-mute.js, { kind, id, name }, or with null unmutes
  // it. Another mute, of a group, can still hold then.
  const setMute = async ({ kind, id, name }, when) => {
    if (when) await api.mute({ [kind]: id, ...when }); else await api.unmute({ [kind]: id });
    const isThere = mutesThere({ kind, id });
    if (isThere && !when) state.machines.unmuted({ kind, id });
    await Promise.all([state.refresh(), isThere && state.machines.again()]);
    const kept = !when && (isThere ? state.machines.find(id) : state.list.peek().channels.find((entry) => (kind === 'group' ? entry.group === id && entry.mute?.from === 'group' : entry.id === id)))?.mute;
    const left = withOf(kept) && kept;
    notify(when ? `${name} is muted.` : left ? `${name}: still ${muteText(left).replace('Muted', 'muted')}.` : `${name} is no longer muted.`);
  };
  const undoable = (text, undo) => notify(text, false, { action: { label: 'Undo', run: () => orToast(undo) } });
  // membersAt rises with each change of members made here: in an open channel nothing
  // else tells of a guest.
  const membersAt = signal(0);
  // archivedAt rises when a channel is archived or opened again here.
  const archivedAt = signal(0);
  // notAdded are those who could not be let in as a channel was made (chat-tab-who.js):
  // { channel, who: [{ agent, name, reason } or { group, reason }], busy }, or null.
  const notAdded = signal(null);
  const setArchived = async (channel, archived) => {
    await api.editChannel(channel.id, { archived });
    archivedAt.value += 1;
  };
  const membership = async (run) => {
    try { await run(); } finally { membersAt.value += 1; }
  };
  // spawn opens the dialog that Groups has, on the channel's group. With a thread, { id, title },
  // the agent is started in that; first is { name, profile } of a try before, which may have been
  // for another group: it can be chosen then.
  const add = async (to, id) => { await membership(() => api.add(to.id, id)); void state.refresh(); };
  const spawn = openSpawn && (async (channel, thread = null, first = null) => {
    try {
      await openSpawn({ [first ? 'defaultGroup' : 'groupName']: channel.group || '', ...(first ? { name: first.name, profileName: first.profile } : {}), from: spawnFrom({ channel, thread, first, snapshot, add, notify }) });
    } catch (error) { notify(error.message, true); }
  });
  // spawnWith opens it filled in with what is written in a field, { text, files }, of the channel, or
  // of the thread there. The field keeps that until the agent is started: taken() then empties it.
  const spawnWith = openSpawn && (async (channel, thread, { text, files }, taken) => {
    const group = spawnGroup(channel, snapshot());
    if (!group) { notify('No agent can be started from here.', true); return; }
    const root = state.threadFeed.peek()?.view.peek().first;
    const from = spawnFrom({ channel, thread: thread ? { id: thread, title: root?.id === thread ? shownLine(root) : '' } : null, snapshot, add, notify });
    const onSpawned = (answer) => {
      void from.onSpawned?.(answer);
      taken();
      if (answer?.chat?.thread !== thread) threadAction(answer)?.run();
    };
    try {
      await openSpawn({ [group.fixed ? 'groupName' : 'defaultGroup']: group.name, initialMessage: postText(text), attachments: files.map(({ url, ...file }) => file), from: { ...from, keeps: true, onSpawned, onStored: taken } });
    } catch (error) { notify(error.message, true); }
  });
  // spawnAgain is for the entry of a start that failed.
  const spawnAgain = openSpawn && ((post) => {
    const channel = state.list.peek().channels.find(({ id }) => id === post.channel_id) || state.channel.peek();
    const root = state.threadFeed.peek()?.view.peek().first;
    return spawn(channel, { id: post.thread, title: root?.id === post.thread ? postLine(root) : '' }, post.retry);
  });
  // each does something with agents and a channel, and says with whom it failed.
  const each = async (run, channel, agents) => {
    const missed = [];
    for (const { id, title } of agents) await run(channel, id).catch((error) => missed.push(`${title} (${error.message})`));
    return missed;
  };
  // forAll throws when it failed with all of them, for the form to say.
  const forAll = async (run, channel, agents, what) => {
    await membership(async () => {
      const missed = await each(run, channel.id, agents);
      if (missed.length === agents.length) throw new Error(`Not ${what}: ${missed.join(', ')}.`);
      if (missed.length) notify(`These were not ${what}: ${missed.join(', ')}.`, true);
    });
    void state.refresh();
  };
  // start starts an agent as the rest of the dashboard does. It answers false when
  // a dialog said why not.
  const start = async (agent) => {
    const { resumeAgent } = await import('./companion-approval.js');
    try {
      await resumeAgent(fetchImpl, agent.id);
      return true;
    } catch (error) {
      if (!error.recoverable) throw error;
      const { resumeAgentReq } = await import('./dashboard-operations.js');
      return resumeAgentReq(agent.id, agent.name);
    }
  };
  // uploadFiles answers the token that a post names them by.
  const uploadFiles = async (files) => {
    // A pasted file has its name in the list only.
    const token = await upload(files.map(({ file, name }) => (file.name === name ? file : new File([file], name, { type: file.type }))));
    if (!token) throw new Error('The files could not be uploaded.');
    return token;
  };
  return {
    takesFiles,
    uploadFiles,
    notify,
    wakes: (post) => api.wakes(post),
    mailboxes: (agent) => api.mailboxes(agent),
    async send({ files = [], ...draft }) {
      // Another channel can be open once the files are there.
      const readTo = state.readTo?.(draft.channel);
      const token = files.length ? await uploadFiles(files) : '';
      const answer = await api.post({ ...draft, token, readTo: state.readTo?.(draft.channel) ?? readTo }).catch((error) => {
        // Without an answer of the daemon's own nobody knows whether it has it.
        throw Object.assign(error, { unsure: !error.status || error.status >= 500 });
      });
      said(answer);
      if (!draft.thread) void state.showOwn?.(answer.id, draft.channel).catch(() => {});
      void state.refresh();
      return answer;
    },
    // copyTargets are the channels that a new thread can go to.
    copyTargets: () => state.list.peek().channels.filter((channel) => canWrite(channel) && !isDirect(channel) && !channel.id.includes('@')),
    // newThread opens the new thread while there() says that somebody still waits for it.
    async newThread(what, there = () => true) {
      const made = await api.newThread(what);
      if (made.files_gone?.length) notify(`These files were removed before and are not in the copy: ${made.files_gone.join(', ')}.`, true);
      await state.refresh();
      if (there()) state.show({ channel: what.channel, thread: made.thread || made.id }); else notify('The new thread is made.');
      return made;
    },
    // setFold is for everybody.
    setFold: (thread, folded) => orToast(() => api.fold(thread, folded)),
    async pick(what) {
      // A refusal means too that something changed.
      try { return await api.pick(what); } finally { void state.refresh(); }
    },
    async react(id, emoji, on) {
      // A refusal means too that something changed.
      if (id.includes('@')) return void await state.elsewhere.react(id, emoji, on);
      try { state.take(await api.react(id, emoji, on)); } finally { void state.refresh(); }
    },
    setMute,
    mute: true,
    backSeen: (what) => orToast(async () => { await api.muteSeen(what); await state.refresh(); }),
    mutes: () => state.list.peek().mutes,
    unmute: (target) => orToast(() => setMute(target, null)),
    async edit(post, body) {
      const answer = await api.edit(post.id, body);
      said(answer);
      void state.refresh();
      return answer;
    },
    async remove(post) {
      const ok = await confirm({ title: 'Delete this post?', body: 'Its text and files are removed for good. Answers to it stay.', okLabel: 'Delete' });
      if (ok) await orToast(() => api.remove(post.id));
    },
    // createChannel makes a channel with those who are in it from the start, and opens it.
    async createChannel(channel, open = (id) => state.show({ channel: id })) {
      const made = await api.createChannel(channel);
      if (made.not_added?.length) notAdded.value = { channel: made.id, who: made.not_added };
      await state.refresh();
      open(made.id);
    },
    membersAt,
    archivedAt,
    async editChannel(channel, change) {
      await api.editChannel(channel.id, change);
      await state.refresh();
    },
    archive: (channel) => orToast(async () => {
      await setArchived(channel, true);
      undoable(`${channel.name} is archived. It can still be read.`, () => setArchived(channel, false));
    }),
    reopen: (channel) => orToast(() => setArchived(channel, false)),
    notAdded,
    // addAgain tries once more. Of a group it takes those who are in it now.
    async addAgain(channel) {
      const { who } = notAdded.peek();
      notAdded.value = { ...notAdded.peek(), busy: true };
      const left = [];
      const add = (agent, name) => api.add(channel.id, agent).catch((error) => { left.push({ agent, name, reason: error.message }); });
      await membership(async () => {
        for (const one of who) {
          const members = one.group ? groupMembers(snapshot(), one.group).filter((member) => member.agent_id) : [];
          if (!one.group) await add(one.agent, one.name);
          else if (!members.length) left.push(one);
          for (const member of members) await add(member.agent_id, member.title);
        }
      });
      if (notAdded.peek()?.channel === channel.id) notAdded.value = left.length ? { channel: channel.id, who: left } : null;
      if (!left.length) notify('Added.');
      void state.refresh();
    },
    addAll: (channel, agents) => forAll(api.add, channel, agents, 'added'),
    inviteAll: (channel, agents) => forAll(api.invite, channel, agents, 'invited'),
    takeBack: (channel, { id }) => orToast(() => membership(() => api.takeBack(channel.id, id))),
    // setAdmin asks first when nobody is left then.
    async setAdmin(channel, { id, name }, on) {
      const last = !on && channel.admins?.length === 1 && channel.admins[0] === id;
      const left = channel.no_group ? 'you' : channel.private ? `you, and owners of ${channel.group} who are in it,` : `you and the owners of ${channel.group}`;
      if (last && !await confirm({ title: `Remove ${name} as admin?`, body: `${channel.name} has no other admin. Only ${left} can manage it then.`, okLabel: 'Remove as admin' })) return;
      await orToast(() => membership(() => api.setAdmin(channel.id, id, on)));
    },
    // absent is what can be done with an agent that a post names and that is not in the
    // channel (chat-tab-absent.js). channel() is the open one.
    absent: (channel) => {
      const change = (run) => async (agent, post) => { await membership(() => run(channel().id, agent.id, post.id)); void state.refresh(); };
      return {
        add: change(api.add),
        invite: change(api.invite),
        // The key makes it one message, however often it is sent.
        async dm(agent, post) {
          const { group, name, ...at } = channel();
          const place = isDirect(at) ? 'a direct message' : `#${at.kind === 'main' ? 'main' : name} (${at.no_group ? 'in no group' : group})`;
          await api.post({ channel: directAddress(agent.id), key: `absent-${post.id}-${agent.id}`, body: `I named you in ${place}, where you are not a member:\n\n${post.body.replace(/^/gm, '> ')}` });
          void state.refresh();
        },
      };
    },
    spawn,
    spawnAgain,
    spawnWith,
    spawnsFrom: (channel) => !!spawnGroup(channel, snapshot()),
    // Whoever is in as the Steward (steward) is out when the role is, and stays when it is
    // of the channel's group. Without an id nobody has the role.
    takeOut: (channel, { id, name, invited = false, steward = false, byRole = false }) => orToast(() => membership(async () => {
      const admin = !!channel.admins?.includes(id);
      const itself = invited || !steward;
      if (itself) await api.takeOut(channel.id, id);
      if (steward) await api.takeOut(channel.id, 'steward');
      undoable(itself || byRole ? `${name} is no longer in ${channel.name}.` : `The Steward is no longer in ${channel.name}${id ? `. ${name} stays, as one of ${channel.group}` : ''}.`, () => membership(async () => {
        if (steward) await api.add(channel.id, 'steward');
        if (itself) await api.add(channel.id, id);
        if (admin) await api.setAdmin(channel.id, id, true);
      }));
    })),
    archived: api.archived,
    join: (channel) => orToast(() => api.add(channel.id, 'me')),
    // leave closes the channel too, unless something else is open by then.
    leave: (channel) => orToast(async () => {
      await api.leave(channel.id);
      if (state.open.peek().channel === channel.id) state.leave();
      notify(`You left ${channel.name}. “Reading along” still shows it, and you can join again there.`);
    }),
    // closeDirect takes a direct message out of the list. When it is the open one, what was
    // open before shows.
    closeDirect: (channel) => orToast(async () => {
      state.closing(channel.id);
      await api.closeDirect(channel.id, channel.last_seq);
      undoable(`Closed ${channel.name}.`, () => api.openDirect(channel.id));
    }),
    everything: api.everything,
    retired: api.retired,
    members: api.members,
    startNow: (agent) => orToast(() => start(agent)),
    terminal: (agent, group) => orToast(async () => (await import('./terminals-tab.js')).openWebWindowPane(agent.agent_id, agent.title, { harness: agent.state?.harness || '', group })),
    // windowHere: whether a window that the daemon opens or raises is one the operator can
    // see. It takes the setting, and a page that is not from another machine.
    windowHere: () => dashboardState.snapshot.value?.default_terminal === 'native' && isLoopbackDashboard(),
    // What a button at the agent's row in Groups does (act): 👁, and its permissions.
    focusWindow: (agent, group) => rowAction('jump', agent, group),
    permissions: (agent) => rowAction('perm-edit', agent),
    showGroup: (group) => orToast(async () => (await import('./cross-links.js')).jumpToGroup(group)),
    copyLink: (location) => orToast(async () => {
      const { writeClipboard } = await import('./insecure-origin.js');
      if (await writeClipboard(new URL(toPath(location), globalThis.location.href).href)) notify('Link copied'); else notify('The clipboard is not available here.', true);
    }),
    // showInGroups goes to the agent's row there.
    showInGroups: (agent, group) => orToast(async () => {
      const { showAgentInGroups } = await import('./cross-links.js');
      await showAgentInGroups({ group: agent.groups?.includes(group) ? group : agent.groups?.[0] || '', node: '', id: agent.agent_id });
    }),
    copyId: (id) => orToast(async () => {
      const { writeClipboard } = await import('./insecure-origin.js');
      if (await writeClipboard(id)) notify(`Copied ${id}`); else notify('The clipboard is not available here.', true);
    }),
    readAll: (channel) => orToast(() => state.readAll(channel)),
    // wholePost is the first post of a thread, with all of its text.
    wholePost: async (id) => (await api.thread(id, {})).first,
    markUnread: (post) => orToast(() => state.unread(post)),
    start,
    renameThread: async (thread, name) => {
      const now = await api.renameThread(thread, name);
      state.threads?.named(thread, now?.name || '');
      void state.refresh();
    },
    setDone: (thread, done, text) => orToast(() => api.setDone(thread, done, text)),
    linkTask: (thread, { id, title }, on) => orToast(async () => {
      await api.linkTask(thread, id, on);
      if (!on) undoable(`${title || id} is no longer on this thread.`, () => orToast(() => api.linkTask(thread, id, true)));
    }),
    linkPR: (thread, pr, on) => orToast(async () => {
      await api.linkPR(thread, pr, on);
      void state.refresh();
      const what = prRef(pr) || pr.summary || 'The pull request';
      if (!on) undoable(pr.task ? `${what} is on this thread by its task alone now.` : `${what} is no longer on this thread.`, () => orToast(() => api.linkPR(thread, pr, true)));
    }),
    newTask: (group, task) => orToast(async () => {
      const made = await (await import('./taskboard-actions.js')).taskboardApi.create(group, task);
      notify(`Added ${made.id} to ${group}`);
    }),
    confirm: (thread) => orToast(() => api.confirm(thread)),
    confirmSeen: api.confirmSeen,
    endQuestion: async (what) => { try { return await api.endQuestion(what); } finally { void state.refresh(); } },
    refresh: () => state.refresh(),
    propose: (thread, text) => orToast(() => api.propose(thread, text)),
  };
}
