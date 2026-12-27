package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A long list is cut at 50 and says how many are left out; --all prints it whole.
func TestChatFirst(t *testing.T) {
	long := make([]int, 60)
	for _, tc := range []struct {
		list        []int
		all         bool
		shown, more int
	}{{long, false, 50, 10}, {long, true, 60, 0}, {long[:50], false, 50, 0}, {nil, false, 0, 0}} {
		shown, more := chatFirst(tc.list, tc.all)
		assert.Len(t, shown, tc.shown)
		assert.Equal(t, tc.more, more)
	}
}

// Channels beyond the first ones are a line each, which says what the threads below would.
func TestInboxStatusChannel_InOneLine(t *testing.T) {
	var c inboxStatusChannel
	require.NoError(t, json.Unmarshal([]byte(`{"channel":"ch:alpha/main","posts":9,"read":"READ","thread_count":5,"threads_with_you":2,
		"threads":[{"thread":"po_1","title":"One","posts":2},{"thread":"po_2","title":"Two","posts":1},{"thread":"po_3","title":"Three","posts":1}]}`), &c))
	var one, all strings.Builder
	c.print(&one, false)
	c.print(&all, true)
	const first = "  ch:alpha/main  9 new in 5 threads, 2 with you in it  → READ\n"
	assert.Equal(t, first, one.String())
	assert.Equal(t, first+"    po_1  2 new  “One”\n    po_2  1 new  “Two”\n    po_3  1 new  “Three”\n    … and 2 more\n", all.String())
}

// A daemon that was not restarted after an update sends all threads, uncut and uncounted.
func TestInboxStatusChannel_OfAnOlderDaemon(t *testing.T) {
	c := inboxStatusChannel{Channel: "ch:alpha/main", Posts: 5, Read: "READ"}
	thread := `{"thread":"po_1","title":"` + strings.Repeat("x", 200) + `","posts":1,"you_wrote":true}`
	require.NoError(t, json.Unmarshal([]byte("["+strings.Repeat(thread+",", 4)+thread+"]"), &c.Threads))
	var out strings.Builder
	c.print(&out, true)
	line := "    po_1  1 new  you wrote there  “" + strings.Repeat("x", 79) + "…”\n"
	assert.Equal(t, "  ch:alpha/main  5 new in 5 threads, 5 with you in it  → READ\n"+strings.Repeat(line, 3)+"    … and 2 more\n", out.String())
}
