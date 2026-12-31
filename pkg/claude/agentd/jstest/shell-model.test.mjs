import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

test('shell models preserve usage layouts, badge urgency, footer, and activity deduplication', async (t) => {
  const harness = await createPreactHarness(t);
  const { usageView, messagesBadgeView, footerMetaView, authoredOpenPRsView, globalActivityView } =
    await harness.importDashboardModule('js/shell-model.js');

  assert.equal(usageView(null).text, 'usage: n/a');
  const claude = usageView({
    available: true,
    five_hour: { pct: 17, remaining: '2h' },
    seven_day: { pct: 80, remaining: '5d' },
    total_cost_usd: 0.42,
    today_cost_usd: 0.12,
    api_costs: [{ provider: 'anthropic', total_cost_usd: 0.42, today_cost_usd: 0.12 }],
  });
  assert.equal(claude.multiline, true);
  assert.deepEqual(claude.lines.map((line) => line.label), ['Claude:', 'Anthropic API:']);
  assert.deepEqual(claude.lines[0].tokens.map((token) => token.key), ['claude-5h', 'claude-7d']);
  assert.equal(claude.lines[1].tokens[0].key, 'api-cost-anthropic');
  assert.equal(claude.lines[0].tokens[0].filled, 1);
  assert.equal(claude.lines[0].tokens[1].color, '#f85149');

  const mixed = usageView({
    available: true,
    five_hour: { pct: 1 }, seven_day: { pct: 2 },
    codex: { available: true, seven_day: { pct: 33, remaining: '4d' } },
  });
  assert.equal(mixed.multiline, true);
  assert.deepEqual(mixed.lines.map((line) => line.label), ['Claude:', 'Codex:']);
  assert.equal(mixed.lines[1].tokens[0].hidden, true, 'missing Codex 5h retains its geometry');

  const copilot = usageView({
    copilot: { available: true, monthly: { pct: 58.2, remaining: '18d' } },
  });
  assert.deepEqual(copilot.lines.map((line) => line.label), ['Copilot:']);
  assert.equal(copilot.lines[0].tokens[0].label, '', 'monthly word stays hidden so bars align');
  assert.equal(copilot.lines[0].tokens[0].pct, 58);

  const switchable = usageView({
    available: true, five_hour: { pct: 12 }, seven_day: { pct: 34 },
    what_if_enabled: true,
    what_if_costs: [{ provider: 'anthropic', total_cost_usd: 8, today_cost_usd: 2 }],
  }, { claude: 'cost' });
  assert.deepEqual(switchable.lines[0].modes, ['usage', 'cost']);
  assert.equal(switchable.lines[0].tokens[0].key, 'claude-whatif');
  assert.equal(switchable.lines[0].whatIf, true, 'the cost mode flags the line with the WHAT-IF marker');
  assert.equal(switchable.lines[0].tokens[0].mtd, '$8.00');
  assert.equal('estimate' in switchable.lines[0].tokens[0], false,
    'the selector owns the WHAT-IF approximation label, not each value');

  const copilotUnits = usageView({
    copilot: { available: true, monthly: { pct: 58.2, used_units: 174.6, limit_units: 300 } },
    what_if_enabled: true,
    what_if_costs: [{ provider: 'github', total_cost_usd: 1.75, today_cost_usd: 0.25 }],
  }, { copilot: 'units' });
  assert.deepEqual(copilotUnits.lines[0].modes, ['usage', 'cost', 'units']);
  assert.equal(copilotUnits.lines[0].tokens[0].kind, 'units');
  assert.equal(copilotUnits.lines[0].tokens[0].used, 174.6);
  assert.equal(copilotUnits.lines[0].whatIf, false, 'units are not an estimate');
  const copilotCost = usageView({
    copilot: { available: true, monthly: { pct: 58.2, used_units: 174.6, limit_units: 300 } },
    what_if_enabled: true,
    what_if_costs: [{ provider: 'github', total_cost_usd: 1.75 }],
  }, { copilot: 'cost' });
  // In dollars, Copilot reads the account's own spend, AIC / 100, which
  // counts usage made outside tclaude, and keeps the share of its allowance.
  assert.deepEqual(copilotCost.lines[0].tokens.map((token) => token.key), ['copilot-monthly', 'copilot-monthly-usd']);
  assert.equal(copilotCost.lines[0].tokens[0].pct, 58);
  assert.equal(copilotCost.lines[0].tokens[1].mtd, '$1.75');
  assert.equal(copilotCost.lines[0].whatIf, false, 'the account figure is not an estimate');
  const noAccountUnits = usageView({
    copilot: { available: true, monthly: { pct: 58.2 } },
    what_if_enabled: true,
    what_if_costs: [{ provider: 'github', total_cost_usd: 1.75 }],
  }, { copilot: 'cost' });
  assert.equal(noAccountUnits.lines[0].tokens[0].key, 'copilot-whatif', 'no AIC figures: the what-if estimate');
  assert.equal(noAccountUnits.lines[0].whatIf, true);
  const dollarsWithoutWhatIf = usageView({
    copilot: { available: true, monthly: { pct: 10, used_units: 30, limit_units: 300 } },
  }, { copilot: 'cost' });
  assert.deepEqual(dollarsWithoutWhatIf.lines[0].modes, ['usage', 'cost', 'units'], 'dollars need no what-if pricing');
  assert.equal(dollarsWithoutWhatIf.lines[0].tokens[1].mtd, '$0.30');
  const zeroCost = usageView({
    available: true, five_hour: { pct: 0 }, seven_day: { pct: 0 }, what_if_enabled: true,
  }, { claude: 'cost' });
  assert.equal(zeroCost.lines[0].tokens[0].mtd, '$0.00', 'WHAT-IF mode remains available before spend accrues');

  assert.deepEqual(messagesBadgeView({ messages_unread: 98, access_requests_pending: 3 }),
    { text: '99+', hidden: false, blink: true });
  assert.deepEqual(
    footerMetaView({ version: 'v1', popup_base: 'http://x', generated_at: 'now', auth_session: { minted_at: 'then' } }),
    { version: 'v1', generatedAt: 'now' },
    'footer excludes the dashboard URL and auth session metadata',
  );
  const prs = {
    available: true, total: 5, updated_at: 'now', search_url: 'https://github.com/pulls?q=x',
    items: [
      { number: 1, url: 'https://github.com/acme/app/pull/1', agent_id: 'agt_1', checks: { total: 2, failed: 1, pending: 1, state: 'failing' } },
      { number: 2, url: 'https://github.com/acme/app/pull/2', checks: { total: 2, pending: 2, state: 'pending' } },
      { number: 3, url: 'https://github.com/acme/app/pull/3', checks: { total: 2, passed: 2, state: 'passing' } },
      { number: 4, url: 'https://github.com/acme/app/pull/4' },
      { number: 5, url: 'https://github.com/acme/app/pull/5', draft: true, checks: { total: 0, state: 'none' } },
      // A GitLab merge request on a self-hosted port survives the URL filter.
      { number: 6, url: 'https://gitlab.example.test:8929/acme/sub/app/-/merge_requests/6', checks: { total: 1, failed: 1, state: 'failing' } },
      // Anything else does not.
      { number: 7, url: 'https://example.com/review/7', checks: { total: 1, failed: 1, state: 'failing' } },
    ],
  };
  assert.deepEqual(
    authoredOpenPRsView({ authored_open_prs: prs }, 'attention').items.map((pr) => pr.number),
    [1, 3, 4, 6],
    'failed, completed, and no-CI PRs need attention; clean CI still running and drafts do not',
  );
  assert.deepEqual(
    authoredOpenPRsView({ authored_open_prs: prs }, 'attention', true).items.map((pr) => pr.number),
    [1, 3, 4, 5, 6],
    'the explicit opt-in adds otherwise-attention-worthy drafts to the queue',
  );
  assert.deepEqual(authoredOpenPRsView({ authored_open_prs: prs }, 'unattached').items.map((pr) => pr.number), [2, 3, 4, 5, 6]);
  assert.equal(authoredOpenPRsView({ authored_open_prs: prs }).attention, 4);
  assert.equal(authoredOpenPRsView({ authored_open_prs: prs }).hasDrafts, true);
  assert.equal(authoredOpenPRsView({ authored_open_prs: { ...prs, search_url: 'javascript:alert(1)' } }).searchURL, '');
  const localPR = {
    number: 8, url: 'https://github.com/acme/app/pull/8', local: true, agent_id: 'agt_2',
  };
  const withLocal = { ...prs, total: 8, items: [...prs.items, localPR] };
  assert.equal(authoredOpenPRsView({ authored_open_prs: withLocal }).items.at(-1), localPR,
    'a locally unioned row passes the normal open-PR URL filter');
  assert.deepEqual(
    authoredOpenPRsView({ authored_open_prs: withLocal }, 'unattached').items.map((pr) => pr.number),
    [2, 3, 4, 5, 6],
    'an associated local row does not inflate the unattached count',
  );
  // The fused Groups view's peers: their agents' PRs count as attached.
  const peers = [
    { name: 'brain', snapshot: { groups: [{ members: [
      { agent_id: 'agt_p', title: 'paste-files', branch_pr_url: 'https://github.com/ACME/app/pull/2/files' },
      { agent_id: 'agt_q', title: 'other', presented_prs: [{ url: 'https://github.com/acme/app/pull/3' }] },
      { agent_id: 'agt_r', title: 'thief', branch_pr_url: 'https://github.com/acme/app/pull/1' },
    ] }] } },
    { name: 'restricted', snapshot: { groups: [{ members: [{ agent_id: 'agt_s', title: 'no links' }] }] } },
  ];
  const fused = authoredOpenPRsView({ authored_open_prs: prs }, 'all', false, peers);
  assert.deepEqual(fused.items.map((pr) => [pr.number, pr.agent_id || '', pr.agent_title || '']), [
    [1, 'agt_1', ''], [2, 'agt_p', 'paste-files@brain'], [3, 'agt_q', 'other@brain'], [4, '', ''], [5, '', ''],
    [6, '', ''],
  ], 'a peer agent fills in only PRs the page daemon left unattached');
  assert.equal(fused.unattached, 3);
  assert.equal(prs.items[1].agent_id, undefined, 'the snapshot rows are not mutated');

  // Recently closed PRs live in their own filter: they must not reach the open
  // list, the open count, or the attention/unattached tallies.
  const withRecent = {
    ...prs,
    always_show: true,
    recent_window_days: 3,
    recent_search_url: 'https://github.com/pulls?q=closed',
    recent: [
      { number: 9, url: 'https://github.com/acme/app/pull/9', state: 'merged', closed_at: '2026-08-12T10:00:00Z' },
      { number: 8, url: 'not-a-pr-url', state: 'closed', closed_at: '2026-08-11T10:00:00Z' },
    ],
  };
  const openView = authoredOpenPRsView({ authored_open_prs: withRecent });
  assert.deepEqual(openView.items.map((pr) => pr.number), [1, 2, 3, 4, 5, 6]);
  assert.equal(openView.recentCount, 1, 'a malformed recent URL is dropped');
  assert.equal(openView.attention, 4, 'recent PRs never inflate the open tallies');
  assert.equal(openView.alwaysShow, true);
  const recentView = authoredOpenPRsView({ authored_open_prs: withRecent }, 'recent');
  assert.deepEqual(recentView.items.map((pr) => pr.number), [9]);
  assert.equal(recentView.showingRecent, true);
  assert.equal(recentView.searchURL, 'https://github.com/pulls?q=closed');
  assert.equal(recentView.total, 5, 'the trigger count stays the OPEN count');
  assert.equal(recentView.truncated, false);
  assert.equal(
    authoredOpenPRsView({ authored_open_prs: { ...withRecent, truncated: true, recent_truncated: true } }, 'recent').truncated,
    true, 'a capped recent page is disclosed, not presented as complete');
  assert.equal(
    authoredOpenPRsView({ authored_open_prs: { ...withRecent, recent_truncated: true } }).truncated,
    false, 'the open list keeps its own truncation flag');
  // Window 0 disables the filter; a stale "recent" selection falls back to open.
  const off = authoredOpenPRsView({ authored_open_prs: { ...withRecent, recent_window_days: 0 } }, 'recent');
  assert.equal(off.showingRecent, false);
  assert.equal(off.recentCount, 0);
  assert.deepEqual(off.items.map((pr) => pr.number), [1, 2, 3, 4, 5, 6]);

  const member = { conv_id: 'same', online: true, state: { status: 'working' } };
  const activity = globalActivityView({
    groups: [{ name: 'alpha', members: [member] }, { name: 'beta', members: [member] }],
    ungrouped: [],
    activity_bots: { regular: 'emoji', slop: 'off', wizard: 'emoji' },
  });
  assert.match(activity.title, /1 working/);
  assert.doesNotMatch(activity.title, /2 working/);
  assert.deepEqual(activity.modes.map((mode) => mode.key), ['regular', 'wizard']);
  assert.equal(activity.modes[0].className, 'ga-regular');
  assert.equal(activity.modes[0].bots[0].key, 'working');
  assert.equal(activity.details.total, 1);
  assert.equal(activity.details.groups[0].name, 'alpha');
  assert.equal(activity.details.groups[0].states[0].members[0].name, 'same');
});

test('usage model trims only placeholder columns that no source occupies', async (t) => {
  const harness = await createPreactHarness(t);
  const { usageView } = await harness.importDashboardModule('js/shell-model.js');
  const window = (pct = 10) => ({ pct, remaining: '1h' });
  const codex = (windows) => ({ codex: { available: true, ...windows } });
  const cost = { total_cost_usd: 1, api_costs: [{ provider: 'openai', total_cost_usd: 1 }] };

  const cases = [
    {
      name: 'weekly-only Codex is compact on its own',
      usage: codex({ seven_day: window() }),
      want: { codex: ['codex-7d'] },
    },
    {
      name: '5h-only Codex is compact on its own',
      usage: codex({ five_hour: window() }),
      want: { codex: ['codex-5h'] },
    },
    {
      name: 'both Codex windows remain visible',
      usage: codex({ five_hour: window(), seven_day: window() }),
      want: { codex: ['codex-5h', 'codex-7d'] },
    },
    {
      name: 'Claude 5h keeps the missing Codex 5h alignment slot',
      usage: {
        available: true, five_hour: window(), seven_day: window(),
        ...codex({ seven_day: window() }),
      },
      want: { claude: ['claude-5h', 'claude-7d'], codex: ['(codex-5h)', 'codex-7d'] },
    },
    {
      name: 'API cost does not impersonate the 5h quota column',
      usage: { ...codex({ seven_day: window() }), ...cost },
      want: { codex: ['codex-7d'], 'cost-openai': ['api-cost-openai'] },
    },
    {
      name: 'Copilot monthly usage does not impersonate the 5h quota column',
      usage: {
        ...codex({ seven_day: window() }),
        copilot: { available: true, monthly: window() },
      },
      want: { codex: ['codex-7d'], copilot: ['copilot-monthly'] },
    },
    {
      name: 'Claude still preserves quota alignment when API cost is also present',
      usage: {
        available: true, five_hour: window(), seven_day: window(),
        ...codex({ seven_day: window() }),
        ...cost,
      },
      want: {
        claude: ['claude-5h', 'claude-7d'],
        codex: ['(codex-5h)', 'codex-7d'],
        'cost-openai': ['api-cost-openai'],
      },
    },
    {
      name: 'a zero cost row does not reserve a column',
      usage: {
        ...codex({ seven_day: window() }),
        total_cost_usd: 0,
        api_costs: [{ provider: 'openai', total_cost_usd: 0 }],
      },
      want: { codex: ['codex-7d'] },
    },
    {
      name: 'unreported Codex windows do not create an empty row',
      usage: codex({}),
      want: {},
      na: true,
    },
  ];

  for (const tc of cases) {
    const view = usageView(tc.usage);
    assert.equal(view.na, !!tc.na, tc.name);
    const got = Object.fromEntries(view.lines.map((line) => [
      line.key,
      line.tokens.map((token) => token.hidden ? `(${token.key})` : token.key),
    ]));
    assert.deepEqual(got, tc.want, tc.name);
  }
});

test('global activity details mirror pulse buckets, dedup members, and annotate finer states', async (t) => {
  const harness = await createPreactHarness(t);
  const { globalActivityView, activityMemberTitle } = await harness.importDashboardModule('js/shell-model.js');
  const shared = { conv_id: 'shared', title: 'Shared Worker', online: true, state: { status: 'working' } };
  const activity = globalActivityView({
    groups: [
      {
        name: 'builders',
        members: [
          shared,
          { conv_id: 'ask', title: 'Needs Access', online: true, state: { status: 'awaiting_permission' } },
          { conv_id: 'sleep', title: 'Sleeping Worker', online: false, state: { status: 'idle' } },
        ],
      },
      {
        name: 'reviewers',
        members: [
          shared,
          { conv_id: 'stuck', title: 'Stuck Worker', online: true, state: { status: 'error', status_detail: 'tool failed' } },
        ],
      },
    ],
    ungrouped: [
      { conv_id: 'background', title: 'Background Worker', online: true, state: { status: 'main_agent_idle' } },
    ],
    activity_bots: { regular: 'emoji', slop: 'off', wizard: 'off' },
  });

  assert.equal(activity.details.total, 5, 'the shared conv_id is listed once');
  assert.equal(activity.details.suppressedOffline, 1, 'offline is explicit when its bot is suppressed');
  assert.deepEqual(activity.details.groups.map((group) => group.name), ['builders', 'reviewers', 'Ungrouped']);
  const builders = activity.details.groups[0];
  assert.deepEqual(builders.states.map((state) => state.key), [
    'asking', 'working', 'offline',
  ]);
  assert.equal(builders.states[0].label, 'Needs you');
  assert.equal(builders.states[0].members[0].name, 'Needs Access');
  assert.equal(builders.states[2].members[0].name, 'Sleeping Worker');
  assert.equal(activity.details.groups[1].states[0].label, 'Error / stuck');
  assert.equal(activity.details.groups[2].states[0].label, 'Working');
  assert.equal(activity.details.groups[2].states[0].members[0].annotation, 'background activity still running');
  assert.equal(builders.states[0].members[0].detail, '');
  assert.equal(activity.details.groups[1].states[0].members[0].detail, 'tool failed');

  const lifecycle = globalActivityView({
    groups: [{
      name: 'lifecycle',
      members: [
        { conv_id: 'recovered-ask', title: 'Recovered Ask', online: true,
          state: { status: 'awaiting_permission', recovery_status: 'recovered' } },
        { conv_id: 'backoff-work', title: 'Backoff Work', online: true,
          state: { status: 'working', recovery_status: 'backoff' } },
        { conv_id: 'restarting', title: 'Restarting Worker', online: true,
          state: { status: 'working', recovery_status: 'restarting' } },
        { conv_id: 'suppressed', title: 'Suppressed Worker', online: true,
          state: { status: 'idle', recovery_status: 'suppressed' } },
        { conv_id: 'crashed-pending', title: 'Pending Crash', online: false,
          state: { status: 'working', recovery_status: 'crashed' } },
        { conv_id: 'exited', title: 'Exited Worker', online: true,
          state: { status: 'exited' } },
        { conv_id: 'unknown', title: 'Unknown Worker', online: true,
          state: { status: 'mystery' } },
        { conv_id: 'blank', title: 'Blank Status Worker', online: true,
          state: {} },
        { conv_id: 'waking', title: 'Waking Worker', online: false, waking: true,
          state: { status: 'working' } },
      ],
    }],
    ungrouped: [],
    activity_bots: { regular: 'emoji', slop: 'off', wizard: 'off' },
  });
  const lifecycleStates = lifecycle.details.groups[0].states;
  assert.deepEqual(lifecycleStates.map((state) => state.key), ['asking', 'working', 'idle', 'offline']);
  const membersByName = new Map(lifecycleStates.flatMap((state) => state.members.map((member) => [member.name, member])));
  assert.equal(membersByName.get('Recovered Ask').state, 'asking');
  assert.match(membersByName.get('Recovered Ask').annotation, /recovered/);
  assert.equal(membersByName.get('Backoff Work').state, 'working');
  assert.equal(membersByName.get('Backoff Work').annotation, 'crash loop / backoff');
  assert.equal(membersByName.get('Restarting Worker').state, 'working');
  assert.equal(membersByName.get('Restarting Worker').annotation, 'restarting');
  assert.equal(membersByName.get('Suppressed Worker').state, 'idle');
  assert.equal(membersByName.get('Suppressed Worker').annotation, 'recovery suppressed');
  assert.equal(membersByName.get('Pending Crash').state, 'offline');
  assert.equal(membersByName.get('Pending Crash').annotation, 'crashed — recovery pending');
  assert.equal(membersByName.get('Exited Worker').annotation, 'exited');
  assert.equal(membersByName.get('Unknown Worker').annotation, 'status unavailable');
  assert.equal(membersByName.get('Blank Status Worker').state, 'idle');
  assert.equal(membersByName.get('Blank Status Worker').annotation, '');
  assert.equal(membersByName.get('Waking Worker').state, 'offline');
  assert.equal(membersByName.get('Waking Worker').annotation, 'starting up');
  assert.equal(lifecycle.details.suppressedOffline, 2);

  assert.equal(activityMemberTitle({ title: '<img src=x>', agent_id: 'agt_safe' }), 'agt_safe');
  assert.equal(activityMemberTitle({ title: 'a'.repeat(65), conv_id: 'conv_safe' }), 'conv_safe');
  assert.equal(activityMemberTitle({ title: 'line\tbreak', conv_id: 'conv_tab' }), 'conv_tab');
});

test('activity hover opens a text-only worker panel without changing the shared bot renderer', async (t) => {
  const harness = await createPreactHarness(t);
  const { ActivityHover } = await harness.importDashboardModule('js/activity-hover.js');
  const details = {
    total: 2,
    suppressedOffline: 1,
    groups: [{
      key: 'build', name: 'build', states: [
        { key: 'working', label: 'Working', wizardLabel: 'Channeling', members: [{ key: 'a', name: 'Alice', detail: '' }] },
        { key: 'offline', label: 'Offline', wizardLabel: 'Departed', members: [{ key: 'b', name: 'Bob', detail: '' }] },
      ],
    }],
  };
  const mounted = await harness.mount(harness.html`
    <${ActivityHover} id="global-activity" className="global-activity"
      label="Activity" title="Activity" details=${details}>
      <span>bot</span>
    </${ActivityHover}>
  `);
  const root = mounted.container.querySelector('.activity-hover');
  const trigger = mounted.container.querySelector('button');
  assert.equal(root.classList.contains('is-open'), false);
  await harness.act(() => harness.fireEvent(trigger, 'click'));
  assert.equal(root.classList.contains('is-open'), true);
  assert.match(root.textContent, /Alice/);
  assert.doesNotMatch(root.textContent, /Bob/, 'who is offline is one line');
  await harness.act(() => harness.fireEvent(trigger, 'keydown', { key: 'Escape' }));
  assert.equal(root.classList.contains('is-open'), false);

  // A pinned panel must close on a second click even though the pointer is
  // still over the trigger; otherwise hovered would immediately reopen it.
  await harness.act(() => harness.fireEvent(trigger, 'mouseenter'));
  await harness.act(() => harness.fireEvent(trigger, 'click'));
  assert.equal(root.classList.contains('is-open'), true);
  assert.equal(trigger.getAttribute('aria-expanded'), 'true');
  await harness.act(() => harness.fireEvent(trigger, 'click'));
  assert.equal(root.classList.contains('is-open'), false);
  assert.equal(trigger.getAttribute('aria-expanded'), 'false');

  // Outside pointerdown also clears focus, not only the pin, so a focused
  // trigger cannot keep the panel open after an outside dismissal.
  await harness.act(() => harness.fireEvent(trigger, 'focusin'));
  await harness.act(() => harness.fireEvent(trigger, 'click'));
  await harness.act(() => harness.fireEvent(harness.document.body, 'pointerdown'));
  assert.equal(root.classList.contains('is-open'), false);
  assert.equal(trigger.getAttribute('aria-expanded'), 'false');

  // The trigger is the focus target, while the panel is a sibling inside the
  // wrapper. Test the browser's focusin/focusout path used by the Preact
  // onFocusIn/onFocusOut handlers rather than relying on click coverage.
  await harness.act(() => harness.fireEvent(trigger, 'focusin'));
  assert.equal(root.classList.contains('is-open'), true);
  await harness.act(() => harness.fireEvent(trigger, 'focusout', { relatedTarget: harness.document.body }));
  assert.equal(root.classList.contains('is-open'), false);
  await mounted.unmount();
});

const busyFleet = () => {
  const member = (id, online, status, more = {}) => ({ conv_id: `c-${id}`, agent_id: `agt_${id}`, title: id, online, state: { status, ...more.state }, waking: more.waking });
  const at = (minutes) => ({ state: { last_hook: new Date(Date.now() - minutes * 60000).toISOString() } });
  return {
    groups: [
      { name: 'asleep', members: [member('gone', false, 'idle'), member('left', false, 'idle')] },
      { name: 'calm', members: [member('rests-long', true, 'idle', at(50)), member('rests', true, 'idle', at(5))] },
      { name: 'busy', members: [member('works', true, 'working', at(1)), member('away', false, 'idle'), member('wakes', false, 'idle', { waking: true })] },
      { name: 'asks', members: [member('waits', true, 'awaiting_input', { state: { status_detail: 'which one?' } })] },
    ],
    ungrouped: [member('alone', true, 'working')],
    activity_bots: { regular: 'emoji', slop: 'off', wizard: 'off' },
  };
};

test('the activity popover has what is going on first and who is offline apart', async (t) => {
  const harness = await createPreactHarness(t);
  const { activityPopoverView, globalActivityView } = await harness.importDashboardModule('js/shell-model.js');
  const view = activityPopoverView(globalActivityView(busyFleet()).details);
  const names = (list) => list.map(({ name }) => name);
  assert.deepEqual(view.states.map(({ key, members }) => [key, names(members)]), [
    ['asking', ['waits']], ['working', ['works', 'alone']], ['idle', ['rests', 'rests-long']], ['starting', ['wakes']],
  ]);
  assert.deepEqual(view.states[1].members.map(({ group, to }) => [group, to]), [['busy', 'busy'], ['Ungrouped', '']]);
  assert.deepEqual(names(view.groups), ['asks', 'busy', 'Ungrouped', 'calm']);
  assert.deepEqual(names(view.groups[1].offline), ['away']);
  assert.deepEqual(names(view.quiet), ['asleep']);
  assert.deepEqual(names(view.offline), ['asleep', 'busy']);
  assert.deepEqual(view.counts, { online: 5, starting: 1, crashed: 0, offline: 3 });
  assert.deepEqual(activityPopoverView(null).states, []);
});

test('the activity popover switches its view, keeps it and what is open, and leads to an agent', async (t) => {
  const harness = await createPreactHarness(t);
  const { ActivityHover } = await harness.importDashboardModule('js/activity-hover.js');
  const { globalActivityView } = await harness.importDashboardModule('js/shell-model.js');
  const { details } = globalActivityView(busyFleet());
  const kept = new Map();
  const prefs = { getItem: (key) => kept.get(key) ?? null, setItem: (key, value) => kept.set(key, value) };
  const shown = [];
  const mount = () => harness.mount(harness.html`<${ActivityHover} id="global-activity" label="Activity" details=${details}
    prefs=${prefs} show=${(target) => shown.push(target)}><span>bot</span></${ActivityHover}>`);
  let mounted = await mount();
  const $ = (selector) => mounted.container.querySelector(selector);
  const button = (text) => [...mounted.container.querySelectorAll('.activity-hover-panel button')].find((one) => one.textContent.trim().startsWith(text));
  const click = (el) => harness.act(() => harness.fireEvent(el, 'click'));
  const said = () => $('.activity-hover-panel').textContent.replace(/\s+/g, ' ');

  assert.equal(button('By activity').getAttribute('aria-pressed'), 'true');
  assert.match(said(), /5 online, 1 starting, 3 offline/);
  assert.match(said(), /Needs you\s?1\s?waits asks\s?which one\?/);
  assert.match(said(), /rests calm\s?5m ago/);
  assert.doesNotMatch(said(), /works busy\s?\d+m ago/);
  assert.doesNotMatch(said(), /gone|away/);
  await click(button('▸Offline'));
  assert.match(said(), /asleep\s?gone, ?left\s?busy\s?away/);

  await click(button('By group'));
  assert.deepEqual([...mounted.container.querySelectorAll('.activity-hover-group h3')].map((one) => one.textContent), ['asks', 'busy', 'Ungrouped', 'calm']);
  assert.match(said(), /Only offline\s?1\s?group, 2 agents/);
  assert.doesNotMatch(said(), /gone|away/, 'each line opens by itself');
  await click(button('▸Offline'));
  assert.match(said(), /away/);
  await mounted.unmount();

  mounted = await mount();
  assert.equal(button('By group').getAttribute('aria-pressed'), 'true', 'the view is kept');
  assert.match(said(), /away/, 'and what was open');
  await click($('.activity-hover-trigger'));
  await click(button('works'));
  await click(button('alone'));
  assert.deepEqual(shown, [{ group: 'busy', node: '', id: 'agt_works' }, { group: '', node: '', id: 'agt_alone' }]);
  assert.equal($('.activity-hover').classList.contains('is-open'), false, 'it closes on the way');
  await harness.act(() => harness.fireEvent(button('works'), 'focusin'));
  assert.equal($('.activity-hover').classList.contains('is-open'), true);
  await harness.act(() => harness.fireEvent(button('works'), 'keydown', { key: 'Escape' }));
  assert.equal($('.activity-hover').classList.contains('is-open'), false, 'Escape closes it from inside too');
  await mounted.unmount();
});

test('global activity omits offline agents only when their group view is hidden', async (t) => {
  const harness = await createPreactHarness(t);
  const { globalActivityView } = await harness.importDashboardModule('js/shell-model.js');
  const offline = (conv_id) => ({ conv_id, online: false, state: { status: 'idle' } });
  const crashed = (conv_id) => ({
    conv_id, online: false, state: { status: 'working', exit_reason: 'unexpected' },
  });
  const online = (conv_id) => ({ conv_id, online: true, state: { status: 'working' } });
  const snapshot = {
    groups: [
      // Collapse state is intentionally irrelevant: this visible group's
      // sleeping member remains part of the global count.
      { name: 'folded', collapsed: true, members: [offline('visible-offline')] },
      {
        name: 'scribe', scribe: true, online: 0,
        members: [offline('hidden-scribe'), crashed('hidden-crashed-scribe')],
      },
    ],
    ungrouped: [
      offline('hidden-ungrouped'), crashed('hidden-crashed-ungrouped'),
      online('live-ungrouped'),
    ],
    activity_bots: { regular: 'emoji', slop: 'off', wizard: 'off' },
  };

  const hidden = globalActivityView(snapshot, false, { scribe: false, ungrouped: false });
  assert.match(hidden.title, /1 working/,
    'a live member remains globally visible even when its virtual group is hidden');
  assert.doesNotMatch(hidden.title, /offline/,
    'offline members from hidden real and virtual groups are excluded');
  assert.doesNotMatch(hidden.title, /crashed/,
    'unexpectedly exited members do not leak through tooltip detail lines');

  const visible = globalActivityView(snapshot, false, { scribe: true, ungrouped: true });
  // Clean offline is suppressed while a live status exists, so inspect the
  // all-offline snapshot to assert the exact visible count.
  const cleanGroups = snapshot.groups.map((group) => ({
    ...group,
    members: group.members.filter((member) => member.state.exit_reason !== 'unexpected'),
  }));
  const hiddenAllOffline = globalActivityView(
    { ...snapshot, groups: cleanGroups, ungrouped: [offline('hidden-ungrouped')] },
    false,
    { scribe: false, ungrouped: false },
  );
  const allOffline = globalActivityView(
    { ...snapshot, groups: cleanGroups, ungrouped: [offline('hidden-ungrouped')] },
    false,
    { scribe: true, ungrouped: true },
  );
  assert.match(hiddenAllOffline.title, /1 offline/,
    'the collapsed but visible group remains in the count');
  const withSteward = { groups: [
    ...cleanGroups, { name: 'steward', scribe: true, online: 0, members: [offline('butler'), offline('backup')] },
  ] };
  assert.match(globalActivityView(withSteward, false, { scribe: true }).title, /2 offline/);
  assert.match(globalActivityView(withSteward, false, { steward: true }).title, /3 offline/);
  assert.match(allOffline.title, /3 offline/);
  assert.match(visible.title, /1 working/);
});

test('an offline agent shared by hidden and visible groups remains counted', async (t) => {
  const harness = await createPreactHarness(t);
  const { globalActivityView } = await harness.importDashboardModule('js/shell-model.js');
  const shared = { conv_id: 'shared', online: false, state: { status: 'idle' } };
  const activity = globalActivityView({
    groups: [
      { name: 'hidden scribe', scribe: true, online: 0, members: [shared] },
      { name: 'visible group', members: [shared] },
    ],
    ungrouped: [],
  }, false, { scribe: false, ungrouped: true });
  assert.match(activity.title, /1 offline/);
  assert.doesNotMatch(activity.title, /2 offline/);
});

test('Google what-if costs remain visible without captured quota windows', async (t) => {
  const harness = await createPreactHarness(t);
  const { usageView } = await harness.importDashboardModule('js/shell-model.js');
  const usage = { what_if_enabled: true, what_if_costs: [{ provider: 'google', total_cost_usd: 1.25, today_cost_usd: 0.50 }] };
  const view = usageView(usage);
  assert.equal(view.na, false);
  assert.deepEqual(view.lines.map((line) => line.label), ['Google:'],
    'the label stays short; the ? marker says WHAT-IF');
  assert.equal(view.lines[0].whatIf, true);
  assert.equal(view.lines[0].tokens[0].kind, 'cost');
  assert.deepEqual(view.lines[0].modes, [], 'no invented quota percentage mode');
  assert.equal(usageView({ ...usage, what_if_enabled: false }).na, true);
});

test('Copilot what-if and API rows use the short provider name', async (t) => {
  const harness = await createPreactHarness(t);
  const { usageView } = await harness.importDashboardModule('js/shell-model.js');
  const view = usageView({
    what_if_enabled: true,
    what_if_costs: [{ provider: 'github', total_cost_usd: 0.01 }],
    api_costs: [{ provider: 'github', total_cost_usd: 1.44 }],
  });
  assert.deepEqual(view.lines.map((line) => [line.label, !!line.whatIf]),
    [['Copilot:', true], ['Copilot API:', false]]);
});

test('ignored PRs leave every open list and count until they expire or come back', async (t) => {
  const harness = await createPreactHarness(t);
  const { authoredOpenPRsView, ignorePR, unignorePR, parseIgnoredPRs, serializeIgnoredPRs } =
    await harness.importDashboardModule('js/shell-model.js');
  const now = Date.parse('2026-10-20T10:00:00Z');
  const pr = (n, extra = {}) => ({ number: n, url: `https://github.com/acme/app/pull/${n}`, title: `PR ${n}`, repository: 'acme/app', ...extra });
  const snapshot = { authored_open_prs: {
    available: true, total: 5,
    items: [pr(1, { checks: { total: 1, failed: 1, state: 'failing' } }), pr(2), pr(3, { agent_id: 'agt_3' })],
    recent_window_days: 3, recent: [pr(9, { state: 'merged' })],
  } };

  let ignored = ignorePR({}, pr(1), 24 * 3600e3, now);
  ignored = ignorePR(ignored, { ...pr(2), url: 'https://github.com/ACME/app/pull/2/files' }, 0, now + 1);
  ignored = ignorePR(ignored, pr(9), 0, now + 2);
  ignored = ignorePR(ignored, pr(77), 0, now + 3);
  const view = authoredOpenPRsView(snapshot, 'all', false, [], ignored, now + 10);
  assert.deepEqual(view.items.map((p) => p.number), [3], 'a differently spelled URL is the same PR');
  assert.equal(view.total, 3, 'the daemon total loses the two ignored PRs on this page');
  assert.equal(view.attention, 1, 'the ignored failing PR no longer needs attention');
  assert.equal(view.recentCount, 0);
  assert.equal(view.ignoredCount, 4);

  const listed = authoredOpenPRsView(snapshot, 'ignored', false, [], ignored, now + 10);
  assert.equal(listed.showingIgnored, true);
  assert.deepEqual(listed.items.map((p) => p.number), [77, 9, 2, 1], 'newest ignore first');
  assert.equal(listed.items[3].checks.state, 'failing', 'a still-listed PR renders from its live row');
  assert.equal(listed.items[0].title, 'PR 77', 'one gone from the snapshot renders from what was stored');
  assert.equal(listed.items[3].ignored.until, now + 24 * 3600e3);
  assert.equal(listed.items[2].ignored.until, 0, 'permanent');

  const later = now + 2 * 24 * 3600e3;
  assert.deepEqual(authoredOpenPRsView(snapshot, 'all', false, [], ignored, later).items.map((p) => p.number), [1, 3],
    'a timed ignore runs out by itself');

  const roundTrip = parseIgnoredPRs(serializeIgnoredPRs(ignored, now), later);
  assert.deepEqual(Object.keys(roundTrip).sort(), ['acme/app#2', 'acme/app#77', 'acme/app#9'],
    'the stored set drops an expired entry on read');
  assert.equal(serializeIgnoredPRs(unignorePR(unignorePR(unignorePR(roundTrip, pr(2).url), pr(9).url), pr(77).url)), '');
  assert.deepEqual(Object.keys(parseIgnoredPRs('not json')), []);
  let many = {};
  for (let n = 1; n <= 200; n++) many = ignorePR(many, pr(n, { title: 'é'.repeat(300), repository: 'r'.repeat(300) }), 0, now + n);
  const bounded = serializeIgnoredPRs(many, now);
  assert.ok(new TextEncoder().encode(bounded).length <= 48 * 1024, 'the stored value stays under the prefs cap');
  const kept = parseIgnoredPRs(bounded, now);
  assert.ok(kept['acme/app#200'] && !kept['acme/app#1'], 'the oldest ignores are evicted first');
  assert.deepEqual(Object.keys(parseIgnoredPRs(JSON.stringify({ x: { url: 'javascript:alert(1)', until: 0, at: 1 } }))), []);
});

test('the Open MRs model filters merge requests like PRs and keeps only safe instance links', async (t) => {
  const harness = await createPreactHarness(t);
  const { authoredOpenMRsView } = await harness.importDashboardModule('js/shell-model.js');
  const base = 'https://gitlab.example.test:8929/acme/app/-/merge_requests/';
  const snapshot = { authored_open_mrs: {
    available: true, total: 5,
    items: [
      { number: 1, url: `${base}1`, checks: { total: 1, passed: 1, state: 'passing' }, reviews: { approved: 1 }, agent_id: 'agt_1' },
      { number: 2, url: `${base}2`, checks: { total: 1, passed: 1, state: 'passing' }, reviews: { approved: 0 } },
      { number: 3, url: `${base}3`, checks: { total: 1, pending: 1, state: 'pending' }, conflicts: true },
      { number: 4, url: `${base}4`, checks: { total: 1, pending: 1, state: 'pending' }, reviews: { changes_requested: 1 } },
      { number: 5, url: `${base}5`, draft: true, checks: { total: 1, failed: 1, state: 'failing' } },
      { number: 6, url: 'https://example.com/not-a-merge-request/6' },
    ],
    instances: [
      { host: 'gitlab.example.test:8929', url: 'https://gitlab.example.test:8929/dashboard/merge_requests?state=opened&author_username=jdoe', everyone_by_project: 4 },
      { host: 'evil.example.test', url: 'javascript:alert(1)', everyone_by_project: 'many' },
      { host: 'down.example.test', error: 'GitLab returned HTTP 502' },
    ],
  } };
  const all = authoredOpenMRsView(snapshot);
  assert.deepEqual(all.items.map((mr) => mr.number), [1, 2, 3, 4, 5], 'a URL that is not a merge request is dropped');
  assert.equal(all.ready, 1, 'ready needs an approval as well as a passing pipeline');
  assert.equal(all.attention, 4, 'green, conflicting and changes-requested need attention; a draft does not');
  assert.equal(all.unattached, 4);
  assert.deepEqual(authoredOpenMRsView(snapshot, 'attention').items.map((mr) => mr.number), [1, 2, 3, 4]);
  assert.deepEqual(authoredOpenMRsView(snapshot, 'attention', true).items.map((mr) => mr.number), [1, 2, 3, 4, 5]);
  assert.deepEqual(authoredOpenMRsView(snapshot, 'ready').items.map((mr) => mr.number), [1]);
  assert.equal(authoredOpenMRsView(snapshot, 'bogus').filter, 'all', 'filters it does not offer fall back to Open');
  const noWindow = authoredOpenMRsView(snapshot, 'recent');
  assert.equal(noWindow.showingRecent, false, 'no recently closed list without a window');
  assert.deepEqual(noWindow.items.map((mr) => mr.number), all.items.map((mr) => mr.number), 'so the open list shows');
  assert.deepEqual(all.instances, [
    { host: 'gitlab.example.test:8929', url: 'https://gitlab.example.test:8929/dashboard/merge_requests?state=opened&author_username=jdoe', error: '', everyoneError: '', everyoneByProject: 4 },
    { host: 'evil.example.test', url: '', error: '', everyoneError: '', everyoneByProject: 0 },
    { host: 'down.example.test', url: '', error: 'GitLab returned HTTP 502', everyoneError: '', everyoneByProject: 0 },
  ]);
  assert.equal(authoredOpenMRsView({}).available, false, 'no list, no indicator');
});

test('Open MRs project tabs that share a name show their full paths', async (t) => {
  const harness = await createPreactHarness(t);
  const { authoredOpenMRsView } = await harness.importDashboardModule('js/shell-model.js');
  const tab = (host, project) => ({ host, project, total: 1, items: [] });
  const view = authoredOpenMRsView({ authored_open_mrs: { available: true, total: 0, items: [], projects: [
    tab('gitlab.example.test', 'team-a/api'),
    tab('gitlab.example.test', 'team-b/api'),
    tab('gitlab.example.test', 'acme/web'),
    tab('gitlab.example.test', 'acme/tools/cli'),
    tab('other.example.test', 'acme/tools/cli'),
  ] } });
  assert.deepEqual(view.projects.map((p) => p.label), [
    'team-a/api', 'team-b/api', 'web',
    'gitlab.example.test/acme/tools/cli', 'other.example.test/acme/tools/cli',
  ], 'a unique name stays short; a shared one shows its path, and its host when the path is shared too');
});

test('the Open MRs model keeps your list on top and serves project tabs from everyone\'s', async (t) => {
  const harness = await createPreactHarness(t);
  const { authoredOpenMRsView } = await harness.importDashboardModule('js/shell-model.js');
  const base = 'https://gitlab.example.test:8929';
  const mr = (project, n, extra = {}) => ({ number: n, url: `${base}/${project}/-/merge_requests/${n}`, ...extra });
  const snapshot = { authored_open_mrs: {
    available: true, total: 1, items: [mr('acme/app', 1, { checks: { total: 1, failed: 1, state: 'failing' } })],
    everyone_total: 4, everyone_truncated: true,
    projects: [
      { host: 'gitlab.example.test:8929', project: 'contoso/player', url: `${base}/contoso/player/-/merge_requests`,
        total: 3, agents: true, items: [
          mr('contoso/player', 249, { author: 'martin', checks: { total: 1, passed: 1, state: 'passing' }, reviews: { approved: 1 } }),
          mr('contoso/player', 250, { author: 'ann', checks: { total: 1, pending: 1, state: 'pending' } }),
          mr('contoso/player', 251, { author: 'bob', draft: true }),
        ] },
      { host: 'gitlab.example.test:8929', project: 'acme/app', url: 'javascript:alert(1)', total: 1, items: [mr('acme/app', 1)] },
    ],
  } };
  const mine = authoredOpenMRsView(snapshot);
  assert.equal(mine.total, 1, 'the top level is always yours');
  assert.equal(mine.attention, 1);
  assert.equal(mine.everyoneTotal, 4);
  assert.equal(mine.everyoneTruncated, true);
  assert.equal(mine.panel.total, 1, 'no project selected: the panel is yours');
  assert.deepEqual(mine.projects.map((p) => [p.key, p.label, p.total, p.agents]), [
    ['gitlab.example.test:8929/contoso/player', 'player', 3, true],
    ['gitlab.example.test:8929/acme/app', 'app', 1, false],
  ]);
  assert.equal(mine.projects[1].url, '', 'an unsafe project link is dropped');

  const pp = authoredOpenMRsView(snapshot, 'all', false, 'gitlab.example.test:8929/contoso/player');
  assert.equal(pp.total, 1, 'the footer number does not follow the tab');
  assert.equal(pp.project, 'gitlab.example.test:8929/contoso/player');
  assert.deepEqual(pp.panel.items.map((x) => x.number), [249, 250, 251]);
  assert.equal(pp.panel.ready, 1);
  assert.equal(pp.panel.attention, 1, 'green needs attention; running and draft do not');
  assert.deepEqual(authoredOpenMRsView(snapshot, 'ready', false, 'gitlab.example.test:8929/contoso/player')
    .panel.items.map((x) => x.number), [249]);
  assert.equal(authoredOpenMRsView(snapshot, 'all', false, 'gone/project').panel.total, 1,
    'a tab that disappeared falls back to your list');
});

test('a conflicting merge request is never ready to merge, however green and approved', async (t) => {
  const harness = await createPreactHarness(t);
  const { authoredOpenMRsView } = await harness.importDashboardModule('js/shell-model.js');
  const base = 'https://gitlab.example.test:8929/acme/app/-/merge_requests/';
  const green = { checks: { total: 1, passed: 1, state: 'passing' }, reviews: { approved: 1 } };
  const snapshot = { authored_open_mrs: { available: true, total: 2, items: [
    { number: 1, url: `${base}1`, ...green },
    { number: 2, url: `${base}2`, ...green, conflicts: true },
  ] } };
  const view = authoredOpenMRsView(snapshot);
  assert.equal(view.ready, 1, 'the conflicting one is not counted');
  assert.deepEqual(authoredOpenMRsView(snapshot, 'ready').items.map((mr) => mr.number), [1]);
  assert.deepEqual(authoredOpenMRsView(snapshot, 'attention').items.map((mr) => mr.number), [1, 2],
    'it needs attention instead');
});

test('a merge request still missing required approvals is not ready, whatever its count', async (t) => {
  const harness = await createPreactHarness(t);
  const { authoredOpenMRsView } = await harness.importDashboardModule('js/shell-model.js');
  const base = 'https://gitlab.example.test:8929/acme/app/-/merge_requests/';
  const passing = { total: 1, passed: 1, state: 'passing' };
  const view = authoredOpenMRsView({ authored_open_mrs: { available: true, total: 2, items: [
    { number: 1, url: `${base}1`, checks: passing, reviews: { approved: 1 } },
    { number: 2, url: `${base}2`, checks: passing, reviews: { approved: 1, decision: 'review_required' } },
  ] } });
  assert.equal(view.ready, 1);
  assert.deepEqual(authoredOpenMRsView({ authored_open_mrs: { available: true, total: 2, items: view.items } }, 'ready')
    .items.map((mr) => mr.number), [1]);
});

test('merge requests share the ignore store under their own key, and leave every list', async (t) => {
  const harness = await createPreactHarness(t);
  const { prKey, ignoresOfKind, ignorePR, authoredOpenMRsView, authoredOpenPRsView, MR_PROJECT_TAB_OWNER } =
    await harness.importDashboardModule('js/shell-model.js');
  const base = 'https://gitlab.example.test:8929/contoso/player/-/merge_requests/';
  assert.equal(prKey(`${base}7/diffs?view=inline`), 'mr:gitlab.example.test:8929/contoso/player!7', 'the kind prefix, sub-page dropped');
  assert.equal(prKey('https://GitLab.Example.test:8929/Contoso/Player/-/merge_requests/7'), prKey(`${base}7`), 'case folds');
  assert.equal(prKey('https://github.com/Acme/App/pull/3/files'), 'acme/app#3', 'a pull request keeps its unprefixed key');

  const now = Date.parse('2026-11-03T10:00:00Z');
  let ignored = ignorePR({}, { url: 'https://github.com/acme/app/pull/3', number: 3, title: 'A PR' }, 0, now);
  ignored = ignorePR(ignored, { url: `${base}7`, number: 7, title: 'Mine, ignored', repository: 'contoso/player' }, 0, now);
  ignored = ignorePR(ignored, { url: `${base}9`, number: 9, title: 'Someone else\'s', repository: 'contoso/player' },
    0, now, MR_PROJECT_TAB_OWNER);
  ignored = ignorePR(ignored, { url: `${base}5`, number: 5, title: 'Gone from every list', repository: 'contoso/player' }, 0, now);
  assert.deepEqual(Object.keys(ignoresOfKind(ignored, 'pr')), ['acme/app#3']);
  assert.equal(Object.keys(ignoresOfKind(ignored, 'mr')).length, 3);

  const mr = (n, extra = {}) => ({ number: n, url: `${base}${n}`, title: `MR ${n}`, repository: 'contoso/player',
    checks: { total: 1, passed: 1, state: 'passing' }, ...extra });
  const snapshot = { authored_open_mrs: {
    available: true, total: 2, items: [mr(7), mr(8)], everyone_total: 3,
    projects: [{ host: 'gitlab.example.test:8929', project: 'contoso/player', url: `${base.slice(0, -1)}`,
      total: 3, items: [mr(7), mr(8), mr(9, { author: 'martin' })] }],
  } };

  const mine = authoredOpenMRsView(snapshot, 'all', false, '', ignored, now);
  assert.deepEqual(mine.items.map((pr) => pr.number), [8], 'ignored merge requests leave Mine');
  assert.equal(mine.total, 1);
  assert.equal(mine.ignoredCount, 2, 'Mine keeps its own ignore, and the one it no longer lists');
  assert.equal(mine.everyoneTotal, 1, 'the footer\'s second number leaves both ignored rows out');
  const tabKey = mine.projects[0].key;
  assert.equal(mine.projects[0].total, 1, 'and so does the tab');
  assert.deepEqual(authoredOpenMRsView(snapshot, 'ignored', false, '', ignored, now).items.map((pr) => pr.number), [7, 5]);

  const tab = authoredOpenMRsView(snapshot, 'all', false, tabKey, ignored, now);
  assert.deepEqual(tab.panel.items.map((pr) => pr.number), [8], 'hidden in the project tab too');
  assert.equal(tab.panel.total, 1);
  assert.equal(tab.ignoreOwner, MR_PROJECT_TAB_OWNER);
  assert.ok(tab.canIgnore);
  assert.deepEqual(authoredOpenMRsView(snapshot, 'ignored', false, tabKey, ignored, now).panel.items.map((pr) => pr.number),
    [7, 9], 'the tab lists what it would show, and not what was ignored from Mine and is gone');

  const prs = authoredOpenPRsView({ authored_open_prs: { available: true, total: 0, items: [] } },
    'ignored', false, [], ignoresOfKind(ignored, 'pr'), now);
  assert.deepEqual(prs.items.map((pr) => pr.number), [3], 'Open PRs never lists a merge request ignore');
});

test('Open MRs lists your recently closed merge requests on Mine only', async (t) => {
  const harness = await createPreactHarness(t);
  const { authoredOpenMRsView } = await harness.importDashboardModule('js/shell-model.js');
  const base = 'https://gitlab.example.test:8929/contoso/player/-/merge_requests/';
  const snapshot = { authored_open_mrs: {
    available: true, total: 1, recent_window_days: 3,
    items: [{ number: 7, url: `${base}7`, title: 'Open', repository: 'contoso/player',
      checks: { total: 1, pending: 1, state: 'pending' } }],
    recent: [
      { number: 5, url: `${base}5`, title: 'Landed', repository: 'contoso/player', state: 'merged', closed_at: '2026-11-02T10:00:00Z',
        checks: { total: 1, failed: 1, state: 'failing' } },
    ],
    projects: [{ host: 'gitlab.example.test:8929', project: 'contoso/player', total: 1,
      items: [{ number: 7, url: `${base}7`, title: 'Open', repository: 'contoso/player' }] }],
  } };
  const mine = authoredOpenMRsView(snapshot, 'recent');
  assert.equal(mine.recentWindowDays, 3);
  assert.equal(mine.recentCount, 1);
  assert.ok(mine.panel.showingRecent);
  assert.deepEqual(mine.panel.items.map((mr) => [mr.number, mr.state]), [[5, 'merged']]);
  assert.equal(mine.total, 1, 'a closed merge request never counts as open work');
  assert.equal(mine.attention, 0, 'nor as needing attention, however red its last pipeline');

  const tab = authoredOpenMRsView(snapshot, 'recent', false, mine.projects[0].key);
  assert.equal(tab.panel.recentWindowDays, 0, 'a project tab has no recently closed list');
  assert.deepEqual(tab.panel.items.map((mr) => mr.number), [7]);
});

test('one AIC is one cent, wherever Copilot shows dollars', async (t) => {
  const harness = await createPreactHarness(t);
  const { aicToUSD, fmtAicUSD, USD_PER_AIC } = await harness.importDashboardModule('js/copilot-credits.js');
  assert.equal(USD_PER_AIC, 0.01);
  assert.equal(aicToUSD(174.6), 1.746);
  assert.equal(aicToUSD(-3), 0);
  assert.equal(aicToUSD('x'), 0);
  assert.equal(fmtAicUSD(1500), '$15.00');
});
