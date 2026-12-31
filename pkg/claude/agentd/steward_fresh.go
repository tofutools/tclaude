package agentd

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

type selectedStewardLaunch struct {
	onlineConv string
	name, dir  string
	launch     *durableRelaunchConfig
	profiles   decodedSpawnCopy
}

var stewardBirthSuffix = regexp.MustCompile(`(?i)-[0-9a-f]{8}$`)

// selectedSteward runs under scribeSummonMu. The caller can guard the seat,
// but only the roster decides which launch to use, including for older clients.
func selectedSteward(expected string) (*selectedStewardLaunch, error) {
	id, err := db.ActiveStewardAgent()
	if err != nil {
		return nil, err
	}
	if expected != "" && id != expected {
		return nil, errors.New("refresh before starting fresh because the current Steward changed")
	}
	if id == "" {
		return nil, nil
	}
	conv, err := db.CurrentConvForAgent(id)
	if err != nil {
		return nil, err
	}
	if conv == "" {
		return nil, errors.New(stewardMissingLaunch(id))
	}
	if reason := stewardRefusal(conv, id, harnessForConv(conv)); reason != "" {
		return nil, errors.New(reason)
	}
	if probeConvAlive(conv) {
		if expected != "" {
			return nil, errors.New("stop the current Steward before starting fresh")
		}
		return &selectedStewardLaunch{onlineConv: conv}, nil
	}
	dir, _ := stewardDirectoryInfo(conv)
	dir, err = resolveStewardDir(dir)
	if err != nil {
		return nil, err
	}
	launch, err := durableRelaunchConfigForConv(conv)
	if err != nil {
		return nil, fmt.Errorf("read the current Steward's launch: %w", err)
	}
	name := stewardBirthSuffix.ReplaceAllString(stewardAgentName(conv), "")
	if name == "" {
		return nil, errors.New("the current Steward has no recorded name")
	}
	fresh := &selectedStewardLaunch{name: name, dir: dir, launch: launch}
	layers, err := db.AgentLaunchLayersFor(id)
	if err != nil {
		return nil, err
	}
	if layers != nil && layers.SpawnCopy != nil {
		for _, tier := range layers.SpawnCopy.Tiers {
			if tier.ProfileID == 0 {
				continue
			}
			profile, err := db.GetSpawnProfileByID(tier.ProfileID)
			if err != nil {
				return nil, err
			}
			if profile == nil || profile.Disabled || profile.Name != tier.ProfileName || (tier.Tier == db.SpawnCopyTierNamed && profile.Harness != "" && profile.Harness != launch.Harness) {
				return nil, fmt.Errorf("check the selected Steward profile %q before starting fresh because it changed, was disabled or was removed", tier.ProfileName)
			}
		}
		profiles, fail := decodeSpawnCopyTiers(*layers.SpawnCopy)
		if fail != nil {
			return nil, errors.New(fail.Msg)
		}
		fresh.profiles = profiles
	}
	return fresh, nil
}

// Replay the recorded launch tiers, even when empty. Group membership,
// permissions and the initial brief come from the new summons alone.
func (s *selectedStewardLaunch) apply(p *spawnParams) {
	p.defaultProfiles = &s.profiles.slots
	p.managedProfile = s.profiles.caller
	p.UsageSpawnProfile = s.profiles.caller
	p.spawnCopyCallerTiers = spawnCopyTiers(spawnCopyTier(db.SpawnCopyTierNamed, p.managedProfile))
	c := s.launch
	p.Harness, p.Model, p.ModelProxy, p.Effort = c.Harness, c.Model, c.ModelProxy, c.Effort
	p.HarnessBuiltinMode, p.HarnessBuiltinModeSource = c.NormalSandbox, c.NormalSandboxSource
	p.SandboxImplementation = c.SandboxImplementation
	p.ApprovalPolicy, p.ToolGovernance = c.Approval, c.ToolGovernance
	p.AutoReview, p.AutoReviewSet = c.AutoReview, true
	p.SSHWorkaround, p.SSHWorkaroundSet = c.NormalSSHWorkaround, true
	p.CodexAppServer, p.CodexAppServerSet = c.CodexAppServer, true
	p.CopilotAPI, p.CopilotAPISet = c.CopilotAPI, true
	p.CodexStateRoot, p.CodexStateRootSource = c.CodexStateRoot, c.CodexStateRootSource
	p.FastMode, p.FastModeSet = c.FastMode == harness.FastModeOn, c.FastMode != ""
	p.RemoteControl, p.AutoMemory, p.PeerMessaging = c.RemoteControl, c.AutoMemory, c.PeerMessaging
	p.ContextFeatures, p.launchTogglesResolved = c.ContextFeatures, true
	p.AskUserQuestionTimeout, p.AutoCompactWindow, p.ContextWindowMax = c.AskUserQuestionTimeout, c.AutoCompactWindow, c.ContextWindowMax
}
