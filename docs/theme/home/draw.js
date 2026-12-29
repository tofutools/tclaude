// draw.js -- paints the home page's picture: the house (house/rooms.js), the sky, and the letters.

import { clamp, css, lerp, mix, rgb, smooth, still } from '../house/base.js';
import { agents, away, COLOURS, neededWidth, rooms } from '../house/world.js';
import { at, block, dot, g, glow, sky, view, words } from '../house/stage.js';
import { drawAgent, drawRoom, eye } from '../house/rooms.js';
import { starAt, stars } from './sky.js';
import { story } from './state.js';
import { camera } from './camera.js';
import { drawLine } from './question.js';

const { sin, PI } = Math;

// draw paints one frame.
export function draw(ease) {
  const { now } = story, { width, height } = view;
  Object.assign(eye, { now, on: camera.aim.agent, near: camera.toScreen, reads: camera.onScreen });
  g.clearRect(0, 0, width, height);
  tinyStars(.12 + (1 - sky.light) * .5);
  if (sky.lamp > .01) lamplight(now);

  const seen = Object.values(rooms).filter((room) => room.shown > .01).sort((a, b) => a.x + a.y - b.x - b.y);
  const alone = smooth(camera.toRoom * 1.4); // the others fade as one comes closer to a room
  if (alone < .02) seen.forEach(drawRoom);
  else {
    const one = rooms[camera.aim.room];
    for (const room of seen) if (room !== one) drawRoom(room);
    const veil = g.createLinearGradient(0, 0, 0, height);
    veil.addColorStop(0, css(sky.top, alone * .93));
    veil.addColorStop(1, css(sky.bottom, alone * .93));
    g.fillStyle = veil;
    g.fillRect(0, 0, width, height);
    drawRoom(one);
  }
  for (const agent of Object.values(agents)) if (agent.shown > .01 && away(agent)) drawAgent(agent, 0, 1);
  drawLine(ease);
  for (const star of Object.values(stars)) if (star.shown > .02) drawStar(star);
  story.letters = story.letters.filter(drawLetter);
}

// ---- the sky

function tinyStars(alpha) {
  g.fillStyle = css([255, 255, 255], alpha);
  for (let i = 0; i < 90; i++) {
    const size = 1 + (i % 3) * .5;
    g.fillRect((i * 173.7) % view.width, (i * 91.1) % (view.height * .8), size, size);
  }
}

// lamplight is the first moment: night, and one room with its light on.
function lamplight(now) {
  tinyStars(sky.lamp * .45);
  const { x, y, depth } = rooms.webshop;
  const [px, py] = at(x + neededWidth(rooms.webshop) / 2, y + depth / 2, .5);
  const radius = view.scale * 4.6 * (still ? 1 : 1 + sin(now * .8) * .015);
  glow(px, py, radius, [[0, css([255, 190, 110], .5 * sky.lamp)], [.45, css([255, 160, 90], .16 * sky.lamp)], [1, css([255, 150, 90], 0)]], view.scale * .6);
}

// A star is an agent that has left.
function drawStar(star) {
  const [x, y] = starAt(star), colour = rgb(COLOURS[star.name]);
  const twinkle = still ? 1 : .8 + .2 * sin(story.now * 2 + star.seed);
  const size = star.shown * (1 + (1 - star.risen) * 2.4) * (story.hover === star.name ? 1.5 : 1);
  glow(x, y, 34 * size, [[0, css(mix(colour, [255, 255, 255], .35), .75 * twinkle * star.shown)], [1, css(colour, 0)]]);
  g.globalAlpha = star.shown;
  dot(x, y, 3.4 * size, '#fff');
  words(star.name, x, y + 28, { size: 15, align: 'center' });
  g.globalAlpha = 1;
}

// ---- a letter

// drawLetter answers whether it is still on its way.
function drawLetter({ from, to, said, done, since }) {
  const part = clamp((story.now - since) / (said ? 1.1 : 1.5), 0, 1), way = smooth(part), rise = sin(part * PI);
  const receiver = agents[to], small = view.scale * .16;
  let x, y, size = small;
  if (said) { // from what you say on the left
    const text = said.getBoundingClientRect(), end = at(receiver.x, receiver.y, 1.2);
    x = lerp(text.right, end[0], way);
    y = lerp(text.top, end[1], way) - rise * view.height * .16;
    size = lerp(20, small, way);
  } else {
    const sender = agents[from];
    [x, y] = at(lerp(sender.x, receiver.x, way), lerp(sender.y, receiver.y, way), 1.1 + rise * 1.1);
  }
  g.save();
  g.translate(x, y);
  g.rotate(sin(part * 6) * .25);
  block(-size, -size * 1.25, 2 * size, 2.5 * size, size * .25, '#fff');
  if (done) {
    g.strokeStyle = '#1b9a77';
    g.lineWidth = size * .38;
    g.lineCap = g.lineJoin = 'round';
    g.beginPath();
    g.moveTo(-size * .5, 0);
    g.lineTo(-size * .1, size * .45);
    g.lineTo(size * .55, -size * .5);
    g.stroke();
  } else {
    g.fillStyle = '#8fa0bd';
    for (const row of [-.7, -.1, .5]) g.fillRect(-size * .6, row * size, size * 1.2, size * .2);
  }
  g.restore();
  return part < 1;
}
