package gitwork

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// Git puts a file's name into a filter's line where that says %f, quoted for a
// place without quotes. In a place with quotes the name of a file can be a command
// then. So git gets a script of ours instead of the line, with the name as an
// argument, and the script runs the line:
//
//   - A line of plain words gets any name, in a variable that is one of its words.
//   - In any other line what becomes of a variable isn't certain: a shell within the
//     line can read it as its command. There a name goes in only when no shell
//     reads anything into it, wherever it stands; with another the filter fails.
//
// Names that begin with "-" are given as ./-… .

// runsWords is a plain word by which others may be read as a command.
var runsWords = regexp.MustCompile(`(?:^|[ \t])(?:eval|-\w*c)(?:[ \t]|$)`)

const nameVariable = `"${TCLAUDE_FILE}"`

// certainNames are the characters that mean themselves to a shell everywhere,
// written out as a range depends on the language.
const certainNames = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_./,+=@:-"

// ran is a filter that git was given, and where its script says that it failed,
// and why.
type ran struct {
	name, exit, said string
	users            bool
}

// filterCommand is what git gets for a filter. One that nobody was asked about,
// of the user's or Git LFS's, runs in an empty folder: in the new worktree a name
// in its line could be a file of the repository's. It knows from git where the
// repository is.
func (l *looked) filterCommand(own *repogit.Own, programs *copies, f filter) (string, error) {
	marks := filepath.Join(own.Dir, "filters") // where a confined filter can write
	if err := os.MkdirAll(marks, 0o700); err != nil {
		return "", err
	}
	mark := filepath.Join(marks, strconv.Itoa(len(l.ran)))
	r := ran{name: f.program.Name, exit: mark + ".exit", said: mark + ".said", users: !f.theirs || f.lfs}
	l.ran = append(l.ran, r)

	script := "#!/bin/sh\n(\nTCLAUDE_FILE=$1\ncase $TCLAUDE_FILE in -*) TCLAUDE_FILE=./$TCLAUDE_FILE ;; esac\nexport TCLAUDE_FILE\n"
	if r.users {
		empty := filepath.Join(filepath.Dir(own.Dir), "empty") // where it can't
		if err := os.MkdirAll(empty, 0o500); err != nil {
			return "", err
		}
		script += "cd " + shellQuoted(empty) + " || exit 1\nunset OLDPWD\n"
	}
	line, check, err := programs.filterLine(f)
	if err != nil {
		return "", err
	}
	if check {
		script += "case $TCLAUDE_FILE in *[!" + certainNames + "]*)\n" +
			"echo 'This line gets no file whose name has unusual characters. In a line of plain words, such as: program %f, any name works.' >&2\nexit 1 ;; esac\n"
	}
	script += "/bin/sh -c " + line + "\n) 2>>" + shellQuoted(r.said) + "\ncode=$?\n" +
		"[ $code = 0 ] || echo $code >" + shellQuoted(r.exit) + "\nexit $code\n"
	name, err := programs.add([]byte(script))
	if err != nil {
		return "", err
	}
	if f.process {
		return "/bin/sh " + shellQuoted(name), nil
	}
	return "/bin/sh " + strings.ReplaceAll(shellQuoted(name), "%", "%%") + " %f", nil
}

// filterLine is the filter's line as a word of our script. check: the name goes
// into the line itself, and so has to be one that means nothing to a shell.
func (c *copies) filterLine(f filter) (word string, check bool, err error) {
	line := string(f.program.Content)
	if f.process && f.program.File == "" { // git puts no name into it
		return shellQuoted(line), false, nil
	}
	if simpleLine.MatchString(quotedName.Replace(line)) && !runsWords.MatchString(line) {
		if !f.process {
			line = strings.NewReplacer("%%", "%", `"%f"`, nameVariable, `'%f'`, nameVariable, "%f", nameVariable).Replace(line)
		}
		line, err = c.withCopy(line, f.program)
		return shellQuoted(line), false, err
	}
	if f.program.File != "" {
		if line, err = c.withCopy(line, f.program); err != nil {
			return "", false, err
		}
	}
	if f.process {
		return shellQuoted(line), false, nil
	}
	var text strings.Builder
	for {
		before, after, found := strings.Cut(line, "%")
		text.WriteString(before)
		if !found {
			break
		}
		switch {
		case strings.HasPrefix(after, "%"):
			text.WriteString("%")
			after = after[1:]
		case strings.HasPrefix(after, "f"):
			word += shellQuoted(text.String()) + `"$TCLAUDE_FILE"`
			text.Reset()
			after, check = after[1:], true
		default:
			text.WriteString("%")
		}
		line = after
	}
	return word + shellQuoted(text.String()), check, nil
}

// failedFilters are those that failed for some file, which is as stored then.
func (l *looked) failedFilters() (failed []ProgramFailed) {
	for _, r := range l.ran {
		exit, ok := readOurs(r.exit)
		if !ok {
			continue
		}
		f := ProgramFailed{Kind: gitallow.Filter, Name: r.name, ExitCode: -1}
		if code, err := strconv.Atoi(strings.TrimSpace(exit)); err == nil {
			f.ExitCode = code
		}
		if r.users {
			f.Output = "This filter runs in an empty folder, not in the worktree.\n"
		}
		said, _ := readOurs(r.said)
		f.Output += said
		failed = append(failed, f)
	}
	return failed
}

// readOurs reads the end of a file in a folder where filters write, which could
// be a link or a pipe by now.
func readOurs(name string) (string, bool) {
	file, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	const limit = 16 << 10
	if info.Size() > limit {
		if _, err := file.Seek(-limit, io.SeekEnd); err != nil {
			return "", false
		}
	}
	text, err := io.ReadAll(io.LimitReader(file, limit))
	return string(text), err == nil
}
