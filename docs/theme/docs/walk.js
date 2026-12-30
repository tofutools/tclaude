// walk.js -- a walk-through: pictures of the real dashboard, in which one clicks and types the way on.
// scripts/docs/screenshots.sh records them (docs/assets/walks/). hooks.py makes the figure.

import { $$, clamp, isPhone, still } from '../house/base.js';

function element(tag, name, more = {}) {
  return Object.assign(document.createElement(tag), { className: name }, more);
}

const larger = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14 4h6v6M20 4l-7 7M10 20H4v-6M4 20l7-7"/></svg>';
const smaller = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M20 10h-6V4M14 10l7-7M4 14h6v6M10 14l-7 7"/></svg>';
const canGrow = location.pathname.includes('/learn/start'); // on trial there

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
  const hand = width < 500;
  figure.classList.toggle('hand', hand);

  let now = 0, target = null, goal = null, typing = 0;

  // The large view is the walk itself, moved into a dialog that fills the window: it stays at its step.
  const large = element('dialog', 'walk-large', { ariaLabel: 'Large view' }), size = element('button', 'size', { type: 'button' });
  const gap = element('div', 'walk-gap');
  const sized = () => { size.innerHTML = large.open ? smaller : larger; size.title = size.ariaLabel = large.open ? 'Back to the page' : 'Large view'; };
  // Measure before moving the walk, even mid-animation, so a second click reverses from there.
  let motion, fade;
  function resizeDemo() {
    const opening = !large.open;
    const from = figure.getBoundingClientRect();
    const opacity = fade ? getComputedStyle(fade.effect.target).opacity : Number(!opening);
    motion?.cancel();
    fade?.cancel();
    sheet.style.transition = 'none'; // move the whole walk instead of panning the picture inside it
    if (opening) {
      gap.style.height = `${figure.offsetHeight}px`;
      figure.replaceWith(gap);
      large.append(figure);
      document.body.append(large);
      large.showModal();
    } else {
      large.close();
      figure.style.width = '';
      gap.replaceWith(figure);
      large.remove();
    }
    sized();
    place();
    const to = figure.getBoundingClientRect();
    sheet.style.transition = '';
    if (opening) enter();
    else size.focus({ preventScroll: true });
    if (still || !to.width || !to.height) return;

    const timing = { duration: 420, easing: 'cubic-bezier(.22,.7,.25,1)' };
    const shade = element('div', 'walk-shade');
    (opening ? large : document.body).prepend(shade);
    fade = shade.animate([{ opacity }, { opacity: Number(opening) }], timing);
    fade.onfinish = fade.oncancel = () => {
      shade.remove();
      if (fade?.effect.target === shade) fade = null;
    };
    figure.classList.add('returning');
    motion = figure.animate([
      { transform: `translate(${from.left - to.left}px, ${from.top - to.top}px) scale(${from.width / to.width}, ${from.height / to.height})` },
      { transform: 'none' }
    ], timing);
    motion.onfinish = event => {
      if (event.target !== motion) return;
      figure.classList.remove('returning');
      motion = null;
    };
  }
  large.addEventListener('cancel', event => { event.preventDefault(); resizeDemo(); });
  size.addEventListener('click', resizeDemo);
  sized();
  if (canGrow && !hand) say.append(size);

  const around = (a, b) => {
    const x = Math.min(a[0], b[0]), y = Math.min(a[1], b[1]);
    return [x, y, Math.max(a[0] + a[2], b[0] + b[2]) - x, Math.max(a[1] + a[3], b[1] + b[3]) - y];
  };

  // place is the camera, around the thing to do or to look at. On a computer it shows the window from side
  // to side, as far as that can be read, so that one sees where one is. On a phone, held sideways too, it's
  // closer, and shows something wide from its label on. A dialog that one should read before the click is
  // always whole, however far away that is.
  function place() {
    if (hand) { // a phone: as large as in the hand, and whole if the window is high enough
      const { at, look } = frames[now], [, y, , h] = at ?? look ?? [0, 0, 0, 0], scale = Math.min(1, (figure.clientWidth - 12) / width); // 12: its frame
      const tall = Math.min(height * scale, innerHeight * .76);
      Object.assign(screen.style, { width: `${width * scale}px`, height: `${tall}px` });
      sheet.scale = scale;
      sheet.style.transform = `translateY(${clamp(tall / 2 - (y + h / 2) * scale, tall - height * scale, 0)}px) scale(${scale})`;
      return;
    }
    // Large: as large as the recording is sharp, with at least three quarters of its height in view.
    const free = innerHeight - 64 - say.offsetHeight - bar.offsetHeight, most = Math.min(1.5, (innerWidth - 64) / width, free / height / .75);
    if (large.open) figure.style.width = `${width * most}px`;
    const room = screen.clientWidth, near = large.open ? most : isPhone() || innerHeight < 500 ? .72 : clamp(room / width, .54, .95), { at, to, look, label, dialog } = frames[now];
    let [x, y, w, h] = to ? around(at, to) : dialog ?? at ?? look ?? [0, 0, width, 0], scale = near;
    const tall = (s) => (large.open ? Math.min(height * s, free)
      : Math.min(height * s, room * (isPhone() ? 1.1 : .64), innerHeight * (dialog ? .8 : .62)));
    if (dialog) {
      [x, y, w, h] = [x - 12, y - 12, w + 24, h + 24];
      scale = Math.min(room / w, tall(near) / h, near);
    } else if (at && w > room / near / 2) {
      const left = (label ?? 0) + 12;
      [x, w] = [x - left, w + left + 12];
    }
    if (!dialog) scale = Math.max(scale, room / width);
    screen.style.height = `${tall(scale)}px`;
    const move = (from, size, space, whole) => clamp(space / 2 - (from + Math.min(size, space / scale) / 2) * scale, Math.min(0, space - whole * scale), 0);
    sheet.scale = scale;
    const spare = room - width * scale; // beside a dialog that is shown from far away
    sheet.style.transform = `translate(${spare > 0 ? spare / 2 : move(x, w, room, width)}px, ${move(y, h, screen.clientHeight, height)}px) scale(${scale})`;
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
    next.textContent = last ? 'Again' : !frame.at ? 'Go on' : frame.value ? 'Type it for me' : frame.to ? 'Drag it for me' : 'Click it for me';
    goal?.remove();
    target?.remove();
    target = goal = null;
    if (frame.at) {
      const h = frame.at[3];
      if (frame.value) {
        target = element(h > 50 ? 'textarea' : 'input', 'target', { placeholder: frame.value, ariaLabel: frame.say, spellcheck: false, autocomplete: 'off' });
        target.addEventListener('keydown', (event) => { if (event.key === 'Enter' && !event.isComposing) { event.preventDefault(); go(true); } });
        target.addEventListener('input', () => { if (target.value.trim() === frame.value) go(true); });
      } else {
        target = element('button', 'target', { type: 'button', ariaLabel: frame.say });
        if (frame.to) drags(frame);
        else target.addEventListener('click', () => go(true));
      }
      cover(target, frame.at);
      sheet.append(target);
    }
    if (focus) enter();
    place();
  }

  // On a touch screen the keyboard would cover the picture before one has read what to do.
  const enter = () => (!target || (frames[now].value && matchMedia('(hover: none)').matches) ? next : target).focus({ preventScroll: true });
  const go = (focus) => show(now + 1, focus);
  const cover = (thing, [x, y, w, h]) => Object.assign(thing.style, { left: `${x}px`, top: `${y}px`, width: `${w}px`, height: `${h}px` });

  // drags lets one take the target and drop it on the frame's `to`. A click or Enter does it by itself.
  function drags({ at, to }) {
    const thing = target;
    goal = element('div', 'goal');
    cover(goal, to);
    sheet.append(goal);
    thing.classList.add('drags');
    Object.assign(thing.style, { backgroundImage: `url("${pictures[now].src}")`, backgroundSize: `${width}px ${height}px`, backgroundPosition: `${-at[0]}px ${-at[1]}px` });
    let from = null, moved = false;
    const over = ({ clientX, clientY }) => { const r = goal.getBoundingClientRect(); return clientX > r.left && clientX < r.right && clientY > r.top - 12 && clientY < r.bottom + 12; };
    const drop = () => { from = null; thing.style.translate = ''; thing.classList.remove('held'); goal?.classList.remove('over'); };
    thing.addEventListener('mousedown', (event) => event.preventDefault()); // else the browser selects the picture, and drags that
    thing.addEventListener('pointerdown', (event) => {
      if (event.button || !event.isPrimary) return;
      [from, moved] = [event, false];
      thing.setPointerCapture(event.pointerId);
    });
    thing.addEventListener('pointermove', (event) => {
      if (!event.isPrimary) return;
      if (from && !event.buttons) { drop(); return; }
      const x = event.clientX - from?.clientX, y = event.clientY - from?.clientY;
      if (!from || (!moved && Math.hypot(x, y) < 5)) return;
      moved = true;
      const { scale } = sheet;
      thing.classList.add('held');
      thing.style.translate = `${x / scale}px ${y / scale}px`;
      goal.classList.toggle('over', over(event));
    });
    thing.addEventListener('pointerup', (event) => { if (!event.isPrimary) return; if (from && moved && over(event)) go(true); else drop(); });
    thing.addEventListener('pointercancel', drop);
    // After a drag with the mouse a click follows; one by the keyboard has no detail.
    thing.addEventListener('click', ({ detail }) => { if (!moved || !detail) carry(true); });
  }

  // carry shows the drag, and goes on.
  function carry(focus) {
    const { at, to } = frames[now];
    if (still) { go(focus); return; }
    clearInterval(typing);
    target.classList.add('held', 'carried');
    target.style.translate = `${to[0] - at[0] + 24}px ${to[1] + to[3] / 2 - at[1] - at[3] / 2}px`;
    goal.classList.add('over');
    typing = setTimeout(() => go(focus || target === document.activeElement), 1100);
  }

  back.addEventListener('click', async () => { await show(now - 1); if (!now) next.focus({ preventScroll: true }); });
  next.addEventListener('click', () => {
    const { value } = frames[now];
    if (now === frames.length - 1) { show(0); return; }
    if (frames[now].to) { carry(); return; }
    if (!value || still) { go(); return; }
    clearInterval(typing);
    let n = 0;
    const field = target;
    typing = setInterval(() => {
      field.value = value.slice(0, n += Math.ceil(value.length / 30));
      if (n >= value.length) { clearInterval(typing); typing = setTimeout(() => go(field === document.activeElement), 100); }
    }, 35);
  });
  new ResizeObserver(place).observe(figure); // also when its tab opens
  addEventListener('resize', place); // the window's height counts too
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
