import { h, render } from 'preact';
import { useBackLayer } from './back-layers.js';
import { useEffect, useLayoutEffect, useRef } from 'preact/hooks';
import htm from 'htm';
import { isWizardActive } from './slop.js';
import {
  COMMAND_PALETTE_OPEN_EVENT,
  COMMANDS_CHANGED_EVENT,
  isCommandPaletteShortcut,
} from './command-registry.js';
import { visiblePageSize } from './list-viewport.js';
import { matchesShortcut, shortcutText, withShortcut } from './keybindings.js';
import { Keys } from './shortcut-keys.js';

const html = htm.bind(h);

export const DEFAULT_PLACEHOLDER =
  'Type a command…  (hide all windows · focus an agent · go to a tab · spawn…)';
// Where the chat's commands lead, a bare name is enough.
const CHAT_PLACEHOLDER = 'Type a name, a channel or a command…';
const WIZARD_CHAT_PLACEHOLDER = 'Name a hero, a parley or a spell…';
const placeholderFor = (wizard, inTheChat) => (inTheChat
  ? (wizard ? WIZARD_CHAT_PLACEHOLDER : CHAT_PLACEHOLDER)
  : (wizard ? WIZARD_PLACEHOLDER : DEFAULT_PLACEHOLDER));
export const WIZARD_PLACEHOLDER =
  'Speak an incantation…  (banish a hero · scry a tab · summon…)';
export const WIZARD_EMPTY = 'No such incantation in this tome';
export const PROCESS_NODE_CHOOSER_SELECTOR = '.process-node-chooser';
export const PALETTE_BLOCKING_OVERLAY_SELECTOR =
  `.modal-overlay.show, .manage-overlay.show, ${PROCESS_NODE_CHOOSER_SELECTOR}`;

export function isCommandPaletteShortcutTarget(target) {
  const element = target?.nodeType === 1 ? target : target?.parentElement;
  if (!element) return false;
  const tag = String(element.tagName || '').toUpperCase();
  if (['INPUT', 'TEXTAREA', 'SELECT'].includes(tag)) return true;
  if (element.isContentEditable) return true;
  return !!element.closest?.('[contenteditable]:not([contenteditable="false"]), [role="textbox"], .cm-editor, .monaco-editor');
}

// inChat: the chat's fields leave the keys to the palette, and so do the dialogs over it. The
// browser would take them for its own search.
function inChat(target, doc) {
  const element = target?.nodeType === 1 ? target : target?.parentElement;
  if (element?.closest?.('.chat-tab')) return true;
  return !!doc.querySelector('nav [data-tab="chat"].active') && !!element?.closest?.('.modal-overlay');
}

export function PaletteLauncher({ state, snapshot, documentRef = document }) {
  const terminalShortcutEnabled =
    !!snapshot?.value?.terminal_command_palette_shortcut_enabled;
  useEffect(() => {
    const onKeyDown = (event) => {
      const chat = inChat(event.target, documentRef);
      // Keys that are held down, or that end a composition, open nothing.
      if (chat && matchesShortcut(event, 'palette') && (event.repeat || event.isComposing)) { event.preventDefault(); return; }
      if (!isCommandPaletteShortcut(event)) return;
      // An anchored graph chooser is dialog state even though it deliberately
      // does not use the full-screen modal overlay. Claim the shortcut there
      // so the browser and global palette cannot steal it from the chooser.
      if (!state.open.value && documentRef.querySelector(PROCESS_NODE_CHOOSER_SELECTOR)) {
        event.preventDefault();
        return;
      }
      // Ctrl/Cmd-K belongs to inputs and embedded editors while the palette is
      // closed. Once open, its own input intentionally keeps the toggle-close
      // behavior.
      if (!state.open.value && !chat && isCommandPaletteShortcutTarget(event.target)) return;
      event.preventDefault();
      if (state.open.value) {
        state.close();
        return;
      }
      // Do not stack the launcher over a form or management dialog. The
      // palette's own closed overlay is present but lacks .show, so it does not
      // block itself.
      if (documentRef.querySelector(PALETTE_BLOCKING_OVERLAY_SELECTOR)) return;
      state.show();
    };
    const onOpenRequest = (event) => {
      if (event.detail?.source === 'terminal' && !terminalShortcutEnabled) return;
      if (state.open.value) return;
      if (documentRef.querySelector(PALETTE_BLOCKING_OVERLAY_SELECTOR)) return;
      // A cancelable request comes from xterm's custom-key hook. Claiming it
      // tells that hook not to forward Ctrl-K to the PTY.
      event.preventDefault();
      state.show();
    };
    documentRef.addEventListener('keydown', onKeyDown);
    documentRef.addEventListener(COMMAND_PALETTE_OPEN_EVENT, onOpenRequest);
    return () => {
      documentRef.removeEventListener('keydown', onKeyDown);
      documentRef.removeEventListener(COMMAND_PALETTE_OPEN_EVENT, onOpenRequest);
    };
  }, [documentRef, state, terminalShortcutEnabled]);

  return html`
    <button data-ui-exempt id="command-palette-btn" type="button"
      aria-label=${withShortcut('Open the command palette', 'palette')} aria-haspopup="dialog"
      title="Command palette — a keyboard launcher (${shortcutText('palette')}) to search and run dashboard actions: hide / focus all (or a group's, or one agent's) windows, jump to a tab, spawn an agent. Type to filter, ↑/↓ to pick, Enter to run."
      onClick=${state.show}>🔍</button>
  `;
}

export function PaletteOverlay({
  state,
  documentRef = document,
  wizardActive = isWizardActive,
}) {
  const inputRef = useRef(null);
  const listRef = useRef(null);
  const lastFocusRef = useRef(null);
  const wasOpenRef = useRef(false);
  const current = state.view.value;
  const wizard = wizardActive();

  const restoreFocus = () => {
    const previous = lastFocusRef.current;
    lastFocusRef.current = null;
    if (!previous || typeof previous.focus !== 'function') return;
    try { previous.focus(); } catch (_) { /* trigger was re-rendered away */ }
  };

  // Focus is Preact-owned along with visibility. Capture only on the closed →
  // open edge, and return it on every close edge (hotkey, Escape, backdrop, or
  // command execution). useLayoutEffect keeps the transition imperceptible.
  useLayoutEffect(() => {
    if (current.open && !wasOpenRef.current) {
      lastFocusRef.current = documentRef.activeElement;
      inputRef.current?.focus();
    } else if (!current.open && wasOpenRef.current) {
      restoreFocus();
    }
    wasOpenRef.current = current.open;
  }, [current.open, documentRef]);

  // Keep the active option visible after keyboard and mouse selection. The
  // guard accommodates DOM shims and a row removed by a concurrent render.
  useLayoutEffect(() => {
    if (!current.open || !current.commands.length) return;
    const active = listRef.current?.querySelector(`#palette-opt-${current.selected}`);
    if (typeof active?.scrollIntoView === 'function') active.scrollIntoView({ block: 'nearest' });
  }, [current.commands, current.open, current.selected]);

  useEffect(() => {
    const onWizard = () => {
      if (state.open.value) state.rebuild();
    };
    const onChanged = () => state.refresh?.();
    documentRef.addEventListener('tclaude:wizard', onWizard);
    documentRef.addEventListener(COMMANDS_CHANGED_EVENT, onChanged);
    return () => {
      documentRef.removeEventListener('tclaude:wizard', onWizard);
      documentRef.removeEventListener(COMMANDS_CHANGED_EVENT, onChanged);
    };
  }, [documentRef, state]);

  // If the whole island is torn down while open (pagehide or mount rollback),
  // do not strand focus in a detached input.
  useEffect(() => () => {
    if (wasOpenRef.current) restoreFocus();
  }, []);

  const runSelected = () => state.runSelected({ beforeRun: restoreFocus });
  useBackLayer(current.open, () => state.close());
  const onInputKeyDown = (event) => {
    switch (event.key) {
      case 'ArrowDown': event.preventDefault(); state.move(1); break;
      case 'ArrowUp': event.preventDefault(); state.move(-1); break;
      case 'PageDown': event.preventDefault(); state.movePage(1,
        visiblePageSize(listRef.current, '.palette-item')); break;
      case 'PageUp': event.preventDefault(); state.movePage(-1,
        visiblePageSize(listRef.current, '.palette-item')); break;
      case 'Enter': event.preventDefault(); runSelected(); break;
      case 'Escape': event.preventDefault(); state.close(); break;
      default: break;
    }
  };
  const dismissBackdrop = (event) => {
    if (event.currentTarget === event.target) state.close();
  };
  const activeDescendant = current.commands.length ? `palette-opt-${current.selected}` : null;

  return html`
    <div class=${`modal-overlay palette-overlay${current.open ? ' show' : ''}`}
      id="command-palette-modal" onClick=${dismissBackdrop}>
      <div class="palette-box" role="dialog" aria-modal="true" aria-label="Command palette">
        <div class="palette-title" aria-hidden="true">📖 The Spellbook</div>
        <input id="palette-input" ref=${inputRef} type="text" autocomplete="off" spellcheck="false"
          role="combobox" aria-expanded="true" aria-controls="palette-list" aria-autocomplete="list"
          aria-activedescendant=${activeDescendant}
          placeholder=${placeholderFor(wizard, current.commands.some((command) => command.lead))}
          value=${current.query}
          onInput=${(event) => state.setQuery(event.currentTarget.value)}
          onKeyDown=${onInputKeyDown} />
        <div id="palette-list" ref=${listRef} class="palette-list" role="listbox" aria-label="Commands">
          ${current.commands.length ? current.commands.map((command, index) => html`
            <div key=${`${command.label}\u0000${index}`}
              class=${`palette-item${index === current.selected ? ' selected' : ''}${command.enabled === false ? ' disabled' : ''}${command.recent ? ' recent' : ''}${command.recentLast ? ' recent-last' : ''}`}
              data-idx=${index} id=${`palette-opt-${index}`} role="option"
              aria-selected=${index === current.selected ? 'true' : 'false'}
              aria-disabled=${command.enabled === false ? 'true' : 'false'}
              onMouseMove=${() => state.setSelected(index)}
              onClick=${() => { state.setSelected(index); runSelected(); }}>
              <span class="palette-ico">${command.icon || '•'}</span>
              <span class="palette-label">${command.label}</span>
              ${command.recent ? html`<span class="palette-recent-tag" title="Recently run">recent</span>` : null}
              ${command.shortcut ? html`<${Keys} id=${command.shortcut} />` : null}
              ${command.enabled === false || command.hint ? html`<span class="palette-hint">${command.enabled === false ? command.disabledReason || 'Unavailable' : command.hint}</span>` : null}
            </div>
          `) : html`<div class="ui-empty-block">${wizard ? WIZARD_EMPTY : 'No matching commands'}</div>`}
        </div>
        <div class="palette-foot">
          <span><kbd>↑</kbd><kbd>↓</kbd> navigate</span>
          <span><kbd>PgUp</kbd><kbd>PgDn</kbd> jump</span>
          <span><kbd>↵</kbd> run</span>
          <span><kbd>esc</kbd> close</span>
        </div>
      </div>
    </div>
  `;
}

export function mountPaletteIsland({
  buttonHost,
  modalHost,
  state,
  snapshot,
  registerCleanup,
  documentRef = document,
  wizardActive = isWizardActive,
}) {
  if (!buttonHost || !modalHost) throw new TypeError('palette island requires button and modal hosts');
  if (!state?.view || typeof state.show !== 'function') throw new TypeError('palette island requires state');
  if (typeof registerCleanup !== 'function') throw new TypeError('palette island requires registerCleanup');

  registerCleanup(() => {
    state.close();
    render(null, modalHost);
    render(null, buttonHost);
  });
  render(html`<${PaletteLauncher} state=${state} snapshot=${snapshot}
    documentRef=${documentRef} />`, buttonHost);
  render(html`<${PaletteOverlay} state=${state} documentRef=${documentRef}
    wizardActive=${wizardActive} />`, modalHost);
}
