package agentd

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

func alternativeCall(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := asDashboardHumanPeer(httptest.NewRequest(method, "/api/steward/"+path, strings.NewReader(body)))
	w := httptest.NewRecorder()
	switch path {
	case "check":
		handleStewardCheck(w, r)
	case "start":
		handleStewardStart(w, r)
	default:
		if method == "DELETE" {
			r.SetPathValue("id", strings.TrimPrefix(path, "alternatives/"))
		}
		handleStewardAlternatives(w, r)
	}
	return w
}

func TestStewardAlternativesSaveAndForgetLocalAgent(t *testing.T) {
	setupTestDB(t)
	id, err := db.AllocateAgent("conv-steward-alternative", "cli")
	require.NoError(t, err)
	body := `{"agent_id":"` + id + `"}`
	w := alternativeCall(t, "POST", "alternatives", body)
	require.Equal(t, 201, w.Code, w.Body.String())
	var choice stewardAlternative
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &choice))
	require.Equal(t, id, choice.AgentID)
	require.NotEmpty(t, choice.ID)
	require.Equal(t, 409, alternativeCall(t, "POST", "alternatives", body).Code)
	w = alternativeCall(t, "GET", "alternatives", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), choice.ID)
	require.Equal(t, 409, alternativeCall(t, "POST", "check", body).Code)
	require.Equal(t, 200, alternativeCall(t, "DELETE", "alternatives/"+choice.ID, "").Code)
	require.NotContains(t, alternativeCall(t, "GET", "alternatives", "").Body.String(), id)
	conv, err := db.CurrentConvForAgent(id)
	require.NoError(t, err)
	require.Equal(t, "conv-steward-alternative", conv)
	seat, err := db.ActiveStewardAgent()
	require.NoError(t, err)
	require.Empty(t, seat)
}

func TestStewardAlternativesPlanLocalProfile(t *testing.T) {
	setupTestDB(t)
	id, err := db.CreateSpawnProfile(&db.SpawnProfile{Name: "local-codex", Harness: harness.CodexName})
	require.NoError(t, err)
	w := alternativeCall(t, "POST", "alternatives", `{"name":"astra","profile":"local-codex"}`)
	require.Equal(t, 201, w.Code, w.Body.String())
	var c stewardAlternative
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &c))
	require.Equal(t, id, c.ProfileID)
	require.Empty(t, c.AgentID)
	require.NoDirExists(t, c.Dir)
	require.NotEmpty(t, config.DataDir())
	require.NoError(t, os.MkdirAll(c.Dir, 0700))
	plan, _, reason := planManagedSpawn(&db.AgentGroup{DefaultCwd: c.Dir}, c.Profile, nil, "", "steward-alternative", c.Name, "", nil)
	require.NotNil(t, plan, reason)
	require.Equal(t, harness.CodexName, plan.params.Harness)
	require.Equal(t, c.Dir, plan.params.Cwd)
	require.Equal(t, id, plan.params.managedProfile.ID)
	require.Empty(t, stewardConvs())
	p, err := db.GetSpawnProfileByID(id)
	require.NoError(t, err)
	p.Disabled = true
	require.NoError(t, db.UpdateSpawnProfile(p))
	_, err = checkedAlternativeProfile(c)
	require.Error(t, err)
}

func TestStewardReadinessRequiresCurrentReply(t *testing.T) {
	setupTestDB(t)
	msg := &db.AgentMessage{ID: 91, ToAgent: "agt_fixture", ToConv: "conv-fixture"}
	require.Equal(t, "unchecked", stewardReadiness(msg.ToConv, msg.ToAgent))
	require.Empty(t, stewardReadinessStamp(msg.ToConv, msg.ToAgent))
	c := stewardCheck{State: "waiting", ExpiresAt: time.Now().Add(time.Minute), session: "current", message: 91, answer: "ready nonce"}
	stewardChecks.Lock()
	stewardChecks.byAgent[msg.ToAgent] = c
	stewardChecks.Unlock()
	t.Cleanup(func() { stewardChecks.Lock(); defer stewardChecks.Unlock(); delete(stewardChecks.byAgent, msg.ToAgent) })
	require.False(t, recordStewardAnswer(msg, c.answer, "old"))
	require.False(t, recordStewardAnswer(msg, "ready", "current"))
	msg.ID = 88
	require.False(t, recordStewardAnswer(msg, c.answer, "current"))
	msg.ID = 91
	require.True(t, recordStewardAnswer(msg, c.answer, "current"))
	stewardChecks.Lock()
	valid := stewardChecks.byAgent[msg.ToAgent]
	c.ExpiresAt = time.Now().Add(-time.Second)
	stewardChecks.byAgent[msg.ToAgent] = c
	stewardChecks.Unlock()
	require.Equal(t, "expired", stewardReadiness(msg.ToConv, msg.ToAgent))
	require.Empty(t, stewardReadinessStamp(msg.ToConv, msg.ToAgent), "an expired check cannot authorize a preview")
	require.Equal(t, "ready", valid.State)
	require.False(t, recordStewardAnswer(msg, c.answer, "current"))
}

func TestStewardAlternativesStorage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "saved.json")
	rows := []stewardAlternative{{ID: "choice", Name: "astra", Profile: "codex"}}
	require.NoError(t, writeStewardChoices(p, rows))
	info, err := os.Stat(p)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	saved, err := readStewardChoices(p)
	require.NoError(t, err)
	require.Equal(t, rows, saved)
}
