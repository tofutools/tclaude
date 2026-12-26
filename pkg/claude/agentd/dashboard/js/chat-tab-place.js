// chat-tab-place.js -- where a popover of the chat goes in the window, and what opens one.

export const EDGE = 8;

// placeFor is where a popover goes: below `at`, or above it, or as far down as it fits.
export function placeFor({ offsetWidth: width, offsetHeight: height }, at) {
  const { innerWidth, innerHeight } = globalThis;
  const top = at.y + height <= innerHeight - EDGE ? at.y : at.above - height >= EDGE ? at.above - height : Math.max(EDGE, innerHeight - EDGE - height);
  return { left: Math.max(EDGE, Math.min(at.x, innerWidth - EDGE - width)), top };
}
