package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestChatThread_taskWordsNameAllThatAreOver(t *testing.T) {
	is := func(status string) chatThreadTask { return chatThreadTask{Status: status} }
	assert.Equal(t, "  3 tasks, 0 done", chatThread{Tasks: []chatThreadTask{is("open"), is("blocked"), {Hidden: true}}}.taskWords())
	assert.Equal(t, "  4 tasks, 1 done, 1 dropped, 1 deleted",
		chatThread{Tasks: []chatThreadTask{is("open"), is("done"), is("dropped"), {Gone: "deleted"}}}.taskWords())
}
