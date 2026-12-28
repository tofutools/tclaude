package agentd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// awayFilesError: files that cannot follow an agent to the machine that it is on.
type awayFilesError struct{ error }

func (e *awayFilesError) Unwrap() error { return e.error }

func writeMailError(w http.ResponseWriter, err error) {
	var files *awayFilesError
	if errors.As(err, &files) {
		writeError(w, http.StatusBadRequest, "invalid_arg", "the agent is on another machine now: "+err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "io", err.Error())
}

// awayFromHome is where an agent of this node is that went to another machine, nil for one
// that is here.
func awayFromHome(conv string) (id string, p *db.AgentFederationPresence, err error) {
	if id, err = db.AgentIDForConv(conv); err != nil {
		return id, nil, err
	}
	p, err = db.GetAgentFederationPresence(id)
	if err != nil || p == nil || p.State != "away" || p.HomeInstance != arrivalNode() || !p.Transfer.Mail {
		return id, nil, err
	}
	return id, p, nil
}

// awayFiles reads files that go to an agent on another machine, which takes only small ones.
func awayFiles(attachments []db.AgentMessageAttachment) ([]proto.AttachmentPayload, error) {
	var atts []proto.AttachmentPayload
	for _, a := range attachments {
		f, err := os.Open(a.StoragePath)
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(f, proto.MaxAttachmentBytes+1))
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		atts = append(atts, proto.AttachmentPayload{Name: a.Filename, Data: raw})
	}
	if err := validateFedAttachments(atts); err != nil {
		return nil, &awayFilesError{err}
	}
	return atts, nil
}

// checkAwayFiles refuses files that one of several recipients cannot get, before any is sent
// the message.
func checkAwayFiles(files chatseam.PostFiles, convs []string) error {
	if len(files.Stored()) == 0 {
		return nil
	}
	for _, conv := range convs {
		if _, p, err := awayFromHome(conv); err != nil {
			return err
		} else if p == nil {
			continue
		}
		var attachments []db.AgentMessageAttachment
		for _, f := range files.Stored() {
			attachments = append(attachments, db.AgentMessageAttachment{Filename: f.Filename, StoragePath: f.StoragePath})
		}
		_, err := awayFiles(attachments)
		return err
	}
	return nil
}

// Local sends have already passed their ordinary direct/group/operator gates.
// Keep their outbox copy and custody atomic; never wake the departed pane.
func queueLocalHomeMail(m *db.AgentMessage, attachments []db.AgentMessageAttachment, policy ...int64) (int64, int, bool, error) {
	if m.PinGen {
		return 0, 0, false, nil
	}
	id, p, e := awayFromHome(m.ToConv)
	if e != nil || p == nil {
		return 0, 0, false, e
	}
	if len(m.Body) > proto.MaxMailBody || len(m.Subject) > fedMaxSubject {
		return 0, 0, true, fmt.Errorf("away agent mail is limited to %d body bytes and %d subject bytes", proto.MaxMailBody, fedMaxSubject)
	}
	atts, e := awayFiles(attachments)
	if e != nil {
		return 0, 0, true, e
	}
	sender, _ := db.AgentIDForConv(m.FromConv)
	name := agentwire.TitleFor(m.FromConv)
	if m.OperatorAuthored {
		name = "human operator"
	}
	expiry := time.Now().Add(core.FedMailTTL)
	limit, cron := core.RegularAgentMessageQueueLimit, int64(0)
	if len(policy) > 0 {
		limit = 0
		cron = policy[0]
	}
	mid, pending, e := db.InsertLocalHomeMail(m, attachments, limit, func(mid int64) (db.FederationMailCustody, error) {
		envelope := "local:" + strconv.FormatInt(mid, 10)
		in := homeMailPayload{Op: "deliver", Home: p.HomeInstance, Agent: id, Nonce: p.Transfer.Proofs[p.HomeInstance], Sender: proto.Endpoint{Instance: p.HomeInstance, Agent: sender, Name: name}, Envelope: envelope, ExpiresAt: expiry, Mail: proto.MailPayload{Subject: m.Subject, Body: m.Body, Attachments: atts}, LocalMessage: mid, Operator: m.OperatorAuthored}
		raw, e := json.Marshal(in)
		return db.FederationMailCustody{SenderInstance: p.HomeInstance, EnvelopeID: envelope, AgentID: id, IngressInstance: p.HomeInstance, IngressEnvelope: envelope, Payload: string(raw), ExpiresAt: expiry}, e
	}, cron)
	if e == nil {
		wakeHomeMailOutbox()
		recordFederationAudit("federation.mail.custody", p.HomeInstance, id, "", "local message queued at home", 202)
	}
	return mid, pending, true, e
}
func wakeHomeMailOutbox() {
	fedMu.Lock()
	rt := fedCurrent
	fedMu.Unlock()
	if rt != nil {
		rt.kickOutbox()
	}
}
func localHomeMailAuthorized(in homeMailPayload, home string) bool {
	if in.LocalMessage <= 0 || in.Sender.Instance != home || in.Envelope != "local:"+strconv.FormatInt(in.LocalMessage, 10) {
		return false
	}
	m, e := db.GetAgentMessage(in.LocalMessage)
	if e != nil || m == nil || m.ToAgent != in.Agent {
		return false
	}
	if in.Operator {
		return db.IsOperatorAgentMessage(m.ID)
	}
	if m.FromAgent == "" {
		// Senderless, non-operator rows are daemon-generated lifecycle/process notes.
		return m.FromConv == ""
	}
	from, _ := db.CurrentConvForAgent(m.FromAgent)
	to, _ := db.CurrentConvForAgent(in.Agent)
	active, _ := db.GetAgent(m.FromAgent)
	if active == nil || !active.RetiredAt.IsZero() {
		return false
	}
	via, _, e := db.CanSenderReachTarget(from, to)
	if e != nil {
		return false
	}
	if via != nil {
		return !via.IsArchived()
	}
	return holdsPermission(from, PermMessageDirect)
}
func localHomeMailStatus(id int64) (destination, state string) {
	m, e := db.LocalHomeMailCustody(id)
	if e != nil || m == nil {
		return "", ""
	}
	destination = m.Destination
	if destination == "" {
		destination, _ = db.FederationMailDestination(m.AgentID, arrivalNode())
	}
	if p, _ := db.GetFederationPeer(destination); p != nil {
		destination = peerDisplay(p)
	}
	return destination, m.State
}
