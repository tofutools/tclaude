# Running a hub

Pick a machine both sides can reach even while your laptop sleeps. Each node opens an
outbound connection to it. Follow [Start a hub](federation-setup.md#1-start-a-hub) for a
certificate and a first pair.

Use `tclaude hub` or the standalone `tclaude-hub` in the release archive. Keep the
database path consistent across restarts and administration commands. Use TLS outside
loopback. Reserve `--open` for development since anyone with a key can join.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude-hub serve --listen 0.0.0.0:8470 --tls-cert hub.crt --tls-key hub.key
```

</details>

### Invite one machine

From the same directory, issue a private join code per machine. Include the CA file for
a private certificate. Nodes in a common space can discover one another. Each operator
still [checks the other machine's fingerprint](federation-peers.md#pairing).

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude-hub invite --space team-a --url wss://hub.example:8470 --ca-file hub.crt
tclaude-hub ls
# Replace the full list of spaces for this machine
tclaude-hub spaces inst_… team-a,team-b
# Remove admission
tclaude-hub revoke inst_…
```

</details>

## Remote hub administration

On first start, look for `admin-claim.token` beside the database. Keep it private. An
admitted node can claim administration once within 24 hours. Delegate only the
capabilities each admin needs. Hub administration and peer trust are independent.

In the dashboard:

1. On the connected node, open **⚙ Fleet config → Hub** and claim the hub.
2. Check admissions. Verify a new node’s fingerprint with its owner before admitting it.
3. Review **Admins** separately to see who can manage the hub.

![Review admissions and admins on a claimed hub](assets/fguide-hub.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation hub claim TOKEN
tclaude federation hub status
tclaude federation hub admins list
tclaude federation hub admins add --instance inst_ID --capabilities hub.health.read,hub.logs.read
```

</details>

If an unused token leaks, run `tclaude hub admin rotate-claim --db PATH` on the hub
host. If you lose all admin access, `tclaude hub admin reset --db PATH` **clears
existing admins** and issues a fresh claim.

## Scripts on the hub

**`hub.exec` permits arbitrary commands on the relay.** A host operator must also enable
`--accept-remote-scripts` locally. Check both controls before running a reviewed script.
Keep the job ID for logs.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude-hub admin grant-exec inst_ID --db PATH
tclaude federation hub run                         # inspect gates and limits
tclaude federation hub run --file script.sh --timeout 1m
tclaude federation hub run --file script.sh --no-wait
tclaude federation hub run --job JOB_ID
tclaude federation hub run --job JOB_ID --log stdout --offset 0
tclaude federation hub audit list --max-entries 100
```

</details>

## Supervised hub updates

Start the hub with `--supervised` and delegate `hub.update`. Check for an update before
applying. The worker restarts during the change. Check health after reconnecting and
roll back if needed.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation hub update check
tclaude federation hub update apply
tclaude federation hub health
# Restore the previous binary if needed
tclaude federation hub update rollback
```

</details>
