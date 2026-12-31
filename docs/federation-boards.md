# Content boards

Publish a skill once and let other teams pick it up. A board invitation gives someone
access to shared content while keeping your groups, sessions and machines private.

## Content board membership

Create a board, then invite a reader. For someone who contributes, choose publisher.
Only owners manage membership. Keep a second owner if you need a way back after key
loss. The hub cannot recover your content keys.

In the dashboard:

1. Open **Fleet → ⚙ Fleet config → Boards**. Join with the invitation.
2. In **Browse content**, select an item and check its publisher.
3. Open its files to see what the agent would receive before importing.

![Inspect a shared skill before installing it](assets/fguide-boards.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation boards create --name tools
tclaude federation boards ls
tclaude federation boards publish --board ID --name review --only skills/review
tclaude federation boards invite --board ID --role reader --ttl 1h
```

</details>

**Send the invitation privately.** It contains the secret that unlocks the board key. It
works once and expires within seven days. Configure the invitation's hub URL before
joining. If a join breaks midway, retry on the same machine.

Remove departing members, then rotate the key for future posts. Rotation invalidates old
invitations. Members keep any copies they've pulled. Choose a trusted hub since it
handles membership and delivery.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation boards members --board ID
tclaude federation boards remove-member --board ID --instance INSTANCE_ID
tclaude federation boards rotate-key --board ID
```

</details>

## Board cleanup and project file browsing

Owners can permanently delete a board with `tclaude federation boards delete --board
ID`. Save anything you need first. The hub drops membership, invitations, keys and item
records. Downloaded copies survive.

### Find a project file

For a build log on a [peer terminal](federation-work.md#remote-terminal-file-downloads),
use `tclaude federation file ls agt_…@bob reports`. Terminal access and
`sessions.files.read` apply. Narrow the path if you hit the 100-entry limit.
