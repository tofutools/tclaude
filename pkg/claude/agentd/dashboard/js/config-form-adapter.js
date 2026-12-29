import { COST_FACTOR_HARNESSES } from './cost-factors.js';
import { SIDE_PANEL_TOGGLES, SIDE_PANEL_TUNING_FIELDS, sidePanelTuningId } from './side-panel-tuning-fields.js';
import { COMMA_PAUSE_DEFAULT, CONTINUOUS_IDLE_DEFAULT, CONTINUOUS_IDLE_MAX, CONTINUOUS_IDLE_MIN, PERIOD_PAUSE_DEFAULT, SILENCE_SEND_DEFAULT, SILENCE_SEND_MAX, SILENCE_SEND_MIN, VOICE_ACTIONS, VOICE_PAUSE_MAX, VOICE_PAUSE_MIN, storedVoicePhrases, voiceClashProblem, voiceFormPhrase, voicePausesProblem } from './voice-config.js';
import { syncVoiceSection } from './voice-config-section.js';
import { $, $$ } from './helpers.js';
import { lineDiff as configLineDiff } from './line-diff.js';
import { CLOSE_TAB_EVENTS, CLOSE_TAB_TARGETS, closeTabsChecked, closeTabsStored } from './terminal-close-tabs.js';
import { dashboardState } from './snapshot-store.js';
import { KEYBINDINGS_LIST, validOverride } from './keybindings.js';
import { loadProfiles, findProfileByHandle, profileChoices } from './profiles.js';
import { loadSandboxProfiles } from './sandbox-profiles-data.js';
import { shellConfirm } from './shell-state.js';
import { assembleBackup, populateBackup, setResticInstalled, syncBackup } from './backup-settings.js';
import { clearedSecrets, configAccess, configNodeLabel, configPeerTarget, remoteAccess, setConfigAccess, withholdUnreplaced } from './config-access.js';
import { nodeFetch } from './node-api.js';
import { CUSTOM_TIMEOUT_DEFAULT, SCHEDULE_DEFAULTS, invalidateSelfUpdateMeta, loadSelfUpdateMeta, managerName, methodInfo, needsPackageManagerAck, selfUpdateDeps, selfUpdateDraft, selfUpdateLoads, selfUpdateMeta } from './config-self-update.js';

let configLifecycle = {};
const fallbackLists = new Map();
let configDependencies = {
  toast: () => {},
  isCyclingTabs: () => false,
  fetchImpl: (...args) => globalThis.fetch(...args),
  confirmDiff: async () => false,
  confirm: (options) => shellConfirm(options),
  lists: {
    get: id => fallbackLists.get(id) || [],
    set: (id, values) => fallbackLists.set(id, values),
  },
};
export function configureConfigLifecycle(callbacks = {}) { configLifecycle = callbacks; }
export function configureConfigAdapter(dependencies = {}) {
  configDependencies = { ...configDependencies, ...dependencies };
  selfUpdateDeps.fetchImpl = configDependencies.fetchImpl;
}
const latestSnapshot = () => dashboardState.snapshot.value || {};

// configFetch reaches the node the tab edits: a fused view's picked peer
// through this node's proxy (config-access.js), else the page's own node.
function configFetch() {
  const peer = configPeerTarget();
  return peer ? nodeFetch(peer.id, { fetchImpl: configDependencies.fetchImpl }) : configDependencies.fetchImpl;
}
// configTargetID names the node a load or save was made for, so an answer
// that arrives after the fused view switched node is dropped.
const configTargetID = () => configPeerTarget()?.id || '';

// ===================================================================
// Config tab — visual editor for ~/.tclaude/config.json
//
// The form binds to a deep clone of the loaded config, so a Config
// field with no dedicated widget still round-trips. A JSON key absent
// from tclaude's config schema is dropped by the server's typed
// decode (pre-existing config.Load behaviour) — the server reports
// such keys and the tab shows a warning on load. Save is two-phase: a
// dry-run POST validates server-side and returns the canonical
// "after" JSON, diffed against the on-disk baseline and shown in a
// confirmation modal before the real write. The POST carries that
// baseline so the server can 409 if the file drifted underneath.
// ===================================================================
let configObj = null;     // last loaded full config object (clone source)
let configBaseRaw = '';   // canonical JSON of the config currently on disk
let configLoaded = false;
// configLoadedFor is the node the form holds (configTargetID): a save while
// a picked node's config is still loading is refused, so one node's form
// (and its secrets) never goes to another.
let configLoadedFor = '';
let configFileMalformed = false; // on-disk file is corrupt → form shows defaults
let configBindingEpoch = 0;
let configPath = '';      // the loaded config's file path ('' when the node does not name it)

function cfgInt(id, fallback) {
  const v = parseInt($('#' + id).value, 10);
  return Number.isFinite(v) ? v : fallback;
}
function cfgPositiveSafeInt(id, label) {
  const v = Number($('#' + id).value.trim());
  if (!Number.isSafeInteger(v) || v <= 0) {
    throw new Error(label + ' must be a positive whole number');
  }
  return v;
}
// cfgOptionalInt is a whole number from min, or undefined for an empty field, which
// stands for the default.
function cfgOptionalInt(id, label, min, max = Infinity) {
  const field = $('#' + id);
  const raw = field.value.trim();
  if (raw === '' && !field.validity?.badInput) return undefined;
  const v = Number(raw);
  if (raw === '' || !Number.isSafeInteger(v) || v < min || v > max) throw new Error(`${label} must be a whole number from ${min}${max < Infinity ? ` to ${max}` : ''}, or empty`);
  return v;
}
function cfgFloat(id, fallback) {
  const v = parseFloat($('#' + id).value);
  return Number.isFinite(v) ? v : fallback;
}
function setSelectValue(select, value) {
  if (!select) return;
  const wanted = String(value ?? '');
  const options = Array.from(select.querySelectorAll('option'));
  options.forEach(option => {
    option.removeAttribute('selected');
    option.selected = false;
  });
  const selected = options.find(option => (option.getAttribute('value') ?? option.value ?? '') === wanted);
  if (selected) {
    selected.setAttribute('selected', '');
    selected.selected = true;
  }
}
function controlValue(control) {
  if (!control) return '';
  if (control.tagName === 'SELECT') {
    const options = Array.from(control.querySelectorAll('option'));
    // The selected attribute is the initial/default selection; browsers leave
    // it on that option when the user chooses another one and update only the
    // live selected property. Prefer that live state, falling back to the
    // attribute for lightweight DOM implementations.
    const selected = options.find(option => option.selected)
      || options.find(option => option.hasAttribute('selected'));
    return selected?.getAttribute('value') ?? selected?.value
      ?? options[0]?.getAttribute('value') ?? options[0]?.value ?? '';
  }
  return control.value;
}
function makeOption(value, label = value) {
  const option = document.createElement('option');
  option.value = value;
  option.textContent = label;
  return option;
}
function replaceOptions(select, entries) {
  select?.replaceChildren(...entries.map(([value, label]) => makeOption(value, label)));
}

const terminalAliases = {
  iterm: 'iterm2',
  terminal: 'terminal-app',
  'terminal.app': 'terminal-app',
  terminalapp: 'terminal-app',
  apple: 'terminal-app',
  gnome: 'gnome-terminal',
  xfce: 'xfce4-terminal',
  xfce4: 'xfce4-terminal',
  'x-terminal': 'x-terminal-emulator',
};

function setTerminalSelectValue(select, value) {
  if (!select) return;
  select.querySelectorAll('option[data-current-terminal]').forEach(option => option.remove());
  const raw = String(value ?? '').trim();
  const canonical = terminalAliases[raw.toLowerCase()] || raw.toLowerCase();
  const known = Array.from(select.querySelectorAll('option'))
    .some(option => (option.getAttribute('value') ?? option.value ?? '') === canonical);
  if (raw && !known) {
    const current = makeOption(raw, `${raw} (current value)`);
    current.setAttribute('data-current-terminal', '');
    select.appendChild(current);
    setSelectValue(select, raw);
    return;
  }
  setSelectValue(select, canonical);
}

// populateAskSelects fills the Ask-defaults Model / Effort dropdowns from
// the snapshot's harness catalog (the same source the spawn modal uses),
// so the lists track the server-side catalog with no hardcoded model list.
// Each select gets a leading "Built-in default" option (empty value = unpinned,
// resolves to the built-in default server-side). The claude harness is
// the only one wired for `tclaude ask` today; a hand-set value absent from
// the catalog is added back by setAskSelectValue so it still round-trips.
function populateAskSelects() {
  const harnesses = latestSnapshot().harnesses || [];
  const claude = harnesses.find(h => h.name === 'claude') || {};
  fillAskSelect($('#ask-model'), claude.models || []);
  fillAskSelect($('#ask-effort'), claude.effort_levels || []);
}
function fillAskSelect(sel, values) {
  if (!sel) return;
  replaceOptions(sel, [['', 'Built-in default'], ...(values || []).map(value => [value, value])]);
}
// populateAskProfileSelect fills the Ask-defaults Profile dropdown from the
// saved spawn profiles (the Groups-tab profiles), selecting `selected`. A
// chosen profile supplies the harness/model/effort a FRESH `tclaude ask` runs
// at (JOH-252) — the harness-independent way to ask Codex as well as Claude —
// so it overrides the Model/Effort selects, which applyAskProfileState then
// greys out. The fetch is async + best-effort: an endpoint error leaves just
// the "(none)" option. A hand-set profile that's since been deleted is kept as
// a "(missing)" option so the form shows what's on disk, not a silent reset.
async function populateAskProfileSelect(selected) {
  const bindingEpoch = configBindingEpoch;
  const sel = $('#ask-profile');
  if (!sel) return;
  const selectedName = (selected || '').trim();

  // Seed the selection SYNCHRONOUSLY before the async list load, so a Save that
  // races ahead of loadProfiles() still reads the real profile name off
  // #ask-profile rather than an empty value (which assembleConfig would persist
  // as "delete ask.profile", silently clearing a saved profile).
  replaceOptions(sel, [['', '(none — use Model/Effort below)']]);
  if (selectedName) {
    const pending = document.createElement('option');
    pending.value = selectedName;
    pending.textContent = `${selectedName} (loading…)`;
    sel.appendChild(pending);
  }
  setSelectValue(sel, selectedName);
  applyAskProfileState();

  let profiles = [];
  try { profiles = await loadProfiles(); } catch { profiles = []; }
  if (bindingEpoch !== configBindingEpoch || sel !== $('#ask-profile')) return;
  replaceOptions(sel, [['', '(none — use Model/Effort below)'], ...profileChoices(profiles).map(choice => [choice.value, choice.label])]);
  if (selectedName && !findProfileByHandle(profiles, selectedName)) {
    const o = document.createElement('option');
    o.value = selectedName;
    o.textContent = `${selectedName} (missing)`;
    sel.appendChild(o);
  }
  setSelectValue(sel, selectedName);
  applyAskProfileState();
}

const askSandboxModes = [
  ['auto', 'Auto (dashboard global + group rules for this dir)'],
  ['global', 'Dashboard global default'],
  ['off', 'Off'],
];

async function populateAskSandboxSelect(selected) {
  const bindingEpoch = configBindingEpoch;
  const sel = $('#ask-sandbox');
  if (!sel) return;
  const raw = (selected || 'global').trim() || 'global';
  const value = askSandboxModes.some(([mode]) => mode === raw) || raw.startsWith('profile:') ? raw : `profile:${raw}`;
  const seed = [...askSandboxModes];
  if (value.startsWith('profile:')) seed.push([value, `${value.slice(8)} (loading…)`]);
  replaceOptions(sel, seed);
  setSelectValue(sel, value);
  let profiles = [];
  try { profiles = await loadSandboxProfiles(); } catch { profiles = []; }
  if (bindingEpoch !== configBindingEpoch || sel !== $('#ask-sandbox')) return;
  const currentValue = controlValue(sel).trim() || value;
  const choices = profiles.map(profile => [`profile:${profile.name}`, profile.name]);
  if (currentValue.startsWith('profile:') && !profiles.some(profile => `profile:${profile.name}` === currentValue)) {
    choices.push([currentValue, `${currentValue.slice(8)} (missing — choose another profile)`]);
  }
  replaceOptions(sel, [...askSandboxModes.slice(0, 2), ...choices, askSandboxModes[2]]);
  setSelectValue(sel, currentValue);
}

// applyAskProfileState greys out the Model / Effort selects while a profile is
// chosen — the profile supplies those, so the selects are inert (their stored
// values are kept, for when the profile is cleared) — and shows a one-line
// note. Called on load and on every Profile change.
function applyAskProfileState() {
  const sel = $('#ask-profile');
  const active = !!controlValue(sel);
  const model = $('#ask-model'), effort = $('#ask-effort');
  if (model) model.disabled = active;
  if (effort) effort.disabled = active;
  const note = $('#ask-profile-state');
  if (note) {
    note.textContent = active
      ? `Profile “${controlValue(sel)}” supplies the harness/model/effort — the Model/Effort below are ignored.`
      : '';
  }
}

// setAskSelectValue selects value, first adding it as an option when the
// catalog doesn't list it (a hand-edited full model ID), so the form shows
// what is actually on disk rather than silently snapping to another option.
function setAskSelectValue(sel, value) {
  if (!sel) return;
  value = value || '';
  if (value && !Array.from(sel.querySelectorAll('option')).some(o => (o.getAttribute('value') ?? o.value) === value)) {
    const o = document.createElement('option');
    o.value = value;
    o.textContent = value;
    sel.appendChild(o);
  }
  setSelectValue(sel, value);
}

// populateProfileSelect fills the Scribe and Steward Profile dropdowns from
// the saved spawn profiles (the Groups-tab profiles), selecting `selected`. A
// chosen profile is the launch shape a FRESHLY summoned scribe adopts
// (JOH-371) — the harness-independent way to run scribes on Codex as well as
// Claude. Profile-only (no Model/Effort twins like Ask): the profile carries
// those. The fetch is async + best-effort: an endpoint error leaves just the
// "(default)" option. A hand-set profile that's since been deleted is kept as a
// "(missing)" option so the form shows what's on disk, not a silent reset.
async function populateProfileSelect(selector, defaultLabel, selected) {
  const bindingEpoch = configBindingEpoch;
  const sel = $(selector);
  if (!sel) return;
  const selectedName = (selected || '').trim();

  // Seed the selection SYNCHRONOUSLY before the async list load, so a Save that
  // races ahead of loadProfiles() still reads the real profile name off
  // the select rather than an empty value (which assembleConfig would persist
  // as a delete, silently clearing a saved profile).
  replaceOptions(sel, [['', defaultLabel]]);
  if (selectedName) {
    const pending = document.createElement('option');
    pending.value = selectedName;
    pending.textContent = `${selectedName} (loading…)`;
    sel.appendChild(pending);
  }
  setSelectValue(sel, selectedName);

  let profiles = [];
  try { profiles = await loadProfiles(); } catch { profiles = []; }
  if (bindingEpoch !== configBindingEpoch || sel !== $(selector)) return;
  replaceOptions(sel, [['', defaultLabel], ...profileChoices(profiles).map(choice => [choice.value, choice.label])]);
  if (selectedName && !findProfileByHandle(profiles, selectedName)) {
    const o = document.createElement('option');
    o.value = selectedName;
    o.textContent = `${selectedName} (missing)`;
    sel.appendChild(o);
  }
  setSelectValue(sel, selectedName);
}

function renderCfgStringList(containerId, values, datalistId, placeholder) {
  configDependencies.lists.set(containerId, [...(values || [])]);
}
function renderCfgTransitionList(values) {
  configDependencies.lists.set('cfg-notif-transitions', (values || []).map(value => ({ ...value })));
}
function readCfgStringList(containerId) {
  return configDependencies.lists.get(containerId).map(value => String(value).trim()).filter(Boolean);
}
function readCfgTransitionList() {
  return configDependencies.lists.get('cfg-notif-transitions').flatMap(item => {
    const from = String(item.from || '').trim();
    const to = String(item.to || '').trim();
    // A row with either side filled is kept (a half-filled row then
    // surfaces as a server validation error rather than silently
    // vanishing); a fully blank row is dropped.
    return from || to ? [{ from, to }] : [];
  });
}

// The "Notify me when an agent…" checklist is a friendly view over the
// raw transition rules: each canonical destination state maps to one
// wildcard rule {from:"*", to:<state>}. The raw "Advanced" list
// (#cfg-notif-transitions) stays the single source of truth read by
// assembleConfig — the checklist just reflects it and mutates it in
// place, so the two never disagree and from-specific / non-canonical
// rules round-trip untouched.
function syncCfgNotifyTypes() {
  const rules = readCfgTransitionList();
  $$('#cfg-notif-types [data-cfg-notify-type]').forEach(cb => {
    const to = cb.getAttribute('data-cfg-notify-type');
    cb.checked = rules.some(r => r.from === '*' && r.to === to);
  });
}
function setCfgNotifyType(to, on) {
  // Drop every wildcard rule for this destination, re-add one iff checked,
  // and leave all other rules (from-specific or non-canonical) intact.
  const rules = readCfgTransitionList().filter(r => !(r.from === '*' && r.to === to));
  if (on) rules.push({ from: '*', to });
  configDependencies.lists.set('cfg-notif-transitions', rules);
  syncCfgNotifyTypes();
}

function renderCfgThresholdList(values) {
  configDependencies.lists.set('cfg-precompact-thresholds', (values || []).map(value => ({ ...value })));
}
function readCfgThresholdList() {
  return configDependencies.lists.get('cfg-precompact-thresholds').flatMap(item => {
    const w = String(item.window_size ?? '').trim();
    const m = String(item.min_tokens ?? '').trim();
    // A row with either side filled is kept so a half-filled row
    // surfaces as a server validation error instead of silently
    // vanishing; a fully blank row is dropped.
    return w || m ? [{ window_size: parseInt(w, 10) || 0, min_tokens: parseInt(m, 10) || 0 }] : [];
  });
}

// syncCfgEnables greys out the companion inputs of any unchecked
// enable toggle, so the form reads the way it behaves.
// GITLAB_HOSTS_LIST holds agent.git_proxy.gitlab_hosts as {host, base} rows.
const GITLAB_HOSTS_LIST = 'cfg-gitproxy-gitlab-hosts';

// syncCfgGitProxy shows the custom protected-branch list only while Custom is
// picked.
function syncCfgGitProxy() {
  const wrap = $('#cfg-gitproxy-protected-wrap');
  if (wrap) wrap.hidden = $('#cfg-gitproxy-protected-mode').value !== 'custom';
}

// assembleGitProxy writes the keys the Git & forges form owns onto the agent
// block, keeping any git_proxy key it has no control for. It throws on what
// the server could not tell apart from a deliberate choice: a Custom list
// left empty (which would save as "protect nothing") and one host given two
// bases.
function assembleGitProxy(agent) {
  const gp = (agent.git_proxy && typeof agent.git_proxy === 'object') ? agent.git_proxy : {};
  const remotes = readCfgStringList('cfg-gitproxy-remotes');
  if (remotes.length) gp.allowed_remotes = remotes; else delete gp.allowed_remotes;
  const mode = $('#cfg-gitproxy-protected-mode').value;
  if (mode === 'custom') {
    const refs = readCfgStringList('cfg-gitproxy-protected');
    if (!refs.length) throw new Error('Protected branches: Custom needs at least one branch. To protect none, pick None.');
    gp.protected_refs = refs;
  } else if (mode === 'none') {
    gp.protected_refs = [];
  } else {
    delete gp.protected_refs;
  }
  if ($('#cfg-gitproxy-forcepush').checked) gp.allow_force_push = true; else delete gp.allow_force_push;
  for (const [id, key] of [['cfg-gitproxy-sshkey', 'ssh_key'], ['cfg-gitproxy-ghtoken', 'github_token_file'],
    ['cfg-gitproxy-gltoken', 'gitlab_token_file']]) {
    const value = $(`#${id}`).value.trim();
    if (value) gp[key] = value; else delete gp[key];
  }
  const hosts = {};
  for (const row of configDependencies.lists.get(GITLAB_HOSTS_LIST) || []) {
    const host = String(row.host || '').trim();
    const base = String(row.base || '').trim();
    if (!host && !base) continue;
    if (Object.hasOwn(hosts, host) && hosts[host] !== base) {
      throw new Error(`GitLab instances: ${host || 'an empty host'} is listed twice with different base URLs.`);
    }
    hosts[host] = base;
  }
  if (Object.keys(hosts).length) gp.gitlab_hosts = hosts; else delete gp.gitlab_hosts;
  if (Object.keys(gp).length) agent.git_proxy = gp; else delete agent.git_proxy;
}

function syncCfgEnables() {
  $('#cfg-precompact-blockmanual').disabled = !$('#cfg-precompact-enabled').checked;
  const rl = $('#cfg-ratelimit-enabled').checked;
  $('#cfg-ratelimit-5h').disabled = !rl;
  $('#cfg-ratelimit-7d').disabled = !rl;
  $('#cfg-agent-spawnmax').disabled = !$('#cfg-agent-spawnmax-enabled').checked;
  $('#cfg-agent-retired-cleanup-days').disabled = !$('#cfg-agent-retired-cleanup-enabled').checked;
  const nudge = $('#cfg-nudge-enabled').checked;
  $('#cfg-nudge-min').disabled = !nudge;
  $('#cfg-nudge-interval').disabled = !nudge;
}

// REMOTE_DEFAULT_PORT is the conventional tclaude HTTPS port — what
// `tclaude remote-access setup --bind 0.0.0.0:8443` and the docs use. The
// Config tab falls back to it when the listener is enabled without an explicit
// port, so a one-click enable yields a complete bind.
const REMOTE_DEFAULT_PORT = '8443';

// splitBind / joinBind decompose the single config.json `remote_access.bind`
// (a host:port string) into the two form fields and back. The Config tab edits
// interface + port separately for clarity, but the stored key stays one bind
// string so there is no second source of truth. Split on the LAST colon so an
// IPv6 host ("[::]:8443") survives; an empty join is "" (block dropped).
function splitBind(bind) {
  bind = (bind || '').trim();
  if (!bind) return { host: '', port: '' };
  const i = bind.lastIndexOf(':');
  if (i < 0) return { host: bind, port: '' };
  return { host: bind.slice(0, i), port: bind.slice(i + 1) };
}
function joinBind(host, port) {
  host = (host || '').trim();
  port = (port || '').trim();
  if (!host && !port) return '';
  // An empty host defaults to 0.0.0.0 (all interfaces); an empty port leaves a
  // trailing ":" so the server's Validate flags "set a port" rather than the
  // listener silently grabbing a random one.
  return (host || '0.0.0.0') + ':' + port;
}

// syncCfgRemoteStatus renders the live remote-access status line from the latest
// snapshot (material generated? listener running?) combined with the unsaved
// form state. It is the foot-gun guard: enabling without running
// `tclaude remote-access setup` first is a silent no-op, so the UI says so.
function syncCfgRemoteStatus() {
  const el = $('#cfg-remote-status');
  if (!el) return;
  const ra = latestSnapshot().remote_access || {};
  const enabled = $('#cfg-remote-enabled').checked;
  // Mirror assembleConfig's effective port so the "live on …" comparison and
  // the saved bind agree (a blank port while enabled resolves to 8443).
  let port = $('#cfg-remote-port').value.trim();
  if (enabled && !port) port = REMOTE_DEFAULT_PORT;
  const bind = joinBind($('#cfg-remote-host').value, port);
  el.classList.remove('ok', 'warn');

  if (enabled && !ra.material_exists) {
    el.classList.add('warn');
    el.textContent = '⚠ No certificates yet — run `tclaude remote-access setup` on the host first. ' +
      'Enabling without it does nothing.';
    return;
  }
  if (!enabled) {
    el.textContent = ra.running
      ? 'Listener is currently running — save (disabled) and restart agentd to take it down.'
      : 'Off — the dashboard stays loopback-only.';
    return;
  }
  // Enabled, with material present.
  if (ra.running && ra.running_bind === bind) {
    el.classList.add('ok');
    el.textContent = '✓ Listener live on https://' + bind + ' (mTLS + passphrase).';
    return;
  }
  el.classList.add('warn');
  el.textContent = ra.running
    ? 'Listener running on ' + ra.running_bind + ' — restart agentd to apply the new address.'
    : 'Ready — restart agentd to start the listener on ' + (bind || '(set an interface + port)') + '.';
}

function populateConfigForm(cfg) {
  cfg = cfg || {};
  setSelectValue($('#cfg-log-level'), cfg.log_level || 'info');
  $('#cfg-startup-timing').checked = !!cfg.startup_timing;
  setTerminalSelectValue($('#cfg-terminal'), cfg.terminal || '');
  const pcg = cfg.pre_compact_guard || {};
  $('#cfg-precompact-enabled').checked = !!pcg.enabled;
  $('#cfg-precompact-blockmanual').checked = !!pcg.block_manual;
  renderCfgThresholdList(pcg.thresholds || []);

  // Resume-from-summary prompt thresholds — blank when unset (Claude Code's
  // own default); a stored value (incl. 0 = always show) renders as-is so the
  // human sees exactly what's on disk, including the large suppress sentinel.
  const cr = cfg.claude_resume || {};
  $('#cfg-resume-minutes').value = cr.threshold_minutes != null ? cr.threshold_minutes : '';
  $('#cfg-resume-tokens').value = cr.token_threshold != null ? cr.token_threshold : '';

  // claude_cleanup_period_days — the Claude Code cleanupPeriodDays override
  // tclaude feeds into ~/.claude/settings.json. Blank when unset (Claude Code's
  // own 30-day default stands); a stored value shows as-is.
  $('#cfg-claude-cleanup-days').value = (cfg.claude_cleanup_period_days != null && cfg.claude_cleanup_period_days !== 0)
    ? cfg.claude_cleanup_period_days : '';

  $('#cfg-record-hooks').checked = !!cfg.record_hooks;

  // broker.enforce_limits — off (shadow mode) unless explicitly set.
  $('#cfg-broker-enforce').checked = !!(cfg.broker || {}).enforce_limits;

  // tui.color_scheme — the interactive watch views' palette. Absent/unknown
  // resolves to 'default'; only 'dark-high-contrast' is the non-default choice.
  setSelectValue($('#cfg-tui-color-scheme'), (cfg.tui && cfg.tui.color_scheme === 'dark-high-contrast')
    ? 'dark-high-contrast' : 'default');

  $('#cfg-focus-raiseonly').checked = !!(cfg.focus && cfg.focus.raise_only);
  // window_title: on is the default, so it's checked unless an explicit
  // focus.window_title:false (skip the title) unchecks it.
  $('#cfg-focus-window-title').checked = !(cfg.focus && cfg.focus.window_title === false);

  // focus.tile — auto-tiling after a bulk focus. Layout blank/absent
  // shows as "grid" (its resolved default); gap/margin blank when unset
  // so the human sees exactly what's on disk (an explicit 0 stays 0).
  const tile = (cfg.focus && cfg.focus.tile) || {};
  $('#cfg-focus-tile').checked = !!tile.enabled;
  setSelectValue($('#cfg-focus-tile-layout'), tile.layout || 'grid');
  $('#cfg-focus-tile-resize').checked = !!tile.resize;
  $('#cfg-focus-tile-gap').value = (tile.gap != null) ? tile.gap : '';
  $('#cfg-focus-tile-margin').value = (tile.margin != null) ? tile.margin : '';

  // Cost display multiplier — blank when unset (no adjustment); a stored
  // value shows as-is so the human sees exactly what's on disk.
  const cf = cfg.cost && cfg.cost.estimate_factor;
  $('#cfg-cost-factor').value = (cf != null && cf !== '') ? cf : '';
  for (const { key } of COST_FACTOR_HARNESSES) {
    $(`#cfg-cost-factor-${key}`).value = cfg.cost?.harness_factors?.[key] ?? '';
  }
  // Show the Costs tab + per-agent cost on a subscription (WHAT-IF mode).
  // Default off (auto-hide on subscription).
  $('#cfg-cost-show-on-subscription').checked = !!(cfg.cost && cfg.cost.show_on_subscription);
  // cost.gemini_billing — absent/unknown resolves to 'auto'.
  const geminiBilling = cfg.cost && cfg.cost.gemini_billing;
  setSelectValue($('#cfg-cost-gemini-billing'),
    (geminiBilling === 'api' || geminiBilling === 'subscription') ? geminiBilling : 'auto');

  // OpenCode legacy long-context WHAT-IF pricing — blank when unset so the
  // documented Go default (272000) remains visibly a default, not persisted
  // configuration. Explicit zero/negative hand-edits render as-is so a save
  // surfaces the validation error.
  const ocLegacyCutoff = cfg.opencode && cfg.opencode.legacy_long_context_pricing_cutoff;
  $('#cfg-opencode-legacy-long-context-pricing-cutoff').value =
    (ocLegacyCutoff != null) ? ocLegacyCutoff : '';

  // Usage readout — statusline/cached by default, with an explicit opt-in for
  // periodic Anthropic usage API polling. Idle timeout is how long the Claude
  // 5h/7d bars keep their last-known reading after the source goes quiet.
  // Blank when unset (the Go default, 72h). A stored value shows as-is so the
  // human sees exactly what's on disk.
  $('#cfg-usage-poll-anthropic-api').checked = !!(cfg.usage && cfg.usage.poll_anthropic_api);
  const uit = cfg.usage && cfg.usage.idle_timeout;
  $('#cfg-usage-idle-timeout').value = (uit != null && uit !== '') ? uit : '';

  // Vegas music in regular mode — surface the Vegas tab / volume mixer /
  // radio outside slop mode. Default off; lives in the slop block.
  $('#cfg-slop-vegas-regular').checked = !!(cfg.slop && cfg.slop.vegas_in_regular_mode);

  // Hide the slop-mode side pull-lever. Default off (the lever shows);
  // lives in the slop block.
  $('#cfg-slop-hide-lever').checked = !!(cfg.slop && cfg.slop.hide_pull_lever);

  // Feature switches (config features.*). The chat, Groups Route map, Processes, Triggers, the
  // terminal command palette shortcut, and recorded sandbox details default
  // off; group attachments has off/float/fixed presentation modes; mounting
  // the shared agent-directory parent defaults on and only an explicit false
  // unchecks it.
  $('#cfg-processes-refuse-unsigned').checked = !!(cfg.processes && cfg.processes.refuse_unsigned_imports);
  $('#cfg-feature-chat').checked = !!(cfg.features && cfg.features.chat);
  $('#cfg-chat-click-opens-thread').checked = cfg.chat?.click_opens_thread !== false;
  $('#cfg-chat-click-opens-task').checked = !!cfg.chat?.click_opens_task;
  $('#cfg-chat-fold-long').checked = !!cfg.chat?.fold_long;
  $('#cfg-chat-format-on-phone').checked = !!cfg.chat?.format_on_phone;
  $('#cfg-chat-smileys').checked = cfg.chat?.smileys !== false;
  $('#cfg-chat-undo-seconds').value = cfg.chat?.undo_seconds ?? '';
  $('#cfg-chat-direct-shown').value = cfg.chat?.direct_shown ?? '';
  $('#cfg-chat-max-channels').value = cfg.chat?.max_channels > 0 ? cfg.chat.max_channels : '';
  $('#cfg-chat-max-channels-per-agent').value = cfg.chat?.max_channels_per_agent >= 0 ? cfg.chat.max_channels_per_agent : '';
  $('#cfg-feature-groups-route-map').checked = !!(cfg.features && cfg.features.groups_route_map);
  setSelectValue(
    $('#cfg-feature-group-attachments'),
    (cfg.features && cfg.features.group_attachments) || 'off',
  );
  $('#cfg-feature-terminal-command-palette-shortcut').checked =
    !!(cfg.features && cfg.features.terminal_command_palette_shortcut);
  $('#cfg-feature-recorded-sandbox-details').checked =
    !!(cfg.features && cfg.features.recorded_sandbox_details);
  $('#cfg-feature-terminal-images').checked = !!(cfg.features && cfg.features.terminal_images);
  $('#cfg-feature-agent-dirs-mount-parent').checked = cfg.features?.agent_dirs_mount_parent !== false;

  // Activity bots — per-mode style of the deduped robot indicator.
  // Defaults: regular still, wizard emoji, slop sprites (mirrors the Go resolvers).
  const ab = (cfg.dashboard && cfg.dashboard.activity_bots) || {};
  // A style this page doesn't know shows, like there, as the default.
  const botStyle = (style, def) => (['still', 'emoji', 'sprites', 'off'].includes(style) ? style : def);
  setSelectValue($('#cfg-dashboard-activity-bots-regular'), botStyle(ab.regular, 'still'));
  setSelectValue($('#cfg-dashboard-activity-bots-slop'), botStyle(ab.slop, 'sprites'));
  setSelectValue($('#cfg-dashboard-activity-bots-wizard'), botStyle(ab.wizard, 'emoji'));

  // Always show the Plugins tab even with no plugins installed. Default off
  // (the tab auto-hides when empty); lives in the dashboard block.
  $('#cfg-dashboard-always-show-plugins').checked = !!(cfg.dashboard && cfg.dashboard.always_show_plugins_tab);

  // Footer Open PRs indicator. Default permanent (checked); only an explicit
  // dashboard.always_show_open_prs:false unchecks it. The window field shows
  // its default (3) as a placeholder, so an absent key stays blank.
  $('#cfg-dashboard-always-show-open-prs').checked = !(cfg.dashboard && cfg.dashboard.always_show_open_prs === false);
  // Side panel edge reveal. Default on; only an explicit false unchecks it.
  for (const { key, id, def } of SIDE_PANEL_TOGGLES) {
    const v = cfg.dashboard && cfg.dashboard[key];
    $('#' + id).checked = typeof v === 'boolean' ? v : def;
  }
  for (const { key } of SIDE_PANEL_TUNING_FIELDS) {
    const v = cfg.dashboard && cfg.dashboard[`side_panel_${key}`];
    $('#' + sidePanelTuningId(key)).value = v != null ? v : '';
  }
  syncCfgSidePanel();
  $('#cfg-dashboard-recent-pr-window-days').value = cfg.dashboard && cfg.dashboard.recent_pr_window_days != null
    ? cfg.dashboard.recent_pr_window_days : '';

  // Horizontal-scroll chrome-bar mode. Default follow (checked); only an
  // explicit dashboard.hscroll_follow:false (static) unchecks it.
  $('#cfg-dashboard-hscroll-follow').checked = !(cfg.dashboard && cfg.dashboard.hscroll_follow === false);

  // Group quick-options auto-fold. Default hover (checked, the chips fold to
  // icons + expand on hover); only an explicit
  // dashboard.group_quick_options:"expanded" unchecks it.
  $('#cfg-dashboard-group-quick-fold').checked = !(cfg.dashboard && cfg.dashboard.group_quick_options === 'expanded');

  // Default terminal — route the plain focus / open-window / open-terminal
  // actions to in-browser web terminals. Default web (checked); only an
  // explicit dashboard.default_terminal:"native" unchecks it.
  $('#cfg-dashboard-default-web-terminal').checked = cfg.dashboard?.default_terminal !== 'native';
  const voice = cfg.dashboard?.voice || {};
  for (const { action } of VOICE_ACTIONS) {
    const { phrase, on } = voiceFormPhrase(cfg.dashboard, action);
    $(`#cfg-voice-phrase-${action}`).value = phrase;
    $(`#cfg-voice-on-${action}`).checked = on;
  }
  $('#cfg-voice-mark').checked = voice.mark_dictated !== false;
  for (const [id, seconds] of [['cfg-voice-comma', voice.comma_pause_seconds], ['cfg-voice-period', voice.period_pause_seconds]]) {
    $(`#${id}`).checked = seconds > 0;
    $(`#${id}-seconds`).value = seconds > 0 ? seconds : '';
  }
  $('#cfg-voice-continuous').checked = voice.continuous_enabled === true;
  $('#cfg-voice-continuous-idle').value = voice.continuous_idle_seconds > 0 ? voice.continuous_idle_seconds : '';
  $('#cfg-voice-wake').checked = voice.wake_enabled === true;
  $('#cfg-voice-silence').checked = voice.silence_send_seconds > 0;
  $('#cfg-voice-silence-seconds').value = voice.silence_send_seconds > 0 ? voice.silence_send_seconds : '';
  syncVoiceSection();

  const terminalAttach = (cfg.dashboard && cfg.dashboard.terminal_attach) || {};
  setSelectValue($('#cfg-terminal-attach-mode'), terminalAttach.mode || 'repair');
  $('#cfg-terminal-attach-initial-delay').value = terminalAttach.initial_resize_delay_ms != null
    ? terminalAttach.initial_resize_delay_ms : '';
  $('#cfg-terminal-attach-repair-delay').value = terminalAttach.repair_delay_ms != null
    ? terminalAttach.repair_delay_ms : '';
  $('#cfg-terminal-attach-pre-delay').value = terminalAttach.pre_attach_delay_ms != null
    ? terminalAttach.pre_attach_delay_ms : '';

  // Keyboard shortcut rebindings, drafted in Config › Keyboard.
  // An entry this dashboard can't use (an unknown or fixed id, a chord that
  // doesn't parse) is left out, and so dropped on the next save.
  configDependencies.lists.set(KEYBINDINGS_LIST, Object.entries((cfg.dashboard && cfg.dashboard.keybindings) || {})
    .filter(([id, chord]) => validOverride(id, chord)).map(([id, chord]) => ({ id, chord })));

  // Auto-close terminal tabs matrix; absent cells show their default.
  const closeTabs = closeTabsChecked(cfg.dashboard && cfg.dashboard.close_terminal_tabs);
  for (const [event] of CLOSE_TAB_EVENTS) {
    for (const [target] of CLOSE_TAB_TARGETS) {
      $(`#cfg-close-tabs-${event}-${target}`).checked = closeTabs[`${event}.${target}`];
    }
  }

  // Local dashboards use the web chooser by default too; only an explicit
  // native preference unchecks it. Remote origins use web regardless.
  $('#cfg-dashboard-default-web-directory-picker').checked = cfg.dashboard?.default_directory_picker !== 'native';

  // Per-agent "hide window" button — the slashed-eye beside "focus". Hidden
  // by default (unchecked); only an explicit dashboard.show_agent_hide_button
  // true checks it.
  $('#cfg-dashboard-show-agent-hide-btn').checked = !!(cfg.dashboard && cfg.dashboard.show_agent_hide_button);

  // Group description chip — the deprecated 📝 blurb in each group header.
  // Hidden by default (unchecked); only an explicit
  // dashboard.show_group_description true checks it.
  $('#cfg-dashboard-show-group-description').checked = !!(cfg.dashboard && cfg.dashboard.show_group_description);
  setSelectValue($('#cfg-dashboard-overlay-backdrop'), cfg.dashboard?.overlay_backdrop || 'dim');
  // A hand-written "standard" is the default look, which the select names auto.
  const windowControls = cfg.dashboard?.window_controls;
  setSelectValue($('#cfg-dashboard-window-controls'), !windowControls || windowControls === 'standard' ? 'auto' : windowControls);
  // Snap Assist is on unless dashboard.no_snap_assist says otherwise.
  $('#cfg-dashboard-snap-assist').checked = !cfg.dashboard?.no_snap_assist;

  // CI pill on merged/closed PRs — hidden unless failing by default
  // (unchecked); only an explicit dashboard.show_final_pr_checks true checks it.
  $('#cfg-dashboard-show-final-pr-checks').checked = !!(cfg.dashboard && cfg.dashboard.show_final_pr_checks);
  // Closing the last terminal moves to Groups by default (unchecked); only an
  // explicit dashboard.stay_on_terminals_after_last_close true checks it.
  $('#cfg-dashboard-stay-on-terminals').checked = !!(cfg.dashboard && cfg.dashboard.stay_on_terminals_after_last_close);
  // The fused Groups toolbar follows the group acted on by default
  // (checked); only an explicit dashboard.fused_toolbar_fixed_node true unchecks it.
  $('#cfg-dashboard-fused-toolbar-follow').checked = !(cfg.dashboard && cfg.dashboard.fused_toolbar_fixed_node);
  // The Usage tab offers all its views by default (unchecked); only an
  // explicit dashboard.usage_collapse_subviews true checks it.
  $('#cfg-dashboard-usage-collapse-subviews').checked = !!(cfg.dashboard && cfg.dashboard.usage_collapse_subviews);

  // Ask defaults — profile + model/effort for `tclaude ask`. Options come
  // from the harness catalog / saved spawn profiles; an unset field shows
  // "Built-in default" (empty). populateAskProfileSelect is async (it fetches
  // the profile list) and applies the Model/Effort disabled state when it
  // resolves.
  populateAskSelects();
  const ask = cfg.ask || {};
  setAskSelectValue($('#ask-model'), ask.model);
  setAskSelectValue($('#ask-effort'), ask.effort);
  void populateAskProfileSelect(ask.profile);
  void populateAskSandboxSelect(ask.sandbox);

  // Scribe defaults — the spawn profile a freshly summoned scribe launches
  // with (JOH-371). Options are the saved spawn profiles; "(default)" (empty)
  // means the harness default. Async (fetches the profile list), like the ask
  // profile select above.
  void populateProfileSelect('#scribe-profile', '(default — harness default)', (cfg.scribe || {}).profile);
  void populateProfileSelect('#cfg-steward-profile', '(global default profile)', (cfg.steward || {}).profile);
  setSelectValue($('#cfg-steward-reads'), (cfg.steward || {}).reads || 'operator');
  setSelectValue($('#cfg-steward-writes'), (cfg.steward || {}).writes || 'messaging');
  setSelectValue($('#cfg-steward-source-download'), (cfg.steward || {}).source_download || 'ask');
  $('#cfg-steward-enabled').checked = !(cfg.steward || {}).disabled;
  $('#cfg-steward-external-enabled').checked = !!(cfg.steward || {}).external_enabled;
  $('#cfg-steward-external-max-children').value = (cfg.steward || {}).external_max_children || '';
  $('#cfg-steward-name').value = (cfg.steward || {}).name || '';
  $('#cfg-steward-dir').value = (cfg.steward || {}).dir || '';
  $('#cfg-steward-startup-prompt').value = (cfg.steward || {}).startup_prompt || '';

  const lr = cfg.log_rotation || {};
  $('#cfg-logrot-maxsize').value = lr.max_size || '';
  // keep: 0 and absent both mean "built-in default", so show a stored 0
  // as blank — the form drops it on save anyway. A negative keep is
  // shown as-is so the human sees the value the server rejects.
  $('#cfg-logrot-keep').value = (lr.keep != null && lr.keep !== 0) ? lr.keep : '';

  const n = cfg.notifications || {};
  $('#cfg-notif-enabled').checked = !!n.enabled;
  $('#cfg-notif-cooldown').value = n.cooldown_seconds != null ? n.cooldown_seconds : '';
  // delivery: absent means "os" (the historical desktop-only behaviour).
  // An unrecognised value — a config hand-written for a newer tclaude —
  // is shown as "os" rather than blanking the select; the server's
  // Validate is what tells the human it is wrong.
  setSelectValue($('#cfg-notif-delivery'), ['os', 'browser', 'both'].includes(n.delivery) ? n.delivery : 'os');
  renderCfgTransitionList(n.transitions || []);
  syncCfgNotifyTypes();
  // human_messages defaults ON within an enabled block — only an explicit
  // false unchecks it.
  $('#cfg-notif-human').checked = n.human_messages !== false;
  renderCfgStringList('cfg-notif-command', n.notification_command || [], null, 'argument');

  const rl = cfg.ratelimit;
  $('#cfg-ratelimit-enabled').checked = !!rl;
  $('#cfg-ratelimit-5h').value = rl ? rl.five_hour_percent_max_used : '';
  $('#cfg-ratelimit-7d').value = rl ? rl.seven_day_percent_max_used : '';

  const a = cfg.agent || {};
	const session = cfg.session || {};
	// Directory auto-join defaults on; only an explicit false disables it.
	$('#cfg-session-auto-join-group').checked = session.auto_join_group !== false;
	// Auto-create is the higher-impact extension and defaults off.
	$('#cfg-session-auto-join-or-create-group').checked = session.auto_join_or_create_group === true;
  $('#cfg-agent-autolaunch').checked = !!a.auto_launch_dashboard;
  $('#cfg-agent-access-autoopen').checked = !!a.access_request_auto_open_browser;
  $('#cfg-agent-access-notify').checked = !!a.access_request_system_notification;
  $('#cfg-agent-presentpr-notify').checked = !!a.present_pr_notification;
  $('#cfg-agent-notray').checked = !!a.disable_tray;
  $('#cfg-agent-persisttoken').checked = !!a.persist_operator_token;
  $('#cfg-agent-persisttoken-keychain').checked = !!a.persist_operator_token_keychain;
  // 0 and absent both mean "random free port", so show a stored 0 as
  // blank — the form drops it on save anyway. A negative / out-of-range
  // value is shown as-is so the human sees the value the server rejects.
  $('#cfg-agent-dashboardport').value = (a.dashboard_port != null && a.dashboard_port !== 0) ? a.dashboard_port : '';
  // dashboard_bind: host the local dashboard binds to. Empty = loopback default.
  $('#cfg-agent-dashboardbind').value = a.dashboard_bind || '';
  $('#cfg-agent-clonecooldown').value = a.clone_cooldown || '';
  // nil / true both mean "on" (the default); only an explicit false is off.
  $('#cfg-agent-spawnrestrict').checked = a.spawn_group_restriction !== false;
  // Same default-on *bool shape: nil / true = normalize names, only an
  // explicit false rejects invalid names.
  $('#cfg-agent-spawnnormalize').checked = a.spawn_name_normalize !== false;
  // Default-off plain bool: only an explicit true derives the session label
  // from the agent's name.
  $('#cfg-agent-spawnlabelname').checked = a.spawn_label_from_name === true;
  const smph = a.spawn_max_per_hour;
  $('#cfg-agent-spawnmax-enabled').checked = smph != null;
  $('#cfg-agent-spawnmax').value = smph != null ? smph : '';
  const cn = a.context_nudge || {};
  $('#cfg-nudge-enabled').checked = !!cn.enabled;
  // != null (not ||) so a stored 0 shows as 0, not blank — a 0 ladder
  // value while the nudge is enabled is a config Validate flags.
  $('#cfg-nudge-min').value = cn.min_pct != null ? cn.min_pct : '';
  $('#cfg-nudge-interval').value = cn.interval_pct != null ? cn.interval_pct : '';
  // Retired-agent cleanup (opt-in). Default off; a stored after_days
  // shows as-is (blank when unset → the built-in ~1-year default).
  const rc = a.retired_cleanup || {};
  $('#cfg-agent-retired-cleanup-enabled').checked = !!rc.enabled;
  $('#cfg-agent-retired-cleanup-days').value = (rc.after_days != null && rc.after_days !== 0) ? rc.after_days : '';

  renderCfgStringList('cfg-agent-permissions', a.default_permissions || [], 'cfg-slug-list', 'permission slug');
  renderCfgStringList('cfg-agent-allowedgroups', a.spawn_allowed_groups || [], 'cfg-group-list', 'group name');

  $('#cfg-sudo-json').value = a.sudo ? JSON.stringify(a.sudo, null, 2) : '';

  // agent.git_proxy (Config › Git & forges). protected_refs has three
  // meanings: absent protects the default branches, [] protects none, and a
  // list protects exactly those.
  const gp = (a.git_proxy && typeof a.git_proxy === 'object') ? a.git_proxy : {};
  renderCfgStringList('cfg-gitproxy-remotes', gp.allowed_remotes || [], null, 'gitlab.example.com/team/*');
  const refs = Array.isArray(gp.protected_refs) ? gp.protected_refs : null;
  setSelectValue($('#cfg-gitproxy-protected-mode'), refs === null ? 'default' : (refs.length ? 'custom' : 'none'));
  renderCfgStringList('cfg-gitproxy-protected', refs || [], null, 'branch or release/*');
  $('#cfg-gitproxy-forcepush').checked = !!gp.allow_force_push;
  $('#cfg-gitproxy-sshkey').value = gp.ssh_key || '';
  $('#cfg-gitproxy-ghtoken').value = gp.github_token_file || '';
  $('#cfg-gitproxy-gltoken').value = gp.gitlab_token_file || '';
  configDependencies.lists.set(GITLAB_HOSTS_LIST, Object.entries(gp.gitlab_hosts || {})
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([host, base]) => ({ host, base: String(base ?? '') })));
  syncCfgGitProxy();

  // Remote access — the single `bind` string splits into the interface + port
  // fields; status is rendered live from the snapshot (material/running state).
  const ra = cfg.remote_access || {};
  $('#cfg-remote-enabled').checked = !!ra.enabled;
  const rb = splitBind(ra.bind);
  $('#cfg-remote-host').value = rb.host;
  $('#cfg-remote-port').value = rb.port;
  syncCfgRemoteStatus();

  populateSelfUpdate(cfg.updates?.self || {});
  populateBackup(backupForm, cfg.backup, configHasRestic);

  syncCfgEnables();
}

// ===================================================================
// Config › Installation › Updates — updates.self. The inputs load and save like every other
// field; selfUpdateDraft mirrors the ones the panel's notes depend on, and
// the daemon's install detection (GET /api/node/update/settings) is read
// alongside each config load.
// ===================================================================
let selfUpdateAcceptedMethod = '';
let selfUpdateLoadedMethod = '';
let selfUpdateLoadedFlags = [];
let installDirTimer = null;

// setSelfUpdateSelect shows a value this build does not list as itself
// ("(current value)") instead of falling back to the first option, so a save
// keeps it. Such an option from an earlier load is removed first.
function setSelfUpdateSelect(select, value) {
  for (const stale of select.querySelectorAll('option[data-cfg-current]')) stale.remove();
  setSelectValue(select, value);
  if (value && select.value !== value) {
    const option = makeOption(value, `${value} (current value)`);
    option.setAttribute('data-cfg-current', '');
    select.append(option);
    setSelectValue(select, value);
  }
}

function setupFlagInputs() { return $$('[data-cfg-setup-flag]'); }

// methodFields are the form values Update now and Test method act on (the
// method, its inputs, the post-update setup); not the schedule, which only
// says when automatic runs happen. selfUpdateLoadedFields is their loaded
// state, so the draft knows whether those buttons would act on what is shown.
let selfUpdateLoadedFields = '';
function methodFields() {
  return JSON.stringify([
    $('#cfg-selfupdate-method').value,
    $('#cfg-selfupdate-checkout-path').value.trim(), $('#cfg-selfupdate-checkout-ref').value.trim(),
    $('#cfg-selfupdate-custom-command').value.trim(), $('#cfg-selfupdate-custom-timeout').value.trim(),
    $('#cfg-selfupdate-install-dir').value.trim(), $('#cfg-selfupdate-pm-ack').checked,
    $('#cfg-selfupdate-setup-enabled').checked, $('#cfg-selfupdate-setup-harness').value,
    setupFlagInputs().filter((input) => input.checked).map((input) => input.getAttribute('data-cfg-setup-flag')),
  ]);
}

function syncSelfUpdateDraft() {
  selfUpdateDraft.value = {
    method: $('#cfg-selfupdate-method').value,
    installDir: $('#cfg-selfupdate-install-dir').value.trim(),
    flags: setupFlagInputs().filter((input) => input.checked).map((input) => input.getAttribute('data-cfg-setup-flag')),
    harness: $('#cfg-selfupdate-setup-harness').value,
    setupEnabled: $('#cfg-selfupdate-setup-enabled').checked,
    frequency: $('#cfg-selfupdate-frequency').value,
    weekday: $('#cfg-selfupdate-weekday').value,
    windowStart: $('#cfg-selfupdate-window-start').value.trim(),
    windowEnd: $('#cfg-selfupdate-window-end').value.trim(),
    onStart: $('#cfg-selfupdate-on-start').checked,
    ack: $('#cfg-selfupdate-pm-ack').checked,
    unsaved: methodFields() !== selfUpdateLoadedFields,
  };
}

function populateSelfUpdate(su) {
  const sched = su.schedule || {};
  const setup = su.post_update_setup || {};
  const method = su.method || '';
  setSelfUpdateSelect($('#cfg-selfupdate-method'), method);
  selfUpdateAcceptedMethod = method;
  selfUpdateLoadedMethod = method;
  $('#cfg-selfupdate-checkout-path').value = su.source_checkout?.path || '';
  $('#cfg-selfupdate-checkout-ref').value = su.source_checkout?.ref || '';
  $('#cfg-selfupdate-custom-command').value = su.custom?.command || '';
  $('#cfg-selfupdate-custom-timeout').value = su.custom?.timeout_seconds ? String(su.custom.timeout_seconds) : '';
  $('#cfg-selfupdate-install-dir').value = su.install_dir || '';
  $('#cfg-selfupdate-pm-ack').checked = !!su.package_manager_ack;
  setSelfUpdateSelect($('#cfg-selfupdate-frequency'), sched.frequency || SCHEDULE_DEFAULTS.frequency);
  setSelfUpdateSelect($('#cfg-selfupdate-weekday'), sched.weekday || SCHEDULE_DEFAULTS.weekday);
  $('#cfg-selfupdate-window-start').value = sched.window_start || SCHEDULE_DEFAULTS.window_start;
  $('#cfg-selfupdate-window-end').value = sched.window_end || SCHEDULE_DEFAULTS.window_end;
  $('#cfg-selfupdate-defer').checked = !!sched.defer_while_agents_working;
  $('#cfg-selfupdate-on-start').checked = !!su.update_on_start;
  $('#cfg-selfupdate-setup-enabled').checked = !!setup.enabled;
  selfUpdateLoadedFlags = Array.isArray(setup.flags) ? [...setup.flags] : [];
  const flags = new Set(selfUpdateLoadedFlags);
  for (const input of setupFlagInputs()) input.checked = flags.has(input.getAttribute('data-cfg-setup-flag'));
  setSelfUpdateSelect($('#cfg-selfupdate-setup-harness'), setup.harness || '');
  selfUpdateLoadedFields = methodFields();
  syncSelfUpdateDraft();
  selfUpdateLoads.value++;
}

// setOrDefault writes key unless the value is blank, or is the default and
// the file did not spell the key out — an untouched form adds no keys.
function setOrDefault(obj, key, value, fallback) {
  if (value === '' || value === undefined || (value === fallback && !Object.hasOwn(obj, key))) delete obj[key];
  else obj[key] = value;
}
// What backup-settings.js needs of the form.
const backupForm = { value: controlValue, setSelect: setSelectValue, setOrDefault, remote: () => remoteAccess(configAccess.value) };
let configHasRestic; // As the node said on the last load or save.

function childBlock(parent, key) {
  return (parent[key] && typeof parent[key] === 'object') ? parent[key] : {};
}
function putChildBlock(parent, key, value) {
  if (Object.keys(value).length) parent[key] = value; else delete parent[key];
}

// mergeSetupFlags keeps the file's flag list as it was — order, and flags
// without a checkbox here — dropping only flags unticked here and appending
// newly ticked ones, so an untouched panel leaves the list byte-identical.
function mergeSetupFlags(loaded, checked) {
  const boxes = new Set(setupFlagInputs().map((input) => input.getAttribute('data-cfg-setup-flag')));
  const ticked = new Set(checked);
  const kept = loaded.filter((flag) => !boxes.has(flag) || ticked.has(flag));
  return [...kept, ...checked.filter((flag) => !loaded.includes(flag))];
}

// assembleSelfUpdate writes the keys the Updates panel owns onto
// updates.self, keeping keys it has no control for, and drops blocks left
// empty. It refuses a tclaude-driven method next to a package-managed binary
// until the operator has acknowledged that.
function assembleSelfUpdate(cfg) {
  syncSelfUpdateDraft();
  const draft = selfUpdateDraft.value;
  // Checked only for a method picked in this edit, so a later change on the
  // install side never blocks saving an unrelated panel.
  if (draft.method !== selfUpdateLoadedMethod && needsPackageManagerAck(draft, selfUpdateMeta.value) && !draft.ack) {
    const pm = managerName(selfUpdateMeta.value.detected.managed_by);
    throw new Error(`Updates: ${pm} still manages tclaude here. Tick “I understand the package manager still manages tclaude here”, or pick another method.`);
  }
  const updates = childBlock(cfg, 'updates');
  const su = childBlock(updates, 'self');
  if (draft.method) su.method = draft.method; else delete su.method;

  const sched = childBlock(su, 'schedule');
  setOrDefault(sched, 'frequency', draft.frequency, SCHEDULE_DEFAULTS.frequency);
  setOrDefault(sched, 'weekday', $('#cfg-selfupdate-weekday').value, SCHEDULE_DEFAULTS.weekday);
  setOrDefault(sched, 'window_start', $('#cfg-selfupdate-window-start').value, SCHEDULE_DEFAULTS.window_start);
  setOrDefault(sched, 'window_end', $('#cfg-selfupdate-window-end').value, SCHEDULE_DEFAULTS.window_end);
  if ($('#cfg-selfupdate-defer').checked) sched.defer_while_agents_working = true; else delete sched.defer_while_agents_working;
  putChildBlock(su, 'schedule', sched);

  if ($('#cfg-selfupdate-on-start').checked) su.update_on_start = true; else delete su.update_on_start;

  const setup = childBlock(su, 'post_update_setup');
  if (draft.setupEnabled) setup.enabled = true; else delete setup.enabled;
  const flags = mergeSetupFlags(selfUpdateLoadedFlags, draft.flags);
  if (flags.length) setup.flags = flags; else delete setup.flags;
  if (draft.harness) setup.harness = draft.harness; else delete setup.harness;
  putChildBlock(su, 'post_update_setup', setup);

  const checkout = childBlock(su, 'source_checkout');
  setOrDefault(checkout, 'path', $('#cfg-selfupdate-checkout-path').value.trim());
  setOrDefault(checkout, 'ref', $('#cfg-selfupdate-checkout-ref').value.trim());
  putChildBlock(su, 'source_checkout', checkout);

  const custom = childBlock(su, 'custom');
  setOrDefault(custom, 'command', $('#cfg-selfupdate-custom-command').value.trim());
  const timeoutRaw = $('#cfg-selfupdate-custom-timeout').value.trim();
  const timeout = Number(timeoutRaw);
  if (timeoutRaw !== '' && !Number.isSafeInteger(timeout)) throw new Error('Updates: the update command timeout must be a whole number of seconds');
  setOrDefault(custom, 'timeout_seconds', timeoutRaw === '' ? '' : timeout, CUSTOM_TIMEOUT_DEFAULT);
  putChildBlock(su, 'custom', custom);

  setOrDefault(su, 'install_dir', draft.installDir);
  if (draft.ack) su.package_manager_ack = true; else delete su.package_manager_ack;

  putChildBlock(updates, 'self', su);
  putChildBlock(cfg, 'updates', updates);
}

// refreshSelfUpdateMeta re-reads the install detection; with the install dir
// field filled it also asks whether that dir is shadowed on PATH.
function refreshSelfUpdateMeta() {
  const installDir = $('#cfg-selfupdate-install-dir')?.value.trim() || '';
  return loadSelfUpdateMeta(configDependencies.fetchImpl, { installDir });
}

// confirmSelfUpdateMethod asks before opting in to a package-manager method;
// declining puts the previous choice back.
async function confirmSelfUpdateMethod(select) {
  const id = select.value;
  const info = methodInfo(id);
  if (!info?.package_manager || id === selfUpdateAcceptedMethod) {
    selfUpdateAcceptedMethod = id;
    return;
  }
  const ok = await configDependencies.confirm({
    title: `${info.label} to update itself?`,
    body: `tclaude will run ${info.command ? `“${info.command}”` : 'the package manager'} for scheduled, start-up and manual updates, then check the new version. Pick “Notify me” to run it yourself instead. Nothing changes until you save.`,
    okLabel: info.label,
  });
  if (ok) selfUpdateAcceptedMethod = id;
  else setSelectValue(select, selfUpdateAcceptedMethod);
  syncSelfUpdateDraft();
}

function handleSelfUpdateEvent(event) {
  const target = event.target;
  if (!target.closest?.('[data-cfg-install-part="updates"]')) return;
  syncSelfUpdateDraft();
  if (event.type === 'change' && target.id === 'cfg-selfupdate-method') void confirmSelfUpdateMethod(target);
  if (target.id === 'cfg-selfupdate-install-dir' && event.type === 'input') {
    globalThis.clearTimeout(installDirTimer);
    installDirTimer = globalThis.setTimeout(() => { void refreshSelfUpdateMeta(); }, 400);
  }
}

// assembleConfig builds the config object to submit. It starts from a
// deep clone of the loaded config so Config fields with no dedicated
// widget still round-trip, then the form widgets overwrite the paths
// they own. Throws on unparseable advanced sudo JSON — the caller
// surfaces that as a save error.
function assembleConfig() {
  const cfg = JSON.parse(JSON.stringify(configObj || {}));

  cfg.log_level = controlValue($('#cfg-log-level'));
  cfg.startup_timing = $('#cfg-startup-timing').checked;
  const term = controlValue($('#cfg-terminal')).trim();
  if (term) cfg.terminal = term; else delete cfg.terminal;

  // pre_compact_guard. Clone the existing block so a future sub-field
  // with no widget round-trips. Keep block_manual / floors the user
  // entered even while disabled, so toggling off→on round-trips; drop
  // the whole block when nothing is left to keep.
  const pcg = (cfg.pre_compact_guard && typeof cfg.pre_compact_guard === 'object') ? cfg.pre_compact_guard : {};
  if ($('#cfg-precompact-enabled').checked) pcg.enabled = true; else delete pcg.enabled;
  if ($('#cfg-precompact-blockmanual').checked) pcg.block_manual = true; else delete pcg.block_manual;
  const pcgFloors = readCfgThresholdList();
  if (pcgFloors.length) pcg.thresholds = pcgFloors; else delete pcg.thresholds;
  if (Object.keys(pcg).length) cfg.pre_compact_guard = pcg; else delete cfg.pre_compact_guard;

  // claude_resume is an optional block — the CLAUDE_CODE_RESUME_* overrides
  // tclaude injects into spawned Claude Code panes. Clone the existing block so
  // a future sub-field with no widget round-trips. A blank field clears that
  // override (CC keeps its own default); a value — including 0 (always show) or
  // the large suppress sentinel — is written. A negative is written too, so the
  // server's Validate surfaces the error rather than the value silently
  // vanishing. Drop the whole block when nothing is left, so an all-default
  // config doesn't marshal a spurious "claude_resume": {} diff.
  const cr = (cfg.claude_resume && typeof cfg.claude_resume === 'object') ? cfg.claude_resume : {};
  const crMinRaw = $('#cfg-resume-minutes').value.trim();
  if (crMinRaw !== '') cr.threshold_minutes = cfgInt('cfg-resume-minutes', 0); else delete cr.threshold_minutes;
  const crTokRaw = $('#cfg-resume-tokens').value.trim();
  if (crTokRaw !== '') cr.token_threshold = cfgInt('cfg-resume-tokens', 0); else delete cr.token_threshold;
  if (Object.keys(cr).length) cfg.claude_resume = cr; else delete cfg.claude_resume;

  // claude_cleanup_period_days is a top-level scalar (the Claude Code
  // cleanupPeriodDays override). Blank / 0 is the omitempty default — drop the
  // key so an all-default config doesn't marshal it. A non-empty value is
  // written verbatim so the server's Validate surfaces a bad one (e.g. a
  // negative) rather than it silently vanishing.
  const ccdRaw = $('#cfg-claude-cleanup-days').value.trim();
  if (ccdRaw !== '') cfg.claude_cleanup_period_days = cfgInt('cfg-claude-cleanup-days', 0); else delete cfg.claude_cleanup_period_days;

  cfg.record_hooks = $('#cfg-record-hooks').checked;

  // broker. Clone the existing block so a future sub-field with no widget
  // round-trips; drop the whole block when nothing is left, so an
  // all-default config doesn't marshal a spurious "broker": {} diff.
  const brk = (cfg.broker && typeof cfg.broker === 'object') ? cfg.broker : {};
  if ($('#cfg-broker-enforce').checked) brk.enforce_limits = true; else delete brk.enforce_limits;
  if (Object.keys(brk).length) cfg.broker = brk; else delete cfg.broker;

  // tui is an optional block. Clone the existing one so a future sub-field
  // with no widget round-trips, then set the one form-owned key. 'default' is
  // the omitempty default — drop the field, and the block when it's all that's
  // left, so an all-default config doesn't marshal a spurious "tui": {} diff.
  const tui = (cfg.tui && typeof cfg.tui === 'object') ? cfg.tui : {};
  const scheme = controlValue($('#cfg-tui-color-scheme'));
  if (scheme && scheme !== 'default') tui.color_scheme = scheme; else delete tui.color_scheme;
  if (Object.keys(tui).length) cfg.tui = tui; else delete cfg.tui;

  // cost is an optional block. Clone the existing one so a future
  // sub-field with no widget round-trips, then set the one form-owned
  // key. 1 (and blank) is the no-op default — drop the field, and the
  // block when it's all that's left, so an all-default cost block doesn't
  // marshal as a spurious "cost": {} diff. A 0/negative is written so the
  // server's Validate surfaces the out-of-range error.
  const cost = (cfg.cost && typeof cfg.cost === 'object') ? cfg.cost : {};
  const cfRaw = $('#cfg-cost-factor').value.trim();
  const cf = cfgFloat('cfg-cost-factor', 1);
  if (cfRaw !== '' && cf !== 1) cost.estimate_factor = cf; else delete cost.estimate_factor;
  const harnessFactors = { ...cost.harness_factors };
  for (const { key } of COST_FACTOR_HARNESSES) {
    const id = `cfg-cost-factor-${key}`;
    if ($('#' + id).value.trim() === '') delete harnessFactors[key];
    else harnessFactors[key] = cfgFloat(id, 1);
  }
  if (Object.keys(harnessFactors).length) cost.harness_factors = harnessFactors;
  else delete cost.harness_factors;
  // show_on_subscription: false is the default — drop it (matches the Go
  // `omitempty`) so an all-default cost block doesn't marshal a spurious key.
  if ($('#cfg-cost-show-on-subscription').checked) cost.show_on_subscription = true; else delete cost.show_on_subscription;
  // gemini_billing: 'auto' is the omitempty default — drop it.
  const geminiBillingValue = controlValue($('#cfg-cost-gemini-billing'));
  if (geminiBillingValue && geminiBillingValue !== 'auto') cost.gemini_billing = geminiBillingValue;
  else delete cost.gemini_billing;
  if (Object.keys(cost).length) cfg.cost = cost; else delete cfg.cost;

  // opencode is an optional tclaude integration block. Preserve future
  // sub-fields and set this form-owned cutoff when non-blank. Parse the whole
  // number so valid exponent notation is not truncated by parseInt, and reject
  // fractional/unsafe values before they can produce a misleading diff.
  const opencode = (cfg.opencode && typeof cfg.opencode === 'object') ? cfg.opencode : {};
  const ocLegacyCutoffRaw = $('#cfg-opencode-legacy-long-context-pricing-cutoff').value.trim();
  if (ocLegacyCutoffRaw !== '') {
    opencode.legacy_long_context_pricing_cutoff =
      cfgPositiveSafeInt(
        'cfg-opencode-legacy-long-context-pricing-cutoff',
        'OpenCode legacy long-context pricing cutoff',
      );
  } else {
    delete opencode.legacy_long_context_pricing_cutoff;
  }
  if (Object.keys(opencode).length) cfg.opencode = opencode; else delete cfg.opencode;

  // usage is an optional block. Clone the existing one so a future sub-field
  // with no widget round-trips, then set the form-owned keys. poll_anthropic_api
  // is false by default, so drop it when unchecked. A blank idle_timeout is the
  // omitempty default (the Go default applies) — drop the field, and the block
  // when it's all that's left, so an all-default config doesn't marshal a
  // spurious "usage": {} diff. A non-empty value is written verbatim (even if
  // unparseable) so the server's Validate surfaces the error rather than the
  // value silently vanishing.
  const usage = (cfg.usage && typeof cfg.usage === 'object') ? cfg.usage : {};
  if ($('#cfg-usage-poll-anthropic-api').checked) usage.poll_anthropic_api = true; else delete usage.poll_anthropic_api;
  const uitRaw = $('#cfg-usage-idle-timeout').value.trim();
  if (uitRaw !== '') usage.idle_timeout = uitRaw; else delete usage.idle_timeout;
  if (Object.keys(usage).length) cfg.usage = usage; else delete cfg.usage;

  // features is an optional block for in-development feature switches. Clone
  // the existing one so a future flag with no widget round-trips. The chat, Groups Route
  // map, terminal_command_palette_shortcut, and
  // recorded_sandbox_details default off; group_attachments omits its "off"
  // default; collab is always stored and agent_dirs_mount_parent defaults on. Drop the block when it is
  // empty so an all-default config does not marshal a spurious "features": {}
  // diff.
  const feats = (cfg.features && typeof cfg.features === 'object') ? cfg.features : {};
  // Processes and Triggers graduated: their old flags go on the next save.
  delete feats.processes;
  delete feats.triggers;
  // Off is written too: without the key it is not decided, and the daemon would switch it on.
  if ($('#cfg-feature-chat').checked) feats.chat = true; else if ('chat' in feats) feats.chat = false;
  if ($('#cfg-feature-groups-route-map').checked) feats.groups_route_map = true; else delete feats.groups_route_map;
  // Collab is always on; a features.collab left by an older build goes.
  delete feats.collab;
  const groupAttachments = controlValue($('#cfg-feature-group-attachments'));
  if (groupAttachments === 'float' || groupAttachments === 'fixed') {
    feats.group_attachments = groupAttachments;
  } else delete feats.group_attachments;
  if ($('#cfg-feature-terminal-command-palette-shortcut').checked) {
    feats.terminal_command_palette_shortcut = true;
  } else {
    delete feats.terminal_command_palette_shortcut;
  }
  if ($('#cfg-feature-recorded-sandbox-details').checked) {
    feats.recorded_sandbox_details = true;
  } else {
    delete feats.recorded_sandbox_details;
  }
  if ($('#cfg-feature-terminal-images').checked) feats.terminal_images = true; else delete feats.terminal_images;
  if ($('#cfg-feature-agent-dirs-mount-parent').checked) delete feats.agent_dirs_mount_parent; else feats.agent_dirs_mount_parent = false;
  if (Object.keys(feats).length) cfg.features = feats; else delete cfg.features;
  // The chat's switches and limits: what is as by default is not stored, and an empty block goes.
  const chat = { ...(cfg.chat || {}), max_channels: cfgOptionalInt('cfg-chat-max-channels', 'Chat: Channels per group', 1),
    max_channels_per_agent: cfgOptionalInt('cfg-chat-max-channels-per-agent', 'Chat: Channels per agent', 0),
    click_opens_thread: $('#cfg-chat-click-opens-thread').checked ? undefined : false,
    click_opens_task: $('#cfg-chat-click-opens-task').checked || undefined,
    fold_long: $('#cfg-chat-fold-long').checked || undefined,
    smileys: $('#cfg-chat-smileys').checked ? undefined : false,
    undo_seconds: cfgOptionalInt('cfg-chat-undo-seconds', 'Chat: Time to undo', 0, 30),
    direct_shown: cfgOptionalInt('cfg-chat-direct-shown', 'Chat: Direct messages in the list', 0),
    format_on_phone: $('#cfg-chat-format-on-phone').checked || undefined };
  for (const key of Object.keys(chat)) if (chat[key] === undefined) delete chat[key];
  if (Object.keys(chat).length) cfg.chat = chat; else delete cfg.chat;
  // Stored only when on, and the block goes with it, like the Go omitempty.
  const processes = { ...(cfg.processes || {}) };
  if ($('#cfg-processes-refuse-unsigned').checked) processes.refuse_unsigned_imports = true; else delete processes.refuse_unsigned_imports;
  if (Object.keys(processes).length) cfg.processes = processes; else delete cfg.processes;

  // slop is an optional block — its volumes/channel (owned by the header
  // mixer + picker, no widget on this page) ride along in the clone. Set
  // only this page's keys (vegas_in_regular_mode, hide_pull_lever): true
  // when checked, dropped otherwise (false is the omitempty default). Drop
  // the whole block only when nothing is left so an all-default slop doesn't
  // marshal as a spurious "slop": {} diff — but a block that still holds a
  // volume or channel survives.
  const slop = (cfg.slop && typeof cfg.slop === 'object') ? cfg.slop : {};
  if ($('#cfg-slop-vegas-regular').checked) slop.vegas_in_regular_mode = true; else delete slop.vegas_in_regular_mode;
  // hide_pull_lever: true when checked, dropped otherwise (false is the
  // omitempty default) so an all-default slop block doesn't marshal a
  // spurious key.
  if ($('#cfg-slop-hide-lever').checked) slop.hide_pull_lever = true; else delete slop.hide_pull_lever;
  if (Object.keys(slop).length) cfg.slop = slop; else delete cfg.slop;

  // dashboard is an optional block. activity_bots stores a
  // per-mode style once one other than the default was saved (defaults: regular
  // still, wizard emoji, slop sprites), and from then on the default as well, so
  // that a new default moves nobody who chose. All others have no key, and no
  // spurious "dashboard": {}.
  const dashboard = (cfg.dashboard && typeof cfg.dashboard === 'object') ? cfg.dashboard : {};
  const ab = (dashboard.activity_bots && typeof dashboard.activity_bots === 'object') ? dashboard.activity_bots : {};
  const abReg = controlValue($('#cfg-dashboard-activity-bots-regular'));
  const abSlop = controlValue($('#cfg-dashboard-activity-bots-slop'));
  const abWiz = controlValue($('#cfg-dashboard-activity-bots-wizard'));
  if (abReg && (ab.regular || abReg !== 'still')) ab.regular = abReg;
  if (abSlop && (ab.slop || abSlop !== 'sprites')) ab.slop = abSlop;
  if (abWiz && (ab.wizard || abWiz !== 'emoji')) ab.wizard = abWiz;
  if (Object.keys(ab).length) dashboard.activity_bots = ab; else delete dashboard.activity_bots;
  // always_show_plugins_tab: true when checked, dropped otherwise (false is
  // the omitempty default) so an all-default dashboard block doesn't marshal a
  // spurious key.
  if ($('#cfg-dashboard-always-show-plugins').checked) dashboard.always_show_plugins_tab = true; else delete dashboard.always_show_plugins_tab;
  // always_show_open_prs: permanent is the default, so store only the
  // NON-default false — mirrors the Go *bool omitempty + default-true
  // resolver.
  if (!$('#cfg-dashboard-always-show-open-prs').checked) dashboard.always_show_open_prs = false;
  else delete dashboard.always_show_open_prs;
  // The side panel's switches: on is the default, so store only the false.
  // Its tuning values: blank is the default and stores nothing.
  for (const { key, id, def } of SIDE_PANEL_TOGGLES) {
    const on = $('#' + id).checked;
    if (on !== def) dashboard[key] = on;
    else delete dashboard[key];
  }
  for (const { key } of SIDE_PANEL_TUNING_FIELDS) {
    const raw = $('#' + sidePanelTuningId(key)).value.trim();
    const n = parseInt(raw, 10);
    if (raw !== '' && Number.isFinite(n)) dashboard[`side_panel_${key}`] = n;
    else delete dashboard[`side_panel_${key}`];
  }
  // recent_pr_window_days: blank means "use the default" and drops the key; 0
  // is a meaningful value (filter off), so it is stored like any other number.
  // The daemon clamps out-of-range values, but keep the field honest here too.
  const recentPRDaysRaw = $('#cfg-dashboard-recent-pr-window-days').value.trim();
  const recentPRDays = parseInt(recentPRDaysRaw, 10);
  if (recentPRDaysRaw !== '' && Number.isFinite(recentPRDays)) {
    dashboard.recent_pr_window_days = Math.min(30, Math.max(0, recentPRDays));
  } else delete dashboard.recent_pr_window_days;
  // hscroll_follow: follow is the default, so store only the NON-default
  // static (false) and drop the key when following — mirrors the Go *bool
  // omitempty + default-true resolver.
  if (!$('#cfg-dashboard-hscroll-follow').checked) dashboard.hscroll_follow = false; else delete dashboard.hscroll_follow;
  // group_quick_options: hover (fold) is the default, so store only the
  // NON-default "expanded" and drop the key when folding — mirrors the Go
  // omitempty + default-hover resolver.
  if (!$('#cfg-dashboard-group-quick-fold').checked) dashboard.group_quick_options = 'expanded'; else delete dashboard.group_quick_options;
  // default_terminal: web is the default, so store only the NON-default
  // "native" and drop the key otherwise — mirrors the Go resolver.
  if (!$('#cfg-dashboard-default-web-terminal').checked) dashboard.default_terminal = 'native'; else delete dashboard.default_terminal;
  const phrases = Object.fromEntries(VOICE_ACTIONS.map(({ action }) => [action, {
    phrase: $(`#cfg-voice-phrase-${action}`).value.trim(), on: $(`#cfg-voice-on-${action}`).checked,
  }]));
  for (const { action, title } of VOICE_ACTIONS) {
    if (phrases[action].on && !phrases[action].phrase) throw new Error(`${title}: type a phrase, or untick it to turn it off.`);
  }
  const phraseClash = voiceClashProblem(phrases);
  if (phraseClash) throw new Error(phraseClash);
  const voiceConfig = { ...(dashboard.voice || {}) };
  const voiceList = storedVoicePhrases(phrases);
  if (voiceList.length) voiceConfig.phrases = voiceList; else delete voiceConfig.phrases;
  if ($('#cfg-voice-mark').checked) delete voiceConfig.mark_dictated; else voiceConfig.mark_dictated = false;
  if ($('#cfg-voice-wake').checked) voiceConfig.wake_enabled = true; else delete voiceConfig.wake_enabled;
  if ($('#cfg-voice-silence').checked) {
    const seconds = cfgInt('cfg-voice-silence-seconds', SILENCE_SEND_DEFAULT);
    voiceConfig.silence_send_seconds = Math.min(SILENCE_SEND_MAX, Math.max(SILENCE_SEND_MIN, seconds));
  } else delete voiceConfig.silence_send_seconds;
  if ($('#cfg-voice-continuous').checked) voiceConfig.continuous_enabled = true; else delete voiceConfig.continuous_enabled;
  const idleSeconds = Math.min(CONTINUOUS_IDLE_MAX, Math.max(CONTINUOUS_IDLE_MIN, cfgInt('cfg-voice-continuous-idle', CONTINUOUS_IDLE_DEFAULT)));
  if (idleSeconds === CONTINUOUS_IDLE_DEFAULT) delete voiceConfig.continuous_idle_seconds; else voiceConfig.continuous_idle_seconds = idleSeconds;
  const pauseSeconds = (id, fallback) => {
    if (!$(`#${id}`).checked) return 0;
    return Math.min(VOICE_PAUSE_MAX, Math.max(VOICE_PAUSE_MIN, cfgFloat(`${id}-seconds`, fallback)));
  };
  const comma = pauseSeconds('cfg-voice-comma', COMMA_PAUSE_DEFAULT);
  const period = pauseSeconds('cfg-voice-period', PERIOD_PAUSE_DEFAULT);
  const pauseProblem = voicePausesProblem({ comma, period, silence: voiceConfig.silence_send_seconds || 0 });
  if (pauseProblem) throw new Error(pauseProblem);
  if (comma) voiceConfig.comma_pause_seconds = comma; else delete voiceConfig.comma_pause_seconds;
  if (period) voiceConfig.period_pause_seconds = period; else delete voiceConfig.period_pause_seconds;
  if (Object.keys(voiceConfig).length) dashboard.voice = voiceConfig; else delete dashboard.voice;
  delete dashboard.dictation_send_phrase;
  const terminalAttach = (dashboard.terminal_attach && typeof dashboard.terminal_attach === 'object')
    ? dashboard.terminal_attach : {};
  const terminalAttachMode = controlValue($('#cfg-terminal-attach-mode'));
  if (terminalAttachMode && terminalAttachMode !== 'repair') terminalAttach.mode = terminalAttachMode;
  else delete terminalAttach.mode;
  for (const [id, key] of [
    ['cfg-terminal-attach-initial-delay', 'initial_resize_delay_ms'],
    ['cfg-terminal-attach-repair-delay', 'repair_delay_ms'],
    ['cfg-terminal-attach-pre-delay', 'pre_attach_delay_ms'],
  ]) {
    const raw = $('#' + id).value.trim();
    if (raw !== '' && Number.isFinite(parseInt(raw, 10))) terminalAttach[key] = parseInt(raw, 10);
    else delete terminalAttach[key];
  }
  if (Object.keys(terminalAttach).length) dashboard.terminal_attach = terminalAttach;
  else delete dashboard.terminal_attach;
  // keybindings: only shortcuts moved off their default persist.
  const keybindings = Object.fromEntries(configDependencies.lists.get(KEYBINDINGS_LIST)
    .filter(item => item && item.id && item.chord).map(({ id, chord }) => [id, chord]));
  if (Object.keys(keybindings).length) dashboard.keybindings = keybindings;
  else delete dashboard.keybindings;
  // close_terminal_tabs: only cells that differ from the Go defaults persist.
  const closeTabsMatrix = {};
  for (const [event] of CLOSE_TAB_EVENTS) {
    for (const [target] of CLOSE_TAB_TARGETS) {
      closeTabsMatrix[`${event}.${target}`] = $(`#cfg-close-tabs-${event}-${target}`).checked;
    }
  }
  const closeTabs = closeTabsStored(closeTabsMatrix);
  if (closeTabs) dashboard.close_terminal_tabs = closeTabs;
  else delete dashboard.close_terminal_tabs;
  // Web is also the local default; persist only an explicit opt-out to the
  // native OS dialog. Remote dashboards still always route to web.
  if (!$('#cfg-dashboard-default-web-directory-picker').checked) dashboard.default_directory_picker = 'native'; else delete dashboard.default_directory_picker;
  // show_agent_hide_button: false (hidden) is the default, so store only the
  // NON-default true and drop the key otherwise — mirrors the Go omitempty.
  if ($('#cfg-dashboard-show-agent-hide-btn').checked) dashboard.show_agent_hide_button = true; else delete dashboard.show_agent_hide_button;
  // show_group_description: false (hidden) is the default, so store only the
  // NON-default true and drop the key otherwise — mirrors the Go omitempty.
  if ($('#cfg-dashboard-show-group-description').checked) dashboard.show_group_description = true; else delete dashboard.show_group_description;
  const backdrop = $('#cfg-dashboard-overlay-backdrop').value;
  if (backdrop && backdrop !== 'dim') dashboard.overlay_backdrop = backdrop; else delete dashboard.overlay_backdrop;
  const windowControls = controlValue($('#cfg-dashboard-window-controls'));
  if (windowControls && windowControls !== 'auto') dashboard.window_controls = windowControls; else delete dashboard.window_controls;
  if ($('#cfg-dashboard-snap-assist').checked) delete dashboard.no_snap_assist; else dashboard.no_snap_assist = true;
  // show_final_pr_checks: false is the default — same store-only-true rule.
  if ($('#cfg-dashboard-show-final-pr-checks').checked) dashboard.show_final_pr_checks = true; else delete dashboard.show_final_pr_checks;
  // stay_on_terminals_after_last_close: false is the default; store only true.
  if ($('#cfg-dashboard-stay-on-terminals').checked) dashboard.stay_on_terminals_after_last_close = true; else delete dashboard.stay_on_terminals_after_last_close;
  // fused_toolbar_fixed_node: following (false) is the default; an unchecked
  // follow toggle stores only true.
  if (!$('#cfg-dashboard-fused-toolbar-follow').checked) dashboard.fused_toolbar_fixed_node = true; else delete dashboard.fused_toolbar_fixed_node;
  // usage_collapse_subviews: false is the default; store only true.
  if ($('#cfg-dashboard-usage-collapse-subviews').checked) dashboard.usage_collapse_subviews = true; else delete dashboard.usage_collapse_subviews;
  // show_debug_tab is retired: the poll-performance view (Diagnostics ›
  // Performance) is always shown, so a save drops the stale opt-in.
  delete dashboard.show_debug_tab;
  if (Object.keys(dashboard).length) cfg.dashboard = dashboard; else delete cfg.dashboard;

  // ask is an optional block. Clone the existing one so a future sub-field
  // with no widget round-trips, then set the two form-owned keys. An empty
  // value (the "Built-in default" option) clears that field, and a block with
  // nothing left is dropped so an all-default ask doesn't marshal as a
  // spurious "ask": {} diff.
  const ask = (cfg.ask && typeof cfg.ask === 'object') ? cfg.ask : {};
  const askSandbox = controlValue($('#ask-sandbox')).trim() || 'global';
  if (askSandbox === 'global') delete ask.sandbox; else ask.sandbox = askSandbox;
  const askProfile = controlValue($('#ask-profile')).trim();
  const askModel = controlValue($('#ask-model')).trim();
  const askEffort = controlValue($('#ask-effort')).trim();
  // The profile selects the harness/model/effort a fresh ask runs at; the
  // Model/Effort here are kept (the no-profile fallback) but ignored while a
  // profile is set — resolveAskTarget applies that precedence server-side.
  if (askProfile) ask.profile = askProfile; else delete ask.profile;
  if (askModel) ask.model = askModel; else delete ask.model;
  if (askEffort) ask.effort = askEffort; else delete ask.effort;
  if (Object.keys(ask).length) cfg.ask = ask; else delete cfg.ask;

  // scribe is an optional block (JOH-371). Clone the existing one so a future
  // sub-field with no widget round-trips, set the one form-owned key, and drop
  // the block when the profile is cleared and nothing else remains — an
  // all-default scribe must not marshal as a spurious "scribe": {} diff.
  const scribe = (cfg.scribe && typeof cfg.scribe === 'object') ? cfg.scribe : {};
  const scribeProfile = controlValue($('#scribe-profile')).trim();
  if (scribeProfile) scribe.profile = scribeProfile; else delete scribe.profile;
  if (Object.keys(scribe).length) cfg.scribe = scribe; else delete cfg.scribe;
  // Like scribe: the defaults are not written out.
  const steward = (cfg.steward && typeof cfg.steward === 'object') ? cfg.steward : {};
  const stewardReads = controlValue($('#cfg-steward-reads'));
  const stewardWrites = controlValue($('#cfg-steward-writes'));
  if (stewardReads && stewardReads !== 'operator') steward.reads = stewardReads; else delete steward.reads;
  if (stewardWrites && stewardWrites !== 'messaging') steward.writes = stewardWrites; else delete steward.writes;
  const stewardSource = controlValue($('#cfg-steward-source-download'));
  if (stewardSource && stewardSource !== 'ask') steward.source_download = stewardSource; else delete steward.source_download;
  const stewardProfile = controlValue($('#cfg-steward-profile')).trim();
  if (stewardProfile) steward.profile = stewardProfile; else delete steward.profile;
  const stewardDir = controlValue($('#cfg-steward-dir')).trim();
  if (stewardDir) steward.dir = stewardDir; else delete steward.dir;
  const stewardName = controlValue($('#cfg-steward-name')).trim();
  if (stewardName) steward.name = stewardName; else delete steward.name;
  const stewardPrompt = controlValue($('#cfg-steward-startup-prompt')).trim();
  if (stewardPrompt) steward.startup_prompt = stewardPrompt; else delete steward.startup_prompt;
  if ($('#cfg-steward-enabled').checked) delete steward.disabled; else steward.disabled = true;
  if ($('#cfg-steward-external-enabled').checked) steward.external_enabled = true; else delete steward.external_enabled;
  const maxChildren = Number(controlValue($('#cfg-steward-external-max-children')));
  if (maxChildren > 0) steward.external_max_children = maxChildren; else delete steward.external_max_children;
  if (Object.keys(steward).length) cfg.steward = steward; else delete cfg.steward;

  // focus is an optional block. Clone the existing one so a future
  // sub-field with no widget round-trips, set the one form-owned key, and
  // drop the block when raise_only is off and nothing else remains — an
  // empty {} would marshal as a spurious diff against a config that simply
  // had no focus key.
  const fc = (cfg.focus && typeof cfg.focus === 'object') ? cfg.focus : {};
  if ($('#cfg-focus-raiseonly').checked) fc.raise_only = true; else delete fc.raise_only;
  // window_title: on is the default, so store only the NON-default (unchecked
  // → focus.window_title:false); checked leaves the key absent.
  if (!$('#cfg-focus-window-title').checked) fc.window_title = false; else delete fc.window_title;

  // focus.tile sub-block. Reuse the existing block object (a reference, so
  // a future sub-field with no widget round-trips untouched — same pattern
  // as fc / log_rotation above), then set only the form-owned keys. Each
  // key is dropped at its default (layout=grid, blank gap/margin) so an
  // untouched form leaves the block genuinely absent rather than
  // marshalling a spurious diff. gap/margin honour an explicit 0 (flush)
  // vs blank (default).
  const tc = (fc.tile && typeof fc.tile === 'object') ? fc.tile : {};
  if ($('#cfg-focus-tile').checked) tc.enabled = true; else delete tc.enabled;
  const tileLayout = controlValue($('#cfg-focus-tile-layout'));
  if (tileLayout && tileLayout !== 'grid') tc.layout = tileLayout; else delete tc.layout;
  if ($('#cfg-focus-tile-resize').checked) tc.resize = true; else delete tc.resize;
  const tileGap = $('#cfg-focus-tile-gap').value.trim();
  if (tileGap !== '' && Number.isFinite(parseInt(tileGap, 10))) tc.gap = parseInt(tileGap, 10); else delete tc.gap;
  const tileMargin = $('#cfg-focus-tile-margin').value.trim();
  if (tileMargin !== '' && Number.isFinite(parseInt(tileMargin, 10))) tc.margin = parseInt(tileMargin, 10); else delete tc.margin;
  if (Object.keys(tc).length) fc.tile = tc; else delete fc.tile;

  if (Object.keys(fc).length) cfg.focus = fc; else delete cfg.focus;

  // log_rotation is an optional block. Clone the existing one so a
  // future sub-field with no widget round-trips, then set the two
  // form-owned keys. A blank max_size with a 0/blank keep leaves the
  // block genuinely absent — an empty {} would marshal as a spurious
  // diff against a config that simply had no log_rotation key.
  const lr = (cfg.log_rotation && typeof cfg.log_rotation === 'object') ? cfg.log_rotation : {};
  const lrMax = $('#cfg-logrot-maxsize').value.trim();
  if (lrMax) lr.max_size = lrMax; else delete lr.max_size;
  const lrKeepRaw = $('#cfg-logrot-keep').value.trim();
  const lrKeep = cfgInt('cfg-logrot-keep', 0);
  // keep > 0 is a real override; 0/blank means the built-in default and
  // is left out. A negative keep is still written so the server's
  // Validate surfaces "must not be negative".
  if (lrKeepRaw !== '' && lrKeep !== 0) lr.keep = lrKeep; else delete lr.keep;
  if (Object.keys(lr).length) cfg.log_rotation = lr;
  else delete cfg.log_rotation;

  const n = (cfg.notifications && typeof cfg.notifications === 'object') ? cfg.notifications : {};
  n.enabled = $('#cfg-notif-enabled').checked;
  n.cooldown_seconds = cfgInt('cfg-notif-cooldown', 5);
  // The raw "Advanced" list is the single source of truth — the friendly
  // checklist mutates it in place. An empty list is written as an absent
  // key (no state change notifies); the server preserves that rather than
  // re-seeding the defaults (see config.Normalize).
  const trans = readCfgTransitionList();
  if (trans.length) n.transitions = trans; else delete n.transitions;
  // human_messages: default-on. Persist only an explicit false (an unset
  // key reads as on), keeping the saved config minimal.
  if ($('#cfg-notif-human').checked) delete n.human_messages;
  else n.human_messages = false;
  const cmd = readCfgStringList('cfg-notif-command');
  if (cmd.length) n.notification_command = cmd; else delete n.notification_command;
  // delivery: "os" is the default, so persist only a non-default choice
  // and keep the saved config minimal.
  const delivery = controlValue($('#cfg-notif-delivery'));
  if (delivery && delivery !== 'os') n.delivery = delivery; else delete n.delivery;
  cfg.notifications = n;

  if ($('#cfg-ratelimit-enabled').checked) {
    // Clone the existing block rather than build a fresh one, so a
    // future ratelimit sub-field with no widget still round-trips.
    const rl = (cfg.ratelimit && typeof cfg.ratelimit === 'object') ? cfg.ratelimit : {};
    rl.five_hour_percent_max_used = cfgFloat('cfg-ratelimit-5h', 99);
    rl.seven_day_percent_max_used = cfgFloat('cfg-ratelimit-7d', 99.9);
    cfg.ratelimit = rl;
  } else {
    // The whole section is switched off — the human chose to drop it.
    delete cfg.ratelimit;
  }

  const a = (cfg.agent && typeof cfg.agent === 'object') ? cfg.agent : {};
  // Set optional keys only when meaningful so an all-default agent
  // block stays genuinely empty (see the empty-agent drop below).
  if ($('#cfg-agent-autolaunch').checked) a.auto_launch_dashboard = true;
  else delete a.auto_launch_dashboard;
  if ($('#cfg-agent-access-autoopen').checked) a.access_request_auto_open_browser = true;
  else delete a.access_request_auto_open_browser;
  if ($('#cfg-agent-access-notify').checked) a.access_request_system_notification = true;
  else delete a.access_request_system_notification;
  if ($('#cfg-agent-presentpr-notify').checked) a.present_pr_notification = true;
  else delete a.present_pr_notification;
  if ($('#cfg-agent-notray').checked) a.disable_tray = true;
  else delete a.disable_tray;
  if ($('#cfg-agent-persisttoken').checked) a.persist_operator_token = true;
  else delete a.persist_operator_token;
  if ($('#cfg-agent-persisttoken-keychain').checked) a.persist_operator_token_keychain = true;
  else delete a.persist_operator_token_keychain;
  // dashboard_port: 0 / blank means the built-in default (random port) —
  // drop the key. A non-zero value (incl. an out-of-range one) is written
  // so the server's Validate surfaces "out of range" rather than the value
  // silently vanishing.
  const dpRaw = $('#cfg-agent-dashboardport').value.trim();
  const dp = cfgInt('cfg-agent-dashboardport', 0);
  if (dpRaw !== '' && dp !== 0) a.dashboard_port = dp; else delete a.dashboard_port;
  // dashboard_bind: host only. Empty / "127.0.0.1" = loopback default — drop the
  // key so config.json stays tidy; any other host is written verbatim (the
  // server's Validate rejects a host:port with a friendly message).
  const dbRaw = $('#cfg-agent-dashboardbind').value.trim();
  if (dbRaw !== '' && dbRaw !== '127.0.0.1') a.dashboard_bind = dbRaw; else delete a.dashboard_bind;
  const cc = $('#cfg-agent-clonecooldown').value.trim();
  if (cc) a.clone_cooldown = cc; else delete a.clone_cooldown;
  // Checked = "on" = also the default (nil): preserve an existing nil
  // or true rather than introducing a redundant explicit `true`.
  if ($('#cfg-agent-spawnrestrict').checked) {
    if (a.spawn_group_restriction === false) delete a.spawn_group_restriction;
  } else {
    a.spawn_group_restriction = false;
  }
  // Default-on: preserve an existing nil/true rather than writing a
  // redundant explicit `true`; only persist the explicit `false`.
  if ($('#cfg-agent-spawnnormalize').checked) {
    if (a.spawn_name_normalize === false) delete a.spawn_name_normalize;
  } else {
    a.spawn_name_normalize = false;
  }
  // Default-off: persist only the explicit `true`, drop the key otherwise
  // (`omitempty` on the Go side would drop a written `false` anyway).
  if ($('#cfg-agent-spawnlabelname').checked) a.spawn_label_from_name = true;
  else delete a.spawn_label_from_name;
  if ($('#cfg-agent-spawnmax-enabled').checked) a.spawn_max_per_hour = cfgInt('cfg-agent-spawnmax', 10);
  else delete a.spawn_max_per_hour;
  // Clone the existing context_nudge block so a future sub-field with
  // no widget round-trips, then set the ladder from the form.
  const cn = (a.context_nudge && typeof a.context_nudge === 'object') ? a.context_nudge : {};
  if ($('#cfg-nudge-enabled').checked) {
    cn.enabled = true;
    cn.min_pct = cfgInt('cfg-nudge-min', 30);
    cn.interval_pct = cfgInt('cfg-nudge-interval', 10);
    a.context_nudge = cn;
  } else {
    // Disabled: drop the enabled flag (false is the omitempty default)
    // but keep the ladder values the user entered so toggling off then
    // on round-trips. Drop the block only when nothing is left to keep.
    delete cn.enabled;
    const minRaw = $('#cfg-nudge-min').value.trim();
    const ivRaw = $('#cfg-nudge-interval').value.trim();
    if (minRaw) cn.min_pct = cfgInt('cfg-nudge-min', 0); else delete cn.min_pct;
    if (ivRaw) cn.interval_pct = cfgInt('cfg-nudge-interval', 0); else delete cn.interval_pct;
    if (Object.keys(cn).length) a.context_nudge = cn;
    else delete a.context_nudge;
  }
  const perms = readCfgStringList('cfg-agent-permissions');
  if (perms.length) a.default_permissions = perms; else delete a.default_permissions;
  const grps = readCfgStringList('cfg-agent-allowedgroups');
  if (grps.length) a.spawn_allowed_groups = grps; else delete a.spawn_allowed_groups;

  // retired_cleanup is an optional opt-in block. Clone the existing one so
  // a future sub-field with no widget round-trips, then set the form-owned
  // keys. Mirrors the context_nudge shape: when ENABLED we always write a
  // real after_days, filling a blank field with the built-in default (365),
  // so the common "tick + accept the default + Save" path produces a config
  // the server's Validate accepts (it requires after_days ≥ 1 while enabled)
  // — an explicit 0 is still written so Validate can surface "must be ≥1".
  const rc = (a.retired_cleanup && typeof a.retired_cleanup === 'object') ? a.retired_cleanup : {};
  if ($('#cfg-agent-retired-cleanup-enabled').checked) {
    rc.enabled = true;
    rc.after_days = cfgInt('cfg-agent-retired-cleanup-days', 365);
    a.retired_cleanup = rc;
  } else {
    // Disabled: drop the enable flag (false is the omitempty default) but
    // keep the window the user entered so toggling off→on round-trips. A
    // blank window leaves the block genuinely absent; drop it when nothing
    // is left so an all-default config doesn't marshal a spurious
    // "retired_cleanup": {} diff.
    delete rc.enabled;
    const rcDaysRaw = $('#cfg-agent-retired-cleanup-days').value.trim();
    if (rcDaysRaw !== '') rc.after_days = cfgInt('cfg-agent-retired-cleanup-days', 0); else delete rc.after_days;
    if (Object.keys(rc).length) a.retired_cleanup = rc; else delete a.retired_cleanup;
  }

  assembleGitProxy(a);

  const sudoRaw = $('#cfg-sudo-json').value.trim();
  if (sudoRaw) {
    let parsed;
    try {
      parsed = JSON.parse(sudoRaw);
    } catch (e) {
      throw new Error('Advanced sudo JSON is not valid JSON: ' + (e.message || e));
    }
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
      throw new Error('Advanced sudo JSON must be a JSON object (or left blank).');
    }
    a.sudo = parsed;
  } else {
    delete a.sudo;
  }
  // An all-default agent block marshals to "agent": {} on the server,
  // which would show as a spurious diff against a config that simply
  // had no agent key. Drop it when nothing is set.
  if (Object.keys(a).length) cfg.agent = a;
  else delete cfg.agent;

	// session is shared with the existing tmux/display-name settings, so clone
	// and preserve fields without widgets. Persist only non-default choices:
	// auto-join=true and auto-create=false are represented by absent keys.
	const session = (cfg.session && typeof cfg.session === 'object') ? cfg.session : {};
	if ($('#cfg-session-auto-join-group').checked) delete session.auto_join_group;
	else session.auto_join_group = false;
	if ($('#cfg-session-auto-join-or-create-group').checked) session.auto_join_or_create_group = true;
	else delete session.auto_join_or_create_group;
	if (Object.keys(session).length) cfg.session = session;
	else delete cfg.session;

  // remote_access is an optional block. Clone the existing one so a future
  // sub-field with no widget round-trips, then set the two form-owned keys:
  // `enabled` (only when checked — false is the omitempty default) and the
  // `bind` reassembled from the interface + port fields. The bind is kept even
  // while disabled so toggling off→on round-trips; the whole block is dropped
  // only when nothing is left (no enable, no bind), so an all-default block
  // doesn't marshal as a spurious "remote_access": {} diff.
  const raCfg = (cfg.remote_access && typeof cfg.remote_access === 'object') ? cfg.remote_access : {};
  const raEnabled = $('#cfg-remote-enabled').checked;
  if (raEnabled) raCfg.enabled = true; else delete raCfg.enabled;
  // Enabling without an explicit port falls back to the conventional 8443 so
  // the bind is complete (host defaults to 0.0.0.0 inside joinBind).
  let raPort = $('#cfg-remote-port').value.trim();
  if (raEnabled && !raPort) raPort = REMOTE_DEFAULT_PORT;
  const raBind = joinBind($('#cfg-remote-host').value, raPort);
  if (raBind) raCfg.bind = raBind; else delete raCfg.bind;
  if (Object.keys(raCfg).length) cfg.remote_access = raCfg; else delete cfg.remote_access;

  assembleSelfUpdate(cfg);
  // A peer's view withholds parts of the block, and no peer changes it.
  if (!remoteAccess(configAccess.value)) assembleBackup(backupForm, cfg);

  return cfg;
}

function clearConfigErrors() {
  const el = $('#cfg-errors');
  el.style.display = 'none';
  el.replaceChildren();
}
function renderMessageList(el, heading, messages) {
  const strong = document.createElement('strong');
  strong.textContent = heading;
  const list = document.createElement('ul');
  list.append(...messages.map(message => {
    const item = document.createElement('li');
    item.textContent = message;
    return item;
  }));
  el.replaceChildren(strong, list);
}
function showConfigErrors(errs) {
  const el = $('#cfg-errors');
  renderMessageList(el, 'Cannot save — fix these first:', errs);
  el.style.display = 'block';
  el.scrollIntoView?.({ block: 'nearest' });
}

// The notice box (amber) carries load-time facts about the file the
// form cannot represent: a malformed file shown as defaults, or
// unmodeled keys a save would drop (only those inside list entries —
// the daemon carries every other unmodeled key over on save).
function renderConfigNotice(messages) {
  const el = $('#cfg-notice');
  if (!messages.length) {
    el.style.display = 'none';
    el.replaceChildren();
    return;
  }
  renderMessageList(el, 'Heads up:', messages);
  el.style.display = 'block';
}

// ===================================================================
// Settings search — filters individual setting rows by a title-OR-content
// match. Rows, cards and panels are resolved LIVE from the DOM
// in applyConfigFilter (every
// .cfg-row inside a .cfg-section inside a [data-cfg-panel]), so a setting
// added to the markup is searchable automatically — there is no hardcoded
// list to keep in sync. While a query is active the layout shows every
// panel with a match (data-cfg-searching on #cfg-layout) and the rail shows
// per-panel hit counts. A card whose heading matches keeps all its rows; a
// panel whose title (not its lede) matches keeps all its cards. Hiding a row never affects
// Save: assembleConfig reads fields by id regardless of visibility, so a
// filtered-out setting still round-trips.
// ===================================================================
// cfgSearchText is the haystack for one node: its text (titles, summaries,
// the folded "More…" guidance, config keys and <option> labels) plus input
// placeholders and <option>/<datalist> values — so a term like "ghostty" or
// "8443" that only appears as an attribute still matches.
function cfgSearchText(node) {
  const parts = [node.textContent || ''];
  node.querySelectorAll('input, textarea').forEach(el => {
    if (el.placeholder) parts.push(el.placeholder);
  });
  node.querySelectorAll('option').forEach(o => { if (o.value) parts.push(o.value); });
  return parts.join(' ').toLowerCase();
}

function setFlag(el, name, on) {
  if (!el) return;
  if (on) el.setAttribute(name, ''); else el.removeAttribute(name);
}

function cfgMatches(node, terms) {
  const hay = cfgSearchText(node);
  return terms.every(t => hay.includes(t));
}

// applyConfigFilter shows a row when every space-separated term is found
// somewhere in its searchable text (AND semantics); a blank query restores
// the one-panel view. It also updates the match count, rail hit counts, the
// clear button and the no-match line. Safe to call before the form has
// loaded — it only toggles visibility on whatever rows are in the DOM.
function applyConfigFilter() {
  const input = $('#cfg-filter');
  if (!input) return;
  const raw = input.value.trim().toLowerCase();
  const terms = raw ? raw.split(/\s+/) : [];
  const layout = $('#cfg-layout');
  setFlag(layout, 'data-cfg-searching', terms.length > 0);
  let shown = 0;
  $$('#tab-config [data-cfg-panel]').forEach(panel => {
    // Only the panel title counts — its lede mentions many settings' topics
    // and would otherwise turn a term search into a whole-panel match.
    const panelTitle = panel.querySelector('.cfg-panel-head h2');
    const panelMatch = terms.length > 0 && !!panelTitle && cfgMatches(panelTitle, terms);
    let panelHits = 0;
    panel.querySelectorAll('.cfg-section').forEach(section => {
      const head = section.querySelector(':scope > h3');
      const sectionMatch = panelMatch || (terms.length > 0 && !!head && cfgMatches(head, terms));
      const rows = section.querySelectorAll('.cfg-row');
      let hits = 0;
      rows.forEach(row => {
        const match = terms.length === 0 || sectionMatch || cfgMatches(row, terms);
        row.hidden = !match;
        if (match) hits++;
      });
      // A card without rows (the remote-access certificate panel) is one block.
      const blockMatch = rows.length ? hits > 0 : (terms.length === 0 || sectionMatch || cfgMatches(section, terms));
      if (!rows.length && blockMatch) hits = 1;
      section.hidden = !blockMatch;
      panelHits += hits;
    });
    const id = panel.getAttribute('data-cfg-panel');
    setFlag(panel, 'data-cfg-nomatch', terms.length > 0 && panelHits === 0);
    shown += panelHits;
    const hitsEl = $(`#tab-config [data-cfg-hits="${id}"]`);
    if (hitsEl) hitsEl.textContent = terms.length && panelHits ? String(panelHits) : '';
    const link = $(`#tab-config [data-cfg-panel-link="${id}"]`);
    setFlag(link, 'data-cfg-nohits', terms.length > 0 && panelHits === 0);
  });
  const clearBtn = $('#cfg-filter-clear');
  if (clearBtn) clearBtn.hidden = terms.length === 0;
  const countEl = $('#cfg-filter-count');
  if (countEl) countEl.textContent = terms.length ? `${shown} matching setting${shown === 1 ? '' : 's'}` : '';
  const emptyEl = $('#cfg-filter-empty');
  if (emptyEl) {
    emptyEl.hidden = !(terms.length && shown === 0);
    const q = $('#cfg-filter-empty-q');
    if (q) q.textContent = input.value.trim();
  }
}

// checkRestic asks this node again whether restic is installed. Only the notice
// changes: a Reload would drop unsaved edits.
async function checkRestic() {
  const bindingEpoch = configBindingEpoch;
  const target = configTargetID();
  try {
    const r = await configFetch()('/api/config', { credentials: 'same-origin' });
    if (!r.ok) throw new Error('HTTP ' + r.status);
    const { restic_installed: installed } = await r.json();
    if (bindingEpoch !== configBindingEpoch || target !== configTargetID()) return;
    configHasRestic = installed;
    setResticInstalled(backupForm, installed);
    configDependencies.toast(installed ? 'restic is installed' : 'restic is still not installed', !installed);
  } catch (e) {
    configDependencies.toast('Could not check: ' + (e.message || e), true);
  }
}

// followSourceChoice takes up a source choice made on the dashboard's card or
// row: the one control and the new base, so other unsaved edits stay and the next
// Save isn't refused as drift.
async function followSourceChoice() {
  const target = configTargetID();
  if (!configLoaded || configLoadedFor !== target) return;
  const bindingEpoch = configBindingEpoch;
  try {
    const r = await configFetch()('/api/config', { credentials: 'same-origin' });
    if (!r.ok) return;
    const data = await r.json();
    if (bindingEpoch !== configBindingEpoch || target !== configTargetID() || !data.raw) return;
    configBaseRaw = data.raw;
    configObj = JSON.parse(configBaseRaw);
    setSelectValue($('#cfg-steward-source-download'), (configObj.steward || {}).source_download || 'ask');
  } catch { /* Save reports the drift, and Reload recovers. */ }
}

async function loadConfigTab() {
  const bindingEpoch = configBindingEpoch;
  const target = configTargetID();
  // Refresh the slug / group datalists from the latest snapshot.
  const snap = latestSnapshot();
  replaceOptions($('#cfg-slug-list'), (snap.slugs || []).map(slug => [slug.slug, '']));
  replaceOptions($('#cfg-group-list'), (snap.groups || []).map(group => [group.name, '']));
  $('#cfg-status').textContent = 'loading…';
  configLifecycle.loading?.();
  clearConfigErrors();
  renderConfigNotice([]);
  try {
    const r = await configFetch()('/api/config', { credentials: 'same-origin' });
    if (bindingEpoch !== configBindingEpoch || target !== configTargetID()) return;
    if (!r.ok) throw new Error(r.status === 403 ? 'this node does not share its Config tab with you (node.config.read)' : 'HTTP ' + r.status);
    const data = await r.json();
    if (bindingEpoch !== configBindingEpoch || target !== configTargetID()) return;
    configBaseRaw = data.raw || '{}';
    configObj = JSON.parse(configBaseRaw);
    configFileMalformed = !!data.malformed;
    // A peer's page, or a fused view, names the node, so nobody saves into
    // the wrong one.
    configPath = data.path || '';
    $('#cfg-path').textContent = configHeader(configPath);
    // What the viewer may change, before the form renders it (a peer's page:
    // read-only rows and withheld secrets, config-access.js).
    setConfigAccess(data);
    configHasRestic = data.restic_installed;
    populateConfigForm(configObj);
    configLoaded = true;
    configLoadedFor = target;
    const notices = [];
    if (data.warning) notices.push(data.warning);
    if (data.unknown_keys && data.unknown_keys.length) {
      notices.push('config.json has key(s) inside list entries that this version of ' +
        'tclaude does not model: ' + data.unknown_keys.join(', ') + '. They are not ' +
        'shown here, and saving from this tab will remove them.');
    }
    renderConfigNotice(notices);
    $('#cfg-status').textContent = notices.length
      ? 'loaded with a notice — see above'
      : 'loaded — edits stay in this form until you Save';
    configLifecycle.loaded?.(data);
  } catch (e) {
    if (bindingEpoch !== configBindingEpoch || target !== configTargetID()) return;
    configLoaded = false;
    $('#cfg-path').textContent = configHeader('');
    $('#cfg-status').textContent = 'failed to load';
    showConfigErrors(['Could not load config: ' + (e.message || e)]);
    configLifecycle.failed?.(e);
  }
  // Re-apply any standing filter — a Reload rebuilds the inner lists, and
  // the operator may have a query typed; keep what's hidden hidden.
  applyConfigFilter();
}

// configHeader is what the header calls the file the tab edits.
// refreshConfigHeader renames the header when the fused view's picker comes
// or goes over this node's loaded form, which does not reload.
export function refreshConfigHeader() {
  const el = $('#cfg-path');
  if (el && configLoaded) el.textContent = configHeader(configPath);
}

function configHeader(path) {
  const label = configNodeLabel();
  if (!label) return path || 'config.json';
  return configPeerTarget() || !path ? label : `${label} · ${path}`;
}

// reportConfigHTTPError surfaces a non-OK /api/config response and
// returns true when it handled one — the caller then aborts. 400 is
// the structured validation contract; 409 is the drift guard (the
// file changed under the editor).
async function reportConfigHTTPError(resp) {
  if (resp.status === 400) {
    const d = await resp.json().catch(() => ({}));
    // A peer answers {code, error} for a refusal that is not validation.
    showConfigErrors(d.errors && d.errors.length ? d.errors : [d.error || 'Config rejected by the server.']);
    configLifecycle.failed?.(new Error('Config rejected by the server.'));
    return true;
  }
  if (resp.status === 403) {
    // A peer refuses a change it does not allow, naming each key and what
    // it takes (config_remote.go).
    const d = await resp.json().catch(() => ({}));
    const denied = Array.isArray(d.denied) ? d.denied.map(x => `${x.path} — needs ${x.requires}`) : [];
    showConfigErrors(denied.length ? ['The node refused this change:', ...denied] : [d.error || 'The node refused this change.']);
    configLifecycle.failed?.(new Error(d.error || 'refused'));
    return true;
  }
  if (resp.status === 409) {
    const d = await resp.json().catch(() => ({}));
    showConfigErrors([(d.error || 'config.json changed on disk') +
      ' — press Reload to pick up the current file, then re-apply your edits.']);
    configLifecycle.failed?.(new Error(d.error || 'config.json changed on disk'));
    return true;
  }
  if (!resp.ok) {
    showConfigErrors(['Server error: HTTP ' + resp.status]);
    configLifecycle.failed?.(new Error('Server error: HTTP ' + resp.status));
    return true;
  }
  return false;
}

async function saveConfig() {
  const bindingEpoch = configBindingEpoch;
  if (!configLoaded || configLoadedFor !== configTargetID()) { configDependencies.toast('Config not loaded yet', true); return; }
  clearConfigErrors();
  let edited;
  try {
    // A withheld secret goes out only when the viewer chose Replace.
    edited = withholdUnreplaced(assembleConfig());
  } catch (e) {
    showConfigErrors([e.message || String(e)]);
    configLifecycle.failed?.(e);
    return;
  }
  // The body carries the edited config plus the canonical baseline
  // the form loaded — the server 409s if the file drifted since.
  // On a peer's page, the withheld secrets the viewer chose to clear; one it
  // sends back empty is kept.
  const clear = clearedSecrets();
  const body = JSON.stringify(clear.length ? { config: edited, base: configBaseRaw, clear } : { config: edited, base: configBaseRaw });
  const target = configTargetID();
  const fetchConfig = configFetch();
  const post = (query) => fetchConfig('/api/config' + query, {
    method: 'POST', credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' }, body,
  });
  const saveBtn = $('#cfg-save');
  saveBtn.disabled = true;
  configLifecycle.saving?.();
  try {
    // Phase 1: dry-run — server validates and returns the canonical
    // "after" without writing anything.
    const dry = await post('?dry_run=1');
    if (bindingEpoch !== configBindingEpoch || target !== configTargetID()) return;
    if (await reportConfigHTTPError(dry)) return;
    const preview = await dry.json();
    const after = preview.raw || '';
    // A peer's preview withholds secrets too, so the ones the save sets or
    // clears are named beside the diff.
    const secrets = Array.isArray(preview.secrets_changed) ? preview.secrets_changed : [];
    if (bindingEpoch !== configBindingEpoch || target !== configTargetID()) return;
    // When the on-disk file is corrupt the diff baseline is "defaults",
    // so after===base can hold even though the save still meaningfully
    // replaces the corrupt file — don't skip it then.
    if (after === configBaseRaw && !configFileMalformed && !secrets.length) { configDependencies.toast('No changes to save'); configLifecycle.ready?.(); return; }

    // Phase 2: human confirms the diff before the real write. A peer's page
    // names the node again: the fleet may have named it since the load.
    if (configNodeLabel()) $('#cfg-path').textContent = configHeader(configPath);
    const ok = await configDependencies.confirmDiff(
      configBaseRaw, after, configFileMalformed, $('#cfg-path').textContent, secrets,
    );
    if (bindingEpoch !== configBindingEpoch || target !== configTargetID()) return;
    if (!ok) { configDependencies.toast('Save cancelled'); configLifecycle.ready?.(); return; }

    // replace_malformed acknowledges wiping a corrupt on-disk file.
    const res = await post(configFileMalformed ? '?replace_malformed=1' : '');
    if (bindingEpoch !== configBindingEpoch || target !== configTargetID()) return;
    if (await reportConfigHTTPError(res)) return;
    const data = await res.json();
    if (bindingEpoch !== configBindingEpoch || target !== configTargetID()) return;
    configBaseRaw = data.raw || configBaseRaw;
    configObj = JSON.parse(configBaseRaw);
    configFileMalformed = false; // the file is canonical after a save
    setConfigAccess(data);
    configHasRestic = data.restic_installed;
    populateConfigForm(configObj);
    invalidateSelfUpdateMeta();
    // The saved file is canonical now — any load-time notice (a
    // malformed file, or unknown keys that this save dropped) is
    // stale, so clear it.
    renderConfigNotice([]);
    $('#cfg-status').textContent = 'saved · ' + new Date().toLocaleTimeString();
    configDependencies.toast('Config saved to ' + $('#cfg-path').textContent);
    configLifecycle.saved?.(data);
  } catch (e) {
    if (bindingEpoch !== configBindingEpoch || target !== configTargetID()) return;
    showConfigErrors(['Save failed: ' + (e.message || e)]);
    configLifecycle.failed?.(e);
  } finally {
    saveBtn.disabled = false;
  }
}

// focusConfigSearch puts the cursor in the section filter and selects any
// existing text, so a deliberate switch to the Config tab lands ready to
// type a filter (and overtype a stale one). The #cfg-filter input lives in
// static HTML, so this works even before loadConfigTab's fetch resolves;
// bindTabs (wired earlier in boot) has already made #tab-config visible by
// the time this fires, so the input is focusable.
function focusConfigSearch() {
  const filterInput = $('#cfg-filter');
  if (!filterInput) return;
  filterInput.focus();
  filterInput.select();
}

// syncCfgSidePanel greys out what the side panel's switches leave unused: the
// peek needs the edge reveal, and its growth needs the peek.
function syncCfgSidePanel() {
  const reveal = $('#cfg-dashboard-side-panel-edge-reveal');
  const predictive = $('#cfg-dashboard-side-panel-predictive-peek');
  const growing = $('#cfg-dashboard-side-panel-growing-peek');
  if (!reveal || !predictive || !growing) return;
  predictive.disabled = !reveal.checked;
  growing.disabled = !reveal.checked || !predictive.checked;
}

// resetCfgSidePanel puts the side panel's switches and tuning back to their
// defaults in the form; Save writes it.
function resetCfgSidePanel() {
  for (const { id, def } of SIDE_PANEL_TOGGLES) $('#' + id).checked = def;
  for (const { key } of SIDE_PANEL_TUNING_FIELDS) $('#' + sidePanelTuningId(key)).value = '';
  syncCfgSidePanel();
}

function handleConfigEvent(event) {
  const target = event.target;
  const id = target.id;
  if (event.type === 'input' || event.type === 'change') {
    handleSelfUpdateEvent(event);
    if (id?.startsWith('cfg-backup-')) syncBackup(backupForm);
  }
  if (event.type === 'input') {
    if (id === 'cfg-filter') applyConfigFilter();
    if (target.closest?.('#cfg-notif-transitions')) syncCfgNotifyTypes();
    if (id === 'cfg-remote-host' || id === 'cfg-remote-port') syncCfgRemoteStatus();
    return;
  }
  if (event.type === 'keydown' && id === 'cfg-filter' && event.key === 'Escape' && target.value) {
    event.preventDefault();
    target.value = '';
    applyConfigFilter();
    return;
  }
  if (event.type === 'change') {
    if (['cfg-precompact-enabled', 'cfg-ratelimit-enabled', 'cfg-agent-spawnmax-enabled',
      'cfg-nudge-enabled', 'cfg-agent-retired-cleanup-enabled'].includes(id)) syncCfgEnables();
    const notifyType = target.getAttribute?.('data-cfg-notify-type');
    if (notifyType) setCfgNotifyType(notifyType, target.checked);
    if (id === 'ask-profile') applyAskProfileState();
    if (id === 'cfg-gitproxy-protected-mode') syncCfgGitProxy();
    if (SIDE_PANEL_TOGGLES.some((toggle) => toggle.id === id)) syncCfgSidePanel();
    if (id === 'cfg-remote-host' || id === 'cfg-remote-port') syncCfgRemoteStatus();
    if (id === 'cfg-remote-enabled') {
      const portEl = $('#cfg-remote-port');
      if (target.checked && portEl && !portEl.value.trim()) portEl.value = REMOTE_DEFAULT_PORT;
      syncCfgRemoteStatus();
    }
    return;
  }
  if (event.type !== 'click') return;
  // Picking a section from the rail leaves search mode so the chosen panel
  // shows on its own.
  if (target.closest?.('[data-cfg-panel-link]')) {
    const filterInput = $('#cfg-filter');
    if (filterInput?.value) { filterInput.value = ''; applyConfigFilter(); }
    return;
  }
  if (id === 'cfg-reload') { void loadConfigTab(); return; }
  if (id === 'cfg-save') { void saveConfig(); return; }
  if (id === 'cfg-backup-check-restic') { void checkRestic(); return; }
  if (id === 'cfg-side-panel-reset') { resetCfgSidePanel(); return; }
  if (id === 'cfg-filter-clear') {
    const filterInput = $('#cfg-filter');
    if (filterInput) { filterInput.value = ''; filterInput.focus(); }
    applyConfigFilter();
  }
}

function bindConfigActivation() {
  const bindingEpoch = ++configBindingEpoch;
  // Lazy-load on the first activation of the Config tab.
  const navBtn = $('nav [data-tab="config"]');
  const activate = () => {
    if (!configLoaded) loadConfigTab();
    // Focus the search on a deliberate switch — a mouse click, the command
    // palette's "Go to Config", or a "Config ↗" deep link — but NOT during
    // keyboard tab-cycling ([ / ] and ←/→). Focusing the <input> there
    // would trap those very hotkeys (isEditableTarget) and strand the user
    // on Config; see isCyclingTabs in refresh.js.
    if (!configDependencies.isCyclingTabs()) focusConfigSearch();
  };
  navBtn?.addEventListener('click', activate);
  return () => {
    if (configBindingEpoch === bindingEpoch) configBindingEpoch++;
    configLoaded = false;
    navBtn?.removeEventListener('click', activate);
  };
}

export { assembleConfig, bindConfigActivation, configLineDiff, followSourceChoice, handleConfigEvent, loadConfigTab, populateConfigForm, saveConfig };
// dashboard-imperative-boundary: config-adapter
