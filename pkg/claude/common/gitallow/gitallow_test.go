package gitallow_test

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
)

func setup(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	db.ResetForTest()
}

func hook(repo, name, content string) gitallow.Program {
	return gitallow.Program{Repo: repo, Kind: gitallow.Hook, Name: name, Origin: ".git/hooks/" + name, Content: []byte(content)}
}

func check(t *testing.T, programs ...gitallow.Program) ([]bool, []gitallow.Note) {
	t.Helper()
	ok, notes, err := gitallow.Check(programs)
	require.NoError(t, err)
	return ok, notes
}

// allow allows what a note names, as the operator who was shown it.
func allow(t *testing.T, n gitallow.Note) *db.GitProgram {
	t.Helper()
	id, err := strconv.ParseInt(n.ID, 10, 64)
	require.NoError(t, err)
	p, _, err := db.GetGitProgram(id)
	require.NoError(t, err)
	require.NotNil(t, p)
	p, err = db.AllowGitProgram(id, p.Fingerprint, time.Now())
	require.NoError(t, err)
	return p
}

// An approval holds for the repository, the kind, the name and the exact content,
// the file's too. Anything else waits anew.
func TestCheck_AllowsExactlyWhatWasAllowed(t *testing.T) {
	setup(t)
	base := gitallow.Program{Repo: "/r/.git", Kind: gitallow.Filter, Name: "filter.x.smudge", Content: []byte("tools/x %f"),
		File: "tools/x", FileContent: []byte("one")}
	ok, notes := check(t, base)
	require.Equal(t, []bool{false}, ok)
	require.Len(t, notes, 1)
	assert.False(t, notes[0].Changed)
	require.NotNil(t, allow(t, notes[0]))
	ok, notes = check(t, base)
	assert.Equal(t, []bool{true}, ok)
	assert.Empty(t, notes)

	for what, change := range map[string]func(*gitallow.Program){
		"repository": func(p *gitallow.Program) { p.Repo = "/other/.git" },
		"kind":       func(p *gitallow.Program) { p.Kind = gitallow.LFS },
		"name":       func(p *gitallow.Program) { p.Name = "filter.x.clean" },
		"command":    func(p *gitallow.Program) { p.Content = []byte("tools/x  %f") },
		"file":       func(p *gitallow.Program) { p.File = "tools/y" },
		"script":     func(p *gitallow.Program) { p.FileContent = []byte("two") },
		"border":     func(p *gitallow.Program) { p.Content, p.File = []byte("tools/x %"), "ftools/x" },
	} {
		p := base
		change(&p)
		ok, notes = check(t, p, base)
		assert.Equal(t, []bool{false, true}, ok, what)
		require.Len(t, notes, 1, what)
		same := p.Repo == base.Repo && p.Kind == base.Kind && p.Name == base.Name
		assert.Equal(t, same, notes[0].Changed, what)
	}
	// Where it was found is for the eye only.
	moved := base
	moved.Origin = "elsewhere"
	ok, _ = check(t, moved)
	assert.Equal(t, []bool{true}, ok)
}

func TestCheck_AnApprovalTakenBackWaitsAgain(t *testing.T) {
	setup(t)
	_, notes := check(t, hook("/r/.git", "post-checkout", "a"))
	p := allow(t, notes[0])
	gone, err := db.DisallowGitProgram(p.ID)
	require.NoError(t, err)
	require.NotNil(t, gone)
	gone, err = db.DisallowGitProgram(p.ID)
	require.NoError(t, err)
	assert.Nil(t, gone, "only once")
	ok, notes := check(t, hook("/r/.git", "post-checkout", "a"))
	assert.Equal(t, []bool{false}, ok)
	assert.Len(t, notes, 1)
}

// Allowing names what was shown.
func TestAllow_NeedsTheFingerprintThatWasShown(t *testing.T) {
	setup(t)
	_, notes := check(t, hook("/r/.git", "post-checkout", "a"))
	id, err := strconv.ParseInt(notes[0].ID, 10, 64)
	require.NoError(t, err)
	p, err := db.AllowGitProgram(id, hook("/r/.git", "post-checkout", "b").Fingerprint(), time.Now())
	require.NoError(t, err)
	assert.Nil(t, p)
	ok, _ := check(t, hook("/r/.git", "post-checkout", "a"))
	assert.Equal(t, []bool{false}, ok)
}

// What is longer than can be shown can't be allowed, however it is handed in.
func TestCheck_TooLongIsNeverAllowed(t *testing.T) {
	setup(t)
	long := hook("/r/.git", "post-checkout", strings.Repeat("a", gitallow.MaxContent+1))
	ok, notes := check(t, long)
	require.Equal(t, []bool{false}, ok)
	require.True(t, notes[0].TooLong)
	assert.Nil(t, allow(t, notes[0]))

	// Its beginning, found whole, can be allowed though the long one waits.
	cut := hook("/r/.git", "post-checkout", strings.Repeat("a", gitallow.MaxContent))
	_, notes = check(t, cut)
	require.False(t, notes[0].TooLong)
	require.NotNil(t, allow(t, notes[0]))
	ok, _ = check(t, long)
	assert.Equal(t, []bool{false}, ok)

	// Its beginning, allowed as a program of its own, doesn't carry it.
	begins := hook("/r/.git", "post-merge", strings.Repeat("a", gitallow.MaxContent))
	_, notes = check(t, begins)
	require.False(t, notes[0].TooLong)
	require.NotNil(t, allow(t, notes[0]))
	begins.TooLong = true
	ok, notes = check(t, begins)
	assert.Equal(t, []bool{false}, ok)
	assert.True(t, notes[0].TooLong)
	begins.TooLong, begins.Content = false, bytes.Repeat([]byte("a"), gitallow.MaxContent+1)
	ok, _ = check(t, begins)
	assert.Equal(t, []bool{false}, ok)
}

// What isn't text can't be shown, and so not allowed.
func TestCheck_ABinaryIsNeverAllowed(t *testing.T) {
	setup(t)
	name := hook("/r/.git", "post-checkout", "a")
	name.File = "tools/\xff"
	for _, p := range []gitallow.Program{
		hook("/r/.git", "post-checkout", "\x7fELF\x00"), hook("/r/.git", "post-checkout", "echo \xff"), name,
	} {
		ok, notes := check(t, p)
		require.Equal(t, []bool{false}, ok)
		assert.True(t, notes[0].Binary)
		assert.Nil(t, allow(t, notes[0]))
	}
	// Where it was found doesn't matter for that.
	odd := hook("/r/.git", "post-merge", "a")
	odd.Origin = "\xff"
	_, notes := check(t, odd)
	assert.False(t, notes[0].Binary)
	assert.NotNil(t, allow(t, notes[0]))
	// Other languages and Windows line ends are text.
	_, notes = check(t, hook("/r/.git", "post-checkout", "#!/bin/sh\r\necho å 日本\r\n"))
	assert.False(t, notes[0].Binary)
	assert.NotNil(t, allow(t, notes[0]))
}

func TestCheck_ANameInACommandIsNeverAskedAbout(t *testing.T) {
	setup(t)
	allowed := hook("/r/.git", "post-checkout", "x")
	_, notes := check(t, allowed)
	require.NotNil(t, allow(t, notes[0]))
	never := hook("/r/.git", "filter.x.smudge", "sed s/x/%f/")
	never.NameInCommand = true
	ok, notes := check(t, never, allowed, hook("/r/.git", "post-merge", "y"))
	assert.Equal(t, []bool{false, true, false}, ok, "each answer belongs to its own")
	require.Len(t, notes, 2)
	assert.Equal(t, gitallow.Note{Repo: "/r/.git", Kind: never.Kind, Name: "filter.x.smudge", NameInCommand: true}, notes[0])
	assert.Equal(t, "post-merge", notes[1].Name)
	assert.NotEmpty(t, notes[1].ID)
}

// A repository can't fill the list, nor push out what the operator allowed.
func TestCheck_WhatWaitsIsBounded(t *testing.T) {
	setup(t)
	_, notes := check(t, hook("/r/.git", "post-checkout", "allowed"))
	allow(t, notes[0])
	var many []gitallow.Program
	for i := range 50 {
		many = append(many, hook("/r/.git", fmt.Sprintf("hook-%d", i), "x"))
	}
	ok, notes := check(t, many...)
	assert.NotContains(t, ok, true)
	assert.Len(t, notes, 50, "each is said to be left out")
	for i := range 50 {
		check(t, hook("/r/.git", "post-checkout", fmt.Sprint(i)))
	}
	waiting, err := db.ListGitPrograms(false)
	require.NoError(t, err)
	assert.Len(t, waiting, 20)
	for i := range 30 {
		check(t, many[:20]...)
		for j := range many {
			many[j].Repo = fmt.Sprintf("/r%d/.git", i)
		}
	}
	waiting, err = db.ListGitPrograms(false)
	require.NoError(t, err)
	assert.Len(t, waiting, 200)
	ok, _ = check(t, hook("/r/.git", "post-checkout", "allowed"))
	assert.Equal(t, []bool{true}, ok)
}

func TestCheck_WithAnErrorNothingIsAllowed(t *testing.T) {
	setup(t)
	good := hook("/r/.git", "post-checkout", "a")
	_, notes := check(t, good)
	allow(t, notes[0])
	ok, _, err := gitallow.Check([]gitallow.Program{good, hook("relative/.git", "post-checkout", "a")})
	assert.Error(t, err)
	assert.Equal(t, []bool{false, false}, ok)
	ok, _, err = gitallow.Check(append(make([]gitallow.Program, 200), good))
	assert.Error(t, err, "too many")
	assert.NotContains(t, ok, true)
}
