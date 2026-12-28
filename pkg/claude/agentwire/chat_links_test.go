package agentwire

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestFindChatLinks(t *testing.T) {
	names := []string{"plans", "plans-b", "web/plans", "my team/café", "fff"}
	for body, want := range map[string]string{
		"see #plans.":                                       "plans",
		"#Plans, (#plans-b) and #WEB/plans":                 "plans plans-b web/plans",
		"#my team/cafe\u0301!":                              "my team/café",
		"#plans-c #plansx #plans/x #plans.md":               "",
		"# plans\n## plans":                                 "",
		"C#plans ##plans /#plans x_#plans \\#plans &#plans": "",
		"[text](#plans) but (#plans)":                       "plans",
		"`#plans` and ``a ` #plans``":                       "",
		"```\n#plans\n```\n#plans-b":                        "plans-b",
		"a ` here\n\n#plans and ` there":                    "plans",
		"a ` here\r\n\r\n#plans and ` x":                    "plans",
		"#4703, #fffa, #general":                            "",
	} {
		var got []string
		for _, at := range FindChatLinks(body, names) {
			got = append(got, at.Text)
			assert.Equal(t, at.Text, ChatFold(body[at.Start+1:at.End]), "the place in %q", body)
		}
		assert.Equal(t, want, strings.Join(got, " "), "%q", body)
	}
}

func TestChatBodyWithAddresses(t *testing.T) {
	links := []ChatLink{{Text: "plans", Address: "ch:web/plans"}, {Text: "ops/main", Address: "ch:ops/main"}}
	assert.Equal(t, "`#plans` #Plans (ch:web/plans), #ops/main (ch:ops/main) and #plans again #other",
		ChatBodyWithAddresses("`#plans` #Plans, #ops/main and #plans again #other", links))
	assert.Equal(t, "#plans", ChatBodyWithAddresses("#plans", nil))
}

// A post of the greatest length must not keep the daemon busy.
func TestFindChatLinks_LongPosts(t *testing.T) {
	names := []string{strings.Repeat("a", 80), "plans"}
	for _, piece := range []string{"#", " #a", "`", "` `` ", " #" + strings.Repeat("a", 79), "\n\n"} {
		body := strings.Repeat(piece, 64*1024/len(piece))
		start := time.Now()
		FindChatLinks(body, names)
		assert.Less(t, time.Since(start), 5*time.Second, "%q", piece[:min(len(piece), 6)])
	}
}
