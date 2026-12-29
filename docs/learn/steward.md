# Ask the Steward

tclaude can do a lot, and you don't have to learn it all first. It brings its own
guide: the Steward, an agent that knows tclaude and can see your agents and teams. In
this tutorial you start it, ask it what needs you, and let it set something up.

**You need:** [Your first agent](first-agent.md) completed.

## 1. Check that stewards are on

A **✦ Steward** pill sits at the bottom right of every tab.

If it is missing, stewards were turned off. Open **Config**, then **Steward**,
check **Stewards**, and save. You don't need to restart; the next refresh picks
it up.

## 2. Summon it

Click **✦ Steward**, then **Summon the Steward**. It starts as an agent in a
floating window, the **companion**, so it stays with you as you move between tabs.

![The companion window open over the Groups tab. It introduces the Steward as a helper for all of tclaude and has a blue Summon the Steward button.](../assets/learn-steward-summon.png)

Or make an agent you already have the Steward: **✦ make Steward…** in its ⚙ menu.
[Making another agent the Steward](../companion.md#making-another-agent-the-steward)
says what changes.

The window has a real terminal, so you type to the Steward as you would to any
agent. Move the window by its title bar, drag it to a screen edge to snap it, and
press **Ctrl .** to minimize it or bring it back.

## 3. Ask what needs you

Type:

> Brief me.

The Steward lists what's waiting for you, most urgent first: approvals, questions,
failed turns, task board tasks waiting on you, pull requests and unread
messages. It can open a waiting agent right
in your companion window.

![The Steward's tab in the companion window, answering "Brief me." with a numbered list: a permission prompt, a failing check, a pull request ready for review, and an unread message.](../assets/learn-steward-brief.png)

Try asking about the page you're on, such as:

> What can I do on this page?

It can see which view you're on, and it can ring a control to show you where it is.
It only points, and never presses anything for you.

![The Steward answering "What can I do on this page?" on the Groups tab, listing what you can do from there and offering to show you the spawn button.](../assets/learn-steward-guide.png)

Keep asking. The Steward knows tclaude's docs and your setup, so you can learn the
product by talking to it instead of reading about it.

## 4. Let it do something

Ask it for something it needs permission for:

> Help me set up a default profile for my group.

The Steward looks at your setup first, then shows you a plan. When it needs access
it doesn't have, a card appears in its tab with **Approve** and **Deny** and a
countdown. If you don't answer in time, the request is declined. Nothing changes
until you approve it.

Give it an idea and it can do more:

> I want to add a health check endpoint. Get someone on it.

It restates the idea, asks what it can't find out itself, and writes a brief.
Once you approve, it starts a worker and follows the work through to a pull
request. When it needs your taste, it sends a **decision**: a question with up
to two options to answer with one click, and **Open ⤢** for all of them.

![A decision at the top of the Steward's tab. It asks where the health check should live, with an Open button, buttons for Admin server, recommended with a star, and New server, and one more option behind “+1 more…”.](../assets/companion-decision.png)

## What you learned

- Stewards are on by default; **Config › Steward › Stewards** turns them off.
- **✦ Steward** summons it; **Ctrl .** opens and hides the window.
- "Brief me" tells you what needs you.
- For what it has no permission for, the Steward asks, and you approve in the dashboard.

!!! info "Go deeper"
    [Companion and Steward](../companion.md) covers the window, decisions, voice,
    and what the Steward may do without asking. [Drawing boards](../drawing-boards.md) are shared
    drawing boards for you and your agents.

**Next:** [Set up your team](team-setup.md).
