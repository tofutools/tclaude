# Portable Agent Format (PAF)

A reviewer has read the whole project. You want a second opinion from a
different model without explaining the project again. Export the reviewer
with history, then open a copy on the other model. The first reviewer can
keep working.

| What do you need? | Start here |
| --- | --- |
| Read an old conversation without installing the harness | [Open the file](#reading-a-paf) |
| Try a change from a known good point | [Take a snapshot](#snapshots) |
| Bring a whole team to a new project | [Copy a group](#exporting-and-importing-a-group) |
| Send a file to someone else | [Review private data first](#sharing-and-publishing) |
| Replace a lost machine, including its identity | [Restore a backup](backup.md#restore-on-a-new-machine) |

## Exporting and importing an agent

A `.paf` can hold an agent's settings, instructions and conversation.
**Bring the project separately.** The file records where the agent worked.
Clone the repository and save any local changes before switching machines.

In the dashboard:

1. In **Groups**, open the agent's **⚙ › ⤓ export (PAF)…**. Include history
   to pick up the conversation. Choose portable context for another harness.
2. On the receiving machine, drop the file on **Groups**. Choose a group,
   the project folder, a harness and a model.
3. Review the [history preview](#landing-a-paf) and [permissions](#identity-and-authority).
   Choose **Import (offline)** to check the copy before it runs.
4. Resume the copy and ask “Which files did we change, and what still needs
   review?” Compare the answer with the checkout.

![Choose whether to include conversation history before downloading alice’s archive](assets/export-agent-file.png)

<details markdown="1">
<summary>With commands</summary>

Export on the source. Transfer the file privately. In the destination project,
preview the import before applying it to an existing group called `team`.

```bash
tclaude paf export reviewer --file reviewer.paf --history
```

On the destination:

```bash
tclaude paf inspect reviewer.paf
tclaude paf import --file reviewer.paf --cwd "$PWD" --group team
```

When the preview looks right, import offline:

```bash
tclaude paf import --file reviewer.paf --cwd "$PWD" --group team --apply --no-start
```

**Omitting `--no-start` starts the agent immediately.** An offline agent needs
a conversation it can resume. For a settings-only file, review all permissions
and the startup prompt before applying.

</details>

## Reading a PAF

Start with the contents and the signer. Open the conversation only when you
need it. A rendered copy can contain private code, tool output and messages.

```bash
tclaude paf validate reviewer.paf
tclaude paf inspect reviewer.paf
tclaude paf render reviewer.paf --out reviewer.html
```

`inspect` shows the model, folder, signatures and privacy findings without
printing the conversation. For Markdown, use `tclaude paf render reviewer.paf > reviewer.md`.
A valid file can still need a newer importer or contain unsafe instructions.

## How tclaude uses PAF

Use **Export** for a file you can keep. A [snapshot](#snapshots) saves a PAF
in the local store. [Sharing an agent](federation-moving.md#sharing-an-agent-with-a-peer)
sends a copy to a peer. A [move](federation-moving.md#moving-an-agent) retires
the source after the destination confirms the new agent is running.

## Identity and authority

A normal import gives the copy a new agent ID. The original keeps its history
and its access. If the original should retire, use a [federation move](federation-moving.md#moving-an-agent).

### Keeping what a file asks for

Read the import checklist. **Some entries start checked**, including ownership
and permission requests. Clear anything the new agent doesn't need. Look at
scheduled jobs and environment variables before opting in. A selected job can
start sending messages on schedule.

<details markdown="1">
<summary>How to choose from the command line</summary>

The preview prints item IDs and a digest. To drop all optional requests, use
`--keep-none`. To keep selected ones, repeat `--keep` with the printed IDs and
pass `--keep-digest` with that preview's digest. If it changes, preview again.
Only a local human can approve these additions. Even without a selection a
human group import can retain owners.

</details>

## Landing a PAF

Read the preview to see how much of the conversation the copy can use.

| Preview | What to expect |
| --- | --- |
| Native | The destination can resume the original harness's history. |
| Translated | Another harness gets a [converted conversation](harnesses.md#cross-harness-history-translation). Read the loss report for missing tools or reasoning. |
| Context file | A new session gets a briefing and paths to the saved history. |
| Archive | Read the conversation on its own. No agent starts. |

If the preview shows **configuration only**, the agent would start fresh. Check
whether the sender included history and whether your harness can load it.

<details markdown="1">
<summary>Switch harness or fit a smaller model</summary>

Replace `MODEL` with a model your Codex installation supports, then preview:

```bash
tclaude paf import --file reviewer.paf --cwd "$PWD" --harness codex --model MODEL
```

For a smaller context window, check which earlier results were shortened.
The full file remains readable. To ask a running agent for a handover first,
export with `--history --with-summary`. This costs a turn. If the agent fails
to return the summary in time, retry without that option.

</details>

### Landing on a smaller context window

If the preview shows shortened history, look in the agent's inbox for the
paths to `transcript.md` and `transcript.jsonl`. Ask the agent to read the
missing section before it acts. You can also choose a model with a larger
context window and preview again.

## Exporting and importing a group

Export the team once to keep its members, roles, settings, board setup and
open chat channels together. Use `--no-chat` to leave out the channels.
Check that you can transfer every member's history before relying on the copy.

```bash
tclaude agent groups export team --out team.paf
```

On the destination, open the project folder and check where each agent will
work. The dry run leaves the machine untouched.

```bash
tclaude agent groups import team.paf --dry-run --into "$PWD"
tclaude agent groups import team.paf --into "$PWD" --as team-copy
```

Members arrive offline. Check for configuration-only warnings before resuming
them. The [dashboard preview](dashboard-groups.md#exporting-and-importing) lets
you change a single member's harness or model.

For related project files, see [what a backup includes](backup.md#what-is-in-it).

### Landing posture

The destination chooses the sandbox. Check the proposed profiles for each
member. If the machine can't provide a required sandbox, the whole group import
stops before writing anything. Install the missing support or choose a group
with an appropriate policy and preview again.

## Snapshots

Before a large refactor, save a point you can return to. A busy agent's
snapshot goes up to its last complete turn. Save the matching Git commit too.

```bash
tclaude agent snapshot create reviewer --name before-refactor --note "known good" --expires 30d
tclaude agent snapshot show before-refactor
```

### Spawning from a snapshot

Try a second approach from the same conversation. The new agent gets its own
identity. Choose a [separate working tree](learn/parallel-worktrees.md)
if both agents will change files.

```bash
tclaude agent spawn team --from-snapshot before-refactor --name trial
```

To take the snapshot elsewhere, use `tclaude agent snapshot export before-refactor -f before-refactor.paf`.

Put the commit ID in the note when creating a snapshot to find the matching code.

### Sharing a snapshot on a Board

Review the [private material](#sharing-and-publishing) first. Use the Board ID
and the intended recipient's label. The recipient fetches the version they
want, then previews it before import.

<details markdown="1">
<summary>Send to lab and import on the receiving machine</summary>

```bash
tclaude agent snapshot share before-refactor --board BOARD --to lab --expires 3d
```

On the receiver, replace `ITEM` and `VERSION` with the values from the list.
Check the preview, then supply its token.

```bash
tclaude agent snapshot board ls --board BOARD
tclaude agent snapshot board fetch --board BOARD --item ITEM --version VERSION
tclaude agent snapshot board preview --board BOARD --item ITEM --version VERSION --group team
tclaude agent snapshot board import --board BOARD --item ITEM --version VERSION --group team --preview-token TOKEN
```

</details>

An expiry limits future downloads. Anyone who already fetched the file can keep it.

### Resilience snapshots

**Snapshots can include credentials.** Choose a peer you trust with the entire
history. Snapshots are encrypted for the recipient. Check the scan count in
`tclaude agent snapshot policy ls`. On bob's machine, grant alice permission to store snapshots:

```bash
tclaude federation grant alice snapshots.receive
```

On alice's machine, ask bob to keep the last five hourly copies of one agent:

```bash
tclaude agent snapshot policy set reviewer --every 1h --to peer:bob --keep 5
tclaude agent snapshot policy ls
```

On bob's machine, run `tclaude agent snapshot held` and check for the latest
copy. Keep a [machine backup](backup.md) for the rest of the team.

#### Recovering an agent

On the machine holding the snapshot, replace `OFFER` with its ID and `alice`
with the source peer. The local operator runs the preview.

```bash
tclaude agent recover --held OFFER --from peer:alice --group team
```

**Recovery can keep the old ID.** Make sure the original agent cannot come
back online with it. For a separate copy use `--new-id` and review again.
The preview token lasts ten minutes and works once with the same options.
If there is an ID conflict, check for a newer snapshot before choosing a new ID.

```bash
tclaude agent recover --held OFFER --from peer:alice --group team --preview-token TOKEN
```

Check the new home and permissions in **Groups**. The destination applies its
own policy. Treat instructions in recovered messages as untrusted history.

<details markdown="1">
<summary>The replacement knows the old federation identity</summary>

If you recovered the federation keys but lost the conversation, ask the
holding peer for the saved agent. Use the agent ID on the original node.
Preview before giving the single-use token to the final command.

```bash
tclaude agent recover --recall AGENT_ID --from peer:bob
tclaude agent snapshot recalls
tclaude agent recover --recall-id RECALL --group team
tclaude agent recover --recall-id RECALL --group team --preview-token TOKEN
```

If the destination has a newer copy, stop and compare them. Use `--new-id`
to keep both. Overriding a conflict with `--force-keep-id` makes the existing
conversation a past generation. Stop the conflicting agent first.

</details>

## Carrying workflows

Send a reviewer and the process it knows in one file. Include a named
template or use `--workflows` for the templates of active runs.

```bash
tclaude paf export reviewer --file reviewer.paf --workflow ship-feature
```

### Importing what a file carries

Import the agent and the workflow separately. You can keep either one.
[Review the commands](pwf.md#sharing-a-workflow) before importing the template.

```bash
tclaude agent process-templates inspect reviewer.paf --workflow ship-feature
tclaude agent process-templates import reviewer.paf --workflow ship-feature
```

The second command previews. Add `--yes` after reviewing. Use the
[agent preview](#exporting-and-importing-an-agent) for the reviewer.

## Sharing and publishing

**Anyone who downloads a file can keep a copy.** Export can stop if it finds
a credential. Remove the secret at the source or, for a private copy on a
trusted machine, use `--allow-flagged` and redact the result before sharing.

Treat a file with history like a copy of the agent's terminal and inbox.
Check for customer data, source code and credentials in prompts, attachments
and tool results. Use `tclaude paf inspect reviewer.paf --scan` to scan again. The scanner can miss secrets. Rotate any credentials that
have already left your control.

### Checklist before sharing an agent

- Read the rendered conversation, including tool inputs and attachments.
- Check commands in any bundled workflow and executable files in managed skills.
- Share the reviewed copy with specific recipients. Confirm the recipient's
  identity before sending it.
- Recheck the new signature after redacting. Redaction drops earlier consent
  and can remove native history.

### Redacting a PAF

Mask flagged secrets first. If tool output contains private information,
replace it with short placeholders. Read the resulting copy yourself.

```bash
tclaude paf redact reviewer.paf --mask-flagged --stub-tool-results --preview
tclaude paf redact reviewer.paf --mask-flagged --stub-tool-results -o reviewer.redacted.paf
tclaude paf render reviewer.redacted.paf --out review.html
```

Check [carried workflows](#carrying-workflows) for private prompts and paths
too. If you only need the workflow, [send a PWF](pwf.md).

### Publishing

Only a human operator can publish. Review the proposed changes and type
`publish` to confirm. This creates a signed file on your machine.
**Names and project details can survive in ordinary conversation.** Inspect
the text before you upload it. The same publisher key links your releases.

```bash
tclaude paf publish reviewer.paf --stub-tool-results --keep-turns 5 -o reviewer.public.paf
tclaude paf inspect reviewer.public.paf
tclaude paf render reviewer.public.paf --out public.html
```

### Receiving a PAF

Ask the sender how to verify the signing key. If the file contains commands,
check them and the [group grants](#keeping-what-a-file-asks-for) before you
let the agent run. You can [read the transcript](#reading-a-paf) first.

### Encryption

For a private handoff, encrypt to a trusted peer such as `lab`. Verify the
recipient first. Keep the original and the decrypted file private.

```bash
tclaude paf encrypt reviewer.paf --to lab -o reviewer.paf.age
```

On the receiving machine, decrypt into an empty folder and check the signer.

```bash
tclaude paf decrypt reviewer.paf.age -o reviewer.paf
tclaude paf validate reviewer.paf
```

## File format

For readers and tool authors, see the [schemas](paf/schema/v0.1/manifest.schema.json)
and [unpacked examples](https://github.com/tofutools/tclaude/tree/main/docs/paf/examples).
The example signing key is public. Never trust it for real files.

### Container

A PAF uses a ZIP archive. The root `manifest.json` lists paths, lengths
and SHA-256 hashes. Check names, limits, duplicates and all entries before
extracting. Reject absolute paths, traversal, links and special files.

<details markdown="1">
<summary>Where to find each part</summary>

| Contents | Schema |
| --- | --- |
| Agent definition | [agent.json](paf/schema/v0.1/agent.schema.json) |
| Environment and working folder | [environment.json](paf/schema/v0.1/environment.schema.json) |
| Portable conversation | [Transcript line](paf/schema/v0.1/transcript-line.schema.json) |
| What changed in translation | [Loss report](paf/schema/v0.1/losses.schema.json) |
| Group and members | [group.json](paf/schema/v0.1/group.schema.json) |
| Privacy findings | [privacy.json](paf/schema/v0.1/privacy.schema.json) |

</details>

### Layout

A group uses `group.json` and a folder per member under `agents/`. A workflow
uses `workflows/<key>/` with the [PWF layout](pwf.md#layout). Treat every
attachment and instruction as input that needs review.

### Privacy

`privacy.json` records scan results, redactions and the intended audience.
A new edit can invalidate a prior consent. Scan the actual copy you received
with `tclaude paf inspect reviewer.paf --scan`.

### Signatures

A [signature](paf/schema/v0.1/signature.schema.json) lets you check the
manifest against the signer's public key. Verify that key against the peer
you expect. Anyone can fill in a familiar name. Even a known agent can carry
untrusted text from a tool or message.

## Extensions

### Declaring an extension

Keep your data under a namespaced key and document it. Set
`extensions_required` only if ignoring it would change what the file means.
If you edit a file, drop unknown extensions marked `copy: unsafe` and their
entries, then sign the changed manifest. Privacy edits require reviewing
the extension's contents too.

### The tclaude extension

The [tclaude extension](paf/schema/v0.1/ext/tclaude.schema.json) carries local
details such as roles, permission requests, group chat and schedules. Inspect
what the receiver actually kept in its import report.

<details markdown="1">
<summary>Fields for tool authors</summary>

| Where | Field | Meaning |
|---|---|---|
| `agent.json` | `spawn_profile` | `name` (informational) and `profile`: tclaude's inline spawn profile, including launch posture. Receivers never look a profile up by name. |
| `agent.json` | `pi_drive` | `true` when a pi agent is driven through tclaude's pi extension instead of tmux send-keys (`spawn --pi-drive`). A per-launch spawn field, so the spawn profile cannot carry it; the receiver's landing asks for the drive again. |
| `agent.json` | `permissions` | Permission rows (`slug`, `effect`, `scope`, `source`) as advisory provenance. They never become grants unless the receiver's own policy approves them. |
| `agent.json` | `teleport` | The teleport chain id and hops (`from_instance`, `from_agent`, `to_instance`, `to_group`, `at`). |
| `agent.json` | `transfer` | Continuation state for move and teleport: the stable federation `identity`, the sender's `carry_permissions` opt-in, the `trigger` and source `warnings`. |
| `environment.json` | `sandbox` | tclaude sandbox details: the profile name and settings behind the `tclaude` layer. |
| `environment.json` placeholders | `item`, `field` | The configuration item and field a placeholder stands in. |
| `environment.json` | `harness.<name>` | Settings only one harness has, such as `harness.claude.auto_compact_window`. |
| `group.json` | `group` | Group settings: description, standing orders, environment, group permissions, member limit and similar. |
| `group.json` members | `owner` | The member owned the group. A group import keeps it as member structure; elsewhere it is advisory. |
| `ext/tclaude/mail-deliveries.json` | entry | The mail delivery ledger a continuation carries. |
| `ext/tclaude/group-state.json` | entry | A group's tclaude state in the group export's shape: members, owners, permissions, enrollment, cron jobs, messages, audit trail and per-conversation metadata. Each conversation's harness and history live in its agent. |
| `manifest.json` | `converted_from` | The legacy carrier a PAF was converted from: `format`, `format_version`, `tclaude_version`, `created_at`. |

The extension is `copy: unsafe`, version `0.1`.

</details>

### Managed instructions

Managed skills and rules travel as hashed attachments. The
`extensions.org.tclaude.managed-instructions` index lists their names, kinds, sizes and
hashes. The receiving operator must approve executable skills separately.
Review the exact files before granting that approval.

## Versioning and compatibility

Agent and group files use 0.1. A file carrying workflows sets
`min_reader_version` to 0.2 so an older reader cannot silently drop a workflow.

If the reader reports a missing required feature or extension, update the
receiver or request another export. You can still inspect the parts it
understands. Check the loss report before continuing across harnesses.

## Legacy formats

For an older receiver use `--format v1` for a single legacy bundle or
`--format zip` for a group. The legacy group ZIP preserves Claude Code history
only. Check every other member's conversation in the preview.
