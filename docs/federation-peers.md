# Connect and share

Alice wants her agent `lead` to ask Bob's builders for a review. Bob chooses which group
accepts mail. Alice chooses who can send it.

For your first connection, [follow the setup guide](federation-setup.md). Already
paired? Start with [Bob's grant](#peer-grants-what-a-peer-may-see-and-do).

## Joining

Get a join code from the hub admin. **Keep it private.** It can admit a machine and set
the certificate it trusts. Check the hub and certificate before committing.

In the dashboard:

1. Open **Fleet → Setup guide** and paste your private join code.
2. Compare the hub and certificate with the sender. If they match, choose **Join hub…** and confirm.

![Preview the hub before joining](assets/link-join.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation join --code-stdin --name alice --preview
# Supply the code again to join.
tclaude federation join --code-stdin --name alice
tclaude federation status
```

</details>

## Pairing

Machines in the same hub space can discover one another. Each operator compares
fingerprints over a separate channel before trusting the other machine.

In the dashboard:

1. In **Fleet → Setup guide → Trust your peers**, choose **Trust…** next to the desktop.
2. Compare the complete fingerprint with the one shown on the desktop. Confirm only if they match.

![Compare the desktop fingerprint](assets/link-trust.png)

Start with restricted trust. **Unrestricted** gives a peer operator control over most of
your dashboard, including permissions, sudo and your human inbox. Reserve it for
machines you control.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation peers
tclaude federation trust inst_… --label bob
# To withdraw trust later
tclaude federation untrust bob
```

</details>

## Peer grants: what a peer may see and do

On **Bob's machine**, let Alice's node send mail to `builders`. Share the roster if
Alice should see names and presence if she needs to see who's online.

In the dashboard:

1. Open **Fleet → ⚙ Fleet config → Peers** and select Alice.
2. Share **builders** for mail. Review the group and permissions before saving. The demo uses **hello** and **desktop**.

![Choose a group to share for mail](assets/link-share.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation grant alice message.direct --scope group=builders --for 7d
tclaude federation grant alice groups.roster.read --scope group=builders
tclaude federation grant alice groups.presence.read --scope group=builders
tclaude federation grants alice
```

</details>

### Time-limited grants

The example expires mail access after a week. The two read grants stay active. To end
mail access early, run `tclaude federation revoke alice message.direct --scope
group=builders`. Check pool grants too if access persists.

### Changing a peer's groups

Editing group settings takes `groups.settings`. Choosing a sandbox for new workers also
takes `groups.members.spawn.sandbox`. Check the target node before changing either.

For permission changes, look at [what the agent inherits](permissions-and-audit.md#a-grant-adds-only-deny-takes-away)
before granting `groups.settings.member-permissions`.

### The peer ceiling

When a peer edits local permissions, it can delegate only powers it holds within
its own scope. Removing a restriction can also widen access. Check inherited
permissions before removing a deny. Only the local operator can grant access to
other peers.

## Shared agent status

Share progress with `agents.status.read`. Give the reader the corresponding peer scope
on Alice's side.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation grant alice agents.status.read --scope group=builders
# On Alice's machine
tclaude agent permissions grant lead agents.status.read --scope peer=bob/builders
tclaude agent ls --remote
```

</details>

## Agent grants: what your agents may do remotely

On **Alice's machine**, let `lead` write to Bob's builders. Ask it to send a message
from its own session.

> **You, to the Steward:**
> **“Check what Bob shares with us and whether lead can write to group:builders@bob. Tell me what's missing before changing anything.”**

In the dashboard:

1. Open the local agent’s permissions and check the peer and group on its messaging grant.
2. For a group, use **Let agents use peers** in the setup guide. Check who will get access before confirming.

![Give a group access to a peer](assets/link-use.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent permissions grant lead message.direct --scope peer=bob/builders
# From lead's session
tclaude agent message group:builders@bob "Who can review PR 42?"
```

</details>

### Agent peer views: lifecycle and settings on a peer

Reading status and stopping a worker are separate permissions. To let an operations lead
stop and resume builders after Bob allows both actions, run `tclaude agent permissions
peer-reach add ops-lead --peer bob/builders --slug agent.stop --slug agent.resume`.

## Discovery: what your agents may address

Check what Bob shares before guessing an address. Use `name@bob` for one agent or
`group:builders@bob` for the group. If a name is missing, check roster access and the
agent's reach. In the sending agent's session, run
`tclaude agent groups why-can-i-message group:builders@bob` to trace the decision.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation remote
tclaude agent ls --remote
```

</details>

## Peer nodes

Share `node.read` to help a peer find a machine by operating system, capacity or labels.
Use those facts for [automatic
placement](federation-work.md#automatic-worker-placement).

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation grant bob node.read
tclaude federation nodes
```

</details>

## Local node pools

Put your test machines in a local pool to give them the same access. Adding a peer gives
it the pool's grants. Removing it leaves direct grants in place.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation nodes groups create test-rigs
tclaude federation nodes groups add test-rigs bob
tclaude federation grant group:test-rigs node.read
tclaude federation grants bob
```

</details>

## Node profiles and trust defaults

Reuse a profile for machines with the same trust, pools and launch rules. Review the
preview before applying it. A default profile affects future pairings. Use
`--no-default-profile` when trusting a machine that needs an exception.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation profile create rigs --file rigs.json
tclaude federation profile apply rigs bob
tclaude federation profile apply rigs bob --apply
```

</details>

## Enroll a node with a token

Join both machines to the hub first. On the controlling machine, issue a single-use
token for an existing profile. Send it privately. On the new node, preview what the controller offers you.
Enrollment gives the controller no access back. Review `become-node` separately if you
want to delegate control. Revoke unused tokens with `tclaude federation
enroll-token revoke TOKEN_ID`.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation enroll-token create --profile rigs --uses 1 --ttl 24h
# On the new machine
tclaude federation enroll MASTER_ID --token-stdin --preview
tclaude federation enroll MASTER_ID --token-file /private/enrollment-token
```

</details>

## Stable group grant identities

Grants follow the group ID through renames. A new group with a recycled name gets its
own ID. Use the ID from `tclaude federation grants` to revoke an old grant, for example
`tclaude federation revoke laptop groups.roster.read --scope group_id=12`.

## Per-group federation links

Click 🌐 on the group or run `tclaude federation links --group builders` to see which
peers are connected through group grants and routes.

## Group links and peer proposals

For two teams that regularly exchange mail, [propose a
link](fleet-ui.md#peer-proposals). Each direction needs approval. A link from A to B and
another from B to C gives A no access to C.

## Fleet health notices and watching

Mark a laptop as part-time if you expect it to disappear overnight. Watch the fleet
while you bring it back online.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation nodes health --peer bob --part-time
tclaude federation nodes --watch
```

</details>

## Live peer views from the CLI

Check a single peer from a shell. The results reflect what it shares with you.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation status --summary --json
tclaude federation view snapshot --node bob
tclaude agent ls --node bob --group builders --json
```

</details>
