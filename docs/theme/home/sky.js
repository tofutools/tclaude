// sky.js -- the sky of the home page: its light through the day, and the stars.

import { clamp, css, isPhone, lerp, mix, rgb } from '../house/base.js';
import { sky, view } from '../house/stage.js';

// ---- the light

const day = (top, bottom, light) => ({ top: rgb(top), bottom: rgb(bottom), light });
// Outside it is always rather dark.
const DAY = {
  lamp: day('#050818', '#0f1737', .93), // night, with one light on
  morning: day('#10204a', '#2b4a7e', .97),
  noon: day('#123059', '#2a5f8c', 1),
  afternoon: day('#1b2050', '#5a4274', .94),
  dusk: day('#15183f', '#5b3560', .62),
  night: day('#070c24', '#182453', .22),
  dawn: day('#141c49', '#4d4f86', .9),
};

Object.assign(sky, DAY.morning, { lamp: 1 }); // lamp: how much of the first moment's glow there is

// passTime moves the light towards that of the time.
export function passTime(time, ease) {
  const goal = DAY[time], part = ease(2);
  sky.top = mix(sky.top, goal.top, part);
  sky.bottom = mix(sky.bottom, goal.bottom, part);
  sky.light = lerp(sky.light, goal.light, part);
  sky.lamp = lerp(sky.lamp, time === 'lamp' ? 1 : 0, part);
  const { style } = document.documentElement;
  style.setProperty('--sky-top', css(sky.top));
  style.setProperty('--sky-bottom', css(sky.bottom));
}

// ---- stars

// Where in the sky an agent's star stands, as parts of the picture.
const STARS = {
  ben: [.52, .16], eli: [.62, .10], finn: [.90, .13], gia: [.96, .27],
  cleo: [.71, .19], dora: [.80, .09], ivy: [.55, .33], jon: [.85, .30],
};

// risen goes from 0, where the agent stood (from), to 1, where its star stands.
export const stars = Object.fromEntries(Object.keys(STARS).map((name) => [name, { name, here: false, shown: 0, risen: 0, from: null, seed: STARS[name][0] * 40 }]));

export function starAt({ name, risen, from }) {
  const [x, y] = STARS[name], { width, height } = view;
  const to = isPhone() ? [(x - .5) * 1.75 * width + .06 * width, height * (.1 + y * .3)] : [x * width, height * (.03 + y * .66)];
  if (!from || risen >= 1) return to;
  const part = clamp(risen, 0, 1) ** 2 * (3 - 2 * risen);
  return [lerp(from[0], to[0], part), lerp(from[1], to[1], part) - Math.sin(part * Math.PI) * 40];
}
