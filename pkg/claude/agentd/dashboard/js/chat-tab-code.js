// chat-tab-code.js -- a block of code in a post, with a button that copies it.

import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { writeClipboard } from './insecure-origin.js';
import { shellToast } from './shell-state.js';

const html = htm.bind(h);

const SAID_MS = 1500;

export function CodeBlock({ text, children }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return undefined;
    const timer = setTimeout(() => setCopied(false), SAID_MS);
    return () => clearTimeout(timer);
  }, [copied]);
  const copy = async () => {
    try {
      if (!await writeClipboard(text.replace(/\n$/, ''))) throw new Error('the clipboard is not available here');
      setCopied(true);
    } catch (error) { shellToast(`Not copied: ${error.message}`, true); }
  };
  return html`<div class="chat-code">${children}<button data-ui-exempt type="button" class="chat-code-copy" aria-label="Copy the code" onClick=${copy}>${copied ? '✓ Copied' : 'Copy'}</button></div>`;
}
