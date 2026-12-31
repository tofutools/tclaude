package fleetbackup

import (
	"bytes"
	"context"
	"encoding/json"
)

// Progress describes processed input, not bytes uploaded. Restic discovers
// the totals while scanning. Never forward current_files (private paths).
type Progress struct {
	Phase      string `json:"phase"`
	Files      uint64 `json:"files_done,omitempty"`
	TotalFiles uint64 `json:"total_files,omitempty"`
	Bytes      uint64 `json:"bytes_done,omitempty"`
	TotalBytes uint64 `json:"total_bytes,omitempty"`
}

type progressKey struct{}

// WithProgress reports the phases of Run to the caller. A report of all
// bytes processed is not a successful snapshot: verification still follows.
func WithProgress(ctx context.Context, report func(Progress)) context.Context {
	return context.WithValue(ctx, progressKey{}, report)
}

func reportPhase(ctx context.Context, phase string) {
	if report, ok := ctx.Value(progressKey{}).(func(Progress)); ok {
		report(Progress{Phase: phase})
	}
}

// resticStatus consumes complete lines while restic is still running. Keep
// only an unfinished line between writes, including when a path is very long.
type resticStatus struct {
	pending []byte
	report  func(Progress)
}

func (s *resticStatus) Write(data []byte) (int, error) {
	n := len(data)
	for len(data) > 0 {
		line, tail, complete := bytes.Cut(data, []byte{'\n'})
		s.pending = append(s.pending, line...)
		if !complete {
			break
		}
		var msg struct {
			Type string `json:"message_type"`
			Progress
			ProcessedBytes uint64 `json:"total_bytes_processed"`
			ProcessedFiles uint64 `json:"total_files_processed"`
		}
		if json.Unmarshal(s.pending, &msg) == nil {
			switch msg.Type {
			case "status":
				p := msg.Progress
				p.Phase = "copying"
				if p.TotalBytes > 0 && p.Bytes >= p.TotalBytes {
					p.Phase = "finalizing"
				}
				s.report(p)
			case "summary":
				s.report(Progress{Phase: "finalizing", Bytes: msg.ProcessedBytes, Files: msg.ProcessedFiles})
			}
		}
		s.pending = s.pending[:0]
		data = tail
	}
	return n, nil
}
