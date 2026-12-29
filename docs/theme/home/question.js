// question.js -- ada's question: the thin line from its screen, the switch between desk and phone,
// and what happens once it is answered. Its words are in question.html.

import { $, $$, clamp, css, isPhone, lerp, still } from '../house/base.js';
import { agents } from '../house/world.js';
import { g } from '../house/stage.js';
import { camera, aboveScreen } from './camera.js';
import { ASK, pins, send, steps, story } from './state.js';

const panel = $('#question'), posts = $('.posts', panel), choices = $$('.choice', panel);

for (const choice of choices) {
  choice.addEventListener('click', () => {
    if (story.answered) return;
    story.answered = story.playing = true;
    agents.ada.asks = false;
    panel.classList.add('answered');
    choice.classList.add('picked');
    for (const one of choices) one.setAttribute('aria-disabled', 'true');

    const after = (seconds, then) => setTimeout(then, seconds * (still ? 100 : 1000));
    const [ada, ben] = $$('.later', panel);
    const write = (post) => { post.hidden = false; posts.scrollTop = posts.scrollHeight; };
    after(.9, () => { write(ada); send('ada', 'ben'); });
    after(2.5, () => send('ben', 'cleo'));
    after(4.2, () => { write(ben); send('cleo', 'ada', true); story.playing = false; });
  });
}

// The panel becomes the phone, and back: it is one question, wherever one answers it.
for (const input of $$('.where input')) {
  input.addEventListener('change', () => {
    const before = looks();
    story.onPhone = input.value === 'phone';
    steps[ASK].dataset.where = input.value;
    panel.classList.toggle('phone', story.onPhone);
    if (!still) {
      panel.animate([before, looks()], { duration: 750, easing: 'cubic-bezier(.6, 0, .2, 1)' });
      if (story.onPhone) for (const part of $$('.phone-only', panel)) part.animate([{ opacity: 0 }, { opacity: 0, offset: .5 }, { opacity: 1 }], { duration: 800 });
    }
    posts.scrollTop = story.answered ? posts.scrollHeight : 0;
  });
}
function looks() {
  const box = panel.getBoundingClientRect(), pin = pins[ASK].getBoundingClientRect(), { borderRadius, boxShadow, backgroundColor } = getComputedStyle(panel);
  return { left: `${box.left - pin.left}px`, top: `${box.top - pin.top}px`, width: `${box.width}px`, height: `${box.height}px`, borderRadius, boxShadow, backgroundColor };
}

let drawn = 0; // how much of the line there is
export function drawLine(ease) {
  const hangs = story.step === ASK && agents.ada.asks && !story.onPhone && !isPhone() && camera.toRoom < .02;
  drawn = lerp(drawn, hangs ? 1 : 0, ease(hangs ? 3.2 : 9));
  if (drawn < .01 || story.step !== ASK) return;
  const { left, top } = panel.getBoundingClientRect(), [x, y] = aboveScreen('ada'), toX = left + 2, toY = top + 34;
  const length = Math.hypot(toX - x, toY - y) * 1.35;
  g.save();
  g.globalAlpha = clamp(Number(pins[ASK].style.opacity), 0, 1) * (hangs ? 1 : drawn);
  g.strokeStyle = css([210, 153, 34]);
  g.lineWidth = 2.5;
  g.lineCap = 'round';
  if (!still && hangs && drawn < .98) g.setLineDash([length * drawn, length * 2]);
  g.beginPath();
  g.moveTo(x, y);
  g.bezierCurveTo(x + 18, y - (y - toY) * .55, toX - Math.min(48, (toX - x) * .6), toY, toX, toY);
  g.stroke();
  g.restore();
}
