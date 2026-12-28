// chat-tab-waiting-far.js -- how the list of chat-tab-waiting-merged.js looks:
//
//   MachineLines    what a machine says that shows nothing, or something old
//   MachineFilter   the machines with their numbers, on the phone: a tap shows one alone
//   MoreThere       gets more of one machine
//   WaitingThread   one of the threads, with what is asked and a field for the answer

import { h } from 'preact';
import { useEffect, useMemo, useRef } from 'preact/hooks';
import htm from 'htm';
import { computed } from '@preact/signals';
import { NodePill } from './cell-parts.js';
import { Choices } from './chat-tab-choices.js';
import { Composer } from './chat-tab-composer.js';
import { clockTime, threadStatus } from './chat-tab-model.js';
import { NamesContext, NO_NAMES } from './chat-tab-names.js';
import { PostList, PostRow, ThreadStatus } from './chat-tab-posts.js';
import { Proposed } from './chat-tab-propose.js';
import { RefsContext } from './chat-tab-refs.js';
import { askedIn, partsOf, whyClosed } from './chat-tab-waiting-merged.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

export const timeOf = (at) => clockTime(new Date(at).toISOString());
export const placeOf = (channel) => (channel.kind === 'direct' ? 'Direct message' : `${channel.private ? '🔒' : '#'} ${channel.name}`);

// actionsThere are Confirm and Not yet for a row there. Each answers whether it worked.
export function actionsThere(merged, row, notify) {
  const tell = async (work) => { try { await work; return true; } catch (error) { notify(error.message, true); return false; } };
  return { confirm: () => tell(merged.confirm(row)), setDone: (_id, _done, text) => tell(merged.notYet(row, text)) };
}

const Line = ({ node, children }) => html`<li class="chat-waiting-machine"><${NodePill} node=${node} /><span>${children}</span></li>`;

export function MachineLines({ merged, phone = false }) {
  const all = merged.shownNodes.value;
  const away = all.filter(({ closed }) => closed?.kind === 'away');
  // On the phone nobody ticked them: those that show nothing are one line there.
  const shut = all.filter(({ closed }) => closed && closed.kind !== 'away');
  const reads = all.filter(({ closed, answers, totals }) => !closed && !answers && totals.questions + totals.confirm > 0);
  const why = shut.map(({ node, closed }) => html`<${Line} key=${node.id} node=${node}>${closed.text}${closed.right && html`<code>${closed.right}</code>.`}<//>`);
  const asking = all.filter(({ closed, at }) => !closed && !at);
  if (!away.length && !shut.length && !reads.length && !asking.length) return null;
  return html`<ul class="chat-waiting-machines" aria-label="Machines">
    ${away.map(({ node, closed, at }) => html`<li class="chat-waiting-machine" key=${node.id} role="status"><${NodePill} node=${node} /><span>${closed.text}${at > 0 && ` This is from ${timeOf(at)}.`}</span>
      <${Button} size="sm" onClick=${() => merged.again(node.id)}>Try again<//></li>`)}
    ${asking.map(({ node }) => html`<${Line} key=${node.id} node=${node}>is being asked…<//>`)}
    ${reads.map(({ node }) => html`<${Line} key=${node.id} node=${node}>shows it, and only its own operator answers: <code>human.chat.answer</code> is missing.<//>`)}
    ${phone && shut.length > 0 ? html`<li class="chat-waiting-shut"><details><summary>${shut.length === 1 ? `${shut[0].node.name} doesn’t show its list` : `${shut.length} machines don’t show their list`}</summary><ul class="chat-waiting-machines">${why}</ul></details></li>` : why}
  </ul>`;
}

export function MachineFilter({ self, own, merged, only, onOnly }) {
  const rows = [{ node: self, count: own }, ...merged.shownNodes.value.filter(({ closed }) => !closed || closed.kind === 'away').map(({ node, totals }) => ({ node, count: totals.questions + totals.confirm }))];
  if (rows.length < 2) return null;
  return html`<div class="chat-waiting-filter" role="group" aria-label="Show one machine">${rows.map(({ node, count }) => html`<button data-ui-exempt type="button" key=${node.id} class="scope-pill" style=${`--nc:${node.color}`} aria-pressed=${only === node.id}
    onClick=${() => onOnly(only === node.id ? '' : node.id)}>${node.name} ${count}</button>`)}</div>`;
}

export function MoreThere({ merged, part, only = '' }) {
  return merged.shownNodes.value.filter(({ node, next }) => next[part] && (!only || only === node.id)).map(({ node, closed, totals, rows }) => html`<${Button} size="sm" class="chat-waiting-next" key=${node.id} disabled=${!!closed}
    onClick=${() => merged.more(node.id, part)}>Show more of ${node.name} (${Math.max(1, totals[part] - rows[part].length)})<//>`);
}

// askedNow is the post that an answer in the thread is to. The list says it, but it can know of a newer
// one that is not in what is read here: words are never the answer to what nobody saw. Then, as after
// a link to a thread that is settled, that is the last question here.
const isHere = (row, first, posts) => !!row && [first, ...posts].some((post) => post.id === askedIn(row).id);
const askedNow = (row, first, posts) => (isHere(row, first, posts) ? askedIn(row) : [...posts].reverse().find((post) => post.question && !post.question.ended) || first);

export function WaitingThread({ merged, writing, here, onBack, onClose = null }) {
  const address = merged.item.value;
  const { node, closed } = merged.shownNodes.value.find((one) => one.node.id === partsOf(address).node) || {};
  const { phase, error, first, posts, channel } = merged.reading.feed.value.view.value;
  // refused: nothing of it is shown any more.
  const refused = error && error.code !== 'not_found' ? [whyClosed(error, ''), closed].find((one) => one && one.kind !== 'away') : null;
  const row = merged.shownNodes.value.flatMap(({ rows }) => [...rows.questions, ...rows.confirm]).find(({ thread }) => thread === address) || null;
  const name = node?.name || 'the other machine';
  const ready = phase === 'ready' && !refused;
  const busy = merged.reading.busy.value;
  const pane = useRef(null);
  const end = useRef(null);
  useEffect(() => { pane.current?.focus({ preventScroll: true }); }, [address]);
  // Something else is asked now: what is read here has it too.
  useEffect(() => { if (row && ready) void merged.reading.check(); }, [row?.version]);
  const asked = ready ? askedNow(row, first, posts) : null;
  const latest = useRef(null);
  latest.current = asked;
  const may = ready && !channel.read_only;
  // Once it was answered in words the list has it no more, and its options can still be put away.
  const now = ready && may && !closed && (row ? isHere(row, first, posts) && (!!row.proposed || !!asked.choices) : !!asked.choices && !!asked.question?.can_dismiss);
  // Its options are over the field, where they can be picked, and not in the post as well.
  const without = (post) => (now && post?.id === asked.id ? { ...post, choices: undefined } : post);
  const feed = merged.reading.feed.value;
  const plainFeed = useMemo(() => ({ ...feed, view: computed(() => ({ ...feed.view.value, posts: feed.view.value.posts.map(without) })) }), [feed, now, asked?.id]);
  const actions = useMemo(() => ({ ...writing.actions, takesFiles: false, send: ({ body, key }) => merged.answer(address, latest.current.id, { body }, { key }) }), [address]);
  const status = first?.state && threadStatus(first.state).kind !== 'open' && html`<${ThreadStatus} thread=${first.state} />`;
  const why = error && (error.code === 'not_found' ? 'This thread doesn’t wait for you any more, or isn’t open to you.' : refused ? html`${name} ${refused.text}${refused.right && html`<code>${refused.right}</code>.`}` : `${name} ${whyClosed(error, name).text}`);
  return html`<${NamesContext.Provider} value=${{ ...NO_NAMES, outside: true }}><${RefsContext.Provider} value=${null}><section class="chat-pane chat-thread-pane chat-elsewhere" aria-label=${`Thread on ${name}`} tabindex="-1" ref=${pane}>
    <div class="chat-head"><div class="chat-head-name">
      <h2 class="chat-title">Thread</h2>${node && html`<${NodePill} node=${node} />`}${channel && html`<span class="chat-facts">${placeOf(channel)}</span>`}${status}
      </div><div class="chat-head-tools">${onClose && html`<${Button} size="sm" class="chat-close" onClick=${onClose} aria-label="Close this pane" title="Close this pane (Esc)">✕<//>`}</div></div>
    ${error && html`<div class="chat-silent" role="status"><p>${why}${ready && ` This is from ${timeOf(merged.reading.readAt.value)}.`}</p>
      ${error.code === 'not_found' ? html`<${Button} size="sm" onClick=${onBack}>Back to the list<//>` : html`<${Button} size="sm" disabled=${busy} busy=${busy} onClick=${merged.reading.check}>Try again<//>`}</div>`}
    ${!ready && !error && html`<div class="empty" role="status">Asking ${name}…</div>`}
    ${ready && html`<${PostList} key=${address} of=${address} feed=${plainFeed} here=${here} label="Replies" since=${first.created_at} endRef=${end} anchor=${first}
        before=${html`<div class="chat-first"><${PostRow} root post=${without(first)} /></div>`} />
      ${now && (row?.proposed ? html`<div class="chat-waiting-now"><${Proposed} thread=${row} id=${address} actions=${actionsThere(merged, row, writing.actions.notify)} /></div>`
        : html`<div class="chat-waiting-now"><${Choices} key=${asked.id} post=${asked} picks=${writing.farPicks} onWords=${() => {}} /></div>`)}
      ${may ? html`<${Composer} key=${address} plain picks=${writing.farPicks} at=${address} thread=${address} people=${[]} members=${[]} actions=${actions} drafts=${writing.drafts} phone=${!!writing.phone} placeholder=${`Answer on ${name}`} onSend=${() => end.current?.()} />`
        : html`<div class="chat-read-only">${channel.read_only && row?.answerable !== false ? 'This thread can be read, not answered in.' : `Only ${name}’s own operator answers here: human.chat.answer is missing.`}</div>`}`}
  </section><//><//>`;
}
