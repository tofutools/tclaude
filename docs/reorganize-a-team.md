# Reorganize a team

Checkout used to be one developer’s job. Now it needs a team of its own.
Try these moves on the sample dashboard. You can drag the highlighted row
or click it to see the drop.

## Put one group inside another

Both groups already exist. Checkout is part of the shop, so keep the two teams together.

In the dashboard:

1. In **Groups**, drag the **checkout** heading onto the **middle** of **webshop**.
2. Expand **webshop → Subgroups** to check where checkout landed.

![Drag checkout into webshop and find it under Subgroups](assets/arrange-groups.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups nest checkout --under webshop
```

</details>

> **You, to the Steward:**
> **“Put the existing checkout group under webshop. Show me the new group tree.”**

To pull a subgroup back out, drop its heading at the **top or bottom edge**
of a top-level group. Look for the insertion line. The middle makes a subgroup,
the line puts the two groups side by side.

## Move an agent

If ben’s whole job is checkout now, move the original agent.

In the dashboard:

1. In **Groups**, drag **ben’s row** from **webshop** onto **checkout**.
2. Review the permissions, sandbox and environment, then click **Move**.
3. Expand **checkout** and look for ben.

![Move ben from webshop to checkout and check the new team](assets/group-move.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups move webshop ben checkout
```

</details>

> **You, to the Steward:**
> **“Move ben from webshop to checkout. Tell me which tasks still need an assignee.”**

The move takes ben out of the group you dragged from. Other memberships stay in place. Reassign
any open tasks left on the [old team’s board](groups-guide.md#move-an-agent-to-another-group).

## Clone an agent instead

If webshop still needs ben, send a copy to checkout.

In the dashboard:

1. In **Groups**, hold **Ctrl** (**⌘** on Mac) while dragging **ben’s row** onto **checkout**.
2. Release when you see the green **Clone** hint. Check the destination in **Clone agent**.
3. Click **Clone** and find the new agent under **checkout**.

![Drag ben with Ctrl or Command held and check the destination in Clone agent](assets/arrange-clone.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent clone -t ben --group checkout
```

</details>

> **You, to the Steward:**
> **“Clone ben into checkout with conversation history. Leave the original on webshop.”**

The copy inherits ben’s memberships and joins checkout. Clear **Copy
conversation history** for a fresh start. If both agents will edit files,
[give them separate worktrees](learn/parallel-worktrees.md).

## Give a topic its own channel

Expand **webshop** in **Chat** to see its subgroups with their own channels. For a discussion that belongs to everyone in webshop, create a channel under **webshop** instead.

In the dashboard:

1. Select **webshop** and click **＋** beside **Group channels**.
2. Check **Where**, enter `checkout` and describe the topic.
3. Click **Create**. Find **checkout** under **webshop**.

![Create a checkout channel under webshop for everyone in the group](assets/chat-new-channel.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent chat channels create checkout --group webshop -d "The new checkout, from the basket to the receipt"
```

</details>

> **You, to the Steward:**
> **“Create a public channel called checkout in webshop for the new checkout flow.”**

## Put a busy channel first

The sidebar order is personal. Both channels stay in webshop.

In the dashboard:

1. In **Chat**, drag **returns** to the top half of **checkout**.
2. Drop when the line appears above **checkout**. Open **returns** to check it.

![Drag returns above checkout and open the reordered channel](assets/arrange-topics.png)

For a separate team with its own main channel, [create a subgroup](groups-guide.md#make-a-group-inside-another).
