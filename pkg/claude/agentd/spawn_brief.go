package agentd

import (
	"log/slog"
	"strings"
	"unicode/utf8"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// The startup briefing of an agent that cannot run tclaude. Others are pointed at their inbox
// when it is long; such an agent could not follow, so it gets all of it in its first prompt.

// Linux takes at most 128 KiB in one argument. The environment is in the same one as the prompt,
// and so are the sandbox's rules, for which some is kept free.
const (
	spawnBriefMaxArg    = 80 * 1024
	spawnBriefSharedArg = 112 * 1024
)

const (
	spawnBriefUnread = "The agent has not got its startup briefing: that is in its inbox, which it cannot read in its sandbox or approval mode. Give it the task in its terminal, or start it again with a shorter one."
	spawnBriefUnsure = "The agent was pointed at its inbox for its startup briefing, and can read it only if your settings allow it to run tclaude. If they do not, give it the task in its terminal."
)

// spawnBriefFitsArgument measures the text as the launch passes it on: quoted for the harness's
// command, and again for the shell of each wrapper around that.
func spawnBriefFitsArgument(contextBody string) bool {
	limit := min(spawnBriefMaxArg, spawnBriefSharedArg-len(clcommon.BuildEnvExports(nil)))
	quoted := contextBody
	for range 3 {
		if quoted = clcommon.ShellQuoteArg(quoted); len(quoted) > limit {
			return false
		}
	}
	return true
}

func launchRunsTclaude(h *harness.Harness, mode, implementation, approval, tools string) harness.Runs {
	// In tclaude's own sandbox the harness's is not the one that holds.
	if launched, fail := resolveLaunchHarnessBuiltinMode(h, mode, implementation); fail == nil {
		mode = launched
	}
	return h.RunsTclaude(mode, approval, tools)
}

func (p *spawnParams) runsTclaude(h *harness.Harness) harness.Runs {
	if h == nil || h.UsesCommandInput() {
		return harness.RunsYes
	}
	return launchRunsTclaude(h, p.HarnessBuiltinMode, p.SandboxImplementation, p.ApprovalPolicy, p.ToolGovernance)
}

// inlineCap is how many characters of briefing go into the agent's first prompt. Launch and
// enrollment both ask it, and must get the same answer.
func (p *spawnParams) inlineCap(h *harness.Harness, contextBody string) int {
	return launchInlineCap(p.runsTclaude(h), contextBody)
}

func launchInlineCap(runs harness.Runs, body string) int {
	limit := spawnInlineMaxChars()
	if runs != harness.RunsYes && spawnBriefFitsArgument(body) {
		limit = max(limit, utf8.RuneCountInString(strings.TrimSpace(body)))
	}
	return limit
}

// handoffInlineCap is the same for the handoff to a clone or to a reincarnated agent.
func handoffInlineCap(args *clcommon.SpawnArgs, handoff string) int {
	runs := harness.RunsYes
	if h, err := harness.Resolve(args.Harness); err == nil && !h.UsesCommandInput() {
		runs = launchRunsTclaude(h, args.Sandbox, args.SandboxImplementation, args.Approval, args.ToolGovernance)
	}
	limit := launchInlineCap(runs, handoff)
	if runs == harness.RunsNot && !spawnBriefingFitsLaunch(handoff, limit) {
		slog.Warn("handoff: too long for the first prompt of an agent that cannot read its inbox", "conv", args.SessionID, "label", args.Label)
	}
	return limit
}

// wholeMailMaxChars bounds what is pasted into the pane of an agent that cannot read its inbox.
const wholeMailMaxChars = 48 * 1024

// recipientReadsInbox is convReadsInbox for the conversation that the recipient is in now.
func recipientReadsInbox(m *db.AgentMessage) bool {
	conv := m.ToConv
	if m.ToAgent != "" && !m.PinGen {
		if head, err := db.CurrentConvForAgent(m.ToAgent); err == nil && head != "" {
			conv = head
		}
	}
	return convReadsInbox(conv)
}

// convReadsInbox reports whether the agent of a running conversation can surely run tclaude, and
// so read its inbox. One that nothing is known of is taken to.
func convReadsInbox(convID string) bool { return convRunsTclaude(convID) == harness.RunsYes }

func convRunsTclaude(convID string) harness.Runs {
	sess, err := db.FindSessionByConvID(convID)
	if err != nil || sess == nil {
		return harness.RunsYes
	}
	h, err := harness.Resolve(sess.Harness)
	if err != nil || h.UsesCommandInput() {
		return harness.RunsYes
	}
	tools := ""
	if h.ToolGovernance != nil {
		if profile, err := db.AgentRelaunchProfileForConv(convID); err == nil && profile != nil && profile.ToolGovernance != nil {
			tools = *profile.ToolGovernance
		}
	}
	// A mode that is not one of the harness's says nothing about the agent.
	mode, approval := sess.HarnessBuiltinMode, sess.ApprovalPolicy
	if h.Sandbox != nil {
		if _, err := h.Sandbox.ValidateMode(mode); err != nil {
			mode = ""
		}
	}
	if h.Approval != nil {
		if _, err := h.Approval.ValidatePolicy(approval); err != nil {
			approval = ""
		}
	}
	return launchRunsTclaude(h, mode, sess.SandboxImplementation, approval, tools)
}

// briefNote says that the agent was only pointed at its briefing and cannot follow, or perhaps
// not; "" when it has it.
func (p *spawnParams) briefNote(groupName string) string {
	h, err := harness.Resolve(p.Harness)
	if err != nil {
		return ""
	}
	runs := p.runsTclaude(h)
	body := buildSpawnContextBody(groupName, p.GroupContext, p.ProfileContext, p.InitialMessage, p.Attachments, p.ManagedInstructionsBody)
	if runs == harness.RunsYes || body == "" {
		return ""
	}
	// Without a launch, and with the old way of typing the welcome, nothing is in a prompt.
	prompted := !p.NoLaunch && (h.NeedsSpawnSeed() || !spawnUsesLegacyInjection())
	switch {
	case prompted && spawnBriefingFitsLaunch(body, p.inlineCap(h, body)):
		return ""
	case runs == harness.RunsIfAllowed:
		return spawnBriefUnsure
	}
	return spawnBriefUnread
}
