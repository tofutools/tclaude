// spawn-upload.js -- the files for a new agent: they are uploaded first, and the start names
// where they lie. For the spawn dialog and the phone's short form.

import { nodeUpload } from './node-api.js';
import { trackedUpload } from './transfers.js';

// uploadSpawnFiles answers the paths of attachments, [{ file, name }].
export async function uploadSpawnFiles(attachments, upload = (path, init) => nodeUpload('', path, init, { upload: trackedUpload })) {
  if (!attachments?.length) return [];
  const form = new FormData();
  for (const { file, name } of attachments) form.append('file', file, name);
  const files = attachments.map(({ file, name }) => ({ name, size: file.size }));
  const response = await upload('/api/spawn-attachments', { body: form, files, title: 'Uploading attachments' });
  if (!response.ok) {
    throw new Error(`attachment upload failed: ${(await response.text().catch(() => '')) || `HTTP ${response.status}`}`);
  }
  const payload = await response.json();
  return (payload.files || []).map((file) => file.path);
}
