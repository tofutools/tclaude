package core

import (
	"bytes"
	"os"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/paf"
)

type PwfSignatureView struct {
	KeyID  string `json:"keyId"`
	Status string `json:"status"`
	// Trust is "this node", "known peer <name>" or "unknown key", decided by
	// the public key alone; empty unless the signature is valid.
	Trust string `json:"trust,omitempty"`
}

// PwfSignatureViews labels valid signatures by key: this node, a known
// federation peer, or unknown. Labels the file asserts are never trusted.
func PwfSignatureViews(results []paf.SignatureResult) []PwfSignatureView {
	views := []PwfSignatureView{}
	var self string
	if id, err := proto.LoadIdentity(FederationKeyPath()); err == nil {
		self = id.ID()
	}
	var peers []db.FederationPeer
	if _, err := os.Stat(db.DBPath()); err == nil {
		peers, _ = db.ListFederationPeers()
	}
	for _, res := range results {
		v := PwfSignatureView{KeyID: res.Signature.KeyID, Status: string(res.Status)}
		if res.Status == paf.SignatureValid {
			pub := res.Signature.PublicKey
			id := proto.InstanceID(pub)
			v.Trust = "unknown key"
			if id == self {
				v.Trust = "this node"
			}
			for _, p := range peers {
				if p.InstanceID == id && bytes.Equal(p.PubKey, pub) {
					name := p.Label
					if name == "" {
						name = p.Name
					}
					v.Trust = strings.TrimSpace("known peer " + name)
				}
			}
		}
		views = append(views, v)
	}
	return views
}
