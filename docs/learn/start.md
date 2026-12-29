# Start: one agent, then a team

You begin with one agent in a project of yours. Then you meet the Steward, your guide
through tclaude. Then your one agent gets a team, and you follow the work in the chat.

**You need:** [tclaude installed](../install.md), its dashboard open, and a git
repository to try things in. Here it's `~/code/my-project`. For the pull requests in step 3
it has to be on GitHub, with the [GitHub CLI](https://cli.github.com/) (`gh`) installed and
logged in.

## 1. Your first agent

Agents live in **groups**. A group is a team that works in the same folder.

In the dashboard:

1. In **Groups**, click **+ new group**. Name it `hello`, choose **Use existing directory**,
   pick your project's folder, and click **Create group**.
2. In the new group, on the **Agents** line, click the blue button with a person and a plus.
3. Name the agent alice, and write its first task under **Initial msg**:

    > **“Read this project and tell me in three sentences what it does.”**

4. Under **Harness** is a coding CLI that you have installed. Pick another if you like, leave
   the rest as it is, and click **Spawn**.

![The spawn dialog, joining group hello. Name is alice, the initial message asks for a three-sentence summary of the project, and Harness and Model are left at their defaults.](../assets/learn-dashboard-spawn.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups create hello
tclaude agent groups set-default-dir hello ~/code/my-project
tclaude agent spawn hello --name alice --worktree alice \
  --initial-message "Read this project and tell me in three sentences what it does."
```

</details>

> **You, to the Steward (✦ at the bottom right of the dashboard):**
> **“Make a group called hello for ~/code/my-project, and start an agent there called alice,
> in a worktree of its own. Ask it to tell me in three sentences what the project does.”**

alice's terminal opens in **Collab**; after the commands, open it with the **eye** on alice's
row in **Groups**. If it asks whether you trust the folder, answer it
there. Until then alice waits under **Pending spawns** in **Groups**, where **focus** opens
the terminal again.

In a git repository alice gets a checkout and a branch of its own, so it doesn't touch your
files. The dialog begins them at the newest state on the remote, without what you haven't
pushed. If that can't be fetched, the agent doesn't start: untick **Fetch latest worktree
base**, or choose **(no worktree — use CWD above)** under **Worktree**.
[Worktrees](parallel-worktrees.md) tells more.

**This is the real session.** Type in it, as in any coding CLI. Back in **Groups**, alice
has a row that shows whether it works, waits for you, or is done:

![The group hello lists alice, which is working, with its model below the buttons.](../assets/learn-dashboard-groups.png)

- The **eye** opens the terminal.
- The **dot** switches the agent off, and wakes it again with its whole conversation.
- **⚙** has everything else.

[The member row](../dashboard-groups.md#the-member-row) explains the rest.

## 2. Meet your guide

tclaude can do a lot, and you don't have to learn it all first. Click **✦ Steward** at the
bottom right, then **Summon the Steward**. It's an agent that knows tclaude and sees your
setup.

> **You, to the Steward:**
> **“What can I do on this page?”**

![The Steward answering "What can I do on this page?" on the Groups tab, listing what you can do from there and offering to show you the spawn button.](../assets/learn-steward-guide.png)

Some more things to say to it:

- **“Brief me.”** It tells you what waits for you, most urgent first.
- **“Show me where I change the model.”** It puts a ring around the button.
- **“Set up a group for each of my repositories.”** It shows you a plan. For what it has no
  permission for, a card appears with **Approve** and **Deny**.

**Ctrl .** hides the window and brings it back. More about it:
[Companion and Steward](../companion.md).

## 3. A team

There's more to do than one agent gets done. You could start two more agents yourself. Or
you make alice the lead, and it takes on whom it needs. An owner of a group may start and
retire agents in it.

> **You, to the Steward:**
> **“Make alice an owner of hello.”**

In the dashboard: in **Groups**, open alice's **⚙** menu and choose **make owner**.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups grant-owner hello alice
```

</details>

Then open **Chat**, click the channel `hello`, and write:

> **You, in #hello:**
> **“@alice The README has typos, and the config loader has no tests. Take on two people,
> each in a worktree of its own, have each open a pull request, and tell me here when I should
> look.”**

alice answers under your post, and the work goes on in that thread:

![The chat: in the channel hello you asked alice for two things. In the thread, alice says that bob and carol are on it, and later that both pull requests are up, and asks with two buttons whether to retire them once they're merged](../assets/learn-chat-team.png)

- **Somebody needs an answer from you?** It's under **Waiting for you**, at the top of the
  chat's list, also on your phone. Often you only pick one of the options.
- **No answer?** The agent may be asking for a permission in its own terminal. Then it's under
  **Stuck in a terminal** in the same list: open the terminal from there and allow it.
- **You want to see for yourself?** In **Groups**, bob and carol have rows like alice,
  with their branch, their pull request and its checks. Open any terminal and type.
- **What's next?** The group's [task board](../taskboard.md) lists it, if you or alice
  put it there.

[Working with your agents](../working-with-agents.md) goes on from here.

## Where to go now

- **[Your organization changes](../changing-organization.md):** a team of its own for
  something that has grown, extra hands for a week, a second project, and smaller again.
- **[Set up your team](team-setup.md):** tell every new agent in a group what it should know,
  and save how your agents start.
- **[Keep agents going](keep-agents-going.md):** full contexts, check-ins, and bringing back
  earlier work.
