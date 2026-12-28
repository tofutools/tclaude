// chat-tab-prs.js -- the pull requests of a thread, with the marks of the Groups tab: a few beside
// its tasks in a channel, or on a line of their own, all of them with their titles under its first post, and the
// dialog that links one. They come with the thread's state; how they stand after that is asked
// for while they are shown.

import { h } from 'preact';
import { useContext, useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { useKeepFocus } from './chat-tab-propose.js';
import { RefsContext } from './chat-tab-refs.js';
import { PRChain, prDescription, prRef } from './pr-chain.js';
import { prCardBase } from './pr-link-hover.js';
import { Button, Input } from './ui-components.js';
import { Dialog } from './ui-dialog.js';

const html = htm.bind(h);

// linkingPR is the first post of the thread that a pull request is being linked to.
export const linkingPR = signal(null);

const AGAIN_MS = 60000;
// The daemon has asked the forge for some of them, which takes a moment.
const SOON_MS = 4000;
const WAIT_MS = 30;
const AT_ONCE = 100;

// createThreadPRs keeps how the pull requests of the threads that are shown stand now.
// watch(id, version) asks for those of a thread until the function that it returns is called;
// load(ids) answers { threads: { id: prs }, asked }; here() is false while nobody looks, and
// again() is for when somebody does once more.
export function createThreadPRs({ load, here = () => true, timers = globalThis }) {
  const now = signal(new Map());
  const watched = new Map();
  let timer = null;
  let due = 0;
  const askIn = (ms) => {
    const at = Date.now() + ms;
    if (timer !== null) {
      if (due <= at) return;
      timers.clearTimeout(timer);
    }
    due = at;
    timer = timers.setTimeout(ask, ms);
  };
  let soon = false;
  let busy = false;
  let once = false; // more to ask for came while a request was under way
  async function ask() {
    timer = null;
    if (busy) { once = true; return; }
    if (!watched.size) return;
    if (!here()) { askIn(AGAIN_MS); return; }
    const versions = new Map([...watched].map(([id, all]) => [id, all.at(-1).version]));
    const ids = [...versions.keys()];
    let asked = false;
    busy = true;
    for (let at = 0; at < ids.length; at += AT_ONCE) {
      const some = ids.slice(at, at + AT_ONCE);
      try {
        const answer = await load(some);
        asked = asked || !!answer.asked;
        const next = new Map([...now.peek()].filter(([id]) => watched.has(id)));
        for (const id of some) next.set(id, { version: versions.get(id), prs: answer.threads?.[id] || [] });
        now.value = next;
      } catch { /* what is there stays */ }
    }
    busy = false;
    if (once) { once = false; askIn(WAIT_MS); return; }
    // Once: what the forge does not say then, it says a minute later.
    soon = asked && !soon;
    if (watched.size) askIn(soon ? SOON_MS : AGAIN_MS);
  }
  return {
    now,
    again: () => { if (watched.size) askIn(WAIT_MS); },
    watch(id, version) {
      const one = { version };
      watched.set(id, [...(watched.get(id) || []), one]);
      askIn(WAIT_MS);
      return () => {
        const left = watched.get(id).filter((other) => other !== one);
        if (left.length) watched.set(id, left); else watched.delete(id);
      };
    },
  };
}

const isOver = (pr) => ['merged', 'closed'].includes(pr.state);

// prsOf are a thread's pull requests as they are now, and how many are not among them.
export function prsOf(state, now = null) {
  if (now && now.version === state?.version) return { prs: now.prs, more: 0 };
  return { prs: state?.prs || [], more: state?.prs_more || 0 };
}

const openFirst = (prs) => [...prs].sort((a, b) => isOver(a) - isOver(b));

// firstOf are those that a line has, the ones still open first.
export function firstOf({ prs, more }, few) {
  const shown = openFirst(prs).slice(0, few);
  return { shown, more: more + prs.length - shown.length };
}

function useThreadPRs(id, state) {
  const context = useContext(RefsContext);
  // A task can get one without a change of the thread.
  const has = !!(state?.prs?.length || state?.tasks?.length);
  const version = state?.version;
  useEffect(() => (has && context?.prs ? context.prs.watch(id, version) : undefined), [context, id, has, version]);
  // A post without anything linked is not drawn again for those of others.
  return has ? prsOf(state, context?.prs?.now.value.get(id)) : { prs: [], more: 0 };
}

const describe = (pr) => [prDescription(pr, { presented: !!pr.summary }), pr.by?.name && `linked by ${pr.by.name}`].filter(Boolean).join(' · ');

// PRMarks are on the thread's line in a channel.
export function PRMarks({ post, onMore = null }) {
  const context = useContext(RefsContext);
  const { shown, more } = firstOf(useThreadPRs(post.id, post.state), context?.few || 3);
  if (!shown.length || post.deleted_at) return null;
  return html`<span class="chat-prs" role="group" aria-label="Pull requests">${shown.map((pr) => html`<${PRChain} key=${pr.url} pr=${pr} describe=${describe(pr)} />`)}
    ${more > 0 && html`<button data-ui-exempt type="button" class="chat-prs-more" aria-label=${`${more} more pull ${more === 1 ? 'request' : 'requests'}: open the thread`} title="Open the thread" onClick=${(event) => { event.stopPropagation(); onMore?.(); }}>+${more}</button>`}</span>`;
}

function PRLine({ pr, onUnlink }) {
  const row = useRef(null);
  useKeepFocus(row);
  const title = pr.title || (pr.number ? pr.summary : '');
  return html`<li ref=${row} class="chat-task chat-pr"><${PRChain} pr=${pr} describe=${describe(pr)} />
    <span class="chat-pr-title" title=${pr.summary && pr.title ? pr.summary : null}>${title}</span>
    <span class="chat-pr-by" title=${pr.by ? 'Who linked it' : 'A task of this thread names it: it goes with the task'}>${pr.by ? pr.by.name : 'by its task'}</span>
    ${onUnlink && pr.by && html`<${Button} size="sm" class="chat-task-off" aria-label=${`Take ${prRef(pr) || title || 'the pull request'} off this thread`} title="Take it off this thread" onClick=${() => onUnlink(pr)}>✕<//>`}</li>`;
}

// PRLines are all of them, under the thread's first post, in the same order.
export function PRLines({ post, onUnlink = null }) {
  const { prs } = useThreadPRs(post.id, post.state);
  if (!prs.length) return null;
  return html`<ul aria-label="Pull requests">${openFirst(prs).map((pr) => html`<${PRLine} key=${pr.url} pr=${pr} onUnlink=${onUnlink} />`)}</ul>`;
}

const isAddress = (text) => /^https?:\/\/[^\s/]+\/\S+$/i.test(text);

// LinkPR takes an address. One that no forge is known for needs words, as it has no number.
export function LinkPR({ post, actions, onDone, phone = false }) {
  const [url, setURL] = useState('');
  const [words, setWords] = useState('');
  const [busy, setBusy] = useState(false);
  const box = useRef(null);
  useEffect(() => { box.current?.focus(); }, []);
  const address = url.trim();
  const other = isAddress(address) && !prCardBase(address);
  const ready = isAddress(address) && (!other || !!words.trim());
  const add = async (event) => {
    event.preventDefault();
    if (busy || !ready) return;
    setBusy(true);
    if (await actions.linkPR(post.id, { url: address, summary: other ? words.trim() : '' }, true)) onDone(); else setBusy(false);
  };
  return html`<form class="chat-link-pr" onSubmit=${add}>
    <${Input} domRef=${box} type="url" inputmode="url" name="chat-link-pr" autocomplete="off" aria-label="Address of the pull request" placeholder="https://github.com/…/pull/123" value=${url} disabled=${busy} onInput=${(event) => setURL(event.currentTarget.value)} />
    ${other && html`<${Input} name="chat-link-pr-words" autocomplete="off" aria-label="What it is" placeholder="What it is, in a few words" value=${words} disabled=${busy} onInput=${(event) => setWords(event.currentTarget.value)} />`}
    <p class="ui-hint">The thread shows its state, build and approval. Nobody is told.</p>
    <${Button} type="submit" variant="primary" class="chat-link-pr-add" size=${phone ? undefined : 'sm'} disabled=${busy || !ready}>Link it<//>
  </form>`;
}

export function LinkPRDialog({ actions }) {
  const post = linkingPR.value;
  const close = () => { linkingPR.value = null; };
  useEffect(() => close, []);
  if (!post) return null;
  return html`<${Dialog} id="chat-link-pr" dialogClass="cron-create-modal chat-link-dialog" title="Link a pull request" onClose=${close} cancel="Close"><${LinkPR} post=${post} actions=${actions} onDone=${close} /><//>`;
}
