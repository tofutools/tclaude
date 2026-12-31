package agentd

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

const stewardCheckSubject = "Steward availability check"

type stewardCheck struct {
	State     string    `json:"state"`
	ExpiresAt time.Time `json:"expires_at"`
	session   string
	message   int64
	answer    string
}

// Only a reply to the operator's challenge counts. Neither a live pane,
// delivery of the question nor a quota estimate proves a model can answer.
// The proof intentionally does not survive a daemon restart.
var stewardChecks = struct {
	sync.Mutex
	byAgent map[string]stewardCheck
}{byAgent: make(map[string]stewardCheck)}

func stewardSession(conv string) string {
	row := pickAliveSession(conv)
	if row == nil {
		return ""
	}
	// SessionStart corrects the wrapper PID to the harness PID in place.
	// The generation survives that correction and rotates on every launch,
	// even when a resume reuses the conversation and session name.
	launch, err := db.GetSessionExitLaunchIdentity(row.ID)
	if err != nil || launch.TmuxSession != row.TmuxSession {
		return ""
	}
	generation := launch.Generation
	if generation == "" {
		// Legacy sessions have no launch binding. Keep the PID guard there.
		generation = fmt.Sprintf("pid:%d", row.PID)
	}
	return fmt.Sprintf("%s/%s/%d/%s", conv, row.ID, row.CreatedAt.UnixNano(), generation)
}

func currentStewardCheck(conv, agentID string) stewardCheck {
	stewardChecks.Lock()
	c, ok := stewardChecks.byAgent[agentID]
	stewardChecks.Unlock()
	if !ok {
		return stewardCheck{State: "unchecked"}
	}
	if !time.Now().Before(c.ExpiresAt) || c.session != stewardSession(conv) {
		c.State = "expired"
	}
	return c
}

func stewardReadiness(conv, agentID string) string {
	return currentStewardCheck(conv, agentID).State
}

func stewardReadinessStamp(conv, agentID string) string {
	c := currentStewardCheck(conv, agentID)
	if c.State != "ready" {
		return ""
	}
	return fmt.Sprintf("%s/%d", c.session, c.message)
}

func answerStewardCheck(orig *db.AgentMessage, body string) bool {
	return recordStewardAnswer(orig, body, stewardSession(orig.ToConv))
}

func recordStewardAnswer(orig *db.AgentMessage, body, session string) bool {
	stewardChecks.Lock()
	defer stewardChecks.Unlock()
	c, ok := stewardChecks.byAgent[orig.ToAgent]
	if !ok || c.message != orig.ID || c.session != session || session == "" || c.answer != body || !time.Now().Before(c.ExpiresAt) {
		return false
	}
	if c.State == "waiting" {
		c.State = "ready"
		c.ExpiresAt = time.Now().UTC().Add(5 * time.Minute)
		stewardChecks.byAgent[orig.ToAgent] = c
	}
	return true
}

func handleStewardCheck(w http.ResponseWriter, r *http.Request) {
	if !requireHuman(w, r, "check Steward readiness") {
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
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		writeError(w, 400, "json", err.Error())
		return
	}
	conv, ok := stewardCandidate(w, input.AgentID)
	if !ok {
		return
	}
	session := stewardSession(conv)
	if session == "" {
		writeError(w, 409, "offline", "start this agent before checking it")
		return
	}
	answer := "ready " + rand.Text()
	msg := &db.AgentMessage{ToConv: conv, Subject: stewardCheckSubject,
		Body: "The operator is checking whether you can respond. This does not change your role. Reply to this inbox message now using tclaude agent reply with its numeric message ID and this exact text: " + answer}
	stewardChecks.Lock()
	defer stewardChecks.Unlock()
	if old := stewardChecks.byAgent[input.AgentID]; old.session == session && old.State == "waiting" && time.Now().Before(old.ExpiresAt) {
		writeJSON(w, http.StatusOK, old)
		return
	}
	mid, err := queueAgentMessage(msg)
	if err != nil {
		writeError(w, 503, "delivery", err.Error())
		return
	}
	c := stewardCheck{State: "waiting", ExpiresAt: time.Now().UTC().Add(2 * time.Minute), session: session, message: mid, answer: answer}
	stewardChecks.byAgent[input.AgentID] = c
	writeJSON(w, http.StatusOK, c)
}

func stewardCandidate(w http.ResponseWriter, id string) (string, bool) {
	if strings.TrimSpace(id) == "" {
		writeError(w, 400, "agent_id", "choose a local agent")
		return "", false
	}
	conv, err := db.CurrentConvForAgent(id)
	if err != nil || conv == "" {
		writeError(w, 404, "agent", "agent not found")
		return "", false
	}
	if refusal := stewardRefusal(conv, id, harnessForConv(conv)); refusal != "" {
		writeError(w, 409, "conflict", refusal)
		return "", false
	}
	return conv, true
}
