# Find yesterday’s work

You remember a fix for a checkout timeout. Was it in alice's terminal or in a
discussion with the team?

## If you remember the agent

1. Open **Groups** and type `alice` in **Filter groups & members**. You can
   also try part of a branch name or working directory.
2. Expand the group. If alice is missing, turn on **▾ view → show offline**.
   A group can override this under **⚙ → offline → shown**.
3. Check the branch and folder. If alice is offline, click the empty circle
   (○) to wake it. On its row choose **⚙ → terminals & windows… → Open session
   in browser** to read the conversation and continue where you left off.

![Find alice in Groups and locate Open session in browser](../assets/fguide-find.png)

In the dashboard:

1. In **Groups**, open the view menu and include retired agents.
2. Find the old agent and restore it to its group if you need to continue.

![Find a retired agent](../assets/keep-back.png)

## If you remember a phrase

Try finding a timeout from just one line of the error.

1. In **Groups**, clear the filter and click **📜 search conversations**.
2. Enter `Checkout timed out`. Search checks titles and transcripts on this
   machine as you type. Use at least three characters.
3. Check the date and the matching line. Here, `checkout.go` tells you that
   alice was working on the right problem.

![Search for Checkout timed out and find alice’s message about checkout.go](../assets/find-checkout.png)

**To pick up the work**, type `alice` in **Filter groups & members** and
[open the terminal](#if-you-remember-the-agent). For a retired agent, choose
**reinstate**. For a conversation that never had an agent, use **promote** to
give it a name and a group.

Results are limited. Try a more specific phrase or use the
[conversation commands](../conversations.md) to narrow the time range.
See [Bring back earlier work](keep-agents-going.md#7-bring-back-earlier-work)
for the steps after you find a match.

## If it was a team discussion

In the dashboard:

1. Open **Chat** and search for a distinctive phrase.
2. Open a matching post to see the discussion around it.

![Look for a phrase in Chat](../assets/chat-find.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent chat search "address form" --messages
```

</details>

> **You, to the Steward:**
> **“Find the discussion of the address form. What did the team decide?”**

Open **Chat** and use the sidebar search with **Also search in posts**.
If you know the channel, open it and use **Search** there. Open the matching
post to read the replies.

With the thread open, press **Ctrl+F** (**⌘+F** on Mac) and type part of a
reply, for example `checkout.go`. This filters posts within that thread and
highlights the matching text. Click a match to see the surrounding discussion
and reply there.
