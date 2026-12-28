package core

import (
	"encoding/json"
	"net/http"
)

func ValidPeerViewReply(reply FedPeerViewReply) bool {
	return reply.Status >= 200 && reply.Status <= 599 && len(reply.Body) <= FedPeerViewResponseBodyLimit &&
		(len(reply.Body) == 0 || (json.Valid(reply.Body) && reply.Status != http.StatusNoContent && reply.Status != http.StatusNotModified))
}
