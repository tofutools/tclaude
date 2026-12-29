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
import { untilText } from './chat-tab-mute.js';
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
  let pages = 1; // how many the operator asked for
  let turn = 0; // the list was changed, which an answer from before that doesn't know
  const textOf = (row, had) => (row.author_name || !had?.author_name ? row : { ...row, ...Object.fromEntries(TEXT.map((key) => [key, had[key]])) });
  // set shows rows with the text that they had, when this answer has none.
  const set = (rows, more, next) => {
    const had = new Map(view.peek().rows.map((row) => [row.post, row]));
    turn += 1;
    view.value = { more, next, rows: rows.filter(({ post }) => !gone.has(post)).map((row) => textOf(row, had.get(row.post))) };
  };
  const without = (rows, has) => rows.filter(({ post }) => !has.some((one) => one.post === post));
  // take has the first page. The pages behind it stay, as long as there is more than that.
  const take = ({ rows = [], more = 0, next = '' } = {}) => {
    const { rows: shown, next: nextBehind } = view.peek();
    if (!more) pages = 1;
    const last = shown.findIndex(({ post }) => post === rows.at(-1)?.post);
    const behind = pages > 1 && last >= 0 ? without(shown.slice(last + 1), rows) : [];
    if (behind.length) set([...rows, ...behind], Math.max(0, more - behind.length), nextBehind);
    else { pages = 1; set(rows, more, next); }
  };
  // read asks the machines for the texts of all that is shown.
  const read = async () => {
    asking = true;
    asked = now();
    const mine = turn;
    try {
      let answer = await api.waitingThere();
      const rows = [...answer.rows];
      for (let page = 1; page < pages && answer.more > 0 && answer.next; page += 1) {
        answer = await api.waitingThere(answer.next);
        rows.push(...without(answer.rows, rows));
      }
      if (mine === turn) { set(rows, answer.more, answer.next); return; }
      // Meanwhile something came or went: then only the texts are news.
      const read = new Map(rows.map((row) => [row.post, row]));
      set(view.peek().rows.map((row) => read.get(row.post) || row), view.peek().more, view.peek().next);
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
      const { next } = view.peek();
      const answer = await api.waitingThere(next);
      // The list ends elsewhere now: its button is there still.
      if (view.peek().next !== next) return;
      pages += 1;
      set([...view.peek().rows, ...without(answer.rows, view.peek().rows)], answer.more, answer.next);
    },
    async remove({ post }) {
      await api.dropThere(post);
      gone.add(post);
      set(view.peek().rows, view.peek().more, view.peek().next);
    },
  };
}

const WHY = { asked: 'asks you', named: 'names you', thread: 'answered in a thread of yours' };
const removeTitle = ({ why, confirm, machine }) => (confirm ? `Remove here. The thread stays open on ${machine}.` : why === 'asked' ? `Remove here. The question stays open on ${machine}.` : 'Remove here');

function ThereRow({ row, onOpen, onRemove }) {
  const [busy, setBusy] = useState(false);
  const { why, confirm, machine, channel, author_name: author, body, problem } = row;
  const title = postTitle(body) || (confirm ? 'A thread that may be done' : why === 'asked' ? 'A question for you' : 'A post for you');
  // Before its machine gave the post, the channel is known by its id alone.
  const place = channel.startsWith('ch:') ? `# ${channel.slice(3, channel.lastIndexOf('@'))} on ${machine}` : `on ${machine}`;
  const facts = [author ? `${author} ${confirm ? 'thinks it is done: you confirm' : WHY[why] || WHY.named}` : '', place, waitedFor(row.created_at), row.muted_until ? `muted ${untilText({ until: row.muted_until })}` : row.muted && 'muted', problem].filter(Boolean).join(' · ');
  const remove = async () => { setBusy(true); try { await onRemove(row); } finally { setBusy(false); } };
  return html`<li class=${`chat-waiting-row chat-waiting-there${why === 'asked' ? ' chat-waiting-yours' : ''}`}>
    <${Avatar} post=${{ author: `peer:${machine}/${author || ''}`, author_name: author || machine }} />
    <div class="chat-waiting-text"><div class="chat-waiting-title">${title}</div><div class="chat-waiting-facts">${facts}</div></div>
    <${Button} size="sm" class="chat-waiting-remove" title=${removeTitle(row)} aria-label=${`${removeTitle(row)} ${title}`} disabled=${busy} busy=${busy} onClick=${remove}>Remove<//>
    <${Button} size="sm" class="chat-waiting-open" variant=${why === 'asked' ? 'primary' : ''} aria-label=${`Open: ${title}`} onClick=${() => onOpen({ page: CHAT_ELSEWHERE, item: itemThere({ channel: row.channel_id, thread: row.thread }) })}>Open<//>
  </li>`;
}

// once leaves out what the list has already. plain: without the heading and what is not there yet.
export function WaitingThere({ there, onOpen, notify, first = false, once = (rows) => rows, plain = false }) {
  const [busy, setBusy] = useState(false);
  const { rows: all, more } = there.view.value;
  const rows = once(all);
  if (!rows.length && (plain || !more)) return null;
  const tell = (work) => async (...args) => { try { await work(...args); } catch (error) { notify(error.message, true); } };
  const showMore = async () => { setBusy(true); await tell(there.more)(); setBusy(false); };
  return html`${!plain && html`<h3 class=${`ui-eyebrow ${first ? 'chat-waiting-first' : 'chat-waiting-heading'}`}>On other machines</h3>`}
    <ul class="chat-waiting-list">${rows.map((row) => html`<${ThereRow} key=${row.post} row=${row} onOpen=${onOpen} onRemove=${tell(there.remove)} />`)}</ul>
    ${!plain && html`<${MoreButton} left=${more} busy=${busy} onMore=${showMore} />`}`;
}
