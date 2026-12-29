package repogit

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// converted compares files whose content isn't the one stored, as git
// would store it: with the line ends it converts, or as the note that Git LFS
// keeps in its place. Both are done here; no filter is asked.
func (c *changed) converted(ctx context.Context, root *os.Root, top, prefix string, files []indexFile, left *int64) error {
	if len(files) == 0 {
		return nil
	}
	attributes, err := attributesOf(ctx, top, files)
	if err != nil {
		return err
	}
	auto, err := local(ctx, top, "config", "--default=false", "--get", "core.autocrlf")
	if err != nil {
		return err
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
			if c.add(prefix + file.path) {
				return nil
			}
			continue
		}
		// Where the file only might be text, git looks at it and leaves alone
		// what doesn't seem to be. Here anything odd counts as changed.
		forced := about["text"] == "set" || (about["text"] == "unspecified" && about["eol"] == "crlf")
		var length int64
		odd := false
		err := readFile(ctx, root, file.path, left, func(content io.Reader, _ int64) (err error) {
			lines := &unixLines{in: bufio.NewReader(content)}
			length, err = io.Copy(io.Discard, lines)
			odd = lines.odd
			return err
		})
		if err != nil {
			return err
		}
		if odd && !forced {
			if c.add(prefix + file.path) {
				return nil
			}
			continue
		}
		var id string
		err = readFile(ctx, root, file.path, left, func(content io.Reader, _ int64) error {
			id = contentID(file.id, length, &unixLines{in: bufio.NewReader(content)})
			return nil
		})
		if err != nil || id != file.id && c.add(prefix+file.path) {
			return err
		}
	}
	return c.keptByLFS(ctx, root, top, prefix, kept, left)
}

func convertsLineEnds(about map[string]string, auto bool) bool {
	text, eol := about["text"], about["eol"]
	if text == "unset" || about["crlf"] != "unspecified" { // crlf: the older name for text
		return false
	}
	return eol == "crlf" || (eol == "unspecified" && auto)
}

func attributesOf(ctx context.Context, top string, files []indexFile) (map[string]map[string]string, error) {
	if err := attributesReadable(ctx, top); err != nil {
		return nil, err
	}
	var paths strings.Builder
	for _, file := range files {
		paths.WriteString(file.path + "\x00")
	}
	out, err := localWith(ctx, top, paths.String(), "check-attr", "--stdin", "-z", "filter", "text", "eol", "crlf", "working-tree-encoding")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields) != len(files)*5*3 {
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

const maxAttributes = 4 << 20

// attributesReadable: git reads a line of these files whole, however long, and
// they can be a link to something without an end.
func attributesReadable(ctx context.Context, top string) error {
	own, err := gitPath(ctx, top, "info/attributes")
	if err != nil {
		return err
	}
	named, err := local(ctx, top, "config", "--type=path", "--default=", "--get", "core.attributesFile")
	if err != nil {
		return err
	}
	for _, path := range []string{own, strings.TrimSuffix(named, "\n")} {
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(top, path)
		}
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxAttributes {
			return errors.Join(errors.New("the attributes are in no ordinary file"), err)
		}
	}
	return nil
}

// maxNote is more than any note of Git LFS has.
const maxNote = 1024

func (c *changed) keptByLFS(ctx context.Context, root *os.Root, top, prefix string, files []indexFile, left *int64) error {
	if len(files) == 0 {
		return nil
	}
	var ids strings.Builder
	for _, file := range files {
		ids.WriteString(file.id + "\n")
	}
	sizes, err := localWith(ctx, top, ids.String(), "cat-file", "--batch-check=%(objecttype) %(objectsize)")
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(sizes, "\n"), "\n")
	if len(lines) != len(files) {
		return errors.New("git cat-file answered in a form that is not known")
	}
	var notes []indexFile // of the others the whole content is stored, from before LFS was to keep it
	var sized []string
	ids.Reset()
	for i, line := range lines {
		size, ok := strings.CutPrefix(line, "blob ")
		n, err := strconv.Atoi(size)
		if !ok || err != nil {
			return errors.New("git cat-file can't tell a file's size")
		}
		if n > maxNote {
			if c.add(prefix + files[i].path) {
				return nil
			}
			continue
		}
		notes, sized = append(notes, files[i]), append(sized, line)
		ids.WriteString(files[i].id + "\n")
	}
	if len(notes) == 0 {
		return nil
	}
	answer, err := localWith(ctx, top, ids.String(), "cat-file", "--batch")
	if err != nil {
		return err
	}
	for i, file := range notes {
		n, _ := strconv.Atoi(strings.TrimPrefix(sized[i], "blob "))
		head := file.id + " " + sized[i] + "\n"
		if !strings.HasPrefix(answer, head) || len(answer) < len(head)+n+1 {
			return errors.New("git cat-file answered in a form that is not known")
		}
		note := answer[len(head) : len(head)+n]
		answer = answer[len(head)+n+1:]
		sum := sha256.New()
		var size int64
		if err := readFile(ctx, root, file.path, left, func(content io.Reader, _ int64) (err error) {
			size, err = io.Copy(sum, content)
			return err
		}); err != nil {
			return err
		}
		if note != "version https://git-lfs.github.com/spec/v1\noid sha256:"+hex.EncodeToString(sum.Sum(nil))+
			"\nsize "+strconv.FormatInt(size, 10)+"\n" && c.add(prefix+file.path) {
			return nil
		}
	}
	return nil
}

// unixLines reads with "\r\n" as "\n". odd: there was something else that text
// seldom has, such as a NUL or a "\r" alone.
type unixLines struct {
	in  *bufio.Reader
	odd bool
}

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
		r.odd = r.odd || b == 0x7f || (b < ' ' && b != '\n' && b != '\t')
		p[n] = b
	}
	return len(p), nil
}
