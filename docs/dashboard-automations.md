# Automations and Plugins

The **Automations** tab holds work that runs without you pressing anything:
scheduled jobs, standing orders, triggers and summary exports. **Plugins** is a
separate tab for shell steps you switch on and off.

## Automations

Subtabs are **All** (the default), **Exports**, **Cron jobs**, **Standing
orders**, **Triggers**, **🎡 Wheels** and **Processes**.

Lists have a filter bar, sortable columns and page sizes from 25 to 200. Use **+
new cron job**, **+ new standing order** and **🎡 new wheel** to add one, and **+
new trigger** under Triggers. A badge on the tab counts active exports.

### Exports

Conversation summary jobs, with a progress stepper and a download. Start one from
an agent's ⚙ menu with `summary…`. **dismiss** deletes the delivered file.

### Cron jobs

Send a message or start an agent on a schedule, as an interval of 30 seconds or
more, or a cron expression. Each job has run-now, a recent-runs log, edit,
duplicate, enable and delete.

**Spawn** jobs take a spawn profile, roles and a concurrency rule: Forbid,
Replace (stop the live worker first), or Allow with a max number of live
workers.

A message job's **Message** is **Fixed text** or **🎡 From wheel**. From a
wheel, each run sends one message drawn from the [wheel](#wheels) you pick; the
job's subject, if set, replaces the drawn message's, and the body field becomes
an optional prefix sent before it. A job for a whole group draws once per
member, so with a shuffle bag each agent gets its own fair cycle. The job's
recent runs list which message each recipient got.

The CLI equivalent is `tclaude agent cron`.

### Standing orders

Standing instructions tied to events: session start, a user prompt, or before or
after a tool, plus each harness's own hooks. You can add a condition on the
directory, prompt, tool name or tool input, and set delivery, cadence, minimum
interval and debounce. Each target shows whether it is supported, degraded or
unsupported.

### Triggers

Rules on PR opened, updated or merged, CI failed or succeeded, an agent going
idle or awaiting input, or a [usage limit that has reset](#when-a-usage-limit-has-reset).
A rule starts an agent or sends a templated message, and is
scoped globally or to a group. Each is armed, cooling or disabled. A message
action can also draw its text from a [wheel](#wheels) (**🎡 From wheel**); its
body template is then an optional prefix, and the firing history shows the
message drawn.

A worker launches from its spawn profile, then the group's default profile, then
the global default profile, as a direct spawn naming that profile would. That
covers its roles, role label, description, saved prompts and startup context,
and the ownership and permission overrides it is born with. A rule owned by an
agent confers only what that agent may grant: a default profile's grant or
ownership the owner lacks the authority for is skipped, and the firing's detail
says so, while the same on the worker's own profile refuses the firing
(`permission_denied`). If any of those profiles is disabled, or is operator-only
and an agent owns the job or rule, the run is refused: it shows as failed in the
job's recent runs or the trigger's firing history (`profile_disabled` or
`profile_operator_only`, with the profile's name). The first refusal of each
reason that doesn't pass by itself also sends a notice to the owning agent and
to your Messages tab. Later identical refusals are only recorded, until a run spawns again or the daemon restarts.

A job or rule of an agent starts workers only where that agent can write itself,
in a group it may spawn into, and with a sandbox no wider than its own. This is
checked when it is saved and again at each start. An agent that could start
nothing is refused with the reason; you can save anything, and get a warning. See
[Spawning on a schedule](teams-at-scale.md#spawning-on-a-schedule).

#### When a usage limit has reset

With **Usage limit reset** a rule can get agents going again that stopped at a limit. Choose:

- **Limit:** any, or one, such as Claude's 5 hours.
- **Only if at least this much was used:** optional. Without it the rule fires at every reset, and the 5-hour
  limit resets several times a day. With 90, it fires only when that limit was nearly used up.
- **Where:** a usage limit is the whole account's, so the group is only where the rule acts: whose members get the
  message, or where the new agent starts. A message to one agent needs none.
- **Then:** message one agent, message everybody online in the group, or start an agent. The text can name the limit
  with `{{usage.provider}}`, `{{usage.window}}`, `{{usage.percent}}` and `{{usage.reset_at}}`.

tclaude goes by the reset time that the harness reported last, and asks no provider for it. It looks once a minute and
fires once per reset, also across a restart. If the machine slept or tclaude was off, a reset of the last 24 hours
still fires, the newest of each limit. The percentage is what was last seen, so it can be a little lower than it
really was.

### Wheels

Wheels are a joke feature for injecting random context. See [Wheels of context](wheels.md) for the draw modes.

A wheel of context is a named set of reminder messages with uneven weights.
A cron job or a trigger's message action sends one message drawn from it
instead of fixed text. Each message has a short subject and a body, which can
be long.

The editor lists the messages: folded, a row shows the subject and the first
lines of the body; ✎ opens it to edit. Each has a weight from 0 to 100 and its
share of the draws, and a bar under the list shows the whole distribution. A
weight of 0 parks a message: it stays on the wheel but is never drawn. Draw
modes:

- **Weighted random:** each send draws on its own, in proportion to the
  weights.
- **Shuffle bag:** a bag holds one slip per weight point and is dealt in
  shuffled order, then refilled, so a full bag sends each message exactly its
  weight. Each recipient agent has its own bag.
- **No immediate repeat** avoids sending the same message twice in a row
  where another one can go.

**🎲 Preview 10 draws** shows what one recipient would get next, from the
wheel as it stands in the editor. Changing the messages or weights starts
every bag again.

**Messages: Table | 🎡 Wheel** switches how the editor shows the messages,
and this browser remembers the choice. The table shows every body and is the
best place to write them. The wheel shows the shares as a pie, in the same
colours as the bar and the logs. A parked message (weight 0) has no slice.
Hover a slice for its share and subject. Click a slice, or a message in the
list beside the wheel, to edit its subject and body. The list has − / ＋
weight steppers. **🎲 Spin 10** deals the same ten draws as the preview and
turns the wheel to land on the first one (without animation when the system
asks for reduced motion).

A wheel is linked to a group or to none (global), and is owned by you or by an
agent: an agent can keep wheels of its own, as a memory it adds to and draws
from. Like a drawing board, a wheel is a group resource: its group's members
can read and edit it, and its lock chip makes it read-only for agents. A row
opens to show its messages, which cron jobs and triggers draw from it, and its
recent draws. A wheel in use cannot be deleted: point those jobs and triggers
elsewhere first.

The CLI equivalent is `tclaude agent wheels`.

### Processes

`/automations/processes` lists process templates and opens the graph editor. Runs
are not listed here; they live in [Groups](dashboard-groups.md#agents-and-processes).

The list has rename, describe, versions, delete, import and export, and **Edit with
agent** hands a template to a scribe agent. The editor has these node types: Task,
Decision, Parallel, Wait, Subprocess, Start and End. Other highlights:

- **Get help ▾** brings in the template's scribe, or an agent already running, in its
  regular overlay terminal, and sends it the selection, a node or an issue to look at.
  A version the scribe saves is reviewed on the canvas, change by change: A accept,
  R reject, J and K to walk.
- **Subprocess nodes (▣):** double-click to drill in, and Esc or Alt ↑ to leave. ⇪
  extracts a body as its own template, ⊞ expands it in place, ▣ wraps a selection,
  ⇲ unwraps one.
- Drop a palette item onto a connector to splice it in.

See [Processes](processes.md#in-the-dashboard) for the whole flow.

For automation workflows, see [Teams at scale](teams-at-scale.md).

## Plugins

The **Plugins** tab appears when you have a plugin. To keep it visible anyway, turn on
**Plugins tab** in [Config › Appearance](dashboard-config.md#appearance).

A plugin is a named list of shell steps (check, run, stop) with a status lamp:
active, not active, off, still active or unknown. Click a step's lamp to run or stop
it. **check** runs one plugin's checks, and **check all** runs everything. Checks also
repeat every minute. A warning badge on the tab counts problems. You can also edit
plugins and install them from the catalog.
