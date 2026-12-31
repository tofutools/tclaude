# How much they may do

You give an agent as much freedom as you like, and take it back when you like. There are four
questions, and each has a place of its own:

| Question | Where you set it |
|---|---|
| What may it do with the other agents and teams? | [Rights](#what-may-it-do-in-tclaude) |
| What may it touch on your machine and on the internet? | [Sandbox](#what-may-it-touch) |
| Before what does it stop and ask? | [Permission mode](#before-what-does-it-ask) |
| What may it cost? | [Limits](#what-may-it-cost) |

You can begin without setting any of them. This page tells what holds from the start, and goes
on with the webshop team from [Your organization changes](changing-organization.md) for
the rest.

## What may it do in tclaude?

**From the start,** an agent looks after itself: it writes in its group's chat, works on its
tasks on the board, and makes room in its context when that is full. With the permissions
that [Install](install.md) sets up it can also clone itself. It can't start new agents in its
team, retire others, or change a team.

### Let it lead

An owner of a group starts and retires agents in it, changes its settings, and can make others
owners too. All that in this group only.

> **You, to the Steward:**
> **“Make ada an owner of webshop.”**

In the dashboard:

1. In **Groups**, open **webshop** and choose **⚙** beside **ada**.
2. Choose **make owner** and check for the owner badge.
   To undo this, choose **revoke owner** from the same menu.

![Make ada an owner of webshop](assets/webshop-owner.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups grant-owner webshop ada
tclaude agent groups revoke-owner webshop ada
```

</details>

### Allow something once

ada wants a group for the newsletter, and may not make one. So it asks you:

1. **An agent is requesting access** appears at the top of the dashboard. Click **Review**.
2. Read what it wants to do, and click **Approve** or **Deny**. Approve holds for this one
   command. If you do nothing, the answer is no.

![ada's request: permission for one command, groups.create, with the name newsletter, and the buttons Deny and Approve](assets/may-ask.png)

### Allow it for good

1. In **Groups**, open ada's **⚙** menu and choose **permissions**. It lists what ada may do,
   and where each permission comes from.
2. Click **Add a permission**, type a part of its name, and pick it.
3. Click **Save**. It holds at once.

![The permissions of ada: what it may do as the owner of newsletter, which it made, and of webshop, as a member, and what every agent may](assets/may-permission.png)

**Deny** takes something away, also what its groups give. Some things have two permissions, such
as `agent.spawn` and `groups.members.spawn`: to stop them, deny both. The agent can still ask
you, and a **+ sudo** that you give it counts for more.

<details markdown="1">
<summary>Only for a while?</summary>

**+ sudo** in the same menu gives an agent what you pick, for some minutes, or up to an hour.
Then it ends by itself.

</details>

When an agent gives rights to others, it can only give what it has itself.
[Permissions and audit](permissions-and-audit.md) has all of it.

## What may it touch?

**From the start,** on a new installation, an agent works in tclaude's own sandbox. It can read
the files on your machine and use the internet, but change little outside its own checkout.
tclaude's own data is closed to it.

You want it tighter, or wider? Make a **sandbox profile**, and give it to one agent, to a group,
or to all. Say nobody at the webshop should read your documents:

> **You, to the Steward:**
> **“The webshop's agents may not read my Documents folder. Make a sandbox profile for that and
> give it to the group.”**

In the dashboard:

1. In **Groups**, open the **⚙** menu beside **+ new group**, choose **🛡 sandbox profiles…**, and
   click **+ new sandbox profile**.
2. Give it a name. Under **Filesystem**, click **add path**, write the folder, and choose **Deny**.
3. Click **Save sandbox profile**, look at what will be written, and save it.

![A new sandbox profile, with Deny for the folder Documents under Filesystem](assets/may-touch.png)

<details markdown="1">
<summary>With commands</summary>

```bash
cat > private-folders.json <<'EOF'
{
  "name": "private-folders",
  "filesystem": [{"path": "~/Documents", "access": "deny"}]
}
EOF
tclaude agent sandbox-profiles create --file private-folders.json
tclaude agent sandbox-profiles group set webshop private-folders
```

</details>

**The folder has to exist.** If it doesn't, new agents with this profile don't start. One that you
start again keeps its old sandbox, with a warning, or doesn't start if it has none to go back to.

If you ask the Steward, it has you open the profile editor and writes a draft into it. You read
it and save it.

### Give it to a group

1. In **Groups**, click the **🛡** beside the group's name.
2. Choose the profile.

![The group webshop with the sandbox profile private-folders beside its name](assets/may-touch-group.png)

For one new agent, it's **Sandbox profile** in the spawn dialog. An agent keeps the sandbox that
it started with, until it's started anew. The lock **🔒** on its row tells you
[what holds](sandbox-guide.md).

Your agents can work with GitHub without having your login: see
[Credential proxies](proxies.md).

[Sandboxing](sandboxing.md) and [Network filtering](network-filtering.md) have all of it.

## Before what does it ask?

Each coding CLI has its own rules for when it stops and asks, for example before it runs a
command. That's **Permission mode** or **Approval policy** in the spawn dialog. You find those that
wait under **Stuck in a terminal** in the chat's list.

With a sandbox around it you may want to be asked less: it limits what a wrong command can
reach. In a project that's delicate, you may want to be asked more. Save what you like as a
[spawn profile](learn/team-setup.md#2-save-a-spawn-profile), one for each kind of work.

## What may it cost?

**From the start,** there's no limit. [**Usage**](usage-guide.md) shows what each agent and model has used.

> **You, to the Steward:**
> **“Tell me when we've used half of 200 dollars in a month. When it's all used, ask everybody to
> finish what they're doing, and start nobody new. Stop them at 240.”**

In the dashboard:

1. Open **Usage**, and click **Set a limit…** under **Limits**.
2. Click **Monthly spend cap**, and write your own amount.
3. Look at the steps below it: who is told at which part of it, and when agents are stopped.
   Change them as you like, and click **Save limit**.

![A new limit of 200 dollars a month and its steps: tell the operator at 50 percent, ask the agents to wrap up at 100, and stop them at 120](assets/may-cost.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude usage limit add --name monthly --period month --budget 200 \
  --step 50:notify:operator --step 80:notify:agent+operator \
  --step 100:wrap-up --step 100:block-spawn --step 120:hard-stop
tclaude usage rules
```

</details>

A limit in money counts for everything together, or for one group. You can also
[give each agent a budget](usage-guide.md#give-each-agent-a-budget) of its own. If you have a subscription, the amount is an estimate, and
you can set a limit on its quota instead, for everything together.

[Usage limits and budgets](usage-and-costs.md#usage-limits-and-budgets) has all of it.

## What did they do?

**Diagnostics › Audit** lists who did what, when, and what was refused.

## And if you change your mind

- **Stop one:** the dot on its row. **Stop a team:** the red button above its agents. The
  conversations are kept, and you can start them again.
- **Take a right away:** **Deny** under **permissions**, or **Remove** if you gave it to this agent
  alone. It holds as soon as you save.
- **Take the lead away:** **revoke owner** in ada's **⚙** menu.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent permissions ls ada
tclaude agent permissions grant ada groups.create
tclaude agent permissions deny ben self.clone
tclaude agent sandbox-profiles ls
tclaude usage limit add --scope group --group webshop --name weekly --period week \
  --budget 100 --step 80:notify:operator --step 100:wrap-up --step 100:block-spawn
```

</details>
