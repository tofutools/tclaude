package core

import (
	"errors"
	"net/http"
	"time"
)

const FedPeerViewTimeout = 15 * time.Second

const FedPeerViewResponseBodyLimit = 8 << 20

var ErrPeerViewOffline = errors.New("peer is offline")

var ErrPeerViewBusy = errors.New("peer view is busy")

// ErrPeerViewNoAgents: the peer answered an agent's open without
// confirming the agent principal, so no request is sent.
var ErrPeerViewNoAgents = errors.New("peer does not serve agent peer views")

type FedPeerViewRequest struct {
	Method string      `json:"method"`
	URI    string      `json:"uri"`
	Header http.Header `json:"header"`
	Body   []byte      `json:"body,omitempty"`
}

type FedPeerViewReply struct {
	Status int         `json:"status"`
	Header http.Header `json:"header"`
	Body   []byte      `json:"body,omitempty"`
}
