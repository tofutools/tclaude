// Practice on sample data. The ordered list is also the script-free version.
import { $, $$, still } from '../house/base.js';

for (const box of $$('.practice .exercise')) {
  const steps = $$('li', box).map(row => ({
    action: $('code', row).textContent,
    result: $('strong', row).textContent,
    note: $('span', row).textContent,
  }));
  if (box.hasAttribute('data-terminal')) {
    terminal(box, steps);
    continue;
  }
  const start = $('.starting', box).textContent;
  box.innerHTML = `
    <div role="status" aria-atomic="true">
      <small></small>
      <strong></strong>
      <span></span>
    </div>
    <div class="controls">
      <button type="button" class="back">Back</button>
      <button type="button" class="perform"></button>
    </div>`;
  const perform = $('.perform', box);
  const back = $('.back', box);

  function show(index) {
    const previous = steps[index - 1];
    const next = steps[index];
    $('small', box).textContent = next ? `Step ${index + 1} of ${steps.length}` : 'Complete';
    $('strong', box).textContent = previous?.result ?? start;
    $('span', box).textContent = previous?.note ?? 'Choose the action below to see what happens.';
    perform.textContent = next?.action ?? 'Start over';
    back.disabled = !previous;
    perform.onclick = () => show(next ? index + 1 : 0);
    back.onclick = () => {
      show(index - 1);
      if (back.disabled) perform.focus();
    };
  }
  show(0);
}

// The installation demo types only the selected command. No shell is connected.
function terminal(box, steps) {
  const details = box.closest('details');
  const intro = $('.starting', box).textContent;
  box.innerHTML = `
    <div class="console">
      <div class="console-title"><b></b><small></small></div>
      <div class="transcript" aria-hidden="true"><div class="typed"></div><div class="response"></div></div>
    </div>
    <div class="caption" role="status" aria-atomic="true"><span></span></div>
    <div class="controls">
      <button type="button" class="back">Back</button>
      <button type="button" class="perform"></button>
    </div>`;
  const back = $('.back', box);
  const next = $('.perform', box);
  const typed = $('.typed', box);
  const output = $('.response', box);
  const caption = $('.caption', box);
  let index = 0;
  let timer;

  function show(animate) {
    clearTimeout(timer);
    const step = steps[index];
    const last = index === steps.length - 1;
    const label = last ? 'Terminal 2' : 'Terminal 1';
    $('b', box).textContent = label;
    $('small', box).textContent = `Sample output · ${index + 1} / ${steps.length}`;
    back.disabled = index === 0;
    next.textContent = last ? 'Replay' : index === steps.length - 2 ? 'Open Terminal 2' : 'Next command';
    typed.textContent = '';
    output.textContent = '';
    caption.textContent = index === 0 ? intro : '';
    let length = animate && !still ? 0 : step.action.length;
    function type() {
      typed.textContent = step.action.slice(0, ++length);
      if (length < step.action.length) {
        timer = setTimeout(type, 24);
        return;
      }
      output.textContent = step.result;
      caption.textContent = step.note;
      const transcript = document.createElement('span');
      transcript.className = 'sr-only';
      transcript.textContent = `${label}. ${step.action}. ${step.result}. `;
      caption.prepend(transcript);
    }
    type();
  }

  details.addEventListener('toggle', () => {
    if (details.open) show(true);
    else clearTimeout(timer);
  });
  next.onclick = () => {
    index = (index + 1) % steps.length;
    show(true);
  };
  back.onclick = () => {
    index--;
    show(false);
    if (back.disabled) next.focus();
  };
  if (details.open) show(true);
}
