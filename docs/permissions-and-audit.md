# Permissions and audit

Start with the command that failed. A **403** names the permission the agent needs.
For file errors, check [the sandbox](sandbox-guide.md) instead. For a first example,
follow [How much they may do](how-much-they-may-do.md).

## Start here

| What does the agent need? | What you can do |
|---|---|
| One command | Check the target in [Messages](#asking-the-human-at-the-moment-of-denial) and approve once. |
| A few minutes or a few uses | Choose **+ sudo** in the agent menu. Set a [time or use limit](#use-limits). |
| Regular access | Open [Access](dashboard-access.md) and [limit the grant](#scoped-grants) to the right group or resource. |
| An explanation for a change | Look up the actor and outcome in [Diagnostics › Audit](#the-audit-trail). |

> **You, to the Steward:**
> **“Why can builder spawn agents in dev? Show me every grant that allows it.”**

<details markdown="1">
<summary>Check effective permissions from the terminal</summary>

```bash
tclaude agent permissions ls builder
tclaude agent permissions slugs
```

</details>

## The slug model

Each action has a name, or **slug**, such as `groups.members.spawn`. The daemon checks
agents on every request. Human operators pass directly. An [external steward](external-steward.md)
authenticates with a credential and gets the same checks as other agents.
If the daemon is down, commands that change state stop.

### Managing grants

```bash
tclaude agent permissions ls                  # defaults and overrides
tclaude agent permissions ls <agent>          # effective set for one agent
tclaude agent permissions grant <agent> <slug>
tclaude agent permissions deny <agent> <slug>
tclaude agent permissions revoke <agent> <slug>
tclaude agent permissions grant default <slug>   # edit global defaults
```

`slugs` and `ls` are open reads. `grant`, `deny`, and `revoke` are themselves
gated, on `permissions.grant` and `permissions.revoke` — which in practice
keeps them human-only, since those two slugs are also blocklisted from sudo.
The magic target `default` edits the global defaults list; `deny` blocks an
otherwise-default slug for one agent; `revoke` clears either back to the
inherited state. An agent cannot revoke its own grant when that has a scope
which holds it back ([below](#a-grant-adds-only-deny-takes-away)) or a number,
nor a deny on itself. It can deny itself a slug; to take that back it needs you,
or another agent with `permissions.revoke`.

### What an agent can give others

An agent can delegate only rights it holds, within its own scope. That includes indirect
changes such as making someone an owner, cloning a group or removing a deny.
Check the approval popup for the rights each new agent would receive.

<details markdown="1">
<summary>Delegation checks for templates, imports and schedules</summary>

An import asks for approval once for the complete set of rights.

- `tclaude config import --apply`: nothing is written when it is refused. The preview says when
  the bundle gives more than the agent may give, once its placeholders are filled in. A template
  whose owner scopes the agent may not change is imported by itself.
- `tclaude agent templates import` and `templates starters install`: without `--ask-human`, the
  roles and profiles that give too much are left out, with a warning
- spawn profiles from a file, over the API

A role or spawn profile that gets another name, or a profile that gets another alias, is judged
by all the permissions and ownership that it gives. A profile that an agent saves is refused
when its roles give one permission with different limits.

The dashboard's deploy dialog and `tclaude agent templates show` list what each agent of a
template gets, also by its role or profile, before anything is started.

Any popup for a spawn, a scribe, a role or a spawn profile starts with those rights, also when
the agent asks because it may not spawn or edit profiles at all: one approval covers both. When
what it gives has changed by the time the operator approves, they are asked again. For a spawn
it also names the profile and the chat channel that the task goes to.

Sudo for a number of uses cannot be handed on. The operator is not held to any of this, and
what was granted before stays. Denying and revoking are not limited by it.

What an agent gives others while it has a permission by sudo stays when the sudo ends. The
popup for such a request says so.

</details>

### Defaults installed by setup

Run `tclaude setup --install-default-agent-permissions` to restore the baseline for
self-management, group pages and usage. Inspect `tclaude agent permissions ls` before
changing defaults. An edit to `default` affects every agent that inherits it.

### What ownership contributes

An owner can manage members, settings and other owners in the active group.
Check the effective list before assuming ownership covers a command. Changing
member permissions or owner scopes also requires permission to grant and revoke.

### The group umbrella: `groups.admin`

`groups.admin` gives every `groups.*` permission in every group, also ones added
later: spawning, deleting members, owners, export and import, running scripts in a
group's pages. Only `groups.resources.lock` is not in it. It takes no scope. A deny of
a single `groups.*` slug still wins.

### Resource umbrellas: `resources.read` and `resources.write`

<details markdown="1">
<summary>Which resources a manager can read or change</summary>

A manager agent that looks after resources across groups gets one grant
instead of one per kind:

- `resources.read` reads every drawing board (`drawing-boards.read`), every wheel
  (`wheels.read`), every process template (`process.templates.read`) and every
  process run (`process.runs.read`).
- `resources.write` changes every drawing board (`drawing-boards.write`), wheel
  (`wheels.write`) and process template (`process.templates.manage`), and
  implies `resources.read`. The per-kind
  write slugs still do not imply their read slugs.

Both are scoped like any grant. `group=` reaches the resources linked to those
groups, `resource=kind:id` (`drawing_board:plan`, `wheel:whl_…`,
`process_template:ship`) the named ones, and no scope reaches every resource. A
read passes through any one of a resource's groups; a write needs every one of
them. Operations on the whole library (listing changes, imports, pinning,
creating a new template) need a grant without a scope: the per-kind slug, or the
umbrella itself.

The umbrellas are never default-granted and never conferred by ownership or
membership. A dedicated deny of a per-kind slug (or of `resources.read`)
still wins over its umbrella. Neither passes an operator lock (see
[The operator's lock on a resource](#the-operators-lock-on-a-resource)), and
run mutations stay on `process.runs.manage`.

```bash
tclaude agent permissions grant ops-manager resources.write --scope group=crew,infra
tclaude agent permissions grant ops-manager resources.read --scope resource=drawing_board:q4-roadmap
```

</details>

## Scoped grants

A grant can be narrowed to part of what its slug reaches:

```bash
tclaude agent permissions grant builder groups.members.spawn \
  --scope group=dev,staging --scope sandbox_profile=locked-down
tclaude agent permissions grant lead agent.retire \
  --scope target_agent=@self-spawned
```

`--scope` takes `dim=v1,v2` and repeats for multiple dimensions. The
evaluation rules:

- Within a dimension, matchers **OR** (`group=dev,staging` matches either).
- Across dimensions, scopes **AND** (every mentioned dimension must match).
- An unmentioned dimension is unconstrained.
- A scope that does not match decides nothing: the check goes on with the
  other sources, and if none passes, the request gets a 403.

### A grant adds, only Deny takes away

An agent's own grants, its groups' grants and the defaults add up. An action is allowed if
one of them covers it, so a grant without a scope makes one with a scope of the same slug
redundant. To take away what a group or the defaults give, use `deny`.

A grant with a scope can also **hold the agent back**: it then counts in place of what the
agent's groups and the defaults give, and the agent has the slug only within that scope.

```bash
tclaude agent permissions grant builder groups.members.spawn --scope group=dev --instead
```

`grant` says in its answer what the new grant adds to, or holds back. The same grant again
without `--instead` lets it add. A number (`--limit`) adds as well: when the agent has a higher
one from elsewhere, the answer says that it limits nothing, and `--instead` holds the agent to
it. A group's grant can hold back the defaults in the same way, for as long as an agent is in
the group: when it leaves, or the group is deleted, the defaults count again. Whoever shall stay
held back gets an entry of its own, with `--instead` or a deny.

A deny takes the place of the agent's own grant. To take the deny back does not bring that grant
back; `deny` says so when the grant had a scope. A retired agent keeps its denies, and they stand
when it is reinstated.

<details markdown="1">
<summary>Examples of overlapping grants and limits</summary>

Grants with a scope from before tclaude had this choice hold back, as they always did, and
so do those from an older file or an older linked machine. `permissions ls <agent>` lists
every source of a slug, and marks what is held back:

```text
  groups.members.spawn
      agent grant [group=dev], instead of what is below it
      held back: group crew
```

The choice goes with the grant into clones, exports, templates, spawn profiles and roles.

The registry advertises which dimensions each slug supports (`group`,
`spawn_profile`, `sandbox_profile`, `process_template`, `resource`,
`target_agent`, `channel`, `peer` for [remote actions](#federation-scopes),
`max` for how many chat channels an agent may have made, and proxy-specific
dimensions). Two relational matchers exist on `agent.retire`,
`groups.members.retire` and `agent.standdown`: `target_agent=@self-spawned`
(agents the grantee spawned) and `@descendants` (its spawn lineage, up to 64
generations). `agent.standdown` is reserved: nothing checks it yet. Lineage is
recorded only for agent-initiated spawns made after the feature existed;
reincarnation preserves descendants, but a clone is not a child.

Both `agent.spawn` and `groups.members.spawn` accept the three spawn dimensions.
A `sandbox_profile` scope is matched against the profile the spawn will
actually run under: the caller's explicit selection when it makes one, and
otherwise the ambient assignment it inherits — the group's sandbox profile,
else the global one. So a grant naming the profile an operator already set as
the group or global default admits a plain `tclaude agent spawn` that selects
nothing, and it is what lets a cron or trigger managed spawn — which never
selects a profile — fire under a scoped grant at all. Ambient global and group
layers compose underneath an explicit selection either way.

A group with no sandbox profile assigned and no global default leaves the
dimension undescribed, so a scoped grant there still fails closed.

A `sandbox_profile` scope also has to keep binding the child after the gate, so
a spawn admitted by such a grant is refused when the resolved launch would not
enforce the profile — whether because the mode omits the profile tiers outright
(Codex `danger-full-access`) or because the implementation stands the OS
boundary down while still composing them (`off` and `resource-only`). This
binds only the caller whose authority was *conditioned* on the profile. An
unscoped grant, an ownership-derived one, or a scope over `group` alone never
traded on it and is unaffected — the presence of a group or global assignment
somewhere in the deployment is not by itself a restriction. The same rule
applies to a cron/trigger managed spawn, where it is evaluated at fire time
against the launch the spawn profile resolves.

An unscoped spawn grant may select any saved sandbox profile, subject to
sandbox lineage. Omitting all inherited profiles remains human-only.

</details>

### Federation scopes

Remote actions use ordinary slugs with `--scope peer=<trusted-peer>[/<group>]`,
such as `message.direct`, `groups.members.spawn`, `agent.spawn`,
`routes.consume` and `sessions.watch`. All of them are in [Agent
grants](federation-peers.md#agent-grants-what-your-agents-may-do-remotely).
`agent.spawn` accepts only the peer, without a group suffix. Labels resolve to
trusted instance ids at grant time; `peer=` cannot be combined with any other
scope dimension.

Local and remote grants are disjoint: unscoped grants, local scopes, defaults
and group ownership never authorize remote actions, and peer-scoped grants never
authorize local actions. The exception is a peer you trust unrestricted: towards
it an agent's or a group's unscoped grant and the defaults count too, except for
operations that ask for an explicit peer grant. A deny blocks the slug in both
cases. The receiving operator must also grant the sending instance access to its
local groups. See
[Federation](federation-peers.md#peer-grants-what-a-peer-may-see-and-do) for the
two grant sets and worked examples.
`tclaude agent permissions peer-reach add|remove` merges one `peer=` matcher
into an agent's or group's grant without replacing the others; see
[Federation](federation-peers.md#discovery-what-your-agents-may-address).

### Denies are never scoped

`permissions deny` takes no `--scope`, by design. A deny is a hole punched in an
agent's authority, and a *scoped* deny would be a hole with edges you have to
reason about: it would remove one slice while silently leaving every other slice
granted, which reads like a narrowing but isn't one. If you want an agent to
have less, grant less — use a scoped grant. A deny means "not this agent, not
this slug, regardless of what any grant of this slug says." Only sudo passes it.

## How a request is decided

Putting the pieces together, one request — say agent `builder` running
`tclaude agent spawn dev` — is decided like this:

1. `agentd` resolves the caller's identity from the kernel. A human passes
   immediately; `builder` is an agent, so the gate applies.
2. The daemon collects every source that could supply `groups.members.spawn`:
   global defaults, `builder`'s group grants, per-conversation grants, active
   sudo elevations, grants contributed by ownership and membership, and the
   `groups.admin` umbrella.
3. Scoped rows count only if their scope matches this request (here, the `group`
   dimension must cover `dev`). Rows that do not match decide nothing, except a
   grant that [holds back](#a-grant-adds-only-deny-takes-away) what is below it.
4. An explicit deny of `groups.members.spawn` on `builder` shuts out every
   source of that slug but sudo. `agent.spawn` is checked on its own, and allows
   the spawn if `builder` has it.
5. If a source passes, the command runs and the audit row records which scope
   (if any) authorized it. If none passes, the result is a 403, recorded too,
   unless the call carried `--ask-human`, in which case the human gets the last
   word.

`tclaude agent permissions ls <agent>` shows the effective set the daemon
would consult, and for messaging specifically,
`tclaude agent groups why-can-i-message <target>` explains which path
authorizes a send.

### The operator's lock on a resource

<details markdown="1">
<summary>When an agent should leave a resource alone</summary>

A process template, a drawing board, a [wheel](wheels.md) or a live page can be
locked against agent changes. While it is locked, any change an agent makes is
refused with `resource_locked` (403), and no grant overrides that (not a slug, a
sudo elevation of another slug, group ownership or `groups.admin`), except
`groups.resources.lock` itself. Reads stay open: a group's members still read a
locked drawing board. For a process template the lock refuses a save, a delete,
a library-listing change, an unpin and an import over it; pinning it to another
group is still allowed. For a wheel it refuses every change, its owner agent's
too; drawing from it stays open. For a drawing board it refuses the agent's
patches, and for a page it refuses patches, eval, close and a re-show, by the
shower as well as by members.

The operator sets or clears a lock from the dashboard
(`POST /api/resource-locks`). An agent does it with
`tclaude agent resources lock|unlock <kind> <id>` (`POST /v1/resource-locks`;
not for a wheel, which only you, or a linked peer with the grant, lock and
unlock) when it holds `groups.resources.lock` in every group the resource
belongs to (each group a process template is pinned to); a resource in no group
needs an unscoped grant. The same grant lets the agent change the resource while
it is locked, as the operator can, including a re-show that replaces a locked
page, adopting a locked group page and a config-bundle import over a locked
template. The resource stays locked to everyone else. The slug is never
default-granted, never conferred by ownership or membership and not covered by
`groups.admin`: the operator grants it, for example scoped to one group:

```bash
tclaude agent permissions grant <agent> groups.resources.lock --scope group=design
```

`tclaude agent resources ls <group>` lists a group's processes, drawing boards and
pages with their locks, for its members (`groups.resources.read`). Holding
the lock in the group covers its drawing boards and pages, but not a template that
is also pinned to a group where you don't hold it: the list names those.

`tclaude agent resources rm <group> <id>` (`DELETE /v1/groups/{name}/resources/{id}`)
deletes a page or drawing board of the group, as the dashboard's 🗑 does. It
needs `groups.resources.write` in the group, which membership confers
(`drawing-boards.write` also reaches a drawing board), and a locked resource
needs `groups.resources.lock` as well. Deleting another agent's open page
closes it, so it also needs `groups.pages.manage`, as `page close` does. A closed page stays in the group's
Resources until someone deletes it; deleting is optional. An agent deletes its
own pages with `tclaude agent page rm` under `self.page`, with the same lock
rule.

An operator of a trusted federation peer can lock from their own dashboard only
as far as this node's grants to that peer reach: the group-scoped peer grant
`groups.resources.lock`, in every group the resource belongs to. Unrestricted
trust holds it; it is never granted by default. A federated agent never toggles
a lock on another node. Listing a group's resources there, with their locks,
takes the separate peer grant `groups.resources.read` (also held by unrestricted
trust, never by default). A process or drawing board lock is stored and is
removed when its drawing board or template is deleted, so a new resource with
the same id starts unlocked. A private page's lock ends when it is closed. A
page shared in a group is saved with its lock, and keeps it while closed and
when it is reopened. A resource is unlocked by default.

What a lock does not cover:
- It locks a page's tclaude-side state, not its content: an agent still
  serves the page from its own dev server or files, and a page still
  closes when its agent retires.
- A linked peer's operator reaching this node's process editor through peer view
  acts as an operator, not as an agent, so the lock does not refuse that. That
  is only so for process templates: a locked drawing board refuses a peer's
  change too, at any trust level. A peer's operator toggles a lock only with the
  grant above; a peer's agent never does.

</details>

## Sudo: time-bounded elevation

For work that needs a slug an agent doesn't hold — and shouldn't hold
permanently — the agent requests a bounded elevation:

```bash
tclaude agent sudo request agent.stop groups.members.spawn \
  --duration 30m --reason "winding down the review team"
tclaude agent sudo ls          # my active elevations
tclaude agent sudo ls --all    # everyone's (human view)
tclaude agent sudo revoke <id> # operator only: end one early (or --conv <agent>, or --all)
```

Review the rights and reason before approving. Sudo lasts five minutes by default,
up to one hour. The default blocklist excludes `permissions.grant` and `permissions.revoke`.
Check `agent.sudo` for local overrides. **Clearing the blocklist lets a temporary
grant create permanent access.**

The request waits for the human's answer for up to `--wait` (default 10m,
capped at 30m). The popup still auto-denies after the daemon's popup timeout
(60s by default) unless the operator extends it, and an extension never runs
past the agent's `--wait`. If the agent gives up first (it is killed, or its
command ends), the request is withdrawn on the spot, so an approval after that
is refused and no grant appears behind the agent's back.

The human form `sudo request --target <agent> <slugs…>` grants proactively
with no popup — the operator's own shell is the consent. Agents cannot use
`--target`.

The dashboard grants through the sudo variant of the permission editor (see
[Access](dashboard-access.md)). It can also narrow a grant with a scope and extend
one that is running. An extension keeps to the same maximum, measured from now,
and is recorded as `sudo.extend`.

### Use limits

A dashboard grant of a countable permission can also carry a use limit, for example
any group for 10 minutes, at most 5 agents. It ends at whichever runs out first, the
time or the count, and the daemon enforces both.

One permitted action is one use. The daemon takes the use atomically before the
action, so parallel requests cannot exceed the limit, and gives it back when the
request is refused or fails. Reading (`GET`), dry runs, import previews and a remote
control status check are free. Only actions that need sudo spend a use.

Check the remaining count before retrying a batch.

## Asking the human at the moment of denial

An agent can retry most changes with `--ask-human 60s`. Review the target in
[Messages](dashboard.md) and approve or deny this one command. The agent can wait up
to five minutes. An extension cannot outlast its timeout. If the command ends
or you leave the request unanswered, it gets no access.

## The audit trail

Open **Diagnostics › Audit** and filter by actor, target and time. A refused spawn
shows who tried it. A successful scoped action shows which grant matched.
For temporary access, follow the request, decision and commands run under sudo.

![An audit row recording a rejected spawn: actor, verb, target, detail, and outcome](assets/audit-denial.png)

The log includes proxy reads and writes made with your credentials. Ordinary reads
leave no entry, even on refusal. Look in chat and task activity for conversations.
Rows omit pane output and prompts. Spawn environment values are redacted. Rotate
any token you suspect was exposed.

Browse and filter the trail in the dashboard's **Diagnostics › Audit** view. Retention
defaults to 30 days; set `audit.retention_days` in
`~/.tclaude/data/config.json` to keep more, or a negative value to keep
forever. The hourly sweep re-reads the config, so changes apply without a
restart — and a corrupt config skips the sweep rather than pruning against a
guessed policy.

### The exit audit

Look for `managed_pane.exit` when an agent disappears. The row shows the launch phase,
exit code or signal, and links a requested stop to the command that caused it.
A failure during startup can explain why a new agent never appeared.
