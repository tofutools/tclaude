package taskboard

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Questions across nodes (tk_976fe76c): an agent asks a linked node's
// operator (`taskboard ask-operator --peer`), and the answer comes back to
// it as federation mail.
//
//   - The asking agent's node records the question when it proxies a
//     successful create (recordPeerQuestion): (peer, task, agent), bounded
//     by db.FederationPeerQuestionTTL.
//   - The answering node knows the asker by stable ids (the question's
//     AskedVia) and, on answer, queues ordinary mail from its operator to
//     that agent, tagged with the task id (mailTaskboardAnswerToPeer).
//   - The asker's node lets that mail in only if it matches a recorded
//     question from that peer for that agent, once
//     (taskboardAnswerMailAuthorized). Any other mail is refused as before:
//     the record is a reply-to in spirit, and widens nothing.

// parsePeerAgentPrincipal splits "peer:<instance>/agent:<id>"
// (peerPrincipal); not ok for a peer's operator or a local actor.
func parsePeerAgentPrincipal(p string) (instance, agentID string, ok bool) {
	rest, ok := strings.CutPrefix(p, "peer:")
	if !ok {
		return "", "", false
	}
	instance, agentID, ok = strings.Cut(rest, "/agent:")
	if !ok || instance == "" || strings.Contains(instance, "/") || !proto.ValidAgentRef(agentID) {
		return "", "", false
	}
	return instance, agentID, true
}

// taskboardPeerAskerPrincipal is a linked node's asking agent by stable ids,
// "" for any other caller.
func taskboardPeerAskerPrincipal(r *http.Request) string {
	p := taskboardCommentAuthor(r)
	if _, _, ok := parsePeerAgentPrincipal(p); ok {
		return p
	}
	return ""
}

// mailTaskboardAnswerToPeer queues the answer as federation mail to the
// linked node's agent that asked. Delivery is the outbox's: retried until
// acknowledged, and refused there unless that node recorded the question.
func mailTaskboardAnswerToPeer(t *db.GroupTask, q *db.GroupTaskQuestion, subject, body string) {
	instance, agentID, ok := parsePeerAgentPrincipal(q.AskedVia)
	if !ok {
		return
	}
	peer, err := db.GetFederationPeer(instance)
	if err != nil || peer == nil {
		slog.Info("taskboard: the asking node is not a trusted peer; answer not mailed", "task", t.ID, "peer", instance)
		return
	}
	if err := need.Mail.ToMachine(core.FedOutgoing{
		Peer: peer, Kind: proto.KindMail, ToAgent: agentID, ToLabel: agentID + "@" + core.PeerDisplay(peer),
		Subject: subject, Preview: body, Ttl: core.FedMailTTL,
		Payload: proto.MailPayload{Subject: subject, Body: body, TaskboardAnswer: taskboardQuestionMailKey(t.ID, q.N)},
	}); err != nil {
		slog.Warn("taskboard: could not queue the answer for a peer's agent", "task", t.ID, "peer", instance, "error", err)
	}
}

// taskboardAnswerMailAuthorized lets in mail that answers a question this
// node's agent asked peer's operator: the mail names the task, and a live
// record matches (peer, task, recipient). The match is consumed; undo puts
// it back, for a refusal after this point that the sender retries (a full
// inbox), so the retry still finds it.
func taskboardAnswerMailAuthorized(peer string, env *proto.Envelope, mp proto.MailPayload) (ok bool, undo func()) {
	if mp.TaskboardAnswer == "" || env.Kind != proto.KindMail || !proto.ValidAgentRef(env.To.Agent) {
		return false, nil
	}
	task, agentID := mp.TaskboardAnswer, env.To.Agent
	expires, ok, err := db.ConsumeFederationPeerQuestion(peer, task, agentID, time.Now())
	if err != nil {
		slog.Warn("federation: reading recorded peer questions failed", "error", err)
		return false, nil
	}
	if !ok {
		return false, nil
	}
	return true, func() {
		if err := db.RecordFederationPeerQuestion(peer, task, agentID, time.Now(), expires); err != nil {
			slog.Warn("federation: could not restore a recorded peer question", "task", task, "error", err)
		}
	}
}

// peerQuestionCreateRoute is the agent peer-view route that creates a task
// on a linked node's board; peerQuestionAskRoute asks on one of its tasks.
const (
	peerQuestionCreateRoute = "POST /v1/groups/{name}/taskboard/tasks"
	peerQuestionAskRoute    = "POST /v1/taskboard/tasks/{id}/questions"
)

// peerCreateAsksQuestion reports whether a task-create body (JSON, or the
// multipart upload with a "task" part) carries a question.
func peerCreateAsksQuestion(contentType string, body []byte) bool {
	task := body
	if mt, params, err := mime.ParseMediaType(contentType); err == nil && strings.HasPrefix(mt, "multipart/") {
		task = nil
		mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
		for {
			part, err := mr.NextPart()
			if err != nil {
				return false
			}
			if part.FormName() == "task" {
				task, _ = io.ReadAll(io.LimitReader(part, 1<<20))
				break
			}
		}
	}
	var in struct {
		Question json.RawMessage `json:"question"`
	}
	return json.Unmarshal(task, &in) == nil && len(in.Question) > 0 && string(in.Question) != "null"
}

// peerQuestionCapture keeps a copy of the proxied create's answer, to read
// the new task's id.
type peerQuestionCapture struct {
	http.ResponseWriter
	body bytes.Buffer
}

func (c *peerQuestionCapture) Write(b []byte) (int, error) {
	if c.body.Len() < 1<<20 {
		c.body.Write(b)
	}
	return c.ResponseWriter.Write(b)
}

// recordPeerQuestion records the question a successful create (a question
// task, its Q1) or ask (a question on a task) on peer asked for agentID,
// under the key its answer mail is tagged with (taskboardQuestionMailKey).
func recordPeerQuestion(peer, agentID string, resp []byte) {
	var out struct {
		ID   string `json:"id"`
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
		Question struct {
			N int `json:"n"`
		} `json:"question"`
	}
	if json.Unmarshal(resp, &out) != nil {
		return
	}
	id, n := out.ID, 1
	if out.Task.ID != "" {
		id, n = out.Task.ID, out.Question.N
	}
	if !strings.HasPrefix(id, "tk_") || len(id) > 64 || n < 1 {
		return
	}
	key := taskboardQuestionMailKey(id, n)
	now := time.Now()
	if err := db.RecordFederationPeerQuestion(peer, key, agentID, now, now.Add(db.FederationPeerQuestionTTL)); err != nil {
		slog.Warn("federation: could not record a question asked on a peer", "peer", peer, "task", key, "error", err)
	}
}
