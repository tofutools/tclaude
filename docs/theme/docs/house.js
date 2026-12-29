// house.js -- a small picture of the house in a page of the docs. It moves only while something
// changes and then stands still, so that one can read beside it. There can be several on a page,
// but the house is one: when a picture begins, the one before it goes to its end at once.

import { still } from '../house/base.js';
import { addAgent, agents, away, live, moveIn, neededWidth, rooms } from '../house/world.js';
import { at, flat, g, paintOn, project, resize, view } from '../house/stage.js';
import { drawAgent, drawRoom, eye } from '../house/rooms.js';

addAgent('cleo too', '#1b9a77'); // cleo works for two teams in "Your organization changes"

const SETTLES = 3.4; // seconds
let running = null;

// picture shows the house on a canvas. margin is around it in pixels, scale the largest one, and
// names from which scale on the agents have theirs. painted is called after each frame.
export function picture(canvas, { margin = 4, scale = 78, names = 18, painted = () => {} } = {}) {
  let scene = null, marked = null, camera = null, last = 0, until = 0, frame = 0;

  function measure() {
    const { width, height } = canvas.getBoundingClientRect();
    if (!width) return false;
    paintOn(canvas);
    resize(width, height);
    return true;
  }

  // wanted is the camera that has the whole house in the picture.
  function wanted() {
    const corners = Object.values(rooms).filter((room) => room.here).flatMap((room) => {
      const { x, y, depth } = room, right = x + neededWidth(room), front = y + depth;
      return [project(x, y, 1.7), project(right, y, 1.5), project(x, front, 1.2), project(right, front, -.95)];
    });
    const xs = corners.map(([x]) => x), ys = corners.map(([, y]) => y);
    const [left, right, top, bottom] = [Math.min(...xs), Math.max(...xs), Math.min(...ys), Math.max(...ys)];
    const size = Math.min((view.width - 2 * margin) / (right - left), (view.height - 2 * margin) / (bottom - top), scale);
    return { scale: size, x: view.width / 2 - (left + right) / 2 * size, y: view.height / 2 - (top + bottom) / 2 * size };
  }

  // step moves everything on by some seconds, or to its end.
  function step(seconds) {
    const ease = (speed) => (still || seconds === Infinity ? 1 : 1 - Math.exp(-seconds * speed));
    for (let i = 0; i < (ease(1) === 1 ? 3 : 1); i++) live(eye.now, ease); // agents wait for their room
    for (const room of Object.values(rooms)) room.walls += ((scene.walls === room.name ? 1 : 0) - room.walls) * ease(4);
    const to = wanted(), part = ease(2.6);
    camera ??= to;
    for (const key of ['scale', 'x', 'y']) camera[key] += (to[key] - camera[key]) * part;
    Object.assign(view, camera);
  }

  function paint() {
    eye.names = names;
    g.clearRect(0, 0, view.width, view.height);
    Object.values(rooms).filter((room) => room.shown > .01).sort((a, b) => a.x + a.y - b.x - b.y).forEach(drawRoom);
    for (const agent of Object.values(agents)) if (agent.shown > .01 && away(agent)) drawAgent(agent, 0, 1);
    if (marked) outline(rooms[marked]);
    painted();
  }

  function move(ms) {
    frame = 0;
    const now = ms / 1000;
    eye.now = now;
    step(Math.min(.05, Math.max(0, now - last)));
    last = now;
    paint();
    if (now < until) frame = requestAnimationFrame(move);
  }

  function run(seconds) {
    if (running !== self) {
      running?.finish();
      running = self;
      if (!measure()) return;
      furnish();
      camera = null;
      step(Infinity);
    }
    until = performance.now() / 1000 + seconds;
    if (!frame) { last = performance.now() / 1000; frame = requestAnimationFrame(move); }
  }

  function furnish() {
    moveIn(scene.teams);
    for (const room of Object.values(rooms)) room.asleep = !!scene.asleep?.includes(room.name);
    for (const agent of Object.values(agents)) {
      agent.asleep = agent.here && rooms[agent.room].asleep && !scene.awake?.includes(agent.name);
      agent.asks = scene.asks === agent.name;
      agent.label = scene.names?.[agent.name];
    }
  }

  const self = {
    // show goes to a scene (scenes.js), at once or by moving there.
    show(next, atOnce = still) {
      if (atOnce || !scene) {
        if (running !== self) running?.finish();
        running = self;
        scene = next;
        camera = null;
        if (!measure()) return;
        furnish();
        step(Infinity);
        paint();
        return;
      }
      if (running !== self) run(0);
      scene = next;
      furnish();
      run(SETTLES);
    },
    // mark outlines a room. walls has glass around one.
    mark(room, walls) {
      marked = room;
      if (scene) scene = { ...scene, walls };
      run(1.4);
    },
    // again paints once more: the font has come, or the size is another.
    again() { if (scene && running === self) self.show(scene, true); },
    finish() {
      if (!frame) return;
      cancelAnimationFrame(frame);
      frame = 0;
      step(Infinity);
      paint();
    },
  };
  return self;
}

const floor = ({ x, y, width, depth }) => [[x, y, 0], [x + width, y, 0], [x + width, y + depth, 0], [x, y + depth, 0]];

function outline(room) {
  g.globalAlpha = 1;
  flat(floor(room), 'rgba(255, 154, 61, .18)');
  g.lineWidth = 3;
  g.lineJoin = 'round';
  g.strokeStyle = '#ff9a3d';
  g.stroke();
}

// roomAt is the room that a place in the picture belongs to, with its walls.
export function roomAt(px, py) {
  const inside = (corners) => {
    let within = false;
    corners.map((corner) => at(...corner)).forEach(([x1, y1], i, all) => {
      const [x2, y2] = all.at(i - 1);
      if ((y1 > py) !== (y2 > py) && px < (x2 - x1) * (py - y1) / (y2 - y1) + x1) within = !within;
    });
    return within;
  };
  const front = Object.values(rooms).filter((room) => room.here).sort((a, b) => b.x + b.y - a.x - a.y);
  return front.find(({ x, y, width, depth }) => inside([[x, y, 1.45], [x + width, y, 1.45], [x + width, y, 0], [x + width, y + depth, 0], [x, y + depth, 0], [x, y + depth, 1.45]]))?.name;
}
