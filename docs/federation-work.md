# Work across nodes

For a quick review, [send mail](#sending). For a port, [ask for a
worker](#remote-spawn-requests) that can answer follow-up questions. For a test run with
a clear exit code, [submit a job](#remote-one-shot-jobs).

These examples use Alice and Bob from [Connect and share](federation-peers.md).

## Remote sessions

In the dashboard:

1. In the combined **Groups** view, expand **builders@desktop**.
2. Filter for **dora** and check the status beside the name. If a worker is missing, check what the peer shares.

![Find dora in a remote group and check the agent’s status](assets/find-peer-agent.png)

> **You, to the Steward:**
> **“How do I watch for waiting sessions in Bob’s builders group?”**

Start with a list of sessions. Bob can share just the builders. Alice can keep the list
open to hear when someone needs attention.

<details markdown="1">
<summary>With commands</summary>

```bash
# Bob shares sessions of agents belonging to builders:
tclaude federation grant alice sessions.read --scope group=builders
# Alice lists them as the operator:
tclaude federation sessions bob
tclaude federation sessions                 # all trusted peers
tclaude federation sessions bob --notify    # print/bell on new waits until Ctrl-C
# To let Alice's lead agent list them too:
tclaude agent permissions grant lead sessions.read --scope peer=bob/builders
```

</details>

## Sending

Address a worker by name and peer. Replies follow the original message home. Check [both
grants](federation-peers.md#peer-grants-what-a-peer-may-see-and-do) if the first message
fails.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent message bob-agent@bob "can you review PR 42?"
tclaude agent reply MESSAGE_ID "done"     # replies to remote mail go back over federation
```

</details>

### Remote groups

Use `group:builders@bob` to reach a team. Add `--role reviewer` to reach only reviewers. Bob must share `groups.roster.read` to make roles visible.

### Attachments

For a single recipient, ask Bob to allow `message.attachments` too. Review the file for
secrets before sending. Group mail carries text only.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent message bob-agent@bob "Build log attached" --attach build.log
```

</details>

## Operator to operator

Write directly to Bob when you need the person running the machine. Pairing is enough
for operator mail.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation notify bob "are your agents done with the release?" --subject release
tclaude federation inbox --unread          # messages remote operators sent you
```

</details>

## Human inbox across your own nodes

Select your other machine and open its human inbox to read notifications and answer
questions. Use unrestricted trust only between machines you control. It exposes private
mail and approval prompts.

To cover one group, grant `human.inbox.read` and `human.inbox.answer` on that group.
Check unread notices with `tclaude federation human-inbox laptop`.

## What waits for you in the chat

Grant `human.chat.read` on a group to include its private channels. Reading direct
messages requires an unscoped grant. Answering as you also takes `human.chat.answer`.
Use `tclaude federation human-chat PEER off` to turn off coverage even for an
unrestricted peer.

## Operator access requests

If a trusted peer already shares something with you, request the missing action from its
dashboard. Name the group, say why you need it and give an end time. If you have no
active grant, [contact the operator](#operator-to-operator) first.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation access request --node bob --permission message.direct --group-id 7 --reason 'Coordinate the task' --ttl 1h
tclaude federation access status --node bob --id ID
```

</details>

## Away mode and a covering operator

Pick a trusted operator and set an end time. **Terminal control lets them type approval
answers.** Check which groups they can reach and review `approvals.answer` before
forwarding. **`approvals.answer` covers the entire machine** during coverage, even when
terminal access covers one group. It allows a one-time decision on a live request.
Use `tclaude federation return` to end coverage early. Revoke the session grants
separately when Bob finishes.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation grant bob sessions.read --scope group=builders
tclaude federation grant bob sessions.attach --scope group=builders
tclaude federation grant bob approvals.answer
tclaude federation away --cover bob --until 2h
tclaude federation away                    # show current coverage
tclaude federation return                  # stop forwarding and delegation
```

</details>

## Remote spawn requests

Alice can ask for a worker in a visible group. Bob can review the request or allow
automatic starts with a fixed profile, directory and limit. Check `tclaude federation
requests --all` before retrying a timeout. A late worker can still arrive after
abandonment.

<details markdown="1">
<summary>With commands</summary>

```bash
# Bob’s operator: auto-approve Alice’s requests under a local worker profile
tclaude federation grant alice groups.members.spawn --scope group=builders --profile worker --cwd /work/builders --max-live 2

# Alice’s operator: let lead request workers in Bob’s builders
tclaude agent permissions grant lead groups.members.spawn --scope peer=bob/builders
# Alternatively: tclaude agent permissions grant lead agent.spawn --scope peer=bob

# Alice’s lead agent
tclaude federation spawn-request builders@bob --brief "port the parser to Go" --name parser-port --role worker
```

</details>

### The brief as a chat thread

**Everyone in the channel can read the brief.** With chat enabled and a suitable link,
choose a channel, continue an existing thread or use `--channel none`.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation spawn-request builders@bob --brief "port the parser" --channel plans  # default: the group's channel for tasks
tclaude federation spawn-request builders@bob --brief "take this one" --thread po_1a2b3c4d5e6f
tclaude federation spawn-request builders@bob --brief "quietly" --channel none           # no thread
```

</details>

### Launch settings a peer may choose

Bob can delegate model or effort separately. Granting `groups.members.spawn.all` lets
the caller pick sensitive settings including the sandbox. Prefer an approved profile.

### Managing a peer's node

Check the node before changing global defaults or creating groups. The peer enforces its
own grants and shows why unavailable controls are grey.

### The remote spawn dialog

Open the destination group and pick its profile. Type a path on the receiving machine.
The directory browser sees your own filesystem.

## Automatic worker placement

Need a Mac with Codex? Ask for the least busy matching test machine. If none qualify,
check the [node labels and grants](federation-peers.md#peer-nodes).

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation spawn-request --node auto --group builders --require 'os=darwin,harness=codex,label=test-rig' --prefer least-loaded --brief "run the native tests"
tclaude federation spawn-request --node group:gpu-pool --prefer most-free-ram --brief "build the model" --json
```

</details>

## Remote one-shot jobs

The receiver registers a repository and authorizes a group. **Only run code you trust.**
Even a test command can execute code in the selected ref. Use an exact commit when
comparing machines.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation repos add project --url ssh://git@example.com/team/project.git \
  --clone /work/project --group builders
tclaude federation grant master jobs.run --scope group=builders --max-live 2
```

</details>

Run on the requester using the registered alias. Save the job ID to recover output after
a disconnect.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation job run --node linux-box --repo project --ref main \
  --group builders --harness shell --command 'go test ./...' --timeout 1800
```

</details>

If a job stops unexpectedly, check its output and whether it changed the checkout
before retrying. Use `tclaude federation job acknowledge-stopped ID --acknowledge-stopped`
only after reviewing those effects.

## Remote group routes

To reach a service under review, share `routes.consume` on the publishing group. Give
the consumer the same permission for that peer and group. The consumer opens a private
[route](group-routes.md) in a local group it belongs to.

<details markdown="1">
<summary>With commands</summary>

```bash
# Bob’s operator: let Alice’s instance consume routes in svc
tclaude federation grant alice routes.consume --scope group=svc

# Alice’s operator: let consumer open Bob’s routes
tclaude agent permissions grant consumer routes.consume --scope peer=bob/svc

# Alice’s consumer agent, a member of local group team
tclaude agent routes open api-server/api@bob -g team
```

</details>

## Live pages

A page an agent shows is for the dashboards of the daemon it runs on. A linked
instance's view, restricted or not, never gets a page's address or token. To
watch a page from another machine, open that daemon's own dashboard there: see
[Live pages](live-page.md#viewing-pages-from-another-machine).

## Remote terminals

Start read-only. **Interactive access permits every keystroke**, including approval
answers. Press **Ctrl+]** to detach. The host can list viewers and disconnect one with
`tclaude federation kick VIEWER_ID`.

<details markdown="1">
<summary>With commands</summary>

```bash
# Target operator: share discovery and the chosen terminal mode.
tclaude federation grant bob sessions.read --scope group=builders
tclaude federation grant bob sessions.watch --scope group=builders
# Interactive mode permits all keyboard input, including approval answers.
tclaude federation grant bob sessions.attach --scope group=builders

# Viewer operator, or a local agent with the matching peer-scoped grant:
tclaude federation sessions alice
tclaude federation attach agt_…@alice --read-only
tclaude federation attach agt_…@alice
# Ctrl-] detaches this viewer without stopping the agent.

# Target operator: inspect viewers and disconnect one immediately.
tclaude federation viewers
tclaude federation viewers agt_…
tclaude federation kick VIEWER_ID
```

</details>

### Remote terminal file downloads

Use a live viewer with `sessions.files.read` to fetch a project file. Ask for the exact
relative path if the directory listing is incomplete.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation file get agt_…@bob reports/build.txt --output build.txt
```

</details>

## Delivery

Mail retries for up to seven days. Check the outbox before resending. Accepted means the
peer took delivery. Ask for a reply if you need to know someone read it.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation outbox     # queued → sent → accepted | refused | expired
```

</details>

## Activity audit

Look up the peer and time of a refused action. Give an agent `federation.audit.read`
only if it should see activity metadata across the fleet.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation audit --peer bob --since 24h
```

</details>
