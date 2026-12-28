package core

import (
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// SplitChatThere takes "ch:group/name@machine", "#group/name@machine", "ch_…@machine" and
// "po_…@machine" apart. No name of a channel has an "@", one of a group may.
func SplitChatThere(ref string) (group, thing, machine string, ok bool) {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "dm:") {
		return "", "", "", false
	}
	ref = strings.TrimPrefix(strings.TrimPrefix(ref, "ch:"), "#")
	if g, rest, full := strings.Cut(ref, "/"); full {
		if thing, machine, ok = strings.Cut(rest, "@"); ok {
			group = g
		}
	} else if thing, machine, ok = strings.Cut(ref, "@"); ok && !db.IsChatChannelID(thing) && !db.IsChatPostID(thing) {
		return "", "", "", false
	}
	return group, thing, machine, ok && thing != "" && machine != ""
}

// ChatMachineRef is what stands behind the "@" in an address: the operator's label for the
// machine, or the start of its id.
func ChatMachineRef(p *db.FederationPeer) string {
	short := p.InstanceID[:min(len(p.InstanceID), len(proto.InstanceIDPrefix)+8)]
	for _, ref := range []string{p.Label, short} {
		if ref == "" || ref != strings.TrimSpace(proto.StripControls(ref)) {
			continue
		}
		if is, err := ResolveFederationPeerOpt(ref, false); err == nil && is.InstanceID == p.InstanceID {
			return ref
		}
	}
	return p.InstanceID
}
