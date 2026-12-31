# Start: one agent, then a team

You begin with one agent in a project of yours. Then you meet the Steward, your guide
through tclaude. Then your one agent gets a team, and you follow the work in the chat.

**You need:** [tclaude installed](../install.md), its dashboard open, and a git
repository to try things in. Here it's `~/code/my-project`.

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

Open alice’s terminal with the eye in **Groups**. Look for the three-sentence
summary. Ask a follow-up there, such as “Which file should I read first?”

- **The terminal in Collab is the real session.** Type in it, as in any coding CLI. If it asks
  whether you trust the folder, answer it there.
- **Your own files stay as they are.** In a git repository alice gets a checkout and a branch
  of its own. From the dialog, they begin at the newest state on the remote, without what you
  haven't pushed.
- **alice's row in Groups** shows whether it works, waits for you, or is done. The **eye** opens
  its terminal, the **dot** switches it off and wakes it again with its whole conversation, and
  **⚙** has [everything else](../dashboard-groups.md#the-member-row).

<details markdown="1">
<summary>alice doesn't start?</summary>

- **It waits for an answer:** under **Pending spawns** in **Groups**, **focus** opens its terminal.
- **The newest state can't be fetched:** untick **Fetch latest worktree base** in the dialog,
  or choose **(no worktree — use CWD above)** under **Worktree**.
  [Worktrees](parallel-worktrees.md) tells more.

</details>

## 2. Meet your guide

tclaude can do a lot, and you don't have to learn it all first. Click **✦ Steward** at the
bottom right, then **Summon the Steward**. It's an agent that knows tclaude and sees your
setup.

Try it with a question:

![The Steward's window. You asked "What can I do on this page?", and it lists what one can do on the Groups tab and offers to show you the spawn button.](../assets/learn-steward-guide.png)

Some more things to say to it:

- **“Brief me.”** It tells you what waits for you, most urgent first.
- **“Show me where I change the model.”** It puts a ring around the button.
- **“Set up a group for each of my repositories.”** It shows you a plan. For what it has no
  permission for, a card appears with **Approve** and **Deny**.

**Ctrl .** hides the window and brings it back. More about it:
[Companion and Steward](../companion.md).

## 3. A team

Make alice the lead, and it takes on whom it needs: an owner of a group may start and retire
agents in it.

> **You, to the Steward:**
> **“Make alice an owner of hello.”**

In the dashboard:

1. In **Groups**, open alice's **⚙** menu.
2. Choose **make owner**.

![alice's menu in Groups is open, with make owner in it.](../assets/learn-make-owner.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups grant-owner hello alice
```

</details>

Then tell it what there is to do. You can do that in its terminal, as before. Here you use the
[chat](../chat.md), where you can follow the whole team. For the pull requests, the project has to be on
GitHub, with the [GitHub CLI](https://cli.github.com/) (`gh`) installed and logged in.

1. Open **Chat**, and click the channel `hello`.
2. Write what you want done, and click **Send**:

    > **“@alice The README has typos, and the config loader has no tests. Take on two people,
    > each in a worktree of its own, have each open a pull request, and tell me here when I
    > should look.”**

3. alice answers under your post, and the work goes on in that thread. When it asks you
   something, pick an answer.

![The chat: in the channel hello you asked alice for two things. In the thread, alice says that bob and carol are on it, and later that both pull requests are up, and asks with two buttons whether to retire them once they're merged](../assets/learn-chat-team.png)

All questions to you are under **Waiting for you**, at the top of the chat's list, also on your
phone. And if you want to see for yourself: in **Groups**, bob and carol have rows like alice,
with their branch, their pull request and its checks.

<details markdown="1">
<summary>No answer?</summary>

The agent may be asking for a permission in its own terminal. Then it's under **Stuck in a
terminal** in the chat's list: open the terminal from there and allow it.

</details>

[Working with your agents](../working-with-agents.md) goes on from here.

## Where to go now

- **[Your organization changes](../changing-organization.md):** a team of its own for
  something that has grown, extra hands for a week, a second project, and smaller again.
- **[Set up your team](team-setup.md):** tell every new agent in a group what it should know,
  and save how your agents start.
- **[Keep agents going](keep-agents-going.md):** full contexts, check-ins, and bringing back
  earlier work.
