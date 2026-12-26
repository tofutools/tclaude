package session

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNoticesInPrompt(t *testing.T) {
	for prompt, want := range map[string][]int64{
		"[system: new agent message #12 from ann (agt_1); delivery: inline; in reply to original message #7] hello #3":                             {12},
		"[system: 3 new chat posts #15 from ann (agt_1) in ch:web/main; thread: po_1]":                                                             {15},
		"[system: 13 messages wait for you (#3 to #21), oldest first]\n  #3  09:36  ann":                                                           {21},
		"[system: reminder — still unread: 2 messages wait for you (#4 to #9), oldest first]":                                                      {9},
		"[system: reminder — agent message #6 is still unread. read it with: tclaude agent inbox read 6]":                                          {6},
		"[system: context at 60%. Consider /reincarnate]":                                                                                          nil,
		"[system: new agent message #5 from ann (agt_1) for you]\n\n[system: new agent message #6 from the human operator; delivery: inline] stop": {5, 6},
		"fix #12, please": nil,
	} {
		assert.Equal(t, want, noticesInPrompt(prompt), prompt)
	}
}
