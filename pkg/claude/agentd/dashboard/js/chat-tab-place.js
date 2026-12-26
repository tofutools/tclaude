// chat-tab-place.js -- where a popover of the chat goes in the window, and what opens one.

export const EDGE = 8;

// besidePanel is the place for the card of a member: at the left of the panel, so that it
// covers no row. Null for what is not in the panel.
export function besidePanel(element) {
  const panel = element.closest('.chat-members');
  return panel && { right: panel.getBoundingClientRect().left - 4, y: element.getBoundingClientRect().top };
}

// placeFor is where a popover goes: below `at`, or above it, or as far down as it fits. With
// at.right it ends there and is as high as at.y.
export function placeFor({ offsetWidth: width, offsetHeight: height }, at) {
  const { innerWidth, innerHeight } = globalThis;
  if (at.right !== undefined) return { left: Math.max(EDGE, at.right - width), top: Math.max(EDGE, Math.min(at.y, innerHeight - EDGE - height)) };
  const top = at.y + height <= innerHeight - EDGE ? at.y : at.above - height >= EDGE ? at.above - height : Math.max(EDGE, innerHeight - EDGE - height);
  return { left: Math.max(EDGE, Math.min(at.x, innerWidth - EDGE - width)), top };
}
