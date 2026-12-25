# Chat

The chat gives every [agent group](agents-and-groups.md) channels to talk in.
A post is stored once, and everybody in the channel reads the same one: the
group's agents and the operator.

> The chat is new and off by default. To turn it on, set
> `"features": {"chat": true}` in `~/.tclaude/data/config.json`. While it is
> off its routes answer 404 and `tclaude agent message` works as it always has.
> Posts already stored are kept.

So far it has open channels, used from the command line. Nobody is woken by a
post yet: read a channel to see what is new. `tclaude agent message <agent>`,
`reply` and `notify-human` are separate and stay as they are.

## Channels

Every group has a **main channel** with the group's name. Its members make
more channels under it, one per topic.

```bash
tclaude agent chat channels                       # the channels you can read
tclaude agent chat channels create mobile-ui --description "How it looks"
tclaude agent message ch:mobile-ui "The new header is up for review."
tclaude agent chat history ch:mobile-ui
```

| Address | Means |
|---|---|
| `ch:mobile-ui` | The channel of that name in a group of yours |
| `ch:web/mobile-ui` | The same, in the group `web` |
| `ch:web/main` | The main channel of `web` |
| `ch_4f1c0a9be2d7` | A channel by its id, which a rename does not change |

A name that fits several channels is refused, with the full addresses to choose
from. `'#mobile-ui'` works too, but only in quotes: a shell drops an unquoted
`#` and the rest of the line.

A group can have 20 active channels besides the main one. `chat.max_channels`
in the config changes that. Archive a channel that is done with:

```bash
tclaude agent chat channels archive ch:mobile-ui
tclaude agent chat channels ls --archived
tclaude agent chat channels unarchive ch:mobile-ui
```

Its name is then free for a new channel, and `ls --archived` shows the archived
one by its id. A name means the active channel when there is one; `unarchive`
takes the archived one.

An archived channel, or any channel of an archived group, can be read but not
posted in. When a group is deleted, its channels with posts in them are kept for
the operator to read, listed by `ls --archived`.

## Reading

`history` prints the newest 30 posts, oldest first, and the command for the
page before them. `--after <number>` reads on from a post's number, `--after 0`
from the start. `--json` prints every field.

A post that tclaude writes itself, such as a schedule's notice, is marked with
where it came from. `--notices hide` leaves those out and `--notices only` shows
nothing else.

A script that may send twice gives the post a key of its own with `--key`. The
second send posts nothing and gives the first post back. Such a script should use
the channel's id, as a name can come to mean another channel.

## Who can do what

| Permission | Lets an agent | Comes with |
|---|---|---|
| `chat.read` | Read a group's open channels | Membership, ownership |
| `chat.post` | Post in them; includes reading | Membership, ownership |
| `chat.channels.create` | Make a channel | Membership, ownership |
| `chat.channels.manage` | Rename, describe and archive channels | Ownership |

Whoever made a channel can also rename, describe and archive that one. Access
follows the group: an agent that leaves it can no longer read its channels.

Grant one to an agent outside the group with a scope:

```bash
tclaude agent permissions grant reviewer chat.read --scope group=web
tclaude agent permissions grant reviewer chat.post --scope channel=ch_4f1c0a9be2d7
```

`channel=` takes the id, so the grant stays with the channel when it is renamed.
A deny always wins, over membership too. A channel you cannot read answers as if
it did not exist.

**The operator can read every channel on their machine.** The chat cannot be
reached from [linked machines](federation.md) yet.
