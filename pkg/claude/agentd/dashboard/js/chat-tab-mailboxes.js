// chat-tab-mailboxes.js -- how much waits for an agent, so that the operator sees
// who is overloaded before writing. The daemon counts (GET /v1/chat/mailboxes).
// The numbers raise no version in the chat, so they are asked for every ASK_MS
// while the tab is shown.

import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { Button } from './ui-components.js';

const html = htm.bind(h);

const ASK_MS = 5000;
// From this part of the limit on it is nearly full.
const NEARLY = 0.8;
// From this many on, the number of queued messages stands beside the agent. One that is being
// worked on and one behind it are nothing to speak of.
const MANY = 3;

const isNearlyFull = (box, limit) => !!limit && box.unprocessed >= limit * NEARLY;

// queuedText counts what waits for the agent and what it is working on: a message is in the
// queue until the turn that it is worked on in ends.
const queuedText = (box) => (box?.waiting ? `${box.waiting} queued` : 'nothing queued');

// limitText warns of the limit, which is on `unprocessed`: what tells of a post in a
// channel has none.
function limitText(box, limit) {
  if (box?.full) return 'full, takes no more just now';
  return box && isNearlyFull(box, limit) ? `nearly full, ${box.unprocessed} of ${limit}` : '';
}

// mailboxText is what stands beside an agent, "" for a short queue.
export const mailboxText = (box, limit) => limitText(box, limit) || (box?.waiting >= MANY ? queuedText(box) : '');

// mailboxLine is for the agent's card: the warning, and all of mailboxFacts.
export const mailboxLine = (box, limit) => [limitText(box, limit), mailboxFacts(box)].filter(Boolean).join(' · ') || queuedText(box);

export function ageText(since, now = Date.now()) {
  const minutes = Math.floor((now - Date.parse(since)) / 60000);
  if (!(minutes >= 1)) return 'less than a minute';
  if (minutes < 60) return `${minutes} min`;
  if (minutes < 48 * 60) return `${Math.floor(minutes / 60)} h`;
  return `${Math.floor(minutes / 1440)} days`;
}

// mailboxFacts says it in full, also of a short queue. received and read are known of one agent only.
export function mailboxFacts(box, now) {
  if (!box) return '';
  const { waiting = 0, undelivered = 0, received, read, oldest_at: oldest } = box;
  const parts = [undelivered > 0 && `${undelivered} not delivered yet`, waiting > undelivered && `${waiting - undelivered} delivered`].filter(Boolean);
  return [
    received !== undefined && `${received} received`,
    read !== undefined && `${read} read`,
    waiting ? `${queuedText(box)}: ${parts.join(', ')}` : queuedText(box),
    waiting > 0 && oldest && `the oldest for ${ageText(oldest, now)}`,
  ].filter(Boolean).join(' · ');
}

// createMailboxes keeps the newest answers: `all` by agent, and `one`, the agent
// that the open direct message is with. What fails leaves them as they are.
export function createMailboxes({ mailboxes }) {
  const all = signal({ limit: 0, by: {} });
  const one = signal(null);
  const asks = { all: 0, one: 0 };
  let said = '';
  const newest = async (which, agent) => {
    const mine = ++asks[which];
    const answer = await mailboxes(agent).catch(() => null);
    return mine === asks[which] ? answer : null;
  };
  return {
    all,
    one,
    async ask(agent) {
      if (one.peek() && one.peek().id !== agent) one.value = null;
      // Each is written as it comes: one does not wait for the other, and get old.
      const every = newest('all', '').then((answer) => {
        if (!answer || said === JSON.stringify(answer)) return;
        said = JSON.stringify(answer);
        all.value = { limit: answer.limit, by: Object.fromEntries((answer.mailboxes || []).map((box) => [box.id, box])) };
      });
      const single = agent && newest('one', agent).then((answer) => {
        const box = answer?.mailboxes?.[0];
        if (box && JSON.stringify(box) !== JSON.stringify(one.peek())) one.value = box;
      });
      await Promise.all([every, single]);
    },
    // forget is for an answer that is still on its way when another one is open.
    forget() { asks.one += 1; },
  };
}

// useMailboxes asks while the tab is shown, and at once when another direct message
// is open or something came into it.
export function useMailboxes(mailboxes, { shown, agent, version }) {
  useEffect(() => {
    if (!mailboxes || !shown) return undefined;
    const ask = () => void mailboxes.ask(agent);
    ask();
    const timer = setInterval(ask, ASK_MS);
    return () => { clearInterval(timer); mailboxes.forget(); };
  }, [shown, agent, version]);
}

// MailboxCount is the number beside an agent in the list, where there is room for
// "full" and not for the rest.
export function MailboxCount({ box, limit }) {
  const text = mailboxText(box, limit);
  return text ? html`<small class=${`chat-mailbox${box.full || isNearlyFull(box, limit) ? ' chat-mailbox-full' : ''}`} title=${`${text}: messages that wait for the agent, with what it is working on. ${mailboxFacts(box)}`}>${text.split(',')[0]}</small>` : null;
}

// MailboxHead is at the top of a direct message. A click says it in full.
export function MailboxHead({ box, limit }) {
  const [open, setOpen] = useState(false);
  const text = mailboxText(box, limit);
  if (!text && !open) return null;
  return html`<${Button} size="sm" class=${box?.full || (box && isNearlyFull(box, limit)) ? 'chat-mailbox-full' : ''} aria-expanded=${open} title=${mailboxFacts(box)} onClick=${() => setOpen(!open)}>${text || queuedText(box)}<//>
    ${open && html`<span class="chat-mailbox-facts" role="status">${mailboxFacts(box)}</span>`}`;
}
