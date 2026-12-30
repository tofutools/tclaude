import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createPreactHarness } from './preact-harness.mjs';

// The sandbox-IMPLEMENTATION row (TCL-769) has one job the other launch rows do
// not: it must DISCLOSE that this host cannot run the tclaude layer without
// ever DECIDING that the operator may not pick it. The launch-time refusal is
// the authority; a dialog that removed the option would have replaced it, and
// would also make it impossible to author a profile for a machine where bwrap is
// not installed yet.

const sandboxImpl = {
  options: [
    { value: 'harness-builtin', label: '{harness} built-in', descr: 'Current behavior: {harness} owns containment.' },
    { value: 'tclaude-layer', label: 'tclaude’s built-in sandbox', descr: 'Linux only' },
    { value: 'off', label: 'Off', descr: 'Disables OS-level confinement.' },
  ],
  default: 'harness-builtin',
  host_available: true,
  server_host_available: true,
};

const modeHelp = JSON.parse(readFileSync(new URL('./mode-help-fixture.json', import.meta.url), 'utf8'));

const harnesses = [
  {
    name: 'claude', display_name: 'Claude Code', models: ['sonnet'],
    can_tclaude_layer: true, can_builtin_os_sandbox: true,
    can_sandbox: true, sandbox_modes: ['inherit', 'on', 'off'], default_sandbox: 'inherit',
  },
  {
    name: 'codex', display_name: 'Codex CLI', models: [],
    can_tclaude_layer: true, can_builtin_os_sandbox: true,
    can_sandbox: true,
    sandbox_modes: ['tclaude-agent', 'workspace-write', 'read-only', 'danger-full-access'],
    default_sandbox: 'tclaude-agent',
  },
  {
    name: 'opencode', display_name: 'OpenCode', models: [], can_tclaude_layer: true,
    can_builtin_os_sandbox: false, tclaude_layer_server_boundary: true,
  },
  { name: 'unsupported', display_name: 'Unsupported Harness', models: [], can_tclaude_layer: false },
];

test('sandbox mode help tells the truth for the selected implementation', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');
  const off = modeHelp['claude/sandbox/off'];

  const inherited = model.harnessBuiltinModeHelpForImplementation(off, '', 'claude');
  assert.match(inherited, /comes from the resolved defaults at launch/);
  assert.match(inherited, /effect is not known yet/);
  assert.doesNotMatch(inherited, /runs unconfined|rules as OS mounts/);
  assert.equal(
    model.harnessBuiltinModeHelpForImplementation(off, 'harness-builtin', 'claude'),
    off,
    'the harness-builtin branch keeps the real mode-help fixture, including its unconfined warning',
  );
  assert.match(
    model.harnessBuiltinModeHelpForImplementation(off, 'tclaude-layer', 'claude'),
    /filesystem rules as OS mounts/,
  );
  assert.match(
    model.harnessBuiltinModeHelpForImplementation(off, 'tclaude-layer', 'codex'),
    /harness's own sandbox is off by design/,
  );
  assert.equal(
    model.harnessBuiltinModeHelpForImplementation(
      modeHelp['opencode/sandbox/tclaude-layer'], 'tclaude-layer', 'opencode',
    ),
    modeHelp['opencode/sandbox/tclaude-layer'],
    'OpenCode keeps its dedicated mode-help branch because its soft rules stay on',
  );
  assert.equal(
    model.harnessBuiltinModeHelpForImplementation(
      modeHelp['opencode/sandbox/tclaude-layer'], '', 'opencode',
    ),
    modeHelp['opencode/sandbox/tclaude-layer'],
    'an inherited OpenCode implementation never shadows its dedicated mode help',
  );
});

test('sandbox-implementation view gates on the harness, discloses on the host', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');

  // The HARNESS half decides whether there is a choice to render at all.
  const claude = model.spawnCapabilityView({ harness: 'claude' }, { harnesses, sandboxImpl });
  assert.equal(claude.showSandboxImpl, true);
  assert.equal(claude.showHarnessBuiltinMode, false,
    'an unresolved default does not expose an independently misleading native mode');
  assert.equal(
    model.spawnCapabilityView(
      { harness: 'claude' }, { harnesses, sandboxImpl }, 'harness-builtin',
    ).showHarnessBuiltinMode,
    true,
    'a daemon-resolved Claude built-in default exposes the native mode',
  );
  assert.equal(claude.sandboxImplDefault, 'harness-builtin');
  assert.deepEqual(
    claude.sandboxImplOptions.map((o) => o.value),
    ['harness-builtin', 'tclaude-layer', 'off'],
  );

  // Read from the capability flag, not the harness NAME — so a later workstream
  // that teaches the layer a new topology needs no dashboard edit.
  const opencode = model.spawnCapabilityView({ harness: 'opencode' }, { harnesses, sandboxImpl });
  assert.equal(opencode.showSandboxImpl, true);
  assert.equal(opencode.sandboxImplHostAvailable, true);
  assert.equal(opencode.sandboxImplCanBuiltin, false);
  assert.deepEqual(
    opencode.sandboxImplOptions.map((o) => o.value),
    ['tclaude-layer', 'off'],
    'OpenCode must never offer a harness-builtin OS sandbox that does not exist',
  );
  // A blank row for OpenCode resolves to harness-builtin server-side, which is
  // exactly the option OpenCode does not offer. Naming it would advertise a
  // sandbox this harness cannot run, so the mapper declines to name anything and
  // the row falls back to an unnamed resolved default.
  assert.equal(
    model.sandboxImplResolvedLabel(opencode.sandboxImplOptions, 'harness-builtin'), '',
    'an answer with no matching option must not be named',
  );
  const opencodeDefaultHint = model.sandboxImplHintFor(
    { harness: 'opencode', sandboxImpl: '' }, opencode,
  );
  assert.match(opencodeDefaultHint.text, /No built-in OS sandbox/);
  assert.match(opencodeDefaultHint.text, /command filter, not confinement/);
  assert.equal(opencode.showHarnessBuiltinMode, false,
    'OpenCode owns no built-in OS sandbox mode to reveal');
  assert.equal(
    model.spawnCapabilityView(
      { harness: 'opencode' }, { harnesses, sandboxImpl }, 'harness-builtin',
    ).showHarnessBuiltinMode,
    false,
    'an invalid resolved answer never gives OpenCode a built-in mode control',
  );
  assert.equal(
    model.spawnCapabilityView(
      { harness: 'opencode', sandboxImpl: 'harness-builtin' },
      { harnesses, sandboxImpl },
    ).showHarnessBuiltinMode,
    false,
    'a preserved invalid explicit selection never gives OpenCode a built-in mode control',
  );

  const builtin = model.spawnCapabilityView(
    { harness: 'codex', sandboxImpl: 'harness-builtin' }, { harnesses, sandboxImpl },
  );
  assert.equal(builtin.showHarnessBuiltinMode, true);
  assert.equal(
    model.spawnCapabilityView(
      { harness: 'codex' }, { harnesses, sandboxImpl }, 'harness-builtin',
    ).showHarnessBuiltinMode,
    true,
    'a daemon-resolved Codex built-in default exposes the native mode',
  );
  assert.equal(
    model.spawnCapabilityView(
      { harness: 'codex', sandboxImpl: 'off' },
      { harnesses, sandboxImpl },
      'harness-builtin',
    ).showHarnessBuiltinMode,
    false,
    'an explicit implementation overrides an older or inherited resolved answer',
  );
  assert.equal(
    model.harnessBuiltinModeControlLabel(builtin.harness),
    'Codex sandbox mode',
  );
  assert.deepEqual(
    model.harnessBuiltinModeOptionsForImplementation({
      modes: ['tclaude-agent', 'workspace-write', 'read-only', 'danger-full-access'],
    }, 'codex').modes,
    ['tclaude-agent', 'workspace-write', 'read-only'],
  );
  assert.deepEqual(
    model.harnessBuiltinModeOptionsForImplementation({
      modes: ['tclaude-agent', 'workspace-write', 'read-only', 'danger-full-access'],
    }, 'codex', 'danger-full-access').modes,
    ['tclaude-agent', 'workspace-write', 'read-only', 'danger-full-access'],
    'a legacy built-in + native-off pair remains represented until changed',
  );
});

test('the harness-owned option is named after the actual harness', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');

  // "Harness built-in" reads as if tclaude were the harness. The option must
  // name the one the operator picked.
  const claude = model.spawnCapabilityView({ harness: 'claude' }, { harnesses, sandboxImpl });
  const builtin = claude.sandboxImplOptions.find((o) => o.value === 'harness-builtin');
  assert.equal(builtin.label, 'Claude Code built-in');
  assert.equal(builtin.descr, 'Current behavior: Claude Code owns containment.');
  // Options without the placeholder are passed through untouched.
  assert.equal(
    claude.sandboxImplOptions.find((o) => o.value === 'tclaude-layer').label,
    'tclaude’s built-in sandbox',
  );

  const oc = model.spawnCapabilityView({ harness: 'opencode' }, { harnesses, sandboxImpl });
  assert.equal(oc.sandboxImplOptions.find((o) => o.value === 'harness-builtin'), undefined);

  // Defensive only: the rows are gated on a selected harness, but a missing
  // name must still produce a readable, capitalized label.
  const orphan = model.sandboxImplOptionsFor(sandboxImpl.options, '');
  assert.equal(orphan[0].label, 'The harness built-in');
  assert.equal(orphan[0].descr, 'Current behavior: the harness owns containment.');

  const codex = model.spawnCapabilityView({ harness: 'codex' }, { harnesses, sandboxImpl });
  const codexBuiltin = codex.sandboxImplOptions.find((o) => o.value === 'harness-builtin');
  // A selector option names the implementation and nothing else. The
  // filtered-network caveat is real, but it has exactly one home now — the
  // row's disclosure — so the option carries the catalog's own description
  // rather than a second copy nothing renders.
  assert.equal(codexBuiltin.label, 'Codex CLI built-in');
  assert.equal(codexBuiltin.descr, 'Current behavior: Codex CLI owns containment.');
});

test('sandbox-implementation hint stays silent for the default and warns honestly', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');
  const context = { harnesses, sandboxImpl };
  const view = model.spawnCapabilityView({ harness: 'claude' }, context);

  // An untouched row and an explicit harness-builtin both say nothing: a hint
  // on the legacy path would be noise on every spawn.
  assert.equal(model.sandboxImplHintFor({ sandboxImpl: '' }, view), null);
  assert.equal(model.sandboxImplHintFor({ sandboxImpl: 'harness-builtin' }, view), null);

  const codexView = model.spawnCapabilityView(
    { harness: 'codex' }, { harnesses, sandboxImpl },
  );
  // The resolved default is named with the SAME label its concrete option
  // carries, so the operator can see it is one of the choices below and not a
  // fourth thing.
  assert.equal(
    model.sandboxImplResolvedLabel(codexView.sandboxImplOptions, 'harness-builtin'),
    'Codex CLI built-in',
  );
  assert.equal(model.sandboxImplResolvedLabel(codexView.sandboxImplOptions, ''), '',
    'an unresolved answer names nothing rather than guessing');
  assert.equal(model.sandboxImplHintFor({ sandboxImpl: '' }, codexView), null,
    'with no answer from the daemon the chain is still in control, so claim nothing');
  assert.equal(
    model.sandboxImplHintFor({ sandboxImpl: '' }, codexView, 'tclaude-layer'), null,
    'a blank row resolving to the tclaude layer is not the Codex built-in caveat',
  );
  // Once the daemon HAS answered, a blank row is not unresolved any more — it
  // names Codex's built-in sandbox, so it must also carry that sandbox's
  // caveat. The caveat is disclosure copy now: it answers through
  // sandboxImplCaveatFor, which the row's [!] reads, and never as a paragraph
  // the hint prints under the control.
  assert.equal(model.sandboxImplHintFor({ sandboxImpl: '' }, codexView, 'harness-builtin'), null,
    'the resolved Codex answer states itself through the disclosure, not the hint line');
  assert.match(
    model.sandboxImplCaveatFor({ sandboxImpl: '' }, codexView, 'harness-builtin'),
    /no filtered network sandbox yet/,
    'the commonest Codex spawn — the row untouched — still discloses the gap',
  );
  assert.equal(model.sandboxImplCaveatFor({ sandboxImpl: '' }, codexView), '',
    'an unresolved blank row claims nothing, exactly as the hint does');
  assert.equal(model.sandboxImplCaveatFor({ sandboxImpl: 'tclaude-layer' }, codexView), '',
    'the caveat belongs to the built-in implementation, not to the Codex harness');
  assert.equal(model.sandboxImplCaveatFor({ sandboxImpl: 'harness-builtin' }, view), '',
    'no other harness carries it');
  // A descriptor saying Codex has no built-in OS sandbox at all makes
  // sandboxImplHintFor's "no built-in OS sandbox" branch fire. The caveat must
  // stand down there rather than assert, beside it, that the built-in
  // filesystem sandbox remains available.
  assert.equal(
    model.sandboxImplCaveatFor(
      { sandboxImpl: 'harness-builtin' },
      { ...codexView, sandboxImplCanBuiltin: false },
    ),
    '',
    'the caveat never contradicts the hint that the built-in sandbox does not exist',
  );

  // A legacy native-off pairing is a more specific statement about the same
  // blank row, so it outranks the caveat above rather than competing with it.
  const legacyOff = model.sandboxImplHintFor({
    sandboxImpl: '', harness: 'codex', sandbox: 'danger-full-access',
  }, codexView);
  assert.equal(legacyOff.warn, true);
  assert.match(legacyOff.text, /Legacy Codex CLI sandbox mode Off is preserved/);
  assert.match(legacyOff.text, /Choose Off above to disable every OS sandbox/);
  assert.match(
    model.sandboxImplHintFor({
      sandboxImpl: '', harness: 'codex', sandbox: 'danger-full-access',
    }, codexView, 'harness-builtin').text,
    /Legacy Codex CLI sandbox mode Off is preserved/,
    'a resolved built-in answer does not displace the more specific legacy-off notice',
  );
  const legacyBuiltinOff = model.sandboxImplHintFor({
    sandboxImpl: 'harness-builtin', harness: 'codex', sandbox: 'danger-full-access',
  }, codexView);
  assert.equal(legacyBuiltinOff.warn, true);
  assert.match(legacyBuiltinOff.text, /built-in \+ native Off is preserved/);
  assert.equal(model.sandboxImplHintFor({ sandboxImpl: 'harness-builtin' }, codexView), null);
  const codexCaveat = model.sandboxImplCaveatFor({ sandboxImpl: 'harness-builtin' }, codexView);
  assert.match(codexCaveat, /built-in filesystem sandbox remains available/);
  assert.match(codexCaveat, /no filtered network sandbox yet/);
  assert.match(codexCaveat, /upstream proxy is experimental and off by default/);
  assert.match(codexCaveat, /tclaude’s sandbox filtering on Linux/);
  assert.match(codexCaveat, /network open \(Allow all\)/);

  const off = model.sandboxImplHintFor({ sandboxImpl: 'off' }, codexView);
  assert.equal(off.warn, true);
  assert.equal(off.text, 'Sandbox OFF. The agent runs without OS-level confinement.');

  const openCodeView = model.spawnCapabilityView(
    { harness: 'opencode' }, { harnesses, sandboxImpl },
  );
  const inheritedOpenCode = model.sandboxImplHintFor({ sandboxImpl: '' }, openCodeView);
  assert.equal(inheritedOpenCode.warn, true);
  assert.equal(
    inheritedOpenCode.text,
    'No built-in OS sandbox; access-control is a command filter, not confinement.',
  );
  const pinnedOpenCode = model.sandboxImplHintFor(
    { sandboxImpl: 'harness-builtin' }, openCodeView,
  );
  assert.match(pinnedOpenCode.text, /harness-builtin is invalid for OpenCode/);
  assert.match(pinnedOpenCode.text, /use tclaude’s built-in sandbox or spawn with the sandbox off/);

  // Selecting the layer on a capable host explains what it DOES — never what it
  // guarantees (epic requirement 12).
  const ok = model.sandboxImplHintFor({ sandboxImpl: 'tclaude-layer' }, view);
  assert.equal(ok.warn, false);
  assert.doesNotMatch(ok.text, /experimental/i);

  // OpenCode has a row backed by the relay-free server capability.
  const oc = model.spawnCapabilityView({ harness: 'opencode' }, context);
  assert.equal(model.sandboxImplHintFor({ sandboxImpl: 'tclaude-layer' }, oc).warn, false);
});

// Both the spawn dialog and the profile editor render this component, so one
// test covers the surfacing for both.
test('the rendered hint keeps its text and warning styling', async (t) => {
  const harness = await createPreactHarness(t);
  const { SandboxImplHint } = await harness.importDashboardModule('js/sandbox-impl-hint.js');
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');
  const view = model.spawnCapabilityView({ harness: 'claude' }, { harnesses, sandboxImpl });
  const hint = model.sandboxImplHintFor({ sandboxImpl: 'off' }, view);

  const rendered = await harness.mount(
    harness.html`<${SandboxImplHint} hint=${hint} id="hint" />`,
  );
  const node = rendered.container.querySelector('#hint');
  assert.ok(node.classList.contains('warn'), 'a warning hint keeps its warn styling');
  assert.equal(node.textContent, hint.text);

  const absent = await harness.mount(harness.html`<${SandboxImplHint} hint=${null} />`);
  assert.equal(absent.container.textContent, '');
});

test('an unavailable host warns with the concrete reason and the real consequence', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');
  const context = {
    harnesses,
    sandboxImpl: {
      ...sandboxImpl,
      host_available: false,
      host_unavailable_reason: 'tclaude-layer requires Linux and bubblewrap',
    },
  };
  const view = model.spawnCapabilityView({ harness: 'claude' }, context);

  // Still selectable — the row is rendered and the option list is intact.
  assert.equal(view.showSandboxImpl, true);
  assert.equal(view.sandboxImplHostAvailable, false);
  assert.equal(view.sandboxImplOptions.length, 3);

  const hint = model.sandboxImplHintFor({ sandboxImpl: 'tclaude-layer' }, view);
  assert.equal(hint.warn, true);
  assert.match(hint.text, /requires Linux and bubblewrap/, 'names the concrete missing capability');
  assert.match(hint.text, /refuse the launch, not fall back/, 'states the real consequence');
});

test('server topology does not inherit an interactive-only pidfd refusal', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');
  const context = {
    harnesses,
    sandboxImpl: {
      ...sandboxImpl,
      host_available: false,
      host_unavailable_reason: 'pidfd unavailable',
      server_host_available: true,
    },
  };

  const interactive = model.spawnCapabilityView({ harness: 'claude' }, context);
  assert.equal(interactive.sandboxImplHostAvailable, false);
  assert.match(
    model.sandboxImplHintFor({ sandboxImpl: 'tclaude-layer' }, interactive).text,
    /pidfd unavailable/,
  );

  const server = model.spawnCapabilityView({ harness: 'opencode' }, context);
  assert.equal(server.sandboxImplHostAvailable, true);
  assert.equal(model.sandboxImplHintFor({ sandboxImpl: 'tclaude-layer' }, server).warn, false);
});

test('the spawn request omits an untouched row and sends an explicit one', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');
  const context = { harnesses, sandboxImpl, groups: [{ name: 'crew' }] };
  const base = { group: 'crew', harness: 'claude', name: 'w', cwd: '/repo', wtRepo: '/repo' };

  // Default-off on the wire: an untouched row sends no key at all, so the
  // daemon's profile tier stack still speaks and nothing is pinned.
  const plain = model.buildSpawnRequest({ ...base, sandboxImpl: '' }, context, null);
  assert.equal('sandbox_implementation' in plain.body, false);

  // An explicit harness-builtin IS sent: pinning the legacy layer against a
  // group default that would have flipped it is a real intent, not a no-op.
  const pinned = model.buildSpawnRequest({ ...base, sandboxImpl: 'harness-builtin' }, context, null);
  assert.equal(pinned.body.sandbox_implementation, 'harness-builtin');

  const layered = model.buildSpawnRequest({ ...base, sandboxImpl: 'tclaude-layer' }, context, null);
  assert.equal(layered.body.sandbox_implementation, 'tclaude-layer');
  const off = model.buildSpawnRequest({ ...base, sandboxImpl: 'off' }, context, null);
  assert.equal(off.body.sandbox_implementation, 'off');
  assert.equal('omit_sandbox_profiles' in off.body, false,
    'the daemon leaves the profiles out under off; only a picked "none" is a choice');

  // resource-only must NOT omit the profile tiers, and must answer BEFORE the
  // codex/danger-full clause. Its resolved harness mode IS danger-full-access
  // on Codex, so a draft carrying that mode would otherwise send
  // omit_sandbox_profiles — and the daemon honours that flag independently of
  // its own short-circuit, discarding the resource_limits this implementation
  // exists to apply while the launch still succeeds.
  const resourceOnly = model.buildSpawnRequest(
    { ...base, sandboxImpl: 'resource-only' }, context, null,
  );
  assert.equal(resourceOnly.body.sandbox_implementation, 'resource-only');
  assert.notEqual(resourceOnly.body.omit_sandbox_profiles, true,
    'the limits travel in the profile chain, so the chain must keep resolving');
  const resourceOnlyCodex = model.buildSpawnRequest(
    { ...base, harness: 'codex', sandbox: 'danger-full-access', sandboxImpl: 'resource-only' },
    context, null,
  );
  assert.notEqual(resourceOnlyCodex.body.omit_sandbox_profiles, true,
    'a Codex draft holding danger-full-access must not drop the limits');

  // The same must hold when resource-only arrives from the PROFILE CHAIN rather
  // than the dialog. The daemon resolves the chain into body.SandboxImplementation
  // before reaching its own gate, so a blank dialog backed by a resource-only
  // group/global profile is resource-only server-side. A client that judged
  // draft.sandboxImpl alone would send omit_sandbox_profiles here, and the
  // daemon honours that flag unconditionally — dropping the limits on a launch
  // that still succeeds.
  const resolvedResourceOnly = model.spawnCapabilityView(
    { ...base, harness: 'codex', sandbox: 'danger-full-access', sandboxImpl: '' },
    context, 'resource-only',
  );
  assert.equal(resolvedResourceOnly.sandboxProfilesDisabled, false,
    'a profile-resolved resource-only must keep the profile tiers, exactly as an '
    + 'explicitly selected one does');

  // tclaude's sandbox enforces the profiles whatever Codex's own mode is,
  // chosen in the dialog or resolved from a profile.
  for (const [sandboxImpl, resolved] of [['tclaude-layer', ''], ['', 'tclaude-layer']]) {
    assert.equal(model.spawnCapabilityView(
      { ...base, harness: 'codex', sandbox: 'danger-full-access', sandboxImpl }, context, resolved,
    ).sandboxProfilesDisabled, false, "tclaude's sandbox keeps the profile tiers");
    const { body } = model.buildSpawnRequest({ ...base, harness: 'codex', sandbox: 'danger-full-access',
      sandboxImpl, sandboxProfile: 'strict' }, context, null, [], null, resolved);
    assert.equal(body.sandbox_profile, 'strict', 'the picked profile is sent');
    assert.equal('omit_sandbox_profiles' in body, false);
  }
  const unknown = model.buildSpawnRequest({ ...base, harness: 'codex', sandbox: 'danger-full-access',
    sandboxImpl: '', sandboxProfile: 'strict' }, context, null);
  assert.equal(unknown.body.sandbox_profile, 'strict', 'the daemon decides while the sandbox is not known here');

  // OpenCode supports the layer through its managed server topology.
  const oc = model.buildSpawnRequest(
    { ...base, harness: 'opencode', sandboxImpl: 'tclaude-layer' }, context, null,
  );
  assert.equal(oc.body.sandbox_implementation, 'tclaude-layer');

  // The browser never erases an incapable selection: the server is the refusal
  // authority and the inline warning tells the operator what apply will do.
  const unsupported = model.buildSpawnRequest(
    { ...base, harness: 'unsupported', sandboxImpl: 'tclaude-layer' }, context, null,
  );
  assert.equal(unsupported.body.sandbox_implementation, 'tclaude-layer');
});

test('the unenforced-network override is wire-sparse and fresh-dialog only', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');
  const context = { harnesses, sandboxImpl, groups: [{ name: 'crew' }] };
  const draft = model.createSpawnDraft({
    groups: context.groups,
    harnesses,
    groupName: 'crew',
  });
  const base = { ...draft, name: 'w', cwd: '/repo', wtRepo: '/repo' };

  assert.equal(draft.allowUnenforcedSandbox, false);
  const plain = model.buildSpawnRequest(base, context, null);
  assert.equal('allow_unenforced_sandbox' in plain.body, false,
    'an untouched dialog sends no override');

  const allowed = model.buildSpawnRequest(
    { ...base, allowUnenforcedSandbox: true }, context, null,
  );
  assert.equal(allowed.body.allow_unenforced_sandbox, true);

  const seed = model.spawnProfileSeed(
    { ...base, allowUnenforcedSandbox: true }, context,
  );
  assert.equal('allow_unenforced_sandbox' in seed, false,
    'the one-launch authorization is never persisted into a profile');

  const switched = model.selectSpawnHarness(
    { ...base, allowUnenforcedSandbox: true }, 'codex', context,
  );
  assert.equal(switched.allowUnenforcedSandbox, false,
    'a harness switch requires a fresh explicit authorization');
});

test('switching to an incapable harness preserves the selection and keeps its warning visible', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');
  const context = { harnesses, sandboxImpl, groups: [{ name: 'crew' }] };

  const switched = model.selectSpawnHarness(
    { group: 'crew', harness: 'claude', sandboxImpl: 'harness-builtin' }, 'opencode', context,
  );
  assert.equal(switched.sandboxImpl, 'harness-builtin');
  const view = model.spawnCapabilityView(switched, context);
  assert.equal(view.showSandboxImpl, true);
  assert.equal(model.sandboxImplHintFor(switched, view).warn, true);
  assert.equal(model.sandboxImplClearedNoticeFor(switched), null);
});

test('a harness switch with nothing selected raises no notice', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/agent-spawn-model.js');
  const context = { harnesses, sandboxImpl, groups: [{ name: 'crew' }] };

  // Nothing was lost, so there is nothing to disclose — the notice must not
  // become background noise on every harness change.
  const after = model.selectSpawnHarness(
    { group: 'crew', harness: 'claude', sandboxImpl: '' }, 'unsupported', context,
  );
  assert.equal(model.sandboxImplClearedNoticeFor(after), null);
});
