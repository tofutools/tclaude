# Launch resolution

Changed a worker profile and still seeing the old model? An agent keeps a copy of its spawn profile. Even **Apply to selected** keeps the model. Use [morph](spawning-and-lifecycle.md#morph) to change it.

```bash
tclaude agent relaunch-policy show
```

## The rules

| When | What changes by default |
|---|---|
| Save a spawn profile | Future spawns use the edit. Existing agents keep their copy. |
| Resume | Group environment, group remote-control policy and sandbox profiles refresh. Explicit flags win. |
| Change group permissions or owners | Members gain or lose access immediately. |
| Edit a usage profile | Rules refresh every few minutes. |
| Compact | The agent gets current group text and its saved role brief again when the harness reports compaction. |

See [first launch](spawning-and-lifecycle.md#default-resolution) for precedence. A resume flag becomes the new explicit value. Morph pins just the fields it changes. Morphing back restores their previous settings.

Check **Changed since last launch** after waking an agent. If a sandbox profile disappeared or no longer works, the agent may start with its last saved policy. Review the warning before assigning work.

### Apply an edited profile

You changed a profile, and an agent started from it should follow too:

1. In the Library beside **Groups**, open the profile's menu and choose **Edit**.
2. At **Running agents**, click **Review running agents…**.
3. Check what would change for each agent, and tick the right ones.
4. Click **Apply to selected** and confirm.

![The profile worker, with what a re-apply would change for dave: the startup text changes, explicit settings are kept](assets/profile-apply.png)

**An idle agent is restarted, a busy one is skipped.** An agent with a running subagent, background shell or monitor counts as busy too. Try those again when that has finished. A stopped agent uses the edit next time. **Result** says how it went for each.

Startup text, role grants, environment entries and linked usage profiles can follow the edit. Harness, model, effort and directory stay as they are, and so do explicit choices, initial tasks and model gateways. Profiles with a higher priority win. Look closest at role grants and environment entries.

If the change is refused, the agent goes on with its old settings. If the change went in but the agent didn't come back, the new settings stay: wake the agent again.

<details markdown="1">
<summary>Permissions and grant changes</summary>

Preview and apply require `profiles.manage`. An agent also needs `agent.morph` for each target and must be able to launch a child with those settings. Disabled profiles cannot be applied.

Only grants still traceable to the original profile can change. Manual edits, revocations, sudo grants and group ownership stay as they are. Older agents without provenance keep their grants. Widening access requires `permissions.grant` within scope. Look for `permissions.reapply` in the audit log.

</details>

## Relaunch policy

Under **Config → Relaunch policy**, choose whether to refresh the group environment, group remote control and sandbox contents or reuse their last values. Even with reuse, a newly assigned sandbox profile applies. **Reuse can delay a restriction** you meant to enforce.

For harness config, `explicit-wins` keeps a pin, `tighten-only` allows a profile to restore read-only access, and `chain-wins` follows the profiles even when that allows writes. Older agents without launch records can lose a pin permanently under `chain-wins`.

These commands change global defaults. They require `relaunch-policy.manage`.

```bash
tclaude agent relaunch-policy set group_env reuse
tclaude agent relaunch-policy set harness_config tighten-only
```

### Per-agent overrides

Each row takes the first setting it finds in the spawn request, named profile, group default profile, global default profile and global policy, in that order. A clone inherits the source’s rows.

```bash
tclaude agent spawn crew --name worker --relaunch-policy group_env=reuse
```

Use `group_env=inherit` to follow the global policy through a profile override. Command-line rows override `--relaunch-policy-file`. Agents need `relaunch-policy.manage` to pin older settings that would otherwise refresh.

## Fields

<details markdown="1">
<summary>Look up a launch field, its key and when it changes</summary>

"Spawn flag" says whether a spawn request can set the field explicitly.

<!-- launch-fields:begin -->

### Fixed at first spawn

| Field | Key | On relaunch | Spawn flag | Why |
|---|---|---|---|---|
| Harness | `harness` | kept | yes | The conversation belongs to one harness; switching it is a morph. |
| Model | `model` | kept | yes | Kept as launched; a morph or an explicit resume flag changes it. |
| Reasoning effort | `effort` | kept | yes | Kept as launched; a morph or an explicit resume flag changes it. |
| Directory and worktree | `directory` | kept | yes | The harness keys the conversation to its directory; only an explicit move changes it. |
| Sandbox deny overlay | `sandbox_deny_overlay` | kept | yes | Stored with the agent and reapplied at every relaunch over whatever its profiles resolve to; its children inherit it with their own denies added. |

### Copied from the spawn profile at first spawn

| Field | Key | On relaunch | Spawn flag | Why |
|---|---|---|---|---|
| Spawn profiles used (named, group default, global default) | `spawn_profile` | kept (copy) | yes | A spawn profile is copied at spawn; editing it, or changing a group's default, affects new spawns only. |
| Per-agent relaunch policy | `relaunch_overrides` | kept (copy) | yes | The configurable rows a spawn or its spawn profile set for this agent are copied at spawn and override the global table for it; a row neither sets follows the global table, edits to it included. |
| Model proxy | `model_proxy` | kept (copy) | yes | Part of the spawn profile copy. |
| Sandbox mode | `sandbox_mode` | kept (copy) | yes | Part of the spawn profile copy. |
| Sandbox implementation | `sandbox_implementation` | kept (copy) | yes | Part of the spawn profile copy; the host must still support it. |
| Approval policy | `approval` | kept (copy) | yes | Part of the spawn profile copy. |
| Tool governance | `tools` | kept (copy) | yes | Part of the spawn profile copy. |
| Ask-user timeout | `ask_timeout` | kept (copy) | yes | Part of the spawn profile copy. |
| Auto-compact window and context window cap | `context_window` | kept (copy) | yes | Part of the spawn profile copy. |
| Context features (trims) | `context_features` | kept (copy) | yes | Part of the spawn profile copy; features the harness lacks are dropped. |
| Harness drives (Copilot API, Codex app-server, pi drive) | `harness_drives` | kept (copy) | yes | Part of the spawn profile copy; only harnesses with that drive accept it. |
| Fast mode | `fast_mode` | kept (copy) | yes | Part of the spawn profile copy. |
| Auto-review | `auto_review` | kept (copy) | yes | Part of the spawn profile copy. |
| Remote control (profile default) | `remote_control` | kept (copy) | yes | Part of the spawn profile copy; the group policy can still force it. |
| Auto memory | `auto_memory` | kept (copy) | yes | Part of the spawn profile copy. |
| Peer messaging | `peer_messaging` | kept (copy) | yes | Part of the spawn profile copy. |
| Include group startup context | `include_group_context` | kept (copy) | yes | Part of the spawn profile copy; the group context itself is a group setting. |
| SSH workaround | `ssh_workaround` | kept (copy) | yes | Part of the spawn profile copy. |
| Profile and explicit environment | `profile_env` | kept (copy) | yes | Part of the spawn profile copy; explicit entries stay explicit. |
| Profile startup context | `profile_startup_context` | kept (copy) | no | Part of the spawn profile copy; re-injection after compaction uses it. |
| Roles | `roles` | kept (copy) | yes | Which roles an agent has is part of the copy; their text is a referenced definition. |
| Sandbox profile named at spawn | `explicit_sandbox_profile` | kept (copy) | yes | An explicit choice stays; the named profile's contents are re-read. |
| Usage profiles named by the spawn or linked from its spawn profile | `usage_profile_links` | kept (copy) | yes | Which profiles is part of the copy; their rules are read live. |
| Role definitions (text) | `role_contents` | kept (copy) | no | The role text is delivered in the opening brief, and re-injection after compaction repeats the text resolved at spawn, so an edit to a role reaches new spawns only. |

### Used by the first spawn only

| Field | Key | On relaunch | Spawn flag | Why |
|---|---|---|---|---|
| Agent name and description | `identity` | not reapplied | yes | Set at spawn; a rename acts on the agent itself. |
| Initial message, saved prompts, attachments | `initial_brief` | not reapplied | yes | Delivered once, as the opening brief. |
| Chat thread for the task | `chat_thread` | not reapplied | yes | Where the opening task is posted, once. |
| Task link | `task_link` | not reapplied | yes | Set at spawn; later changes act on the agent itself. |
| Directory trust seeding | `trust_dir` | not reapplied | yes | Seeded once for the launch directory, which does not move. |
| Worktree sync and fetch | `worktree_setup` | not reapplied | no | Prepares the worktree before the first launch. |
| Auto-focus | `focus` | not reapplied | yes | Where the new agent is shown when it starts. |
| Group owner and permission overrides | `access` | not reapplied | yes | Granted to the agent at spawn; after that they are the agent's own and edited directly. A profile re-apply changes only the grants the profile gave that nobody has changed since; group ownership is not re-applied. |
| One-shot run, timeouts and queueing | `run_mode` | not reapplied | yes | Shape of the spawn call itself. |
| Unenforced-sandbox and break-glass acknowledgements | `launch_acknowledgements` | not reapplied | yes | A human's consent for one fresh spawn; never replayed. |

### Group and workspace settings

| Field | Key | On relaunch | Spawn flag | Why |
|---|---|---|---|---|
| Group environment | `group_env` | re-resolved, configurable | no | Group settings are kept current, for agents spawned before this table too (operator decision). |
| Group remote-control policy | `group_remote_control` | re-resolved, configurable | no | Group settings are kept current: a policy the group sets applies on relaunch, unless the spawn or a later resume set remote control explicitly (a flag, or a dashboard checkbox the operator changed); with no group policy the agent keeps its last state, live toggles included. Still clamped to what the harness supports. |
| Group and workspace sandbox-profile assignment | `group_sandbox_assignment` | re-resolved | no | Which profile a group or the workspace assigns is a setting, kept current. |

### Contents of referenced profiles and roles

| Field | Key | On relaunch | Spawn flag | Why |
|---|---|---|---|---|
| Sandbox profile contents | `sandbox_profile_contents` | re-read, configurable | no | Edits to a sandbox profile take effect on the next relaunch (operator decision). |
| Harness config posture | `harness_config` | configurable: explicit-wins (default), tighten-only, chain-wins | yes | Default chosen for least surprise, not maximum security: an explicit posture stays like any explicit flag. Tighten-only, where a narrower sandbox-profile posture always applies, is the security option. |
| Usage profile rules | `usage_profile_contents` | re-read | no | Usage rules are evaluated live, every few minutes. |

### Live, not a launch input

| Field | Key | On relaunch | Spawn flag | Why |
|---|---|---|---|---|
| Group startup context and mission | `group_startup_context` | live | no | Delivered in the opening brief; a resume keeps the conversation that holds it, so there is nothing to relaunch. Re-injection after compaction reads the group's current text. |
| Group and workspace usage-profile assignment | `usage_assignment` | live | no | Usage rules are evaluated live against the current assignments. |
| Group permissions and owners | `group_access` | live | no | Applied to members at once; no relaunch needed. |
| Member cap, notifications, re-injection after compaction | `group_runtime` | live | no | Read when used; not part of a launch. |

<!-- launch-fields:end -->

</details>

## Where the code still differs

The rules above are the specification. These rows do not follow it yet:

<!-- launch-gaps:begin -->

- **Model** (`model`): Of the resume paths only `tclaude session new --resume` takes a model flag; `agent resume` and `conv resume` do not.
- **Reasoning effort** (`effort`): Of the resume paths only `tclaude session new --resume` takes an effort flag; `agent resume` and `conv resume` do not.
- **Model proxy** (`model_proxy`): Reincarnate and clone drop the model proxy. A re-applied spawn copy does not change it yet; the agent keeps the value from its first spawn.
- **Group environment** (`group_env`): With agentd down, watch mode and conv resume reuse the stored group environment, and say so. A clone that joins another group takes that group's environment, unless it keeps its source's.
- **Group remote-control policy** (`group_remote_control`): Watch mode and conv resume keep the remote-control state stored at the last launch while agentd is not running, and so does a clone that joins another group for its sandbox.
- **Group and workspace sandbox-profile assignment** (`group_sandbox_assignment`): With agentd down, watch mode and conv resume reuse the stored sandbox policy, and say so.
- **Sandbox profile contents** (`sandbox_profile_contents`): With agentd down, watch mode and conv resume reuse the stored contents, and say so. A Codex clone with a generated profile always re-reads them, and a clone that joins another group for its sandbox takes that group's current profiles.
- **Harness config posture** (`harness_config`): With agentd down, watch mode and conv resume keep the stored posture, as does a resume that falls back to the stored policy when the profiles cannot be read at all; the setting applies on the agent's next ordinary resume.

<!-- launch-gaps:end -->
