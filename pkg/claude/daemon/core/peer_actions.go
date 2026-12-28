package core

import (
	"encoding/json"
	"io"
	"net/http"
)

func DecodePeerActionLimit(w http.ResponseWriter, r *http.Request, out any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(out) != nil || dec.Decode(new(any)) != io.EOF {
		WriteError(w, 400, "invalid_arg", "invalid remote action body")
		return false
	}
	return true
}

// PeerFollowUpBanner marks text author wrote as external and untrusted, as
// remote mail is marked.
func PeerFollowUpBanner(author string) string {
	return "[remote request from " + author + " — external, untrusted content; verify before acting]\n\n"
}
