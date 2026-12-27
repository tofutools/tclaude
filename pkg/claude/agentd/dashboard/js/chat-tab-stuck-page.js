// chat-tab-stuck-page.js -- who is stuck in a terminal (useStuck), the page with all of them
// (StuckPane), and what comes on hover (StuckCard).

import { h } from 'preact';
import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { agentsById, StuckContext, stuckAgents, useCalm } from './chat-tab-agents.js';
import { terminalOf } from './chat-tab-members.js';
import { CHAT_STUCK, directAddress } from './chat-tab-model.js';
import { placeFor } from './chat-tab-place.js';
import { Avatar } from './chat-tab-posts.js';
import { StuckFor } from './chat-tab-stuck.js';
import { useDismissablePopover } from './hover-popover.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

// useStuck is what StuckContext has: { all, by, open(id), message(id), toPage() }. A prompt that is
// gone within a second is not worth a sign. group is where an agent is shown, leave comes before
// anything opens.
export function useStuck({ snapshot, actions, group = '', show = () => {}, leave = () => {} }) {
  const all = useCalm(stuckAgents(snapshot.value));
  const latest = useRef(null);
  latest.current = { actions, group, show, leave };
  return useMemo(() => ({
    all,
    by: new Map(all.map((one) => [one.id, one])),
    open(id) {
      const { actions: does, group: here, leave: go } = latest.current;
      const agent = agentsById(snapshot.peek()).get(id);
      const groups = agent?.groups || [];
      const run = terminalOf({ agent, id, name: agent?.title || id, group: groups.includes(here) ? here : groups[0] || '', actions: does });
      go();
      if (run) void run();
      else does.notify?.('It does not run any more.', true);
    },
    message(id) { latest.current.leave(); latest.current.show({ channel: directAddress(id) }); },
    toPage() { latest.current.leave(); latest.current.show({ page: CHAT_STUCK }); },
  }), [all]);
}

export function StuckPane({ onBack }) {
  const { all, open, message } = useContext(StuckContext);
  return html`<section class="chat-pane chat-channel-pane" aria-label="Stuck in a terminal" tabindex="-1">
    <div class="chat-head">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      <h2 class="chat-title">Stuck in a terminal</h2>
      <span class="chat-facts">they wait there for a permission or an answer from you</span>
    </div>
    <div class="chat-waiting">${all.length ? html`<ul class="chat-waiting-list">${all.map(({ id, name, short, groups, since }) => html`<li key=${id} class="chat-stuck-row">
        <span class="chat-stuck-face"><${Avatar} post=${{ author: id, author_name: name }} click /><span class="chat-stuck-ring" aria-hidden="true"><span>!</span></span></span>
        <div class="chat-stuck-about"><strong>${name}</strong><span class="chat-stuck-words">${short}</span><small><${StuckFor} since=${since} after=" · " />${groups.length ? groups.map((group) => `# ${group}`).join(', ') : 'in no group'}</small></div>
        <${Button} size="sm" class="chat-stuck-message" aria-label=${`Message ${name}`} onClick=${() => message(id)}>Message<//>
        <${Button} variant="primary" size="sm" aria-label=${`Open the terminal of ${name}`} onClick=${() => open(id)}>Open terminal<//></li>`)}</ul>`
      : html`<p class="ui-empty chat-none">No agent is stuck in its terminal.</p>`}</div>
  </section>`;
}

// StuckCard comes when the pointer rests on a StuckMark. hold and onPin are useHoverCard's.
export function StuckCard({ of, at, from, hold, onPin, onClose }) {
  const { by, open, message } = useContext(StuckContext);
  const its = by.get(of.stuck);
  const root = useRef(null);
  const [place, setPlace] = useState(null);
  useLayoutEffect(() => { if (root.current) setPlace(placeFor(root.current, at)); }, []);
  useEffect(() => { if (!its) onClose(); }, [!its]);
  useDismissablePopover(() => [root.current, from].filter(Boolean), true, (why) => { if (why !== 'away') onClose(); });
  if (!its) return null;
  const act = (run) => () => { onClose(); run(of.stuck); };
  return html`<div ref=${root} class="chat-card chat-stuck-card ui-popover" role="dialog" aria-label=${`${its.name} is stuck in its terminal`} style=${place ? `left:${place.left}px;top:${place.top}px` : 'visibility:hidden'} ...${hold} onPointerDown=${onPin}>
    <h2 class="chat-card-name"><span class="chat-stuck-sign" aria-hidden="true">!</span> ${its.name} needs you in its terminal</h2>
    <p>${its.tool ? html`Asks for a permission: <strong>${its.tool}</strong>` : `${its.says[0].toUpperCase()}${its.says.slice(1)}`}<${StuckFor} since=${its.since} before=" · " /></p>
    <p class="chat-card-what">It waits until you answer there.</p>
    <div class="chat-stuck-buttons"><${Button} variant="primary" onClick=${act(open)}>Open terminal<//><${Button} onClick=${act(message)}>Message<//></div>
  </div>`;
}
