# Move agents and config

[Share](#sharing-an-agent-with-a-peer) to keep both copies. [Move](#moving-an-agent) to
hand over the work. [Teleport](#teleport-yourself-to-another-node) for an agent that
needs another machine for part of a task.

Without a hub, carry a [setup file](#portable-local-setup-bundles) or an [agent
archive](#portable-local-agent-bundles).

## Sharing an agent with a peer

Bob allows Alice to send a reviewer into `reviewers`. Alice sends the setup. Add
`--history` only after reviewing the conversation for credentials and private material.
History travels verbatim.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation grant alice agents.receive --scope group=reviewers
```

</details>

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation share-agent reviewer bob --group reviewers
tclaude federation share-agent reviewer bob --group reviewers --history
```

</details>

Bob previews the import in his project and chooses the local name before applying.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation offers
tclaude federation offers import OFFER_ID --cwd "$PWD"
tclaude federation offers import OFFER_ID --cwd "$PWD" --name received-reviewer --apply
```

</details>

## Moving an agent

In the dashboard:

1. In **Groups**, drag a worker to the receiving group or use **⚙ → move to…**.
2. Verify the destination. The demo cancels here and leaves alice on the laptop.
3. When you do move a worker, preview the offer on the destination. Check the folder and confirm the worker is running before retrying a move.

![Check the destination on the desktop and cancel the move](assets/move-peer-agent.png)

A move needs native history. The source retires once the destination confirms the new
launch is running. If the connection drops, check the move ID on the source and verify
the destination before abandoning. Otherwise you risk running two copies.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation move-agent worker peer-name --group receiving-group
# On the receiving instance, preview and explicitly import as usual:
tclaude federation offers import OFFER_ID --cwd /local/project
tclaude federation offers import OFFER_ID --cwd /local/project --apply
# On the source instance:
tclaude federation moves ls
tclaude federation moves show OFFER_ID
tclaude federation moves abandon OFFER_ID
```

</details>

## Direct operator moves

The receiver chooses whether to launch immediately. Restricted senders need
`agents.receive` on the group and a landing policy. If the receiver cannot resolve a
directory automatically, check the offer inbox and choose a directory locally.

## Teleport yourself to another node

An agent with `self.teleport` scoped to the peer can take its work to another machine.
Include a note with the next step. Use `--clone` to keep working here too.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent teleport laptop --group helpers --note "Continue investigating the failing test"
tclaude agent teleport group:debuggers --group helpers --clone --credentials local
tclaude agent teleport --node auto --require 'os=linux' --group helpers
tclaude agent teleport status
tclaude agent teleport --home --group helpers
```

</details>

### Keep a paused backup

Use `--keep-paused-backup` if you might need to resume locally. Report results before
returning. If the destination fails, check that the remote copy has stopped before
recovering the source.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent teleport server --group helpers --keep-paused-backup
tclaude agent teleport report "Fixed the index; committed abc123 and ran the tests"
tclaude agent teleport --home --note "Findings and next steps"
# On the origin, the operator or an agent with covering agent.resume authority:
tclaude agent teleport recover SOURCE_AGENT_ID
```

</details>

## Receiving agent working directories

The receiver controls where the agent lands. Check that the repository exists there and
that the intended branch is checked out. For a manual import, supply `--cwd`. Transfer
uncommitted changes separately.

## Message history across nodes

Select the original node and open **Messages** to search old mail. The agent's
conversation history and the node's message archive are separate.

**`node.messages.read` exposes private messages across every group on the machine**,
including human notifications. Unrestricted peers have it. Sending direct messages
alone gives no access to the archive.

## Receiver-approved permission carry

Permissions stay behind by default. To request specific permissions, use
`--carry-permissions` and have the receiver approve each allowed permission for the
destination group. Review the import before launching.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation grant node-a agents.receive.permissions --scope group=support --permission-slug groups.members.spawn
```

</details>

## Managed instructions on agent transfers

Managed skills and rules travel in a private overlay for the agent. Review them as part
of the transfer. They affect how that agent works without installing global rules.

## Keeping resilience snapshots for a peer

To store encrypted [resilience snapshots](paf.md#resilience-snapshots) for Alice, grant
`snapshots.receive` explicitly, even with unrestricted trust. Expect automatic uploads
after that.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation grant alice snapshots.receive
```

</details>

## Offering configuration to a peer

Offer just the roles or profiles your colleague needs. The receiving operator previews
the differences and can decline even with unrestricted trust.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation grant alice config.offer
```

</details>

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation offer-config bob setup.json
tclaude federation offer-config bob --only roles --only profiles
```

</details>

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation offers
tclaude federation offers import OFFER_ID                  # fetch if needed, then preview
tclaude federation offers import OFFER_ID --only roles --apply
tclaude federation offers decline OFFER_ID
```

</details>

## Portable local setup bundles

Export the setup to a private file and preview it on the target. Review the diff before
applying. **`--replace` can remove local settings.**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude config export --file setup.json
tclaude config import --file setup.json                 # preview and diff
tclaude config import --file setup.json --apply --replace
```

</details>

## Portable local agent bundles

Use a signed [Portable Agent Format](paf.md) archive. Protect the file like the
conversation inside it. Verify the sender and inspect the preview in the destination
project before applying.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent bundle export reviewer --file reviewer.paf --history
tclaude agent bundle import --file reviewer.paf --cwd "$PWD" --group team
tclaude agent bundle import --file reviewer.paf --cwd "$PWD" --group team --apply
```

</details>
