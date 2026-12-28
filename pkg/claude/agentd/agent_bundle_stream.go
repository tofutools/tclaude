package agentd

import (
	"fmt"
	"github.com/tofutools/tclaude/pkg/claude/common/agentbundle"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/federation/bundletransfer"
	"io"
	"os"
	"strings"
)

func agentTransferType() bundletransfer.Type {
	kind := bundletransfer.Agent
	kind.MaxBytes = core.AgentTransferLimit()
	kind.PendingBytes = kind.MaxBytes * 2
	return kind
}

type agentBundleDataContextKey struct{}

// agentBundleLossesContextKey carries the loss report of the decoded bundle.
type agentBundleLossesContextKey struct{}

// agentBundleForeignFileContextKey marks an imported file that may have come
// from another node, as a drawing board or custody snapshot can.
type agentBundleForeignFileContextKey struct{}

func snapshotAgentHistory(b *agentbundle.Bundle, h *harness.Harness, conv, cwd string) error {
	if h.Name == harness.OpenCodeName {
		actor, err := db.GetAgentByConv(conv)
		if err != nil {
			return err
		}
		if actor != nil {
			h, err = openCodeHistoryForAgent(h, actor.AgentID)
			if err != nil {
				return err
			}
		}
	}

	if scoped, ok := h.History.(interface {
		WithLimits(int64, int) harness.HistoryTransfer
	}); ok {
		clone := *h
		clone.History = scoped.WithLimits(b.Limit(), core.AgentRecordLimit())
		h = &clone
	}
	streaming, ok := h.History.(harness.StreamingHistoryTransfer)
	if !ok {
		raw, err := h.History.Export(conv, cwd)
		if err != nil {
			return err
		}
		b.SetHistory(h.History.Format(), conv, raw)
		return nil
	}
	r, err := streaming.Open(conv, cwd)
	if err != nil {
		return err
	}
	defer r.Close()
	f, err := os.CreateTemp("", ".agent-export-history-")
	if err != nil {
		return err
	}
	success := false
	defer func() {
		if !success {
			_ = os.Remove(f.Name())
		}
	}()
	var records io.Reader = r
	if !h.UsesAuthoritativeServer() {
		// A live agent is appending to its transcript file: stop at the last
		// complete record rather than failing on a half-written one.
		records = newCompleteLinesReader(r)
	}
	n, err := io.Copy(f, io.LimitReader(records, b.Limit()+1))
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	if n > b.Limit() {
		return b.LimitError("history")
	}
	if err = b.SetHistoryFile(h.History.Format(), conv, f.Name(), true); err != nil {
		return err
	}
	check, err := b.OpenHistory()
	if err != nil {
		return err
	}
	err = streaming.ValidateReader(core.BoundedHistoryReader{Reader: check, Limit: core.AgentRecordLimit()}, conv)
	_ = check.Close()
	if err != nil {
		return err
	}
	success = true
	return nil
}
func archiveAgentBundle(b *agentbundle.Bundle) (*os.File, error) {
	f, err := os.CreateTemp("", ".agent-export-archive-")
	if err != nil {
		return nil, err
	}
	if err = b.EncodeTo(f); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, fmt.Errorf("archive exceeds or cannot be encoded within federation.agent_transfer_max_bytes=%d: %w", b.Limit(), err)
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	return f, nil
}
func validateBundleHistory(h *harness.Harness, b *agentbundle.Bundle) error {
	if streaming, ok := h.History.(harness.StreamingHistoryTransfer); ok {
		r, err := b.OpenHistory()
		if err != nil {
			return err
		}
		defer r.Close()
		return streaming.ValidateReader(core.BoundedHistoryReader{Reader: r, Limit: core.AgentRecordLimit()}, b.Manifest.History.SourceConvID)
	}
	return h.History.Validate(b.Transcript, b.Manifest.History.SourceConvID)
}

func importBundleHistory(h *harness.Harness, history *bundleHistoryLaunch, cwd string) (string, func(), error) {
	if history.Path == "" {
		return h.History.Import(history.Raw, history.SourceID, cwd)
	}
	streaming, ok := h.History.(harness.StreamingHistoryTransfer)
	if !ok {
		return "", nil, fmt.Errorf("resolved harness cannot import disk-backed history")
	}
	f, err := os.Open(history.Path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	return streaming.ImportReader(core.BoundedHistoryReader{Reader: f, Limit: core.AgentRecordLimit()}, history.SourceID, cwd)
}

// Native history uses the same daemon-proven per-agent XDG allocation as the
// executor. Neither bundle metadata nor the sender can name this location.
// openCodeAllocationEnvironment is the XDG environment that selects an agent's
// private state, for a CLI run outside its sandbox.
func openCodeAllocationEnvironment(allocation *db.OpenCodeAgentStateAllocation) ([]string, error) {
	if err := requireOpenCodeAllocatedStateRoot(allocation.StateRoot, "OpenCode history", "state root"); err != nil {
		return nil, err
	}
	layout, err := openCodeStateLayoutForAllocation(*allocation)
	if err != nil {
		return nil, err
	}
	var env []string
	for _, entry := range layout.environment {
		if strings.HasPrefix(entry.Name, "XDG_") {
			env = append(env, entry.Name+"="+entry.Value)
		}
	}
	return env, nil
}

func init() {
	harness.OpenCodePrivateEnvironment = openCodeAllocationEnvironment
}

func openCodeHistoryForAgent(h *harness.Harness, agentID string) (*harness.Harness, error) {
	allocation, err := db.GetOpenCodeAgentStateAllocation(agentID)
	if err != nil {
		return nil, err
	}
	if allocation == nil || allocation.Mode == db.OpenCodeStateLegacyShared {
		return h, nil
	}
	env, err := openCodeAllocationEnvironment(allocation)
	if err != nil {
		return nil, err
	}
	scoped, ok := h.History.(interface {
		WithEnvironment([]string) harness.HistoryTransfer
	})
	if !ok {
		return nil, fmt.Errorf("OpenCode history cannot select private state")
	}
	clone := *h
	clone.History = scoped.WithEnvironment(env)
	return &clone, nil
}
