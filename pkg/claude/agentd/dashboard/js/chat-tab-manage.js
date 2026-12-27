// chat-tab-manage.js -- a channel that is there already: its name and description,
// adding and inviting agents, archiving it and opening it again. What the daemon would refuse is
// not offered.

import { h } from 'preact';
import { useContext, useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { AsyncLoadState } from './async-load-state.js';
import { useChannelMembers } from './chat-tab-members.js';
import { closeItems } from './chat-tab-direct.js';
import { canWrite, chatLocation, fitting, isDirect } from './chat-tab-model.js';
import { muteItems } from './chat-tab-mute.js';
import { STEWARD, stewardNow } from './chat-tab-who.js';
import { groupMembers } from './message-access-dialog-model.js';
import { peopleOrder } from './people-order.js';
import { RowMenu } from './row-menu.js';
import { SpawnIcon } from './spawn-icon.js';
import { shellConfirmDiscard } from './shell-state.js';
import { Dialog } from './ui-dialog.js';
import { allItems, ShortContext } from './chat-tab-short.js';
import { MoreButton } from './chat-tab-more.js';
import { Button, Check, Input } from './ui-components.js';
import { useSteady } from './use-steady.js';

const html = htm.bind(h);

// allowedIn says what can be done with a channel. A main channel has its group's name
// and lives as long as the group.
export function allowedIn(channel, snapshot) {
  if (!channel || isDirect(channel)) return {};
  const open = !channel.read_only;
  const topic = channel.kind === 'topic';
  const group = (snapshot?.groups || []).find((entry) => entry.name === channel.group);
  const alive = !!group && !group.archived && !channel.group_deleted;
  return {
    edit: open, rename: open && topic, invite: open, spawn: open && alive, archive: open && topic, leave: canWrite(channel),
    reopen: topic && !!channel.archived_at && (alive || !!channel.no_group),
  };
}

export const editLabel = (can) => (can.rename ? 'Edit name and description…' : 'Edit the description…');

// channelItems are what the ⋯ menu and the channel's card offer. onManage(what) opens
// 'edit' or 'invite'.
export function channelItems({ channel, snapshot, actions, onManage }) {
  const can = allowedIn(channel, snapshot);
  return [
    can.edit && { key: 'edit', label: editLabel(can), run: () => onManage('edit') },
    can.invite && { key: 'invite', label: 'Add agents…', run: () => onManage('invite') },
    can.spawn && actions.spawn && { key: 'spawn', label: html`<${SpawnIcon} /> Start an agent…`, run: () => actions.spawn(channel) },
    can.archive && { key: 'archive', label: 'Archive the channel', run: () => actions.archive(channel) },
    can.reopen && { key: 'reopen', label: 'Open it again', run: () => actions.reopen(channel) },
    ...muteItems({ channel, actions, onMute: () => onManage('mute') }),
    can.leave && { key: 'leave', label: 'Leave', run: () => actions.leave(channel) },
    ...closeItems({ channel, actions }),
  ].filter(Boolean);
}

// hasNews: there is something new in the channel or in its threads.
export const hasNews = ({ unread }) => !!(unread?.posts || unread?.named || Object.keys({ ...unread?.threads, ...unread?.quiet }).length);

// ChannelMenu is the ⋯ at the top of a channel: what is about reading it, the folding of its
// posts (feed), and what changes the channel.
export function ChannelMenu({ channel, feed = null, ...rest }) {
  const { actions } = rest;
  const all = channelItems({ channel, ...rest });
  const quiet = all.filter(({ key }) => ['mute', 'unmute'].includes(key));
  const parts = [[
    hasNews(channel) && !channel.along && actions.readAll && { key: 'read', label: 'Mark all read', run: () => actions.readAll(channel) },
    ...quiet,
    actions.copyLink && { key: 'link', label: 'Copy link', run: () => actions.copyLink(chatLocation(channel.id)) },
  ].filter(Boolean), allItems(useContext(ShortContext), channel.id, feed), all.filter((item) => !quiet.includes(item))].filter((part) => part.length);
  return html`<${RowMenu} keepSlot=${true} buttonClass="chat-more" label=${channel.name} title="More about this channel" items=${parts.flatMap((part, at) => (at ? [{ key: `sep-${at}`, sep: true }, ...part] : part))} />`;
}

// useForm is a form's one request: submit runs it, and says in error why it failed.
export function useForm(run, onDone) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const submit = async () => {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      await run();
      onDone();
    } catch (cause) {
      setError(cause.message);
      setBusy(false);
    }
  };
  return { busy, error, submit };
}

// useEdit is the form for a channel's name and description. channel is as it was when the
// form opened: only what was changed here is sent, and a change of others stays.
export function useEdit({ channel, can, actions, onDone }) {
  const [name, setName] = useState(channel.name);
  const [description, setDescription] = useState(channel.description || '');
  const change = {
    ...(can.rename && name.trim() !== channel.name ? { name: name.trim() } : {}),
    ...(description.trim() !== (channel.description || '') ? { description: description.trim() } : {}),
  };
  const dirty = Object.keys(change).length > 0;
  const form = useForm(async () => { if (dirty) await actions.editChannel(channel, change); }, onDone);
  return { ...form, name, setName, description, setDescription, dirty, ready: !!name.trim() };
}

export function EditFields({ edit, can, nameRef }) {
  const onEnter = (event) => {
    if (event.key !== 'Enter' || event.isComposing || event.ctrlKey || event.metaKey || !edit.ready) return;
    event.preventDefault();
    void edit.submit();
  };
  return html`${can.rename && html`<label class="cron-create-row"><span class="cron-create-label">Name</span>
      <${Input} domRef=${nameRef} name="chat-channel-name" value=${edit.name} disabled=${edit.busy} autocomplete="off" onInput=${(event) => edit.setName(event.currentTarget.value)} onKeyDown=${onEnter} /></label>`}
    <label class="cron-create-row"><span class="cron-create-label">What for</span>
      <${Input} domRef=${can.rename ? undefined : nameRef} name="chat-channel-description" value=${edit.description} disabled=${edit.busy} autocomplete="off" onInput=${(event) => edit.setDescription(event.currentTarget.value)} onKeyDown=${onEnter} /></label>
    ${can.rename && html`<p class="chat-manage-note">Links to the channel and its messages go on working after a rename.</p>`}`;
}

export function EditChannelDialog({ channel, snapshot, actions, onClose }) {
  const can = allowedIn(channel, snapshot);
  const first = useRef(null);
  const edit = useEdit({ channel, can, actions, onDone: onClose });
  return html`<${Dialog} id="chat-edit-channel" dialogClass="cron-create-modal" title=${`Edit ${channel.name}`} onClose=${onClose} onSubmitHotkey=${edit.submit}
    busy=${edit.busy} dirty=${edit.dirty} confirmDiscard=${shellConfirmDiscard} initialFocusRef=${first} error=${edit.error} cancel="Cancel"
    footer=${html`<${Button} variant="primary" disabled=${edit.busy || !edit.ready} busy=${edit.busy} onClick=${edit.submit}>${edit.busy ? 'Saving…' : 'Save'}<//>`}>
    <${EditFields} edit=${edit} can=${can} nameRef=${first} />
  <//>`;
}

// So many agents of other groups are shown before a text is typed.
const OTHERS = 20;

// invitable are the agents that a channel can take in, by whether they are of its
// group. The group is in an open channel already.
export function invitable({ channel, snapshot, members, query = '', steady = (rows) => rows }) {
  // Whoever is in only as the Steward can be added as itself too.
  const has = new Set(members.filter((member) => !member.byRole).map(({ id }) => id));
  const roster = new Map(groupMembers(snapshot, channel.group).map((member) => [member.agent_id, member]));
  const words = query.trim().replace(/^@/, '');
  const agents = (snapshot?.agents || []).filter((agent) => agent.agent_id && !has.has(agent.agent_id))
    .map((agent) => ({ id: agent.agent_id, name: agent.title || agent.agent_id, online: !!agent.online, groups: agent.groups || [], role: roster.get(agent.agent_id)?.role || '', of: roster.has(agent.agent_id),
      note: [roster.has(agent.agent_id) ? roster.get(agent.agent_id).role : (agent.groups || []).join(', '), !agent.online && 'offline'].filter(Boolean).join(', ') }));
  const its = steady(fitting(agents, words, peopleOrder({ group: channel.group })));
  return { own: channel.private ? its.filter(({ of }) => of) : [], others: its.filter(({ of }) => !of) };
}

// useInvite is the form that adds agents (how 'add', in at once) or invites them ('invite',
// in when they join).
export function useInvite({ channel, actions, onDone, how: first = 'add' }) {
  const [how, setHow] = useState(first);
  const [query, setQuery] = useState('');
  const [picked, setPicked] = useState([]);
  const form = useForm(() => (how === 'add' ? actions.addAll : actions.inviteAll)(channel, picked), onDone);
  const toggle = (agent) => setPicked((all) => (all.some(({ id }) => id === agent.id) ? all.filter(({ id }) => id !== agent.id) : [...all, { id: agent.id, title: agent.name }]));
  // choose takes who is invited already: they are not in the list of whom to invite.
  const choose = (next, pending) => {
    setHow(next);
    if (next === 'invite') setPicked((all) => all.filter(({ id }) => id !== STEWARD && !pending.some((one) => one.id === id)));
  };
  return { ...form, how, choose, query, setQuery, picked, toggle, ready: picked.length > 0 };
}

const HOWS = [{ key: 'add', label: 'Add', what: 'In at once, and told so.' }, { key: 'invite', label: 'Invite', what: 'Asked first, and in when they join.' }];

// howFirst puts the choice between the two on top.
export function InviteFields({ invite, channel, snapshot, actions, findRef, howFirst = false }) {
  const { members, pending, steward: has, ready } = useChannelMembers({ channel, snapshot, load: actions.members, at: actions.membersAt?.value });
  const adds = invite.how === 'add';
  // Whoever is invited already can still be added.
  const { own, others } = invitable({ channel, snapshot, members: adds ? members : [...members, ...pending], query: invite.query, steady: useSteady(`${invite.how} ${invite.query}`) });
  const chosen = new Set(invite.picked.map(({ id }) => id));
  const shown = invite.query.trim() ? others : others.filter(({ id }, at) => at < OTHERS || chosen.has(id));
  const row = (agent) => html`<${Check} key=${agent.id} name="chat-channel-invite" checked=${chosen.has(agent.id)} disabled=${invite.busy} onChange=${() => invite.toggle(agent)}>${agent.name} <small>${agent.note}</small><//>`;
  // The role stands first while it is not in. It cannot be invited.
  const seat = adds && ready && !has ? stewardNow(snapshot) : null;
  const words = invite.query.trim().toLowerCase().replace(/^@/, '');
  const role = seat && [STEWARD, seat.name.toLowerCase()].some((name) => name.includes(words)) && row({ id: STEWARD, name: '✦ Steward', note: `${seat.name} now, and whoever is after it` });
  const how = html`<div class="chat-how"><div class="ui-seg" role="group" aria-label="Add or invite">
      ${HOWS.map(({ key, label }) => html`<${Button} key=${key} size="sm" class=${invite.how === key ? 'active' : ''} pressed=${invite.how === key} disabled=${invite.busy} onClick=${() => invite.choose(key, pending)}>${label}<//>`)}</div>
      <span role="status">${HOWS.find(({ key }) => key === invite.how).what}</span></div>`;
  return html`${howFirst && how}<${Input} domRef=${findRef} type="search" name="chat-invite-find" value=${invite.query} placeholder="Find an agent by name or id" aria-label="Find an agent by name or id" autocomplete="off" onInput=${(event) => invite.setQuery(event.currentTarget.value)} />
    <div class="chat-invite-list" role="group" aria-label="Agents">
      ${role}
      ${own.length > 0 && html`<h3 class="ui-eyebrow">In ${channel.group}</h3>${own.map(row)}`}
      ${others.length > 0 && html`<h3 class="ui-eyebrow">${channel.no_group ? 'Agents' : 'From other groups: they come as guests'}</h3>${shown.map(row)}`}
      ${others.length > shown.length && html`<p class="chat-manage-note">${others.length - shown.length} more: type a name.</p>`}
      ${!role && !own.length && !others.length && html`<p class="ui-empty">${invite.query.trim() ? 'Nobody who is not here goes by that.' : 'Everybody is here already.'}</p>`}
    </div>
    ${!howFirst && how}
    <p class="chat-manage-note">${adds ? 'They can read what was written here before.' : 'Until then they see the name, what the channel is for, and who asks.'}${channel.private ? '' : ` All of ${channel.group} are in this channel already.`}</p>`;
}

export const inviteTitle = (invite, channel) => `${invite.how === 'add' ? 'Add' : 'Invite'} to ${channel.name}`;
export function inviteText({ how, busy, picked }) {
  if (busy) return how === 'add' ? 'Adding…' : 'Inviting…';
  return [how === 'add' ? 'Add' : 'Invite', picked.length || ''].join(' ').trim();
}

export function InviteDialog({ channel, snapshot, actions, onClose, how = 'add' }) {
  const first = useRef(null);
  const invite = useInvite({ channel, actions, onDone: onClose, how });
  return html`<${Dialog} id="chat-invite" dialogClass="cron-create-modal" title=${inviteTitle(invite, channel)} onClose=${onClose} onSubmitHotkey=${() => { if (invite.ready) void invite.submit(); }}
    busy=${invite.busy} dirty=${invite.ready} confirmDiscard=${shellConfirmDiscard} initialFocusRef=${first} error=${invite.error} cancel="Cancel"
    footer=${html`<${Button} variant="primary" disabled=${invite.busy || !invite.ready} busy=${invite.busy} onClick=${invite.submit}>${inviteText(invite)}<//>`}>
    <${InviteFields} invite=${invite} channel=${channel} snapshot=${snapshot} actions=${actions} findRef=${first} />
  <//>`;
}

// ArchivedBlock is what is archived, folded at the end of the list. It is asked for when
// it is opened, and again when the list has other channels than before, or at rises
// (actions.archivedAt): the list does not have those that the operator is not in. load(after)
// answers a page, { rows, total }: the first one, or the one after a channel.
export function ArchivedBlock({ load, channels, row, at = 0 }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [view, setView] = useState({ phase: 'loading', rows: [], total: 0, error: null });
  const [again, setAgain] = useState(0);
  const has = channels.filter((channel) => !isDirect(channel)).map(({ id }) => id).sort().join(' ');
  useEffect(() => {
    if (!open) return undefined;
    let live = true;
    load().then(({ rows, total }) => { if (live) setView({ phase: 'ready', rows, total, error: null }); },
      (error) => { if (live) setView((now) => (now.phase === 'ready' ? now : { phase: 'error', rows: [], total: 0, error })); });
    return () => { live = false; };
  }, [open, has, again, at]);
  const more = async () => {
    setBusy(true);
    try {
      const { rows, total } = await load(view.rows.at(-1).id);
      // It was read anew meanwhile: that is the list then.
      setView((now) => (now === view ? { ...now, rows: [...now.rows, ...rows], total } : now));
    } catch { /* the button is there still */ } finally { setBusy(false); }
  };
  return html`<div class="chat-archived">
    <button data-ui-exempt type="button" class="chat-archived-toggle" aria-expanded=${open} onClick=${() => setOpen(!open)}>
      <span class="chat-channel-mark" aria-hidden="true">${open ? '▾' : '▸'}</span><span>Archived channels${open && view.phase === 'ready' ? html` <small>${view.total}</small>` : ''}</span></button>
    ${open && html`<div role="group" aria-label="Archived channels">
      ${view.phase !== 'ready' && html`<${AsyncLoadState} label="Archived channels" retry=${() => setAgain(again + 1)} request=${{ phase: view.phase, hasLoaded: false, error: view.error?.message || null }} />`}
      ${view.rows.map((channel) => row(channel, channel.no_group ? 'in no group' : channel.group || 'a deleted group'))}
      <${MoreButton} left=${view.total - view.rows.length} busy=${busy} onMore=${more} />
      ${view.phase === 'ready' && !view.rows.length && html`<p class="ui-empty chat-none">Nothing is archived.</p>`}
    </div>`}
  </div>`;
}
