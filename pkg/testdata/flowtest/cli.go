package flowtest

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// BridgeAgentClientToMux routes agentwire.DaemonRequest through h (with
// AsHumanPeer auth) so a CLI invocation runs end-to-end against the
// real daemon mux. Restores via t.Cleanup.
//
// This is the only "wiring" the CLI flow tests introduce. CCSim and
// TmuxSim are the boundary mocks established by newFlow; everything
// inside the daemon — DB writes, permission gates, group/membership
// rules, request decoding — runs unchanged. The bridge stands in for
// the production Unix-socket transport so we don't need a live socket
// for tests; the bytes flowing through are still the same JSON the
// real client would have sent.
func BridgeAgentClientToMux(t *testing.T, h http.Handler) {
	BridgeAgentClientToMuxWithPeer(t, h, agentd.AsHumanPeer)
}

// BridgeAgentClientToMuxAsAgent is the agent-authenticated counterpart used by
// CLI flow tests whose server-side result depends on caller lineage.
func BridgeAgentClientToMuxAsAgent(t *testing.T, h http.Handler, convID string) {
	BridgeAgentClientToMuxWithPeer(t, h, func(r *http.Request) *http.Request {
		return agentd.AsAgentPeer(r, convID)
	})
}

func BridgeAgentClientToMuxWithPeer(t *testing.T, h http.Handler, wrap func(*http.Request) *http.Request) {
	t.Helper()

	prevAvail := agent.DaemonAvailableImpl
	agent.DaemonAvailableImpl = func() bool { return true }

	prevReq := agentwire.DaemonRequestImpl
	agentwire.DaemonRequestImpl = func(method, path string, in, out any, _ agentwire.DaemonOpts) error {
		var body []byte
		if in != nil {
			b, err := json.Marshal(in)
			if err != nil {
				return err
			}
			body = b
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		if in != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		r = wrap(r)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, r)
		if rr.Code >= 400 {
			var envelope struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			_ = json.Unmarshal(rr.Body.Bytes(), &envelope)
			return &agentwire.DaemonError{
				Status: rr.Code, Code: envelope.Code, Msg: envelope.Error, Raw: rr.Body.Bytes(),
			}
		}
		if out != nil && rr.Body.Len() > 0 {
			return json.Unmarshal(rr.Body.Bytes(), out)
		}
		return nil
	}

	t.Cleanup(func() {
		agent.DaemonAvailableImpl = prevAvail
		agentwire.DaemonRequestImpl = prevReq
	})
}

// BridgeRawPostToMux serves the CLI's raw uploads from h as the operator.
func BridgeRawPostToMux(t *testing.T, h http.Handler) {
	t.Helper()
	bridgeRawPostToMuxWithPeer(t, h, agentd.AsHumanPeer)
}

func bridgeRawPostToMuxWithPeer(t *testing.T, h http.Handler, wrap func(*http.Request) *http.Request) {
	t.Helper()
	prev := agent.DaemonPostRawWithOptionsImpl
	agent.DaemonPostRawWithOptionsImpl = func(path, contentType string, body []byte, _ http.Header, out any, _ agentwire.DaemonOpts) error {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		rec := testharness.Serve(h, wrap(req))
		if rec.Code >= 400 {
			var e struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &e)
			return &agentwire.DaemonError{Status: rec.Code, Code: e.Code, Msg: e.Error, Raw: rec.Body.Bytes()}
		}
		if out != nil && rec.Body.Len() > 0 {
			return json.Unmarshal(rec.Body.Bytes(), out)
		}
		return nil
	}
	prevUpload := agent.DaemonPostUploadImpl
	agent.DaemonPostUploadImpl = func(path string, u *agent.FileUpload, out any, opts agentwire.DaemonOpts) error {
		r, err := u.Open()
		if err != nil {
			return err
		}
		body, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		require.Len(t, body, int(u.Size), "the length that was announced")
		return agent.DaemonPostRawWithOptionsImpl(path, u.ContentType, body, nil, out, opts)
	}
	t.Cleanup(func() { agent.DaemonPostRawWithOptionsImpl, agent.DaemonPostUploadImpl = prev, prevUpload })
}
