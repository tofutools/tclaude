package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// ProcessOwnerPeerPrefix starts a peer run owner.
const ProcessOwnerPeerPrefix = "peer:"

func ProcessOwnerIsPeer(owner string) bool {
	return strings.HasPrefix(owner, ProcessOwnerPeerPrefix)
}

// ProcessPeerOwnerLabel names a peer run owner in text this node writes to
// one of its agents.
func ProcessPeerOwnerLabel(owner string) string {
	rest, ok := strings.CutPrefix(owner, ProcessOwnerPeerPrefix)
	if !ok {
		return "a linked node"
	}
	instance, agentID, isAgent := strings.Cut(rest, "/agent:")
	if !proto.ValidInstanceID(instance) {
		return "a linked node"
	}
	if isAgent {
		return "agent " + proto.SafeName(agentID, false) + " of " + PeerRequesterLabel(instance)
	}
	return "the operator of " + PeerRequesterLabel(instance)
}

// WriteRedacted writes a recorded answer, a success redacted. A success that
// does not decode is not passed on unredacted.
func WriteRedacted(w http.ResponseWriter, rec *httptest.ResponseRecorder, redact func(map[string]any)) {
	body := rec.Body.Bytes()
	if rec.Code >= 200 && rec.Code < 300 {
		var doc map[string]any
		if err := json.Unmarshal(body, &doc); err != nil {
			WriteError(w, http.StatusInternalServerError, "io", "unreadable run view")
			return
		}
		redact(doc)
		body, _ = json.Marshal(doc)
	}
	for k, vals := range rec.Header() {
		if k != "Content-Length" {
			w.Header()[k] = vals
		}
	}
	w.WriteHeader(rec.Code)
	_, _ = w.Write(body)
}

func KeepKeys(m map[string]any, keys []string) map[string]any {
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}
	return out
}
