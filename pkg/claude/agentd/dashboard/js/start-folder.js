// start-folder.js -- the question about an agent whose start folder leads elsewhere
// now. The daemon refuses the start and says both folders; a yes goes back with the
// very folder that was shown, so one that changed again meanwhile is asked anew. Only
// an answer with decide is the viewer's question: otherwise the daemon has asked its
// own operator.

import { shellConfirm } from './shell-state.js';

export const START_FOLDER_CHANGED = 'start_folder_changed';

export function askStartFolder(label, { was = '', now = '' } = {}, confirm = shellConfirm) {
  return confirm({
    title: `${label}'s start folder leads elsewhere now`,
    body: `Since its last start, the way to ${label}'s folder leads somewhere else. Should it work there?`,
    rows: [['was', was], ['now leads to', now, 'changed']],
    hint: "Your yes counts for this folder. If it changes again, you're asked again.",
    cancelLabel: "Don't start",
    okLabel: 'Start in the new folder',
    okVariant: '',
    // Neither answer is the usual one, so Enter by habit must not start it.
    focusCancel: true,
  });
}

// withStartFolder runs send(''), and send(<the folder agreed to>) as long as the
// daemon refuses for a changed start folder and the operator says yes. A no gives null.
export async function withStartFolder(label, send, confirm) {
  for (let accepted = ''; ;) {
    try {
      return await send(accepted);
    } catch (error) {
      if (error?.code !== START_FOLDER_CHANGED || !error.startFolder?.decide) throw error;
      if (!await askStartFolder(label, error.startFolder, confirm)) return null;
      accepted = error.startFolder.now;
    }
  }
}
