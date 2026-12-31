import { h } from 'preact';
import { useCallback, useLayoutEffect, useRef } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { useDismissablePopover, useExclusivePopover } from './hover-popover.js';
import { StewardRosterPanel, useStewardRoster } from './steward-switch.js';

const html = htm.bind(h);

// The chip may be docked against any edge. Anchor its menu outside the
// transformed chip row so the viewport bounds apply even after a drag.
export function StewardDockMenu({ anchor, close, navigate, openAgent, alias, spot, fetchImpl }) {
  const panel = useRef(null);
  const reviewing = useRef(false);
  const model = useStewardRoster(true, fetchImpl);
  useExclusivePopover(panel, true, close, true);
  useDismissablePopover([anchor, panel], true, why => { if (!reviewing.current) close(why); }, { hold: () => true });
  useLayoutEffect(() => {
    const node = panel.current;
    const win = node.ownerDocument.defaultView;
    function place() {
      if (!anchor.current) return;
      const rect = anchor.current.getBoundingClientRect();
      const above = rect.top > win.innerHeight - rect.bottom;
      const room = above ? rect.top : win.innerHeight - rect.bottom;
      const width = node.offsetWidth;
      const left = rect.left < win.innerWidth / 2 ? rect.left : rect.right - width;
      Object.assign(node.style, {
        left: Math.max(8, Math.min(left, win.innerWidth - width - 8)) + 'px',
        top: above ? 'auto' : rect.bottom + 8 + 'px',
        bottom: above ? win.innerHeight - rect.top + 8 + 'px' : 'auto',
        maxHeight: Math.max(0, room - 16) + 'px',
      });
    }
    place();
    const observer = win.ResizeObserver && new win.ResizeObserver(place);
    observer?.observe(anchor.current.parentElement);
    win.addEventListener('resize', place);
    return () => {
      observer?.disconnect();
      win.removeEventListener('resize', place);
    };
  }, [spot]);
  useLayoutEffect(() => { panel.current.focus({ preventScroll: true }); }, []);
  const setReviewing = useCallback(value => { reviewing.current = value; }, []);
  const active = model.active;
  return html`<div class="ui-popover steward-dock-menu" ref=${panel} role="dialog" aria-label="Switch Steward" tabindex="-1">
    <div class="steward-dock-head">
      <span class="companion-avatar steward" aria-hidden="true">✦</span><strong>Steward</strong>
      ${navigate && html`<${Button} size="sm" variant="link" onClick=${() => { close(); navigate('/config/steward'); }}>Manage in Config<//>`}
      <${Button} size="sm" icon variant="ghost" aria-label="Close switcher" onClick=${() => close('escape')}>×<//>
    </div>
    <${StewardRosterPanel} model=${model} compact onDialogChange=${setReviewing} />
    <div class="steward-dock-foot">
      <span>Address: <code>steward</code>${alias && ' · ' + alias}</span>
      ${active && html`<${Button} size="sm" variant="link" onClick=${() => { close(); openAgent(active.agent_id); }}>Open ${active.name}<//>`}
    </div>
  </div>`;
}
