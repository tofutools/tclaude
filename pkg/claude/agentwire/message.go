package agentwire

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"golang.org/x/text/unicode/norm"
	"regexp"
	"strings"
	"unicode"
)

// TitleFor returns convID's cached display title using the same precedence as
// agent rosters: custom > pending name > summary > first prompt. It stays cheap
// (no conversation-store rescan) and returns "" when no name is known. The
// pending fallback is what lets receipts, nudges, and inbox audience headers
// name a freshly spawned Codex agent before its native title-store write lands.
func TitleFor(convID string) string {
	if db.ImportedSender(convID) {
		return convID
	}
	row, _ := db.GetConvIndex(convID)
	return displayTitleFromParts(row, pendingName(convID))
}

func ShortID(convID string) string {
	if len(convID) >= 8 {
		return convID[:8]
	}
	return convID
}

// ShortAgentID is the narrow-table form of a stable agent_id: the `agt_`
// tag plus the first 8 hex of the suffix (12 chars). The full id is the
// canonical, copy-pasteable handle (shown in JSON / single-value outputs);
// this is the superficial display form used only where a wide column would
// wreck a multi-column table. Falls back to the conv-id prefix when the row
// carries no agent_id (a resolved candidate that isn't an agent).
func ShortAgentID(agentID, convID string) string {
	if agentID == "" {
		if db.ImportedSender(convID) {
			return convID
		}
		return ShortID(convID)
	}
	if len(agentID) >= 12 {
		return agentID[:12]
	}
	return agentID
}

// NudgeSenderNameMax bounds the (mutable) sender title injected into a tmux
// nudge, so a pathologically long /rename can't blow up the bracketed line.
// The stable short agent_id that follows is already length-bounded.
const NudgeSenderNameMax = 32

// MessageSenderLabel renders a message's sender for an incoming-message
// tmux nudge as "name (agt_xxxxxxxx)" — the (truncated) current title plus
// the stable short agent_id. The agent_id is the durable, rotation-immune
// handle (JOH-27): unlike the old conv-id prefix it is safe to surface,
// since it does not become stale on the sender's next reincarnate/clear.
// The title is a friendly decoration, truncated so it can't dominate the
// line. Falls back to the bare short id when the sender has no indexed
// title, or one that passes for the operator, so the label is never empty.
func MessageSenderLabel(fromConv, fromAgent string) string {
	if db.ImportedSender(fromConv) {
		return fromConv
	}
	id := ShortAgentID(fromAgent, fromConv)
	name := NoticeSenderName(TitleFor(fromConv))
	if name == "" {
		return id
	}
	return name + " (" + id + ")"
}

// NoticeSenderName is an agent's title as a notice names it: cleaned, cut, without
// what ends a field of the notice's header, and "" when it would pass for the
// operator.
func NoticeSenderName(title string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune("[];", r) {
			return ' '
		}
		return r
	}, title)
	name = Truncate(sanitizeNudgeTitle(name), NudgeSenderNameMax)
	if PassesForOperator(title) || PassesForOperator(name) {
		return ""
	}
	return name
}

// PassesForOperator reports whether a reader could take an agent of this name for
// the human operator: by that word, by the name that the operator gave themselves, or with
// an "(operator)" behind or before another name, in brackets of any kind. Of the rest only its
// letters and digits count. So does a name that reads like somebody's on another machine
// (ElsewhereName), as "ann@laptop" when a machine of that name is linked, and one like "operator,
// from laptop".
func PassesForOperator(name string) bool {
	if passesForElsewhere(name) || operatorWordPattern.MatchString(onlyLetters(name, true)) || operatorInBrackets.MatchString(notLetters.ReplaceAllString(strings.Map(bracketSign, norm.NFKC.String(name)), " ")) {
		return true
	}
	spaced := func(s string) string {
		return strings.TrimSpace(notLetters.ReplaceAllString(strings.Map(bracketSign, norm.NFKC.String(s)), " "))
	}
	if operatorFrom.MatchString(spaced(name)) {
		return true
	}
	letters := onlyLetters(name, false)
	own := onlyLetters(db.OperatorName(), false)
	if own == "" {
		return false
	}
	if strings.HasPrefix(spaced(name), spaced(db.OperatorName())+" from ") {
		return true
	}
	before, is := strings.CutSuffix(letters, own)
	after, begins := strings.CutPrefix(letters, own)
	return letters == own || is && operatorWordPattern.MatchString(before) || begins && operatorWordPattern.MatchString(after)
}

var operatorWordPattern = regexp.MustCompile(`(^|\()(the)?(human)?operator(\(|$)`)

// Also with more in the brackets, as "(operator - away)": the word begins or ends what is in them.
var (
	operatorInBrackets = regexp.MustCompile(`\( *(the )?(human )?operator( |\(|$)|\(([^(]* )?operator *(\(|$)`)
	// As the operator is called at an answer from another machine.
	operatorFrom = regexp.MustCompile(`^(the )?(human )?operator from `)
	notLetters   = regexp.MustCompile(`[^\p{L}\p{N}(]+`)
)

// bracketSign is a small letter, "(" for a bracket of any kind, whichever way it opens, also
// for quotes and < > and |, or -1 for what nobody sees.
func bracketSign(r rune) rune {
	switch {
	case strings.ContainsRune("\u115f\u1160\u3164\uffa0", r) || unicode.In(r, unicode.Cf, unicode.Mn):
		return -1
	case unicode.In(r, unicode.Ps, unicode.Pe, unicode.Pi) || strings.ContainsRune("»›”<>|\"", r):
		return '('
	}
	return unicode.ToLower(r)
}

// onlyLetters is the name's letters and digits, small. brackets keeps those too, as bracketSign
// has them.
func onlyLetters(name string, brackets bool) string {
	return strings.Map(func(r rune) rune {
		if r = bracketSign(r); unicode.IsLetter(r) || unicode.IsDigit(r) || brackets && r == '(' {
			return r
		}
		return -1
	}, norm.NFKC.String(name))
}

// ShownTitle is an agent's title where people read it: its id in place of one that would pass
// for the operator.
func ShownTitle(title, id string) string {
	if id != "" && PassesForOperator(title) {
		return id
	}
	return title
}

// SenderTitle is TitleFor for a sender, "" when it would pass for the operator.
func SenderTitle(convID string) string {
	if db.ImportedSender(convID) {
		return convID
	}
	title := TitleFor(convID)
	if PassesForOperator(title) {
		return ""
	}
	return title
}

// sanitizeNudgeTitle strips control characters from a title before it is
// interpolated into a send-keys nudge. send-keys is an injection sink:
// CustomTitle is charset-gated at the /rename boundary, but the Summary /
// FirstPrompt fallbacks DisplayTitle can return are NOT — a freshly spawned
// agent that messages before its /rename lands carries a (often multi-line)
// spawn brief as its title, and a raw newline would submit a premature Enter
// in the recipient's pane. Control runes collapse to a space; surrounding
// space is trimmed. Length is bounded separately by truncate().
func sanitizeNudgeTitle(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
}
