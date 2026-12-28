package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// PeerRequesterLabel names a linked node in text this node writes to one of
// its agents.
func PeerRequesterLabel(instanceID string) string {
	p, err := db.GetFederationPeer(instanceID)
	if err != nil || p == nil {
		return "a linked node"
	}
	return "linked node " + proto.SafeName(PeerDisplay(p), false)
}
