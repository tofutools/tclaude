package agentd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/doctor"
)

// profilesMissingShown is how many agents the Doctor's line names.
const profilesMissingShown = 10

// choseNoProfiles reports a spawn request that asked for no sandbox profiles
// in a sandbox that carries them: that can only be meant.
func choseNoProfiles(raw string) bool {
	var req struct {
		Omit           bool   `json:"omit_sandbox_profiles"`
		Harness        string `json:"harness"`
		Mode           string `json:"sandbox"`
		Implementation string `json:"sandbox_implementation"`
	}
	return json.Unmarshal([]byte(raw), &req) == nil && req.Omit && req.Implementation != "" &&
		!sandboxProfilesDisabled(req.Harness, req.Mode, req.Implementation)
}

// profilesMissingFor names the sandbox profiles that would apply to rec's next
// start if its record didn't say to leave them out; none when its sandbox
// carries no profiles.
func profilesMissingFor(rec db.AgentLaunchRecord) ([]string, bool) {
	snap := rec.EffectiveSandbox
	if snap == nil || !snap.ProfilesOmittedByChoice() || choseNoProfiles(rec.InitialSpawnConfig) {
		return nil, false
	}
	posture, err := durableRelaunchConfigForConv(rec.ConvID)
	if err != nil || sandboxProfilesDisabled(posture.Harness, posture.NormalSandbox, posture.SandboxImplementation) {
		return nil, false
	}
	base := *snap
	base.ProfilesOmitted, base.ProfilesOmittedDerived = false, false
	chain, err := resolveDerivedOmissionChain(rec.ConvID, &base)
	if err != nil {
		return nil, true // there is something to apply, and it can't be read
	}
	var names []string
	for _, applied := range chain.Applied {
		names = append(names, applied.Name)
	}
	return names, len(names) > 0
}

// profilesMissingChecks names the agents that are recorded to run without
// sandbox profiles, although their sandbox carries them and some would apply.
// The record doesn't say who decided that, so it is the operator's to judge.
func profilesMissingChecks() []doctor.Check {
	records, err := db.ListActiveAgentLaunchRecords()
	if err != nil {
		return nil
	}
	var agents []string
	first := ""
	for _, rec := range records {
		profiles, missing := profilesMissingFor(rec)
		if !missing {
			continue
		}
		if first == "" {
			first = rec.AgentID
		}
		name := short8(rec.ConvID)
		if row, _ := db.GetConvIndex(rec.ConvID); row != nil {
			if title := agentwire.DisplayTitle(row); title != "" {
				name = title
			}
		}
		if len(profiles) > 0 {
			name += " (" + strings.Join(profiles, ", ") + ")"
		}
		agents = append(agents, name)
	}
	if len(agents) == 0 {
		return nil
	}
	list := strings.Join(agents[:min(len(agents), profilesMissingShown)], ", ")
	if more := len(agents) - profilesMissingShown; more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	title, command := "1 agent runs without the sandbox profiles that would apply to it", ""
	if len(agents) > 1 {
		title = fmt.Sprintf("%d agents run without the sandbox profiles that would apply to them", len(agents))
		command = " The command below is for the first one."
	}
	return []doctor.Check{{
		ID: "sandbox-profiles-missing", Category: doctor.CategorySandbox, Severity: doctor.SeverityWarning,
		Title: title,
		Detail: list + ". Their record says \"no sandbox profile\", so a folder that a profile closes is open to them. " +
			"If you didn't choose that: open the agent's ⚙ menu, 🧩 sandbox implementation / profile, and choose \"default\" under Sandbox profile. " +
			"If you did, leave it." + command,
		Fix: "tclaude agent sandbox set " + first + " --no-sandbox-profile --restart",
	}}
}
