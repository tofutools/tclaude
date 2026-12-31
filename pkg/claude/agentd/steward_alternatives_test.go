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
	case "remove":
		handleStewardRemove(w, r)
	case "start":
		handleStewardStart(w, r)
	default:
		if method == "DELETE" || method == "PATCH" {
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
	actor, err := db.GetAgent(id)
	require.NoError(t, err)
	require.Equal(t, actor.CreatedAt.UTC().Format(time.RFC3339), choice.CreatedAt)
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
	_, err = time.Parse(time.RFC3339, c.CreatedAt)
	require.NoError(t, err)
	require.Empty(t, c.AgentID)
	fallback, ok := scribeWorkdir()
	require.True(t, ok)
	require.Equal(t, fallback, c.Dir)
	require.False(t, c.CustomDir)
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

func TestStewardAlternativesEditDirectoryBeforeLaunch(t *testing.T) {
	setupTestDB(t)
	_, err := db.CreateSpawnProfile(&db.SpawnProfile{Name: "local", Harness: harness.CodexName})
	require.NoError(t, err)
	cfg, err := config.Load()
	require.NoError(t, err)
	parent := t.TempDir()
	selected, err := filepath.EvalSymlinks(parent)
	require.NoError(t, err)
	link := filepath.Join(t.TempDir(), "work")
	require.NoError(t, os.Symlink(selected, link))
	cfg.Steward = &config.StewardConfig{Dir: link}
	require.NoError(t, config.Save(cfg))
	refused := alternativeCall(t, "POST", "alternatives", `{"name":"bad","profile":"local","dir":"relative"}`)
	require.Equal(t, 422, refused.Code, refused.Body.String())
	rec := alternativeCall(t, "POST", "alternatives", `{"name":"new","profile":"local"}`)
	require.Equal(t, 201, rec.Code, rec.Body.String())
	var c stewardAlternative
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &c))
	require.Equal(t, selected, c.Dir)
	view := func() stewardAlternative {
		rec := alternativeCall(t, "GET", "alternatives", "")
		require.Equal(t, 200, rec.Code, rec.Body.String())
		var data struct {
			DefaultDir string               `json:"default_dir"`
			Rows       []stewardAlternative `json:"alternatives"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &data))
		require.Len(t, data.Rows, 1)
		if cfg.Steward.Dir == link {
			require.Equal(t, selected, data.DefaultDir)
		}
		require.Equal(t, c.ID, data.Rows[0].ID)
		return data.Rows[0]
	}
	edit := func(dir string, status int) {
		body, err := json.Marshal(map[string]string{"dir": dir})
		require.NoError(t, err)
		rec := alternativeCall(t, "PATCH", "alternatives/"+c.ID, string(body))
		require.Equal(t, status, rec.Code, rec.Body.String())
	}
	edit("relative", 422)
	file := filepath.Join(selected, "file")
	require.NoError(t, os.WriteFile(file, []byte("keep"), 0600))
	edit(file, 422)
	edit(filepath.Join(selected, "missing"), 422)
	require.Equal(t, selected, view().Dir)
	override := t.TempDir()
	resolved, err := filepath.EvalSymlinks(override)
	require.NoError(t, err)
	edit(override, 200)
	require.True(t, view().CustomDir)
	require.Equal(t, resolved, view().Dir)
	// An unbound choice follows the current default only when its override is cleared.
	cfg.Steward.Dir = filepath.Join(selected, "missing")
	require.NoError(t, config.Save(cfg))
	require.Equal(t, resolved, view().Dir)
	edit("", 422)
	require.DirExists(t, resolved)
	cfg.Steward.Dir = selected
	require.NoError(t, config.Save(cfg))
	edit("", 200)
	require.False(t, view().CustomDir)
	require.Equal(t, selected, view().Dir)
	require.DirExists(t, resolved)
	require.FileExists(t, file)
	require.NoDirExists(t, filepath.Join(selected, "missing"))
}

func TestStewardRemoveRequiresHumanAndSelection(t *testing.T) {
	setupTestDB(t)
	req := httptest.NewRequest("POST", "/api/steward/remove", strings.NewReader("{}"))
	out := httptest.NewRecorder()
	handleStewardRemove(out, AsAgentPeer(req, "conv-not-operator"))
	require.Equal(t, 403, out.Code)
	require.Equal(t, 400, alternativeCall(t, "POST", "remove", `{"agent_id":"id"}`).Code)
}

func TestStewardRemoveUnenrolledChoice(t *testing.T) {
	setupTestDB(t)
	_, err := db.Open()
	require.NoError(t, err)
	path, err := stewardChoicesPath()
	require.NoError(t, err)
	saved := stewardAlternative{ID: "saved", AgentID: "agt_00000000000000000000000000000001", Name: "Astra"}
	require.NoError(t, writeStewardChoices(path, []stewardAlternative{saved}))
	var view struct {
		Alternatives []stewardAlternative `json:"alternatives"`
	}
	rec := alternativeCall(t, "GET", "alternatives", "")
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	require.Len(t, view.Alternatives, 1)
	entry := view.Alternatives[0]
	require.Equal(t, saved.Name, entry.Name)
	require.NotEmpty(t, entry.RemovalToken)
	body, err := json.Marshal(stewardRemoval{ID: saved.ID, AgentID: saved.AgentID, Token: entry.RemovalToken})
	require.NoError(t, err)
	rec = alternativeCall(t, "POST", "remove", string(body))
	require.Equal(t, 200, rec.Code, rec.Body.String())
}
