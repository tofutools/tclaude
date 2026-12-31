// Practice on sample data. The ordered list is also the script-free version.
import { $, $$ } from '../house/base.js';

for (const box of $$('.practice .exercise')) {
  const steps = $$('li', box).map(row => ({
    action: $('code', row).textContent,
    result: $('strong', row).textContent,
    note: $('span', row).textContent,
  }));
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
