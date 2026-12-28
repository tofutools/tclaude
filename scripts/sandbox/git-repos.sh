#!/usr/bin/env bash
# Repositories with hooks, filters and Git LFS files, for looking at what the
# dashboard and the CLI say about them in the sandbox (ui.sh).
#
#   scripts/sandbox/git-repos.sh make [DIR]    make them all, each with a remote beside it;
#                                              DIR is the running sandbox's ~/repos by default
#   scripts/sandbox/git-repos.sh ahead [DIR]   one more commit on every remote, for a pull or a sync
#   scripts/sandbox/git-repos.sh change [DIR]  other content for the hook of `changed`, and for the
#                                              file that the filter of `script` runs
#   scripts/sandbox/git-repos.sh ran [DIR]     what has run so far, and in which folder
#
# plain    nothing of its own              hooks    post-checkout and post-merge
# filter   a filter for *.txt              script   a filter that runs a file of the repository
# lfs      Git LFS as it installs itself   all      hooks, a filter and Git LFS together
# changed  a hook, for `change`            fails    a post-checkout that prints and ends with 3
# toolong  a hook too long to be shown     binary   a hook that isn't text
set -euo pipefail

usage() { sed -n '2,/^set -euo/p' "${BASH_SOURCE[0]}" | sed '$d; s/^# \{0,1\}//' >&2; exit 2; }
die() { echo "git-repos.sh: $*" >&2; exit 1; }

state="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)/sandbox-out/ui"
cmd="${1:-}"
[[ -n "$cmd" && $# -le 2 ]] || usage
dir="${2:-}"
if [[ -z "$dir" ]]; then
  [[ -f "$state/work" ]] || die "no sandbox is up (ui.sh up), and no folder given"
  dir="$(cat "$state/work")/home/repos"
fi

# Only these settings count here, none of the user's own.
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0
export GIT_AUTHOR_NAME=Ada GIT_AUTHOR_EMAIL=ada@example.invalid
export GIT_COMMITTER_NAME=Ada GIT_COMMITTER_EMAIL=ada@example.invalid
names=(plain hooks filter script lfs all changed fails toolong binary)

# hook REPO EVENT [LINE]: a hook that notes where it ran, then does LINE.
hook() {
  printf '#!/bin/sh\necho "%s %s in $PWD" >> "%s/ran.log"\n%s\n' "$1" "$2" "$dir" "${3:-echo $2 is done}" > "$dir/$1/.git/hooks/$2"
  chmod +x "$dir/$1/.git/hooks/$2"
}

# filter REPO: *.txt is in capitals in a worktree, and small in the repository.
filter() {
  git -C "$dir/$1" config filter.capitals.smudge 'tr a-z A-Z'
  git -C "$dir/$1" config filter.capitals.clean 'tr A-Z a-z'
  echo '*.txt filter=capitals' >> "$dir/$1/.gitattributes"
}

lfs() {
  git -C "$dir/$1" lfs install --local > /dev/null
  git -C "$dir/$1" lfs track '*.bin' > /dev/null
  head -c 20000 /dev/zero | tr '\0' "${1:0:1}" > "$dir/$1/picture.bin"
}

make_all() {
  [[ ! -e "$dir" ]] || die "$dir is there already"
  command -v git-lfs > /dev/null || die "git-lfs is needed"
  mkdir -p "$dir/remotes"
  dir="$(cd "$dir" && pwd -P)"
  : > "$dir/ran.log"
  local r
  for r in "${names[@]}"; do
    git init -q -b main "$dir/$r"
    git init -q -b main --bare "$dir/remotes/$r.git"
    git -C "$dir/$r" remote add origin "$dir/remotes/$r.git"
    echo "some words of $r" > "$dir/$r/words.txt"
    case "$r" in
      filter) filter "$r" ;;
      script)
        mkdir "$dir/$r/tools"
        printf '#!/bin/sh\ntr a-z A-Z\n' > "$dir/$r/tools/capitals.sh"
        chmod +x "$dir/$r/tools/capitals.sh"
        filter "$r"
        git -C "$dir/$r" config filter.capitals.smudge 'sh tools/capitals.sh'
        ;;
      lfs) lfs "$r" ;;
      all) filter "$r"; lfs "$r" ;;
    esac
    git -C "$dir/$r" add .
    git -C "$dir/$r" commit -q -m "Start $r"
    git -C "$dir/$r" push -q -u origin main 2> /dev/null
  done
  # Last, so that they haven't run yet. Git LFS has its own in the same place.
  hook hooks post-checkout
  hook hooks post-merge
  hook changed post-checkout
  hook fails post-checkout 'echo "only for the operator"; echo "no room left" >&2; exit 3'
  git -C "$dir/all" config hook.greet.event post-checkout
  git -C "$dir/all" config hook.greet.command "echo all hook.greet in \$PWD >> '$dir/ran.log'"
  hook toolong post-checkout "# $(head -c 70000 /dev/zero | tr '\0' x)"
  hook binary post-checkout
  printf '\xff\xfe\x01' >> "$dir/binary/.git/hooks/post-checkout"
}

ahead() {
  local r tmp
  tmp="$(mktemp -d "$dir/ahead.XXXXXX")"
  for r in "${names[@]}"; do
    GIT_LFS_SKIP_SMUDGE=1 git clone -q "$dir/remotes/$r.git" "$tmp/$r"
    echo "one more line" >> "$tmp/$r/words.txt"
    git -C "$tmp/$r" commit -q -am "One more line"
    git -C "$tmp/$r" push -q origin main
  done
  rm -rf "$tmp"
}

[[ "$cmd" == make || -d "$dir/remotes" ]] || die "nothing at $dir (git-repos.sh make)"
case "$cmd" in
  make) make_all; echo "$dir" ;;
  ahead) ahead ;;
  change)
    hook changed post-checkout 'echo other content'
    echo '# other content' >> "$dir/script/tools/capitals.sh"
    ;;
  ran) cat "$dir/ran.log" ;;
  *) usage ;;
esac
