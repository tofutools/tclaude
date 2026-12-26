#!/usr/bin/env python3
"""Writes the chat's list of emojis, from the public lists of emoji-data and gemoji,
and from Unicode's own what they do not have yet.

  scripts/chat-emoji.py <emoji-data's emoji.json> <gemoji's db/emoji.json> <emoji-test.txt>

Where they are from is in pkg/claude/common/emoji/README.md.
"""
import json
import pathlib
import re
import sys

OUT = pathlib.Path(__file__).parent.parent / "pkg/claude/common/emoji/emoji.json"
GROUPS = ["Smileys & Emotion", "People & Body", "Animals & Nature", "Food & Drink", "Activities", "Travel & Places", "Objects", "Symbols", "Flags"]
TITLES = {"Smileys & Emotion": "Smileys", "People & Body": "People"}


def main():
    data, more = (json.loads(pathlib.Path(name).read_text()) for name in sys.argv[1:3])
    bare = lambda emoji: emoji.replace("\ufe0f", "")
    extra = {bare(one["emoji"]): one for one in more}
    taken = {name for one in data for name in one["short_names"]}
    groups = {name: [] for name in GROUPS}
    for one in sorted(data, key=lambda one: one["sort_order"]):
        if one["category"] not in groups:
            continue
        emoji = "".join(chr(int(code, 16)) for code in one["unified"].split("-"))
        also = extra.get(bare(emoji), {"aliases": [], "tags": [], "description": ""})
        names = [one["short_name"]] + [name for name in one["short_names"] if name != one["short_name"]]
        for name in also["aliases"]:
            if name not in taken:
                names.append(name)
                taken.add(name)
        known = set("_".join(names).replace("-", "_").split("_"))
        words = " ".join([*also["tags"], also["description"]]).lower().replace(":", " ").replace(",", " ").split()
        words = [word for word in dict.fromkeys(words) if word not in known and word not in ("of", "with", "and", "the")]
        groups[one["category"]].append([emoji, " ".join(names), " ".join(words)])
    known = {emoji for rows in groups.values() for emoji, *_ in rows}
    group = ""
    for line in pathlib.Path(sys.argv[3]).read_text().splitlines():
        if line.startswith("# group:"):
            group = line.split(":", 1)[1].strip()
        if "; fully-qualified" not in line:
            continue
        codes = [int(code, 16) for code in line.split(";")[0].split()]
        emoji = "".join(map(chr, codes))
        if emoji in known or any(0x1F3FB <= code <= 0x1F3FF for code in codes):
            continue
        # "# <emoji> E17.0 distorted face"
        name = "_".join(re.findall(r"[a-z0-9]+", line.split("#", 1)[1].split(None, 2)[2].lower()))
        while name in taken:
            name += "_2"
        taken.add(name)
        groups[group].append([emoji, name, ""])
    lines = []
    for name in GROUPS:
        rows = ",\n".join(json.dumps(row, ensure_ascii=False, separators=(",", ":")) for row in groups[name])
        lines.append(f'{{"group":{json.dumps(TITLES.get(name, name))},"emojis":[\n{rows}\n]}}')
    OUT.write_text("[" + ",\n".join(lines) + "]\n")


if __name__ == "__main__":
    main()
