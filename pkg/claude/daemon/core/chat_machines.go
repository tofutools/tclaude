package core

import (
	"sync"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ChatMachinesOn: the chat is on. A link opens channels once the operator was told of it as well
// (tellOfLinkChannels), and until then nothing.
func ChatMachinesOn() bool { return ChatEnabled() }

var TellingOfLinkChannels sync.Mutex

var LinkChannelsChanged = make(chan struct{}, 1)

// TellOfLinkChannelsSoon has the daemon look after something that may have a link open channels.
func TellOfLinkChannelsSoon() {
	select {
	case LinkChannelsChanged <- struct{}{}:
	default: // it will look already
	}
}

// RemoteLinkChannelsShown is a cross-node link's half of the chat channels for a list, nil while
// the chat is not used across machines, and until the link is decided.
func RemoteLinkChannelsShown(l *db.FederationGroupLink) *bool {
	if !ChatMachinesOn() || l.LocalState == "pending" {
		return nil
	}
	on := !l.ChannelsOff
	return &on
}
