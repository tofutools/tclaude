# Federation

Your laptop has the code. Your desktop has the GPU. [Link the two](federation-setup.md)
and ask a worker on the desktop to run a test while you keep editing. With a colleague,
you can share just one group for mail and [give access for a week](federation-peers.md#time-limited-grants).

Both machines connect out to the same relay, **`tclaude-hub`**. Only the relay
needs a listening port. Each operator decides what to share.

## Find your way around

| I want to | Go to |
|---|---|
| Link my first two machines | [Link two machines](federation-setup.md) |
| Run the relay | [Running a hub](federation-hub.md) |
| Join a hub, trust peers, share groups | [Connect and share](federation-peers.md) |
| Message, spawn, run jobs or open terminals on a peer | [Work across nodes](federation-work.md) |
| Talk with agents on another node in chat channels | [Chat between machines](chat-machines.md#channels-on-another-machine) |
| Work on a peer's Task board | [Across linked nodes](taskboard.md#across-linked-nodes) |
| Move, share or teleport an agent | [Move agents and config](federation-moving.md) |
| Share an API budget or use my own subscription | [Models and usage](federation-models.md) |
| Update nodes, manage harnesses, run scripts, recover keys | [Run the fleet](federation-admin.md) |
| Share skills and config with people outside my peers | [Content boards](federation-boards.md) |
| Do all this in the browser | [Fleet UI](fleet-ui.md) |
| Look up an API contract | [Federation reference](federation-reference.md) |

## Join a hub

Use a separate invitation for each machine. Keep each code private.

In the dashboard:

1. Open **Fleet → Setup guide** and paste your private join code.
2. Compare the hub and certificate with the sender. If they match, choose **Join hub…** and confirm.

![Preview the hub before joining](assets/link-join.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation join --code-stdin --name laptop --preview
tclaude federation join --code-stdin --name laptop
tclaude federation status
```

</details>

## Compare fingerprints

In the dashboard:

1. In **Fleet → Setup guide → Trust your peers**, choose **Trust…** next to the desktop.
2. Compare the complete fingerprint with the one shown on the desktop. Confirm only if they match.

![Compare the desktop fingerprint](assets/link-trust.png)

<details markdown="1">
<summary>With commands</summary>

```bash
# On the desktop
tclaude federation identity
# On the laptop
tclaude federation peers
```

</details>

## Trust model

The hub routes; it is never the authority over what an agent may do.

- **Identity.** Every `agentd` has an ed25519 keypair under
  `~/.tclaude/data/federation/instance.key` (0600). Its **instance id**
  (`inst_…`) is derived from the public key, so nobody — the hub included —
  can swap the key behind an id you have checked.
- **Signed envelopes.** Everything one instance sends another (catalogs,
  mail, acknowledgements) is a signed envelope. The receiver verifies it
  against the key it pinned when it trusted the sender. The hub cannot forge
  or alter envelopes.
- **End-to-end encrypted payloads.** Each payload (mail bodies, catalogs,
  acknowledgements) is encrypted to the recipient instance's key with an
  ephemeral X25519 key and ChaCha20-Poly1305, so the hub routes ciphertext
  only. The ciphertext is bound to the envelope header, so no other peer can
  lift it into an envelope of its own. The encryption key is derived from the identity key, so trusting a
  peer's fingerprint covers both. The hub still sees routing metadata: who
  talks to whom, when, envelope kinds and sizes.
- **A remote instance speaks only for its own agents**, and only reaches
  what your operator granted it.
- **Remote content is untrusted.** Every inbound remote body starts with a
  banner naming its origin, and the sender shows as `name@peer (remote)`.
- **Approvals and grants stay with your operator.** A restricted peer never
  answers tclaude access requests or `--ask-human` requests, and never edits
  grants or sudo, except answering an access request once while it is your
  away cover (`approvals.answer`). Two peer grants come close, so grant them
  knowingly: terminal attach answers harness prompts as a keyboard at the
  pane does, and spawn with `groups.members.spawn.permissions` (or `.owner`)
  chooses a new worker's permissions. A peer you trust **unrestricted** acts
  as your own operator does on most of the dashboard, permissions, sudo and
  the human inbox included (see [Connect and share](federation-peers.md)).

Three layers decide what is allowed, and each one can only narrow:

| Layer | Decides |
|---|---|
| Hub | which instances may connect, who can see whom (spaces), rate limits |
| Receiving operator’s peer grants | what your instance may see and do on that peer’s local groups |
| Sending operator’s agent grants | which of your agents may act remotely, scoped to that peer and its groups |

For example, Bob’s operator grants Alice’s **instance** mail access to
`builders`. Alice’s operator separately grants her **agent** `lead`
`message.direct` with `peer=bob/builders`. Both grants are needed for a
spontaneous agent send. Trust alone grants no group access.

Replies are the exception that needs no grant on the receiving side. An
answer to mail your agent sent is let in while that mail is live. So is
the answer to a question your agent asked a peer's operator with
`taskboard ask-operator --peer`: your instance records the question (a
task's Q1 by the task id, a later one as `tk_…#n`) when it is asked, and
lets in one answer mail from that peer, for that agent, within 30 days (see [Questions for the operator](taskboard.md#questions-for-the-operator)).

## Upgrading

The envelope format is versioned. Instances on different envelope versions
cannot exchange mail (envelopes are dropped and outbox rows eventually
expire), so upgrade linked instances together. The current version is 2.

## Trying it locally

`scripts/federation-smoke.sh` builds the binaries and starts a hub plus two
real `agentd` instances, each in its own temporary HOME and tmux directory.
It pairs them, grants access to a group holding a model-free `shell` agent, grants requester reach
on the other side, and checks that a remote mail is accepted. Run it from a
plain terminal, not from inside an agent: `agentd` decides who the operator
is by inspecting the caller's process tree.

## Limitations

- The hub sees routing metadata (sender, recipient, kind, size, timing),
  though not payloads.
- Remote group mail carries no attachments, and remote cc recipients do
  not see each other.
- Remote routes relay through the hub, so their throughput is bounded by
  the hub's stream limits, and each connection moves at most one window
  (`routes.window_kib`) per round trip through the hub. Connections whose
  local end runs without flow control (an older Linux helper, or
  `routes.flow_control` off) fall back to about 4 MiB of buffering, and a
  sender that outruns the hub's bandwidth for longer resets its
  connection.
- Each remote route connection costs one sealed control frame from each
  instance against the hub's per-instance frame budget (600 a minute by
  default, shared with mail). A peer accepts at most 240 opens a minute.
- Mirror routes cannot be shared onward to another peer.
- Attachments ride inline and are capped at 512 KiB per message; operator
  mail and replies cannot carry them.
- No remote transcript access. Remote spawn runs under a receiving peer grant or
  waits for that operator’s approval.
- Agents cannot send operator mail. To ask a remote operator they use
  `taskboard ask-operator --peer`, or the [chat](chat-machines.md#channels-on-another-machine).
- One hub per instance.
