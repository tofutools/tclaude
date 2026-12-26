// chat-tab-actions.js -- what the operator does in the chat: writing, changing
// and deleting posts, marking a thread done, making, joining and leaving a channel. Each fetches what
// it changed right after. One that fails throws for the form that asked,
// or says so in a toast where there is no form.

import { signal } from '@preact/signals';
import { directAddress, isDirect } from './chat-tab-model.js';
import { muteText } from './chat-tab-mute.js';
import { spawnFrom } from './chat-tab-spawn.js';
import { isLoopbackDashboard } from './helpers.js';
import { toPath } from './nav-history-core.js';
import { uploadAttachments } from './message-access-dialog-actions.js';
import { shellConfirm, shellToast } from './shell-state.js';
import { dashboardState } from './snapshot-store.js';

const quoted = (names) => names.map((name) => (name.startsWith('@') ? name : `@${name}`)).join(', ');

export function createChatActions({ api, state, notify = shellToast, confirm = shellConfirm, upload = uploadAttachments, takesFiles = false, openSpawn = null, snapshot = () => null, fetchImpl = (...args) => globalThis.fetch(...args) }) {
  const said = (answer) => {
    if (answer?.unresolved?.length) notify(`Sent, but nobody was reached as ${quoted(answer.unresolved)}: no such name here, or several have it.`, true);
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
    await state.refresh();
    const left = !when && state.list.peek().channels.find((entry) => (kind === 'group' ? entry.group : entry.id) === id && entry.mute?.from === 'group')?.mute;
    notify(when ? `${name} is muted.` : left ? `${name}: still ${muteText(left).replace('Muted', 'muted')}.` : `${name} is no longer muted.`);
  };
  const undoable = (text, undo) => notify(text, false, { action: { label: 'Undo', run: () => orToast(undo) } });
  // membersAt rises with each change of members made here: in an open channel nothing
  // else tells of a guest.
  const membersAt = signal(0);
  // archivedAt rises when a channel is archived or opened again here.
  const archivedAt = signal(0);
  const setArchived = async (channel, archived) => {
    await api.editChannel(channel.id, { archived });
    archivedAt.value += 1;
  };
  const membership = async (run) => {
    try { await run(); } finally { membersAt.value += 1; }
  };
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
  return {
    takesFiles,
    notify,
    wakes: (post) => api.wakes(post),
    mailboxes: (agent) => api.mailboxes(agent),
    async send({ files = [], ...draft }) {
      // Another channel can be open once the files are there.
      const readTo = state.readTo?.(draft.channel);
      // A pasted file has its name in the list only.
      const token = files.length ? await upload(files.map(({ file, name }) => (file.name === name ? file : new File([file], name, { type: file.type })))) : '';
      if (files.length && !token) throw new Error('The files could not be uploaded.');
      const answer = await api.post({ ...draft, token, readTo: state.readTo?.(draft.channel) ?? readTo }).catch((error) => {
        // Without an answer of the daemon's own nobody knows whether it has it.
        throw Object.assign(error, { unsure: !error.status || error.status >= 500 });
      });
      said(answer);
      if (!draft.thread) void state.showOwn?.(answer.id, draft.channel).catch(() => {});
      void state.refresh();
      return answer;
    },
    async pick(what) {
      // A refusal means too that something changed.
      try { return await api.pick(what); } finally { void state.refresh(); }
    },
    async react(id, emoji, on) {
      // A refusal means too that something changed.
      try { state.take(await api.react(id, emoji, on)); } finally { void state.refresh(); }
    },
    setMute,
    mute: true,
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
    // createChannel makes a channel, adds agents to a private one, and opens it.
    async createChannel({ agents = [], ...channel }, open = (id) => state.show({ channel: id })) {
      const made = await api.createChannel(channel);
      const missed = await each(api.add, made.id, agents);
      if (missed.length) notify(`The channel is there, but these were not added: ${missed.join(', ')}.`, true);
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
    addAll: (channel, agents) => forAll(api.add, channel, agents, 'added'),
    inviteAll: (channel, agents) => forAll(api.invite, channel, agents, 'invited'),
    takeBack: (channel, { id }) => orToast(() => membership(() => api.takeBack(channel.id, id))),
    // setAdmin asks first when nobody is left then.
    async setAdmin(channel, { id, name }, on) {
      const last = !on && channel.admins?.length === 1 && channel.admins[0] === id;
      const left = channel.private ? `you, and owners of ${channel.group} who are in it,` : `you and the owners of ${channel.group}`;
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
          const place = isDirect(at) ? 'a direct message' : `#${at.kind === 'main' ? 'main' : name} (${group})`;
          await api.post({ channel: directAddress(agent.id), key: `absent-${post.id}-${agent.id}`, body: `I named you in ${place}, where you are not a member:\n\n${post.body.replace(/^/gm, '> ')}` });
          void state.refresh();
        },
      };
    },
    // spawn opens the dialog that Groups has, on the channel's group.
    spawn: openSpawn && (async (channel) => {
      const add = async (to, id) => { await membership(() => api.add(to.id, id)); void state.refresh(); };
      try { await openSpawn({ groupName: channel.group, from: spawnFrom({ channel, snapshot, add, notify }) }); } catch (error) { notify(error.message, true); }
    }),
    takeOut: (channel, { id, name }) => orToast(() => membership(async () => {
      const admin = !!channel.admins?.includes(id);
      await api.takeOut(channel.id, id);
      undoable(`${name} is no longer in ${channel.name}.`, () => membership(async () => {
        await api.add(channel.id, id);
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
      const [{ findAgentRoute }, { jumpToAgent }] = await Promise.all([import('./agent-route.js'), import('./cross-links.js')]);
      await findAgentRoute(agent.agent_id);
      jumpToAgent({ group: agent.groups?.includes(group) ? group : agent.groups?.[0] || '', node: '', id: agent.agent_id });
    }),
    copyId: (id) => orToast(async () => {
      const { writeClipboard } = await import('./insecure-origin.js');
      if (await writeClipboard(id)) notify(`Copied ${id}`); else notify('The clipboard is not available here.', true);
    }),
    readAll: (channel) => orToast(() => state.readAll(channel)),
    markUnread: (post) => orToast(() => state.unread(post)),
    start,
    setDone: (thread, done, text) => orToast(() => api.setDone(thread, done, text)),
    confirm: (thread) => orToast(() => api.confirm(thread)),
    propose: (thread, text) => orToast(() => api.propose(thread, text)),
  };
}
