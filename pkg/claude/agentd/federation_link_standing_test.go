package agentd

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Somebody with many links gets a message that can still be read.
func TestMachineLinksNotice_ManyLinks(t *testing.T) {
	on := true
	links := []linkStanding{}
	add := func(n int, direction string) {
		for range n {
			links = append(links, linkStanding{ID: "xlink_a", Group: fmt.Sprintf("web%d", len(links)), RemoteGroup: "plans", Direction: direction, Messages: true, Channels: &on, peer: "inst_x"})
		}
	}
	add(10, "out")
	add(24, "in")
	_, body := machineLinksNotice(links, func(string) string { return "laptop" })
	assert.Equal(t, 21, strings.Count(body, "\n- "))
	assert.Equal(t, 1, strings.Count(body, "\n- and 14 more, in Groups\n"))
	assert.Contains(t, body, "of “web9”, and you\n\nNothing has to be done.", "ten are all named")
}
