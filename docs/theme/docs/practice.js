import { addCopy } from './copy.js';
// Practice on sample data. The ordered list is also the script-free version.
import { $, $$, still } from '../house/base.js';

for (const box of $$('.practice .exercise')) {
  const steps = $$('li', box).map(row => ({
    action: $('code', row).textContent.split(' · ').at(-1),
    shell: $('code', row).textContent.split(' · ').slice(0, -1).join(' · ') || 'Terminal',
    result: $('strong', row).textContent,
    note: $('span', row).textContent,
  }));
  terminal(box, steps);
}

// Only the selected example is typed. No shell is connected.
function terminal(box, steps) {
  const details = box.parentElement.matches('details') ? box.parentElement : null;
  const intro = $('.starting', box).textContent;
  box.innerHTML = `
    <div class="console">
      <div class="console-title"><b></b><small>Sample output</small></div>
      <div class="transcript" aria-hidden="true"><div class="typed"></div><div class="response"></div></div>
      <div class="controls">
        <button type="button" class="back" aria-label="Previous command" title="Previous command">←</button>
        <button type="button" class="perform" aria-label="Next command" title="Next command">→</button>
      </div>
    </div>
    <div class="caption" role="status" aria-atomic="true"></div>`;
  const back = $('.back', box);
  const next = $('.perform', box);
  const typed = $('.typed', box);
  const output = $('.response', box);
  const caption = $('.caption', box);
  let index = 0;
  let timer;
  addCopy($('.console-title', box), () => steps[index].action);
  if (steps.length === 1) back.hidden = true;

  // Build the selector from the demo. The guide may also list other command
  // variants or configuration that the demo doesn't run.
  const commands = [];
  if (steps.length > 1) {
    const list = document.createElement('div');
    list.innerHTML = '<div class="console-title"><b>Steps</b><small></small></div>';
    list.className = 'demo-commands';
    list.setAttribute('role', 'group');
    list.setAttribute('aria-label', 'Replay a command');
    const switchesShell = steps.some(step => step.shell !== steps[0].shell);
    addCopy($('.console-title', list), () => steps.map(({ action, shell }, i) =>
      switchesShell && steps[i - 1]?.shell !== shell ? `# ${shell}\n${action}` : action
    ).join('\n'), 'Copy all');
    steps.forEach((step, i) => {
      const line = document.createElement('div');
      line.className = 'step-line';
      const row = document.createElement('button');
      row.type = 'button';
      row.textContent = step.action;
      row.onclick = () => {
        index = i;
        show(true);
      };
      commands.push(row);
      line.append(row);
      const copy = addCopy(line, () => step.action);
      copy.title = `Copy step ${i + 1}`;
      copy.setAttribute('aria-label', copy.title);
      list.append(line);
    });
    box.append(list);

    // Keep the original block and its copy-all control within reach.
    const demo = box.parentElement;
    const block = demo.nextElementSibling;
    if (!details && block?.matches('.highlight') && demo.parentElement.childElementCount === 2) {
      const reference = document.createElement('details');
      reference.innerHTML = '<summary>Full command reference</summary>';
      block.before(reference);
      reference.append(block);
    }
  }

  function show(animate) {
    commands.forEach((row, i) => {
      if (i === index) row.setAttribute('aria-current', 'step');
      else row.removeAttribute('aria-current');
    });
    clearTimeout(timer);
    const step = steps[index];
    const last = index === steps.length - 1;
    const label = step.shell;
    $('b', box).textContent = label;
    if (commands.length) $('.demo-commands small', box).textContent = `${index + 1} of ${steps.length}`;
    back.disabled = index === 0;
    const target = steps[index + 1]?.shell;
    next.textContent = last ? 'Replay' : target !== label ? `Switch to ${target}` : '→';
    next.title = last ? 'Replay demo' : target !== label ? next.textContent : 'Next command';
    next.setAttribute('aria-label', next.title);
    typed.textContent = '';
    output.textContent = '';
    caption.textContent = intro;
    let length = animate && !still ? 0 : step.action.length;
    function type() {
      typed.textContent = step.action.slice(0, ++length);
      if (length < step.action.length) {
        timer = setTimeout(type, Math.min(24, 1800 / step.action.length));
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

  details?.addEventListener('toggle', () => {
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
  if (details?.open) show(true);
  if (!details && still) show(false);
  else if (!details) {
    // Don't start typing in a hidden Type it panel or below the fold.
    const observer = new IntersectionObserver(([entry]) => {
      if (!entry.isIntersecting) return;
      observer.disconnect();
      show(true);
    });
    back.disabled = true;
    observer.observe(box);
  }
}
