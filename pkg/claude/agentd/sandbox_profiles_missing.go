package agentd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/doctor"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// profilesMissingShown is how many agents the Doctor's line names.
const profilesMissingShown = 10

// noProfilesCameByItself reports a spawn request for which "no sandbox
// profiles" was sent or recorded without anybody choosing it: one without a
// sandbox, or Codex without its own (danger-full-access), where only
// resource-only kept the profiles. With any other request it was a choice, then
// or later. An agent without a recorded request, such as a clone, may be either.
func noProfilesCameByItself(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return true
	}
	var req struct {
		Harness        string `json:"harness"`
		Mode           string `json:"sandbox"`
		Implementation string `json:"sandbox_implementation"`
	}
	if json.Unmarshal([]byte(raw), &req) != nil {
		return true
	}
	return req.Implementation == string(sandboxpolicy.ImplementationOff) ||
		req.Harness == harness.CodexName && req.Mode == harness.SandboxDangerFull &&
			req.Implementation != string(sandboxpolicy.ImplementationResourceOnly)
}

// agentMissingProfiles is one agent for the Doctor's line.
type agentMissingProfiles struct {
	profiles []string // what would apply; empty when it can't be read
	own      string   // the one among them that its spawn named
}

// profilesMissingFor finds the sandbox profiles that would apply to rec's next
// start if its record didn't say to leave them out. Nil when none would, or its
// sandbox carries none.
func profilesMissingFor(rec db.AgentLaunchRecord) *agentMissingProfiles {
	snap := rec.EffectiveSandbox
	if !snap.ProfilesOmittedByChoice() || !noProfilesCameByItself(rec.InitialSpawnConfig) {
		return nil
	}
	posture, err := durableRelaunchConfigForConv(rec.ConvID)
	if err != nil || sandboxProfilesDisabled(posture.Harness, posture.NormalSandbox, posture.SandboxImplementation) {
		return nil
	}
	own, err := explicitSandboxProfileAtSpawn(rec.ConvID)
	if err != nil {
		return nil
	}
	if own != "" {
		profile, err := db.GetSandboxProfile(own)
		if err != nil {
			return nil
		}
		if profile == nil { // deleted since
			own = ""
		}
	}
	base := *snap
	base.ProfilesOmitted, base.ProfilesOmittedDerived = false, false
	chain, err := resolveSandboxChainWith(rec.ConvID, &base, 0, own)
	switch {
	case isRelaunchChainUnusable(err):
		return &agentMissingProfiles{own: own}
	case err != nil || len(chain.Applied) == 0:
		return nil
	}
	out := &agentMissingProfiles{own: own}
	for _, applied := range chain.Applied {
		out.profiles = append(out.profiles, applied.Name)
	}
	return out
}

// profilesMissingChecks names the agents that are recorded to run without
// sandbox profiles, although their sandbox carries them and some would apply.
// The record doesn't say who decided that, so it is the operator's to judge.
func profilesMissingChecks() []doctor.Check {
	records, err := db.ListActiveAgentsOmittingProfiles()
	if err != nil {
		return nil
	}
	var agents []string
	fix := ""
	for _, rec := range records {
		missing := profilesMissingFor(rec)
		if missing == nil {
			continue
		}
		if fix == "" {
			fix = "tclaude agent sandbox set " + rec.AgentID + " --no-sandbox-profile --restart"
			if missing.own != "" {
				fix = "tclaude agent sandbox set " + rec.AgentID + " --sandbox-profile " + clcommon.ShellQuoteArg(missing.own) + " --restart"
			}
		}
		name := short8(rec.ConvID)
		if row, _ := db.GetConvIndex(rec.ConvID); row != nil {
			if title := agentwire.DisplayTitle(row); title != "" {
				name = title
			}
		}
		if len(missing.profiles) > 0 {
			name += " (" + strings.Join(missing.profiles, ", ") + ")"
		} else {
			name += " (its profiles can't be read)"
		}
		if missing.own != "" {
			name += fmt.Sprintf(", which was started with %q", missing.own)
		}
		agents = append(agents, name)
	}
	if len(agents) == 0 {
		return nil
	}
	list := strings.Join(agents[:min(len(agents), profilesMissingShown)], "; ")
	if more := len(agents) - profilesMissingShown; more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	title, command := "1 agent is set to run without the sandbox profiles that would apply to it", ""
	if len(agents) > 1 {
		title = fmt.Sprintf("%d agents are set to run without the sandbox profiles that would apply to them", len(agents))
		command = " The command below is for the first one."
	}
	return []doctor.Check{{
		ID: "sandbox-profiles-missing", Category: doctor.CategorySandbox, Severity: doctor.SeverityWarning,
		Title: title,
		Detail: list + ". Nothing in these profiles applies there, so a folder that one of them closes is open. " +
			"If you didn't choose that: open the agent's ⚙ menu, 🧩 sandbox implementation / profile, and choose \"default\" under Sandbox profile, " +
			"or the profile the agent was started with, where one is named. It has to be idle. If you did choose it, leave it." + command,
		Fix: fix,
	}}
}
