# Fleet UI: linked nodes

A worker on the build server needs an answer. Pick the server in the tab bar, answer
there and click **⌂** to come back. [Link two machines](federation-setup.md) to try it.

## Node chips and switching

Use **Alt+1** for home and **Alt+2** through **Alt+9** for peers. With more than four
nodes, type a name in the dropdown. If the picker is grey, hover over it to see why.

## Fused nodes

Open **nodes ▾** and tick the machines you want together. Try **Groups** to find a
worker, **Terminals** to watch it and **Messages** to read its mail. Hiding a node keeps
its terminals open.

### Share a group

On the sending machine:

1. Open the peer’s sharing controls and choose the group.
2. Check the direction of access before confirming **Share**.

![Share a group with a trusted machine](assets/link-share.png)

### Let the other group reply

On the receiving machine:

1. Select the shared group.
2. Choose **Allow messaging**, check the target and confirm **Give access**.

![Let the shared group contact an agent on the other node](assets/link-use.png)

## The map

Choose **Fleet → Map** to see who's online. If Fleet takes you straight to setup, check
your [hub connection](federation-peers.md#joining).

## A peer's dashboard (remote node view)

Check the node name before editing. A peer can share some tabs or actions and keep
others private. Click **⌂** for your own settings.

### Requesting access from a peer

Open **Hidden from you** in the access pill and click **request…** next to a feature.
**Leaving the group blank asks for every current and future group.**

If you already have an active grant, [ask for
access](federation-work.md#operator-access-requests) to a missing action. The other
operator decides what to share.

## Groups on several nodes

Read the suffix on each group. `builders@desktop` and `builders@laptop` can have
different people and permissions even when their names match.

Click a group's `@node` suffix to open its own dashboard. For a worker marked
**away**, follow the destination label to reach the running copy.

## Messages on several nodes

Choose **Messages** with several nodes selected. Filter by folder or sender, then check
the node on the message before replying.

## The 🌐 marker

Click 🌐 next to a group to see which peers have access. A green dot means a linked node
is online. Check whether a grant comes from a pool before revoking it.

## Cross-node group links

In the group link dialog, choose **To → Peer node 🌐**. Pick a shared group and check the
direction. For a conversation, request both directions and check that both have been
accepted.

## Peer proposals

Choose **Propose…** on a trusted peer in **⚙ Fleet config**. Preview the groups and
links together. The peer sees names, descriptions and member counts. Tick **include
member list** only if you want to share names too.

## Fleet administration (⚙ Fleet config)

Open **Fleet → ⚙ Fleet config** or search for **Fleet administration** in the command
palette.

- [Peers](federation-peers.md) controls who can reach your groups.
- [Hub](federation-hub.md#remote-hub-administration) manages invitations and spaces.
- [Model gateways](federation-models.md) lets a peer use your provider account.
- [Run the fleet](federation-admin.md) covers updates and key recovery.

## Boards (⚙ Fleet config → Boards)

Choose **Browse content** to find a shared skill across your boards. Review the
publisher and contents before importing. A [board invitation](federation-boards.md)
shares content without giving the recipient access to your machine.
