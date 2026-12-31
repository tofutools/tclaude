# Models and usage

Where should the code run, and who should pay for model calls?

| Goal | Choose |
|---|---|
| Keep the code on a laptop and use a server's API key | [Model gateway](#model-gateways) |
| Give a teammate a week of API access | [Capped grant](#usage-sharing-a-dollar-cap-on-a-peers-gateway-grant) |
| Pay for your own worker on a colleague's machine | [Requester-paid worker](#requester-paid-workers) |

## Model gateways

The laptop runs the worker. The gateway handles its provider requests, so **trust the
gateway with the prompts and responses**. The API key stays on the gateway.

In the dashboard:

1. Open **⚙ Fleet config → Model gateways → Add gateway…** on the paying node.
2. Choose the provider, enter an API key, restrict the models and set limits.
3. Use **Test the key** before sharing. The example uses a dummy key and stops before the test.

![Draft a model gateway with a model restriction](assets/fguide-model.png)

<details markdown="1">
<summary>With commands</summary>

```bash
# Gateway machine: laptop is a trusted consumer peer.
tclaude federation grant laptop models.proxy --scope http_proxy=anthropic
# Consumer machine: master is the trusted gateway peer.
tclaude agent permissions grant worker models.proxy --scope peer=master --scope http_proxy=anthropic
tclaude agent spawn team --harness claude --model-proxy anthropic@master --initial-message 'Continue the task'
```

</details>

Check usage on the paying machine. To pause just one consumer, run `tclaude federation
models disable --name anthropic --peer laptop`. Use `enable` with the same flags to
resume.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation models status
tclaude federation models usage
```

</details>

## Running as yourself on another node (Claude subscription)

For your own Claude Code sessions, run `claude setup-token` where you're logged in.
Paste the token under **⚙ Fleet config → Model gateways → My Claude subscription**. Keep
the token private. **Forget…** removes the local copy. Revoke a leaked token in Claude's
settings under **Claude Code**.

In the remote spawn dialog, choose **Claude login → Your Claude subscription**.
**Use only a host you trust with the token.** Its daemon holds the token in memory.
After a daemon restart, send it again before relaunching the worker.

## Usage sharing: a dollar cap on a peer's gateway grant

Give Alice a week and $20 on the gateway named `team-key`. Usage counts from the start
of the grant. Increasing the limit keeps the amount spent. Models with unknown prices
are blocked on capped grants. **Requests already in flight can take the total over
the cap.** Check remaining access with `tclaude federation shares`.

In the dashboard:

1. Open **⚙ Fleet config → Usage sharing** to see spending and expiry.
2. Choose **Revoke…** and check the peer and grant before confirming. Cancel to leave access unchanged.

![Inspect a capped grant and preview revocation](assets/fguide-usage.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation grant alice models.proxy --scope http_proxy=team-key --max-usd 20 --for 7d
tclaude federation grants alice   # … [max $20.00] [expires …]
```

</details>

## Requester-paid workers

For a worker in someone else's group, let the host borrow your gateway for the worker's
lifetime. Review the receiving group's landing policy and your gateway limits first.
Check active leases with `tclaude federation models leases`.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation grant colleague models.proxy.leased --scope http_proxy=anthropic
tclaude federation spawn-request builders@colleague --credentials proxy:anthropic@self --brief 'Check the change'
# Teleport uses the same credential choice:
tclaude agent teleport colleague --group builders --credentials proxy:anthropic@self
```

</details>
