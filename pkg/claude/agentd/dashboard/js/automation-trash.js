import { h } from 'preact';
import { useLayoutEffect, useState } from 'preact/hooks';
import { registerResourceRemover } from './resource-dnd.js';

// Local and peer tables can show the same job ID simultaneously. Scope
// each trash handler to its mounted row, including its node-bound actions.
let nextRow = 0;

export function AutomationRow({ remove, ...props }) {
  const [id] = useState(() => String(++nextRow));
  useLayoutEffect(() => registerResourceRemover(`automation-row:${id}`, remove), [id, remove]);
  return h('tr', {
    ...props,
    draggable: true,
    'data-dnd-resource': JSON.stringify({ kind: 'automation-row', id }),
  });
}
