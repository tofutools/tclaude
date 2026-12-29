// agent-unsaved-choice.js: in the dialogs that retire or delete many agents, which of their
// worktrees have unsaved changes, and one tick to delete those too. Without it these worktrees stay.
// The daemon keeps every worktree with changes unless it gets the id of what was shown there
// (discard_changes), which is another one once a file has come since. So while
// this is still being asked, or can't be, there is no tick and nothing is named.
import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';

const html = htm.bind(h);
const REST_MS = 250; // a choice of agents changes by several clicks
const FEW = 3;

// useUnsavedChanges asks for agents, those that are picked, while on. It gives what UnsavedChoice
// takes, and discard: the ids of the changes that the operator agreed to lose.
export function useUnsavedChanges(actions, agents, mode, on) {
  const key = on && typeof actions?.loadUnsavedChanges === 'function' ? agents.join(',') : '';
  const [answer, setAnswer] = useState({ key: '', unsaved: [], failed: false });
  const [agreed, setAgreed] = useState([]); // to what was shown, not to what comes later
  useEffect(() => {
    if (!key) { // what was known and agreed to is asked anew when it is on again
      setAnswer({ key: '', unsaved: [], failed: false });
      setAgreed([]);
      return undefined;
    }
    const controller = new AbortController();
    const say = (unsaved, failed) => { if (!controller.signal.aborted) setAnswer({ key, unsaved, failed }); };
    const timer = setTimeout(() => {
      actions.loadUnsavedChanges(key.split(','), mode, { signal: controller.signal }).then((unsaved) => say(unsaved, false), () => say([], true));
    }, REST_MS);
    return () => { clearTimeout(timer); controller.abort(); };
  }, [key, mode]);
  const known = !!key && answer.key === key;
  const unsaved = known ? answer.unsaved : [];
  const checked = unsaved.length > 0 && unsaved.every((one) => agreed.includes(one.id));
  return {
    loading: !!key && !known, failed: known && answer.failed, unsaved, checked,
    discard: checked ? unsaved.map((one) => one.id) : [],
    onTick: (yes) => setAgreed(yes ? unsaved.map((one) => one.id) : []),
  };
}

function filesText({ count, files = [], unknown }) {
  if (unknown) return 'can’t be told what is unsaved there';
  const more = count - files.length;
  return `${count} ${count === 1 ? 'file' : 'files'}${files.length ? `: ${files.join(', ')}` : ''}${files.length && more > 0 ? ` and ${more} more` : ''}`;
}

const Lines = ({ of }) => html`<ul>${of.map((one) => html`<li key=${one.conv_id}><strong>${one.title || one.conv_id.slice(0, 8)}</strong> ${filesText(one)}
  <span class="wt-note">${one.path}${one.branch ? ` · ${one.branch}` : ''}</span></li>`)}</ul>`;

export function UnsavedChoice({ id, mode, loading, failed, unsaved, checked, disabled, onTick }) {
  if (loading) return html`<div class="unsaved-choice" id=${`${id}-row`}><span class="wt-note">Checking for unsaved changes…</span></div>`;
  if (failed) return html`<div class="unsaved-choice" id=${`${id}-row`}><span class="wt-note">Couldn’t check for unsaved changes. A worktree that has some stays.</span></div>`;
  if (!unsaved.length) return null;
  const rest = unsaved.slice(FEW);
  return html`<div class="unsaved-choice" id=${`${id}-row`}>
    <p class="wt-unsaved">${unsaved.length === 1 ? 'One worktree has' : `${unsaved.length} worktrees have`} unsaved changes:</p>
    <${Lines} of=${unsaved.slice(0, FEW)} />
    ${rest.length > 0 && html`<details><summary>Show ${rest.length} more</summary><${Lines} of=${rest} /></details>`}
    <label class=${`delete-agent-wt${disabled ? ' disabled' : ''}`}><input type="checkbox" id=${id} checked=${checked} disabled=${disabled} onChange=${(event) => onTick(event.currentTarget.checked)} />
      <span>Delete these unsaved changes too <span class="wt-note">Otherwise ${unsaved.length === 1 ? 'this worktree stays' : 'these worktrees stay'}. The agents are ${mode === 'delete' ? 'deleted' : 'retired'} either way.</span></span></label>
  </div>`;
}
