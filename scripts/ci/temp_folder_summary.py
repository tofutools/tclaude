"""Say what fills the account's temp folder, without printing names in it.

Usage: temp_folder_summary.py <folder> <seconds>

The folder is shared with other people's programs, and CI's logs are public. So
only the prefixes below are ever printed, never a name found in the folder;
everything else is one number.
"""
import os
import sys
import time

KNOWN = ["tclaude-", "go-build", "Test", "npm-", "node-", "tmux-", "goreleaser", "playwright"]


def size(path, deadline):
    """Bytes below path, or None when the deadline passes first."""
    total, folders = 0, [path]
    while folders:
        if time.monotonic() > deadline:
            return None
        try:
            with os.scandir(folders.pop()) as entries:
                for entry in entries:
                    if time.monotonic() > deadline:
                        return None
                    try:
                        if entry.is_dir(follow_symlinks=False):
                            folders.append(entry.path)
                        else:
                            total += entry.stat(follow_symlinks=False).st_blocks * 512
                    except OSError:
                        pass
        except NotADirectoryError:
            try:
                total += os.lstat(path).st_blocks * 512
            except OSError:
                pass
        except OSError:
            pass  # gone meanwhile, or not ours to read
    return total


def summary(folder, seconds):
    deadline = time.monotonic() + seconds
    found, other, listed = {prefix: [] for prefix in KNOWN}, 0, True
    with os.scandir(folder) as entries:
        for entry in entries:
            if time.monotonic() > deadline:
                listed = False
                break
            prefix = next((p for p in KNOWN if entry.name.startswith(p)), None)
            if prefix is None:
                other += 1
                continue
            try:
                found[prefix].append((entry.stat(follow_symlinks=False).st_mtime, entry.path))
            except OSError:
                pass
    count = other + sum(map(len, found.values()))
    yield f"{count}{'' if listed else ' or more'} entries at the top level"
    for prefix, items in found.items():  # ours first, while there is time to count
        if not items:
            continue
        sizes = [size(path, deadline) for _, path in items]
        known = sum(s for s in sizes if s is not None) // 1048576
        partly = "at least " if None in sizes else ""
        hours = max(0, (time.time() - min(items)[0]) / 3600)
        yield f"{prefix}*: {len(items)}, {partly}{known} MB, the oldest {hours:.0f} hours old"
    yield f"other: {other}"


if __name__ == "__main__":
    try:
        for line in summary(sys.argv[1], float(sys.argv[2])):
            print("  " + line)
    except Exception:
        # Not the error itself: it could hold a name from the folder.
        print("  could not be counted")
