// terminal.js -- what is on an agent's screen when one flies into it.

import { $, still } from '../house/base.js';
import { agents } from '../house/world.js';

const session = (you, ...lines) => [`<i>&gt;</i> ${you}`, '', ...lines, '', '<i>&gt;</i> '];
const SESSIONS = {
  ben: session('The address form asks for the country twice. Fix it.',
    'Read   checkout/address.tsx', 'Edit   checkout/address.tsx   <u>+6 -19</u>', 'Run    npm test               <u>48 passed</u>', '',
    'The country is asked for once now. Pull request #214 is open,', 'and cleo reviews it.'),
  cleo: session('Review #214.',
    'Read   the diff, 2 files', 'Run    npm test               <u>48 passed</u>', '',
    'One thing: a screen reader still hears “country” twice.', 'I wrote it to ben.'),
  dora: session('Why is search slow on a phone?',
    'Run    a trace, 40 searches', '',
    'Every filter loads before the first result. With the', 'filters after it: <u>2.9 s, now 0.8 s</u>.'),
  finn: session('Can the shop take the sale?',
    'Run    load test, ten times the visitors', '',
    'The start page holds. The basket gives up at seven', 'times. I asked gia to look at it.'),
};
const ANYBODY = session('What’s next on the board?',
  'Read   the task and its thread', 'Read   what the others wrote', '',
  'I take the first one, and say in the thread when', 'there’s something to look at.');

export const terminal = $('#terminal');
export const inner = $('.inner', terminal);
const text = $('pre', terminal), way = $('.out', terminal);

let typing = 0, whose = '';

// show has the agent's session typed on it, once until hide.
export function show(name) {
  if (whose === name) return;
  hide();
  whose = name;
  $('b', terminal).textContent = name;
  $('.bar span', terminal).textContent = `# ${agents[name].room}`;
  const lines = SESSIONS[name] || ANYBODY;
  let count = still ? lines.length : 4;
  const write = () => { text.innerHTML = lines.slice(0, count).join('\n'); };
  write();
  if (!still) typing = setInterval(() => { count++; write(); if (count >= lines.length) clearInterval(typing); }, 260);
}

export function hide() {
  clearInterval(typing);
  whose = '';
}

// sayWayOut: a click leads out of a screen that a click has led into. Else the scrolling does.
export const sayWayOut = (byClick) => { way.hidden = !byClick; };
