package agentd

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

type stewardRemoval struct {
	ID      string `json:"id"`
	AgentID string `json:"agent_id"`
	Token   string `json:"removal_token"`
}

// A saved choice and a standby may represent the same agent. Bind the
// confirmation to both records, even if the UI rendered only one row.
func reviewStewardRemoval(saved stewardAlternative, agent stewardAlternative) (string, db.StewardRosterEntry, error) {
	seat, err := removableStewardSeat(agent.AgentID)
	if err != nil {
		return "", seat, err
	}
	if saved.ID == "" && seat.AgentID == "" {
		return "", seat, errors.New("this entry is no longer on the roster")
	}
	if agent.Name == "" {
		agent.Name = saved.Name
	}
	if agent.AgentID == "" {
		agent.Dir = saved.Dir
	}
	conv, err := db.CurrentConvForAgent(agent.AgentID)
	if err != nil {
		return "", seat, err
	}
	raw, err := json.Marshal([]any{saved, seat, conv, agent.Name, agent.Dir, agent.Online})
	if err != nil {
		return "", seat, err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), seat, nil
}

// Personal permissions belong to the agent. Role grants and inherited sudo
// must be cleaned up before the operator loses the roster's cleanup action.
func removableStewardSeat(id string) (db.StewardRosterEntry, error) {
	var seat db.StewardRosterEntry
	if id == "" {
		return seat, nil
	}
	rows, err := db.ListStewardRoster()
	if err != nil {
		return seat, err
	}
	for _, row := range rows {
		if row.AgentID == id {
			if row.Seat != db.StewardSeatStandby {
				return seat, errors.New("switch to another Steward before removing the current one")
			}
			seat = row
		}
	}
	held, err := db.ListStewardOfferedPermissions(id)
	if err != nil {
		return seat, err
	}
	if held[db.StewardRecordOpened] {
		return seat, errors.New("stand down or clean up this agent’s Steward access first")
	}
	conv, err := db.CurrentConvForAgent(id)
	if err != nil {
		return seat, err
	}
	if conv == "" {
		pending, err := db.GetPendingSpawnByAgentID(id)
		if err != nil {
			return seat, err
		}
		if pending != nil {
			return seat, errors.New("wait for the launch to finish before removing this entry")
		}
		return seat, nil
	}
	if slices.Contains(stewardConvs(), conv) {
		return seat, errors.New("stand down this Steward before removing it")
	}
	if db.IsExternalStewardConv(conv) {
		return seat, errors.New("an external Steward is managed separately")
	}
	demotion, err := readStewardDemotion(conv, id)
	if err != nil {
		return seat, err
	}
	if len(demotion.Loses) > 0 {
		return seat, errors.New("clean up the remaining Steward grants before removing this agent")
	}
	return seat, nil
}

func decorateStewardRemovals(savedChoices, choices []stewardAlternative, agents map[string]stewardAlternative) {
	set := func(row *stewardAlternative, saved stewardAlternative) {
		token, _, err := reviewStewardRemoval(saved, *row)
		if err != nil {
			row.RemovalError = err.Error()
			return
		}
		row.RemovalToken = token
	}
	for i, c := range choices {
		set(&choices[i], savedChoices[i])
		if c.AgentID != "" {
			a := agents[c.AgentID]
			a.ID = c.ID
			a.RemovalToken, a.RemovalError = choices[i].RemovalToken, choices[i].RemovalError
			agents[c.AgentID] = a
		}
	}
	for id, a := range agents {
		if a.ID == "" {
			set(&a, stewardAlternative{})
			agents[id] = a
		}
	}
}

func handleStewardRemove(w http.ResponseWriter, r *http.Request) {
	if !requireHuman(w, r, "remove a Steward roster entry") {
		return
	}
	var input stewardRemoval
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil || (input.ID == "" && input.AgentID == "") || input.Token == "" {
		writeError(w, 400, "removal", "select a roster entry and confirm its removal")
		return
	}
	if !stewardStartMu.TryLock() {
		writeError(w, 409, "busy", "wait for the pending Steward operation")
		return
	}
	defer stewardStartMu.Unlock()
	scribeSummonMu.Lock()
	defer scribeSummonMu.Unlock()
	stewardChoicesMu.Lock()
	defer stewardChoicesMu.Unlock()
	if err := removeStewardEntry(input); err != nil {
		writeError(w, 409, "removal", err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"removed": true})
}

func removeStewardEntry(input stewardRemoval) error {
	path, err := stewardChoicesPath()
	if err != nil {
		return err
	}
	choices, err := readStewardChoices(path)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(choices, func(c stewardAlternative) bool {
		return (input.ID != "" && c.ID == input.ID) || (input.AgentID != "" && c.AgentID == input.AgentID)
	})
	var saved, agent stewardAlternative
	if idx >= 0 {
		saved = choices[idx]
	}
	if saved.ID != input.ID || (idx >= 0 && saved.AgentID != input.AgentID) {
		return errors.New("the saved entry changed, refresh the roster")
	}
	if input.AgentID != "" {
		agent = stewardAgentInfo(input.AgentID)
	} else {
		agent = saved
	}
	token, seat, err := reviewStewardRemoval(saved, agent)
	if err != nil {
		return err
	}
	if token != input.Token {
		return errors.New("the entry changed, refresh before removing it")
	}
	// Remove the seat first. If the atomic file replacement fails the saved
	// choice still identifies the agent and a refreshed request can finish.
	if seat.AgentID != "" {
		if err := db.RemoveStewardStandby(seat); err != nil {
			return err
		}
	}
	if idx >= 0 {
		if err := writeStewardChoices(path, slices.Delete(choices, idx, idx+1)); err != nil {
			return fmt.Errorf("could not remove the saved choice, refresh and try again: %w", err)
		}
	}
	return nil
}
