package core

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// FedErr is a client-facing error with an HTTP status and code.
type FedErr struct {
	status int
	code   string
	msg    string
}

func (e *FedErr) Error() string { return e.msg }

func NewFedErr(status int, code, format string, a ...any) *FedErr {
	return &FedErr{status: status, code: code, msg: fmt.Sprintf(format, a...)}
}

func WriteFedErr(w http.ResponseWriter, err error) {
	var fe *FedErr
	if errors.As(err, &fe) {
		WriteError(w, fe.status, fe.code, fe.msg)
		return
	}
	WriteError(w, http.StatusInternalServerError, "io", err.Error())
}

// ResolveFederationPeerOpt is resolveFederationPeer with the hub-reported
// name optionally excluded. Message addressing excludes it: that name is
// chosen by the peer (or the hub), so it must not be able to capture an
// address meant for a local agent.
func ResolveFederationPeerOpt(ref string, allowName bool) (*db.FederationPeer, error) {
	ref = strings.TrimSpace(ref)
	peers, err := db.ListFederationPeers()
	if err != nil {
		return nil, err
	}
	var hits []db.FederationPeer
	for _, p := range peers {
		switch {
		case p.InstanceID == ref, p.Label != "" && p.Label == ref:
			return &p, nil
		case allowName && p.Name != "" && strings.EqualFold(p.Name, ref),
			len(ref) >= 8 && strings.HasPrefix(p.InstanceID, ref),
			len(ref) >= 8 && strings.HasPrefix(p.InstanceID, proto.InstanceIDPrefix+ref):
			hits = append(hits, p)
		}
	}
	switch len(hits) {
	case 0:
		return nil, NewFedErr(http.StatusNotFound, "not_found", "no trusted peer matches %q", ref)
	case 1:
		return &hits[0], nil
	}
	return nil, NewFedErr(http.StatusConflict, "ambiguous", "%q matches %d trusted peers; use the label or instance id", ref, len(hits))
}

// FedAddressableMembers is who in a catalog group mail can name: its roster,
// or, where the peer shares member status but not the roster (as a link
// does), the status rows `agent ls --remote` lists as reachable. Delivery is
// still decided by the receiving node.
func FedAddressableMembers(g proto.CatalogGroup) []proto.CatalogMember {
	if len(g.Members) != 0 {
		return g.Members
	}
	out := make([]proto.CatalogMember, 0, len(g.AgentStatuses))
	for _, st := range g.AgentStatuses {
		out = append(out, proto.CatalogMember{Agent: st.Agent, Name: st.Name, Role: st.Role, Harness: st.Harness})
	}
	return out
}

// FedOutgoing describes one envelope for the outbox.
type FedOutgoing struct {
	LinkID     string
	EnvelopeID string
	FromConv   string // "" = the human operator
	Peer       *db.FederationPeer
	Kind       string
	ToAgent    string
	ToLabel    string
	Subject    string
	Preview    string
	InReplyTo  string
	Ttl        time.Duration
	Payload    any
}
