# Federation reference

Debug a blank peer tab by following the request from browser to receiver. Start with the
[local connection](#local-dashboard-fleet-status), then check [the
proxy](#dashboard-peer-proxy) and the [receiver's omissions](#peer-ui-request-contract).

These routes use the dashboard session. For an interactive check, use [the
CLI](federation-peers.md#live-peer-views-from-the-cli).

## Peer UI request contract

The receiver takes the calling instance ID from the authenticated connection. Inspect
`peer_view.included` and `peer_view.omitted` on a snapshot. Each omission names a
feature and its required permissions. An empty array or zero can mean the caller lacks
access.

For example, if the roster is there but live agent details are blank, check [status
sharing](federation-peers.md#shared-agent-status) before treating the agent as idle.

## Node summaries and polling

Use `GET /api/node-summary` for a map card and `GET /api/snapshot` when you need the
full visible roster. Poll visible cards only. After a disconnect, mark old values stale
until the next successful read.

## Local dashboard Fleet status

Check `GET /api/federation/status` on the local dashboard for connection problems. This
wraps `GET /v1/federation/status`. Even unrestricted peers must use their own local
dashboard for federation administration.

## Dashboard peer proxy

Keep the browser on its own origin. Prefix the target path with `/api/peer/INSTANCE`,
for example `GET /api/peer/inst_…/snapshot`. Check the instance ID and target's
availability before retrying. A peer can withhold an entire route.

## Remote operator actions

For lifecycle actions, check the grant on **every active group** the agent belongs to.
Retire, clone and move also check groups it owns. A successful read alone gives no
authority to stop an agent.

For moves, [check the existing move](federation-moving.md#moving-an-agent) before
repeating a request after a disconnect.

## Local dashboard bundle offers

Start with `POST /api/federation/offer-config` or `POST /api/federation/share-agent`.
Keep the offer ID. Verify [import](federation-moving.md#sharing-an-agent-with-a-peer) on
the receiving node separately from delivery.

## Local dashboard labels and hub setup

Read `GET /api/federation/node-labels` before posting an edit such as
`{"add":["test-rig"],"remove":["spare"]}`. For hub admission, [preview the
code](federation-peers.md#joining) on the node that will join.

## Local dashboard jobs, repositories and viewers

Submit to `POST /api/federation/jobs` with the registered repository alias, ref, group
and command. Find the durable ID with `GET /api/federation/jobs` if the submission
response was lost. Use [terminal viewers](federation-work.md#remote-terminals) to watch
an interactive session.

## Local dashboard away administration

Read `GET /api/federation/away`. A null `away` means forwarding is off. POST to the same
path with `cover` and optional `until`. Show the returned warnings. Use `POST
/api/federation/return` to stop coverage.

## Dashboard incremental job output and identity transitions

Poll `GET /api/federation/jobs/{id}/output` locally. The CLI uses
`/v1/federation/jobs/{id}/output`. Both check job ownership.

If an instance ID changes, pause work for that target and [verify rotation or
recovery](federation-admin.md#identity-rotation-and-key-loss-recovery) before resuming.
