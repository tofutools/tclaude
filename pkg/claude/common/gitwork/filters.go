package gitwork

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// Git puts a file's name into a filter's line where that says %f, quoted for a
// place without quotes. In a place with quotes the name can become a command, and
// inside the program of a sed or a perl anywhere. So a name goes only where it's an
// argument of its own, in a line of plain words: tool %f, tool "%f", tool --name=%f.
// A line that has it elsewhere isn't run. Git gets a script of ours instead of the
// line, with the name as an argument, and the script has it in a variable. A name
// that begins with "-" is given as ./-… .

const nameVariable = `"${TCLAUDE_FILE}"`

var nameArgument = regexp.MustCompile(`^(?:--[A-Za-z][A-Za-z0-9-]*=)?%f$`)

var variableName = regexp.MustCompile(`^[A-Z_]+$`)

// nameInCommand: the line has a file's name somewhere else than as an argument.
func nameInCommand(line string) bool {
	line = quotedName.Replace(strings.ReplaceAll(line, "%%", "\x00")) // git makes a % of it
	if !strings.Contains(line, "%f") {
		return false
	}
	if !simpleLine.MatchString(strings.ReplaceAll(line, "\x00", "%")) {
		return true
	}
	words := strings.Fields(line)
	run := fileWord(words) // what is run itself
	if run < 0 {
		run = 0
		if strings.Contains(words[0], "=") || isInterpreter(words[0]) { // it's a later word, such as sh -c %f
			return true
		}
	}
	return slices.Contains(words, "eval") || strings.Contains(words[run], "%f") ||
		slices.ContainsFunc(words, func(word string) bool { return strings.Contains(word, "%f") && !nameArgument.MatchString(word) })
}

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

	script := "#!/bin/sh\n(\nTCLAUDE_FILE=$1\ncase $TCLAUDE_FILE in -*) TCLAUDE_FILE=./$TCLAUDE_FILE ;; esac\nexport TCLAUDE_FILE\nunset LC_ALL\n"
	for _, entry := range language() {
		name, value, _ := strings.Cut(entry, "=")
		if variableName.MatchString(name) {
			script += name + "=" + shellQuoted(value) + "; export " + name + "\n"
		}
	}
	if r.users {
		empty := filepath.Join(filepath.Dir(own.Dir), "empty") // where it can't
		if err := os.MkdirAll(empty, 0o500); err != nil {
			return "", err
		}
		script += "cd " + shellQuoted(empty) + " || exit 1\nunset OLDPWD\n"
	}
	line := string(f.program.Content)
	if !f.process { // into a process's line git puts no name
		line = strings.NewReplacer("%%", "%", `"%f"`, nameVariable, `'%f'`, nameVariable, "%f", nameVariable).Replace(line)
	}
	line, err := programs.withCopy(line, f.program)
	if err != nil {
		return "", err
	}
	script += "/bin/sh -c " + shellQuoted(line) + "\n) 2>>" + shellQuoted(r.said) + "\ncode=$?\n" +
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
	return append(failed, l.notRun...)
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
