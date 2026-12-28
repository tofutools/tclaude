package agentd

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Somebody with many links gets a message that can still be read.
func TestMachineLinksNotice_NamesTenOfAPart(t *testing.T) {
	lines := []string{}
	for i := range 24 {
		lines = append(lines, fmt.Sprintf("- %d", i))
	}
	assert.Equal(t, lines[:10], noticeLines(lines[:10]))
	assert.Equal(t, append(append([]string{}, lines[:10]...), "- and 14 more, in Groups"), noticeLines(lines))
	assert.Len(t, lines, 24)
	assert.Equal(t, "- 10", lines[10], "the list itself stays")
}

// The first thing that is missing is the reason.
func TestCarriageOf_Why(t *testing.T) {
	link := func(change func(*db.FederationGroupLink)) *db.FederationGroupLink {
		l := &db.FederationGroupLink{Direction: "in", LocalState: "active", RemoteState: "active", ChannelsTold: true}
		change(l)
		return l
	}
	all := core.LinkReach{Trusted: true, Group: true, Shared: true, Chat: true}
	but := func(change func(*core.LinkReach)) core.LinkReach { r := all; change(&r); return r }
	as := func(*db.FederationGroupLink) {}
	for name, c := range map[string]struct {
		link  func(*db.FederationGroupLink)
		reach core.LinkReach
		want  linkCarriage
	}{
		"all":                   {as, all, linkCarriage{Messages: true, Channels: true}},
		"nobody was told":       {func(l *db.FederationGroupLink) { l.ChannelsTold = false }, all, linkCarriage{Messages: true}},
		"messages only":         {func(l *db.FederationGroupLink) { l.ChannelsOff = true }, all, linkCarriage{Messages: true}},
		"no chat across":        {as, but(func(r *core.LinkReach) { r.Chat = false }), linkCarriage{Messages: true}},
		"messages off":          {func(l *db.FederationGroupLink) { l.MessagingOff = true }, all, linkCarriage{Why: linkOff}},
		"not shared":            {as, but(func(r *core.LinkReach) { r.Shared = false }), linkCarriage{Why: linkUnshared}},
		"away needs no sharing": {func(l *db.FederationGroupLink) { l.Direction = "out" }, but(func(r *core.LinkReach) { r.Shared = false }), linkCarriage{Messages: true, Channels: true}},
		"archived":              {as, but(func(r *core.LinkReach) { r.Group = false }), linkCarriage{Why: linkNoGroup}},
		"not trusted":           {as, but(func(r *core.LinkReach) { r.Trusted = false }), linkCarriage{Why: linkUntrusted}},
		"pending":               {func(l *db.FederationGroupLink) { l.LocalState = "pending" }, all, linkCarriage{Why: linkNotActive}},
		"not known there":       {func(l *db.FederationGroupLink) { l.RemoteState = "unknown" }, all, linkCarriage{Why: linkUnconfirmed}},
		"taken back there":      {func(l *db.FederationGroupLink) { l.RemoteState = "revoked" }, all, linkCarriage{Why: linkNotActive}},
	} {
		assert.Equal(t, c.want, carriageOf(link(c.link), c.reach), name)
	}
}
