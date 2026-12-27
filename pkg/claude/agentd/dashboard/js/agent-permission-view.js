// The permission editor as it opens on one agent: what the agent may do in the
// end and where each permission comes from, and from there one to add or deny.
// The dialog around it (message-access-dialog-island.js) keeps the draft and
// saves it, as for the other editors.
import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { Tabs } from './ui-tabs.js';
import { FilterCombobox } from './filter-combobox.js';
import { rowsByArea } from './message-access-dialog-model.js';
import {
  addableItems, inPermissionView, names, permissionSummary, scopeText, scopeWords, shortDescription, sourceName, sourcesOf,
} from './agent-permission-model.js';

const html = htm.bind(h);

// How long typing in a scope rests before the daemon is asked again.
const ASK_AFTER_MS = 150;

// useDraftSources asks the daemon where each permission comes from, with the
// draft as if it were saved. answer is the last one it gave, failed why there is
// none for what the draft is now. Without a first answer (an older daemon, or one
// that is away for a moment) it isn't asked again: the list that the dialog shows
// then stays, with the draft in it.
export function useDraftSources(ask, draft, also = '') {
  const [answer, setAnswer] = useState(null);
  const [failed, setFailed] = useState('');
  const [gone, setGone] = useState(false);
  const key = JSON.stringify(draft);
  useEffect(() => {
    if (!ask || gone) return undefined;
    let live = true;
    const timer = setTimeout(async () => {
      try {
        const next = await ask(draft);
        if (!live) return;
        if (!next?.sources) throw new Error('no sources in the answer');
        setAnswer(next); setFailed('');
      } catch (cause) {
        if (!live) return;
        setFailed(cause?.message || String(cause));
        if (!answer) setGone(true);
      }
    }, answer ? ASK_AFTER_MS : 0);
    return () => { live = false; clearTimeout(timer); };
  }, [key, also, !!ask]);
  return { answer, failed };
}

const Tag = ({ kind = '', title, children }) => html`<span class=${`ui-tag perm-from${kind ? ` perm-from-${kind}` : ''}`} title=${title}>${children}</span>`;

const untilText = (until) => {
  const at = new Date(until);
  return Number.isFinite(at.getTime()) ? ` until ${at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}` : '';
};

const isOwn = (source) => source.source === 'override' && !source.slug;

// ownTag is what the agent itself has of a permission, from the draft: the
// daemon's answer comes a moment after the click. [kind, words], or null.
function ownTag(effect, before, changed) {
  if (!changed) return effect === 'deny' ? ['deny', 'denied here'] : effect === 'grant' ? ['own', 'its own'] : null;
  if (effect === 'deny') return ['deny', 'denied, not saved'];
  if (effect === 'grant') return ['new', before === 'grant' ? 'changed, not saved' : 'added, not saved'];
  return ['new', before === 'deny' ? 'allowed again, not saved' : 'removed, not saved'];
}

// Sources are the tags at a row: what gives the permission, and what is kept from
// counting, by what.
function Sources({ sources, answer, effect, before, changed, scopeInTag, letAdd }) {
  const { gives, held, unreadable, holder, deny } = sources;
  const says = (source) => sourceName(source, answer) + (source.source === 'sudo' ? untilText(source.until) : '');
  const list = names([...new Set(held.map(says))]);
  const words = (source) => (scopeInTag && source && scopeWords(source.scope) ? `: ${scopeWords(source.scope)}` : '');
  const own = ownTag(effect, before, changed);
  const mine = effect === 'grant' ? gives.find(isOwn) : null;
  const broken = unreadable.some(isOwn);
  const held1 = held.length === 1 ? 'gives' : 'give';
  return html`<div class="perm-from-list">
    ${own && !broken && html`<${Tag} kind=${own[0]} title=${scopeText(mine?.scope) || undefined}>${own[1]}${words(mine)}<//>`}
    ${deny && !isOwn(deny) && html`<${Tag} kind="deny">denied through ${deny.slug}<//>`}
    ${gives.filter((source) => !isOwn(source)).map((source, index) => html`<${Tag} key=${index} title=${scopeText(source.scope) || undefined}>${says(source)}${words(source)}<//>`)}
    ${unreadable.map((source, index) => html`<${Tag} key=${`u${index}`} kind="deny"
      title="This version of tclaude can't read the scope that is stored, so the grant gives nothing. Saving leaves it as it is.">${says(source)}: unreadable scope<//>`)}
    ${held.length > 0 && html`<span class="perm-from-held">${holder || !deny ? `in place of ${list}` : `${list} ${held1} it`}</span>`}
    ${held.length > 0 && holder && isOwn(holder) && effect === 'grant' && html`<${Button} size="sm" class="perm-let-add"
      title=${`Let this grant add to what ${list} ${held1}`} onClick=${letAdd}>Let it add<//>`}
  </div>`;
}

// RuleChoice is whether an own grant with a scope adds or holds the agent back.
function RuleChoice({ slug, rule, choose }) {
  const option = (value, label) => html`<label class="ui-check"><input type="radio" name=${`perm-rule-${slug}`} value=${value}
    checked=${rule === value} onChange=${() => choose(value)} /> ${label}</label>`;
  return html`<fieldset class="perm-rule"><legend>This grant</legend>
    ${option('adds', 'adds to what its groups and the defaults give')}
    ${option('instead', 'counts in place of that: the agent has no more than this')}</fieldset>`;
}

export function AgentPermissionView({
  rows, matches, filtering, facetsOn, answer, failed, busy, changes, effectOf, baselineOf, changed, setEffect, restore,
  scopeOf, ruleOf, setRule, storesRules, openRow, setOpenRow, filterBox, facets, activeSudo, drawer, clear,
}) {
  const [view, setView] = useState('may');
  const [adding, setAdding] = useState(false);
  const [more, setMore] = useState(false);
  const [added, setAdded] = useState('');
  // The row whose whole description shows.
  const [read, setRead] = useState('');
  const listRef = useRef(null);
  const known = new Set(rows.map((row) => row.slug));
  // A slug that a source names and this page's catalogue doesn't: shown, not edited.
  const all = [...rows, ...Object.keys(answer.sources).filter((slug) => !known.has(slug)).map((slug) => ({ slug, unknown: true }))];
  const states = new Map(all.map((row) => {
    const effect = effectOf(row.slug);
    return [row.slug, { effect, changed: changed(row.slug), sources: sourcesOf(answer, row.slug) }];
  }));
  const count = (effect) => rows.filter((row) => effectOf(row.slug) === effect).length;
  const { may, parts } = permissionSummary(answer);
  const denied = count('deny');
  const visible = rowsByArea(all.filter((row) => inPermissionView(view, states.get(row.slug)) && matches(row)));
  useEffect(() => {
    if (!added) return;
    const at = [...(listRef.current?.querySelectorAll('[data-slug]') || [])].find((row) => row.dataset.slug === added);
    at?.scrollIntoView?.({ block: 'nearest' });
  }, [added, view]);

  const add = (slug) => {
    if (!slug) return;
    setEffect(slug, 'grant');
    setAdding(false); setAdded(slug);
    if (view === 'denied') setView('may');
    if (rows.find((row) => row.slug === slug)?.scope_dims?.length) setOpenRow(slug);
  };
  const row = (item) => {
    const { slug } = item;
    const { effect, changed: isChanged, sources } = states.get(slug);
    const scopable = effect === 'grant' && !!item.scope_dims?.length;
    const editable = !item.unknown && effect === 'grant';
    const open = editable && openRow === slug;
    const text = item.description || item.descr || '';
    const scoped = sources.gives.filter((source) => scopeText(source.scope));
    const single = scoped.length === 1 && sources.gives.length === 1;
    const button = (label, act, extra = {}) => html`<${Button} size="sm" disabled=${busy} aria-label=${`${label.replace('…', '')} ${slug}`} ...${extra} onClick=${act}>${label}<//>`;
    return html`<div key=${slug} class=${`perm-may-row${open ? ' open' : ''}${slug === added ? ' added' : ''}`} data-slug=${slug}>
      <div class="perm-may-what"><span class=${`perm-may-slug${sources.may ? '' : ' off'}`}>${slug}</span>
        ${single && html` <span class="ui-tag perm-may-scope" title=${scopeText(scoped[0].scope)}>${scopeWords(scoped[0].scope)}</span>`}
        ${item.risky && html` <span class="perm-risk-badge" title="Reaches the host or credentials, destroys work, or widens what an agent can hand itself">⚠ risky</span>`}
        ${shortDescription(text) === text ? html`<div class="perm-may-desc">${text}</div>`
      : html`<button data-ui-exempt type="button" class="perm-may-desc" title="Show all of the description" aria-expanded=${read === slug ? 'true' : 'false'}
          onClick=${() => setRead(read === slug ? '' : slug)}>${read === slug ? text : shortDescription(text)}</button>`}</div>
      <${Sources} sources=${sources} answer=${answer} effect=${effect} scopeInTag=${!single}
        before=${baselineOf(slug)} changed=${isChanged} letAdd=${() => setRule(slug, 'adds')} />
      <div class="perm-may-do">${item.unknown ? null
      : effect === 'deny' ? button(sources.others.length || baselineOf(slug) === 'grant' ? 'Allow again' : 'Remove the deny', () => restore(slug), { 'data-act': 'allow' })
        : effect === 'grant' ? html`${editable && button('Edit…', () => setOpenRow(open ? '' : slug), { 'data-act': 'edit', 'aria-expanded': open ? 'true' : 'false' })}
            ${button('Remove', () => setEffect(slug, 'default'), { 'data-act': 'remove' })}`
          : isChanged ? button('Undo', () => restore(slug), { 'data-act': 'undo' })
            : sources.may ? button('Deny', () => setEffect(slug, 'deny'), { 'data-act': 'deny' })
              : html`${button('Add', () => add(slug), { 'data-act': 'add' })}
                ${button('Deny', () => setEffect(slug, 'deny'), { 'data-act': 'deny', title: 'It has this from nowhere now. Denied, it also gets it from no group later' })}`}</div>
      ${open && html`<div class="perm-may-edit">
        ${scopable && drawer(item)}
        ${storesRules && Object.keys(scopeOf(slug)).length > 0 && html`<${RuleChoice} slug=${slug} rule=${ruleOf(slug)} choose=${(rule) => setRule(slug, rule)} />`}
        <div class="perm-may-edit-foot">${button('Deny', () => setEffect(slug, 'deny'), { 'data-act': 'deny', title: 'Take it away, also what its groups and the defaults give' })}
          <span class="ui-hint">takes it away, also what comes from elsewhere, now or later</span></div>
      </div>`}
    </div>`;
  };
  const tab = (key, label, n) => ({ key, label: html`${label} <span class="perm-may-count">${n}</span>`, attrs: { 'data-view': key } });
  const empty = filtering ? 'No permission matches the filter.' : view === 'own' ? 'It has no permission of its own.'
    : view === 'denied' ? 'Nothing is denied.' : 'It may do nothing.';
  return html`<div class="perm-may">
    <p class="perm-may-sum" id="perm-may-sum" aria-live="polite">It may do <b>${may}</b> ${may === 1 ? 'thing' : 'things'} ${changes ? 'once this is saved' : 'now'}${parts.length
      ? `: ${parts.map(([n, from]) => `${n} ${from}`).join(', ')}` : ''}.${denied > 0 && html` <b>${denied}</b> ${denied === 1 ? 'is' : 'are'} denied.`}</p>
    ${failed && html`<p class="perm-may-stale" role="status">The list is not up to date with your changes: ${failed}</p>`}
    <div class="perm-may-bar">
      <${Tabs} variant="seg" class="perm-may-tabs" label="Which permissions" value=${view} onSelect=${setView}
        items=${[tab('may', 'What it may do', may), tab('own', 'Its own', count('grant')), tab('denied', 'Denied', denied), tab('all', 'All', all.length)]} />
      ${filterBox}
      <${Button} size="sm" variant="ghost" id="perm-may-more" pressed=${more || facetsOn} aria-expanded=${more || facetsOn ? 'true' : 'false'} title="Only those that read, write, are risky, or come with owning a group" onClick=${() => setMore(!more)}>More filters<//>
      <${Button} variant="primary" id="perm-may-add" disabled=${busy} aria-expanded=${adding ? 'true' : 'false'} onClick=${() => setAdding(!adding)}>＋ Add a permission<//>
    </div>
    ${(more || facetsOn) && facets}
    ${adding && html`<div class="perm-may-adding"><${FilterCombobox} multi=${false} value="" alwaysOpen autoFocus items=${addableItems(rows, effectOf, answer)}
      ariaLabel="Permission to add" placeholder="Which permission? Type a part of its name or of what it does" onChange=${add} /></div>`}
    <div id="perm-edit-list" class="perm-edit-list perm-may-list" ref=${listRef}>${activeSudo}
      ${visible.length ? visible.map((item, index) => html`${item.area !== visible[index - 1]?.area
      ? html`<div key=${`area:${item.area}`} class="perm-may-area ui-eyebrow">${item.area}</div>` : null}${row(item)}`)
    : html`<div class="empty">${empty}</div>`}
      ${(view === 'own' || view === 'denied') && visible.length > 1 && html`<div class="perm-may-clear"><${Button} size="sm" disabled=${busy}
        id="perm-may-clear" onClick=${() => clear(visible.map((item) => item.slug))}>${view === 'own' ? 'Remove' : 'Allow'} ${filtering ? `these ${visible.length}` : 'all'}${view === 'own' ? '' : ' again'}<//></div>`}</div>
  </div>`;
}
