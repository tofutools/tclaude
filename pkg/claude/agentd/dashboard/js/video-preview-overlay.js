import { h } from 'preact';
import htm from 'htm';
import { ImageAttachmentPreview } from './image-preview-overlay.js';

const html = htm.bind(h);

// Both media types use one dialog so navigation preserves its display mode.
export function VideoAttachmentPreview(props) {
  return html`<${ImageAttachmentPreview} ...${props} videoTrigger=${true} />`;
}

// AudioAttachmentPreview is an audio file's card: the audio glyph in place of
// a thumbnail, opening the same viewer with its audio player.
export function AudioAttachmentPreview(props) {
  return html`<${ImageAttachmentPreview} ...${props} audioTrigger=${true} />`;
}
