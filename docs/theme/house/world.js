// world.js -- the rooms of the house and the agents in them. One step along x or y is about an
// agent's width; x goes along the back wall, y towards us, and z up.

import { lerp } from './base.js';

const ROOMS = {
  webshop: { x: 0, y: 0, depth: 2.7, floor: '#f3c98b', wall: '#fbe6c5' },
  search: { x: 6.5, y: 0, depth: 2.7, floor: '#9fd0c4', wall: '#d8eee7' },
  'summer-sale': { x: 0, y: 3.5, depth: 2.7, floor: '#f0a08c', wall: '#fbd9cf' },
  'mobile-app': { x: 6.5, y: 3.5, depth: 2.7, floor: '#b9b5e6', wall: '#e3e1f8' },
};

export const COLOURS = {
  ada: '#ef7d12', ben: '#2f6fde', cleo: '#1b9a77', dora: '#ef7d12', eli: '#8a4fd3',
  finn: '#d43d5e', gia: '#c98a00', ivy: '#1497a8', jon: '#d6508f',
};

// here: whether the room is there now. shown goes to 1 or 0 after it, width to what its seats need,
// and dim to 1 in a room that sleeps. walls: how much of the glass in front is there.
export const rooms = Object.fromEntries(Object.entries(ROOMS).map(([name, room]) => [name,
  { ...room, name, here: false, shown: 0, width: 2.5, seats: 1, asleep: false, dim: 0, walls: 0 }]));

// x and y are where an agent stands, room and slot where it belongs. facing goes to 1 when it turns
// to us, which it does until greets, a time of the clock. mark is a sign over its head: [text, colour].
// label is what it is called when that isn't its name.
export const agents = {};
export function addAgent(name, colour) {
  COLOURS[name] = colour;
  agents[name] = { name, here: false, shown: 0, x: 0, y: 0, room: null, slot: 0, facing: 0, greets: 0, asks: false, asleep: false, mark: null, seed: Object.keys(agents).length * 1.7 };
}
for (const [name, colour] of Object.entries(COLOURS)) addAgent(name, colour);

export const seat = (room, slot) => ({ x: rooms[room].x + 1 + slot * 1.75, y: rooms[room].y + .55 });
const STANDS = .72; // so far in front of its desk

// place is where an agent goes.
export const place = (agent) => { const { x, y } = seat(agent.room, agent.slot); return { x, y: y + STANDS }; };
export const neededWidth = (room) => .75 + room.seats * 1.75;

// away: on its way from another room, in none.
export const away = (agent) => { const to = place(agent); return agent.here && Math.hypot(to.x - agent.x, to.y - agent.y) > 1.2; };

// moveIn has the house as teams says: { room: [names] }. Who is in none of them goes.
export function moveIn(teams) {
  for (const room of Object.values(rooms)) {
    room.here = !!teams[room.name];
    if (room.here) room.seats = teams[room.name].length;
  }
  for (const agent of Object.values(agents)) agent.here = false;
  for (const [room, names] of Object.entries(teams)) {
    names.forEach((name, slot) => {
      const agent = agents[name], to = seat(room, slot);
      if (agent.shown < .02) { // a clone comes from ada's desk, anybody else from outside
        const from = name === 'dora' ? seat('webshop', 0) : { x: to.x + .4, y: rooms[room].y + rooms[room].depth + 1.2 };
        agent.x = from.x;
        agent.y = from.y + .7;
      }
      Object.assign(agent, { room, slot, here: true });
    });
  }
}

// live moves everything a bit on its way. ease(speed) is how much of the way it goes in this frame.
export function live(now, ease) {
  const side = Math.max(6.5, neededWidth(rooms.webshop) + .8); // the rooms at the right make way for the webshop
  for (const name of ['search', 'mobile-app']) rooms[name].x = rooms[name].shown < .02 ? side : lerp(rooms[name].x, side, ease(4));
  for (const room of Object.values(rooms)) {
    room.shown = lerp(room.shown, room.here ? 1 : 0, ease(room.here ? 3.4 : 2.6));
    room.width = room.shown < .02 ? neededWidth(room) : lerp(room.width, neededWidth(room), ease(4));
    room.dim = lerp(room.dim, room.asleep ? 1 : 0, ease(1.6));
  }
  for (const agent of Object.values(agents)) {
    if (agent.room && (!agent.here || rooms[agent.room].shown > .75)) agent.shown = lerp(agent.shown, agent.here ? 1 : 0, ease(agent.here ? 6 : 7));
    agent.facing = lerp(agent.facing, !agent.asleep && (agent.asks || agent.mark || now < agent.greets) ? 1 : 0, ease(9));
    if (agent.here && agent.shown > .3) {
      const to = place(agent);
      agent.x = lerp(agent.x, to.x, ease(2.6));
      agent.y = lerp(agent.y, to.y, ease(2.6));
    }
  }
}
