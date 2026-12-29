// rooms.js -- paints a room and the agents in it. All places are in steps of the house, and all sizes
// of an agent in parts of its unit, so that everything grows with the picture.

import { clamp, css, lerp, smooth, still } from './base.js';
import { agents, away, COLOURS, place, seat } from './world.js';
import { at, block, dot, flat, g, glow, isDark, lit, onWall, sky, view, words } from './stage.js';

const { sin, floor, max, PI } = Math;
const NOTES = ['#ffb35c', '#8fb7ff', '#7fd8a8', '#f39ab0'];
const CODE = ['#7fe0a4', '#8fb7ff', '#dbe4f5', '#ffb35c'];

// A screen's size, how far it is behind the middle of its desk and above the table, and its edge.
export const SCREEN = { width: .96, height: .66, back: .12, above: .1, edge: .04 };

// How one looks at the house. now: seconds, the same for all that is drawn in one frame. on: the
// agent whose screen one goes to, near: how far one is on the way, from 0 to 1, and reads: whether
// that screen shows real words. names: from which scale on the agents' names can be read.
export const eye = { now: 0, on: '', near: 0, reads: false, names: 44 };

// ---- a room

export function drawRoom(room) {
  const light = sky.light;
  sky.light *= 1 - room.dim * .82;
  const { x, y, depth, shown } = room, right = x + room.width, front = y + depth;
  const z = (shown - 1) * 2.2, top = z + 1.45 * shown, below = z - .32; // it rises to its place
  g.globalAlpha = clamp(shown * 1.4, 0, 1);

  const ground = z - .95;
  flat([[x + .2, front, ground], [right + .3, front, ground], [right + .3, y + .2, ground], [x + .2, y + .2, ground]], css([2, 5, 20], .32));
  flat([[x, front, z], [right, front, z], [right, front, below], [x, front, below]], lit(room.floor, .72));
  flat([[right, y, z], [right, front, z], [right, front, below], [right, y, below]], lit(room.floor, .58));
  flat([[x, y, z], [right, y, z], [right, front, z], [x, front, z]], lit(room.floor));
  flat([[x, y, z], [right, y, z], [right, y, top], [x, y, top]], lit(room.wall));
  flat([[x, y, z], [x, front, z], [x, front, top], [x, y, top]], lit(room.wall, .88));
  drawBoard(room, z, top - z);

  onWall(x + .16, y, top - .1, () => {
    g.globalAlpha *= isDark() ? .95 : .8;
    words(`# ${room.name}`, 0, 0, { size: .3, fill: isDark() ? '#ffe6bd' : lit('#15233b') });
  });

  const inside = Object.values(agents).filter((agent) => agent.shown > .01 && agent.room === room.name).sort((a, b) => a.x + a.y - b.x - b.y);
  for (const agent of inside) drawDesk(agent, room, z);
  for (const agent of inside) if (!away(agent)) drawAgent(agent, z, shown);
  if (room.walls > .01) drawGlass(room, z, top);
  g.globalAlpha = 1;
  sky.light = light;
}

// The glass in front, for what the agents in the room can't get out of.
function drawGlass({ x, y, depth, width, shown, walls }, z, top) {
  const right = x + width, front = y + depth, high = lerp(z, top, walls), pane = css([190, 225, 255], .16);
  g.globalAlpha = walls * shown;
  flat([[x, front, z], [right, front, z], [right, front, high], [x, front, high]], pane);
  flat([[right, y, z], [right, front, z], [right, front, high], [right, y, high]], pane);
  g.strokeStyle = css([225, 240, 255], .85);
  g.lineWidth = max(1, view.scale * .018);
  g.beginPath();
  for (const [from, to] of [[[x, front, high], [right, front, high]], [[right, front, high], [right, y, high]], [[right, front, z], [right, front, high]], [[x, front, z], [x, front, high]], [[right, y, z], [right, y, high]]]) {
    g.moveTo(...at(...from));
    g.lineTo(...at(...to));
  }
  g.stroke();
}

// The task board on the side wall, whose notes wander from column to column.
function drawBoard(room, z, height) {
  const patch = (left, low, wide, high, fill) => {
    const a = room.y + 2.35 - left * 1.75, b = a - wide * 1.75;
    const c = z + height * lerp(.3, .86, low), d = z + height * lerp(.3, .86, low + high);
    flat([[room.x, a, c], [room.x, b, c], [room.x, b, d], [room.x, a, d]], fill);
  };
  patch(0, 0, 1, 1, lit('#ffffff'));
  for (const line of [1 / 3, 2 / 3]) patch(line - .006, .06, .012, .88, lit('#c3ccdc'));
  for (let i = 0; i < 6; i++) {
    const way = still ? i % 3 : (eye.now * .09 + i * .53 + room.x) % 3; // the last bit of each column is the move to the next
    const column = floor(way), moved = clamp((way - column - .85) / .15, 0, 1);
    if (column === 2 && moved > 0) continue;
    patch((column + moved) / 3 + .04, .7 - (i % 3) * .29, .24, .2, lit(NOTES[i % 4]));
  }
}

const WOOD = '#fffaf0', TABLE = .58; // its height

function drawDesk(agent, room, z) {
  const { x, y } = seat(agent.room, agent.slot), top = z + TABLE, under = top - .09;
  const left = x - .62, right = x + .62, back = y - .3, front = y + .32;
  g.globalAlpha = clamp(agent.shown * room.shown, 0, 1);
  flat([[left, back, top], [right, back, top], [right, front, top], [left, front, top]], lit(WOOD));
  flat([[left, front, top], [right, front, top], [right, front, under], [left, front, under]], lit(WOOD, .8));
  flat([[right, back, top], [right, front, top], [right, front, under], [right, back, under]], lit(WOOD, .68));
  for (const [dx, dy] of [[-.58, .28], [.54, .28], [.54, -.26]]) flat([[x + dx, y + dy, under], [x + dx + .05, y + dy, under], [x + dx + .05, y + dy, z], [x + dx, y + dy, z]], lit(WOOD, .6));

  // The screen shines in the dark.
  const shine = (1 - sky.light) * .75 * (1 - room.dim);
  if (shine > .05) glow(...at(x, y + .3, top + .25), view.scale * 1.35, [[0, css([150, 205, 255], shine * .55)], [1, css([150, 205, 255], 0)]]);
  const wall = y - SCREEN.back, low = top + SCREEN.above, high = low + SCREEN.height, half = SCREEN.width / 2;
  const { edge } = SCREEN;
  flat([[x - half - edge, wall, low - edge], [x + half + edge, wall, low - edge], [x + half + edge, wall, high + edge], [x - half - edge, wall, high + edge]], '#1a2745');
  flat([[x + half + edge, wall, low - edge], [x + half + edge, wall - .07, low - edge], [x + half + edge, wall - .07, high + edge], [x + half + edge, wall, high + edge]], '#0f1931');
  flat([[x - half, wall, low], [x + half, wall, low], [x + half, wall, high], [x - half, wall, high]], agent.asks ? '#ffc46b' : '#0c1322');
  onWall(x - .43, wall, high - .06, () => {
    if (agent.asks) { words('?', .33, .02, { size: .5, fill: '#1a2745' }); return; }
    if (agent.asleep || (agent.name === eye.on && eye.reads)) return; // the real words are on that one (home/terminal.js)
    const lines = still ? 0 : eye.now * .6, first = floor(lines + agent.seed), off = still ? 0 : (lines + agent.seed) % 1;
    for (let i = 0; i < 6; i++) {
      const n = first + i;
      g.fillStyle = CODE[n % 4];
      g.fillRect(((n * 13) % 3) * .05, clamp((i - off) * .098, 0, .56), .2 + ((n * 37 + agent.seed * 10) % 50) / 90, .034);
    }
  });
}

// ---- an agent

export function drawAgent(agent, z, shown) {
  const { now } = eye, { asleep, asks, seed, facing } = agent;
  const to = place(agent), walks = Math.hypot(to.x - agent.x, to.y - agent.y) > .06;
  const bob = still ? 0 : walks ? Math.abs(sin(now * 9)) * .07 : sin(now * 2.2 + seed) * .012;
  const aside = agent.name === eye.on ? smooth(eye.near / .55) * .95 : 0; // it makes room for us
  const [x, floorY] = at(agent.x + aside, agent.y, z), unit = view.scale * .92, y = floorY - bob * unit;
  const colour = lit(COLOURS[agent.name]), dark = lit(COLOURS[agent.name], .72);
  const box = (left, up, width, height, radius, fill) => block(x + left * unit, y - up * unit, width * unit, height * unit, radius * unit, fill);
  const line = (width, ...points) => {
    g.strokeStyle = dark;
    g.lineWidth = width * unit;
    g.lineCap = 'round';
    g.beginPath();
    points.forEach(([px, up], i) => (i % 2 ? g.lineTo(x + px * unit, y - up * unit) : g.moveTo(x + px * unit, y - up * unit)));
    g.stroke();
  };
  const alpha = clamp(agent.shown * shown, 0, 1);
  g.globalAlpha = alpha;

  g.beginPath();
  g.ellipse(x, floorY, unit * .27, unit * .11, 0, 0, 7);
  g.fillStyle = css([10, 18, 48], .22);
  g.fill();
  box(-.16, .14, .11, .15, .04, dark);
  box(.05, .14, .11, .15, .04, dark);
  // Its arms type, or one is raised.
  const types = !still && !asleep && !asks && !walks ? sin(now * 14 + seed) * .02 : 0;
  const waves = still ? 0 : sin(now * 6) * .05;
  line(.085, [.21, .42], facing > .5 && asks ? [.36 + waves, .82] : [.33, .5 + types], [-.21, .42], [-.27, .27 - types]);
  box(-.22, .54, .44, .44, .13, colour);
  line(.03, [0, .94], [0, 1.05]);
  dot(x, y - 1.08 * unit, .045 * unit, asks ? '#ffb02e' : asleep ? '#56648f' : '#59dd8c');
  box(-.27, .95, .54, .42, .15, lit('#ffffff'));

  if (facing > .05) {
    g.globalAlpha = alpha * facing;
    box(-.2 * facing, .87, .4 * facing, .25, .1, '#15233b');
    const blinks = !still && (now + seed) % 3.7 < .12;
    g.fillStyle = '#ffd89b';
    for (const eye of [-.085, .085]) {
      g.beginPath();
      g.ellipse(x + eye * unit * facing, y - .745 * unit, .033 * unit, (blinks ? .006 : .045) * unit, 0, 0, 7);
      g.fill();
    }
    g.globalAlpha = alpha;
  } else {
    for (const up of [.82, .74]) box(-.1, up, .2, .04, .02, lit('#c3ccdc'));
  }

  const near = eye.near >= .08;
  if (view.scale > eye.names && !near) words(agent.label ?? agent.name, x, floorY + .1 * unit, { size: clamp(view.scale * .19, 12, 18), align: 'center', fill: isDark() ? '#fff' : '#15233b' });
  if (asks) {
    const float = still ? 0 : sin(now * 3) * .04;
    box(-.04, 1.75 - float, .6, .5, .16, '#ffb02e');
    words('?', x + .26 * unit, y - (1.48 - float) * unit, { size: .38 * unit, align: 'center', baseline: 'middle', fill: '#1b1002' });
  } else if (agent.greets > now && !near) {
    box(.02, 1.62, .62, .4, .15, lit('#ffffff'));
    for (let i = 0; i < 3; i++) dot(x + (.17 + i * .16) * unit, y - (1.42 + (still ? 0 : max(0, sin(now * 9 - i)) * .06)) * unit, .045 * unit, '#ef7d12');
  }
  if (agent.mark) {
    const [text, fill] = agent.mark;
    box(-.02, 1.7, .52, .5, .25, fill);
    words(text, x + .24 * unit, y - 1.43 * unit, { size: .36 * unit, align: 'center', baseline: 'middle', fill: '#fff' });
  }
  if (asleep) {
    for (const later of [0, .5]) {
      const part = still ? .5 : (now * .35 + seed + later) % 1;
      g.globalAlpha = sin(part * PI) * .8 * agent.shown;
      words('z', x + (.25 + part * .2) * unit, y - (1 + part * .6) * unit, { size: .3 * unit, baseline: 'middle', fill: '#dfe6ff' });
    }
  }
}
