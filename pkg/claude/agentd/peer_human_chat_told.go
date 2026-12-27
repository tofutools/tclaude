package agentd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// tellOfPeerHumanChat puts into Messages which machines with full trust may read and answer what
// waits for the operator in the chat, and with that they may: of each once, and first the message.
func tellOfPeerHumanChat() error {
	if !chatMachinesOn() {
		return nil
	}
	peers, err := db.ListFederationPeers()
	if err != nil {
		return err
	}
	var ids, names []string
	example := ""
	for _, p := range peers {
		if p.TrustLevel != db.FederationTrustUnrestricted {
			continue
		}
		if is, err := db.GetPeerHumanChat(p.InstanceID); err != nil {
			return err
		} else if is.Told || is.Off {
			continue
		}
		ids, names = append(ids, p.InstanceID), append(names, "- "+peerDisplay(&p))
		if example == "" {
			ref := p.Label
			if ref == "" {
				ref = p.InstanceID
			}
			example = "tclaude federation human-chat " + clcommon.ShellQuoteArg(ref) + " off"
		}
	}
	if len(ids) == 0 {
		return nil
	}
	const from, subject = "Federation", "What waits for you in the chat can be answered from your other machines"
	body := "From now on, whoever operates these machines can read what waits for you in this machine's chat, also in private channels, and your direct messages. That is the questions to you, and the threads that you are to confirm as done. They can also answer there as you, and the answer says from which machine it came:\n" +
		strings.Join(names, "\n") +
		"\n\nThese machines have your full trust, which is why. The agents there can't, and nothing else of the chat opens.\n\nNothing has to be done. To shut it for a machine and keep its full trust: `" + example + "` (or `on`)."
	told, err := db.TellOfPeerHumanChat(ids, &db.HumanMessage{FromTitle: from, Subject: subject, Body: body})
	if err != nil || !told {
		return err // told is false when one was changed meanwhile: the next time
	}
	dispatchHumanMessageNotification("", from, "", subject, body)
	return nil
}

// handleFederationPeerHumanChat reads (GET ?peer=) or sets (POST {instance, off}) whether a linked
// machine may see what waits for the operator in the chat, beside its rights.
func handleFederationPeerHumanChat(w http.ResponseWriter, r *http.Request) {
	if !requireHuman(w, r, "manage what a peer sees of the chat that waits for you") {
		return
	}
	ref := r.URL.Query().Get("peer")
	var in struct {
		Instance string `json:"instance"`
		Off      *bool  `json:"off"`
	}
	if r.Method == http.MethodPost {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil || in.Off == nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", "expected {instance, off}")
			return
		}
		ref = in.Instance
	}
	peer, err := resolveFederationPeerOpt(ref, false)
	if err != nil {
		writeFedErr(w, err)
		return
	}
	if r.Method == http.MethodPost {
		setAuditDetail(r, fmt.Sprintf("peer=%s off=%t", peer.InstanceID, *in.Off))
		if err := db.SetPeerHumanChatOff(peer.InstanceID, *in.Off); err != nil {
			writeError(w, http.StatusServiceUnavailable, "io", "could not save it")
			return
		}
	}
	is, err := db.GetPeerHumanChat(peer.InstanceID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "io", "could not read it")
		return
	}
	reads, answers := fedPeerHoldsSomewhere(peer.InstanceID, PermHumanChatRead), fedPeerHoldsSomewhere(peer.InstanceID, PermHumanChatAnswer)
	why := ""
	switch {
	case is.Off:
		why = "it is shut for this machine"
	case !chatMachinesOn():
		why = "the chat is off"
	case !reads:
		why = fmt.Sprintf("it holds no %s", PermHumanChatRead)
	case !peerHumanChatOpen(peer.InstanceID):
		why = "you are told of it first, under Messages, within a minute"
	}
	writeJSON(w, http.StatusOK, map[string]any{"peer": peer.InstanceID, "label": peer.Label, "off": is.Off,
		"reads": why == "", "answers": why == "" && answers, "why": why})
}

// fedPeerHoldsSomewhere reports whether the peer holds the right for the whole node or in a group.
func fedPeerHoldsSomewhere(peer, slug string) bool {
	return fedPeerHoldsUnscoped(peer, slug) || peerOperatorHoldsInSomeGroup(&peerView{peer: &db.FederationPeer{InstanceID: peer}}, slug)
}
