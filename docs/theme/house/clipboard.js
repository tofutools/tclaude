// Returns true only when the browser accepted the copy. Private HTTP previews
// have no Clipboard API, and a secure page can still be denied permission.
export async function copyText(text) {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch { /* The browser may still allow a copy of selected text. */ }

  // Keep the selection to the payload: no prompts, labels or example output.
  const source = document.createElement('textarea');
  source.value = text;
  source.readOnly = true;
  source.style.cssText = 'position:fixed;inset:0 auto auto 0;opacity:0;font-size:16px';
  const focus = document.activeElement;
  document.body.append(source);
  try {
    source.focus({ preventScroll: true });
    source.select();
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    source.remove();
    focus?.focus({ preventScroll: true });
  }
}
