package repogit

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// LFSPointer is a file that Git LFS keeps elsewhere: the repository has only
// its fingerprint and size.
type LFSPointer struct {
	OID  string // sha256, in hex
	Size int64
	Path string // one of the paths that it has
}

// Past these, the rest isn't looked at.
const (
	maxLFSCommits    = 5000
	maxLFSBlobs      = 50000
	maxLFSPointers   = 1000
	maxLFSPointerLen = 1024 // what Git LFS itself reads as one
)

// NewLFSPointers finds the LFS files that commit, a full id, brings to remote:
// those of its commits that no ref of the remote has here. complete is false
// when there may be more.
//
// It is a help for an honest push, no guard: those refs are the repository's,
// and whoever writes in it can write them.
func NewLFSPointers(ctx context.Context, dir, commit, remote string) (list []LFSPointer, complete bool, err error) {
	// What is pushed are the objects themselves, not what refs/replace shows for them.
	ask := func(input string, args ...string) (string, error) {
		return localWith(ctx, dir, input, append([]string{"--no-replace-objects"}, args...)...)
	}
	count, err := ask("", "rev-list", "--count", fmt.Sprintf("--max-count=%d", maxLFSCommits+1), commit, "--not", "--remotes="+remote, "--")
	if err != nil {
		return nil, false, err
	}
	if n, err := strconv.Atoi(strings.TrimSpace(count)); err != nil || n > maxLFSCommits {
		return nil, false, err
	}
	// What a partial clone lacks came from the remote, and so is no news to it.
	objects, err := ask("", "rev-list", "--objects", "--missing=allow-any",
		fmt.Sprintf("--filter=combine:object:type=blob+blob:limit=%d", maxLFSPointerLen+1), commit, "--not", "--remotes="+remote, "--")
	if err != nil {
		return nil, false, err
	}
	paths, ids := map[string]string{}, []string{}
	complete = true
	for line := range strings.Lines(objects) {
		// A commit has no path, and neither has a blob that was named itself.
		id, path, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if !ok || path == "" || paths[id] != "" {
			continue
		}
		if len(ids) == maxLFSBlobs {
			complete = false
			break
		}
		paths[id] = path
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, complete, nil
	}
	contents, err := ask(strings.Join(ids, "\n")+"\n", "cat-file", "--batch")
	if err != nil {
		return nil, false, err
	}
	seen := map[string]bool{}
	for rest := contents; rest != ""; {
		head, after, _ := strings.Cut(rest, "\n")
		fields := strings.Fields(head)
		if len(fields) == 2 && fields[1] == "missing" {
			rest = after
			continue
		}
		size := -1
		if len(fields) == 3 {
			size, _ = strconv.Atoi(fields[2])
		}
		if size < 0 || size+1 > len(after) {
			return nil, false, fmt.Errorf("git cat-file: an answer that can't be read: %.80q", head)
		}
		pointer, ok := parseLFSPointer([]byte(after[:size]))
		rest = after[size+1:]
		if !ok || seen[pointer.OID] {
			continue
		}
		if len(list) == maxLFSPointers {
			return list, false, nil
		}
		seen[pointer.OID] = true
		pointer.Path = paths[fields[0]]
		list = append(list, pointer)
	}
	return list, complete, nil
}

// LFSElsewhere is whether the repository keeps its LFS files in a place of its
// own, an address or a transfer program, by its configuration or commit's
// .lfsconfig. Then the remote's server needn't have them. Which place isn't
// given out.
func LFSElsewhere(ctx context.Context, dir, commit string) (bool, error) {
	const names = `^(lfs|remote\..*)\.(lfs)?(push)?url$|^lfs\.(.*\.)?standalonetransferagent$`
	found := func(args ...string) (bool, error) {
		out, err := local(ctx, dir, append([]string{"config"}, args...)...)
		if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.ExitCode() == 1 {
			return false, nil // no such key
		}
		for key := range strings.Lines(out) {
			key = strings.TrimSpace(key)
			if strings.HasPrefix(key, "lfs.") || strings.HasSuffix(key, ".lfsurl") || strings.HasSuffix(key, ".lfspushurl") {
				return true, err
			}
		}
		return false, err
	}
	if yes, err := found("--name-only", "--get-regexp", names); yes || err != nil {
		return yes, err
	}
	there, err := local(ctx, dir, "ls-tree", "--full-tree", "--name-only", commit, "--", ".lfsconfig")
	if err != nil || there == "" {
		return false, err
	}
	return found("--blob", commit+":.lfsconfig", "--name-only", "--get-regexp", names)
}

// parseLFSPointer goes by the form alone, as servers do.
func parseLFSPointer(content []byte) (LFSPointer, bool) {
	if len(content) > maxLFSPointerLen || !bytes.HasPrefix(content, []byte("version https://git-lfs.github.com/spec/v1\n")) {
		return LFSPointer{}, false
	}
	p := LFSPointer{Size: -1}
	for line := range strings.Lines(string(content)) {
		key, value, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		switch key {
		case "oid":
			p.OID, _ = strings.CutPrefix(value, "sha256:")
		case "size":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				p.Size = n
			}
		}
	}
	sum, err := hex.DecodeString(p.OID)
	return p, err == nil && len(sum) == 32 && p.OID == strings.ToLower(p.OID) && p.Size >= 0
}
