# Link two machines

Agents on your laptop and on your desktop can work together: alice here writes to dora there.
The two find each other through a **hub**, a small relay that both can reach. It can't read what
they write and stores no messages, but it [sees who talks to whom](federation.md#trust-model).
Nothing is shared until you say so, on each machine.

**You need:** tclaude running on both, and a group with an agent on each. Here the laptop has alice in
`hello`, and the desktop has dora in `builders`.

## 1. Start a hub

This part is done in a terminal, once. Take a machine that both can reach: one of the two, or a
server. Does somebody run a hub for you already? Then ask for two join codes, and go on with
[step 2](#2-join-the-hub).

First a certificate, with every name and address by which the machines will reach the hub:

```bash
openssl req -x509 -newkey ed25519 -nodes -days 365 -subj "/CN=hub" \
  -addext "subjectAltName=DNS:hub.example,IP:192.168.1.10" \
  -keyout hub.key -out hub.crt
```

Then the hub itself, which keeps running:

```bash
tclaude hub serve --listen 0.0.0.0:8470 --tls-cert hub.crt --tls-key hub.key
```

And, in another terminal there, a **join code** for each machine. Run this twice:

```bash
tclaude hub invite --space home --url wss://hub.example:8470 --ca-file hub.crt
```

A code works once, within a day. Send it like a password: it lets a machine in, and says which
hub to believe.

The dashboard has the same steps to look up, under **Fleet** → **Setup guide**:

![The setup guide's first step, with the commands that start a hub and make a join code](assets/link-hub.png)

<details markdown="1">
<summary>A certificate of your own, a service, or no tclaude on that machine</summary>

- **With a real certificate**, leave out `--ca-file`. Does Caddy or nginx hold it? Then start the
  hub behind that, with `--listen 127.0.0.1:8470` and without the two `--tls` options.
- **When a name or address changes**, make a new certificate, restart the hub, and give the
  machines the new `hub.crt`.
- **To keep the hub running** after you log out, use the service file in
  [Running a hub](federation-hub.md#running-a-hub).
- **Without tclaude there**, install the hub alone, and write `tclaude-hub` for `tclaude hub`:
  `go install github.com/tofutools/tclaude/cmd/tclaude-hub@latest`. It's in the release archives
  too.

</details>

## 2. Join the hub

Do this on both machines, each with its own code.

In the dashboard:

1. Click **Fleet**, at the end of the tabs. The **Setup guide** opens.
2. Paste the **join code**. The guide shows what it says: which hub, and which certificate.
   Is it somebody else's hub? Then compare the certificate's SHA-256 with them.
3. Click **Join hub…**, and then **Join**.

![The setup guide with a pasted join code, and what the code says: the hub, the space and the certificate](assets/link-join.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation join --code-stdin --name laptop   # paste the code, then Ctrl-D
tclaude federation status
```

With `--preview` it only shows what the code says.

</details>

## 3. Trust each other

The hub shows each machine the other one. Whether it's really yours, you check yourself, with the
**fingerprint**. This too is done on both.

Go on in the setup guide. Later you find it under **Fleet** → **⚙ Fleet config** → **Setup guide**.

In the dashboard:

1. The other machine is in the list under **Trust your peers**. Click **Trust…**.
2. Compare the fingerprint with the one that the other machine shows as its own, at the top of
   **Fleet config**. Is it the same? Then tick that you compared it.
3. Click **Trust**.

![The question before the desktop is trusted, with its fingerprint](assets/link-trust.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation identity     # on the desktop: its own fingerprint
tclaude federation peers        # on the laptop: the desktop, and the fingerprint to compare
tclaude federation trust inst_… --label desktop
```

</details>

The label is the name in addresses, as in `dora@desktop`. **Restricted** means that the other
machine gets only what you share next. There is also **Unrestricted**, only for machines of your
own: [what it opens](federation-peers.md#pairing).

## 4. Share a group

Now the desktop may know of the laptop, but do nothing there. You choose what it may, group by
group. On the desktop, share `builders` with the laptop in the same way.

In the dashboard:

1. Under **Share groups**, choose the group.
2. Tick what the other machine may do there. **Mail** lets it write to the agents, and see who
   they are.
3. Click **Share…**, and then **Share**.

![The group hello, about to be shared with the desktop for mail](assets/link-share.png)

<details markdown="1">
<summary>With commands</summary>

On the laptop:

```bash
tclaude federation grant desktop message.direct --scope group=hello
tclaude federation grant desktop groups.roster.read --scope group=hello
tclaude federation grant desktop groups.presence.read --scope group=hello
```

</details>

## 5. Let alice write there

The desktop shares `builders` with the laptop. Which of the laptop's agents may use that, you
decide on the laptop.

In the dashboard:

1. Under **Let agents use peers**, choose the group `hello`, with alice in it. It can also be one
   agent.
2. Click **Allow messaging…**, and then **Give access**.

![The desktop's group builders, and the choice who may write there](assets/link-use.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation remote       # what the desktop shares
tclaude agent permissions peer-reach add --group hello \
  --peer desktop/builders --slug message.direct
```

</details>

## 6. Try it

In the terminal or the chat, tell alice:

> Ask dora@desktop whether the tests pass over there.

dora gets the message as from any colleague, and can answer it. In **Groups** you see both
machines' groups in one list:

![Groups with hello on the laptop, and builders on the desktop with dora in it](assets/link-groups.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent ls --remote                                      # what an agent sees of other machines
tclaude agent message dora@desktop "Do the tests pass?"        # as an agent
tclaude federation send dora@desktop "Hello from the laptop"   # as yourself
```

</details>

<details markdown="1">
<summary>Something doesn't work</summary>

| What you see | Why |
|---|---|
| Joining fails with a certificate error | The address isn't in the certificate, or the code was made without `--ca-file` |
| A `ws://` address is refused | Without a certificate, a hub can only be used on its own machine |
| Joined, but the other machine isn't in the list | It's offline, or in another space: look with `tclaude hub ls` on the hub's machine |
| The other machine shares nothing | Step 4 wasn't done over there, or it doesn't trust this one yet |
| `agent ls --remote` is empty, or alice's message is refused | Step 5 is missing for alice, or step 4 on the other machine |
| Your agent may write to everybody here, but not there | What you allow here never counts for another machine: step 5 is on its own |
| An agent that you asked for over there stays `pending` or `launching` | Its machine must allow that, or its operator looks at it: [Remote spawn requests](federation-work.md#remote-spawn-requests) |

</details>

**Next:** [Work across nodes](federation-work.md): watch a terminal over there, send files, or have
agents started on the other machine. [Federation](federation.md) has the whole map, also how to
[try it on one machine](federation.md#trying-it-locally).
