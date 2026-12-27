// chat-tab-there.js -- the posts on linked machines that are for the operator, in Waiting for
// you: those that ask them, name them, or answer in a thread that they wrote in.
//
//   createWaitingThere   the list. It comes with what waits here, and the texts by a request of
//                        their own, which asks the machines
//   WaitingThere         the rows

import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { itemThere } from './chat-tab-elsewhere.js';
import { CHAT_ELSEWHERE, postTitle, waitedFor } from './chat-tab-model.js';
import { MoreButton } from './chat-tab-more.js';
import { Avatar } from './chat-tab-posts.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

// The daemon keeps a text for a minute. It reads 20 posts of a machine at a time, and the machine
// lets all of this one read 120 times a minute.
const TEXTS_MS = 60_000;
const NEXT_MS = 20_000;

const TEXT = ['group', 'channel', 'author_name', 'body', 'left_out'];
const hasText = (row) => !!(row.author_name || row.problem);

export function createWaitingThere({ api, now = Date.now }) {
  const view = signal({ rows: [], more: 0, next: '' });
  const gone = new Set(); // what was removed here, for an answer from before that
  let asked = -Infinity;
  let asking = false;
  // set shows rows with the text that they had, when this answer has none.
  const set = (rows, more, next) => {
    const had = new Map(view.peek().rows.map((row) => [row.post, row]));
    view.value = { more, next, rows: rows.filter(({ post }) => !gone.has(post)).map((row) => {
      const before = had.get(row.post);
      return row.author_name || !before?.author_name ? row : { ...row, ...Object.fromEntries(TEXT.map((key) => [key, before[key]])) };
    }) };
  };
  // take has the first page. What was shown behind it stays, as long as there is more than that.
  const take = ({ rows = [], more = 0, next = '' } = {}) => {
    const { rows: shown, ...rest } = view.peek();
    const last = shown.findIndex(({ post }) => post === rows.at(-1)?.post);
    const behind = more > 0 && last >= 0 ? shown.slice(last + 1).filter(({ post }) => !rows.some((one) => one.post === post)) : [];
    if (behind.length) set([...rows, ...behind], Math.max(0, more - behind.length), rest.next);
    else set(rows, more, next);
  };
  // read asks the machines for the texts of all that is shown.
  const read = async () => {
    asking = true;
    asked = now();
    try {
      const upTo = view.peek().rows.length;
      let answer = await api.waitingThere();
      const { rows } = answer;
      while (answer.more > 0 && answer.next && answer.rows.length && rows.length < upTo) {
        answer = await api.waitingThere(answer.next);
        rows.push(...answer.rows);
      }
      set(rows, answer.more, answer.next);
    } catch { /* asked again later */ } finally { asking = false; }
  };
  return {
    view, take,
    // tick is for as long as the operator looks at it.
    tick() {
      const { rows } = view.peek();
      if (!rows.length || asking || !api.waitingThere) return;
      if (now() - asked >= (rows.every(hasText) ? TEXTS_MS : NEXT_MS)) void read();
    },
    async more() {
      const answer = await api.waitingThere(view.peek().next);
      const { rows } = view.peek();
      set([...rows, ...answer.rows.filter(({ post }) => !rows.some((one) => one.post === post))], answer.more, answer.next);
    },
    async remove({ post }) {
      await api.dropThere(post);
      gone.add(post);
      view.value = { ...view.peek(), rows: view.peek().rows.filter((row) => row.post !== post) };
    },
  };
}

const WHY = { asked: 'asks you', named: 'names you', thread: 'answered in a thread of yours' };
const removeTitle = ({ why, machine }) => (why === 'asked' ? `Remove here. The question stays open on ${machine}.` : 'Remove here');

function ThereRow({ row, onOpen, onRemove }) {
  const [busy, setBusy] = useState(false);
  const { why, machine, channel, author_name: author, body, problem } = row;
  const title = postTitle(body) || (why === 'asked' ? 'A question for you' : 'A post for you');
  // Before its machine gave the post, the channel is known by its id alone.
  const place = channel.startsWith('ch:') ? `# ${channel.slice(3, channel.lastIndexOf('@'))} on ${machine}` : `on ${machine}`;
  const facts = [author ? `${author} ${WHY[why] || WHY.named}` : '', place, waitedFor(row.created_at), problem].filter(Boolean).join(' · ');
  const remove = async () => { setBusy(true); try { await onRemove(row); } finally { setBusy(false); } };
  return html`<li class=${`chat-waiting-row chat-waiting-there${why === 'asked' ? ' chat-waiting-yours' : ''}`}>
    <${Avatar} post=${{ author: `${author || ''}@${machine}`, author_name: author || machine }} />
    <div class="chat-waiting-text"><div class="chat-waiting-title">${title}</div><div class="chat-waiting-facts">${facts}</div></div>
    <${Button} size="sm" class="chat-waiting-remove" title=${removeTitle(row)} aria-label=${`${removeTitle(row)} ${title}`} disabled=${busy} busy=${busy} onClick=${remove}>Remove<//>
    <${Button} size="sm" class="chat-waiting-open" variant=${why === 'asked' ? 'primary' : ''} aria-label=${`Open: ${title}`} onClick=${() => onOpen({ page: CHAT_ELSEWHERE, item: itemThere({ channel: row.channel_id, thread: row.thread }) })}>Open<//>
  </li>`;
}

export function WaitingThere({ there, onOpen, notify, first = false }) {
  const [busy, setBusy] = useState(false);
  const { rows, more } = there.view.value;
  if (!rows.length) return null;
  const tell = (work) => async (...args) => { try { await work(...args); } catch (error) { notify(error.message, true); } };
  const showMore = async () => { setBusy(true); await tell(there.more)(); setBusy(false); };
  return html`<h3 class=${`ui-eyebrow ${first ? 'chat-waiting-first' : 'chat-waiting-heading'}`}>On other machines</h3>
    <ul class="chat-waiting-list">${rows.map((row) => html`<${ThereRow} key=${row.post} row=${row} onOpen=${onOpen} onRemove=${tell(there.remove)} />`)}</ul>
    <${MoreButton} left=${more} busy=${busy} onMore=${showMore} />`;
}
