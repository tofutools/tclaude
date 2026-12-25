"""Remove what stopped builds and tests left in the account's temp folder.

Usage: clear_temp_folder.py <folder> <seconds>

The operator allowed this for the names in PREFIXES when they are older than 3
days, and for nothing else: other projects and people use the folder too.

- Only entries at the top level of the folder, of this account, on its disk.
- An entry's age is that of the newest thing in it: a folder's own time does not
  change when something deeper is written. Counted from when a file was written
  or was put there, whichever is later: unpacked and copied files keep old
  dates. All of it is looked at right before it is removed; what cannot be
  looked at stays.
- A symlink is never followed. A link in an entry is removed, not its target.
- After the given time no further entry is begun, so that a first clearing is
  spread over some jobs. One that was begun is finished.
- Only numbers are printed, never a name: CI's logs are public.

It runs only where TCLAUDE_CI_CLEAR_TEMP is 'yes', which the action for the
self-hosted runner sets, so not in anybody's own shell by accident.
"""
import os
import random
import shutil
import stat
import sys
import time

PREFIXES = ("tclaude-", "Test", "go-build")
# tclaude's own, and not leftovers: the instructions and skills a running agent
# was started with, for as long as it lives; and uploads, which the daemon
# clears itself; and the home of a sandbox dashboard, which may be idle for days
# (scripts/sandbox/ui.sh).
KEEP = ("tclaude-managed-", "tclaude-spawn-attachments", "tclaude-sandbox.")
MAX_AGE = 3 * 24 * 3600


class Stays(Exception):
    """The entry is not to be removed."""


def changed_at(info):
    """When a file was written, or put there, renamed or changed in its rights:
    nothing can set that second time back."""
    return max(info.st_mtime, info.st_ctime)


def look(entry, device, cutoff, deadline):
    """The bytes in entry. Raises Stays when anything in it is too young, on
    another disk or cannot be looked at, or when the time is over."""
    total, paths = 0, [entry]
    while paths:
        if time.monotonic() > deadline:
            raise Stays
        path = paths.pop()
        info = os.lstat(path)
        if changed_at(info) >= cutoff or info.st_dev != device or info.st_uid != os.getuid():
            raise Stays
        total += info.st_blocks * 512
        if stat.S_ISDIR(info.st_mode):
            paths += [os.path.join(path, name) for name in os.listdir(path)]
    return total


def remove(entry):
    if not stat.S_ISDIR(os.lstat(entry).st_mode):
        os.unlink(entry)
        return
    # Go's module cache is read-only, and what is in a read-only folder cannot be
    # removed. fwalk follows no links, and fchmod changes the folder it opened.
    for _, _, _, folder in os.fwalk(entry, follow_symlinks=False):
        os.fchmod(folder, stat.S_IMODE(os.fstat(folder).st_mode) | stat.S_IRWXU)
    shutil.rmtree(entry)


def clear(folder, seconds):
    """Returns {prefix: [entries, bytes]} of what was removed, and how many
    could not be."""
    deadline = time.monotonic() + seconds
    cutoff = time.time() - MAX_AGE
    # The folder may be reached through a link (/var on macOS); entries may not.
    folder = os.path.realpath(folder)
    device = os.lstat(folder).st_dev
    removed, failed = {prefix: [0, 0] for prefix in PREFIXES}, 0
    names = os.listdir(folder)
    # So that one too big to look at in time is not in the way of the same others
    # in every job.
    random.shuffle(names)
    for name in names:
        if time.monotonic() > deadline:
            break
        prefix = next((p for p in PREFIXES if name.startswith(p)), None)
        if prefix is None or name.startswith(KEEP):
            continue
        entry = os.path.join(folder, name)
        try:
            size = look(entry, device, cutoff, deadline)
        except (Stays, OSError):
            continue
        try:
            remove(entry)
        except OSError:
            failed += 1
            continue
        removed[prefix][0] += 1
        removed[prefix][1] += size
    return removed, failed


def main():
    if os.environ.get("TCLAUDE_CI_CLEAR_TEMP") != "yes":
        print("  not cleared: this is not CI's own runner")
        return
    begun = time.monotonic()
    try:
        removed, failed = clear(sys.argv[1], float(sys.argv[2]))
    except Exception:
        # Not the error itself: it could hold a name from the folder.
        print("  could not be cleared")
        return
    for prefix, (count, size) in removed.items():
        print(f"  {prefix}*: removed {count}, {size // 1048576} MB")
    print(f"  took {time.monotonic() - begun:.1f} s")
    if failed:
        print(f"  could not be removed: {failed}")


if __name__ == "__main__":
    main()
