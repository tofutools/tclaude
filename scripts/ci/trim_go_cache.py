"""Remove the entries of a Go build cache that no build has used for some hours.

Usage: trim_go_cache.py <cache> <hours>

This is what Go's own trimming does (cmd/go/internal/cache, DiskCache.Trim),
only sooner than its 5 days. Go sets an entry's file time when a build uses it,
unless that was done within the last hour; the extra hour below allows for that.

Another build may be using the cache at this moment, so each entry's time is
read right before that entry is removed, as Go does. macOS's find reads the
times of a whole folder first, and could remove what a build took meanwhile.
"""
import os
import shutil
import stat
import sys
import time


def trim(cache, hours):
    cutoff = time.time() - (hours + 1) * 3600
    for number in range(256):
        folder = os.path.join(cache, f"{number:02x}")
        try:
            names = os.listdir(folder)
        except (FileNotFoundError, NotADirectoryError):
            continue
        for name in names:
            # Only cache entries: <hash>-a and <hash>-d.
            if not name.endswith(("-a", "-d")):
                continue
            entry = os.path.join(folder, name)
            try:
                info = os.lstat(entry)
                if info.st_mtime >= cutoff:
                    continue
                if stat.S_ISDIR(info.st_mode):  # a cached program
                    shutil.rmtree(entry, ignore_errors=True)
                else:
                    os.unlink(entry)
            except OSError:
                pass  # gone already, or not ours to remove


if __name__ == "__main__":
    trim(sys.argv[1], float(sys.argv[2]))
