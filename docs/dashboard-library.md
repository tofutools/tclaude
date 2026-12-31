# Library panel

On the right of [Groups](dashboard-groups.md), save a setup you want to use
again. For example, give every reviewer the same model and sandbox, then
pick a different review brief each time.

## What's in it

| Section | What an item is |
|---|---|
| 👤 **Agent profiles** | A saved spawn setup: harness, model, sandbox and so on. See [Spawning and lifecycle](spawning-and-lifecycle.md). |
| 🎭 **Roles** | Guidance and permissions for a job, such as `dev` or `reviewer` |
| 📝 **Saved prompts** | Reusable task text; see [below](#saved-prompts) |
| 🧩 **Group templates** | A blueprint for a team. See [Teams at scale](teams-at-scale.md). |
| ◈ **Processes** | Saved process templates. See [Processes](processes.md). |
| 🛡 **Sandbox profiles** | What agents may reach. See [Sandboxing](sandboxing.md). |
| 💰 **Usage profiles** | Budgets you can apply to agents and groups |
| 🚦 **Usage limits & alerts** | Spending caps and quota guards. See [Usage and costs](usage-and-costs.md). |

## Using it

[Try the four drag-and-drop walkthroughs](learn/use-the-library.md).

- **Library → group**. Drop a profile or role onto a group to review one spawn. Drop a template to preview a team. Choose **Reinforce this group** to add members alongside the current ones.
- **Group → Library**. Drag an agent row to save its launch settings as a profile. Drag the group header to save its roster as a template. Review the copy before saving.

Search by name or model. Dropping a process onto a group pins it there.

Each section has **＋** to create and **⧉** to manage. Use **⚙ → Clone** on
a card to try a variation. **Hide ›** folds the panel away.

<details markdown="1">
<summary>Share a setup with another machine</summary>

Use **Export** on a card or **⋯ → Export all** on a section that offers it.
Check for credentials before sharing. Drop the bundle on the destination
section, review replacements and map paths to the new machine before importing.
Processes also support [PWF](pwf.md).

</details>

In the dashboard:

1. In **Library**, click **＋** beside **Saved prompts**.
2. Name the prompt `cold-review`. Write the question you ask on every review.
3. Save it. When starting an agent, select the prompt and add the branch name.

![Save a reusable review request](assets/focus-brief.png)

> **You, to the Steward:**
> **“Write a short reusable review prompt that asks for a case where a user could lose work.”**

## Agent profiles

In the dashboard:

1. Under **Agent profiles**, click **＋** and name the profile `worker`.
2. Choose the harness, model and sandbox. Save the profile.
3. Drag it onto a group and check the settings before you spawn an agent.

![Set up a profile called worker](assets/team-profile.png)

> **You, to the Steward:**
> **“Help me make a worker profile for small fixes. Show me which model
> and sandbox the next agent in hello would get.”**

Use **Set as default** for all groups or 🧠 on one group for its own default.
**On resume → Edit…** sets [relaunch rules](launch-resolution.md#per-agent-overrides)
copied to new agents. See [Spawning and lifecycle](spawning-and-lifecycle.md).

## Saved prompts

Save a review brief as `cold-review`. In the spawn dialog, pick it under
**Saved prompts** and type the change to review in **Initial msg**. The
agent gets the prompts in chip order, then your message.

In an existing terminal use **✉ Message → Insert prompt…** to edit the text
before sending.

### Where prompts come from

Check the prompt chips before spawning. The first level to name prompts wins.

1. What you picked for this agent
2. The selected profile or the group's default profile
3. The group's saved prompts
4. The global default profile

Clear all chips to start without prompts. Keep the text within 16,384 bytes.
Non-interactive spawns use only the prompts they name. Shell spawns use none.

### Managing prompts

Open **⧉** to create or import prompts. Rename updates references. If deletion
fails, remove the prompt from the profiles and groups that use it first.

### Prompts in bundles

Group, profile and template exports carry their saved prompts with them. On a name clash the local
prompt wins. Agent `.paf` files omit prompts.

### For agents

Agents can read saved prompts. Changing them requires `prompts.manage`.
