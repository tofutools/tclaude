# Sandbox

A sandbox is a wall around an agent, set up by the operating system: it decides which files the agent can read and
change, and what it can reach on the network. On a new installation each agent that tclaude starts for you works in
one. [How much they may do](how-much-they-may-do.md#what-may-it-touch) shows how to make it tighter or wider.

## What may this agent reach?

Each agent's row has a sign for it, right after its model.

In the dashboard:

1. In **Groups**, look at the sign in the agent's row. **Point** at it to read what holds. A click on 🔒 is
   for something else: it asks whether to restart the agent without its sandbox.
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
| 🔒 | In a sandbox: tclaude's, or the one its coding CLI brings |
| ⚠ | Without one, or not all of its rules hold, or tclaude can't tell. Point at it to read which. |
| none | tclaude knows of no sandbox. Take it that there is none, unless you've set one up in the coding CLI. |

The Steward needs two rights for this that it doesn't have from the start: `agent.sandbox-impl` for which sandbox, and
`sandbox-profiles.manage` for which folders. With them it can also **change** both.

### What is open from the start?

In **tclaude's own** sandbox, without a profile:

| An agent can | |
|---|---|
| read your files, **private ones such as `~/.ssh` too** | Yes, until a profile closes them |
| use the internet | Yes, until a profile limits it |
| talk to programs that run on this computer | Yes, until a profile limits it |
| change files in its own folder and that folder's repository | Yes |
| change the folder of its coding CLI, such as `~/.claude`, with your earlier conversations | Yes, but [most settings](sandboxing.md#the-harness-config-floor) in it are read-only |
| change your other files | No, apart from the places below |
| read or change tclaude's own data | No, and no profile opens it |

- **Programs outside aren't held back.** If Docker, say, takes orders from you on this computer, it takes them from an
  agent too, and can change files that the agent itself can't. A profile can close that:
  [Unix sockets](network-filtering.md#namespace-and-the-unix-socket-axis).
- **On a Mac** it can also change the folder with your keychain, `~/Library/Keychains`, where the coding CLI keeps its
  login, and your folder for temporary files. **On Linux** it gets an empty `/tmp` of its own.
- **Some coding CLIs** keep a cache elsewhere, and can change that too.
- **[What still isn't closed](sandboxing.md#honestly-residual-holes)** is listed in the reference.

### Good to know

- **Close what it needn't read.** [Make a profile](how-much-they-may-do.md#what-may-it-touch) with **Deny** for it. On
  Linux a closed folder then looks empty, on a Mac the agent gets an error.
- **What it needs:** on Linux the program `bwrap`, and a system that lets it work ([Ubuntu may block
  it](sandboxing.md#ubuntu-blocks-bwrap)). A Mac has all of it. If something is missing, the agent doesn't start, and
  [Doctor](dashboard-diagnostics.md#doctor) tells you what.
- **Limits for memory and processor** are for Linux only. On a Mac an agent with such a profile doesn't start, unless
  you allow it to start without them.
- **An older installation?** New agents there get only what their coding CLI brings, and OpenCode, Copilot and pi bring
  no sandbox. Doctor asks you which one you want.
- **A `tclaude` that you start in a terminal yourself** isn't covered by that choice. Add
  `--sandbox-impl tclaude-layer`.

## Something is blocked: open just that path

An agent that runs into the wall gets an ordinary error, and often doesn't know why. Open what it needs, and leave the
rest closed.

In the dashboard:

1. In **Groups**, open the **⚙** menu beside **+ new group**, choose **🛡 sandbox profiles…**, and click **edit** at
   the profile that applies to the agent.
2. Under **Filesystem**, click **add path** and write the folder. **Read** is enough to look at it, **Write** lets the
   agent change it too.
3. Click **Save sandbox profile**, look at what will be written, and save it.
4. Restart the agent when it's idle, with nothing running in the background: **↻ restart** in its **⚙** menu. It goes on in the same conversation, with the new
   rules.

![The profile private-folders: Documents is closed, and the folder prices in it can be read](assets/sandbox-open.png)

> **You, to the Steward:**
> **“ben needs to read Documents/prices. Open just that folder in the profile private-folders.”**

<details markdown="1">
<summary>With commands</summary>

The file has to hold **everything** that the profile should have: what isn't in it is gone, another **Deny** or a network
limit too. Has the profile more than folders? Then edit it in the dashboard.

```bash
cat > private-folders.json <<'EOF'
{
  "name": "private-folders",
  "filesystem": [
    {"path": "~/Documents", "access": "deny"},
    {"path": "~/Documents/prices", "access": "read"}
  ]
}
EOF
tclaude agent sandbox-profiles edit private-folders --file private-folders.json
tclaude agent stop ben       # when it's idle: this doesn't wait for its work
tclaude agent resume ben
```

</details>

**It holds for everybody with this profile,** each from the next start. Only ben? Make a profile with just that path, and
give it to ben alone: **🧩 sandbox implementation / profile…** in its **⚙** menu. The team's profile still applies too.

| What the agent meets | It means, on Linux in tclaude's sandbox |
|---|---|
| A folder looks empty, or `No such file or directory` for something that you know is there | The folder is closed. **Read** is enough to look at it. |
| `Read-only file system` | It can't change anything there, and maybe not read it either. **Write**, only if it has to change something. |

On a Mac both are an ordinary refusal, such as `Operation not permitted`.

- **Still blocked after the restart?** Look at the path: one that doesn't exist opens nothing. And if a profile can't be
  used, for example because a folder with **Deny** is gone, the agent goes on with its **old** rules.
  `tclaude agent sandbox-profiles plan --agent ben` shows what it started with.
- **Two profiles apply,** say one for all and one for the group? If both name the same folder, the closed one wins. A
  folder inside it can still be opened.
- **The coding CLI's own sandbox** can't always open a folder inside a closed one. Codex's on a Mac can't, for example.
  tclaude's can, on Linux and on a Mac.
- **No profile opens** tclaude's own data.
- **⚠ restart without sandbox** in the same menu takes the whole wall away, until you choose **🔒 restore sandbox +
  restart** there. Keep it for finding out whether the sandbox is to blame.

[More signs, and what they mean](sandboxing.md#symptom-cause)

The Steward writes the change as a draft into the editor, and you read it and save it.

## Look something up

[Sandboxing](sandboxing.md) has every setting. [Network filtering](network-filtering.md) limits where an agent can
connect to, and with [credential proxies](proxies.md) it works with GitHub without having your login.
