// stage.js -- the canvas, the light, and where a place in the house is in the picture.

import { css, lerp, mix, rgb } from './base.js';

let canvas;
export let g;

// paintOn says on which canvas everything is painted from now on.
export function paintOn(element) {
  canvas = element;
  g = canvas.getContext('2d');
}

// The picture's size, and where the house is in it: how many pixels a step has, and where its
// corner (0, 0, 0) is.
export const view = { width: 0, height: 0, scale: 1, x: 0, y: 0 };

export function resize(width, height) {
  const density = Math.min(devicePixelRatio || 1, 2);
  view.width = width;
  view.height = height;
  canvas.width = view.width * density;
  canvas.height = view.height * density;
  g.setTransform(density, 0, 0, density, 0, 0);
}

// ---- the camera's angle

// along.x, along.y and along.z are where one step in each direction goes in the picture.
export const along = {};
const STRETCH = Math.sqrt(1.5), PITCH = Math.asin(1 / Math.sqrt(3));

// turn goes from the view into the corner (0) to the one straight at the back wall (1).
export function turn(part) {
  const side = Math.PI / 4 * (1 - part), down = Math.sin(PITCH * (1 - part));
  along.x = [STRETCH * Math.cos(side), STRETCH * Math.sin(side) * down];
  along.y = [-STRETCH * Math.sin(side), STRETCH * Math.cos(side) * down];
  along.z = -STRETCH * Math.cos(PITCH * (1 - part));
}
turn(0);

export const project = (x, y, z = 0) => [x * along.x[0] + y * along.y[0], x * along.x[1] + y * along.y[1] + z * along.z];
export const at = (x, y, z) => { const [px, py] = project(x, y, z); return [px * view.scale + view.x, py * view.scale + view.y]; };

// ---- the light

const DARK = rgb('#141d47');

// light is how brightly the rooms are lit, from 0 to 1.
export const sky = { light: 1 };
export const isDark = () => sky.light < .5;
export const lit = (hex, shade = 1) => css(mix(DARK, rgb(hex).map((value) => value * shade), lerp(.22, 1, sky.light)));

// ---- shapes

// flat fills the shape between places in the house.
export function flat(places, fill) {
  g.beginPath();
  for (const place of places) g.lineTo(...at(...place));
  g.closePath();
  g.fillStyle = fill;
  g.fill();
}

// block fills a rounded one in the picture's pixels.
export function block(x, y, width, height, radius, fill) {
  g.beginPath();
  if (g.roundRect) g.roundRect(x, y, width, height, radius); else g.rect(x, y, width, height); // older browsers
  g.fillStyle = fill;
  g.fill();
}

export function dot(x, y, radius, fill) {
  g.beginPath();
  g.arc(x, y, radius, 0, 7);
  g.fillStyle = fill;
  g.fill();
}

// glow fills a circle that fades out. stops are [part of the radius, colour].
export function glow(x, y, radius, stops, inner = 0) {
  const fill = g.createRadialGradient(x, y, inner, x, y, radius);
  for (const stop of stops) fill.addColorStop(...stop);
  g.fillStyle = fill;
  g.fillRect(x - radius, y - radius, 2 * radius, 2 * radius);
}

export function words(text, x, y, { size, weight = 700, align = 'left', baseline = 'top', fill }) {
  g.font = `${weight} ${size}px "Familjen Grotesk", sans-serif`;
  g.textAlign = align;
  g.textBaseline = baseline;
  if (fill) g.fillStyle = fill;
  g.fillText(text, x, y);
}

// onWall has draw paint on a wall that faces us, from the place on, in steps instead of pixels.
export function onWall(x, y, z, draw) {
  const [px, py] = at(x, y, z), { scale } = view;
  g.save();
  g.transform(along.x[0] * scale, along.x[1] * scale, 0, -along.z * scale, px, py);
  draw();
  g.restore();
}
