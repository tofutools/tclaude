// chat-tab-mute-time.js -- the time of a mute as the operator writes it, and the field for it. The
// command reads the same words (agentwire/mute_time.go); agentwire/testdata/mute_times.json holds
// both to it.

import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { Button, Input } from './ui-components.js';

const html = htm.bind(h);

const LENGTH = /^(?:(\d{1,4})w)?(?:(\d{1,4})d)?(?:(\d{1,4})h)?(?:(\d{1,4})m)?$/;
const CLOCK = /^(tomorrow ?)?(?:([01]?\d|2[0-3]):([0-5]\d))?$/;
const UNITS = [7 * 86_400_000, 86_400_000, 3600_000, 60_000];

// readTime: 20m, 3h45m, 2d, 1w, or 16:30 (the next time it is that), tomorrow (08:00), tomorrow 9:00.
// { at, when }, when it ends and what setMute takes, or null for what is none of them.
export function readTime(words, now = Date.now()) {
  const text = words.trim().toLowerCase().replace(/\s+/g, ' ');
  if (!text) return null;
  const length = text.replaceAll(' ', '');
  const parts = LENGTH.exec(length);
  const lasts = parts ? UNITS.reduce((all, unit, i) => all + (Number(parts[i + 1]) || 0) * unit, 0) : 0;
  if (lasts > 0) {
    const at = new Date(now + lasts);
    return at.getFullYear() > 2200 ? null : { at, when: { for: length } }; // as the daemon has it
  }
  const clock = CLOCK.exec(text);
  if (!clock) return null;
  // The day first: on one that is a daylight-saving change the hour may not be there.
  const today = new Date(now);
  const on = (day) => new Date(today.getFullYear(), today.getMonth(), day, Number(clock[2] ?? 8), Number(clock[3] ?? 0));
  const at = clock[1] || on(today.getDate()) <= now ? on(today.getDate() + 1) : on(today.getDate());
  return { at, when: { until: at.toISOString() } };
}

// WrittenTime is the field. says(at) is how an end is told, and domRef is for the cursor.
export function WrittenTime({ busy, domRef = null, says, onMute }) {
  const [words, setWords] = useState('');
  const time = readTime(words);
  // Read again: 16:30 may be over by now.
  const mute = () => { const now = readTime(words); if (now && !busy) onMute(now.when); };
  return html`<div class="chat-mute-own chat-mute-written"><${Input} domRef=${domRef} name="chat-mute-time" value=${words} readonly=${busy} placeholder="20m, 3h45m, 16:30, tomorrow 9:00" autocomplete="off" autocapitalize="off" spellcheck=${false}
      aria-label="How long, or until when" aria-describedby="chat-mute-means" onInput=${(event) => setWords(event.currentTarget.value)}
      onKeyDown=${(event) => { if (event.key === 'Enter' && !event.isComposing && event.keyCode !== 229) { event.preventDefault(); mute(); } }} />
    <${Button} variant="primary" disabled=${busy || !time} onClick=${mute}>Mute<//></div>
    <p id="chat-mute-means" class="chat-manage-note chat-mute-means" role="status">${time ? says(time.at) : words.trim() ? 'Not understood. Write 20m, 3h45m, 2d, 16:30 or tomorrow 9:00.' : 'How long, or until when'}</p>`;
}
