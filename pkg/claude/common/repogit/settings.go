package repogit

import (
	"context"
	"errors"
	"strings"
)

// Setting is one entry of git's configuration.
type Setting struct {
	Key    string // as git normalizes it: only a middle part keeps its case
	Value  string
	Origin string // "file:.git/config"
	// Theirs: it's from the repository's own configuration, or a file that this
	// one includes, and so written by whoever can write there. The others are the
	// user's and the system's.
	Theirs bool
	// PerWorktree: it's from the main work tree's own file.
	PerWorktree bool
}

// Settings are all that hold in the repository, in git's order: of several
// values of a key that has only one, the last counts.
func (r Repository) Settings(ctx context.Context) ([]Setting, error) {
	out, err := r.ask(ctx, "config", "--show-scope", "--show-origin", "--list", "-z")
	if err != nil {
		return nil, err
	}
	return parseSettings(out)
}

func parseSettings(out string) ([]Setting, error) {
	if out == "" {
		return nil, nil
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields)%3 != 0 {
		return nil, errors.New("git config answered in a form that is not known")
	}
	var list []Setting
	for i := 0; i < len(fields); i += 3 {
		s := Setting{Origin: fields[i+1]}
		var given bool
		if s.Key, s.Value, given = strings.Cut(fields[i+2], "\n"); !given {
			s.Value = "true" // a key alone
		}
		switch fields[i] {
		case "system", "global":
		case "local", "worktree":
			s.Theirs, s.PerWorktree = true, fields[i] == "worktree"
		case "command": // our own pins
			continue
		case "unknown":
			// Apple's git has a file of its own, before every other. A repository's
			// come after the system's and the user's.
			if i > 0 && fields[i-3] != "unknown" {
				return nil, errors.New("git config names no scope for " + s.Key)
			}
		default:
			return nil, errors.New("git config names a scope that is not known: " + fields[i])
		}
		list = append(list, s)
	}
	return list, nil
}

// Ask asks git a local question about the repository; see Pins for what a
// question may not be.
func (r Repository) Ask(ctx context.Context, args ...string) (string, error) {
	return r.ask(ctx, args...)
}

// AskWith is Ask with an input.
func (r Repository) AskWith(ctx context.Context, input string, args ...string) (string, error) {
	return localIn(ctx, r.Common, r.env(), input, args...)
}
