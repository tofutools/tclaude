# Credential proxies

Ben needs to push a fix. Keep his sandbox closed to `~/.ssh` and `~/.config/gh`.
Give him access to the repository through the daemon, which uses your credentials
on the host. [Audit](permissions-and-audit.md#the-audit-trail) records the call.

First allow the repository. The list counts for every agent, as soon as you save:

- An agent that already has a matching right can use the repository at once.
- Once the list has an entry, agents can no longer use repositories that aren't on it, even with a right of their own. Add those too.

1. Open [Config › Git & forges](dashboard-config.md#git-forges).
2. Under **Allowed remotes**, click **+ add** and write `github.com/acme/shop`.
3. Click **Save changes**, check the new line and confirm.

![Git and forges in Config, with github.com/acme/shop under Allowed remotes](assets/proxy-allow-repo.png)

Then let Ben push to it.

1. Open Ben's ⚙ menu and choose **permissions**.
2. Click **Add a permission** and pick `proxy.git.push`.
3. Under `remote`, write `github.com/acme/shop` and press Enter. Left empty, the right counts for every allowed repository.
4. Click **Save**. Do the same for `proxy.git.read`, so Ben can list remotes and fetch.

![Ben's permissions, with proxy.git.push limited to github.com/acme/shop](assets/proxy-grant-push.png)

Ask Ben to run `tclaude proxy git remotes`. It checks the read right, not the push right. Then Ben can push a branch of his own. By default `main` and `master` are protected.

**Ben pushes with the daemon’s credentials.** Protect the main branch and check
inherited permissions before adding either grant. Keep direct access to other
credential stores closed too.

<details markdown="1">
<summary>Grant read and push access to one repository from the terminal</summary>

```bash
tclaude agent permissions grant ben proxy.git.read --scope remote=github.com/acme/shop
tclaude agent permissions grant ben proxy.git.push --scope remote=github.com/acme/shop
```

</details>

A wider grant can still apply. [Review the effective scope](permissions-and-audit.md#scoped-grants).

| Service | What to limit |
|---|---|
| [Git](#git-proxy), [GitHub](#github-proxy), [GitLab](#gitlab-proxy) | Repository, with separate rights for push and merge |
| [Linear](#linear-proxy) | Team |
| [AWB](#awb-proxy) | Workspace |
| [Other APIs](#named-https-proxies) | Entire base URL, **including writes** |

## The command only appears when configured

If the command is missing, open the operator's configuration. Look for an entry
in `agent.git_proxy.allowed_remotes`, `agent.linear_proxy`, `agent.awb_proxy.url`
or `agent.http_proxies`. A managed agent can also discover services from agentd.

If Linear works for an agent but disappears in your shell, check where the key
lives. The daemon can see `LINEAR_API_KEY` in its own environment. Your shell
checks the file. Configure `api_key_file` or `allowed_teams` under `agent.linear_proxy`.

**Hiding a command leaves stored grants intact.**

## Git proxy

```bash
tclaude proxy git remotes     # list remotes with a per-remote verdict
tclaude proxy git ls-remote --remote origin
tclaude proxy git fetch --remote origin
tclaude proxy git pull        # daemon fetches, then fast-forwards locally
tclaude proxy git push --remote origin --branch my-branch
```

`pull` is deliberately split: the daemon only fetches, and the fast-forward
happens locally, so the daemon never merges or checks out in the agent's
tree. `push` supports force only as `--force-with-lease`, and only when the
operator config sets `allow_force_push`; plain `--force` is never available.

Replace `my-branch` with your branch name. **Protected refs block
direct pushes.** GitHub and GitLab check merges separately. See [operator settings](#operator-configuration).

Permissions, both scopable to a `remote` dimension:

- `proxy.git.read` — `remotes`, `ls-remote`, `fetch`, `pull`.
- `proxy.git.push` — `push`.

<details markdown="1">
<summary>Git LFS and missing uploads</summary>

`push` uploads the branch's Git LFS files first, those that the server says it
lacks, and then pushes. If one can't be uploaded, nothing is pushed, and the
answer names the file. The files come from the repository's `.git/lfs/objects`,
and only what matches the id in the pushed commit is sent. The server's address
follows from the remote's URL; `lfs.url` and `.lfsconfig` aren't used. At most
2 GiB for one file, 5 GiB and 15 minutes for one push; what was uploaded is in the
audit. For more than that an agent is told to ask you to push the branch: your own
git there runs with the repository's configuration and hooks, which can name
programs, so look at those first. When it can't be checked what the server lacks (it has no LFS or doesn't
answer, the repository keeps its LFS files in a place of its own, or there is too
much to look through), the push goes ahead and the answer says so.

</details>

<details markdown="1">
<summary>Fetch or push fails in a shared clone</summary>

Use a regular clone or a linked worktree. Git metadata symlinks that lead outside
the Git directory trigger a refusal. If the error names a borrowed object store,
grant read access to that directory or run `git repack -a -d` from the checkout.
Verify the copy succeeded before removing `.git/objects/info/alternates`.
Check **Diagnostics › Doctor** for host support.

</details>

### Operator configuration

The `agent.git_proxy` block lives in `~/.tclaude/data/config.json` (private
daemon state; migrated automatically from the legacy `~/.tclaude/config.json`).
Edit it there or in the dashboard's
[Config › Git & forges](dashboard-config.md#git-forges):

- `allowed_remotes` — the operator-global allow-list of `host/owner[/repo]`
  patterns, matched segment-wise (`*` matches one segment, and a shorter
  pattern is a prefix match). SSH and HTTPS URLs normalize to the same key.
  Authorization is the per-agent `remote`-scoped grant, or this list, or both
  must match when both exist; there is deliberately no "allow everything"
  setting. A non-empty list is also what registers the command, and it bounds
  the dashboard's Branch-column PR/branch links, which spend the same `gh`
  credentials.
- `protected_refs` — default `["main", "master"]`; an explicit `[]` disables.
- `allow_force_push` — default false.
- `ssh_key` — pin one key; empty uses the daemon's ambient ssh-agent.
- `github_token_file` — the GitHub token source (GitHub proxy only); empty
  falls back to `gh auth token`, and that is the entire token chain.
- `gitlab_hosts` — a map from a remote host to the base URL of the GitLab
  instance that serves it, `{"gitlab.example.com": "https://gitlab.example.com:8929"}`.
  It does two jobs: it is how the daemon *recognises* a remote as a GitLab
  project at all (a self-hosted instance cannot be told apart from any other
  git server by its name), and it is where the web/API root lives, which may
  differ from the SSH host in scheme and port. `gitlab.com` needs no entry
  while this map is empty. Once you list any instance, list `gitlab.com` too
  if you use it, because the one `gitlab_token_file` is sent only to listed
  instances, never to a third party you did not name. The footer's Open MRs
  indicator always needs an entry. The base must be an `https` origin,
  `https://host[:port]` with no path; the GitLab token is only ever sent to
  it. An instance served under a path (a GitLab "relative URL root") is not
  supported, and its entry is ignored with a warning. It is
  also the one way a remote URL may name a port: an `https` remote whose
  scheme, host and port are exactly a base here is accepted (see
  [GitLab proxy](#gitlab-proxy)).
- `gitlab_token_file` — the GitLab token source: a personal or project access
  token with the `api` scope. The GitLab verbs send it to the API, and git
  uses it for `https` pushes and fetches to a configured instance. There is no
  CLI fallback; with no file configured every GitLab verb refuses and says so.

**Review all listed GitLab instances.** They share a token. Limit it to the
projects you need. Git over HTTPS uses the configured token file for that exact
origin. If the file is configured but missing or empty, a push stops. Without a
configured file Git uses the operator's helper. SSH uses `ssh_key` or the SSH agent.

## GitHub proxy

```bash
tclaude proxy github pr create --title "Fix the flake" --body-file pr.md
tclaude proxy github pr view 2277
# other pr verbs: ls, checks, comments, ready, comment, edit, merge
# issue verbs:    ls, view, comment
# run verbs:      ls, log-failed, artifacts, download
```

Operations are restricted to the repository that the agent's own recorded
launch remote resolves to — and only when that remote is allowed. The token
travels as an Authorization header to the API, never through child process
argv or environment.

Scope each GitHub grant with `--scope remote=github.com/acme/shop`.

- `proxy.github.read` — `pr ls/view/checks/comments`, `issue ls/view`, and the
  `run` verbs. `run download` does write, but only into `.tclaude-artifacts/`
  inside the agent's own work tree (a computed destination, capped at 512 MiB
  compressed / 2 GiB unpacked per download, with at most 3 run directories
  kept).
- `proxy.github.write` — `pr create/edit/comment/ready`, `issue comment`. Does
  not imply merge.
- `proxy.github.merge` — `pr merge` only, split from write on purpose: an
  operator can let agents open and discuss PRs while keeping the merge button
  human. GitHub's own branch protection still applies; `protected_refs` does
  not (it bounds direct pushes only).

## GitLab proxy

```bash
tclaude proxy gitlab mr create --title "Fix the flake" --body-file mr.md
tclaude proxy gitlab mr view 157
# other mr verbs:  ls, checks, comments, ready, comment, edit, merge
# issue verbs:     ls, view, comment
# pipeline verbs:  ls
# job verbs:       log-failed <pipeline-id>, artifacts <job-id>, download <job-id>
```

Use the project from the agent's launch remote and include every subgroup.
For `!157`, pass `157`. Use a pipeline ID for `job log-failed` and a job ID
for `job artifacts` or `job download`. If an SSH URL fails with a port error,
try `git@gitlab.example.com:acme/app.git`. A port is allowed only on HTTPS
and must match the configured origin.

<details markdown="1">
<summary>Configure a self-hosted GitLab instance</summary>

To authorise some projects and not others, write them out:

```json
"agent": {
  "git_proxy": {
    "allowed_remotes": [
      "gitlab.example.com/acme/player",
      "gitlab.example.com/acme/player-dashboard",
      "gitlab.example.com/acme/tools/*"
    ],
    "gitlab_hosts": {"gitlab.example.com": "https://gitlab.example.com:8929"},
    "gitlab_token_file": "~/.config/tclaude/gitlab-token"
  }
}
```

A remote-scoped grant (`--scope remote=gitlab.example.com/acme/*`) narrows
this further per agent, as it does for GitHub.

</details>

Permissions, all scopable to a `remote` dimension:

- `proxy.gitlab.read` — `mr ls/view/checks/comments`, `issue ls/view`,
  `pipeline ls`, and the `job` verbs (`job download` writes into
  `.tclaude-artifacts/` under the same bounds as `run download`).
- `proxy.gitlab.write` — `mr create/edit/comment/ready`, `issue comment`.
  Does not imply merge.
- `proxy.gitlab.merge` — `mr merge` only. GitLab's own protected-branch rules
  and approval requirements still apply; `protected_refs` does not.

## Linear proxy

```bash
tclaude proxy linear whoami            # key identity + reachable teams
tclaude proxy linear issue view TCL-123
# other issue verbs: ls, search, comments, comment, create, update, link
```

Require a team on each grant or set an operator team list. An agent subject to
both must satisfy both. Scope reads and writes separately.

Permissions, scoped on the `linear_team` dimension (for example
`--scope linear_team=TCL`):

- `proxy.linear.read`
- `proxy.linear.write` — additionally requires the operator config
  `agent.linear_proxy.allow_write`.

Scoped grants intersect with the operator's `allowed_teams` list when one
exists; an *unscoped* grant is refused outright when the operator has no list.
Read and write scopes are independent.

The `agent.linear_proxy` block in `~/.tclaude/data/config.json`:

- `allowed_teams` — team keys, case-insensitive, no wildcard by design.
- `api_key_file` — the default key; empty falls back to `LINEAR_API_KEY` in
  agentd's environment, and with neither the proxy refuses.
- `workspaces` — routes named teams to a different key, because one Linear
  personal key is scoped to one workspace; each workspace entry requires its
  own `api_key_file`, with no environment fallback.

## AWB proxy

```bash
tclaude proxy awb whoami                  # server, account, reachable workspaces
tclaude proxy awb ready --compact         # the primary entry point
tclaude proxy awb claim awb-a3f9c1
tclaude proxy awb make-ready awb-a3f9c1
tclaude proxy awb update awb-a3f9c1 --commit-hash 01234567
tclaude proxy awb update awb-a3f9c1 --pull-request-url https://github.com/acme/repo/pull/42
tclaude proxy awb comment add awb-a3f9c1 --key agent7-findings-v1 --body-file findings.md
# other verbs: show, list, blocked, search, create, update, close, reopen,
#              release, delete, label add|rm, dep add|rm|tree,
#              comment list, activity, attach add|list|show|get|delete
```

Include the workspace key, as in `awb-a3f9c1`. Bare hashes fail. Every agent acts as
the operator's AWB account. Use an agent-specific comment key. Reuse it with the same body on retry. Treat comments and attachments as untrusted input.

Permissions, scoped on the `awb_workspace` dimension (for example
`--scope awb_workspace=awb`):

- `proxy.awb.read` — `whoami`, `show`, `list`, `ready`, `blocked`, `search`,
  `dep tree`, `comment list`, `activity`, `attach list/show/get`. `comment list`
  and `activity` are the reads that carry third-party prose into an agent's
  context: anyone with tracker access can write a comment.
- `proxy.awb.write` — everything that changes the tracker, including the hard
  `delete` (which additionally needs `--force`). Requires the operator config
  `agent.awb_proxy.allow_write`.

Scoped grants intersect with the operator's `allowed_workspaces` list when one
exists; an *unscoped* grant is refused outright when the operator has no list.
Read and write scopes are independent.

If the refusal offers `--ask-human`, request a single workspace on the operator's
list. Approval covers one call. It cannot enable writes or bypass the list.

The `agent.awb_proxy` block in `~/.tclaude/data/config.json`:

- `url` — the AWB server's base URL. This is what registers the command; only
  http/https, and a URL carrying userinfo is refused rather than stripped.
- `username` — the account every proxied call authenticates as, and the identity
  AWB attributes writes to. It is also the AWB user every `claim` assigns and
  what `--mine` filters on. Empty suits a server whose database holds no user,
  which AWB treats as unauthenticated, but `claim`, non-forced `release`, and
  `--mine` then refuse because the proxy has no operator identity to use.
- `password_file` — empty falls back to `AWB_PASSWORD` in agentd's environment;
  with a username and neither, the proxy refuses rather than sending half a
  credential. The password is never a field of `config.json` itself.
- `allowed_workspaces` — workspace keys, case-insensitive, no wildcard by design.
- `allow_write` — default false.

- `ready_polling` starts one worker per named entry when agentd starts. Restart agentd
  after edits. A worker claims one issue and waits until it closes. An agent exit or
  reassignment leaves the queue blocked. [Inspect or reset it](#inspecting-and-resetting-pickup-processes).

<details markdown="1">
<summary>Set up automatic pickup and cleanup</summary>

**Review who can edit issues first.** Metadata can override the harness, model
and effort for an automated launch. Set a workspace, group and absolute `cwd`
for each worker. The default polling interval is one minute.

Multiple processes may use the same workspace when every process has a
  non-empty label filter and those configured label sets are disjoint. An
  unfiltered process therefore must be the workspace's only process.
  Polling additionally requires `url`, a non-empty `username`,
  `allow_write: true`, and inclusion of the workspace in
  `allowed_workspaces`. With `worktree: true`, the issue ID is used verbatim as
  the branch name. Spawned agents receive workspace-scoped `proxy.awb.read`
  and `proxy.awb.write` grants.

```json
"ready_polling": {
  "tcl-backend": {
    "workspace": "tcl",
    "labels": ["backend"],
    "group": "builders",
    "cwd": "/absolute/path/to/repo",
    "interval": "1m",
    "profile": "worker",
    "sandbox_profile": "repo-write",
    "harness": "codex",
    "worktree": true,
    "monitor_commit": true
  },
  "tcl-frontend": {
    "workspace": "tcl",
    "labels": ["frontend"],
    "group": "builders",
    "cwd": "/absolute/path/to/repo",
    "monitor_pr": true
  }
}
```

Pick at most one monitor per worker. Each waits for the agent to go idle or exit.

| Option | Completion signal |
|---|---|
| `monitor_pr` | GitHub reports the issue's recorded PR merged. Check the GitHub token and allowed remote if it stalls. |
| `monitor_commit` | The recorded commit reaches `origin/main`. Squash and rebase can change its hash and block pickup. |
| `monitor_close` | The agent closes the issue. |

For `monitor_pr`, record `pull_request_url`. For `monitor_commit`, record `commit_hash`
and check that the proxy allows `origin`. Both require an idle or exited agent before
the worker closes the issue. If the proxy cannot read the PR, check the daemon log.

**Save changes before closing.** Cleanup can retire the agent and remove its linked
worktree even when the branch survives. The branch is kept unless the worker can verify its tip landed.

</details>

### Usage ceilings on pickup

Set `ratelimit` at the top level to pause new claims when either usage window
reaches its ceiling. Work already assigned continues.

```json
{
  "ratelimit": {
    "five_hour_percent_max_used": 90,
    "seven_day_percent_max_used": 99
  }
}
```

The long window covers weekly Claude and Codex usage and monthly Copilot quota.
OpenCode and Gemini skip this check. **Missing or stale readings let work proceed.**
Check `awb.ready.ratelimited` in Audit for a pause. With `"harness": ["codex", "claude"]`
the worker tries the first harness under its limits. Check sandbox protection and
model compatibility for both before enabling fallback.

### Inspecting and resetting pickup processes

Because a process never advances past an issue that does not close, an issue
nobody finishes blocks its process indefinitely. `tclaude pickup` is the
operator's view of every process and the way to unblock one. Like `tclaude
proxy`, the command only exists when an AWB proxy (`agent.awb_proxy.url`) is
configured, and both of its daemon endpoints are human-only.

```bash
tclaude pickup ls              # every process, its issue, and the agent on it
tclaude pickup ls --json       # the same, as the daemon's JSON
tclaude pickup watch           # live view; r resets the selected process
tclaude pickup reset tcl-backend [--issue tcl-a1]
```

`reset` only removes the daemon's dispatch record, so the process polls for the
next ready issue on its next tick. It deliberately leaves the AWB issue and the
agent alone: release or close the issue, and retire the agent, yourself if they
should not continue. An issue that is still ready and unassigned may be picked
up again. A reset waits (briefly) for a poll of the same
process that is already running, so it never cuts off a claim or spawn half
way; if the poll does not finish in time the reset is refused and can simply be
retried. `--issue` makes the reset conditional on the process still holding
that issue; `watch` always resets that way, so a refresh cannot redirect a
confirmed reset onto a newly picked-up issue.

## Teaching agents to use the proxies

```bash
tclaude setup --install-proxy-skills
```

Setup reads the host config. Before installing, set `allowed_remotes` for Git.
For Linear, set `api_key_file` if only the daemon can see the key.
Reinstalling refreshes selected skills. Remove obsolete skills separately.

## See also

- [Sandboxing](sandboxing.md) — the hardening posture these proxies make
  survivable.
- [Permissions and audit](permissions-and-audit.md) — scoped grants, denies,
  and `--ask-human`.
- [Network filtering](network-filtering.md) — reaching hosts directly when a
  proxy is the wrong shape.

## Named HTTP(S) proxies

**Check the upstream token first.** A grant lets an agent attempt writes anywhere
under the base URL. Choose the narrowest path and token permissions that work.
Keep the credential outside all agent-readable folders.

Give the service a name in the operator’s private config.

```json
{
  "agent": {
    "http_proxies": {
      "inventory": {
        "url": "https://inventory.example/api/v1",
        "header": "Authorization",
        "header_value": "Bearer ",
        "header_value_file": "~/service-token.txt"
      }
    }
  }
}
```

The file can contain just the token, such as `secret-token`. When both fields
are set, the header is `header_value` followed by the file contents, with no
implicit separator. The example sends `Authorization: Bearer secret-token`.
Leading and trailing file whitespace is trimmed; whitespace in `header_value`
is preserved, including the space after `Bearer`. Either field can also be used
alone: a file-only configuration should contain the complete header value.
An empty file contributes an empty string; the combined header value must still
be nonempty and valid.
HTTP and HTTPS base URLs are supported, without URL credentials, queries or
fragments. Prefer HTTPS for remote services. Separate instances can use
separate services, API prefixes and credentials. Run
`tclaude setup --install-proxy-skills` to install the optional `proxy-http`
skill when this family is configured.

Grant access to one instance by its exact, case-sensitive name:

```bash
tclaude agent permissions grant worker proxy.http --scope http_proxy=inventory
tclaude proxy http inventory 'items?limit=10'
tclaude proxy http inventory items -X POST -H 'Content-Type: application/json' --body-file item.json
tclaude proxy http inventory items --json
```

An unscoped `proxy.http` grant permits all configured instances. There are no
method or endpoint permissions: this grants full access within the service's
base URL, including writes. It is neither default-granted nor implied by group
ownership. `--ask-human 60s` requests one-shot approval through the ordinary
permission gate.

Paths are appended to the configured base path; a leading slash has the same
meaning as a relative path. Absolute URLs, traversal segments, encoded
separators and ambiguous double-encoded paths are refused. The daemon adds the
configured header after caller headers, so callers cannot replace it. Host and
transport headers are reserved. CONNECT and TRACE are refused. Redirects are
returned without following them, and ambient HTTP proxy settings are ignored.

By default the CLI prints the raw response body. `--json` prints `status`,
`headers` and a base64 `body`, preserving binary data. HTTP 4xx/5xx responses
retain their body and produce a nonzero CLI exit status. `--body-file -` reads
stdin. Request and response bodies are limited to 4 MiB; credential files are
limited to 16 KiB. Calls have a 60-second daemon deadline and are never
retried automatically. A timeout or unreadable/oversized response can occur
after an upstream write succeeded; check the service before retrying.

The daemon endpoint is `POST /v1/http/request`, with `name`, `method`, `path`,
optional `headers` (a string map), and optional `body` (base64). Its successful
transport response wraps the upstream status, headers and base64 body; an
upstream error status still returns this wrapper. Calls are audited as proxy
operations with the caller's instance-name permission scope.

The dashboard permission editor can grant `proxy.http`. To limit access, choose configured instance names in its `http_proxy` scope picker. The permission appears when `agent.http_proxies` contains at least one instance.

### Ordinary HTTP clients

Agents launched or resumed by tclaude receive one environment variable for
each instance their effective `proxy.http` grant permits:

```bash
curl --noproxy 127.0.0.1 "${TCLAUDE_HTTP_PROXY_inventory}items?limit=10"
curl --noproxy 127.0.0.1 -X POST -H 'Content-Type: application/json' \
  --data-binary @item.json "${TCLAUDE_HTTP_PROXY_inventory}items"
```

The variable name is `TCLAUDE_HTTP_PROXY_` followed by the exact configured
instance name by default. Set `environment_variable` on an `agent.http_proxies` entry to override it, for example `"environment_variable": "INVENTORY_API_URL"`. Names must be unique among the proxies granted to an agent and compatible with environment variables (no `=` or NUL). Custom names replace the default variable. Each value is a base URL with a trailing slash. Use shell-safe
instance names such as `inventory` or `my_service` when accessing variables
from a shell. Other environment-compatible names can be read with `printenv`
or a language's environment map.

These URLs accept ordinary HTTP methods, headers and raw bodies, and return
the upstream status, headers and raw body. The launch creates a loopback bridge
inside the agent's network namespace; the bridge carries requests to agentd
through its authenticated Unix socket. This keeps the URLs usable with isolated
networking. The daemon performs the upstream request and adds the configured
credential header. The CLI command remains available independently.

URLs include an unguessable local capability for one instance. Treat them as
private to the agent. They are not service credentials and are never sent to
the upstream service. The daemon also verifies the bridge's live launch pane
and generation and rechecks the agent's instance-scoped permission on every
request. Revoked permissions immediately stop further upstream requests.
The gateway applies the same path, redirect and body limits as the CLI and
strips hop-by-hop headers. It does not follow upstream redirects.

Permission and configuration changes take effect in the injected environment
on the next launch or resume; existing gateways still enforce current grants.
A daemon restart requires the agent's Unix socket to be reachable again, but
does not invalidate the bridge's local URL. Gateway request URLs and bodies
are excluded from audit and request logs; audit rows record the instance and
permission scope. Proxy URL variables are stripped when building another
agent's launch so capabilities cannot be inherited by accident.

The raw daemon route is `/v1/http/proxy/NAME/PATH`, over the existing Unix
socket. `GET /v1/http/environment` returns only the allowed instance names to
a verified agent or launch bootstrap; it never returns service credentials or
upstream URLs.

Gateway clients must be able to reach loopback in the agent launch namespace. Use `--noproxy 127.0.0.1` with curl when ambient proxy settings would redirect local requests. A harness tool running in a separate network namespace may need the Unix-socket `tclaude proxy http` command instead. Redirect locations and cookie attributes are returned unchanged; the gateway does not rewrite them or follow redirects. If gateway discovery is temporarily unavailable at launch, the agent starts with a warning and without gateway URLs.
