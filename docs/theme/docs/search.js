// search.js -- the search: sections of pages and commands, with the passage beside them. Its data
// (docs/search.json, made by hooks.py) is loaded when one opens it.

import { $, $$ } from '../house/base.js';
import { keep } from './kept.js';

const dialog = $('#docs-search'), field = $('input', dialog), list = $('#docs-results');
const passage = $('.passage', dialog), count = $('.count', dialog), base = document.body.dataset.base.replace(/\/$/, ''); // it ends with a slash on 404.html only

let loading;
const load = () => (loading ??= fetch(`${base}/docs/search.json${new URL(import.meta.url).search}`).then((answer) => {
  if (!answer.ok) throw new Error(answer.status);
  return answer.json();
}).catch((error) => { loading = null; throw error; }));

// ---- words

const LITTLE = new Set('a an and are at can could do does for from get how i in is it may me might my of on or our should so that the this to up want what when where which who why with would you your'.split(' '));
// Other words for the same thing. The names on the house are here too, so that they are found.
const ALSO = {
  bring: ['reinstate'], back: ['reinstate'], undo: ['reinstate', 'restore'], restart: ['resume', 'wake'], wake: ['resume'],
  pause: ['stop', 'switch off', 'stand down'], sleep: ['stop', 'switch off'], stop: ['switch off'], kill: ['stop', 'retire'],
  delete: ['retire', 'remove'], remove: ['retire', 'delete'], fire: ['retire'], hire: ['spawn'], create: ['new', 'spawn'], start: ['spawn'], run: ['spawn'],
  team: ['group'], teams: ['groups'], talk: ['chat', 'message'], write: ['post'], plan: ['task board', 'taskboard'], needs: ['waits', 'notification'],
  cost: ['usage', 'spend'], costs: ['usage', 'spend'], price: ['cost'], budget: ['limit', 'cost'], limit: ['cap'],
  phone: ['remote'], mobile: ['phone', 'remote'], touch: ['sandbox', 'permission'], secure: ['sandbox', 'permission'], security: ['sandbox', 'permission'],
  password: ['token', 'credential'], secret: ['credential', 'token'],
};

const escaped = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const BEGINS = '(?<![\\p{L}\\p{N}])', ENDS = '(?![\\p{L}\\p{N}])';

function wordsOf(asked) {
  const all = asked.toLowerCase().match(/[\p{L}\p{N}_.:/#-]+/gu) ?? [], telling = all.filter((word) => !LITTLE.has(word));
  return telling.length ? telling : all;
}
const withOthers = (word) => [word, ...(Object.hasOwn(ALSO, word) ? ALSO[word] : [])];

// ---- finding

const commandName = (command) => command.replace(/^tclaude( agent)?/, '');

function find({ pages, sections, commands, doors }, asked) {
  const phrase = asked.toLowerCase().trim(), words = wordsOf(asked);
  if (!words.length) return [];
  const terms = words.map((word) => {
    const forms = withOthers(word).map((form, i) => ({
      whole: new RegExp(`${BEGINS}${escaped(form)}(s|es|d|ed|ing)?${ENDS}`, 'iu'),
      start: new RegExp(BEGINS + escaped(form), 'iu'),
      weight: i ? .8 : 1,
    }));
    // A word that is everywhere says little.
    const n = sections.filter(([, , title, text]) => forms[0].start.test(title) || forms[0].start.test(text)).length;
    return { forms, rare: Math.log(1 + sections.length / (n + 1)) / Math.log(1 + sections.length) };
  });
  const score = (text, weight) => terms.map(({ forms, rare }) => rare * weight * Math.max(...forms.map((form) => (form.whole.test(text) ? form.weight : form.start.test(text) ? form.weight * .3 : 0))));
  const sum = (values) => values.reduce((a, b) => a + b, 0);
  // The words on the house and each task lead to the same steps as on the front page.
  const behind = Object.hasOwn(doors, phrase) ? doors[phrase] : Object.values(doors).flat().filter(([, , label]) => label.toLowerCase() === phrase);
  const questions = phrase.match(/\b(who|when|where|why|how many|how much|how far)\b/g) ?? [];

  const found = [];
  for (const [page, id, title, text] of sections) {
    const inTitle = score(title, 9), inPage = score(pages[page][0], id ? 3.6 : 6), inText = score(text, 2);
    const missing = terms.filter((_, i) => !inTitle[i] && !inPage[i] && !inText[i]).length;
    const door = behind.findIndex(([number, anchor]) => page === number && id === anchor);
    if (door < 0 && missing > (terms.length > 2 ? 1 : 0)) continue;
    let value = sum(inTitle) + sum(inPage) + sum(inText);
    if (title.toLowerCase() === phrase) value += 30;
    else if (text.toLowerCase().includes(phrase)) value += 5;
    for (const question of questions) if (title.toLowerCase().startsWith(question)) value += 6; // it answers one
    value *= (missing ? .5 : 1) * (1 - Math.min(.25, text.length / 24000));
    if (pages[page][2] === 'Installation') value *= 1.25;
    if (door >= 0) value = 100 - door;
    found.push({ page, id, title: door < 0 ? title : behind[door][2], text, value });
  }
  const perPage = {};
  const best = found.sort((a, b) => b.value - a.value).filter(({ page }) => (perPage[page] = (perPage[page] ?? 0) + 1) <= 2).slice(0, 8);

  const typed = [];
  for (const [command, page, id, title] of commands) {
    const itself = score(commandName(command), 3), around = score(title, 1);
    if (!itself.some(Boolean) || terms.some(({ rare }, i) => rare > .25 && !itself[i] && !around[i])) continue;
    typed.push({ command, page, id, title, value: 3 * sum(itself) + sum(around) - command.length / 60 });
  }
  return [...best.slice(0, 5), ...typed.sort((a, b) => b.value - a.value).slice(0, 3), ...best.slice(5)];
}

// around takes the part of a text where most of the words are.
function around(text, asked, length) {
  const words = wordsOf(asked).map(escaped).join('|');
  const places = words ? [...text.matchAll(new RegExp(`${BEGINS}(${words})`, 'giu'))].map((match) => match.index) : [];
  let best = 0, most = 0;
  for (const place of places) {
    const n = places.filter((other) => other >= place && other < place + length * .8).length;
    if (n > most) { most = n; best = place; }
  }
  const sentence = text.lastIndexOf('. ', best) + 2, near = best - sentence < 90;
  const from = best < 90 ? 0 : near ? sentence : text.indexOf(' ', best - 60) + 1;
  const part = text.slice(from, from + length);
  return `${from ? '… ' : ''}${from + length < text.length ? `${part.replace(/\s\S*$/, '')} …` : part}`;
}

// ---- showing

function element(tag, text = '', className = '') {
  const made = document.createElement(tag);
  made.textContent = text;
  if (className) made.className = className;
  return made;
}

// marked is an element with the text, in which the words one looks for stand out.
function marked(tag, text, asked) {
  const made = element(tag), words = wordsOf(asked).flatMap(withOthers).filter((word) => word.length > 1).map(escaped);
  if (!words.length) { made.textContent = text; return made; }
  let end = 0;
  for (const match of text.matchAll(new RegExp(`${BEGINS}(${words.join('|')})[\\p{L}\\p{N}]*`, 'giu'))) {
    made.append(text.slice(end, match.index), element('mark', match[0]));
    end = match.index + match[0].length;
  }
  made.append(text.slice(end));
  return made;
}

let data, results = [], chosen = 0, asked = '';

async function search() {
  asked = field.value.trim();
  const now = asked;
  try {
    data = await load();
  } catch {
    say('The search could not be loaded. Check the connection and type again.');
    return;
  }
  if (now !== asked) return; // one has typed on
  // Start with the first section in the menu, then one task from each room.
  results = asked ? find(data, asked) : [
    ...data.sections.filter(([page, id]) => !id && data.pages[page][2] === 'Installation')
      .map(([page, id, title, text]) => ({ page, id, title, text })),
    ...Object.values(data.doors).map(([[page, id, title]]) => ({ page, id, title })),
  ];
  if (!results.length) { say(`Nothing about “${asked}”. Try one word, or ask the Steward: it knows these pages.`); return; }
  list.replaceChildren(...results.map(row));
  count.textContent = asked ? `${results.length} result${results.length === 1 ? '' : 's'}` : '';
  choose(0);
}

function say(text) {
  results = [];
  list.replaceChildren(element('li', text, 'none'));
  passage.replaceChildren();
  count.textContent = '';
  field.removeAttribute('aria-activedescendant');
}

function row({ command, page, id, title }, i) {
  const item = element('li'), link = element('a'), [name, address, section] = data.pages[page];
  Object.assign(item, { id: `docs-result-${i}`, role: 'option' });
  Object.assign(link, { href: `${base}/${address}${id ? `#${id}` : ''}`, tabIndex: -1 });
  link.append(command ? marked('code', command, asked) : marked('b', title, asked), element('small', command || id ? name : section));
  link.addEventListener('click', () => {
    if (command) { keep('way', 'type'); dispatchEvent(new Event('way')); } // where the command is (ways.js)
    dialog.close(); // it can lead to this very page
  });
  item.addEventListener('pointermove', () => { if (chosen !== i) choose(i, false); });
  item.append(link);
  return item;
}

function choose(i, scroll = true) {
  chosen = (i + results.length) % results.length;
  [...list.children].forEach((item, n) => item.setAttribute('aria-selected', n === chosen));
  const item = list.children[chosen], { command, page, id, title } = results[chosen];
  field.setAttribute('aria-activedescendant', item.id);
  if (scroll) item.scrollIntoView({ block: 'nearest' });
  const [name, , section] = data.pages[page], text = results[chosen].text ?? data.sections.find((other) => other[0] === page && other[1] === id)?.[3] ?? '';
  passage.replaceChildren(element('small', `${section} › ${name}`), element('h3', title));
  if (command) passage.append(element('pre', command));
  passage.append(marked('p', around(text, asked, 520), asked));
}

// ---- opening it

function open(text) {
  if (!dialog.open) dialog.showModal();
  if (text) field.value = text;
  field.select();
  search();
}
for (const button of $$('.ask-docs')) button.addEventListener('click', () => open());
$('button', dialog).addEventListener('click', () => dialog.close());
dialog.addEventListener('click', (event) => { if (event.target === dialog) dialog.close(); });
field.addEventListener('input', search);
field.addEventListener('keydown', (event) => {
  const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
  if (!results.length || event.isComposing || (!step && event.key !== 'Enter')) return;
  event.preventDefault();
  if (step) choose(chosen + step); else $('a', list.children[chosen]).click();
});
addEventListener('keydown', (event) => {
  if (dialog.open || event.altKey || event.target.closest?.('input, textarea, dialog')) return;
  const withKey = event.ctrlKey || event.metaKey;
  if ((event.key === '/' && !withKey) || (event.key.toLowerCase() === 'k' && withKey)) { event.preventDefault(); open(); }
});
const fromElsewhere = new URLSearchParams(location.search).get('q'); // the home page leads here with it
if (fromElsewhere) open(fromElsewhere);
