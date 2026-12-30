# Sandbox

A sandbox is a wall around an agent, set up by the operating system: it decides which files the agent can read and
change, and what it can reach on the network. On a new installation each agent that tclaude starts for you works in
one. [How much they may do](how-much-they-may-do.md#what-may-it-touch) shows how to make it tighter or wider.

## What may this agent reach?

Each agent's row has a sign for it, right after its model.

In the dashboard:

1. In **Groups**, look at the sign in the agent's row. **Point** at it to read what holds. A click on it is for
   something else: it asks whether to restart the agent without its sandbox.
2. For more, open the row's **⚙** menu and choose **🧩 sandbox implementation / profile…**
3. **current** marks who sets up the wall, and below are the profiles that apply. **Cancel** changes nothing.

![The sandbox of ben: tclaude's own, with the profile private-folders from its group](assets/sandbox-see.png)

> **You, to the Steward:**
> **“Which sandbox does ben work in, and what may it not reach?”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent sandbox show ben
tclaude agent sandbox-profiles plan --agent ben     # each folder that is open or closed
```

</details>

| Sign | Says |
|---|---|
| 🔒 | In a sandbox |
| ⚠ | Without one, or some of its rules don't hold fully. Point at it to read which. |
| none | Nothing is recorded: the settings of its coding CLI decide |

The Steward needs a right for this that it doesn't have from the start: `agent.sandbox-impl`. With it, it can also
**change** sandboxes.

### What is open from the start?

In tclaude's own sandbox, without a profile, on Linux and on a Mac:

| An agent can | |
|---|---|
| read your files, **private ones such as `~/.ssh` too** | Yes, until a profile closes them |
| use the internet, and what runs on this computer | Yes, until a profile limits it |
| change files in its own folder and that folder's repository | Yes |
| change your other files | No |
| change the settings of its coding CLI, such as `~/.claude/settings.json` | No, but [it can create a file that isn't there](sandboxing.md#honestly-residual-holes) |
| read or change tclaude's own data | No, and no profile opens it |

- **Close what it needn't read.** [Make a profile](how-much-they-may-do.md#what-may-it-touch) with **Deny** for it. On
  Linux a closed folder then looks empty; on a Mac the agent can still see the names in it, but not read the files.
- **What a sandbox needs:** on Linux the program `bwrap`; a Mac has all of it. If it's missing, the agent doesn't
  start, and [Doctor](dashboard-diagnostics.md#doctor) tells you why.
- **Limits for memory and processor** in a profile work on Linux only.
- **An older installation, or a `tclaude` that you start in a terminal yourself?** There the coding CLI's own
  sandbox settings hold, until you choose tclaude's. Doctor asks you once.

## Look something up

[Sandboxing](sandboxing.md) has every setting, and [what to do when something is
blocked](sandboxing.md#symptom-cause). [Network filtering](network-filtering.md) limits where an agent can connect to,
and with [credential proxies](proxies.md) it works with GitHub without having your login.
