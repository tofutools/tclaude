# Access in Diagnostics

<a id="access-tab"></a>

Open **Diagnostics → Access** to check what an agent can do. Choose
**Permissions** to inspect grants, **Slug registry** to look up an action or
**Sudo** to give temporary access. On a phone, start at
**More → Diagnostics → Access**. Choose **Requests** there for pending decisions.

If an agent is waiting for an answer now, open **Review** on the banner or
[Messages → Access requests](dashboard-messages.md#access-requests).

## Permissions

The top of **Permissions** lists the defaults. **Per-agent overrides** lists
agents with their own grants or denies. Open **Edit permissions** on a row
to check what the agent inherits too. For an agent without a row, start in
[Groups](#the-permissions-of-one-agent).

### The permissions of one agent

In the dashboard:

1. In **Groups**, open the agent's **⚙ → Permissions…**.
2. Find the permission. Read the tags to see who gives it and the scope to
   see where it applies. Check for access through a group or ownership.
3. Review the resulting list before saving. To check a restriction, look for
   the crossed-out permission under the denied permissions.

![See what an agent can do through its groups](assets/may-permission.png)

> **You, to the Steward:**
> **“Can alice change the team's drawing boards? Show me which grants apply
> and where they come from. Leave the permissions as they are.”**

| What you want | What to choose |
|---|---|
| Give the agent access | **＋ Add a permission**, then narrow its scope |
| Withdraw its own grant | **Remove**. Check for other grants that still give access. |
| Block access even if a group gives it | **Deny**. **Allow again** lifts the veto. |
| Widen a grant marked *in place of* | **Let it add** combines it with inherited access. Review the result first. |

### The other permission editors

When editing a group, profile or new agent, **Default** leaves the decision
to inherited settings. **Grant** adds access and **Deny** overrides grants
where available. Group changes apply immediately. Roles can grant permissions.

Open ▸ on a grant to limit its reach. For example, search for `drawing_board:`
to pick a board or `group:hello` to find resources in one group. Check for
broader access such as `resources.read` before assuming a single grant is all
an agent has. See [Permissions and audit](permissions-and-audit.md).

## Slug registry

Search by name or description here when you know the action but need its
permission name. The registry is read-only.

In the dashboard:

1. Open **Diagnostics → Access → Slug registry** and search for `groups.resources.read`.
2. Read what the permission covers before granting access to a drawing board.

![Find the permission for reading group resources](assets/focus-slug.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent permissions slugs
```

</details>

> **You, to the Steward:**
> **“Find the permission for reading group resources. Who already has it in hello?”**

## Sudo

Open **Diagnostics → Access → Sudo** and choose **+ Grant sudo**. Select the
permissions, narrow their scope and set a duration. The default is five minutes. Under **Active now**
you can check time left, extend with **+duration** or **Revoke** early.

<details markdown="1">
<summary>What happens to existing access and use limits?</summary>

A scoped sudo can temporarily replace the agent's own, group and default
access for that permission. Ownership, membership and `groups.admin` still
apply. Check the warning on the row.

**Max uses** applies separately to each countable permission. A row's **max**
overrides it. Access ends when time or uses run out, whichever comes first.
Permissions the agent already holds and scopes on peers can't be counted.
See [What counts](permissions-and-audit.md#use-limits).

</details>
