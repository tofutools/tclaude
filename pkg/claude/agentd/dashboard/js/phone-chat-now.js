// phone-chat-now.js -- the questions that wait for the operator in the chat, as
// cards in Now: a tap opens the thread. The snapshot says how many there are; what
// they ask is read here.

import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { createChatAPI } from './chat-tab-api.js';
import { asYou, CHAT_WAITING, chatLocation, isDirect, postTitle, waitedFor, waitsForYou, calledHere } from './chat-tab-model.js';
import { toPath } from './nav-history-core.js';
import { Card } from './phone-ui.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);
const api = createChatAPI();
const SHOWN = 5;

export function ChatQuestions({ chat, navigate, source = api }) {
  const count = chat?.waiting || 0;
  const [rows, setRows] = useState([]);
  useEffect(() => {
    if (!count) { setRows([]); return undefined; }
    let live = true;
    // What fails leaves the button below, which leads to all of them.
    source.waiting().then((answer) => { if (live) setRows(answer.rows.filter((row) => waitsForYou(row) && !row.muted_until)); }, () => {});
    return () => { live = false; };
  }, [count, chat?.unread?.posts, chat?.unread?.named]);
  if (!count) return null;
  const shown = rows.slice(0, Math.min(SHOWN, count));
  const rest = count - shown.length;
  return html`${shown.map((row) => {
    const post = row.question || row.first;
    const place = isDirect(row.channel) ? 'Direct message' : `${row.channel.private ? '🔒' : '#'} ${row.channel.name}`;
    return html`<${Card} accent="q" class="phone-now-card" key=${row.thread}><button data-ui-exempt type="button" class="phone-chat-question" onClick=${() => navigate(toPath(chatLocation(row.channel.id, row.thread)))}>
      <span class="phone-chat-place">${place} · ${waitedFor(row.updated_at)}</span>
      <span class="phone-chat-asks"><strong>${calledHere(post.author, post.author_name)}</strong> ${asYou(post.title || postTitle(post.body), post.mentions) || post.files?.map((file) => file.filename).join(', ') || 'A question'}</span></button><//>`;
  })}
  ${rest > 0 && html`<${Button} class="phone-btn phone-wide" onClick=${() => navigate(toPath(chatLocation(CHAT_WAITING)))}>${rest}${shown.length ? ' more' : ''} question${rest === 1 ? '' : 's'} in the chat ›<//>`}`;
}
