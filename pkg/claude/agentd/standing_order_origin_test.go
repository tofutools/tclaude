package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/hookevents"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

func standingHookPane(t *testing.T, harnessName string) (string, string, string, int64) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	db.ResetForTest()
	cleanupAgentdTestDB(t)
	previousTmux := clcommon.Default
	clcommon.Default = &commandRecordingTmux{}
	t.Cleanup(func() { clcommon.Default = previousTmux })

	const sessionID = "spwn-hook-standing-origin"
	const convID = "conv-hook-standing-origin"
	agentID, _, err := db.EnsureAgentForConv(convID, "test")
	require.NoError(t, err)
	require.NoError(t, session.SaveSessionState(&session.SessionState{
		ID: sessionID, TmuxSession: sessionID, ConvID: convID,
		Harness: harnessName, Status: session.StatusIdle,
	}))
	groupID, err := db.CreateAgentGroup("hook-origin-team", "")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{
		GroupID: groupID, ConvID: convID,
	}))
	return sessionID, convID, agentID, groupID
}

func TestHookHarnessNudgeCarriesTrustedOriginThroughTurn(t *testing.T) {
	sessionID, convID, agentID, groupID := standingHookPane(t, harness.DefaultName)
	var err error
	for name, event := range map[string]string{
		"prompt-loop": db.StandingTriggerUserPrompt,
		"tool-loop":   db.StandingTriggerToolBefore,
	} {
		_, err = db.InsertStandingOrder(&db.StandingOrder{
			Name: name, TargetKind: db.StandingTargetGroup, GroupID: groupID,
			Summary:      "must not trigger from the reminder turn",
			TriggerEvent: event, Timing: db.StandingTimingSameContinuation,
			Cadence: db.StandingCadenceAlways, Enabled: true,
		})
		require.NoError(t, err)
	}
	_, err = db.InsertStandingOrder(&db.StandingOrder{
		Name: "permission-loop", TargetKind: db.StandingTargetGroup, GroupID: groupID,
		Summary:      "must not queue itself from the reminder turn",
		TriggerEvent: db.StandingTriggerHookEvent,
		HookSelectors: []hookevents.Selector{
			{Harness: hookevents.HarnessClaude, Event: "PermissionRequest"},
			{Harness: hookevents.HarnessClaude, Event: "Stop"},
		},
		Timing:  db.StandingTimingNextTurn,
		Cadence: db.StandingCadenceAlways, Enabled: true,
	})
	require.NoError(t, err)
	messageID, err := db.InsertStandingOrderAgentMessage(&db.AgentMessage{
		ToConv: convID, Subject: "[standing-order:trusted-hook]",
		Body: "trusted hook reminder",
	}, 11, 3)
	require.NoError(t, err)
	message, err := db.GetAgentMessage(messageID)
	require.NoError(t, err)
	require.NotNil(t, message)
	nudge := messageNudgeText(messageID)

	state, err := session.LoadSessionState(sessionID)
	require.NoError(t, err)
	state.Status = session.StatusWorking
	require.NoError(t, session.SaveSessionState(state))
	require.False(t, sendNudgeBracket(convID, message, nudge),
		"a standing-order nudge must not arm behind an active hook turn")
	origin, err := db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	assert.Nil(t, origin)

	state.Status = session.StatusIdle
	require.NoError(t, session.SaveSessionState(state))
	require.True(t, sendNudgeBracket(convID, message, nudge))
	origin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	require.NotNil(t, origin)
	assert.Equal(t, db.StandingOrderTurnOriginPending, origin.State)

	var output bytes.Buffer
	require.NoError(t, session.DispatchHookEvent(context.Background(),
		session.HookCallbackInput{
			HookEventName: "UserPromptSubmit", ConvID: convID,
			Prompt: "<wrapped>\n" + nudge + "\n</wrapped>",
		}, sessionID, session.LocalHookAmbient(), &output))
	assert.Empty(t, output.String())
	origin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	require.NotNil(t, origin)
	assert.Equal(t, db.StandingOrderTurnOriginActive, origin.State)

	require.NoError(t, session.DispatchHookEvent(context.Background(),
		session.HookCallbackInput{
			HookEventName: "PreToolUse", ConvID: convID, ToolName: "Bash",
		}, sessionID, session.LocalHookAmbient(), &output))
	origin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	require.NotNil(t, origin,
		"tool hooks in the reminder turn retain origin suppression")
	messagesBefore, err := db.ListAgentMessagesForConv(convID, 0)
	require.NoError(t, err)
	require.NoError(t, session.DispatchHookEvent(context.Background(),
		session.HookCallbackInput{
			HookEventName: "PermissionRequest", ConvID: convID, ToolName: "Bash",
		}, sessionID, session.LocalHookAmbient(), &output))
	messagesAfter, err := db.ListAgentMessagesForConv(convID, 0)
	require.NoError(t, err)
	assert.Len(t, messagesAfter, len(messagesBefore),
		"every selectable native hook must retain origin suppression")

	require.NoError(t, session.DispatchHookEvent(context.Background(),
		session.HookCallbackInput{
			HookEventName: "Stop", ConvID: convID,
		}, sessionID, session.LocalHookAmbient(), &output))
	messagesAfterStop, err := db.ListAgentMessagesForConv(convID, 0)
	require.NoError(t, err)
	assert.Len(t, messagesAfterStop, len(messagesBefore),
		"the terminal native hook keeps callback-local suppression while clearing durable state")
	origin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	assert.Nil(t, origin, "the turn boundary clears suppression")

	require.True(t, sendNudgeBracket(convID, message, nudge))
	output.Reset()
	require.NoError(t, session.DispatchHookEvent(context.Background(),
		session.HookCallbackInput{
			HookEventName: "UserPromptSubmit", ConvID: convID,
			Prompt: "a real human prompt after the injected hook was lost",
		}, sessionID, session.LocalHookAmbient(), &output))
	assert.Contains(t, output.String(), "must not trigger from the reminder turn",
		"a pending marker cannot steal the next non-matching human prompt")
	origin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	assert.Nil(t, origin)
}

// Replay the Vibe plugin's native payloads through the callback and the
// daemon's real reminder queue. The terminal is a recording fake. The order
// selects post_llm, an event from which Vibe takes no added text.
func TestVibeStandingOrderQueuedForTheNextTurn(t *testing.T) {
	sessionID, convID, agentID, groupID := standingHookPane(t, harness.VibeName)
	t.Setenv("VIBE_HOME", t.TempDir())
	owner, _, err := db.EnsureAgentForConv("author", "test")
	require.NoError(t, err)
	add := func(name string, edit func(*db.StandingOrder)) int64 {
		t.Helper()
		order := &db.StandingOrder{
			Name: name, TargetKind: db.StandingTargetGroup, GroupID: groupID,
			Summary: "Check the review guide", TriggerEvent: db.StandingTriggerHookEvent,
			HookSelectors: []hookevents.Selector{{Harness: harness.VibeName, Event: "post_llm"}}, Timing: db.StandingTimingNextTurn,
			Cadence: db.StandingCadenceAlways, Enabled: true, OwnerAgent: owner,
		}
		edit(order)
		id, err := db.InsertStandingOrder(order)
		require.NoError(t, err)
		return id
	}
	id := add("guide", func(o *db.StandingOrder) { o.Cadence = db.StandingCadenceOncePerGeneration })
	add("other-role", func(o *db.StandingOrder) { o.TargetRole = "reviewer" })
	add("inline", func(o *db.StandingOrder) { o.Timing = db.StandingTimingSameContinuation })
	emit := func(event string, fields ...string) {
		t.Helper()
		payload := map[string]any{"hook_event_name": event, "session_id": convID, "parent_session_id": nil}
		for i := 0; i < len(fields); i += 2 {
			payload[fields[i]] = fields[i+1]
		}
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		in, err := session.DecodePaneHookInput(raw)
		require.NoError(t, err)
		var output bytes.Buffer
		require.NoError(t, session.DispatchHookEvent(context.Background(), in, sessionID, session.LocalHookAmbient(), &output))
		require.Empty(t, output.String(), "nothing for a hook that takes no text")
	}
	messages := func() []*db.AgentMessage {
		t.Helper()
		rows, err := db.ListAgentMessagesForConv(convID, 0)
		require.NoError(t, err)
		var inbox []*db.AgentMessage
		for _, m := range rows {
			if strings.HasPrefix(m.Subject, "[standing-order:") {
				inbox = append(inbox, m)
			}
		}
		return inbox
	}
	latest := func() *db.StandingDelivery {
		t.Helper()
		row, err := db.LatestStandingDelivery(id)
		require.NoError(t, err)
		return row
	}
	emit("pre_agent", "prompt", "go")
	require.Empty(t, messages())
	emit("post_llm")
	inbox := messages()
	require.Len(t, inbox, 1)
	msg := inbox[0]
	require.Equal(t, "[standing-order:guide]", msg.Subject)
	require.Contains(t, msg.Body, "Check the review guide")
	require.Equal(t, agentID, msg.ToAgent)
	require.Equal(t, owner, msg.FromAgent)
	require.False(t, msg.OperatorAuthored)
	proof, err := db.AgentMessageStandingOrderOrigin(msg.ID)
	require.NoError(t, err)
	require.NotNil(t, proof)
	require.Equal(t, id, proof.OrderID)
	row := latest()
	require.NotNil(t, row)
	require.Equal(t, db.StandingOutcomeDelivered, row.Outcome)
	require.Equal(t, db.StandingTransportMessage, row.Transport)
	require.Equal(t, harness.VibeName, row.Harness)
	require.Equal(t, agentID, row.TargetAgent)
	emit("post_llm")
	require.Len(t, messages(), 1)
	history, err := db.ListStandingDeliveries(id, 10)
	require.NoError(t, err)
	require.Len(t, history, 1, "once per generation keeps one delivery in the ledger")

	// A second, always-on order would fire at every matching boundary
	// without the trusted origin marker. Cadence cannot hide a loop here.
	add("loop", func(*db.StandingOrder) {})
	emit("post_agent", "response_text", "ok")
	nudge := messageNudgeText(msg.ID)
	require.True(t, sendNudgeBracket(convID, msg, nudge))
	emit("pre_agent", "prompt", nudge, "input_kind", "user")
	origin, err := db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	require.NotNil(t, origin)
	require.Equal(t, db.StandingOrderTurnOriginActive, origin.State)
	emit("post_llm")
	emit("post_agent", "response_text", "ok")
	require.Len(t, messages(), 1)
	origin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	require.Nil(t, origin)
	emit("post_llm")
	require.Len(t, messages(), 2, "a later ordinary boundary can deliver again")
}

func TestOpenCodeNudgeArmsOnlyTrustedStandingOrderMessages(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	db.ResetForTest()
	cleanupAgentdTestDB(t)
	previousTmux := clcommon.Default
	clcommon.Default = &commandRecordingTmux{}
	t.Cleanup(func() { clcommon.Default = previousTmux })

	const (
		sessionID = "spwn-standing-order-origin"
		convID    = "ses_standing_order_origin"
		password  = "private-password"
	)
	agentID, _, err := db.EnsureAgentForConv(convID, "test")
	require.NoError(t, err)
	require.NoError(t, session.SaveSessionState(&session.SessionState{
		ID: sessionID, TmuxSession: sessionID, ConvID: convID,
		Harness: harness.OpenCodeName, Status: session.StatusIdle,
	}))

	var failPrompt atomic.Bool
	var dropPromptResponse atomic.Bool
	var exposeAcceptedMessage atomic.Bool
	var promptPosts atomic.Int32
	var promptMessageID atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		require.True(t, ok)
		assert.Equal(t, openCodeServerUsername, user)
		assert.Equal(t, password, pass)
		if exposeAcceptedMessage.Load() {
			if id, ok := promptMessageID.Load().(string); ok {
				switch r.URL.Path {
				case "/session/" + convID + "/message/" + id:
					_, _ = w.Write([]byte(`{"info":{"id":"` + id + `","role":"user"}}`))
					return
				case "/session/" + convID + "/message":
					_, _ = w.Write([]byte(
						`[{"info":{"id":"` + id + `","role":"user"}}]`))
					return
				}
			}
		}
		switch r.URL.Path {
		case "/global/health":
			_, _ = w.Write([]byte(`{"healthy":true}`))
		case "/session/" + convID + "/prompt_async":
			promptPosts.Add(1)
			var body struct {
				MessageID string `json:"messageID"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			if body.MessageID != "" {
				promptMessageID.Store(body.MessageID)
			}
			if failPrompt.Load() {
				http.Error(w, "rejected", http.StatusInternalServerError)
				return
			}
			if dropPromptResponse.Load() {
				conn, _, hijackErr := w.(http.Hijacker).Hijack()
				require.NoError(t, hijackErr)
				require.NoError(t, conn.Close())
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	require.NoError(t, db.UpsertOpenCodeRuntime(db.OpenCodeRuntime{
		SessionID: sessionID,
		ConvID:    convID,
		ServerURL: server.URL,
		Password:  password,
		PID:       os.Getpid(),
		Cwd:       home,
	}))

	trustedID, err := db.InsertStandingOrderAgentMessage(&db.AgentMessage{
		ToConv: convID, Subject: "[standing-order:trusted]", Body: "trusted",
	}, 7, 2)
	require.NoError(t, err)
	trusted, err := db.GetAgentMessage(trustedID)
	require.NoError(t, err)
	require.NotNil(t, trusted)

	state, err := session.LoadSessionState(sessionID)
	require.NoError(t, err)
	state.Status = session.StatusWorking
	require.NoError(t, session.SaveSessionState(state))
	assert.False(t, sendNudgeBracket(convID, trusted, "trusted reminder"),
		"origin attribution must wait until the preceding turn is quiescent")
	turnOrigin, err := db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	assert.Nil(t, turnOrigin,
		"a held reminder must not leave a pending origin marker")

	state.Status = session.StatusIdle
	require.NoError(t, session.SaveSessionState(state))
	assert.True(t, sendNudgeBracket(convID, trusted, "trusted reminder"))
	turnOrigin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	require.NotNil(t, turnOrigin)
	assert.Equal(t, db.StandingOrderTurnOriginPending, turnOrigin.State)
	assert.Equal(t, promptMessageID.Load(), turnOrigin.OpenCodeMessageID)

	projector := newOpenCodeEventProjector(convID, home)
	assert.True(t, consumeOpenCodeEvent(context.Background(),
		db.OpenCodeRuntime{SessionID: sessionID, ConvID: convID}, projector,
		json.RawMessage(openCodeTestEvent("evt_assistant", "message.updated", convID,
			`"info":{"id":"msg_assistant","sessionID":"`+convID+
				`","role":"assistant","parentID":"`+
				turnOrigin.OpenCodeMessageID+`"}`))))
	turnOrigin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	require.NotNil(t, turnOrigin)
	assert.Equal(t, db.StandingOrderTurnOriginActive, turnOrigin.State,
		"only the assistant whose parent is the submitted reminder activates suppression")
	require.NoError(t, db.CompleteStandingOrderTurnOrigin(agentID, convID))

	spoofedID, err := db.InsertAgentMessage(&db.AgentMessage{
		ToConv: convID, Subject: "[standing-order:spoofed]", Body: "ordinary message",
	})
	require.NoError(t, err)
	spoofed, err := db.GetAgentMessage(spoofedID)
	require.NoError(t, err)
	require.NotNil(t, spoofed)
	assert.True(t, sendNudgeBracket(convID, spoofed, "ordinary reminder"))
	turnOrigin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	assert.Nil(t, turnOrigin,
		"a sender-controlled subject must not classify a turn as internal")

	failedID, err := db.InsertStandingOrderAgentMessage(&db.AgentMessage{
		ToConv: convID, Subject: "[standing-order:failed]", Body: "retry me",
	}, 8, 1)
	require.NoError(t, err)
	failed, err := db.GetAgentMessage(failedID)
	require.NoError(t, err)
	require.NotNil(t, failed)
	failPrompt.Store(true)
	assert.False(t, sendNudgeBracket(convID, failed, "failed reminder"))
	turnOrigin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	assert.Nil(t, turnOrigin,
		"a rejected prompt must cancel its pending origin marker")

	uncertainID, err := db.InsertStandingOrderAgentMessage(&db.AgentMessage{
		ToConv: convID, Subject: "[standing-order:uncertain]", Body: "hold me",
	}, 9, 1)
	require.NoError(t, err)
	uncertain, err := db.GetAgentMessage(uncertainID)
	require.NoError(t, err)
	require.NotNil(t, uncertain)
	failPrompt.Store(false)
	dropPromptResponse.Store(true)
	assert.False(t, sendNudgeBracket(convID, uncertain, "uncertain reminder"))
	turnOrigin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	require.NotNil(t, turnOrigin)
	assert.Equal(t, db.StandingOrderTurnOriginPending, turnOrigin.State,
		"a transport failure after submission may hide acceptance and must retain suppression")

	postsBeforeReconcile := promptPosts.Load()
	dropPromptResponse.Store(false)
	exposeAcceptedMessage.Store(true)
	assert.True(t, sendNudgeBracket(convID, uncertain, "uncertain reminder"),
		"an authoritative message lookup confirms the prior accepted attempt")
	assert.Equal(t, postsBeforeReconcile, promptPosts.Load(),
		"reconciliation must not resubmit the same OpenCode message ID")
	turnOrigin, err = db.GetStandingOrderTurnOrigin(agentID, convID, time.Now())
	require.NoError(t, err)
	require.NotNil(t, turnOrigin)
	assert.Equal(t, db.StandingOrderTurnOriginPending, turnOrigin.State)
}
