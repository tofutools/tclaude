// made-by.js -- the line at a schedule, trigger, standing order or run that a linked machine set
// up here: who it was, and that it is paused since the trust in that machine was lowered or ended.

import { h } from 'preact';
import htm from 'htm';

const html = htm.bind(h);

const ENDED = ['trust-ended', 'system:trust-ended'];
const ACTS = { made: 'set up by', changed: 'changed by', enabled: 'switched on by' };

// pausedWithTrust takes an automation or a run.
export const pausedWithTrust = (item) => ENDED.includes(item?.paused?.by) || (item?.enabled === false && ENDED.includes(item.disabled_reason));

export function madeByText(item) {
  const by = item?.made_by || item?.madeBy;
  const machine = by && (by.name || `machine ${by.peer.slice(0, 13)}…`);
  if (pausedWithTrust(item)) return by?.name ? (by.full ? `paused when ${by.name} was not fully trusted` : `paused: ${by.name} is no longer fully trusted`) : `paused: the machine that set it up${by ? ` (${by.peer.slice(0, 13)}…)` : ''} is no longer trusted`;
  return by ? `${ACTS[by.act] || ACTS.made} ${machine}` : '';
}

export function MadeBy({ item }) {
  const text = madeByText(item);
  const by = item?.made_by || item?.madeBy;
  return text && html`<div class=${`made-by${pausedWithTrust(item) ? ' made-by-paused' : ' muted'}`} title=${[by?.peer, pausedWithTrust(item) && 'Switch it on if it should go on. It is yours from then on.'].filter(Boolean).join('\n')}>${text}</div>`;
}
