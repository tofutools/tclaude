package agentd_test

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// launchedSandbox is the sandbox snapshot the agent's last launch got.
func launchedSandbox(t *testing.T, f *testharness.Flow, convID string) []string {
	t.Helper()
	launched, ok := f.World.SpawnSandboxPolicy(convID)
	require.True(t, ok)
	require.NotNil(t, launched)
	return appliedNames(launched)
}

// An agent in tclaude's sandbox runs under its group's sandbox profile and
// the one it was started with, however it got there, and keeps them over a
// restart.
func TestSandboxProfilesHoldInTclaudesSandbox(t *testing.T) {
	want := []string{"group-env", "explicit-env"}
	for _, harnessName := range []string{"claude", "codex"} {
		for _, from := range []string{"tclaude-layer", "harness-builtin", "resource-only", "off"} {
			for _, running := range []bool{true, false} {
				name := harnessName + " from " + from
				if running {
					name += ", running"
				}
				t.Run(name, func(t *testing.T) {
					f := omissionFixture(t)
					spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "harness": harnessName,
						"sandbox_implementation": from, "sandbox_profile": "explicit-env"})
					// A resource-only launch needs a Linux cgroup, even without limits.
					if from == "resource-only" && runtime.GOOS != "linux" {
						require.Equal(t, http.StatusUnprocessableEntity, spawn.Code, spawn.Raw)
						assert.Equal(t, "sandbox_implementation_unavailable", decodeFailure(t, spawn.Raw).Code)
						return
					}
					require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
					f.SetSessionStatus(spawn.ConvID, session.StatusIdle)
					if from != "tclaude-layer" {
						body := map[string]any{"implementation": "tclaude-layer"}
						if running {
							body["restart"] = true
						} else {
							f.MarkOffline(spawn.TmuxSession)
						}
						got, code, raw := postSandboxAssign(t, f, spawn.ConvID, body)
						require.Equalf(t, http.StatusOK, code, "assign body=%s", raw)
						assert.False(t, got.Omitted, "the answer is about the next start")
						assert.Equal(t, "explicit-env", got.Profile)
						if !running {
							f.AssertResumeSpawned(f.AsHuman().Resume(spawn.ConvID))
						}
					}
					assert.ElementsMatch(t, want, launchedSandbox(t, f, spawn.ConvID))

					row, err := db.FindSessionByConvID(spawn.ConvID)
					require.NoError(t, err)
					f.MarkOffline(row.TmuxSession)
					f.AssertResumeSpawned(f.AsHuman().Resume(spawn.ConvID))
					assert.ElementsMatch(t, want, launchedSandbox(t, f, spawn.ConvID), "a restart keeps them")
				})
			}
		}
	}
}

// Codex's own mode doesn't decide in tclaude's sandbox, also when the spawn
// names it.
func TestSandboxProfilesHoldWhateverCodexsOwnMode(t *testing.T) {
	f := omissionFixture(t)
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "harness": "codex",
		"sandbox_implementation": "tclaude-layer", "sandbox": "danger-full-access"})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	assert.Equal(t, []string{"group-env"}, launchedSandbox(t, f, spawn.ConvID))
}

// Which profiles apply is decided at each start, from the sandbox that the
// agent's record names.
func TestSandboxProfilesApplyFromTheRecordedSandbox(t *testing.T) {
	f := omissionFixture(t)
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "harness": "codex", "sandbox_implementation": "off"})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	agentID := agentIDFor(t, spawn.ConvID)
	require.NoError(t, db.AssignAgentSandboxImplementation(agentID, "tclaude-layer", "danger-full-access", db.AssignedSandboxImplementationSource))
	stored, err := db.AgentEffectiveSandboxConfigForConv(spawn.ConvID)
	require.NoError(t, err)
	require.True(t, stored.ProfilesOmitted && stored.ProfilesOmittedDerived)

	f.MarkOffline(spawn.TmuxSession)
	f.AssertResumeSpawned(f.AsHuman().Resume(spawn.ConvID))
	assert.Equal(t, []string{"group-env"}, launchedSandbox(t, f, spawn.ConvID))
	stored, err = db.AgentEffectiveSandboxConfigForConv(spawn.ConvID)
	require.NoError(t, err)
	assert.False(t, stored.ProfilesOmitted)
}

// "No profiles" that somebody chose stays, in every sandbox.
func TestSandboxProfilesChosenOmissionStays(t *testing.T) {
	for _, harnessName := range []string{"claude", "codex"} {
		for _, from := range []string{"off", "tclaude-layer"} {
			t.Run(harnessName+" from "+from, func(t *testing.T) {
				f := omissionFixture(t)
				spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "harness": harnessName,
					"sandbox_implementation": from, "omit_sandbox_profiles": true})
				require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
				f.MarkOffline(spawn.TmuxSession)
				if from == "off" {
					_, code, raw := postSandboxAssign(t, f, spawn.ConvID, map[string]any{"implementation": "tclaude-layer"})
					require.Equalf(t, http.StatusOK, code, "assign body=%s", raw)
				}
				resumed := resumedSandbox(t, f, spawn)
				assert.True(t, resumed.ProfilesOmitted)
				assert.False(t, resumed.ProfilesOmittedDerived)
				assert.Empty(t, resumed.Applied)
			})
		}
	}
}

// Taking a chosen "no profiles" back brings the group's profile, in the
// request that the dialog's "default" and `sandbox set --no-sandbox-profile`
// send.
func TestSandboxProfilesDefaultEndsAChosenOmission(t *testing.T) {
	for _, harnessName := range []string{"claude", "codex"} {
		for _, body := range []map[string]any{
			{"sandbox_profile": "", "restart": true},
			{"sandbox_profile": "", "restart": true, "implementation": "tclaude-layer"},
		} {
			f := omissionFixture(t)
			spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "harness": harnessName, "sandbox_implementation": "off"})
			require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
			agentID := agentIDFor(t, spawn.ConvID)
			chosen := sandboxpolicy.OmittedProfilesSnapshot()
			require.NoError(t, db.SetAgentEffectiveSandboxConfig(agentID, &chosen))
			f.SetSessionStatus(spawn.ConvID, session.StatusIdle)
			if body["implementation"] == nil {
				_, code, raw := postSandboxAssign(t, f, spawn.ConvID, map[string]any{"implementation": "tclaude-layer", "restart": true})
				require.Equalf(t, http.StatusOK, code, "assign body=%s", raw)
				assert.Empty(t, launchedSandbox(t, f, spawn.ConvID), "the sandbox alone doesn't end it")
				f.SetSessionStatus(spawn.ConvID, session.StatusIdle)
			}
			_, code, raw := postSandboxAssign(t, f, spawn.ConvID, body)
			require.Equalf(t, http.StatusOK, code, "assign body=%s", raw)
			assert.Equal(t, []string{"group-env"}, launchedSandbox(t, f, spawn.ConvID))
		}
	}
}

// What an agent starts keeps the folders closed that are closed to the agent,
// also when the agent's record is from a start in another sandbox.
func TestSandboxProfilesChildKeepsItsParentsClosedFolder(t *testing.T) {
	for _, parentHarness := range []string{"claude", "codex"} {
		for _, from := range []string{"tclaude-layer", "off", "off, then off for now"} {
			for _, by := range []string{"group", "own profile"} {
				t.Run(parentHarness+" from "+from+", closed by "+by, func(t *testing.T) {
					t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
					f := newFlow(t)
					f.HaveGroup("crew")
					closed := filepath.Join(testutil.CanonicalTempDir(t), "closed")
					require.NoError(t, os.Mkdir(closed, 0o755))
					_, err := db.CreateSandboxProfile(&db.SandboxProfile{Name: "closes",
						Filesystem: []db.SandboxFilesystemGrant{{Path: closed, Access: sandboxpolicy.AccessDeny}}})
					require.NoError(t, err)
					first, _, forNow := strings.Cut(from, ", then ")
					body := map[string]any{"name": "parent", "harness": parentHarness, "sandbox_implementation": first}
					if by == "group" {
						_, err = db.SetAgentGroupSandboxProfile("crew", "closes")
						require.NoError(t, err)
					} else {
						body["sandbox_profile"] = "closes"
					}
					parent := f.AsHuman().SpawnWith("crew", body)
					require.Equalf(t, http.StatusOK, parent.Code, "spawn body=%s", parent.Raw)
					if first == "off" && !forNow {
						mode := map[string]string{"claude": "off", "codex": "danger-full-access"}[parentHarness]
						require.NoError(t, db.AssignAgentSandboxImplementation(agentIDFor(t, parent.ConvID), "tclaude-layer", mode, db.AssignedSandboxImplementationSource))
					}
					if forNow {
						f.SetSessionStatus(parent.ConvID, session.StatusIdle)
						_, code, raw := postSandboxAssign(t, f, parent.ConvID, map[string]any{"implementation": "tclaude-layer", "restart": true})
						require.Equalf(t, http.StatusOK, code, "assign body=%s", raw)
						recorded := sandboxpolicy.DerivedOmittedProfilesSnapshot()
						require.NoError(t, db.SetAgentEffectiveSandboxConfig(agentIDFor(t, parent.ConvID), &recorded))
						f.SetSessionStatus(parent.ConvID, session.StatusIdle)
						rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodPost,
							"/api/agents/"+parent.AgentID+"/sandbox-restart", map[string]any{"action": "unlock"}))
						require.Equalf(t, http.StatusOK, rec.Code, "unlock body=%s", rec.Body)
					}
					require.NoError(t, db.GrantAgentPermission(parent.ConvID, agentd.PermGroupsMembersSpawn, "test"))

					child := f.AsAgent(parent.ConvID).SpawnWith("crew", map[string]any{"name": "child", "harness": "codex",
						"sandbox_implementation": "tclaude-layer", "sandbox": "danger-full-access"})
					require.Equalf(t, http.StatusOK, child.Code, "spawn body=%s", child.Raw)
					launched, ok := f.World.SpawnSandboxPolicy(child.ConvID)
					require.True(t, ok)
					assert.Contains(t, launched.Effective.Filesystem, sandboxpolicy.FilesystemGrant{Path: closed, Access: sandboxpolicy.AccessDeny})
				})
			}
		}
	}
}

// A clone runs under the profiles that a restart of its source would, or
// those of the group it joins.
func TestSandboxProfilesHoldForAClone(t *testing.T) {
	for _, harnessName := range []string{"claude", "codex"} {
		for _, joins := range []string{"", "other"} {
			t.Run(harnessName+" joins "+joins, func(t *testing.T) {
				f := omissionFixture(t)
				f.HaveGroup("other")
				_, err := db.CreateSandboxProfile(&db.SandboxProfile{Name: "other-env",
					Environment: []db.SandboxEnvironmentEntry{{Name: "OTHER", Value: "yes"}}})
				require.NoError(t, err)
				_, err = db.SetAgentGroupSandboxProfile("other", "other-env")
				require.NoError(t, err)
				spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "harness": harnessName, "sandbox_implementation": "off"})
				require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
				mode := map[string]string{"claude": "off", "codex": "danger-full-access"}[harnessName]
				require.NoError(t, db.AssignAgentSandboxImplementation(agentIDFor(t, spawn.ConvID), "tclaude-layer", mode, db.AssignedSandboxImplementationSource))

				body, want := map[string]any{"no_copy_conv": true}, "group-env"
				if joins != "" {
					body["group"], want = joins, "other-env"
				}
				clone := f.CloneWith(spawn.ConvID, body)
				require.Equalf(t, http.StatusOK, clone.Code, "clone body=%s", clone.Raw)
				assert.Equal(t, []string{want}, launchedSandbox(t, f, clone.NewConv))
			})
		}
	}
}

// A template's member runs under the profiles that its sandbox carries, also
// when a spawn profile names that sandbox.
func TestSandboxProfilesHoldForATemplatesMember(t *testing.T) {
	for implementation, want := range map[string][]string{"tclaude-layer": {"group-env"}, "off": nil} {
		f := omissionFixture(t)
		_, err := db.CreateSpawnProfile(&db.SpawnProfile{Name: "boxed", Harness: "codex", SandboxImplementation: implementation})
		require.NoError(t, err)
		require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates", map[string]any{"name": "team",
			"agents": []map[string]any{{"name": "scout", "role": "scout", "harness": "codex",
				"sandbox": "danger-full-access", "spawn_profile": "boxed"}}}).Code)
		rec := humanReq(t, f, http.MethodPost, "/v1/templates/team/reinforce", map[string]any{"group_name": "crew"})
		require.Equalf(t, http.StatusCreated, rec.Code, "reinforce: %s", rec.Body.String())
		assert.ElementsMatch(t, want, launchedSandbox(t, f, memberByRole(t, "crew", "scout")), implementation)
	}
}
