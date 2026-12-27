package agentd

import (
	"strings"
	"unicode/utf8"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// The startup briefing of an agent that cannot run tclaude. Others are pointed at their inbox
// when it is long; such an agent could not follow, so it gets all of it in its first prompt.

// spawnBriefMaxArg bounds what such a briefing may take as an argument of the launch. Linux
// takes at most 128 KiB in one argument, and the environment and the sandbox's rules are in the
// same one.
const spawnBriefMaxArg = 80 * 1024

const spawnBriefOutOfReach = "The briefing is too long for the agent's first prompt, and in its sandbox or approval mode the agent cannot read its inbox: it has no task. Start it with a shorter one, or attach the rest as a file."

// spawnBriefFitsArgument measures the text as the launch passes it on: quoted for the harness's
// command, and again for the shell of each wrapper around that.
func spawnBriefFitsArgument(contextBody string) bool {
	quoted := contextBody
	for range 3 {
		if quoted = clcommon.ShellQuoteArg(quoted); len(quoted) > spawnBriefMaxArg {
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
	limit := spawnInlineMaxChars()
	if p.runsTclaude(h) != harness.RunsYes && spawnBriefFitsArgument(contextBody) {
		limit = max(limit, utf8.RuneCountInString(strings.TrimSpace(contextBody)))
	}
	return limit
}

// briefNote says that the agent cannot get at its briefing, "" when it can.
func (p *spawnParams) briefNote(groupName string) string {
	h, err := harness.Resolve(p.Harness)
	if err != nil || p.runsTclaude(h) != harness.RunsNot {
		return ""
	}
	body := buildSpawnContextBody(groupName, p.GroupContext, p.ProfileContext, p.InitialMessage, p.Attachments, p.ManagedInstructionsBody)
	if spawnBriefingFitsLaunch(body, p.inlineCap(h, body)) {
		return ""
	}
	return spawnBriefOutOfReach
}
