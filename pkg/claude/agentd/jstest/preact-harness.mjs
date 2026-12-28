import './no-compile-cache.mjs';
import assert from 'node:assert/strict';
import './assert-dom-safe.mjs';
import { rmSync } from 'node:fs';
import { copyFile, cp, link, mkdir, mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises';
import { dirname, join, relative, sep } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { HTMLClasses, parseHTML } from './third_party/linkedom.mjs';

const dashboardDir = fileURLToPath(new URL('../dashboard/', import.meta.url));
const testUtilsSource = fileURLToPath(new URL('./third_party/preact-test-utils.mjs', import.meta.url));

function moduleSpecifier(fromFile, toFile) {
  let value = relative(dirname(fromFile), toFile).split(sep).join('/');
  if (!value.startsWith('.')) value = `./${value}`;
  return value;
}

function rewriteBareImports(source, fromFile, targets) {
  for (const [specifier, target] of targets) {
    const replacement = moduleSpecifier(fromFile, target);
    source = source
      .replaceAll(`"${specifier}"`, `"${replacement}"`)
      .replaceAll(`'${specifier}'`, `'${replacement}'`);
  }
  return source;
}

async function walkJS(dir) {
  const files = [];
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) files.push(...await walkJS(path));
    else if (entry.isFile() && entry.name.endsWith('.js')) files.push(path);
  }
  return files;
}

// Node does not implement browser import maps. Mirror the committed dashboard
// modules into a temporary ESM package, then rewrite only the map's bare
// specifiers to their exact same-origin targets. Relative application imports
// keep working unchanged, so tests exercise production module boundaries.
async function buildDashboardTree() {
  const dashboardHTML = await readFile(join(dashboardDir, 'dashboard.html'), 'utf8');
  const match = dashboardHTML.match(/<script type="importmap">\s*([\s\S]*?)\s*<\/script>/);
  assert.ok(match, 'dashboard contains an import map');
  const importMap = JSON.parse(match[1]);
  assert.equal(typeof importMap.imports, 'object', 'import map contains imports');

  const root = await mkdtemp(join(tmpdir(), 'tclaude-preact-tree-'));
  process.once('exit', () => rmSync(root, { recursive: true, force: true }));
  await writeFile(join(root, 'package.json'), '{"type":"module"}\n');
  await cp(join(dashboardDir, 'js'), join(root, 'js'), { recursive: true });

  const targets = new Map();
  for (const [specifier, target] of Object.entries(importMap.imports)) {
    // Every mapped target must be an embedded same-origin vendor module —
    // the property dashboard_preact_assets_test.go asserts for the browser.
    assert.match(target, /^\/static\/third_party\/[a-z0-9-]+\/[^/]+\.m?js$/);
    const source = join(dashboardDir, target.slice('/static/'.length));
    const output = join(root, target.slice('/static/'.length));
    await mkdir(dirname(output), { recursive: true });
    await cp(source, output);
    targets.set(specifier, output);
  }

  const testUtils = join(root, 'third_party/preact/preact-test-utils.mjs');
  await cp(testUtilsSource, testUtils);
  targets.set('preact/test-utils', testUtils);

  for (const file of await walkJS(root)) {
    const source = await readFile(file, 'utf8');
    await writeFile(file, rewriteBareImports(source, file, targets));
  }
  // test-utils uses .mjs, so it is outside walkJS's production .js set.
  await writeFile(
    testUtils,
    rewriteBareImports(await readFile(testUtils, 'utf8'), testUtils, targets),
  );

  const dirs = [];
  const files = [];
  const walk = async (dir) => {
    for (const entry of await readdir(dir, { withFileTypes: true })) {
      const path = join(dir, entry.name);
      if (entry.isDirectory()) { dirs.push(relative(root, path)); await walk(path); }
      else if (entry.isFile()) files.push(relative(root, path));
    }
  };
  await walk(root);
  const targetPaths = new Map([...targets].map(([specifier, path]) => [specifier, relative(root, path)]));
  return { root, dirs, files, targetPaths };
}

// Built once per test file (node --test runs each file in its own process):
// copying and rewriting the whole dashboard tree for every harness cost
// ~140ms of CPU and I/O per test on a fast machine, and it grows with the
// dashboard. Each harness then gets its own directory of hard links to it.
let dashboardTree;

async function materializeDashboardModules(t) {
  dashboardTree ??= buildDashboardTree();
  const { root, dirs, files, targetPaths } = await dashboardTree;
  // A fresh directory per harness still gives every harness fresh module
  // instances: Node keys ES modules by path, not by inode.
  const workDir = await mkdtemp(join(tmpdir(), 'tclaude-preact-dom-'));
  t.after(() => rm(workDir, { recursive: true, force: true }));
  for (const dir of dirs) await mkdir(join(workDir, dir), { recursive: true });
  await Promise.all(files.map(async (file) => {
    try {
      await link(join(root, file), join(workDir, file));
    } catch {
      // A filesystem without hard links: copy instead.
      await copyFile(join(root, file), join(workDir, file));
    }
  }));
  const targets = new Map([...targetPaths].map(([specifier, path]) => [specifier, join(workDir, path)]));
  return { workDir, targets };
}

function installDOM(t, preTeardown = []) {
  const { window } = parseHTML('<!doctype html><html><body></body></html>');
  const { document } = window;
  const globals = [...new Set([
    'window', 'document', 'Node', 'Element', 'HTMLElement', 'Event',
    'CustomEvent', 'InputEvent', 'MutationObserver', 'navigator', 'getComputedStyle',
    ...Object.keys(HTMLClasses),
  ])];
  const previous = new Map(globals.map((name) => [
    name,
    Object.getOwnPropertyDescriptor(globalThis, name),
  ]));
  for (const name of globals) {
    if (window[name] !== undefined) {
      Object.defineProperty(globalThis, name, {
        configurable: true,
        writable: true,
        value: window[name],
      });
    }
  }
  Object.defineProperty(globalThis, 'window', { configurable: true, writable: true, value: window });
  Object.defineProperty(globalThis, 'document', { configurable: true, writable: true, value: document });
  if (typeof globalThis.getComputedStyle !== 'function') {
    Object.defineProperty(globalThis, 'getComputedStyle', {
      configurable: true,
      writable: true,
      value: () => ({ animationDuration: '0s', animationDirection: 'normal', animationName: 'none' }),
    });
  }

  // LinkeDOM exposes HTMLDetailsElement but currently constructs <details> as
  // its HTMLElement base. Preserve the browser's instanceof contract used by
  // refresh.js and dock.js without making unrelated elements match.
  const detailsHasInstance = Object.getOwnPropertyDescriptor(
    window.HTMLDetailsElement,
    Symbol.hasInstance,
  );
  Object.defineProperty(window.HTMLDetailsElement, Symbol.hasInstance, {
    configurable: true,
    value: (candidate) => candidate instanceof window.HTMLElement && candidate.localName === 'details',
  });

  // LinkeDOM invokes a listener with `this` bound to the event's target rather
  // than to the node the listener sits on, which the DOM contract (and every
  // browser) makes currentTarget. Preact registers one shared proxy function
  // per event type and looks its real handler up on `this`, so a Preact
  // handler reached by BUBBLING — a pane owning the keyboard on behalf of its
  // rows, say — throws instead of running. Rebind through a wrapper so
  // delegation behaves as it does in the browser. Wrappers are memoised per
  // (node, listener) so removeEventListener still matches, which matters
  // because Preact removes handlers by passing back that same shared proxy.
  const eventTargetProto = (() => {
    let proto = Object.getPrototypeOf(document.createElement('div'));
    while (proto && !Object.getOwnPropertyDescriptor(proto, 'addEventListener')) {
      proto = Object.getPrototypeOf(proto);
    }
    return proto;
  })();
  assert.ok(eventTargetProto, 'DOM event-target prototype is reachable');
  const addDescriptor = Object.getOwnPropertyDescriptor(eventTargetProto, 'addEventListener');
  const removeDescriptor = Object.getOwnPropertyDescriptor(eventTargetProto, 'removeEventListener');
  const rebound = new WeakMap();
  const reboundListener = (node, listener) => {
    let perNode = rebound.get(node);
    if (!perNode) rebound.set(node, perNode = new Map());
    let wrapper = perNode.get(listener);
    if (!wrapper) {
      wrapper = function reboundToCurrentTarget(event) {
        const self = event.currentTarget ?? node;
        return typeof listener === 'function'
          ? listener.call(self, event)
          : listener.handleEvent(event);
      };
      perNode.set(listener, wrapper);
    }
    return wrapper;
  };
  Object.defineProperty(eventTargetProto, 'addEventListener', {
    configurable: true,
    value(type, listener, options) {
      if (!listener) return addDescriptor.value.call(this, type, listener, options);
      return addDescriptor.value.call(this, type, reboundListener(this, listener), options);
    },
  });
  Object.defineProperty(eventTargetProto, 'removeEventListener', {
    configurable: true,
    value(type, listener, options) {
      if (!listener) return removeDescriptor.value.call(this, type, listener, options);
      return removeDescriptor.value.call(this, type, reboundListener(this, listener), options);
    },
  });

  // LinkeDOM intentionally does not emulate browsing-context focus. This tiny
  // patch supplies the activeElement contract needed to prove that Preact's
  // keyed reconciliation preserves the focused node; all DOM/events/querying
  // still come from the maintained runtime.
  let activeElement = document.body;
  Object.defineProperty(document, 'activeElement', {
    configurable: true,
    get() {
      if (!activeElement?.isConnected) activeElement = document.body;
      return activeElement;
    },
  });
  const focusDescriptor = Object.getOwnPropertyDescriptor(window.HTMLElement.prototype, 'focus');
  const blurDescriptor = Object.getOwnPropertyDescriptor(window.HTMLElement.prototype, 'blur');
  Object.defineProperty(window.HTMLElement.prototype, 'focus', {
    configurable: true,
    value() {
      const previous = document.activeElement;
      if (previous === this) return;
      if (previous && previous !== document.body) {
        previous.dispatchEvent(new window.Event('blur'));
      }
      activeElement = this;
      this.dispatchEvent(Object.assign(new window.Event('focus'), { relatedTarget: previous === document.body ? null : previous }));
    },
  });
  Object.defineProperty(window.HTMLElement.prototype, 'blur', {
    configurable: true,
    value() {
      if (document.activeElement !== this) return;
      this.dispatchEvent(new window.Event('blur'));
      activeElement = document.body;
    },
  });

  t.after(async () => {
    // Pending mount cleanups need the DOM globals this hook is about to
    // remove, and node:test runs after-hooks FIFO — a hook mount() registers
    // later would fire after this teardown and crash on the missing
    // `document`. Flush them here instead, before the globals go away.
    for (const cleanup of preTeardown.splice(0).reverse()) await cleanup();
    Object.defineProperty(eventTargetProto, 'addEventListener', addDescriptor);
    Object.defineProperty(eventTargetProto, 'removeEventListener', removeDescriptor);
    if (detailsHasInstance) {
      Object.defineProperty(window.HTMLDetailsElement, Symbol.hasInstance, detailsHasInstance);
    } else {
      delete window.HTMLDetailsElement[Symbol.hasInstance];
    }
    if (focusDescriptor) Object.defineProperty(window.HTMLElement.prototype, 'focus', focusDescriptor);
    else delete window.HTMLElement.prototype.focus;
    if (blurDescriptor) Object.defineProperty(window.HTMLElement.prototype, 'blur', blurDescriptor);
    else delete window.HTMLElement.prototype.blur;
    for (const [name, descriptor] of previous) {
      if (descriptor === undefined) delete globalThis[name];
      else Object.defineProperty(globalThis, name, descriptor);
    }
  });
  return { window, document };
}

function normalize(text) {
  return String(text ?? '').replace(/\s+/g, ' ').trim();
}

function labelFor(root, element) {
  if (!element.id) return null;
  return [...root.querySelectorAll('label')]
    .find((label) => label.getAttribute('for') === element.id) ?? null;
}

function accessibleName(root, element) {
  const ariaLabel = element.getAttribute('aria-label');
  if (ariaLabel) return normalize(ariaLabel);
  const labelledBy = element.getAttribute('aria-labelledby');
  if (labelledBy) {
    return normalize(labelledBy.split(/\s+/)
      .map((id) => root.querySelector(`[id="${id}"]`)?.textContent)
      .join(' '));
  }
  return normalize(labelFor(root, element)?.textContent ?? element.textContent);
}

const implicitRoleSelectors = {
  button: 'button,input[type="button"],input[type="submit"],input[type="reset"]',
  textbox: 'textarea,input:not([type]),input[type="text"],input[type="search"],input[type="email"]',
  link: 'a[href]',
};

function matchesName(actual, expected) {
  return expected instanceof RegExp ? expected.test(actual) : actual === normalize(expected);
}

export function getByRole(root, role, options = {}) {
  const selector = [`[role="${role}"]`, implicitRoleSelectors[role]].filter(Boolean).join(',');
  const matches = [...root.querySelectorAll(selector)]
    .filter((element) => options.name === undefined || matchesName(accessibleName(root, element), options.name));
  assert.equal(matches.length, 1, `expected one ${role} named ${String(options.name)}, found ${matches.length}`);
  return matches[0];
}

export function getByLabelText(root, expected) {
  const labels = [...root.querySelectorAll('label')]
    .filter((label) => matchesName(normalize(label.textContent), expected));
  assert.equal(labels.length, 1, `expected one label ${String(expected)}, found ${labels.length}`);
  const label = labels[0];
  const control = label.getAttribute('for')
    ? root.querySelector(`[id="${label.getAttribute('for')}"]`)
    : label.querySelector('input,textarea,select,button');
  assert.ok(control, `label ${String(expected)} has a control`);
  return control;
}

export async function createPreactHarness(t) {
  const { workDir, targets } = await materializeDashboardModules(t);
  const pendingUnmounts = [];
  const { window, document } = installDOM(t, pendingUnmounts);
  const loadTarget = (specifier) => import(pathToFileURL(targets.get(specifier)));
  const [preact, hooks, signals, htmModule, testUtils] = await Promise.all([
    loadTarget('preact'),
    loadTarget('preact/hooks'),
    loadTarget('@preact/signals'),
    loadTarget('htm'),
    loadTarget('preact/test-utils'),
  ]);
  const html = htmModule.default.bind(preact.h);

  const importDashboardModule = (path) => import(pathToFileURL(join(workDir, path)));
  // The tree's files are hard links shared with every other harness of this
  // test file: unlink before writing, so an edit replaces only this harness's
  // copy instead of writing through to all of them.
  const replaceDashboardModule = async (path, source) => {
    const file = join(workDir, path);
    await rm(file, { force: true });
    await writeFile(file, source);
  };
  const fireEvent = (element, type, init = {}) => {
    const event = new window.Event(type, { bubbles: true, cancelable: true });
    Object.assign(event, init);
    element.dispatchEvent(event);
    return event;
  };
  const input = async (element, value) => {
    element.value = value;
    await testUtils.act(() => fireEvent(element, 'input'));
  };
  const mount = async (vnode, container) => {
    const ownsContainer = container === undefined;
    if (ownsContainer) container = document.body.appendChild(document.createElement('div'));
    await testUtils.act(() => preact.render(vnode, container));
    // Unmount idempotently, and ALSO at test teardown: an assertion that
    // throws between mount and the test's own unmount() otherwise leaks the
    // component's effects — a leaked setInterval keeps the Node event loop
    // alive, so the runner reports nothing and the suite hangs to the CI
    // timeout instead of printing the failure. Registered on installDOM's
    // pre-teardown list (not t.after directly): after-hooks run FIFO, so a
    // hook added here would fire only after the DOM globals are gone.
    let unmounted = false;
    const unmount = async () => {
      if (unmounted) return;
      unmounted = true;
      await testUtils.act(() => preact.render(null, container));
      if (ownsContainer) container.remove();
    };
    pendingUnmounts.push(unmount);
    return {
      container,
      rerender: async (next) => testUtils.act(() => preact.render(next, container)),
      unmount,
    };
  };

  return {
    window,
    document,
    html,
    preact,
    hooks,
    signals,
    act: testUtils.act,
    fireEvent,
    input,
    mount,
    importDashboardModule,
    replaceDashboardModule,
    getByRole,
    getByLabelText,
  };
}
