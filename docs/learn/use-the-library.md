# Start agents from the Library

Alice is working on checkout. You want a second opinion from Codex.
Drag one **agent profile** into her group for a reviewer, or drag a
**group template** to bring in a developer and a reviewer together.

Open **Groups** and look on the right for **Library**. If it’s folded away, click the handle on the right edge. The examples use
[alice in hello](start.md) and saved cards with example names. If your
Library is empty, [save a profile](#save-an-agent-as-a-profile) first.

## Start one agent

In the dashboard:

1. Search the Library for `codex`. Compare the models on the matching cards.
2. Drag **sol-codex** from **Agent profiles** onto the **hello** group header.
3. Check **joining group**, folder and sandbox. Name the agent `oliver` and enter “Read the last change. Name one missing test. Do not edit any files.”
4. Click **Spawn**. Open oliver’s row in **hello** to follow the review.

![Drag a Codex profile into hello and start a reviewer](../assets/library-one.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent profiles ls
tclaude agent spawn hello --profile sol-codex --name oliver --initial-message "Read the last change. Name one missing test. Do not edit any files."
```

</details>

## Add a mixed team

This example starts with alice alone again.

Suppose you want Claude Code to write a regression test and Codex to review
the patch. Check that both CLIs are installed and signed in on the machine
where the team will run.

To build **review-pair** yourself, [save a profile](team-setup.md#2-save-a-spawn-profile)
for each CLI. Click **＋** beside **Group templates**. Use **+ add agent**
for each member. Pick a **Launch profile** and give each a specific job,
such as “Write the failing test” or “Review the diff without editing.” Save the template.

In the dashboard:

1. Drag **review-pair** from **Group templates** onto **hello**.
2. Choose **Reinforce this group** to keep alice and add two teammates. The default creates a subgroup.
3. Enter a mission, such as “Add a regression test for an empty cart. Propose a fix and review the patch.”
4. In **Preview**, check who will start. Here the developer uses **sonnet-dev** and the reviewer uses **sol-codex**. Click **Reinforce group**.

![Preview both launch profiles and add the pair alongside alice](../assets/library-pair.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent templates show review-pair
tclaude agent templates reinforce review-pair --group hello --task "Add a regression test for an empty cart. Propose a fix and review the patch."
```

</details>

Reinforcing keeps the group's settings and owners. Send the reviewer the
diff when the developer finishes so both agents know which change to inspect.

## Save an agent as a profile

In the dashboard:

1. Drag alice’s row from **hello** onto **Agent profiles** in the Library.
2. Name the profile `alice-base`. Review the harness, model and sandbox.
3. Click **Save profile**. Alice stays in her group. The next agent starts a fresh conversation.

![Copy launch settings from alice into a reusable profile](../assets/library-back.png)

## Save a group as a template

In the dashboard:

1. Drag the **hello** group header onto the Library. This time the editor shows the whole team.
2. Name it `checkout-checks` and describe when to use it.
3. Check the roster, profiles and ownership. Add each member’s instructions for the next run. Click **Save template**.

![Save the three members of hello as a group template](../assets/library-roster.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent templates from-group hello checkout-checks
tclaude agent templates show checkout-checks
```

</details>

For the next project, drag the saved card onto its group and check the
member count before deploying. For separate worktrees and staged starts,
see [Teams at scale](../teams-at-scale.md).
