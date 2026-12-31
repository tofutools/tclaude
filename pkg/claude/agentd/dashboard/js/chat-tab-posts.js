// chat-tab-posts.js -- posts as they read in a channel and in a thread:
//
//   PostRow    one post, with its author, text and the replies of its thread
//   PostList   a scrolling run of them, which keeps its place

import { Component, Fragment, h } from 'preact';
import { useContext, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { isDirect, isThread, peopleInEdit, asYou, authorLook, bothNames, authorName, canEdit, calledHere, cardFor, clockTime, dayLabel, firstNew, mentionParts, mentionText, nameCard, noticeSources, OPERATOR, postNotes, postShort, startNote, threadStatus, timeline, unreadOf, waitsForYou, withOpen, wordsOf, writerOf } from './chat-tab-model.js';
import { Face, agentNames, operatorName, OperatorMark, StatusSign, stewardNamed } from './faces.js';
import { coversFiles, spoilerParts, withoutSpoilers } from './chat-spoiler-text.js';
import { ChannelNames } from './chat-tab-names.js';
import { Signs } from './chat-tab-owner.js';
import { nothingIn, useRefusal } from './chat-tab-nothing.js';
import { HarnessCorner, ModelName } from './chat-tab-runs.js';
import { postText } from './chat-tab-drafts.js';
import { Ended, Settled, settledText } from './chat-tab-question.js';
import { Choices, Sending, withPicks } from './chat-tab-choices.js';
import { Reactions } from './chat-tab-reactions.js';
import { PostFiles, PostLinks } from './chat-tab-files.js';
import { CopyFold, foldCopied, isFolded, openFold } from './chat-tab-copy-folds.js';
import { copyingIn } from './chat-tab-new-thread.js';
import { DoneRun, FoldButton, FoldedPost, foldRuns, isLine, openRunFor, unfold, useChanging, useFold } from './chat-tab-folds.js';
import { FoldArrow, flowOf, newestOf, noteReadTo, PlaceContext, ShortContext, useReading, useShort } from './chat-tab-short.js';
import { toField } from './chat-tab-focus.js';
import { asked, postEntries } from './chat-tab-post-menu.js';
import { CopyBox } from './chat-tab-new-thread.js';
import { Continued, copiedText, CopyEnd, CopyHead } from './chat-tab-copies.js';
import { PostSign } from './chat-tab-post-signs.js';
import { Proposed } from './chat-tab-propose.js';
import { CodeBlock } from './chat-tab-code.js';
import { ChatTextarea } from './chat-tab-textarea.js';
import { MarkdownDocument } from './markdown-document.js';
import { ForYouCount, QuietNews } from './chat-tab-list.js';
import { AgentsContext, StatusDot } from './chat-tab-agents.js';
import { NewestContext, NewestMark, useNewest } from './chat-tab-stuck.js';
import { AbsentOffer } from './chat-tab-absent.js';
import { FilterContext, FoundAnswer, readFilter } from './chat-tab-filter.js';
import { Marks, nextPlace, openPlace } from './chat-tab-news.js';
import { RefById, refOf, refParts, RefPreviews, RefText } from './chat-tab-refs.js';
import { MuteLine, StartOffer } from './chat-tab-offline.js';
import { MutesContext } from './chat-tab-mute.js';
import { mutedLine, MutedState, mutedWhole, useMutedLine, withMutes } from './chat-tab-muted.js';
import { shellToast } from './shell-state.js';
import { PRMarks } from './chat-tab-prs.js';
import { Cover, SpoilerFold } from './chat-tab-spoiler.js';
import { TaskLines } from './chat-tab-tasks.js';
import { ReplyContext, ReplyLine } from './chat-tab-reply.js';
import { WakingWord, wakingIn } from './chat-tab-waking.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

export function ThreadStatus({ thread }) {
  const { kind, text } = threadStatus(thread);
  const mark = { you: '◆ ', done: '✓ ', proposed: '✓ ' }[kind] || '';
  const tag = { you: 'ui-tag-warn', other: 'ui-tag-accent' }[kind] || '';
  // Where there is little room the sign alone says it (chat-tab.css).
  if (kind === 'you') return html`<span class=${`ui-tag ${tag} chat-status-you`} title=${text}>${mark}<span class="chat-status-words">${text}</span></span>`;
  return html`<span class=${`ui-tag ${tag} chat-status-${kind}`} title=${text}>${mark}${text}</span>`;
}

// TaskFor says for which new agent a post is a task, and how its start went. plain: in a row
// that is a link itself.
export function TaskFor({ start, plain = false }) {
  if (!start) return null;
  const note = startNote(start);
  return html`<span class=${`chat-task-for${start.state === 'failed' ? ' chat-task-failed' : ''}`}>Task for <span class="chat-mention" ...${plain ? cardFor(start.id, start.name) : nameCard(start.id, start.name)}>@${calledHere(start.id, start.name)}</span> <small title=${start.id}>(${start.id.slice(0, 12)})</small>${note && html` <span class="chat-task-start">${note}</span>`}</span>`;
}

// PostText needs a body and mentions, and the channels in it if any. cut: only its first lines,
// as one run of text (chat-tab-short.js).
export function PostText({ post, cut = false }) {
  // The same post is the same text: a new snapshot redraws none of them.
  const you = operatorName();
  const steward = stewardNamed();
  const names = post.mentions?.length ? agentNames() : null;
  return useMemo(() => {
    const words = (text) => (typeof text === 'string' && refParts(text).some((part) => part.id) ? html`<${RefText} text=${text} />` : text);
    const named = (text) => mentionParts(text, post.mentions).map((part, index) => (typeof part === 'string' ? (post.channels ? html`<${ChannelNames} key=${index} text=${part} channels=${post.channels} plain=${words} />` : words(part))
      : html`<span key=${index} class=${`chat-mention${part.mention.id === OPERATOR ? ' chat-mention-you' : ''}`} ...${nameCard(part.mention.id, part.mention.name)} title=${part.mention.id === OPERATOR ? '@operator' : null} aria-label=${part.mention.id === OPERATOR && !you ? '@you' : null}>${part.mention.id !== OPERATOR ? mentionText(part) : you ? `@${you}` : html`<span class="chat-you-said" data-you="@you">${part.text}</span>`}</span>`));
    const mark = (text, quoted) => {
      const parts = wakingIn(post, text, quoted);
      return parts.length === 1 && parts[0] === text ? named(text) : parts.map((part, index) => (part.waking ? html`<${WakingWord} key=${index} word=${part.waking} post=${post} />` : html`<${Fragment} key=${index}>${named(part)}<//>`));
    };
    const doc = (source) => html`<${MarkdownDocument} source=${source} className=${`markdown-document chat-text${cut ? ' chat-text-cut' : ''}`} flow=${cut ? flowOf : null} decorate=${mark} CodeBlock=${CodeBlock} Cover=${Cover} thingOf=${refOf} thing=${(id, own) => html`<${RefById} id=${id} words=${own} />`} />`;
    if (cut) return doc(withoutSpoilers(post.body));
    const draw = (body, files) => {
      const parts = spoilerParts(body);
      const last = parts.findLastIndex(({ block }) => block);
      if (last < 0) return doc(parts[0].text);
      return parts.map((part, index) => (part.block
        ? html`<${SpoilerFold} key=${`${index} ${part.text}`} title=${part.title} text=${part.text} files=${index === last ? files : []}
          draw=${() => html`${part.text.trim() && draw(part.text, [])}${index === last && files.length > 0 && html`<${PostFiles} post=${post} />`}`} />`
        : html`<${Fragment} key=${index}>${doc(part.text)}<//>`));
    };
    return draw(post.body, post.files || []);
  }, [post, you, steward, names, cut]);
}

// Avatar and the names have the author's card (chat-tab-card.js); in a row that leads
// somewhere a click stays the row's (click).
export function Avatar({ post, click = false }) {
  const { initials, look } = authorLook(post.author, calledHere(post.author, post.author_name));
  return html`<${Face} id=${post.author} class="chat-avatar" plain=${`chat-avatar-${look}`} ...${cardFor(post.author, authorName(post), { click })} aria-hidden="true" after=${html`<${HarnessCorner} id=${post.author} />`}>${initials}<//>`;
}

// EditPost is a post's text while its author changes it. how is what asked for it (asked).
function EditPost({ post, writing, how, onClose }) {
  const written = wordsOf(post);
  const [text, setText] = useState(written);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const root = useRef(null);
  const box = useRef(null);
  const refusal = useRefusal(root);
  useLayoutEffect(() => {
    box.current.focusEnd();
    root.current.scrollIntoView?.({ block: 'nearest' });
  }, [how]);
  // The focus goes to where one writes, or stays in the pane.
  const close = (byKey = false) => {
    if (root.current && !toField(root.current, byKey || !!how.up)) root.current.closest('.chat-scroll')?.focus({ preventScroll: true });
    onClose();
  };
  const save = async (byKey = false) => {
    if (busy) return;
    const final = box.current.final(text);
    if (postText(final) === written) { close(byKey); return; }
    const nothing = !post.files?.length && !post.pick && nothingIn(final, bothNames(writing.people).map(({ name }) => name));
    if (nothing) { refusal.refuse(nothing); box.current.focus(); return; }
    setBusy(true);
    setError('');
    try {
      const answer = await writing.actions.edit(post, postText(final));
      writing.absent?.sent(post.id, answer);
      // Somebody can write elsewhere by now.
      const { activeElement, body } = globalThis.document;
      if (!activeElement || activeElement === body || root.current?.contains(activeElement)) close(byKey); else onClose();
    } catch (cause) {
      setError(cause.message);
      setBusy(false);
    }
  };
  const onKeyDown = (event) => {
    if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing) return;
    event.preventDefault();
    close(true);
  };
  return html`<div ref=${root} class="chat-composer chat-edit" onKeyDown=${onKeyDown}>
    <${ChatTextarea} id=${`chat-edit-${post.id}`} boxRef=${box} value=${text} onInput=${(next) => { refusal.clear(); setText(next); }} readOnly=${busy} people=${peopleInEdit(writing.people, post.mentions)} label="The post's text" onSubmit=${() => save(true)} enterSends=${!writing.phone} />
    ${refusal.hint}
    ${error && html`<div class="ui-error" role="alert">${error}</div>`}
    <div class="chat-composer-tools"><${Button} size="sm" class="chat-send" disabled=${busy} onClick=${() => close()}>Cancel<//>
      <${Button} size="sm" variant="primary" disabled=${busy} busy=${busy} onClick=${() => save()}>${busy ? 'Saving…' : 'Save'}<//></div>
  </div>`;
}

// StartFailed is tclaude's own entry that an agent could not be started. The rest of its text
// is for agents: the command to try again, which here is a button while nobody else was started.
function StartFailed({ post, time, found, onAgain }) {
  const text = post.body.split('\n', 1)[0];
  return html`<article class=${`chat-start-entry${found ? ' chat-post-found' : ''}`} data-post=${post.id} aria-label=${`${text} ${clockTime(post.created_at)}`}>
    <span>${text} ${time}</span>
    ${post.retry && onAgain && html`<${Button} size="sm" onClick=${() => onAgain(post)}>Start an agent here…<//>`}
  </article>`;
}

// PostRow is one post. writing ({ people, actions }) is there where the
// operator can write; reactions alone where they can only react. root: it is the first post in its thread's pane. found marks it for a moment. muted is until when its thread is muted (mutedText). news are the channel's threads with answers for the operator.
export function PostRow({ post, follows = false, onThread = null, threadOpen = false, writing = null, reactions = writing?.reactions, news = null, root = false, found = false, ofFold = false, muted = '' }) {
  const [editing, setEditing] = useState(null);
  useChanging(post.id, !!editing);
  const wanted = asked.value?.id === post.id && asked.value.pane === (onThread ? 'channel' : 'thread');
  useLayoutEffect(() => {
    if (!wanted) return;
    const { unfolded, ...how } = asked.value;
    asked.value = null;
    setEditing((now) => ({ ...how, unfolded: unfolded || !!now?.unfolded }));
  }, [wanted]);
  // What was unfolded for the edit is a line again after it, also when the channel is left.
  useLayoutEffect(() => (editing?.unfolded ? () => unfold(post.id, false) : undefined), [!!editing?.unfolded]);
  // One that a filter shows because of an answer says so, which a line has no room for.
  const folded = useFold({ post, canFold: !!onThread, shown: found }) && !editing && !post.found;
  const line = useMutedLine({ post, muted, shown: found });
  const muteFolded = line.on && !folded && !editing && !post.found;
  const reply = useContext(ReplyContext);
  const agents = useContext(AgentsContext);
  // In the thread all of it stands.
  const settled = onThread && !post.found ? settledText(post, writing?.picks?.picks.value[post.id], (id) => agents.get(id)?.title) : '';
  const short = useShort({ post, root, shown: !folded && !muteFolded && !settled && !(editing && writing), led: found });
  if (folded) return html`<${FoldedPost} post=${post} news=${news?.[post.id]} threadOpen=${threadOpen} onThread=${onThread} />`;
  if (muteFolded) return html`<${FoldedPost} post=${post} news=${news?.[post.id]} threadOpen=${threadOpen} onThread=${onThread} muted=${{ mark: mutedLine(muted), words: mutedWhole(muted).toLowerCase(), onOpen: () => line.turn(false) }} />`;
  // A copy has the name and the time of whoever wrote it, with the day when it is another one.
  const by = writerOf(post);
  const days = post.copied && dayLabel(by.created_at) !== dayLabel(post.created_at) ? `${dayLabel(by.created_at)}, ` : '';
  const time = html`<time class="chat-time" datetime=${by.created_at} title=${new Date(by.created_at).toLocaleString()}>${days}${clockTime(by.created_at)}</time>`;
  if (post.source === 'spawn' && !post.deleted_at) return html`<${StartFailed} post=${post} time=${time} found=${found} onAgain=${writing?.actions?.spawnAgain} />`;
  const replies = post.state?.replies || 0;
  const { named, text } = unreadOf(news?.[post.id]);
  const state = withPicks(post.state, post.id, writing?.picks);
  const buttons = postEntries({ post, onThread: onThread && ((id) => { if (!threadOpen) onThread(id); }), writing, actions: writing?.actions || {}, edit: () => setEditing({}), react: reactions?.open, reply: post.sending ? null : reply }).flat().filter((entry) => entry.bar);
  // The replies, beside the time.
  const about = onThread && isThread(post.state) && html`<button data-ui-exempt type="button" class="chat-thread-chip" aria-expanded=${threadOpen} title="Open the thread"
    data-waits=${threadStatus(state).kind === 'you' ? 'you' : null} onClick=${() => onThread(post.id)}>
    <span class="chat-thread-count"><${PostSign} name="thread" />${!replies && state !== post.state ? 'Thread' : !replies && waitsForYou(state) ? 'Answer' : html`${replies || ''}<span class="chat-unseen">${replies ? '' : '0'} ${replies === 1 ? 'reply' : 'replies'}</span>`}</span> <${ForYouCount} count=${named} text=${text} /><${QuietNews} count=${news?.[post.id]?.quiet} />${state === post.state && threadStatus(state).kind !== 'open' && html`<${ThreadStatus} thread=${state} />`}${post.state.start?.state === 'failed' && post.state.start.id !== post.task_for?.id && html`<span class="ui-tag chat-start-failed">${post.state.start.name} couldn't be started</span>`}
  </button>`;
  const prs = onThread && !post.thread && html`<${PRMarks} post=${post} onMore=${() => onThread(post.id)} />`;
  return html`${!onThread && html`<${CopyHead} post=${post} />`}<article class=${`chat-post${follows ? ' chat-post-follows' : ''}${ofFold ? ' chat-post-of-fold' : ''}${muted ? ' chat-post-muted' : ''}${threadOpen ? ' chat-post-open' : ''}${found ? ' chat-post-found' : ''}${post.sending ? ' chat-post-sending' : ''}${onThread && !threadOpen && (post.state || !post.deleted_at) ? ' chat-post-opens' : ''}`} data-post=${post.id}
    aria-label=${`${authorName(post)}, ${clockTime(post.created_at)}`}>
    ${!onThread && html`<${CopyBox} post=${post} name=${authorName(post)} />`}
    ${follows ? html`${time}<${FoldArrow} short=${short} />` : html`<${Avatar} post=${by} click /><${NewestMark} post=${post} />`}
    <div class="chat-post-main">
      ${!follows && html`<div class="chat-post-head"><strong class="chat-author" ...${nameCard(by.author, authorName(by))}>${authorName(by)}</strong> <${OperatorMark} id=${by.author} /><${Signs} id=${by.author} /><${StatusSign} id=${by.author} /><${StatusDot} id=${by.author} /><${ModelName} id=${by.author} /> ${time}<${FoldArrow} short=${short} />${about}${muted && html`<${MutedState} text=${muted} onFold=${line.turn && (() => line.turn(true))} />`}</div>`}
      ${!onThread && html`<${ReplyLine} post=${post} />`}
      ${!post.deleted_at && html`<${TaskFor} start=${post.task_for} />`}
      ${settled && !editing ? html`${post.state?.name && html`<div class="chat-post-title">${post.state.name}</div>`}<${Settled} post=${post} text=${settled} />`
        : post.deleted_at ? html`<p class="chat-deleted">This post was deleted.</p>` : editing && writing ? html`<${EditPost} post=${post} writing=${writing} how=${editing} onClose=${() => setEditing(null)} />`
        : html`${post.state?.name && html`<div class="chat-post-title">${post.state.name}</div>`}${post.title && html`<div class="chat-post-title">${post.title}</div>`}${post.body && html`<div ref=${short.box}><${PostText} post=${post} cut=${short.cut} /></div>${!short.folded && html`<${RefPreviews} post=${post} />`}`}${!coversFiles(post.body) && html`<${PostFiles} post=${post} names=${short.folded} />`}<${PostLinks} post=${post} /><${FoundAnswer} post=${post} />`}
      ${post.choices && !post.deleted_at && !(settled && !editing) && html`<${Choices} post=${post} picks=${writing?.picks} onWords=${() => { if (onThread && !threadOpen) onThread(post.id); }} />`}
      ${post.question && !post.choices && !settled && !post.deleted_at && html`<${Ended} post=${post} picks=${writing?.picks} bare />`}
      ${!post.deleted_at && postNotes(post) && html`<div class="chat-post-notes">${postNotes(post)}</div>`}
      ${post.edited_at && !post.deleted_at && html`<span class="chat-edited" title=${new Date(post.edited_at).toLocaleString()}>edited</span>`}
      ${writing?.last?.post === post.id && !post.deleted_at && html`<small class="chat-last">${writing.last.state}</small>`}
      ${post.copied && onThread && html`<small class="chat-copied">${copiedText(post)}</small>`}
      <${Continued} post=${post} actions=${onThread ? null : writing?.actions} />
      ${!post.thread && html`<${TaskLines} post=${post} actions=${writing?.actions} full=${!onThread} prs=${prs} />`}
      ${!post.state?.tasks?.length && prs}
      ${!root && html`<${Proposed} thread=${post.state} id=${post.id} actions=${writing?.actions} />`}
      ${!post.deleted_at && html`<${Reactions} post=${post} reactions=${reactions} />`}
      ${writing?.absent && !post.deleted_at && html`<${AbsentOffer} post=${post} absent=${writing.absent} />`}
      ${writing?.offline && !post.deleted_at && html`<${StartOffer} post=${post} offline=${writing.offline} /><${MuteLine} post=${post} offline=${writing.offline} />`}
      <div class="chat-post-foot">
        ${post.sending && html`<${Sending} sending=${post.sending} />`}
        ${onThread && post.state?.done && html`<${FoldButton} post=${post} />`}
        ${!post.deleted_at && !editing && buttons.length > 0 && html`<div class="chat-post-tools">
          ${buttons.map(({ key, sign, run, bar }) => html`<${Button} key=${key} size="sm" class=${bar.class} aria-label=${bar.words} title=${bar.title || bar.words} onMouseDown=${key === 'reply' ? (event) => event.preventDefault() : null} onClick=${(event) => run(event.currentTarget)}><${PostSign} name=${sign} /><//>`)}
        </div>`}
      </div>
    </div>
  </article>${!onThread && html`<${CopyEnd} post=${post} />`}`;
}

function Notices({ posts, onThread, writing, reactions, news, found }) {
  const [open, setOpen] = useState(() => posts.some((post) => post.id === found));
  return html`<div class="chat-notices" data-post=${posts[0].id}>
    <button data-ui-exempt type="button" class="chat-notices-toggle" aria-expanded=${open} onClick=${() => setOpen(!open)}>
      ⏱ ${posts.length} automatic ${posts.length === 1 ? 'notice' : 'notices'} · ${noticeSources(posts)}</button>
    ${open && posts.map((post) => html`<${PostRow} key=${post.id} post=${post} onThread=${onThread} writing=${writing} reactions=${reactions} news=${news} found=${post.id === found} />`)}
  </div>`;
}

// A row is drawn again only when something that it shows changed: a snapshot comes every
// two seconds, and there can be thousands of rows. What the agents do reaches the dots
// past this, by their context.
const same = (a, b, keys) => keys.every((key) => a[key] === b[key]);
const newsOf = (news, id) => { const { named, quiet } = news?.[id] || {}; return `${named || 0} ${quiet || 0}`; };
const lastOf = (writing, id) => (writing?.last?.post === id ? writing.last.state : '');
class KeptPost extends Component {
  shouldComponentUpdate(next) {
    const { post, news, last } = this.props;
    return !same(this.props, next, ['post', 'follows', 'muted', 'onThread', 'threadOpen', 'writing', 'reactions', 'found'])
      || newsOf(news, post.id) !== newsOf(next.news, post.id) || last !== next.last;
  }
  render(props) { return html`<${PostRow} ...${props} />`; }
}
class KeptNotices extends Component {
  shouldComponentUpdate(next) {
    const { posts, news } = this.props;
    return !same(this.props, next, ['onThread', 'writing', 'reactions', 'found', 'last']) || posts.length !== next.posts.length
      || posts.some((post, at) => post !== next.posts[at] || newsOf(news, post.id) !== newsOf(next.news, post.id));
  }
  render(props) { return html`<${Notices} ...${props} />`; }
}

const NONE = [];

// localDay is a time's day here, as a date field has it.
const localDay = (iso) => { const at = new Date(iso); return [at.getFullYear(), at.getMonth() + 1, at.getDate()].map((part) => String(part).padStart(2, '0')).join('-'); };

// A year that is being typed is 0002 first.
const FIRST_DAY = '2000-01-01';

// DayPicker says which day one is at, and opens the browser's calendar for another.
function DayPicker({ day, onPick }) {
  const field = useRef(null);
  const open = () => { try { field.current.showPicker(); } catch { field.current.focus(); } };
  return html`<span class="chat-day-picker"><${Button} size="sm" title="Go to another day" onClick=${open}>${dayLabel(`${day}T12:00:00`)} ▾<//>
    <input ref=${field} type="date" name="chat-day" tabindex="-1" aria-label="Go to a day" value=${day} min=${FIRST_DAY} max=${localDay(new Date())}
      onChange=${(event) => { if (event.currentTarget.value >= FIRST_DAY) onPick(event.currentTarget.value); }} /></span>`;
}

// useSteady gives the rows one onThread and one writing for as long as there is one,
// which always lead to those of the last drawing.
function useSteady(onThread, writing) {
  const now = useRef({});
  now.current = { onThread, writing };
  const steady = useMemo(() => ({
    onThread: (id) => now.current.onThread?.(id),
    writing: Object.defineProperties({}, Object.fromEntries(['people', 'actions', 'picks', 'absent', 'offline', 'last', 'phone', 'reactions']
      .map((key) => [key, { enumerable: true, get: () => now.current.writing?.[key] }]))),
  }), []);
  return { onThread: onThread && steady.onThread, writing: writing && steady.writing };
}

// How much room what lies over the posts takes at the top.
const OVER = 44;

// rowAt is the first row that reaches under the top of the view, and whether a line
// with a day is right there. The rows stand in order, so that few of them have to be
// measured.
const contentOf = (box) => box.querySelector('.chat-scroll-content');
function rowAt(box, edge) {
  const rows = contentOf(box).children;
  let from = 0;
  for (let to = rows.length; from < to;) {
    const middle = (from + to) >> 1;
    if (rows[middle].getBoundingClientRect().bottom > edge) to = middle; else from = middle + 1;
  }
  const within = (row, what) => (row.matches(what) ? row : row.querySelector(what));
  let row = null;
  let dayLine = false;
  for (let at = from; at < rows.length; at += 1) {
    const under = rows[at].getBoundingClientRect().top < edge + OVER;
    if (row && !under) break;
    row ||= within(rows[at], '[data-post]');
    const line = under && within(rows[at], '.chat-day')?.getBoundingClientRect();
    dayLine ||= !!line && line.bottom > edge && line.top < edge + OVER;
  }
  return { row, dayLine };
}
const rowsOf = (box, id) => {
  const rows = contentOf(box).querySelectorAll(`[data-post=${JSON.stringify(id)}]`);
  return rows.length ? rows : box.querySelectorAll(`[data-posts~=${JSON.stringify(id)}]`); // in a run of done ones
};

const isInView = (box, id) => {
  const row = box?.clientHeight && box.querySelector(`article[data-post=${JSON.stringify(id)}]`)?.getBoundingClientRect();
  const view = row && box.getBoundingClientRect();
  return !!row && row.bottom > view.top && row.top < view.bottom;
};
// useOpening is { inView, done } of the thread that is open: whether its post was in view in
// the channel as it was opened, and whether the channel has gone to it. It is for what draws
// both, as the channel gets narrower before its list is drawn.
export function useOpening(thread) {
  const its = useRef({ thread: '' });
  if (its.current.thread !== thread) its.current = { thread, inView: !!thread && isInView(globalThis.document.querySelector('.chat-channel-pane .chat-scroll'), thread), done: false };
  return its.current;
}

// Within this many pixels of the end counts as reading along.
const AT_END = 40;
// How near the top older posts are fetched.
const NEAR_TOP = 300;
// How far under the top the line "New" is put: the post before it still shows.
const LINE_BELOW_TOP = 60;
// The post that a hit opened is put a third of the view down.
const POST_BELOW_TOP = 3;
// How far under the top the first post of a day is put: the line with the day shows.
const DAY_BELOW_TOP = 40;
// How many pages are fetched to fill the view. Folded notices take little room,
// and there can be many: the button gets the rest.
const FILL_PAGES = 5;

// Anchor is what a thread is about, while its first post is out of view.
function Anchor({ post, shown, domRef, onClick }) {
  const { name, text, more } = useMemo(() => postShort(post), [post]);
  return html`<button data-ui-exempt type="button" ref=${domRef} class="chat-anchor" data-post=${post.id} data-shown=${shown ? '' : null} title="To the first post" onClick=${onClick}>
    <span class="chat-anchor-head"><strong>${authorName(post)}</strong> <time datetime=${post.created_at}>${clockTime(post.created_at)}</time>${more && html` <small>${more}</small>`}</span>
    ${(name || text) && html`<span class="chat-anchor-text">${name && html`<strong>${name}</strong>${'\n'}`}<${ChannelNames} text=${asYou(text, post.mentions)} channels=${post.channels} row /></span>`}
  </button>`;
}

// PostList scrolls, and keeps its place: reading along, it follows new posts;
// anywhere else the post at the top of the view stays where it is, whatever is
// added above or below it or changes height. `since` is the day that is said
// already, by the first post above the replies. endRef receives what goes to the
// end, for the field below, and upRef what the arrow up does in it (changeLast). A line marks what is new (fresh, see
// firstNew), and a button goes to it while it is further up; with fromNew the list
// begins there. focus is a post, { post }, that it begins at instead and marks; the
// feed can then be a window that ends before the newest post, and grows at the bottom.
// here() says whether somebody is at the page: else a line in view was not seen.
// openPost is the first post of openThread: it shows although a filter hides it, and is
// scrolled to when it is out of view. opening (useOpening) outlives the list, which
// begins anew with another filter. sending are posts that are not there yet (sendingIn).
// places are the threads with news (threadPlaces), jump leads to them, and marks shows them on
// the scroll bar. of is the channel or thread that it is of, for what is folded there, and reading
// the pane's useReading.
export function PostList({ query = '', matches = null, onMatch = null, of = '', reading: given = null, feed, label, since = '', before = null, empty = null, onThread = null, openThread = '', openPost = null, opening = null, writing = null, reactions = undefined, endRef = null, upRef = null, fresh = null, fromNew = false, news = null, focus = null, here = () => true, anchor = null, sending = NONE, places = NONE, jump = null, marks = false }) {
  const { posts, older, loadingOlder, phase, newer: windowed } = feed.view.value;
  const open = openPost?.id === openThread ? openPost : null;
  const shown = useMemo(() => matches ?? [...withOpen(posts, open, { older, newer: windowed }), ...(windowed ? [] : sending)], [matches, posts, open, older, windowed, sending]);
  const isThere = !!openThread && shown.some(({ id }) => id === openThread);
  const boxRef = useRef(null);
  const place = useRef({ atEnd: true, id: '', top: 0, at: 0 });
  // The thread's first post in short, over the answers once it is scrolled away. It is
  // always there, unseen, so that its height is known before it shows.
  const anchorRef = useRef(null);
  const [anchored, setAnchored] = useState(false);
  const under = () => anchorRef.current?.offsetHeight || 0;
  const [newer, setNewer] = useState(false);
  const [day, setDay] = useState(''); // where one is, when it is scrolled up
  const lastSeq = posts.at(-1)?.seq || 0;
  const seen = useRef(0);
  const filled = useRef(0);
  // The first new post can be on a page that is not loaded yet.
  const hidden = !!fresh && fresh.upTo > fresh.after && older && posts[0]?.seq > fresh.after;
  const firstId = hidden ? '' : firstNew(posts, fresh)?.id || '';
  const short = useContext(ShortContext);
  // One that something leads to is seen whole, done or folded.
  const showFolded = (id) => { const post = feed.view.peek().posts.find((one) => one.id === id); if (post?.folded) openFold([post]); };
  const reveal = (id) => { unfold(id); showFolded(id); short?.show(id); };
  // The line of a fold says itself that what is behind it is new.
  const revealNew = (id) => { unfold(id); short?.show(id); };
  useLayoutEffect(() => revealNew(firstId), [firstId]);
  // A link or a hit leads to a post behind such a line.
  const focusIsThere = !!focus && posts.some(({ id }) => id === focus.post);
  useLayoutEffect(() => { if (focusIsThere) showFolded(focus.post); }, [focus, focusIsThere]);
  const own = useReading();
  const reading = given || own;
  noteReadTo(reading, { fresh, posts, windowed });
  const filter = useContext(FilterContext);
  const words = !!(filter?.words ?? readFilter(filter?.item).q) && !!onThread;
  const direct = isDirect(feed.view.value.channel);
  const went = useRef(null);
  const alone = (anchor?.state?.replies || 0) <= 1;
  const inPlace = useMemo(() => ({ goTo: (to) => went.current(to), root: anchor?.id || '', alone, place: of, direct, reading, readTo: reading.readTo, words, newest: () => newestOf(feed) }), [of, direct, reading, reading.readTo, words, feed, anchor?.id, alone]);
  const [lineAbove, setLineAbove] = useState(false);
  const lineSeen = useRef(false);
  const goingToLine = useRef(false);
  const asking = useRef(false);
  const begun = useRef(!fromNew || !!focus);
  // The post that a hit opened stays in its place in the same way.
  const atPost = useRef(focus?.post || '');
  const [lit, setLit] = useState(''); // the thread that was gone to
  const atDay = useRef(false); // it is the first post of a day that was picked
  const wasWindowed = useRef(false);
  // The list began at the line, and stays there until somebody scrolls: texts and
  // pictures that come after would push it out of view.
  const atLine = useRef(false);

  // It takes the place of the post's own end, and of nothing below that. It is in the box, so
  // that a wheel or a finger on it scrolls.
  const isAway = () => {
    const box = boxRef.current;
    const first = anchor && box?.clientHeight && box.querySelector('.chat-first .chat-post');
    return !!first && box.scrollTop > 0 && first.getBoundingClientRect().bottom - box.getBoundingClientRect().top <= under();
  };
  const noteAnchor = () => {
    const away = isAway();
    setAnchored(away);
    // What gets the focus is not hidden under it.
    if (boxRef.current) boxRef.current.style.scrollPaddingTop = away ? `${under()}px` : '';
  };
  const toFirst = () => {
    stopGoing();
    boxRef.current.focus({ preventScroll: true });
    boxRef.current.scrollTop = 0;
    note();
  };
  const lineOf = () => boxRef.current?.querySelector('.chat-new-line');
  const noteLine = () => {
    const line = lineOf();
    if (!line) setLineAbove(false);
    if (!line || !boxRef.current.clientHeight) return;
    const inView = line.getBoundingClientRect().top >= boxRef.current.getBoundingClientRect().top + (isAway() ? under() : 0);
    if (inView && here()) lineSeen.current = true;
    setLineAbove(!inView && !lineSeen.current);
  };
  const scrollToLine = (line) => {
    const box = boxRef.current;
    box.scrollTop += line.getBoundingClientRect().top - box.getBoundingClientRect().top - LINE_BELOW_TOP - under();
  };
  // askForLine asks once. When it fails, or the line is not there after it, that ends
  // it: the line is not jumped to at some later time.
  const askForLine = async () => {
    asking.current = true;
    await feed.openAt(fresh.after + 1);
    asking.current = false;
    const { error, older: more, posts: [first] } = feed.view.peek();
    if (error || (more && first?.seq > fresh.after)) goingToLine.current = false;
    else if (goingToLine.current && lineOf()) toLine();
  };
  // toLine goes to the line, and has the posts around it fetched when they are not there.
  const toLine = () => {
    const line = lineOf();
    if (line && begun.current === 'going') { begun.current = true; atLine.current = true; }
    if (asking.current) return;
    if (line) revealNew(firstNew(feed.view.peek().posts, fresh)?.id);
    goingToLine.current = !line && hidden && !feed.view.peek().error;
    if (goingToLine.current) void askForLine();
    if (!line) return;
    scrollToLine(line);
    note();
  };
  // tall is how high the list was when its place was last noted or put right.
  const tall = useRef(0);
  const note = () => {
    const box = boxRef.current;
    if (!box) return;
    tall.current = box.clientHeight;
    if (spared.current && !folding.current) spare(box.scrollTop <= 0 ? 0 : Math.max(0, spared.current - Math.max(0, box.scrollHeight - box.scrollTop - box.clientHeight)));
    // At the end until it is scrolled up: a picture that arrives before the event of
    // the last scroll makes room below, which nobody scrolled away from.
    const atEnd = !feed.view.peek().newer && !atPost.current && !spared.current
      && (box.scrollHeight - box.scrollTop - box.clientHeight <= AT_END || (place.current.atEnd && box.scrollTop >= place.current.at));
    const edge = box.getBoundingClientRect().top;
    const { row: first, dayLine } = rowAt(box, edge + (isAway() ? under() : 0));
    place.current = { atEnd, id: first?.dataset.post || '', top: first ? first.getBoundingClientRect().top - edge : 0, at: box.scrollTop };
    if (atEnd || spared.current) setNewer(false);
    // The post above a thread's answers says its time itself, and the day would lie on it.
    const { posts: all } = feed.view.peek();
    const its = !atEnd && !spared.current && !dayLine && first && !first.closest('.chat-first') && ([...all, open].find((post) => post?.id === first.dataset.post) || all[0]);
    setDay(its ? localDay(its.created_at) : '');
    noteLine();
    noteAnchor();
  };
  // spare is room under the last post. Folding one near the end leaves less below it than the view
  // needs, and it would move down from under the pointer. It goes as the list is scrolled up (note),
  // or as new posts fill it, and until then the list is not at its end: that post keeps its place.
  const spared = useRef(0);
  const spare = (px) => {
    if (px === spared.current) return;
    spared.current = px;
    contentOf(boxRef.current).style.paddingBottom = px ? `${px + 14}px` : '';
  };
  // unfilled is how much of the view the posts leave empty: that room gives nothing to scroll yet.
  const unfilled = (box) => Math.max(0, box.clientHeight - box.scrollTop - (contentOf(box).getBoundingClientRect().bottom - box.getBoundingClientRect().top));
  const keep = () => {
    const box = boxRef.current;
    if (!box || matches) return;
    const post = atPost.current && [...rowsOf(box, atPost.current)].at(-1);
    if (post) {
      box.scrollTop += post.getBoundingClientRect().top - box.getBoundingClientRect().top - (atDay.current ? DAY_BELOW_TOP + under() : Math.max(under() + 8, box.clientHeight / POST_BELOW_TOP));
      note();
      return;
    }
    const line = atLine.current && lineOf();
    if (line) { scrollToLine(line); return; }
    const { atEnd, id, top } = place.current;
    if (atEnd) { spare(0); box.scrollTop = box.scrollHeight; place.current.at = box.scrollTop; return; }
    const row = id && rowsOf(box, id)[0];
    if (!row) return;
    const held = folding.current || spared.current > 0;
    if (held) spare(0);
    // One that was folded can be too short now to reach into the view from there.
    const off = () => { const its = row.getBoundingClientRect(); return its.top - box.getBoundingClientRect().top - (top + its.height > 0 ? top : OVER); };
    box.scrollTop += off();
    const lacks = held ? off() : 0;
    if (lacks > 1) { spare(lacks + unfilled(box)); box.scrollTop += off(); } else if (held && !folding.current) note();
  };
  const folding = useRef(false);
  const stopGoing = () => { folding.current = false; goingToLine.current = false; atLine.current = false; atPost.current = ''; };
  // elsewhere: somebody goes to another place than the thread that is being fetched (goTo).
  const goes = useRef(0);
  const elsewhere = () => { goes.current += 1; stopGoing(); };
  const toEnd = async () => {
    elsewhere();
    if (feed.view.peek().newer || feed.moving?.()) await feed.toNewest();
    place.current = { atEnd: true, id: '', top: 0, at: 0 };
    setNewer(false);
    keep();
  };
  // toDay goes to the first post of a day, or after it when that day has none.
  const toDay = async (picked) => {
    elsewhere();
    try {
      const id = await feed.openSince(new Date(`${picked}T00:00:00`).toISOString());
      if (id === null) return;
      if (!id) { await toEnd(); return; }
      filled.current = 0;
      reveal(id);
      atPost.current = id;
      atDay.current = true;
      place.current.atEnd = false;
      keep();
    } catch (error) { shellToast(`That day could not be opened: ${error.message}`, true); }
  };
  // The line can be here while other posts are on their way: then it is asked for after them.
  const toNew = () => {
    goes.current += 1;
    // Pressed again while it is asked for: the press stopped the way there, as any other in the list.
    if (asking.current) { goingToLine.current = true; return; }
    if (!feed.moving?.()) { toLine(); return; }
    stopGoing();
    goingToLine.current = true;
    void askForLine();
  };
  // goTo scrolls to a thread's post, which it has fetched when it isn't loaded, and lights it
  // up. One that is loaded is asked for too while other posts are on their way.
  // hidden is what to do about one that a filter hides.
  const goTo = async ({ id, seq, at }, hidden = null) => {
    elsewhere();
    const mine = goes.current;
    if (at !== 'here' || feed.moving?.()) {
      await feed.openAt(seq);
      if (mine !== goes.current || !boxRef.current) return;
      const { error, posts: now } = feed.view.peek();
      if (error) return; // the pane says it
      if (hidden && !now.some((post) => post.id === id)) { hidden(); return; }
      if (!now.some((post) => post.id === id)) { shellToast(`That ${onThread ? 'thread' : 'post'} is not there any more.`, true); return; }
      filled.current = 0;
    }
    begun.current = true;
    reveal(id);
    if (jump) jump.at.value = id;
    setLit(id);
    atPost.current = id;
    atDay.current = false;
    place.current.atEnd = false;
    keep();
    // Once more when it is lit already.
    for (const animation of rowsOf(boxRef.current, id)[0]?.getAnimations?.() || []) animation.currentTime = 0;
  };
  went.current = ({ id, seq }) => (id === anchor?.id ? toFirst() : void goTo({ id, seq, at: shown.some((one) => one.id === id) ? 'here' : '' }));
  const sideOf = ({ id, at }) => {
    if (at !== 'here') return at === 'older' ? -1 : 1;
    const row = rowsOf(boxRef.current, id)[0]?.getBoundingClientRect();
    const view = boxRef.current.getBoundingClientRect();
    if (!row) return 0;
    return row.bottom <= view.top ? -1 : row.top >= view.bottom ? 1 : 0;
  };
  const placeOpen = useMemo(() => (marks && openThread ? openPlace(openPost?.id === openThread ? openPost : null, { posts: shown, older, newer: windowed, filter: feed.view.peek().filter }) : null), [marks, openThread, openPost?.id, openPost?.seq, shown, older, windowed]);
  const onBar = useMemo(() => (placeOpen ? [...places, placeOpen] : places), [places, placeOpen]);
  if (jump) {
    jump.list.show = (post) => {
      const { id, seq } = post;
      if (!boxRef.current?.clientHeight) return false;
      void goTo({ id, seq, at: shown.some((one) => one.id === id) ? 'here' : '' }, feed.view.peek().filter && jump.showAll ? () => { jump.wanted = post; jump.list.show = null; jump.showAll(); } : null);
      return true;
    };
  }
  if (jump) jump.list.go = (way) => { if (boxRef.current && places.length) void goTo(nextPlace(places, way, { at: jump.at.peek(), sideOf })); };
  // Wait for the full list to be back before positioning a selected reply.
  const selected = useRef(null);
  useLayoutEffect(() => {
    if (matches) {
      stopGoing();
      boxRef.current.scrollTop = 0;
    } else if (selected.current) {
      const post = selected.current;
      selected.current = null;
      went.current(post);
    } else {
      keep();
    }
  }, [query]);
  const choose = (event) => {
    if (event.target.closest('a,button,input,textarea,[contenteditable],[role="button"]') || globalThis.getSelection?.()?.type === 'Range') return;
    const id = event.target.closest('[data-post]')?.dataset.post;
    if (!id) return;
    selected.current = id === anchor?.id ? anchor : matches.find((post) => post.id === id);
    if (selected.current) onMatch();
  };
  if (endRef) endRef.current = toEnd;
  // changeLast lets the operator change their newest post of those that are loaded, and says
  // whether there is one. In a thread its first post is the last to be asked, once all answers
  // are there. An answer that was picked and is not sent yet is taken back instead. sent is what
  // was posted from the field last: until it is loaded, another would be taken for the last.
  const changeLast = (sent = null) => {
    const { posts: now, older: more, newer: ends } = feed.view.peek();
    if (!writing || ends || (sent && (now.at(-1)?.seq || 0) < sent.seq)) return false;
    const waits = sending.findLast((post) => post.sending.state === 'waits');
    if (waits) { waits.sending.undo(); return true; }
    const last = now.findLast(canEdit) || (anchor && !more && canEdit(anchor) ? anchor : null);
    if (!last) return false;
    if (writing.edit) { writing.edit(last); return true; }
    elsewhere();
    const unfolded = !!onThread && isLine(last);
    if (unfolded) unfold(last.id);
    showFolded(last.id);
    asked.value = { id: last.id, pane: onThread ? 'channel' : 'thread', up: true, unfolded };
    return true;
  };
  if (upRef) upRef.current = changeLast;
  // A post that is folded or unfolded stays where it is, also at the end of the list.
  const onFold = (event) => {
    const row = event.target.closest('.chat-folded-line, .chat-fold, .chat-short, .chat-post-mute')?.closest('[data-post]');
    if (!row) return;
    place.current = { ...place.current, atEnd: false, id: row.dataset.post, top: row.getBoundingClientRect().top - boxRef.current.getBoundingClientRect().top };
    folding.current = true;
  };
  const onScroll = () => {
    if (matches || !boxRef.current) return; // the event of a list that has gone since
    // What gets shorter can scroll the list by itself, before keep puts it right. So can a
    // field below that grows, at the end: nobody scrolled then.
    if (place.current.atEnd && tall.current && tall.current !== boxRef.current.clientHeight) { tall.current = boxRef.current.clientHeight; keep(); }
    else if (!folding.current) note();
    const { scrollTop, scrollHeight, clientHeight } = boxRef.current;
    if (scrollTop < NEAR_TOP) void feed.loadOlder();
    if (scrollHeight - scrollTop - clientHeight < NEAR_TOP) void feed.loadNewer();
  };

  useLayoutEffect(() => {
    keep();
    if (lastSeq > seen.current && seen.current && !place.current.atEnd && !spared.current && !wasWindowed.current) setNewer(true);
    seen.current = lastSeq;
    wasWindowed.current = windowed;
  }, [shown]);
  useLayoutEffect(() => { lineSeen.current = false; goingToLine.current = false; setLineAbove(false); }, [fresh]);
  useLayoutEffect(() => {
    const begin = !begun.current && !!fresh;
    if (begin) begun.current = 'going';
    if (matches) return;
    if (goingToLine.current || begin) toLine();
    else noteLine();
  }, [posts, fresh]);
  useLayoutEffect(() => (onThread ? openRunFor(openThread) : undefined), [openThread]);
  const toLineShows = hidden || lineAbove;
  // Text is laid out and pictures arrive after the row is there.
  useLayoutEffect(() => {
    const box = boxRef.current;
    if (matches || !box || !globalThis.ResizeObserver) return undefined;
    const observer = new globalThis.ResizeObserver(() => { tall.current = box.clientHeight; keep(); noteAnchor(); if (folding.current) { folding.current = false; note(); } });
    observer.observe(box);
    observer.observe(contentOf(box));
    return () => observer.disconnect();
  }, [!!matches]);
  // A page that does not fill the view cannot be scrolled for more.
  useLayoutEffect(() => {
    const box = boxRef.current;
    if (matches || (!older && !windowed) || loadingOlder || filled.current >= FILL_PAGES || !box?.clientHeight || box.scrollHeight > box.clientHeight) return;
    filled.current += 1;
    void (windowed ? feed.loadNewer() : feed.loadOlder());
  }, [posts, phase]);

  const steady = useSteady(onThread, writing);
  const marked = hidden ? null : fresh;
  const found = lit || focus?.post;
  const mutes = useContext(MutesContext);
  const groupByAuthor = !onThread || direct;
  const lines = useMemo(() => timeline(shown, { since, fresh: marked, groupByAuthor }), [shown, since, marked, groupByAuthor, new Date().toDateString()]);
  const items = useMemo(() => (onThread ? withMutes(lines, mutes) : lines), [lines, mutes, !onThread]);
  // In a channel only: a thread's answers are not done by themselves.
  // Under a filter posts can follow each other here that do not in the channel: each has its line.
  const filtered = !!filter?.item;
  const newest = useNewest(items, anchor, (post) => post.source === 'spawn' || (onThread ? isLine(post) : isFolded(post)));
  // Whoever ticks posts to copy sees them all.
  const rows = matches ? items : onThread ? (filtered ? items : foldRuns(items, { found })) : copyingIn.value === anchor?.id ? items : foldCopied(items);
  // Opened from elsewhere, or behind a filter: a thread's post is out of view then. This is
  // for the opening only: when a page with it is loaded later, somebody is reading there.
  // In a run it waits until that is open.
  const folded = rows.some((item) => item.kind === 'done' && !item.open && item.posts.some(({ id }) => id === openThread));
  useLayoutEffect(() => {
    if (!opening || opening.done || (openThread && !isThere && !open) || folded) return;
    opening.done = true;
    if (!isThere || !onThread || focus || !boxRef.current?.clientHeight) return;
    // The thread made the channel narrower: first all is where it was.
    keep();
    if (isInView(boxRef.current, openThread) || (place.current.atEnd && opening.inView)) return;
    stopGoing(); // a thread that is being fetched (goTo) is still gone to
    begun.current = true;
    atPost.current = openThread;
    atDay.current = false;
    place.current.atEnd = false;
    keep();
  }, [opening, isThere, !!open, folded]);

  // What lies over the posts is in the box too, but for the marks: a finger that begins on a
  // button scrolls what is under it only from in there.
  return html`<${PlaceContext.Provider} value=${inPlace}><${NewestContext.Provider} value=${newest}><div class="chat-scroll-wrap">
    <div key="posts" class="chat-scroll" ref=${boxRef} onScroll=${onScroll} onWheel=${stopGoing} onTouchMove=${stopGoing} onPointerDown=${stopGoing} onClickCapture=${matches ? choose : onFold} onKeyDown=${stopGoing} tabindex="0" role="log" aria-label=${label}>
      ${anchor && !matches && html`<div key="anchor" class="chat-anchor-at"><${Anchor} post=${anchor} shown=${anchored} domRef=${anchorRef} onClick=${toFirst} /></div>`}
      ${!matches && (toLineShows || !!day) && html`<div key="over" class="chat-over-at" aria-live="off"><div class="chat-over" style=${anchored ? `top:${under() + 8}px` : null}>${!!day && html`<${DayPicker} day=${day} onPick=${toDay} />`}
        ${toLineShows && html`<${Button} variant="primary" size="sm" class="chat-to-new" onClick=${toNew}>↑ To the first new post<//>`}</div></div>`}
      <div key="content" class=${matches ? "chat-scroll-content chat-filtered-thread" : "chat-scroll-content"}>
        ${before}
        ${older && !matches && html`<div class="chat-older">${loadingOlder ? 'Loading older posts…'
          : html`<${Button} size="sm" onClick=${() => feed.loadOlder()}>Older posts<//>`}</div>`}
        ${phase === 'ready' && !shown.length && empty}
        ${rows.map((item) => {
          if (item.kind === 'done') return html`<${DoneRun} key=${item.key} posts=${item.posts} open=${item.open} news=${news} />`;
          if (item.kind === 'fold') return html`<${CopyFold} key=${item.key} posts=${item.posts} open=${item.open} fresh=${item.fresh} actions=${writing?.actions} />`;
          if (item.kind === 'day') return html`<div class="chat-day" key=${item.key} role="separator"><span>${item.label}</span></div>`;
          if (item.kind === 'new') return html`<div class="chat-day chat-new-line" key="new" role="separator"><span>New</span></div>`;
          if (item.kind === 'notices') return html`<${KeptNotices} key=${item.key} posts=${item.posts} onThread=${steady.onThread} writing=${steady.writing} reactions=${reactions} last=${item.posts.map((post) => lastOf(writing, post.id)).join('')} news=${news} found=${found} />`;
          return html`<${KeptPost} key=${item.key} post=${item.post} follows=${item.follows} muted=${item.muted || ''} ofFold=${!!item.ofFold} onThread=${steady.onThread} threadOpen=${item.post.id === openThread} writing=${item.post.sending ? null : steady.writing} reactions=${item.post.sending ? null : reactions} last=${lastOf(writing, item.post.id)} news=${news} found=${item.post.id === found} />`;
        })}
      </div>
      ${!matches && (windowed || newer) && html`<div key="newer" class="chat-newer-at" aria-live="off"><${Button} variant=${windowed ? '' : 'primary'} size="sm" class="chat-newer" onClick=${toEnd}>${windowed ? '↓ To the newest' : '↓ New posts'}<//></div>`}
    </div>
    ${marks && onBar.length > 0 && html`<${Marks} key="marks" boxRef=${boxRef} places=${onBar} posts=${posts} rowsOf=${rowsOf} onGo=${(at) => goTo(at)} onScroll=${stopGoing} />`}
  </div><//><//>`;
}
