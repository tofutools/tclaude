// chat-tab-original.js -- the moving original of a copied picture. A browser's "Copy
// image" puts one still frame on the clipboard, and beside it HTML with the picture's
// address. The still is attached at once; when the original moves it takes its place.

const TYPES = { 'image/gif': 'gif', 'image/webp': 'webp', 'image/png': 'png', 'image/avif': 'avif' };
// A picture of our own chat, which this page may read itself.
const OWN = /^\/v1\/chat\/posts\/[^/]+\/files\/\d+$/;

// copiedFrom is the address of the one picture that a paste or a drop is of, or ''.
export function copiedFrom(transfer) {
  const text = transfer?.getData?.('text/html') || '';
  if (!text) return '';
  const { body } = new globalThis.DOMParser().parseFromString(text, 'text/html');
  const pictures = body?.querySelectorAll('img') || [];
  if (pictures.length !== 1 || body.textContent.trim() || body.querySelector('table, video, svg')) return '';
  const address = pictures[0].getAttribute('src') || '';
  return /^(https?:\/\/|data:image\/)/i.test(address) ? address : '';
}

// moves tells from a picture's bytes whether it has more than one frame.
export function moves(bytes) {
  const at = (from, text) => [...text].every((letter, i) => bytes[from + i] === letter.charCodeAt(0));
  if (at(0, 'GIF8')) {
    let frames = 0; // each has a block before it that says how long it stays
    for (let i = 13; i + 8 < bytes.length; i += 1) {
      if (bytes[i] === 0x21 && bytes[i + 1] === 0xf9 && bytes[i + 2] === 4 && bytes[i + 7] === 0 && (bytes[i + 8] === 0x2c || bytes[i + 8] === 0x21) && (frames += 1) > 1) return true;
    }
    return false;
  }
  if (at(0, 'RIFF') && at(8, 'WEBPVP8X')) return (bytes[20] & 2) !== 0;
  if (at(4, 'ftypavis')) return true;
  if (at(1, 'PNG')) {
    for (let i = 8; i + 8 <= bytes.length && !at(i + 4, 'IDAT');) {
      if (at(i + 4, 'acTL')) return true;
      i += 12 + new DataView(bytes.buffer, bytes.byteOffset + i, 4).getUint32(0);
    }
  }
  return false;
}

const typeOf = (bytes) => {
  const text = String.fromCharCode(...bytes.subarray(0, 16));
  return /^GIF8/.test(text) ? 'image/gif' : /^RIFF....WEBP/s.test(text) ? 'image/webp' : /^.PNG/s.test(text) ? 'image/png' : /^....ftypavi[fs]/s.test(text) ? 'image/avif' : '';
};
const bytesOf = async (blob) => new Uint8Array(await blob.arrayBuffer());

// movingOriginal answers the moving picture at address as a file, or null when there is
// none to be had: the attached one moves already, or the original does not move either.
// fetchOriginal(address) has the daemon fetch it from another site.
export async function movingOriginal({ file, name }, address, fetchOriginal, { origin = globalThis.location?.origin, fetchImpl = (...args) => globalThis.fetch(...args) } = {}) {
  if (moves(await bytesOf(file))) return null;
  const url = new URL(address);
  const here = url.protocol === 'data:' || (url.origin === origin && OWN.test(url.pathname));
  let blob;
  if (here) {
    const response = await fetchImpl(address);
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    blob = await response.blob();
  } else blob = await fetchOriginal(address);
  const bytes = await bytesOf(blob);
  const type = typeOf(bytes);
  if (!type || !moves(bytes)) return null;
  return new File([bytes], `${name.replace(/\.[^.]*$/, '')}.${TYPES[type]}`, { type });
}

// mayMove is false for an address whose ending says that nothing was lost.
export const mayMove = (address) => !/^data:image\/(jpeg|svg)|^https?:[^?#]*\.(png|jpe?g|svg|bmp|ico)([?#]|$)/i.test(address);
