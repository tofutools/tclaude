import { h } from 'preact';
import { useEffect, useState, useRef } from 'preact/hooks';
import htm from 'htm';
import { buildGroupTree } from './groups-view-model.js';
import { Button, Input, Select } from './ui-components.js';
import { dashPrefs } from './prefs.js';
import { JOBS_COLS } from './sort.js';
import { useDismissablePopover } from './hover-popover.js';
import { Pager } from './pager.js';

const html = htm.bind(h);

const PIN_KEY = 'tclaude.dash.jobs.tree';

function groupOptions(groups, search, folded) {
  const needle = search.trim().toLowerCase();
  const result = [];
  function visit({ group, children }, depth) {
    // A search lists matching groups regardless of folded ancestors.
    // Clearing it restores the tree exactly as the user left it.
    if (!needle || group.name.toLowerCase().includes(needle)) {
      result.push({ name: group.name, depth: needle ? 0 : depth, branch: !needle && children.length > 0 });
    }
    if (!needle && folded.has(group.name)) return;
    for (const child of children) visit(child, depth + 1);
  }
  for (const node of buildGroupTree(groups, () => true)) visit(node, 0);
  return result;
}

function GroupPicker({ groups, value, update, pinned, togglePin, counts, overall, onOpen }) {
  const [search, setSearch] = useState('');
  const [folded, setFolded] = useState(() => new Set());
  const toggleBranch = (name) => {
    setFolded(previous => {
      const next = new Set(previous);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  };
  const popup = useRef(null);
  const [open, setOpen] = useState(false);
  useDismissablePopover(popup, open && !pinned, reason => {
    if (!popup.current) return;
    popup.current.open = false;
    if (reason === 'escape') popup.current.firstElementChild.focus();
  });
  const items = groupOptions(groups, search, folded);
  const hiddenTarget = pinned && value.group && !items.some(item => item.name === value.group);
  const select = (name) => {
    update({ group: name, direct: name ? value.direct : '' });
    if (popup.current) {
      popup.current.open = false;
      popup.current.firstElementChild.focus();
    }
    setSearch('');
  };
  const groupRow = (name, depth, branch) => {
    const expanded = !folded.has(name);
    const count = counts && (name ? (Object.hasOwn(counts, name) ? counts[name] : 0) : overall);
    return html`<div key=${name} class="jobs-group-row" style=${{ paddingLeft: Math.min(depth, 8) * 13 + 'px' }}>
      <button type="button" data-ui-exempt class="jobs-group-choice"
        aria-pressed=${(value.group || '') === name} aria-description=${count != null ? String(count) : undefined} title=${name || 'All groups'}
        onClick=${() => select(name)}><span>${name || 'All groups'}</span></button>
      ${branch && html`<button type="button" class="jobs-group-fold" data-ui-exempt
        aria-label=${(expanded ? 'Collapse ' : 'Expand ') + name} aria-expanded=${expanded}
        onClick=${() => toggleBranch(name)}>${expanded ? '▾' : '▸'}</button>`}
      ${count != null && html`<small aria-hidden="true">${count}</small>`}
    </div>`;
  };
  const content = html`<div class="jobs-groups">
    <div class="jobs-tree-tools">
      <${Input} name="jobs-group-search" type="search" size="sm" placeholder="Find group…" aria-label="Find group"
        value=${search} onInput=${(e) => setSearch(e.currentTarget.value)} />
      ${togglePin && html`<${Button} size="sm" class="jobs-pin" onClick=${togglePin}>${pinned ? 'Unpin' : 'Pin tree'}<//>`}
    </div>
    <label><input name="jobs-include-subgroups" type="checkbox" aria-label="Include subgroups" checked=${!value.direct}
      onChange=${(e) => update({ direct: e.currentTarget.checked ? '' : '1' })} /> Include subgroups</label>
    ${hiddenTarget && html`<div class="jobs-group-active" role="status">Target: <strong>${value.group}</strong></div>`}
    <div class="jobs-group-choices">
      ${groupRow('', 0, false)}
      ${items.map(({ name, depth, branch }) => groupRow(name, depth, branch))}
      ${!items.length && html`<div class="muted">No matching groups</div>`}
    </div>
  </div>`;
  if (pinned) return content;
  return html`<details class="jobs-picker" ref=${popup}
    onToggle=${e => {
      setOpen(e.currentTarget.open);
      if (e.currentTarget.open) onOpen?.();
    }}
    onFocusOut=${(e) => { if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget)) e.currentTarget.open = false; }}>
    <summary class="ui-btn" title="Filter by target group" aria-label=${"Target group: " + (value.group || "All groups")}><span>${value.group || 'All groups'}${value.group && !value.direct ? ' + subgroups' : ''}</span></summary>
    ${content}
  </details>`;
}

function Choice({ label, value, options, change }) {
  return html`<${Select} size="sm" aria-label=${label} value=${value || ''} onChange=${e => change(e.currentTarget.value)}>
    ${options.map(([id, name]) => html`<option value=${id} key=${id}>${name}</option>`)}
  <//>`;
}

export function JobFilters({ state, refresh, phone = false }) {
  const [pin, setPin] = useState(() => dashPrefs.getItem(PIN_KEY) === '1');
  const current = state.view.value;
  const value = current.filters;
  const groups = (current.dashboard?.groups || []).filter(g => !g.virtual);
  const owners = new Map();
  for (const group of groups) {
    for (const member of group.members || []) {
      if (member.conv_id) owners.set(member.conv_id, member.title || member.agent_id || member.conv_id);
    }
  }
  if (value.owner && value.owner !== 'operator' && !owners.has(value.owner)) owners.set(value.owner, value.owner);
  const update = (patch) => {
    state.setFilters({ ...value, ...patch });
    void refresh();
  };
  const togglePin = () => {
    dashPrefs.setItem(PIN_KEY, pin ? '0' : '1');
    setPin(!pin);
  };
  const scheduled = current.kind !== 'export';
  const sort = current.sort;
  const sortChoices = [
    ['', 'Recent activity'],
    ['next:asc', 'Next run ↑'], ['next:desc', 'Next run ↓'],
    ['when:desc', 'Latest first'], ['when:asc', 'Oldest first'],
    ['name:asc', 'Name A–Z'], ['name:desc', 'Name Z–A'],
  ];
  if (sort && !sortChoices.some(([id]) => id === sort.col + ':' + sort.dir)) {
    const label = JOBS_COLS.find(c => c.col === sort.col)?.label || sort.col;
    sortChoices.push([sort.col + ':' + sort.dir, label + (sort.dir === 'asc' ? ' ↑' : ' ↓')]);
  }
  const loadCounts = () => {
    if (!state.showGroupCounts.value) {
      state.showGroupCounts.value = true;
      void refresh();
    }
  };
  useEffect(() => {
    if (pin && scheduled && !phone) loadCounts();
  }, [pin, scheduled, phone]);
  return html`<div class="jobs-filters">
    ${scheduled && html`<${GroupPicker} groups=${groups} value=${value} update=${update}
      counts=${current.paging.counts} overall=${current.paging.overall} onOpen=${loadCounts}
      pinned=${!phone && pin} togglePin=${!phone && togglePin} />`}
    ${scheduled && html`<${Choice} label="Enabled state" value=${value.state} change=${choice => update({ state: choice })}
      options=${[['', 'Any state'], ['enabled', 'Enabled'], ['disabled', 'Disabled']]} />`}
    <${Choice} label="Last result" value=${value.result} change=${result => update({ result })}
      options=${[['', 'Any result'], ['failed', 'Failed'], ['success', 'Succeeded'], ['never', 'Never run'], ['evaluated', 'Evaluated'], ['other', 'Other']]} />
    <${Choice} label="Owner" value=${value.owner} change=${owner => update({ owner })}
      options=${[['', 'Any owner'], ['operator', 'Operator'], ...[...owners].sort((a, b) => a[1].localeCompare(b[1]))]} />
    <${Choice} label="Sort automations" value=${sort ? sort.col + ':' + sort.dir : ''}
      options=${sortChoices}
      change=${key => {
        const [col, dir] = key.split(':');
        state.setSort(col ? { col, dir } : null);
        void refresh();
      }} />
    ${(current.query || sort || Object.values(value).some(Boolean)) && html`<${Button} size="sm"
      onClick=${() => { state.setQuery(''); state.setFilters({}); state.setSort(null); void refresh(); }}>Reset<//>`}
  </div>`;
}

// Triggers and wheels are filtered locally. Keep a loaded collection
// through refreshes, and ignore older reads overtaken by a mutation.
export function useRuleList(fetchRows, revision) {
  const [rows, setRows] = useState(null);
  const [error, setError] = useState('');
  const generation = useRef(0);
  const load = async () => {
    const id = ++generation.current;
    setError('');
    try {
      const next = await fetchRows();
      if (generation.current === id) setRows(next);
    } catch (err) {
      if (generation.current === id) setError(err.message || String(err));
    }
  };
  useEffect(() => {
    void load();
    return () => { generation.current++; };
  }, [revision]);
  return { rows: rows || [], loading: rows === null && !error, error, load };
}

// Triggers and wheels are delivered as whole collections. Scope and sort them
// before paging, just as the jobs endpoint does for the scheduled lists.
export function useRulePage(rows, groups, query, groupOf, ready) {
  const [scope, setScope] = useState({});
  const [enabled, setEnabled] = useState('');
  const [sort, setSort] = useState('');
  const [offset, setOffset] = useState(0);
  const [limit, setLimit] = useState(25);
  const targets = new Set([scope.group]);
  if (scope.group && !scope.direct) {
    for (const parent of targets) {
      for (const group of groups) if (group.parent === parent) targets.add(group.name);
    }
  }
  const matches = rows.filter(row => (!enabled || Boolean(row.enabled) === (enabled === 'enabled'))
    && (!scope.group || targets.has(groupOf(row))));
  if (sort) {
    const direction = sort === 'asc' ? 1 : -1;
    matches.sort((a, b) => direction * a.name.localeCompare(b.name));
  }
  const total = matches.length;
  const start = Math.max(0, Math.min(offset, Math.max(0, Math.ceil(total / limit) - 1) * limit));
  useEffect(() => setOffset(0), [query, scope, enabled, sort, limit]);
  const controls = html`<div class="jobs-filters">
    <${GroupPicker} groups=${groups} value=${scope} update=${patch => setScope({ ...scope, ...patch })} />
    <${Choice} label="Enabled state" value=${enabled} change=${setEnabled}
      options=${[['', 'Any state'], ['enabled', 'Enabled'], ['disabled', 'Disabled']]} />
    <${Choice} label="Sort by name" value=${sort} change=${setSort}
      options=${[['', 'Default order'], ['asc', 'Name A–Z'], ['desc', 'Name Z–A']]} />
    ${ready && html`<${Pager} layout="range" total=${total} offset=${start} limit=${limit}
      onAction=${action => setOffset({ first: 0, prev: start - limit, next: start + limit, last: total }[action])}
      sizes=${[25, 50, 100, 200]} pageSize=${limit} onPageSize=${setLimit} />`}
  </div>`;
  return { controls, total, page: matches.slice(start, start + limit) };
}
