package agentd

import (
	"encoding/json"
	"errors"
	"net/http"

	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/resumeprovenance"
)

func stewardDirectoryInfo(conv string) (string, string) {
	p, err := db.ConversationResumeProfileForConv(conv)
	if err != nil || p == nil {
		return "", "No recorded start folder. Start the agent first."
	}
	return stewardDirectorySupport(conv, p)
}

func stewardDirectorySupport(conv string, p *db.ConversationResumeProfile) (string, string) {
	dir := p.Cwd
	if provenance, err := resumeprovenance.Decode(p.ResumeProvenance); err == nil {
		dir = provenance.Cwd.Path
	}
	h, err := harness.Resolve(p.Harness)
	if err != nil || !h.ResumeInNewDirectory {
		return dir, "This harness has no verified way to resume in another folder. Create a new alternative with a new ID and conversation."
	}
	launch, err := db.AgentRelaunchProfileForConv(conv)
	if err != nil {
		return dir, "Could not verify launch settings."
	}
	launch = composeAgentRelaunchProfile(p.FallbackRelaunch, launch)
	if launch == nil {
		return dir, "Start this agent once to record its launch settings."
	}
	if launch.CodexAppServer != nil && *launch.CodexAppServer {
		return dir, "Changing folders is unverified with the Codex app server. Create a new alternative for a new conversation."
	}
	return dir, ""
}

func handleStewardLifecycle(w http.ResponseWriter, r *http.Request) {
	if !requireHuman(w, r, "manage a Steward agent") {
		return
	}
	cfg, ok := stewardRequestConfig(w)
	if !ok {
		return
	}
	if !cfg.StewardsEnabled() {
		writeError(w, 404, stewardsDisabledCode, stewardsDisabledMessage)
		return
	}
	var input struct {
		AgentID string `json:"agent_id"`
		Dir     string `json:"dir"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input); err != nil || input.AgentID == "" {
		writeError(w, 400, "agent", "provide a roster agent ID")
		return
	}
	if !stewardStartMu.TryLock() {
		writeError(w, 409, "busy", "Another Steward operation is in progress.")
		return
	}
	defer stewardStartMu.Unlock()
	scribeSummonMu.Lock()
	defer scribeSummonMu.Unlock()
	conv, err := stewardLifecycleTarget(input.AgentID)
	if err != nil {
		writeError(w, 409, "agent", err.Error())
		return
	}
	if r.URL.Path == "/api/steward/stop" {
		result, outcome := stopOneConvAndWait(conv, false, db.AgentExitActionStop, auditRequestEventID(r), 0)
		if result.Action == "error" || outcome == softExitStuck || outcome == softExitUnattempted {
			writeError(w, 409, "stop", "Check the agent before retrying. "+result.Detail)
			return
		}
	} else if err := editStewardDirectory(conv, input.AgentID, input.Dir); err != nil {
		writeError(w, 409, "directory", err.Error())
		return
	}
	writeJSON(w, 200, stewardAgentInfo(input.AgentID))
}

func stewardLifecycleTarget(id string) (string, error) {
	saved := false
	for _, seat := range stewardRosterView() {
		if seat.AgentID == id {
			saved = true
			break
		}
	}
	if !saved {
		path, err := stewardChoicesPath()
		if err != nil {
			return "", err
		}
		stewardChoicesMu.Lock()
		choices, err := readStewardChoices(path)
		stewardChoicesMu.Unlock()
		if err != nil {
			return "", err
		}
		for _, c := range choices {
			if c.AgentID == id {
				saved = true
				break
			}
		}
	}
	if !saved {
		return "", errors.New("choose a saved local agent or roster member")
	}
	conv, err := db.CurrentConvForAgent(id)
	if err != nil || conv == "" {
		return "", errors.New("agent has no current conversation")
	}
	if reason := stewardRefusal(conv, id, harnessForConv(conv)); reason != "" {
		return "", errors.New(reason)
	}
	return conv, nil
}

func editStewardDirectory(conv, id, raw string) error {
	lock := resumeLaunchLock(conv)
	lock.Lock()
	defer lock.Unlock()
	if current, err := db.CurrentConvForAgent(id); err != nil || current != conv {
		return errors.New("agent changed; refresh the roster")
	}
	rows, err := db.FindSessionsByConvID(conv)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.TmuxSession == "" {
			continue
		}
		if alive, known := lifecycleSessionAlive(row.TmuxSession); alive || !known {
			return errors.New("stop the agent before changing its start directory")
		}
	}
	profile, err := db.ConversationResumeProfileForConv(conv)
	if err != nil || profile == nil {
		return errors.New("resume profile unavailable")
	}
	if _, reason := stewardDirectorySupport(conv, profile); reason != "" {
		return errors.New(reason)
	}
	if strings.TrimSpace(raw) == "" {
		return errors.New("choose an existing directory")
	}
	dir, err := resolveStewardDir(raw)
	if err != nil {
		return err
	}
	prov, err := resumeprovenance.Capture(dir)
	if err != nil {
		return err
	}
	encoded, err := resumeprovenance.Encode(prov)
	if err != nil {
		return err
	}
	profile.Cwd, profile.ResumeProvenance, profile.ExplicitResumeDir = prov.Cwd.Path, encoded, true
	return db.SetConversationResumeProfile(conv, *profile)
}
