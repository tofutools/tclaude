package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// MaxSpawnAttachments caps how many attachment paths a single spawn may carry.
// The dashboard upload endpoint enforces its own per-batch caps; this is the
// daemon-side backstop on the spawn request itself so a hand-rolled caller
// can't balloon the briefing.
const MaxSpawnAttachments = 50

// PeerAgentID resolves a conv to its stable agent_id for display, or ""
// when the conv is not (yet) an agent. A miss is non-fatal — the row just
// shows no stable id.
func PeerAgentID(conv string) string {
	id, _ := db.AgentIDForConv(conv)
	return id
}

// SameActor reports whether two conv-ids belong to the same stable agent.
// It is the rotation-immune form of `a == b` for actor-equality self-checks
// (JOH-323): each conv resolves to its agent_id and the agents are compared,
// so two generations of one agent (post-reincarnate / post-/clear) count as
// equal — the old conv-literal compare only matched the exact generation.
//
// An empty conv-id is "no actor" and is never the same actor as anything,
// including another empty — so it is fail-closed (returns false) regardless
// of the a == b short-circuit below. Callers already guard their empty cases
// (a human caller is ""; a placeholder member's conv is ""), but failing
// closed here keeps the primitive safe for any future caller.
//
// Semantics are otherwise preserved for the non-agent cases the old compare
// handled: the `a == b` short-circuit keeps the common self case cheap (no DB
// hit) and still matches two identical convs; and a conv with no actor row (a
// plain conversation) resolves to "" and is matched by conv-id alone, so two
// distinct non-agent convs never collide, and a non-agent conv never matches
// an agent. Mirrors the JOH-317 inbox/ownership matcher (callerIsRecipient).
func SameActor(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	aa := PeerAgentID(a)
	return aa != "" && aa == PeerAgentID(b)
}
