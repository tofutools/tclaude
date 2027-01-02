# Network filtering

Give an agent enough network access to sign in and work. For a Claude subscription,
for example, allow `net-anthropic` so token refresh still works hours later.
Use the [profile editor](#expressing-policy-in-a-profile) and check the launch warnings.

| Goal | Choose |
|---|---|
| Block outgoing connections | [Closed network](#the-three-postures) with an offline model |
| Let Linux tools use UDP or QUIC | [Packet filtering](#the-packet-engine) |
| Check the hostname even when sites share an IP | [Proxy filtering](#the-proxy-engine) for clients that support it |
| Let an agent push without reading your key | [Credential proxies](proxies.md) |

**Check enforcement before trusting the list.** Missing Linux packet tools can leave
the host network open. On Linux, [Copilot](#copilot) cannot enforce destination lists.
On macOS the [proxy](#macos) applies them for every harness.

In the dashboard:

1. In **Groups**, open the agent’s settings.
2. Find its sandbox profile before checking the network rules below.

![Identify the profile to inspect](assets/sandbox-see.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent sandbox-profiles plan --agent ben
```

</details>

> **You, to the Steward:**
> **“Check the planned network rules for ben. Is the package registry allowed?”**

## Expressing policy in a profile

In a [sandbox profile](sandboxing.md#the-profile-model), choose a `network.baseline`.
Use `deny` and add the destinations you need, or `allow` and block exceptions.
`inherit` leaves the choice to other profiles. A deny wins every overlap.

- `host` — an exact DNS name.
- `domain` — a DNS domain, optionally with `include_subdomains`; matching is
  label-bound, so `example.com` never matches `notexample.com`.
- `cidr` — IP-literal packet authority. A CIDR row carries no DNS authority:
  it does not admit DNS names whose answers happen to fall inside it.
- `loopback` — the host's own loopback services.
- `ports[]` — TCP and UDP both (QUIC counts as UDP); empty means all ports.

![The sandbox-profile network editor: baseline, engine, and namespace selectors above authored deny rows](assets/sandbox-profile-network-editor.png)

### Packs

Choose the pack for **how the agent signs in**. tclaude saves the expanded list at launch.

**Review the preselected packs.** A fresh deny-all draft can already include
`net-local`, `net-anthropic`, `net-openai-codex` and `net-openai-chatgpt`.
Remove unused entries, especially `net-local` if host services should stay private.

| Pack | Covers |
|------|--------|
| `net-local` | Unscoped loopback — local model servers (Ollama, LM Studio, llama.cpp), Codex OSS mode, host-local dev services |
| `net-anthropic` | Claude Code with an API key or a Claude subscription sign-in (`api.anthropic.com:443`, plus `platform.claude.com:443`, where a subscription login refreshes its token) |
| `net-openai-codex` | Direct OpenAI API-key endpoints (`api.openai.com:443`) |
| `net-openai-chatgpt` | ChatGPT-signed-in Codex (`chatgpt.com:443`, `auth.openai.com:443`) |
| `net-github-copilot` | GitHub Copilot CLI model and auth traffic |
| `net-google-gemini-api` | Gemini CLI signed in with an API key (`generativelanguage.googleapis.com:443`) |
| `net-google-gemini-login` | Gemini CLI signed in with Google (`cloudcode-pa.googleapis.com:443`, `oauth2.googleapis.com:443`) |
| `net-github` | GitHub (`github.com`, `api.github.com`, and friends) |
| `net-go-modules` | The Go module proxy and checksum database |
| `net-npm` | The npm registry |

Use `deny_packs` to block a whole pack. This example allows the selected packs
and `example.internal` on port 443. Set `include_subdomains` to include child hosts.
The exact deny keeps telemetry blocked even if the domain expands.

```json
{
  "network": {
    "baseline": "deny",
    "packs": ["net-local", "net-anthropic", "net-github"],
    "deny_packs": ["net-npm"],
    "allow": [{"domain": "example.internal", "ports": [443]}],
    "deny": [{"host": "telemetry.example.internal"}]
  }
}
```

### Namespace, and the unix-socket axis

A private Linux namespace isolates host loopback and abstract Unix sockets.
Outgoing IP traffic stays open unless other rules restrict it. A child cannot
undo a parent's `network.namespace: private` setting. Use tclaude's Linux sandbox
for Claude Code, Codex, OpenCode, Copilot, Gemini CLI, pi, Vibe or shell.

The `unix_sockets` axis (`mode: open|closed|list` plus `path`/`path_glob`
entries; `**` refused; the agentd socket is a non-removable floor) governs
filesystem Unix sockets. Authoring it as `closed` or a list on an otherwise
host-open profile gets a **host-network constructed root** on Linux: a fresh
filesystem root and PID namespace with the listed sockets bound back, but no
network namespace — host IP networking and the IDE bridge keep working. That
posture is permanently rated *partially enforced*: with the host network
namespace shared, abstract-namespace sockets (`@…`) are not filesystem objects
and no mount plan can hide them. Close network access too if those must be
confined.

### Composition across scopes

Each profile with an allow list must include the destination. A deny anywhere
wins. Socket lists also intersect. For `network.engine`, the explicit profile wins,
then the group, then the global default.

<details markdown="1">
<summary>Find which profile removed a host</summary>

```bash
tclaude agent sandbox-profiles plan --agent ben
```

The plan describes the last launch. Compare warnings with the profile editor to find
a host or port that one tier removed.
Update that profile. Restart the agent before checking the new launch record.

</details>

## The three postures

- **Open baseline** (or omitted / legacy `internet`) → **host-open**: the host
  network namespace, host loopback services and ambient Unix sockets included.
  Ambient privileged sockets such as `docker.sock` are a named residual under
  an inherited root.
- **Closed** (`none`) → **isolated-with-agentd**: a fresh network namespace
  with only loopback up, a fresh PID namespace, and a constructed root with
  the agentd socket bound read-only. This severs IDE bridges and host-local
  model servers, so hosted-only harnesses are refused outright; Codex proceeds
  only with the explicit `TCLAUDE_OFFLINE_MODEL=1` operator assertion. On
  macOS, Seatbelt denies outbound and bind (agentd socket excepted) but
  provides no PID isolation, no constructed root, and — deliberately — no
  loopback exception. The dashboard spawn dialog's "Allow launch with
  unenforced rules" checkbox can widen this closed-network gap for one
  fresh launch, never saved or inherited, recorded as
  `operator_unenforced_launch_override`.
- **List** → **filtered**, through whichever engine the profile deploys.

## The packet engine

On Linux, the default packet filter lets an allowed DNS lookup open a temporary
route to the returned addresses. Another site on the same IP can be reached on
those ports too. A lease lasts up to the DNS TTL or one hour, whichever comes
first. Existing connections survive expiry. Resolve the name again for new ones.

**For a short list of destinations, start with deny.** On an open baseline, a
blocked name can still be reached through another address or encrypted DNS.

Host-loopback rows map to the synthetic name `host.tclaude.internal`
(`169.254.2.2` / `fd00::2`), filtered by the authored ports; `127.0.0.1` and
`::1` stay private to the sandbox. Known gap: the synthetic addresses are not
reserved from CIDR or DNS-derived rules, so either kind of rule can also reach
host loopback on its authored ports — a DNS-rebinding route to host services.

The packet engine is enforced with tclaude’s sandbox alone for **Claude Code,
Codex, OpenCode, Gemini CLI, pi, Vibe and shell** launches on Linux. When OpenCode supplies a strict explicit-
provider configuration, tclaude checks that provider endpoint against the
authored rules. An OpenCode route tclaude cannot inspect is left to those rules:
the launch proceeds, and the packet floor allows or blocks the actual request.
The launch then carries a notice saying the model endpoint was not checked,
and why resolution stopped; see
[OpenCode under a filtered network](harnesses.md#opencode-under-a-filtered-network).
**Missing prerequisites can leave the host network open.** On Linux check
`bwrap`, `pasta`, `nft`, `nsenter`, pidfd support and the pasta feature probe.
Each tool needs an executable file and a path with no group- or world-writable
component. Check the launch notice after fixing it. Once filtering starts,
an enforcement failure stops the launch.

### The model-transport gate

Include the provider endpoint and sign-in route in the list. If the launch says
`unsupported_filtered_model_transport`, check the selected account and [pack](#packs).
For Claude subscription logins include `platform.claude.com:443` for refresh.
Remove inherited `HTTP_PROXY`, `HTTPS_PROXY` and `ALL_PROXY` settings before launch.
For ChatGPT sign-in, include `net-openai-chatgpt` for the model and token refresh.
A subscription can start with a missing refresh endpoint and fail hours later.
Inspect launch warnings even when the first reply succeeds. Claude Code can pick up
a new managed endpoint during a session. The packet filter checks new connections
against the existing rules.

## The proxy engine

Choose `network.engine: "proxy"` for HTTP or SOCKS5 clients that respect proxy settings.
The proxy checks the name before DNS and leaves TLS intact. SOCKS5 supports
CONNECT only. The launcher sets `HTTP_PROXY`, `HTTPS_PROXY`, `ALL_PROXY` and
their lowercase forms and clears both forms of `NO_PROXY`. Tools that ignore
these settings lose access. UDP, QUIC and raw sockets cannot get through.

Allow `cidr` rows are literal-only (`Partial` — a cooperating client that
sends a name is judged on the name); deny rows *are* re-checked against
resolved addresses; and in allowlist modes a private-destination blocker
refuses loopback, link-local, RFC1918, CGNAT, ULA, and unspecified addresses
unless authored. CIDR rows overlapping loopback-row authority are refused at
authoring time.

Linux needs bubblewrap namespaces and pidfds. If tclaude cannot isolate the
client, launch fails. Check [platform support](#activation) separately.

### macOS

macOS has no packet engine. As soon as a profile limits destinations, tclaude uses
the proxy there, also if you don't choose an engine. If the limit can't be applied,
the agent doesn't start. A profile without such rules leaves the network alone.

**On macOS, check other services listening on the allowed port.** Seatbelt treats
`localhost` as every address on this Mac. A second service listening on that port
on another interface can still be reached. The proxy’s protection is partial.

### Activation

| Proxy filtering | Applies to | Tested with |
|---|---|---|
| Linux | The harnesses it is tested with | Claude Code, Codex, OpenCode, Gemini CLI, pi, Vibe |
| macOS (partial) | Every harness except Antigravity | Claude Code, Codex, OpenCode, OpenCode 2, Copilot, Gemini CLI, pi, Vibe, shell |

On Linux, other combinations can start **without filtering** and show a notice.
Linux defaults to packet filtering. On macOS, programs that ignore the proxy
lose network access under a host list. Antigravity needs a random listener
port, so tclaude refuses its launch when the Mac proxy is required.
OpenCode 2 uses one additional local TCP port for its private server, with
the same Seatbelt address limitation described above.

### Group routes ride the proxy

Named [group routes](group-routes.md) are carried by this engine: a sandboxed
agent dials a synthetic `*.route.tclaude.invalid` hostname, and the proxy
verifies group membership and the route lease before dialing the route
adapter's loopback endpoint. Routes are how a sandboxed agent reaches a peer's
published service across the wall; they work for proxy-cooperating clients
only.

## Copilot

On macOS the proxy filters Copilot's destinations. Include `net-github-copilot`.
On Linux Copilot has filesystem protection but neither engine filters its destinations.
There, even with `net-github-copilot`, assume host access. Linux can isolate local sockets
with a private namespace. Combining private networking, proxy and destination
rules for Copilot stops the launch.

## Gemini CLI

Use `net-google-gemini-api` for an API key or `net-google-gemini-login` for Google
sign-in. Linux supports both engines. On macOS, use the proxy with tclaude’s
Seatbelt sandbox. The smoke test covers API key authentication.
Gemini sets `NODE_USE_ENV_PROXY=1`, so a Node
client behind the proxy can send a localhost request to the host. Check the
loopback rule if a local test hits the wrong server.

If Gemini refuses to start, select an account first. Check for endpoint overrides
and proxy variables in the environment and the loaded `.env` file. Vertex AI,
compute ADC and custom gateways cannot start with this filter. Browser login,
telemetry, web tools and MCP need additional destinations.

## pi

Use either engine on Linux. Check `--model provider/id`, the provider in the resumed
session or `defaultProvider` in pi's `settings.json`.

| Provider | Pack |
|---|---|
| `anthropic` | `net-anthropic` |
| `openai` | `net-openai-codex` |
| `openai-codex` | `net-openai-chatgpt` |
| `google` | `net-google-gemini-api` |

For `openrouter`, `xai`, `groq`, `mistral`, `deepseek`, `cerebras`, `together`,
`fireworks`, `zai`, `moonshotai` or `huggingface`, allow the provider API host.
Check any custom `baseUrl` in `models.json` too.

An unknown provider, a conflicting project default or `httpProxy` in pi's settings
can block launch. Filtered pi starts offline. Sign in first and allow separate
destinations for web tools and MCP.

## Mistral Vibe

Use either engine on Linux. Allow `api.mistral.ai` on port 443, and
`auth.mistral.ai` too if you signed in with the browser. Other providers need the
host of their `api_base` in Vibe's `config.toml`.

These block the launch: `VIBE_*` variables for models or providers, a project's
`.vibe/config.toml` that changes them, a proxy in `~/.vibe/.env`, an
`allowed_models` without your model's name, and `enable_builtin_models = false`
with no model chosen. tclaude doesn't read an organization's
settings. If they move the endpoint, allow that host yourself.

Connectors, telemetry, web tools and MCP need additional destinations. Vibe works
without them.

## Troubleshooting

| Symptom | Likely cause |
|---------|--------------|
| A connection that worked stops; retry after a new lookup succeeds | Packet engine DNS lease expired — new flows need a fresh lookup; established flows were never cut |
| An allowed name intermittently reaches an unrelated site | Shared-IP reuse inside the lease window — the DNS-to-IP boundary, not a rule bug |
| Blocked host: connect hangs or `EHOSTUNREACH`/timeout | Packet engine default-drop — denied packets are dropped, not rejected |
| Blocked host under the proxy engine: immediate proxy error | Expected — the proxy refuses the CONNECT by name |
| `curl` works but another tool cannot reach anything (proxy engine) | The tool ignores proxy environment variables; proxy-unaware clients are blocked, not filtered |
| UDP/QUIC traffic silently fails under the proxy engine | By design — only TCP through CONNECT is carried |
| Launch refused: `unsupported_filtered_model_transport` | The authored list does not cover the resolved provider endpoint — add the matching pack or use network open |
| Claude Code loses the model hours into a filtered session | A subscription login cannot reach `platform.claude.com:443` to refresh its token; the launch warned about it. Include `net-anthropic` or allow that host |
| Launch refused over `HTTP_PROXY`/`ALL_PROXY` | A foreign proxy variable in the launch environment; remove it or use network open |
| Filtered rules silently became host-open (warning recorded) | A packet-engine prerequisite (`bwrap`, `pasta`, `nft`, pidfds) was missing before enforcement was selected |
| Rules recorded but "not enforced" notice on the launch | Non-activated engine cell — e.g. Copilot on Linux |
| Host loopback reachable despite no loopback row | The synthetic-address reservation gap — a CIDR or DNS-derived rule can reach host loopback on its ports |

## See also

- [Sandboxing](sandboxing.md) — the profile model, implementations, and
  composition rules.
- [Group routes](group-routes.md) — publishing services across the wall.
- [Credential proxies](proxies.md) — git, GitHub, GitLab, Linear and other
  access that needs no network hole at all.
