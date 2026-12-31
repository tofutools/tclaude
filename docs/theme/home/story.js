// story.js -- the steps of the story: who is in the house in each, at what time of the day, and
// what happens there. The words are in ../home.html.

import { $, $$, clamp, isPhone, still } from '../house/base.js';
import { agents, live, moveIn, rooms } from '../house/world.js';
import { at, paintOn, resize, view } from '../house/stage.js';
import { passTime, starAt, stars } from './sky.js';
import { ASK, CLOSER, LESS, NIGHT, pins, send, steps, story } from './state.js';
import { approach, camera, jump, look, wordsShown, zoom } from './camera.js';
import { draw } from './draw.js';

const ALL = { webshop: ['ada', 'ben', 'cleo'], search: ['dora', 'eli'], 'summer-sale': ['finn', 'gia'], 'mobile-app': ['ivy', 'jon'] };
const HOUSE = {
  one: { teams: { webshop: ['ada'] }, time: 'lamp' },
  begin: { teams: { webshop: ['ada'] }, time: 'morning' },
  team: { teams: { webshop: ALL.webshop }, time: 'noon' },
  split: { teams: { webshop: ALL.webshop, search: ALL.search }, time: 'noon' },
  sale: { teams: ALL, time: 'afternoon' },
  closer: { teams: ALL, time: 'dusk' },
  ask: { teams: ALL, time: 'night', asks: 'ada' },
  less: { teams: { webshop: ['ada', 'cleo'], search: ['dora'], 'mobile-app': ['ivy', 'jon'] }, time: 'dawn', asleep: 'mobile-app' },
  night: { teams: { webshop: ['ada'] }, time: 'night' },
};
const now = () => HOUSE[steps[story.step].id];

const back = new Set(); // whom the visitor has brought back in the last step
let timers = [];
const after = (seconds, then) => { if (still) then(); else timers.push(setTimeout(then, seconds * 1000)); };
const stopTimers = () => { timers.forEach(clearTimeout); timers = []; };

// settle has everybody go where they belong now.
function settle() {
  const { asks, asleep } = now(), teams = story.step === NIGHT ? { webshop: ['ada', ...back] } : now().teams;
  const here = new Set(Object.values(teams).flat());
  for (const [name, star] of Object.entries(stars)) {
    const was = star.here;
    star.here = story.step >= LESS && !here.has(name);
    if (star.here && !was) { // it rises from where the agent stood, if one saw it there
      const agent = agents[name], seen = agent.shown > .1;
      star.from = seen ? at(agent.x, agent.y, .8) : null;
      star.risen = seen && !still ? 0 : 1;
    }
  }
  moveIn(teams);
  for (const room of Object.values(rooms)) room.asleep = room.name === asleep;
  for (const agent of Object.values(agents)) {
    agent.asleep = !!agent.room && rooms[agent.room].asleep;
    agent.asks = agent.name === asks && !story.answered;
    agent.mark = null;
  }
}

function enter(step) {
  const before = story.step, said = $('.say', pins[step]), answers = $('.answer b', pins[step]);
  stopTimers();
  Object.assign(story, { step, playing: false, letters: [], focus: { room: 'webshop', agent: 'ben' } });
  zoom(null);
  if (step !== NIGHT) back.clear();
  showStars();
  pins.forEach((pin, i) => pin.classList.toggle('now', i === step));
  $$('.rail a').forEach((link, i) => link.classList.toggle('on', i === step));
  $('#watched').replaceChildren();
  watch.textContent = 'Watch them do one task';
  // What you say flies to ada, and then it happens.
  if (before >= 0 && step > before && step > 1 && said) {
    story.letters.push({ said, to: 'ada', since: story.now });
    after(1.05, settle);
  } else settle();
  if (answers) after(1.7, () => { agents[answers.textContent].greets = story.now + 2; });
}

// ---- every frame

let last = 0, nextLetter = 1.5;
function frame(time) {
  story.now = time / 1000;
  const passed = Math.min(.05, story.now - last || .016);
  last = story.now;
  // ease(speed) is how much of its way something goes in this frame, whatever the screen's rate.
  const ease = (speed) => (still ? 1 : 1 - Math.exp(-passed * speed));

  passTime(now().time, ease);
  live(story.now, ease);
  for (const star of Object.values(stars)) {
    star.shown += ((star.here ? 1 : 0) - star.shown) * ease(5);
    star.risen = Math.min(1, star.risen + passed / 1.5);
  }
  approach(ease);
  look(ease);

  const end = $('#end').getBoundingClientRect().top;
  if (end > 0 && camera.toScreen < 1) {
    writeToEachOther();
    draw(ease);
  }
  document.body.classList.toggle('past-story', end < 60);
  const way = progress(), step = clamp(Math.floor(way + .38), 0, steps.length - 1);
  if (step !== story.step) enter(step);
  showWords(way);
  requestAnimationFrame(frame);
}

// progress is how far one has scrolled: 2.5 is in the middle of the step with the number 2.
function progress() {
  let way = 0;
  steps.forEach((step, i) => {
    const { top, height } = step.getBoundingClientRect();
    // While sticky positioning holds the page, the words still follow the
    // wheel or finger. At either end normal scrolling takes over again.
    if (!still && i !== CLOSER && top < view.height && top + height > 0) {
      const travel = Math.max(0, height - pins[i].offsetHeight);
      const middle = i === 0 || i === NIGHT || isPhone() ? 0 : travel / 2;
      pins[i].style.setProperty('--drift', `${(middle + clamp(top, -travel, 0)) * .34}px`);
    }
    if (top > 0) return;
    let part = i === NIGHT ? 0 : Math.min(.999, -top / height);
    if (i === CLOSER) part = part < .88 ? part * .5 / .88 : .5 + (part - .88) * .5 / .12; // its words stay longer
    way = i + part;
  });
  return way;
}

// The words come and go with the scrolling.
function showWords(way) {
  pins.forEach((pin, i) => {
    const ahead = i - way; // above 0 it is still to come
    let opacity = 1;
    if (ahead > 0 && i > 0) opacity = 1 - Math.max(0, ahead - .12) * 3;
    else if (ahead <= 0 && i !== NIGHT) opacity = 1 - Math.max(0, -ahead - .6) * 4.5;
    if (i !== CLOSER) opacity *= wordsShown();
    pin.style.opacity = clamp(opacity, 0, 1);
    pin.classList.toggle('gone', opacity <= 0);
  });
}

// Now and then somebody in a room sends something to somebody else there.
function writeToEachOther() {
  if (still || story.playing || story.now < nextLetter || camera.toRoom >= .05 || story.step < 2 || story.step > ASK) return;
  nextLetter = story.now + 1.7;
  const awake = Object.values(rooms).filter((room) => room.here && room.shown > .9 && !room.asleep);
  const room = awake[Math.floor(Math.random() * awake.length)];
  const team = Object.values(agents).filter((agent) => agent.here && agent.shown > .9 && agent.room === room?.name && !agent.asks);
  if (team.length < 2) return;
  const i = Math.floor(Math.random() * team.length);
  send(team[i].name, team[(i + 1) % team.length].name, Math.random() < .4);
}

// ---- what one can click in the house: an agent, to see its screen, and a star, to bring it back

const nearest = (places, event, within) => {
  const [first] = places.map(([name, [x, y]]) => [name, Math.hypot(x - event.clientX, y - event.clientY)]).sort((a, b) => a[1] - b[1]);
  return first?.[1] < within ? first[0] : '';
};
const starUnder = (event) => (story.step === NIGHT ? nearest(Object.values(stars).filter((star) => star.here).map((star) => { const [x, y] = starAt(star); return [star.name, [x, y + 8]]; }), event, 30) : '');
const agentUnder = (event) => nearest(Object.values(agents).filter((agent) => agent.here && agent.shown > .8).map((agent) => [agent.name, at(agent.x, agent.y - .3, .6)]), event, view.scale * .75);

const house = $('#house');
house.addEventListener('mousemove', (event) => {
  story.hover = starUnder(event);
  house.style.cursor = story.hover ? 'pointer' : story.zoomed ? 'zoom-out' : camera.toRoom < .05 && agentUnder(event) ? 'zoom-in' : '';
});
house.addEventListener('click', (event) => {
  const star = starUnder(event);
  if (star) { bring(star); return; }
  const agent = !story.zoomed && camera.toRoom <= .05 && agents[agentUnder(event)];
  zoom(agent && !agent.asleep ? agent : null);
});
addEventListener('keydown', (event) => { if (event.key === 'Escape') zoom(null); });

// bring brings an agent back, or has it go again.
function bring(name) {
  if (!back.delete(name)) back.add(name);
  story.hover = '';
  zoom(null);
  settle();
  if (back.has(name)) agents[name].greets = story.now + 2.5;
  showStars();
}

// The stars are buttons too.
const starButtons = Object.keys(stars).map((name) => {
  const button = document.createElement('button');
  button.type = 'button';
  button.textContent = name;
  button.addEventListener('click', () => bring(name));
  return button;
});
$('#stars').replaceChildren(...starButtons);
function showStars() { for (const button of starButtons) button.setAttribute('aria-pressed', back.has(button.textContent)); }

// ---- one task, from ada to ben to cleo and back

const watch = $('#watch'), watched = $('#watched');
const mark = (name, sign) => { agents[name].mark = sign; };
const WRONG = ['!', '#e5484d'], RIGHT = ['✓', '#1b9a77'];
const hand = (from, to, done) => { send(from, to, done); agents[from].greets = story.now + 1.4; };
const TASK = [
  [.1, 'ada gives ben the task.', () => hand('ada', 'ben')],
  [3, 'ben is done, and hands it to cleo.', () => hand('ben', 'cleo')],
  [3, 'cleo finds a mistake. Back to ben.', () => { mark('cleo', WRONG); hand('cleo', 'ben'); }],
  [3, 'Fixed. cleo looks again.', () => { mark('cleo', null); hand('ben', 'cleo'); }],
  [3, 'It’s right now. ada hears about it.', () => { mark('cleo', RIGHT); hand('cleo', 'ada', true); }],
  [2, 'And you get one line, when it’s ready to look at.', () => { mark('cleo', null); mark('ada', RIGHT); }],
  [3.5, '', () => { mark('ada', null); story.playing = false; }],
];
watch.addEventListener('click', () => {
  stopTimers();
  settle();
  story.playing = true;
  story.letters = [];
  watched.replaceChildren();
  watch.textContent = 'From the beginning';
  let seconds = 0;
  for (const [wait, text, happens] of TASK) {
    seconds += wait;
    timers.push(setTimeout(() => {
      if (text) {
        const line = document.createElement('li');
        line.textContent = text;
        watched.append(line);
        if (watched.children.length > 3) watched.firstChild.remove();
      }
      happens();
    }, seconds * (still ? 500 : 1000)));
  }
});

export function begin() {
  paintOn($('#house'));
  resize(innerWidth, innerHeight);
  addEventListener('resize', () => { resize(innerWidth, innerHeight); jump(); });
  enter(0);
  document.fonts.ready.then(() => requestAnimationFrame(frame)); // the house has words on it
}
