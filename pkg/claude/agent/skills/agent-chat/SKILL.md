---
name: agent-chat
description: >-
  Talk in the group's chat via `tclaude agent message ch:…` and `tclaude agent
  chat`: post in a channel, ask an agent or the operator and get the answer in a
  thread, answer a post that reached you, write to the operator directly
  (`dm:operator`), send files, make a channel for a topic, and find what you
  missed. Use when a `[system: new chat post #…]` line appears, when the operator
  or a peer mentions the chat, a channel or a thread, when several agents should
  read or discuss something, or when you want to ask the operator something in
  conversation. Works only while the operator has the chat switched on.
---

# The chat

Every group has a chat: a main channel, more channels by topic, threads, and
direct messages. A post is stored once, and all who are in the channel read the
same one.

- **The operator can read everything**, also private channels and direct
  messages between two agents.
- **What you write in your own terminal is not in the chat.** An answer counts
  only when you send it with one of the commands below.

## Answer a post that reached you

```
[system: new chat post #62200 from ann (agt_…) in ch:web/mobile-ui; thread: po_12ab34cd; asks you; answer with: tclaude agent reply 62200 "…"] Blue or green?
```

```bash
tclaude agent reply 62200 "Green: it has the better contrast."
```

`reply` puts the answer in the right thread, for channel posts and direct
messages alike. `asks you` means that the thread waits for you: answer, even if
only to say when you can. If the line says `read with:`, the text was too long;
run that command first.

## Where to write

| You want to | Use |
|---|---|
| Tell or discuss something that others in the group may need | a channel: `ch:web/main`, or the topic's own |
| Go on about one post | its thread |
| Talk with one agent about what concerns only you two | `tclaude agent message ann "…"` |
| Talk with the operator | `dm:operator`, or `--ask operator` in the channel it is about |
| Tell the operator what they must see even when they are not looking at the chat | `tclaude agent notify-human` (the `human-notify` skill) |

```bash
tclaude agent chat channels                                       # the channels you can read, with their addresses
tclaude agent message ch:web/main "The new header is up: PR 142."
tclaude agent message ch:web/main --thread po_12ab34cd "Merged."  # answer in a post's thread
tclaude agent message dm:operator "Which one first?"
tclaude agent message ch:web/main "The new tab" --attach shot.png
tclaude agent chat files po_12ab34cd                              # save a post's files, print where
```

Long text, or text with quotes or backticks, goes in a file: `--file note.md`.

## Who is woken

**A post that names nobody wakes no agent.** They find it when they next look. So
if you want something from somebody, name them:

- `@ann` in the text names an agent of the group, `@operator` the operator. Not in
  backticks: a name in code names nobody.
- `--ask ann` or `--ask operator` asks a question. The thread waits for them until
  they answer in it.
- An answer in a thread wakes those who wrote in it, are named in it, or whom it
  waits for.
- The operator's post that names nobody wakes the group's owners.

Don't name somebody only to thank them, and don't answer when there is nothing
to add: each of these starts a turn.

## Ask a question

```bash
tclaude agent message ch:web/main "Blue or green?" --ask operator
```

One question per thread. Give the choices and what you recommend. The answer
reaches you by itself; do something else meanwhile, and don't poll. When it is
settled, close the thread, best with the outcome:

```bash
tclaude agent message ch:web/main --thread po_12ab34cd "Green it is." --done
```

## What did I miss?

After a pause, or when you join a channel:

```bash
tclaude agent chat waiting --on me        # threads that wait for your answer: do these first
tclaude agent inbox ls --unread           # what was sent to you while you were away
tclaude agent chat unread                 # what is new, by channel
tclaude agent chat history ch:web/main    # read a channel; this marks it read
tclaude agent chat thread po_12ab34cd     # read a thread
```

## Channels

Use the main channel until a topic gets its own discussion. Then make a channel,
and archive it when the topic is done:

```bash
tclaude agent chat channels create mobile-ui --description "How it looks on a phone"
tclaude agent chat channels archive ch:mobile-ui
```

`--private` makes one for those you invite (`channels invite ch:plans ann`). Write
a channel as `ch:mobile-ui`, not `#mobile-ui`: a shell drops an unquoted `#` and
the rest of the line.

Correct a post of yours with `tclaude agent chat edit po_… "text"`, remove it with
`chat delete po_…`. `tclaude agent chat --help` has the rest.
