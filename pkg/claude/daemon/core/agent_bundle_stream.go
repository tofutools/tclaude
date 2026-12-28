package core

import (
	"io"

	"github.com/tofutools/tclaude/pkg/claude/common/agentbundle"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

func AgentTransferLimit() int64 {
	cfg, err := config.Load()
	if err == nil && cfg.Federation != nil && cfg.Federation.AgentTransferMaxBytes > 0 {
		return cfg.Federation.AgentTransferMaxBytes
	}
	return agentbundle.MaxBytes
}

func AgentRecordLimit() int {
	cfg, err := config.Load()
	if err == nil && cfg.Federation != nil && cfg.Federation.AgentHistoryRecordMaxBytes > 0 {
		return cfg.Federation.AgentHistoryRecordMaxBytes
	}
	return harness.MaxHistoryRecordBytes
}

type BoundedHistoryReader struct {
	io.Reader
	Limit int
}

func (r BoundedHistoryReader) HistoryRecordLimit() int { return r.Limit }
