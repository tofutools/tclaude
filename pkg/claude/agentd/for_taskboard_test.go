package agentd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/taskboardseam"
)

// An entry that nobody handed in is named, and serve doesn't start.
func TestForTaskboard_WhatIsMissingIsNamed(t *testing.T) {
	require.NoError(t, checkTaskboard(), "a test program hands both lists in")
	was := theTaskboard
	t.Cleanup(func() { theTaskboard = was })
	theTaskboard.Machines.Redact = nil
	theTaskboard.Missing = func() []string {
		lacks := ForTaskboard()
		lacks.Rights.PassesOptionsLock = nil
		return taskboardseam.Missing(lacks)
	}
	err := CheckFiles()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Machines.Redact")
	assert.Contains(t, err.Error(), "for the task board: Rights.PassesOptionsLock")

	theTaskboard.Missing = nil
	assert.ErrorContains(t, CheckFiles(), "Missing")
}

// Who a linked machine is to the board: one that came by a grant is itself, with its operator or its
// agent; one with unrestricted trust is this machine's operator with its name attached.
func TestForTaskboard_MachineBehindARequest(t *testing.T) {
	of := func(values map[any]any) taskboardseam.Machine {
		ctx := context.Background()
		for k, v := range values {
			ctx = context.WithValue(ctx, k, v)
		}
		return taskboardMachineOf(httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx))
	}
	assert.Equal(t, taskboardseam.Machine{}, of(nil), "nobody: a caller here")
	assert.Equal(t, taskboardseam.Machine{ID: "m", Author: "Ann", Principal: "peer:m", Granted: true},
		of(map[any]any{peerGrantKey{}: &peerGrantAuthority{peer: "m", author: "Ann", principal: "peer:m", operator: true}}))
	assert.Equal(t, taskboardseam.Machine{ID: "m", Author: "bot", Agent: true, Granted: true},
		of(map[any]any{peerGrantKey{}: &peerGrantAuthority{peer: "m", author: "bot"}}), "an agent there, also without a principal")
	assert.Equal(t, taskboardseam.Machine{ID: "m", Author: "Ann", Principal: "peer:m"},
		of(map[any]any{taskboardPeerIDKey{}: "m", taskboardPeerAuthorKey{}: "Ann", taskboardPeerPrincipalKey{}: "peer:m"}))
	assert.Equal(t, taskboardseam.Machine{ID: "m", Author: "bot", Principal: "peer:m/agent:agt_1", Agent: true},
		of(map[any]any{taskboardPeerIDKey{}: "m", taskboardPeerAuthorKey{}: "bot", taskboardPeerPrincipalKey{}: "peer:m/agent:agt_1"}))
}

// A grant that covers every group lets an agent past the writer lock for tasks, not for the options.
func TestForTaskboard_LockAsksTwoQuestions(t *testing.T) {
	setupTestDB(t)
	g := &db.AgentGroup{ID: 1, Name: "crew"}
	rights := ForTaskboard().Rights
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	require.NoError(t, db.GrantAgentPermission("conv-1", PermTaskboardWrite, "test"))
	require.NoError(t, db.GrantAgentPermission("conv-1", PermTaskboardOptionsWrite, "test"))
	assert.True(t, rights.PassesLock(r, "conv-1", PermTaskboardWrite, g))
	assert.False(t, rights.PassesOptionsLock(r, "conv-1", PermTaskboardOptionsWrite, g))
	assert.False(t, rights.PassesLock(r, "conv-2", PermTaskboardWrite, g), "no grant")

	require.NoError(t, db.GrantAgentPermissionWithScope("conv-3", PermTaskboardOptionsWrite, `{"group":["crew"]}`, "test"))
	assert.True(t, rights.PassesOptionsLock(r, "conv-3", PermTaskboardOptionsWrite, g), "it names the group")
	assert.False(t, rights.PassesOptionsLock(r, "conv-3", PermTaskboardOptionsWrite, &db.AgentGroup{ID: 2, Name: "other"}))
}
