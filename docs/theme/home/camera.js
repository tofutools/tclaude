// camera.js -- goes closer: from the whole house to one room, and into the screen on a desk. In
// the step "closer" the scrolling moves it, anywhere else a click does.

import { $, $$, clamp, isPhone, lerp, smooth, still } from '../house/base.js';
import { agents, neededWidth, rooms, seat } from '../house/world.js';
import { along, at, project, turn, view } from '../house/stage.js';
import { SCREEN } from '../house/rooms.js';
import { ASK, CLOSER, LESS, pins, steps, story } from './state.js';
import { hide, inner, sayWayOut, show, terminal } from './terminal.js';

const TABLE = .58;

// toRoom and toScreen go from 0 to 1, one after the other. aim is where to, and onScreen whether
// the terminal can be seen.
export const camera = { toRoom: 0, toScreen: 0, aim: { ...story.focus }, onScreen: false };

const { exp, log, min, max, abs } = Math;
const between = (from, to, part) => exp(lerp(log(from), log(to), part)); // for sizes: as fast at any size
const stops = $$('.stop');
const readingCentres = [.12, .5, .92]; // in the pauses before, between and after the two zooms

export function zoom(agent) {
  story.zoomed = !!agent;
  if (agent) story.focus = { room: agent.room, agent: agent.name };
  sayWayOut(story.zoomed && story.step !== CLOSER);
}

// approach moves toRoom and toScreen a bit.
export function approach(ease) {
  let room = story.zoomed ? 1 : 0, screen = room, speed = 2.6;
  if (story.step === CLOSER) {
    const { top, height } = steps[CLOSER].getBoundingClientRect(), part = -top / (height - pins[CLOSER].offsetHeight);
    const scrolledToRoom = smooth((part - .19) / .23), scrolledToScreen = smooth((part - .59) / .33); // it rests where the arrows stop (steps.js)
    if (scrolledToRoom > 0) {
      if (story.zoomed) { zoom(null); room = screen = 0; }
      story.focus = { room: 'webshop', agent: 'ben' };
      speed = 9;
    }
    room = max(room, still ? Math.round(scrolledToRoom) : scrolledToRoom);
    screen = max(screen, still ? Math.round(scrolledToScreen) : scrolledToScreen);
    showStop(part);
  }
  // From one agent to another it goes out first.
  if (camera.aim.agent !== story.focus.agent) {
    if (camera.toRoom < .01 && camera.toScreen < .01) { camera.aim = { ...story.focus }; hide(); } else room = screen = 0;
  }
  // In: first the room, then the desk. Out: first the desk.
  const waits = screen > camera.toScreen && camera.toRoom < .9 && speed < 9;
  camera.toScreen = towards(camera.toScreen, screen, waits ? 0 : ease(speed));
  camera.toRoom = towards(camera.toRoom, room, room < camera.toRoom && camera.toScreen > .1 ? 0 : ease(speed));
}
const towards = (from, to, part) => { const value = lerp(from, to, part); return abs(to - value) < .0006 ? to : value; };

// showStop shows the words for where it is. They fade while the camera moves.
function showStop(part) {
  const { toRoom, toScreen } = camera;
  [1 - toRoom * 5, min(toRoom * 5 - 4, 1 - toScreen * 6), toScreen * 9 - 8].forEach((value, i) => {
    const opacity = clamp(value, 0, 1);
    stops[i].classList.toggle('gone', opacity <= 0);
    stops[i].style.opacity = opacity;
    // Each caption travels a little while the camera holds its view.
    if (!still) {
      const centre = readingCentres[i];
      const drift = min(centre - part, isPhone() ? 0 : .18);
      stops[i].style.translate = `0 ${max(-.18, drift) * 55}svh`;
    }
  });
}
for (const stop of stops.slice(1)) { stop.classList.add('gone'); stop.style.opacity = 0; }

// ---- the picture

let space = 300; // above the text on a phone, in pixels

// framed is where the rooms have to be, to fill the free part of the page.
function framed(shown) {
  const { width, height } = view, first = story.step === 0;
  let box = { x: width * (first ? .52 : .45), y: height * .15, width: width * (first ? .4 : .48), height: height * .7 };
  if (isPhone()) {
    const text = $('.pin > *:not(.gone)', steps[story.step]);
    space = lerp(space, clamp(text ? text.offsetTop - 96 : space, 130, height * .52), still ? 1 : .14);
    box = { x: 14, y: 72, width: width - 28, height: space };
  }
  if (story.step === ASK && !isPhone()) { // ada's question needs its place (question.css)
    if (story.onPhone) {
      const phoneEnds = max(width / 2 - 140, 560) + 338 + 34;
      box = { x: phoneEnds, y: height * .24, width: max(320, width - phoneEnds - 50), height: height * .56 };
    } else box = { x: width * .435, y: height * .4, width: width * .447, height: height * .54 };
  }
  if (story.step >= LESS) { // the stars are above the house
    const up = isPhone() ? 118 : height * .17;
    box.y += up;
    box.height -= up;
  }
  const corners = shown.flatMap((room) => {
    const right = room.x + neededWidth(room), front = room.y + room.depth;
    return [project(room.x, room.y, 1.5), project(right, room.y, 1.5), project(room.x, front, 1.2), project(right, front, -.4)];
  });
  const xs = corners.map(([x]) => x), ys = corners.map(([, y]) => y);
  const left = min(...xs), right = max(...xs), top = min(...ys), bottom = max(...ys);
  const scale = min(box.width / (right - left), box.height / (bottom - top)) * (story.step < 2 ? .86 : 1); // air around ada
  return { scale, x: box.x + box.width / 2 - (left + right) / 2 * scale, y: box.y + box.height / 2 - (top + bottom) / 2 * scale };
}

let house = null; // where the whole house is in the picture, on its way to where it should be
export const jump = () => { house = null; };

export function look(ease) {
  turn(0);
  const goal = framed(Object.values(rooms).filter((room) => room.here)), part = ease(2.2);
  house = !house || still ? goal : { scale: between(house.scale, goal.scale, part), x: lerp(house.x, goal.x, part), y: lerp(house.y, goal.y, part) };
  Object.assign(view, house);
  if (camera.toRoom > 0) goToRoom(house, framed([rooms[camera.aim.room]]));
  const agent = agents[camera.aim.agent];
  camera.onScreen = camera.toScreen > .001 && !!agent.room;
  terminal.style.visibility = camera.onScreen ? 'visible' : 'hidden';
  if (camera.onScreen) goToScreen(agent);
  else hide();
}

// goToRoom goes straight towards one point of the picture, which keeps its place.
function goToRoom(from, to) {
  const scale = between(from.scale, to.scale, camera.toRoom);
  const left = abs(to.scale - from.scale) < .01 ? 1 - camera.toRoom : (1 / scale - 1 / to.scale) / (1 / from.scale - 1 / to.scale);
  const shift = (a, b, middle) => middle - lerp((middle - b) / to.scale, (middle - a) / from.scale, left) * scale;
  Object.assign(view, { x: shift(from.x, to.x, view.width / 2), y: shift(from.y, to.y, view.height / 2), scale });
}

// goToScreen turns to the wall and goes on until the screen covers the view, its corner in the
// view's corner, so that the words on it lie as home.css lays them out.
function goToScreen(agent) {
  const { width, height, back, above } = SCREEN, part = camera.toScreen;
  const wide = max(view.width, view.height * width / height), high = wide * height / width;
  const desk = seat(agent.room, agent.slot), x = desk.x, y = desk.y - back, z = TABLE + above + height / 2;
  const [middleX, middleY] = at(x, y, z), first = view.scale, last = wide / width / Math.sqrt(1.5);
  view.scale = between(first, last, part);
  const left = (1 - view.scale / last) / (1 - first / last);
  turn(smooth(part / .8));
  const [px, py] = project(x, y, z);
  view.x = lerp(wide / 2, middleX, left) - px * view.scale;
  view.y = lerp(high / 2, middleY, left) - py * view.scale;

  const scale = view.scale * width / wide, corner = at(x - width / 2, y, z + height / 2), { style } = terminal;
  style.width = `${wide}px`;
  style.height = `${high}px`;
  style.transform = part === 1 ? 'none' : `matrix(${along.x[0] * scale},${along.x[1] * scale},0,${-along.z * scale},${corner})`;
  // On the desk the words fill the screen. For the reader they move beside the story's.
  const moved = smooth((part - .35) / .6), beside = isPhone() ? 16 : view.width * .47;
  inner.style.transform = `translateX(${lerp(wide * .06, beside, moved)}px) scale(${lerp(wide * .88 / inner.offsetWidth, 1, moved)})`;
  show(agent.name);
}

// Where the upper edge of the agent's screen is in the picture, for what hangs on it.
export function aboveScreen(name) {
  const agent = agents[name], desk = seat(agent.room, agent.slot);
  return at(desk.x, desk.y - SCREEN.back, TABLE + SCREEN.above + SCREEN.height + SCREEN.edge);
}

// The story's words rest while the camera moves, and on a phone the screen has the whole page.
export const wordsShown = () => { const { toScreen } = camera, going = 1 - toScreen * 6; return clamp(isPhone() ? going : max(going, toScreen * 9 - 8), 0, 1); };
