// Package gitallow holds which hooks, filters and other programs of a repository the operator allowed.
// Who runs git hands in what the repository names, and runs only what comes back as allowed.
package gitallow

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Kind says what sort of program it is.
type Kind string

const (
	Hook       Kind = "hook"
	Filter     Kind = "filter"
	SSHCommand Kind = "ssh_command"
	LFS        Kind = "lfs"
)

const (
	// MaxContent is the most that can be shown, and so allowed, of a program and of its file.
	MaxContent = 64 << 10
	// maxPrograms bounds one call. A repository that names more gets none.
	maxPrograms = 200
	// maxLabel bounds names and paths.
	maxLabel = 4 << 10
)

// Program is what a repository names to be run, as it was found.
type Program struct {
	Repo        string // the common git folder, absolute, symlinks resolved: all worktrees are one
	Kind        Kind
	Name        string // "post-checkout", "filter.x.smudge", "core.sshCommand"
	Origin      string // where it was found, for the eye: ".git/config"
	Content     []byte // the hook's bytes, or the command line exactly as configured
	File        string // the file in the repository that the command runs, or ""
	FileContent []byte // and its bytes
	TooLong     bool   // Content or FileContent is only the beginning
	// NameInCommand: the command line puts a file's name where it can become a part
	// of a command, so it's never run and nobody is asked. See NameInCommandText.
	NameInCommand bool
}

// NameInCommandText says why, and what to do.
const NameInCommandText = "It puts the file's name into a command. Put it into a script and give that %f as an argument."

// Note is one program that was left out, without its content.
type Note struct {
	ID      string `json:"id,omitempty"` // missing when too many wait
	Repo    string `json:"repo"`
	Kind    Kind   `json:"kind"`
	Name    string `json:"name"`
	Changed bool   `json:"changed,omitempty"`  // other content of it is allowed
	TooLong bool   `json:"too_long,omitempty"` // can't be allowed
	Binary  bool   `json:"binary,omitempty"`   // not text, and so can't be allowed either
	// NameInCommand is Program's. Such a one can't be allowed, and has no ID.
	NameInCommand bool `json:"name_in_command,omitempty"`
}

// Fingerprint covers all that the operator is shown and that is run.
func (p Program) Fingerprint() string {
	h := sha256.New()
	for _, part := range [][]byte{
		[]byte("git-program-1"), []byte(p.Repo), []byte(p.Kind), []byte(p.Name), p.Content, []byte(p.File), p.FileContent,
	} {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(part)))
		h.Write(size[:])
		h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// isText is whether all of it can be shown as what it is.
func isText(parts ...string) bool {
	for _, s := range parts {
		if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
			return false
		}
	}
	return true
}

// Check says for each program whether exactly this content is allowed, and writes down the others as
// waiting for the operator. ok[i] belongs to programs[i]. With an error none is allowed.
func Check(programs []Program) (ok []bool, leftOut []Note, err error) {
	ok = make([]bool, len(programs))
	if len(programs) > maxPrograms {
		return ok, nil, fmt.Errorf("the repository names %d programs, more than %d", len(programs), maxPrograms)
	}
	var rows []db.GitProgram
	var asked []int // rows[k] is programs[asked[k]]
	for i, p := range programs {
		if !filepath.IsAbs(p.Repo) || p.Kind == "" || p.Name == "" {
			return ok, nil, fmt.Errorf("a program needs its repository's absolute git folder, a kind and a name (%q, %q, %q)", p.Repo, p.Kind, p.Name)
		}
		if len(p.Content) > MaxContent || len(p.FileContent) > MaxContent || len(p.Name) > maxLabel || len(p.File) > maxLabel {
			p.TooLong = true
		}
		p.Name, p.File, p.Origin = p.Name[:min(len(p.Name), maxLabel)], p.File[:min(len(p.File), maxLabel)], p.Origin[:min(len(p.Origin), maxLabel)]
		p.Content, p.FileContent = p.Content[:min(len(p.Content), MaxContent)], p.FileContent[:min(len(p.FileContent), MaxContent)]
		if p.NameInCommand {
			leftOut = append(leftOut, Note{Repo: p.Repo, Kind: p.Kind, Name: p.Name, NameInCommand: true})
			continue
		}
		refused := ""
		if p.TooLong {
			refused = db.GitProgramTooLong
		} else if !isText(p.Repo, p.Name, string(p.Content), p.File, string(p.FileContent)) {
			refused = db.GitProgramBinary
		}
		// Its own fingerprint, so that a refusal never sticks to a whole program that begins the same.
		fingerprint := p.Fingerprint()
		if refused != "" {
			fingerprint = refused + ":" + fingerprint
		}
		asked = append(asked, i)
		rows = append(rows, db.GitProgram{Repo: p.Repo, Kind: string(p.Kind), Name: p.Name, Fingerprint: fingerprint, Origin: strings.ToValidUTF8(p.Origin, "\uFFFD"),
			Content: p.Content, File: p.File, FileContent: p.FileContent, Refused: refused})
	}
	checks, err := db.CheckGitPrograms(rows, time.Now())
	if err != nil {
		return ok, nil, err
	}
	for k, c := range checks {
		i, row := asked[k], rows[k]
		if ok[i] = c.Allowed && row.Refused == ""; ok[i] {
			continue
		}
		note := Note{Repo: row.Repo, Kind: programs[i].Kind, Name: row.Name, Changed: c.Changed,
			TooLong: row.Refused == db.GitProgramTooLong, Binary: row.Refused == db.GitProgramBinary}
		if c.ID != 0 {
			note.ID = strconv.FormatInt(c.ID, 10)
		}
		leftOut = append(leftOut, note)
	}
	return ok, leftOut, nil
}

// WithoutAsking is the operator's switch: run whatever repositories name, and ask nothing. Ask it before
// Check, and with it on leave git as it is. With an error it counts as off.
func WithoutAsking() (bool, error) { return db.GitProgramsWithoutAsking() }
