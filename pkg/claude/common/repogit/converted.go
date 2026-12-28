package repogit

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
)

// convertedChanged compares files whose content isn't the one stored, as git
// would store it: with the line ends it converts, or as the note that Git LFS
// keeps in its place. Both are done here; no filter is asked.
func convertedChanged(ctx context.Context, root *os.Root, top string, files []indexFile, left *int64) (bool, error) {
	if len(files) == 0 {
		return false, nil
	}
	attributes, err := attributesOf(ctx, top, files)
	if err != nil {
		return false, err
	}
	auto, err := local(ctx, top, "config", "--default=false", "--get", "core.autocrlf")
	if err != nil {
		return false, err
	}
	var kept []indexFile
	for _, file := range files {
		about := attributes[file.path]
		switch {
		case about["filter"] == "lfs":
			kept = append(kept, file)
			continue
		case about["filter"] != "unspecified" && about["filter"] != "unset",
			about["working-tree-encoding"] != "unspecified" && about["working-tree-encoding"] != "unset",
			!convertsLineEnds(about, strings.TrimSpace(auto) == "true"):
			return true, nil
		}
		var length int64
		err := readFile(ctx, root, file.path, left, func(content io.Reader, _ int64) (err error) {
			length, err = io.Copy(io.Discard, &unixLines{in: bufio.NewReader(content)})
			return err
		})
		if err != nil {
			return false, err
		}
		var id string
		err = readFile(ctx, root, file.path, left, func(content io.Reader, _ int64) error {
			id = contentID(file.id, length, &unixLines{in: bufio.NewReader(content)})
			return nil
		})
		if err != nil || id != file.id {
			return err == nil, err
		}
	}
	return keptByLFSChanged(ctx, root, top, kept, left)
}

func convertsLineEnds(about map[string]string, auto bool) bool {
	text, eol := about["text"], about["eol"]
	if text == "unset" {
		return false
	}
	return eol == "crlf" || (eol == "unspecified" && auto)
}

func attributesOf(ctx context.Context, top string, files []indexFile) (map[string]map[string]string, error) {
	var paths strings.Builder
	for _, file := range files {
		paths.WriteString(file.path + "\x00")
	}
	out, err := localWith(ctx, top, paths.String(), "check-attr", "--stdin", "-z", "filter", "text", "eol", "working-tree-encoding")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields) != len(files)*4*3 {
		return nil, errors.New("git check-attr answered in a form that is not known")
	}
	about := map[string]map[string]string{}
	for i := 0; i < len(fields); i += 3 {
		if about[fields[i]] == nil {
			about[fields[i]] = map[string]string{}
		}
		about[fields[i]][fields[i+1]] = fields[i+2]
	}
	return about, nil
}

// maxNote is more than any note of Git LFS has.
const maxNote = 1024

func keptByLFSChanged(ctx context.Context, root *os.Root, top string, files []indexFile, left *int64) (bool, error) {
	if len(files) == 0 {
		return false, nil
	}
	var ids strings.Builder
	for _, file := range files {
		ids.WriteString(file.id + "\n")
	}
	sizes, err := localWith(ctx, top, ids.String(), "cat-file", "--batch-check=%(objecttype) %(objectsize)")
	if err != nil {
		return false, err
	}
	lines := strings.Split(strings.TrimSuffix(sizes, "\n"), "\n")
	if len(lines) != len(files) {
		return false, errors.New("git cat-file answered in a form that is not known")
	}
	for _, line := range lines {
		size, ok := strings.CutPrefix(line, "blob ")
		n, err := strconv.Atoi(size)
		if !ok || err != nil {
			return false, errors.New("git cat-file can't tell a file's size")
		}
		if n > maxNote {
			return true, nil // stored before LFS was to keep it
		}
	}
	notes, err := localWith(ctx, top, ids.String(), "cat-file", "--batch")
	if err != nil {
		return false, err
	}
	for i, file := range files {
		n, _ := strconv.Atoi(strings.TrimPrefix(lines[i], "blob "))
		head := file.id + " " + lines[i] + "\n"
		if !strings.HasPrefix(notes, head) || len(notes) < len(head)+n+1 {
			return false, errors.New("git cat-file answered in a form that is not known")
		}
		note := notes[len(head) : len(head)+n]
		notes = notes[len(head)+n+1:]
		sum := sha256.New()
		var size int64
		if err := readFile(ctx, root, file.path, left, func(content io.Reader, _ int64) (err error) {
			size, err = io.Copy(sum, content)
			return err
		}); err != nil {
			return false, err
		}
		if note != "version https://git-lfs.github.com/spec/v1\noid sha256:"+hex.EncodeToString(sum.Sum(nil))+
			"\nsize "+strconv.FormatInt(size, 10)+"\n" {
			return true, nil
		}
	}
	return false, nil
}

// unixLines reads with "\r\n" as "\n".
type unixLines struct{ in *bufio.Reader }

func (r *unixLines) Read(p []byte) (int, error) {
	for n := range p {
		b, err := r.in.ReadByte()
		if err != nil {
			return n, err
		}
		if b == '\r' {
			if next, err := r.in.Peek(1); err == nil && next[0] == '\n' {
				b, _ = r.in.ReadByte()
			}
		}
		p[n] = b
	}
	return len(p), nil
}
