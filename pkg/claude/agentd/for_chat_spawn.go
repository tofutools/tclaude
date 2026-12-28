package agentd

import (
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// forChat is the request as the chat sees it.
func (req *spawnRequest) forChat(r *http.Request, identity core.LaunchIdentity) chatseam.Spawn {
	origin, _ := r.Context().Value(spawnQueueOriginKey{}).(string)
	asked, _ := r.Context().Value(chatStartAskedKey{}).(*chatseam.StartAsked)
	s := chatseam.Spawn{Group: req.g, Body: &req.body, Harness: req.h, Task: req.requestedTask, SpawnerConv: req.spawnerConvID,
		Attachments: req.attachments, Identity: identity, Runs: req.runsTclaude,
		External: req.externalSpawn, Queued: origin != "", Replay: spawnQueueReplayFrom(r) != nil, Asked: asked}
	if startsForOperatorElsewhere(r) {
		s.Elsewhere = operatorElsewhere(peerNodeOf(r))
	}
	return s
}

func (req *spawnRequest) resolveChatStart(w http.ResponseWriter, r *http.Request) *spawnFailure {
	thread, fail := theChat.Starts.Resolve(w, r, req.forChat(r, req.identity))
	req.chat = thread
	return fail
}

// runsTclaude reports whether the agent can run tclaude, and so read the chat.
func (req *spawnRequest) runsTclaude() harness.Runs {
	if req.h == nil {
		return harness.RunsYes
	}
	return launchRunsTclaude(req.h, req.harnessBuiltinMode, req.body.SandboxImplementation, req.approvalPolicy, req.toolGovernance)
}

// beginChat writes the thread as the start begins. The agent gets the pointer to it in its task's place.
func (p *spawnParams) beginChat(g *db.AgentGroup) {
	a := chatseam.Agent{ID: p.AgentID, Name: p.Name, Message: p.InitialMessage, Attachments: p.Attachments}
	p.chat.Begin(g, &a)
	p.AgentID, p.InitialMessage, p.Attachments = a.ID, a.Message, a.Attachments
}

// spawnChatView is what the answer to a spawn says of its thread, nil for nothing.
func spawnChatView(t chatseam.Thread) *agentwire.SpawnChat {
	if t == nil {
		return nil
	}
	return t.View()
}
