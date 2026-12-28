// chat-tab-offline.js -- what the operator is told about agents that are not
// running: a line at the field when nobody whom a post would reach is online, and
// under a post that was sent the offer to start them. Whom a post reaches is the
// daemon's to say (POST /v1/chat/wakes, and the answer to a post). None of this is
// in the chat: it is only on this page.

import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { Button } from './ui-components.js';

const html = htm.bind(h);

const ASK_MS = 400;
// An agent that is not online after this time can be started again.
const START_MS = 60000;
const SHOWN = 3;

const listed = (names) => (names.length > SHOWN + 1 ? `${names.slice(0, SHOWN).join(', ')} and ${names.length - SHOWN} more`
  : names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` : names[0]);

// offlineText is the line at the field, "" for none.
// absent are those whom the text names and who are not in the channel, and waking is the
// word that it begins with to choose whom it wakes. refused: with it the post can't be sent.
export function offlineText(wakes, written, absent = [], waking = '', refused = '') {
  if (!wakes) return '';
  if (refused) return `${refused}.`;
  if (waking === 'silent') return 'Wakes nobody. They read it when they next look.';
  if (waking === 'only' && !wakes.length && !absent.length) return 'Wakes no agent.';
  if (waking === 'only' && wakes.some((agent) => agent.online)) return `Wakes only ${listed(wakes.map(({ name }) => name))}.`;
  if (!wakes.length && absent.length) return absent.length === 1 ? `${absent[0].name} is not in this channel and is not told.` : 'None of those you name is in this channel. They are not told.';
  if (!wakes.length) return written ? 'Nobody is notified of this. Name somebody with @.' : '';
  if (wakes.some((agent) => agent.online)) return '';
  return wakes.length === 1 ? `${wakes[0].name} is offline and gets this when it starts.` : 'Nobody who would be notified is online.';
}

// muteParts is the line under a post for agents that cannot run tclaude: for each kind the
// agents, how many of them it does not name, and what it says of them.
export function muteParts(wakes = []) {
  const twice = (name) => wakes.filter((agent) => agent.mute && agent.name === name).length > 1;
  const part = (kind, one, many) => {
    const all = wakes.filter(({ mute }) => mute === kind).map(({ id, name }) => ({ id, name: twice(name) ? `${name} (${id.slice(0, 12)})` : name }));
    // Never "and 1 more": the name is as short.
    const agents = all.length > SHOWN + 1 ? all.slice(0, SHOWN) : all;
    return all.length ? [{ agents, more: all.length - agents.length, says: all.length > 1 ? many : one }] : [];
  };
  return [
    ...part('answer', "can read this but can't answer here. Look in its terminal.", "can read this but can't answer here. Look in their terminals."),
    ...part('read', "can't get this whole and can't answer here. Write in its terminal.", "can't get this whole and can't answer here. Write in their terminals."),
  ];
}

// createOffline keeps the answers by field (chat-tab-drafts.js's `at`), and the
// offers by post. start(agent) starts one and throws when that fails. terminalOf(agent) is what
// opens its terminal, null where that cannot be.
export function createOffline({ wakes, start, terminalOf = () => null, now = Date.now }) {
  const known = signal({}); // by field, whom a post would reach
  const missing = signal({}); // by field, whom it names that is not there
  const words = signal({}); // by field, the word it begins with to choose whom it wakes, and why it is refused
  const offers = signal([]); // { post, place, agents }
  const mutes = signal({}); // by place, the last post there with such a line: { post, parts }
  const starting = signal({}); // agent id → { since } or { error }
  const asked = new Set(); // place and agent that were offered, until the agent is online
  const asks = new Map(); // by field, how often it was asked about
  const key = (place, id) => `${place} ${id}`;
  // setStarting with null ends it.
  const setStarting = (id, value) => {
    const { [id]: before, ...rest } = starting.peek();
    starting.value = value ? { ...rest, [id]: value } : rest;
  };
  return {
    known,
    missing,
    words,
    offers,
    starting,
    mutes,
    terminalOf,
    async ask(at, what) {
      const mine = (asks.get(at) || 0) + 1;
      asks.set(at, mine);
      const answer = await wakes(what).catch(() => null);
      // What fails leaves the line as it is, until something changes.
      if (!answer?.wakes || mine !== asks.get(at)) return;
      known.value = { ...known.peek(), [at]: answer.wakes };
      missing.value = { ...missing.peek(), [at]: answer.absent || [] };
      words.value = { ...words.peek(), [at]: [answer.waking || '', answer.refused || ''] };
    },
    wasAsked: (at) => asks.has(at),
    // sent takes the answer to a post: who does not get it now, and can be started.
    sent(place, answer) {
      const parts = muteParts(answer?.wakes);
      if (parts.length) mutes.value = { ...mutes.peek(), [place]: { post: answer.id, parts } };
      const away = (answer?.wakes || []).filter((agent) => !agent.online && agent.can_start && !asked.has(key(place, agent.id)));
      if (!away.length) return;
      const twice = (name) => away.filter((agent) => agent.name === name).length > 1;
      const agents = away.map((agent) => (twice(agent.name) ? { ...agent, name: `${agent.name} (${agent.id.slice(0, 12)})` } : agent));
      for (const { id } of agents) {
        asked.add(key(place, id));
        if (starting.peek()[id]?.error) setStarting(id, null);
      }
      offers.value = [...offers.peek(), { post: answer.id, agents }];
    },
    dismiss: (post) => { offers.value = offers.peek().filter((offer) => offer.post !== post); },
    // seen takes who is online now: what was offered about them is done.
    seen(online) {
      for (const one of asked) if (online.has(one.slice(one.lastIndexOf(' ') + 1))) asked.delete(one);
      if (offers.peek().some((offer) => offer.agents.some(({ id }) => online.has(id)))) {
        offers.value = offers.peek().map((offer) => ({ ...offer, agents: offer.agents.filter(({ id }) => !online.has(id)) })).filter((offer) => offer.agents.length);
      }
      for (const [id, { since }] of Object.entries(starting.peek())) {
        if (online.has(id)) setStarting(id, null);
        else if (now() - since > START_MS) setStarting(id, { error: 'it is not online yet' });
      }
    },
    async start(agent) {
      if (starting.peek()[agent.id]?.since !== undefined) return;
      setStarting(agent.id, { since: Infinity }); // a dialog can be open for long
      try {
        setStarting(agent.id, await start(agent) === false ? null : { since: now() }); // false: called off, or said elsewhere
      } catch (error) {
        setStarting(agent.id, { error: error.message });
      }
    },
  };
}

function StartButton({ agent, offline, named = false }) {
  const busy = offline.starting.value[agent.id]?.since !== undefined;
  // Not disabled while it starts: the focus would go.
  return html`<${Button} size="sm" aria-disabled=${busy ? 'true' : null} aria-label=${`${busy ? 'Starting' : 'Start'} ${agent.name}`} onClick=${() => offline.start(agent)}>${busy ? 'Starting…' : named ? `Start ${agent.name}` : 'Start'}<//>`;
}

// The button that is pressed goes, and the focus stays in the pane.
const keepFocus = (run) => (event) => {
  event.currentTarget.closest('.chat-scroll')?.focus({ preventScroll: true });
  run();
};

// StartOffer stands under a post whose agents are not running.
export function StartOffer({ post, offline }) {
  const [all, setAll] = useState(false);
  const offer = offline.offers.value.find((one) => one.post === post.id);
  if (!offer) return null;
  const { agents } = offer;
  const one = agents.length === 1 ? agents[0] : null;
  const state = (agent) => offline.starting.value[agent.id];
  const failed = agents.filter((agent) => state(agent)?.error).map((agent) => `${agent.name}: ${state(agent).error}`);
  const text = !one ? `${agents.length} agents are offline. Do you want to start them?`
    : state(one)?.since !== undefined ? `Starting ${one.name}…` : `${one.name} is offline. Do you want to start it?`;
  return html`<div class="chat-offer"><span role="status">${text}</span>
    ${(all ? agents : agents.slice(0, SHOWN)).map((agent) => html`<${StartButton} key=${agent.id} agent=${agent} offline=${offline} named=${!one} />`)}
    ${!all && agents.length > SHOWN && html`<${Button} size="sm" onClick=${keepFocus(() => setAll(true))}>and ${agents.length - SHOWN} more<//>`}
    <${Button} size="sm" class="chat-offer-close" aria-label="Hide this" title="Hide this" onClick=${keepFocus(() => offline.dismiss(post.id))}>✕<//>
    ${failed.length > 0 && html`<span class="ui-error" role="alert">Not started. ${failed.join('; ')}</span>`}
  </div>`;
}

// MuteLine stands under a post that woke agents that cannot answer in the chat. The one that it
// names has a button for its terminal; of several each name is one.
export function MuteLine({ post, offline }) {
  const mute = Object.values(offline.mutes.value).find((one) => one.post === post.id);
  if (!mute) return null;
  const several = mute.parts.length > 1 || mute.parts[0].agents.length > 1;
  const name = (agent) => {
    const open = several && offline.terminalOf(agent);
    return open ? html`<button data-ui-exempt type="button" class="chat-cannot-name" title=${`Open the terminal of ${agent.name}`} onClick=${open}>${agent.name}</button>` : agent.name;
  };
  const between = (i, { agents, more }) => (i === 0 ? '' : i === agents.length - 1 && !more ? ' and ' : ', ');
  const only = !several && offline.terminalOf(mute.parts[0].agents[0]);
  return html`<div class="chat-offline chat-cannot"><span role="status">${mute.parts.map((part, at) => html`${at > 0 && ' '}${part.agents.map((agent, i) => html`${between(i, part)}${name(agent)}`)}${part.more > 0 && ` and ${part.more} more`} ${part.says}`)}</span>
    ${only && html`<${Button} size="sm" aria-label=${`Open terminal: ${mute.parts[0].agents[0].name}`} onClick=${only}>Open terminal<//>`}</div>`;
}

// StartDirect is at the top of a direct message with an agent that is offline.
export function StartDirect({ at, offline }) {
  const agent = offline.known.value[at]?.[0];
  if (!agent || agent.online || !agent.can_start) return null;
  const error = offline.starting.value[agent.id]?.error;
  return html`<${StartButton} agent=${agent} offline=${offline} />${error && html`<span class="ui-error" role="alert">Not started: ${error}</span>`}`;
}

// OfflineLine says at a field that nobody would be there. It follows a text with an
// @ in it, whom it asks, who is online, and with the channel's version who wrote in
// the thread. A tab that is not shown asks for nothing.
export function OfflineLine({ at, channel, thread, draft, offline, online, version, shown }) {
  const text = draft.text.includes('@') ? draft.text : '';
  const who = [...online].sort().join(' ');
  useEffect(() => {
    if (!shown) return undefined;
    const ask = () => void offline.ask(at, { ...(thread ? { thread } : { channel }), body: text, ...(draft.ask ? { ask: draft.ask } : {}) });
    if (!offline.wasAsked(at)) { ask(); return undefined; }
    const timer = setTimeout(ask, ASK_MS);
    return () => clearTimeout(timer);
  }, [at, channel, thread, text, draft.ask, who, version, shown]);
  const line = offlineText(offline.known.value[at], !!draft.text.trim(), offline.missing.value[at], ...(text && offline.words.value[at] || []));
  return line ? html`<div class="chat-offline" role="status" title=${line}>○ ${line}</div>` : null;
}
