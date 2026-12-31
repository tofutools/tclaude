package agentd

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// A saved choice is deliberately outside steward_roster: it conveys no
// membership, job suspension, access or entitlement to the seat.
type stewardAlternative struct {
	CreatedAt    string `json:"created_at,omitempty"`
	RemovalToken string `json:"removal_token,omitempty"`
	RemovalError string `json:"removal_error,omitempty"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	AgentID      string `json:"agent_id,omitempty"`
	Profile      string `json:"profile,omitempty"`
	ProfileID    int64  `json:"profile_id,omitempty"`
	Harness      string `json:"harness,omitempty"`
	Dir          string `json:"dir,omitempty"`
	// Earlier versions wrote an automatic per-profile path in Dir. Only an
	// explicit operator override should pin a new launch to that field.
	CustomDir      bool   `json:"custom_dir,omitempty"`
	Alias          string `json:"alias,omitempty"`
	DirectoryError string `json:"directory_error,omitempty"`
	StopError      string `json:"stop_error,omitempty"`
	Online         bool   `json:"online"`
	Error          string `json:"error,omitempty"`
}

// Only the human dashboard may change this node's private launch choices.
// Keep launch requests separate from the Steward seat and from agents' prefs.
var stewardChoicesMu sync.Mutex

func stewardChoicesPath() (string, error) {
	root := config.DataDir()
	if root == "" {
		return "", errors.New("cannot find the local data directory")
	}
	return filepath.Join(root, "steward-alternatives.json"), nil
}

func readStewardChoices(path string) ([]stewardAlternative, error) {
	choices := []stewardAlternative{}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return choices, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &choices); err != nil {
		return nil, err
	}
	return choices, nil
}

func writeStewardChoices(path string, choices []stewardAlternative) error {
	data, err := json.Marshal(choices)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".steward-alternatives-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// A saved ID with no conversation can be a slow first turn. Never
// silently undo the choice or attach it to a different actor by title.
func stewardMissingLaunch(id string) string {
	if pending, err := db.GetPendingSpawnByAgentID(id); err == nil && pending != nil {
		return "Waiting for the first conversation. Check the startup pane for " + pending.Label + " in Groups."
	}
	return "This agent has no current conversation. Inspect Groups before replacing the saved alternative."
}

func stewardAgentInfo(id string) stewardAlternative {
	out := stewardAlternative{AgentID: id}
	actor, err := db.GetAgent(id)
	if err != nil || actor == nil {
		out.Error = stewardMissingLaunch(id)
		return out
	}
	if !actor.CreatedAt.IsZero() {
		out.CreatedAt = actor.CreatedAt.UTC().Format(time.RFC3339)
	}
	conv := actor.CurrentConvID
	if conv == "" {
		out.Error = stewardMissingLaunch(id)
		return out
	}
	out.Name = stewardAgentName(conv)
	out.Dir, _, _, out.Harness, _ = resolveConvLaunchMetadata(conv)
	out.Online = probeConvAlive(conv)
	out.Error = stewardRefusal(conv, id, harnessForConv(conv))
	out.StopError = out.Error
	out.DirectoryError = out.Error
	if out.Error == "" {
		if dir, reason := stewardDirectoryInfo(conv); dir != "" {
			out.Dir, out.DirectoryError = dir, reason
		} else {
			out.DirectoryError = reason
		}
	}
	if layers, err := db.AgentLaunchLayersFor(id); err == nil && layers != nil && layers.SpawnCopy != nil {
		for _, tier := range layers.SpawnCopy.Tiers {
			if tier.ProfileName != "" {
				out.Profile = tier.ProfileName
				break
			}
		}
	}
	return out
}

// Saved profiles follow changes to the node default up to their first
// launch. A bound agent always resumes through its own conversation.
func stewardChoiceDir(c stewardAlternative, launch bool) (string, error) {
	if c.CustomDir {
		return resolveStewardDir(c.Dir)
	}
	dir, fail := configuredStewardDir()
	if fail != nil {
		return "", errors.New(fail.Msg)
	}
	if dir != "" {
		return dir, nil
	}
	if launch {
		dir, fail := ensureScribeWorkdir()
		if fail != nil {
			return "", errors.New(fail.Msg)
		}
		return dir, nil
	}
	dir, ok := scribeWorkdir()
	if !ok {
		return "", errors.New("cannot find the default Steward workdir")
	}
	return dir, nil
}

func setStewardChoiceDir(c *stewardAlternative, raw string) error {
	c.Dir = strings.TrimSpace(raw)
	c.CustomDir = c.Dir != ""
	dir, err := stewardChoiceDir(*c, false)
	if err != nil {
		return err
	}
	c.Dir = dir
	return nil
}

func stewardChoiceView(cfg *config.Config, choices []stewardAlternative) map[string]any {
	saved := slices.Clone(choices)
	agents := map[string]stewardAlternative{}
	checks := map[string]stewardCheck{}
	var active *stewardAlternative
	add := func(id string) stewardAlternative {
		if a, ok := agents[id]; ok {
			return a
		}
		a := stewardAgentInfo(id)
		agents[id] = a
		return a
	}
	roster := stewardRosterView()
	for _, seat := range roster {
		a := add(seat.AgentID)
		if seat.Seat == "active" {
			a.Alias = cfg.StewardName()
			active = &a
		}
	}
	defaultDir, defaultErr := stewardChoiceDir(stewardAlternative{}, false)
	for i, c := range choices {
		if c.AgentID != "" {
			a := add(c.AgentID)
			a.ID = c.ID
			if a.Name == "" {
				a.Name = c.Name
			}
			if a.Profile == "" {
				a.Profile = c.Profile
			}
			choices[i] = a
		} else {
			dir, err := defaultDir, defaultErr
			if c.CustomDir {
				dir, err = resolveStewardDir(c.Dir)
			}
			if err == nil || !c.CustomDir {
				choices[i].Dir = dir
			}
			if err == nil {
				_, err = checkedAlternativeProfile(c)
			}
			if err != nil {
				choices[i].Error = err.Error()
			}
		}
	}
	stewardChecks.Lock()
	checked := make([]string, 0, len(stewardChecks.byAgent))
	for id := range stewardChecks.byAgent {
		checked = append(checked, id)
	}
	stewardChecks.Unlock()
	for _, id := range checked {
		conv, err := db.CurrentConvForAgent(id)
		if err == nil && conv != "" {
			checks[id] = currentStewardCheck(conv, id)
		}
	}
	decorateStewardRemovals(saved, choices, agents)
	return map[string]any{"roster": roster, "default_dir": defaultDir, "active": active, "agents": agents, "alternatives": choices, "checks": checks}
}

func checkedAlternativeProfile(c stewardAlternative) (*db.SpawnProfile, error) {
	p, err := db.GetSpawnProfileByID(c.ProfileID)
	if err != nil {
		return nil, err
	}
	if p == nil || p.Name != c.Profile || p.Harness != c.Harness {
		return nil, errors.New("the saved spawn profile changed or was removed; choose it again")
	}
	if p.Disabled {
		return nil, errors.New("the saved spawn profile is disabled")
	}
	if p.Harness == "" || p.Harness == harness.ShellName {
		return nil, errors.New("choose a profile with an explicit agent harness")
	}
	if _, err := harness.ResolveSpawnable(p.Harness); err != nil {
		return nil, err
	}
	return p, nil
}

func handleStewardAlternatives(w http.ResponseWriter, r *http.Request) {
	if !requireHuman(w, r, "manage Steward alternatives") {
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
	path, err := stewardChoicesPath()
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	if r.Method == http.MethodDelete {
		if !stewardStartMu.TryLock() {
			writeError(w, 409, "busy", "wait for the pending Steward operation")
			return
		}
		defer stewardStartMu.Unlock()
		scribeSummonMu.Lock()
		defer scribeSummonMu.Unlock()
	}
	stewardChoicesMu.Lock()
	defer stewardChoicesMu.Unlock()
	choices, err := readStewardChoices(path)
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, 200, stewardChoiceView(cfg, choices))
		return
	}
	if r.Method == http.MethodPatch {
		var edit struct {
			Dir *string `json:"dir"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&edit); err != nil || edit.Dir == nil {
			writeError(w, 400, "dir", "supply a directory or an empty string for the default")
			return
		}
		for i, c := range choices {
			if c.ID != r.PathValue("id") {
				continue
			}
			if c.AgentID != "" {
				writeError(w, 409, "bound", "edit the existing agent instead")
				return
			}
			if err := setStewardChoiceDir(&choices[i], *edit.Dir); err != nil {
				writeError(w, 422, "dir", err.Error())
				return
			}
			if err := writeStewardChoices(path, choices); err != nil {
				writeError(w, 500, "io", err.Error())
				return
			}
			writeJSON(w, 200, choices[i])
			return
		}
		writeError(w, 404, "alternative", "saved alternative not found")
		return
	}
	if r.Method == http.MethodDelete {
		for i, c := range choices {
			if c.ID != r.PathValue("id") {
				continue
			}
			// A saved launch can become bound after an older browser drew it.
			seat, err := removableStewardSeat(c.AgentID)
			if err != nil || seat.AgentID != "" || (c.AgentID != "" && c.ProfileID != 0) {
				writeError(w, 409, "bound", "refresh the roster before removing a bound agent")
				return
			}
			if err := writeStewardChoices(path, append(choices[:i], choices[i+1:]...)); err != nil {
				writeError(w, 500, "io", err.Error())
				return
			}
			writeJSON(w, 200, map[string]bool{"removed": true})
			return
		}
		writeError(w, 404, "alternative", "saved alternative not found")
		return
	}
	var in struct {
		Dir     string `json:"dir"`
		Name    string `json:"name"`
		Profile string `json:"profile"`
		AgentID string `json:"agent_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeError(w, 400, "json", err.Error())
		return
	}
	if (in.AgentID == "") == (in.Profile == "") {
		writeError(w, 400, "alternative", "choose a profile or an existing agent")
		return
	}
	c := stewardAlternative{ID: rand.Text(), Name: strings.TrimSpace(in.Name), AgentID: in.AgentID}
	if in.AgentID != "" {
		if in.Dir != "" {
			writeError(w, 400, "dir", "an existing agent keeps its own directory")
			return
		}
		if _, ok := stewardCandidate(w, in.AgentID); !ok {
			return
		}
		c = stewardAgentInfo(in.AgentID)
		c.ID = rand.Text()
	} else {
		if c.Name == "" || !agentwire.IsValidSpawnName(c.Name) {
			writeError(w, 400, "name", "choose a valid agent name")
			return
		}
		p, err := db.ResolveSpawnProfile(in.Profile)
		if err != nil {
			writeError(w, 500, "profile", err.Error())
			return
		}
		if p == nil {
			writeError(w, 404, "profile", "unknown profile")
			return
		}
		c.CreatedAt = time.Now().UTC().Format(time.RFC3339)
		c.Profile, c.ProfileID, c.Harness = p.Name, p.ID, p.Harness
		if _, err := checkedAlternativeProfile(c); err != nil {
			writeError(w, 400, "profile", err.Error())
			return
		}
		if err := setStewardChoiceDir(&c, in.Dir); err != nil {
			writeError(w, 422, "dir", err.Error())
			return
		}
	}
	for _, old := range choices {
		if (c.AgentID != "" && c.AgentID == old.AgentID) || strings.EqualFold(old.Name, c.Name) {
			writeError(w, 409, "duplicate", "this alternative is already saved")
			return
		}
	}
	if err := writeStewardChoices(path, append(choices, c)); err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	writeJSON(w, 201, c)
}

// Start is deliberately separate from both the paid reply check and the
// operator's handover. Never summon a scribe or join the privileged group.
func handleStewardStart(w http.ResponseWriter, r *http.Request) {
	if !requireHuman(w, r, "start a Steward alternative") {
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
		ID      string `json:"id"`
		AgentID string `json:"agent_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		writeError(w, 400, "json", err.Error())
		return
	}
	if (input.ID == "") == (input.AgentID == "") {
		writeError(w, 400, "alternative", "choose a saved alternative or a roster agent")
		return
	}
	id, err := startStewardChoice(input.ID, input.AgentID)
	if err != nil {
		writeError(w, 409, "start", err.Error())
		return
	}
	writeJSON(w, 200, stewardAgentInfo(id))
}

// Serialise double-clicks, including launches whose browser request is lost.
// A single launch can take a while, so readers should not wait on it.
var stewardStartMu sync.Mutex

func startStewardChoice(key, id string) (string, error) {
	if !stewardStartMu.TryLock() {
		return "", errors.New("another alternative is starting; check its status before trying again")
	}
	defer stewardStartMu.Unlock()
	path, err := stewardChoicesPath()
	if err != nil {
		return "", err
	}
	stewardChoicesMu.Lock()
	choices, err := readStewardChoices(path)
	if err != nil {
		stewardChoicesMu.Unlock()
		return "", err
	}
	var choice stewardAlternative
	for _, c := range choices {
		if (key != "" && c.ID == key) || (id != "" && c.AgentID == id) {
			choice = c
			break
		}
	}
	stewardChoicesMu.Unlock()
	if choice.ID != "" && choice.AgentID == "" {
		return launchStewardChoice(path, choice)
	}
	if choice.ID != "" {
		id = choice.AgentID
	} else {
		found := false
		for _, seat := range stewardRosterView() {
			if seat.AgentID == id {
				found = true
				break
			}
		}
		if !found {
			return "", errors.New("save this local agent before starting it")
		}
	}
	conv, err := db.CurrentConvForAgent(id)
	if err != nil || conv == "" {
		return "", errors.New(stewardMissingLaunch(id))
	}
	if refusal := stewardRefusal(conv, id, harnessForConv(conv)); refusal != "" {
		return "", errors.New(refusal)
	}
	if probeConvAlive(conv) {
		return id, nil
	}
	if refuse := db.IsExternalStewardConv(conv); refuse {
		return "", errors.New("external steward")
	}
	res := resumeOneConvLocked(conv, resumeOptions{StartFolder: startFolderAnswer{Person: true}})
	if res.Action != "resumed" && res.Action != "skipped:already_online" {
		return "", fmt.Errorf("could not resume: %s %s", res.Action, res.Detail)
	}
	return id, nil
}

func launchStewardChoice(path string, c stewardAlternative) (string, error) {
	profile, err := checkedAlternativeProfile(c)
	if err != nil {
		return "", err
	}
	if !agentwire.IsValidSpawnName(c.Name) {
		return "", errors.New("invalid saved agent name")
	}
	cwd, err := stewardChoiceDir(c, true)
	if err != nil {
		return "", err
	}
	// Use the ordinary named profile and node defaults. An empty scope
	// supplies only the workdir for planning. Never enroll in a group.
	plan, kind, detail := planManagedSpawn(&db.AgentGroup{DefaultCwd: cwd}, profile.Name, nil, "", "steward-alternative", uniqueScribeName(c.Name), "", nil)
	if plan == nil {
		return "", fmt.Errorf("%s: %s", kind, detail)
	}
	if plan.params.managedProfile == nil || plan.params.managedProfile.ID != profile.ID || plan.params.Harness != profile.Harness {
		return "", errors.New("spawn profile changed during launch")
	}
	if denial := fixedWorkdirDenial(plan.params.EffectiveSandbox, cwd); denial != "" {
		return "", errors.New(denial)
	}
	plan.group = nil
	plan.params.Async = false
	plan.params.retainStartedIdentity = true
	plan.params.AgentID = db.NewAgentID()
	// Bind the durable identity before starting the process. A lost HTTP
	// response or a delayed enrollment must never create a second candidate.
	stewardChoicesMu.Lock()
	choices, err := readStewardChoices(path)
	if err == nil {
		err = errors.New("the saved alternative changed")
		for i, old := range choices {
			if old == c {
				choices[i].AgentID = plan.params.AgentID
				err = writeStewardChoices(path, choices)
				break
			}
		}
	}
	stewardChoicesMu.Unlock()
	if err != nil {
		return "", err
	}
	if !trustsTooWide(cwd) {
		seedScribeDirTrust(harnessOrDefault(plan.params.Harness), cwd)
	}
	out, fail := plan.launch()
	if fail != nil {
		if fail.Kind != core.SpawnUnconfirmedKind {
			stewardChoicesMu.Lock()
			defer stewardChoicesMu.Unlock()
			current, readErr := readStewardChoices(path)
			if readErr != nil {
				return "", readErr
			}
			for i, entry := range current {
				if entry.ID == c.ID && entry.AgentID == plan.params.AgentID {
					current[i] = c
					if err := writeStewardChoices(path, current); err != nil {
						return "", err
					}
				}
			}
		}
		return "", errors.New(fail.Msg)
	}
	if out.AgentID != plan.params.AgentID {
		return "", errors.New("launch identity not confirmed; inspect Groups before retrying")
	}
	return out.AgentID, nil
}

func describeStewardChoice(c *auditCtx) {
	var body struct {
		ID      string `json:"id"`
		AgentID string `json:"agent_id"`
		Profile string `json:"profile"`
		Name    string `json:"name"`
	}
	_ = json.Unmarshal(c.body, &body)
	c.fields.Detail = auditClip(strings.TrimSpace(strings.Join([]string{body.ID, body.AgentID, body.Profile, body.Name}, " ")), auditDetailMax)
}
