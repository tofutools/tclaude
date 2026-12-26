// push-dialog.js -- the Web Push controls (push-settings.js) in the desktop's dialog.

import { h } from 'preact';
import htm from 'htm';
import { PushSettings } from './push-settings.js';
import { shellToast } from './shell-state.js';
import { Dialog } from './ui-dialog.js';

const html = htm.bind(h);

export const PushDialog = ({ onClose }) => html`<${Dialog} id="push-settings-modal" title="Phone push" onClose=${onClose} dirty=${false} blocked=${false} cancel="Close">
  <${PushSettings} notify=${shellToast} />
<//>`;
