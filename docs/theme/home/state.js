// state.js -- where the visitor is in the story, for all parts of it.

import { $, $$ } from '../house/base.js';

export const steps = $$('.step');
export const pins = steps.map((step) => $('.pin', step));
export const indexOf = (id) => steps.findIndex((step) => step.id === id);

// The step in which one scrolls into the house, the one with ada's question, the last one, and the one from which on agents
// that have left are stars.
export const CLOSER = indexOf('closer'), ASK = indexOf('ask'), NIGHT = indexOf('night'), LESS = indexOf('less');

export const story = {
  step: -1, // the number of the one in view
  now: 0, // seconds, the same for all that is drawn in one frame
  zoomed: false, // whether a click has gone to an agent's screen
  focus: { room: 'webshop', agent: 'ben' }, // whose
  playing: false, // a scene is shown, so nothing else happens in the house
  answered: false, // ada has its answer
  onPhone: false, // ada's question is shown on a phone
  letters: [], // on their way: { from, to, since, done } between agents, or { said, to, since } from a text
  hover: '', // whose star is under the mouse
};

export const send = (from, to, done = false) => story.letters.push({ from, to, done, since: story.now });
