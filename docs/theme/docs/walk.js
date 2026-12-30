// walk.js -- a walk-through: pictures of the real dashboard, in which one clicks and types the way on.
// scripts/docs/screenshots.sh records them (docs/assets/walks/). hooks.py makes the figure.

import { $$, clamp, isPhone, still } from '../house/base.js';

function element(tag, name, more = {}) {
  return Object.assign(document.createElement(tag), { className: name }, more);
}

async function start(figure) {
  const folder = new URL(`walks/${figure.dataset.walk}`, figure.querySelector('img').src).href;
  const answer = await fetch(`${folder}/walk.json`).catch(() => null);
  if (!answer?.ok) return; // the picture stays
  const { width, height, frames } = await answer.json();

  const screen = element('div', 'screen'), sheet = element('div', 'sheet');
  const say = element('p', 'say'), step = element('b', 'step'), words = element('span', '', { ariaLive: 'polite' }), bar = element('div', 'bar');
  const back = element('button', 'back', { type: 'button', textContent: 'Back' });
  const next = element('button', 'next', { type: 'button' }), dots = frames.map(() => element('i', ''));
  const count = element('span', 'count', { role: 'img' });
  count.append(...dots);
  say.append(step, words);
  sheet.style.width = `${width}px`;
  sheet.style.height = `${height}px`;
  sheet.append(element('span', ''));
  screen.append(sheet);
  bar.append(back, count, next);
  figure.replaceChildren(say, screen, bar);
  figure.classList.add('plays');

  let now = 0, target = null, typing = 0;

  // place is the camera: so close that one can read, and around the thing to do or to look at. Something
  // wide is to be seen whole, with the label on its left if it has one: from further away, or on a
  // phone, where that would be too small to read, from the label on.
  function place() {
    const room = screen.clientWidth, near = isPhone() ? .72 : .95, far = isPhone() ? .72 : .7, { at, look, label } = frames[now];
    let [x, y, w, h] = at ?? look ?? [0, 0, width, 0], scale = near;
    if (at && w > room / near / 2) {
      const left = (label ?? 0) + 12;
      [x, w] = [x - left, w + left + 12];
      scale = clamp(room / w, far, near);
    }
    scale = Math.max(scale, room / width);
    screen.style.height = `${Math.min(height * scale, room * (isPhone() ? 1.1 : .64), innerHeight * .62)}px`;
    const move = (from, size, space, whole) => clamp(space / 2 - (from + Math.min(size, space / scale) / 2) * scale, Math.min(0, space - whole * scale), 0);
    sheet.style.transform = `translate(${move(x, w, room, width)}px, ${move(y, h, screen.clientHeight, height)}px) scale(${scale})`;
  }

  const pictures = frames.map((_, i) => Object.assign(new Image(), { src: `${folder}/${i + 1}.webp`, alt: '' }));
  let wanted = 0;

  // The ring and the words change with the picture, so they wait for it.
  async function show(i, focus = false) {
    clearInterval(typing);
    wanted = i;
    await pictures[i].decode().catch(() => {});
    if (wanted !== i) return;
    now = i;
    screen.scrollLeft = screen.scrollTop = 0; // typing by hand can have moved it
    const frame = frames[now], last = now === frames.length - 1;
    sheet.firstChild.replaceWith(pictures[now]);
    step.textContent = last ? '✓' : now + 1;
    words.textContent = frame.say;
    count.ariaLabel = `Step ${now + 1} of ${frames.length}`;
    dots.forEach((dot, n) => { dot.className = n === now ? 'now' : n < now ? 'done' : ''; });
    back.disabled = !now;
    next.textContent = last ? 'Again' : frame.value ? 'Type it for me' : 'Click it for me';
    target?.remove();
    target = null;
    if (frame.at) {
      const [x, y, w, h] = frame.at;
      if (frame.value) {
        target = element(h > 50 ? 'textarea' : 'input', 'target', { placeholder: frame.value, ariaLabel: frame.say, spellcheck: false, autocomplete: 'off' });
        target.addEventListener('keydown', (event) => { if (event.key === 'Enter' && !event.isComposing) { event.preventDefault(); go(true); } });
        target.addEventListener('input', () => { if (target.value.trim() === frame.value) go(true); });
      } else {
        target = element('button', 'target', { type: 'button', ariaLabel: frame.say });
        target.addEventListener('click', () => go(true));
      }
      Object.assign(target.style, { left: `${x}px`, top: `${y}px`, width: `${w}px`, height: `${h}px` });
      sheet.append(target);
      // On a touch screen the keyboard would cover the picture before one has read what to do.
      if (focus) (frame.value && matchMedia('(hover: none)').matches ? next : target).focus({ preventScroll: true });
    } else if (focus) next.focus({ preventScroll: true });
    place();
  }

  const go = (focus) => show(now + 1, focus);

  back.addEventListener('click', async () => { await show(now - 1); if (!now) next.focus({ preventScroll: true }); });
  next.addEventListener('click', () => {
    const { value } = frames[now];
    if (now === frames.length - 1) { show(0); return; }
    if (!value || still) { go(); return; }
    clearInterval(typing);
    let n = 0;
    const field = target;
    typing = setInterval(() => {
      field.value = value.slice(0, n += Math.ceil(value.length / 30));
      if (n >= value.length) { clearInterval(typing); typing = setTimeout(() => go(field === document.activeElement), 350); }
    }, 35);
  });
  new ResizeObserver(place).observe(figure); // also when its tab opens
  show(0);
}

const near = new IntersectionObserver((entries) => {
  for (const { target, isIntersecting } of entries) {
    if (!isIntersecting) continue;
    near.unobserve(target);
    start(target);
  }
}, { rootMargin: '600px' });
for (const figure of $$('.walk')) near.observe(figure);
