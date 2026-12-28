package core

import (
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// FedMailTTL is how long an outbound mail keeps retrying.
const FedMailTTL = 7 * 24 * time.Hour

// FedMaxInboundTTL rejects mail whose expiry lies further out than any
// honest sender sets: the replay guard is kept until expiry, so an
// unbounded expiry would mean an unbounded guard.
const FedMaxInboundTTL = FedMailTTL + 24*time.Hour

// FedInboundMailPerMinute bounds mail accepted from one peer.
const FedInboundMailPerMinute = 30

const FedCodeNotExported = "not_exported"

const FedCodeRateLimited = "rate_limited"

const FedCodeMalformed = "malformed"

const FedCodeInternal = "internal"

// PerMinuteNow is the clock of allowPerMinute, which tests hold still.
var PerMinuteNow = time.Now

// AllowPerMinute is a sliding one-minute window over m[peer]; the caller
// holds rt.mu.
func AllowPerMinute(m map[string][]time.Time, peer string, limit int) bool {
	now := PerMinuteNow()
	cut := now.Add(-time.Minute)
	kept := m[peer][:0]
	for _, t := range m[peer] {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		m[peer] = kept
		return false
	}
	m[peer] = append(kept, now)
	return true
}

// PeerDisplay is how a peer is named locally: the operator's label, else
// the hub-reported name, else the id.
func PeerDisplay(p *db.FederationPeer) string {
	switch {
	case p.Label != "":
		return p.Label
	case p.Name != "":
		return p.Name
	}
	return p.InstanceID
}

// FedCatalogFor returns the cached catalog a peer last sent.
func FedCatalogFor(peer string) (*proto.CatalogPayload, time.Time, error) {
	raw, at, err := db.GetFederationCatalog(peer)
	if err != nil || raw == "" {
		return nil, at, err
	}
	var cat proto.CatalogPayload
	if err := json.Unmarshal([]byte(raw), &cat); err != nil {
		return nil, at, err
	}
	return &cat, at, nil
}

// FederationKeyPath is where this instance's signing key lives.
func FederationKeyPath() string {
	return filepath.Join(config.DataDir(), "federation", "instance.key")
}
