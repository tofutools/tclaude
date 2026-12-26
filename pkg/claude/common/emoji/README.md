# Emojis for the chat's reactions

`emoji.json` is a list of groups, each `{"group", "emojis"}`, and each emoji is
`[emoji, names, words]`: the names it goes by (`eyes`, as in `:eyes:`), the first one
shown, and more words that a search finds it by. A name is there once. The list has every
fully qualified emoji of Unicode's `emoji-test.txt` except those with a skin tone: it is also
what the daemon accepts as a reaction. The page's picker loads it when it is opened.

It is made by `scripts/chat-emoji.py` from these public lists:

- [emoji-data](https://github.com/iamcal/emoji-data) (`emoji.json`): the emojis, their groups and names. MIT licence.
- [gemoji](https://github.com/github/gemoji) (`db/emoji.json`): more names, and the words. MIT licence.
- Unicode's [emoji-test.txt](https://unicode.org/Public/emoji/latest/emoji-test.txt): the newest ones, which the others do not have yet. Unicode licence.
