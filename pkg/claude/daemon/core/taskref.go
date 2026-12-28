package core

import (
	"regexp"
	"strings"
)

// LinearIssueRe matches a Linear issue identifier (team key + number,
// e.g. "JOH-353", "ENG-1024") as a whole path segment.
var LinearIssueRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-[0-9]+$`)

// PathSegments splits a URL path into its non-empty segments.
func PathSegments(p string) []string {
	var out []string
	for s := range strings.SplitSeq(p, "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
