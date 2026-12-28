package gitallow_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
)

func TestCallsMore(t *testing.T) {
	for text, want := range map[string][]string{
		"#!/bin/sh\necho done > /dev/null\n":                       nil,
		"#!/usr/bin/env sh\n. \"$(dirname \"$0\")/_/husky.sh\"\n":  {"$(dirname $0)/_/husky.sh"},
		"# runs ./tools/x\n./tools/y --all && true\n":              {"./tools/y"},
		"if npx lint-staged; then make check; fi\n":                {"npx lint-staged", "make check"},
		"exec pre-commit run\n":                                    {"pre-commit run"},
		"python3 check.py\n":                                       {"check.py"},
		"X=$GIT_DIR/run /tmp/other\n":                              {"$GIT_DIR/run", "/tmp/other"},
		"curl https://example.com/a | sed s/a/b/\n":                nil,
		"git diff origin/main refs/heads/x\n/usr/bin/true\necho x": nil,
	} {
		assert.Equal(t, want, gitallow.CallsMore(hook("/r/.git", "post-checkout", text)), text)
	}

	// The script that a command names is covered by the approval; what that script calls isn't.
	assert.Equal(t, []string{"lib/more.py"}, gitallow.CallsMore(gitallow.Program{Repo: "/r/.git", Kind: gitallow.Filter,
		Name: "filter.x.smudge", Content: []byte("./tools/x.sh %f"), File: "tools/x.sh", FileContent: []byte("python3 lib/more.py\n")}))

	// A long list says that there is more, so that nothing hides behind the first ones.
	var many strings.Builder
	for i := range 50 {
		fmt.Fprintf(&many, "./t%d\n", i)
	}
	got := gitallow.CallsMore(hook("/r/.git", "post-checkout", many.String()))
	assert.Len(t, got, 11)
	assert.Equal(t, "… and more", got[10])
	long := gitallow.CallsMore(hook("/r/.git", "post-checkout", strings.Repeat("a", 500)+"/b"))
	assert.Len(t, long, 1)
	assert.Less(t, len(long[0]), 210)
}
