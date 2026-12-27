package db

// ScribeGroupDescr marks the shared group the scribe-summon machinery creates
// (agentd/scribe.go); it is the provenance check for scribe groups.
const ScribeGroupDescr = "Ad-hoc scribe agent — summoned from the dashboard to edit tclaude state by chat (JOH-361)."

// StewardMemberDescr is a Steward's description as it is stored in the Stewards' group. A Steward
// is recognised by it. StewardShownDescr stands in its place wherever somebody reads it.
const (
	StewardMemberDescr = "Reusable scribe scope: steward/"
	StewardShownDescr  = "Steward of this machine"
)

// ShownMemberDescr is a member's description for the eye.
func ShownMemberDescr(descr string) string {
	if descr == StewardMemberDescr {
		return StewardShownDescr
	}
	return descr
}
