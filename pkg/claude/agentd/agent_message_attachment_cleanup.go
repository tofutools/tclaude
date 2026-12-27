package agentd

import (
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

const (
	agentMessageAttachmentCleanupInterval = 10 * time.Minute
	// Attachment bytes are copied into the reconciled directory immediately
	// before their metadata transaction commits. Keep fresh, unreferenced files
	// long enough that a concurrent cleanup cannot remove an in-flight copy.
	agentMessageAttachmentOrphanGrace = 10 * time.Minute
)

func startAgentMessageAttachmentCleanup(stop <-chan struct{}) {
	migrateLegacyMessageAttachments()
	reconcileAgentMessageAttachments()
	tidyChatFilesThere()
	tidyChatFilesOnTheWay()
	go func() {
		ticker := time.NewTicker(agentMessageAttachmentCleanupInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				reconcileAgentMessageAttachments()
				tidyChatFilesThere()
				tidyChatFilesOnTheWay()
			case <-stop:
				return
			}
		}
	}()
}

// reconcileAgentMessageAttachments repairs crash leftovers in both directions:
// missing bytes lose their stale metadata, and files no longer referenced by a
// message (including cascaded message deletion) are removed.
func reconcileAgentMessageAttachments() {
	attachments, err := db.ListAllAgentMessageAttachments()
	if err != nil {
		slog.Warn("agent message attachment cleanup: list failed", "error", err)
		return // fail closed: never delete bytes without an authoritative list
	}
	// The files of the chat's posts lie in the same folder.
	chatFiles, err := db.ListAllChatFiles()
	if err != nil {
		slog.Warn("agent message attachment cleanup: list chat files failed", "error", err)
		return
	}
	referenced := make(map[string]bool, len(attachments)+len(chatFiles))
	for _, f := range chatFiles {
		// Kept in its post also when it is missing, which then says so.
		referenced[filepath.Clean(f.StoragePath)] = true
	}
	for _, a := range attachments {
		clean := filepath.Clean(a.StoragePath)
		if info, err := os.Stat(clean); err != nil || !info.Mode().IsRegular() || info.Size() != a.SizeBytes {
			if err := db.DeleteAgentMessageAttachment(a.ID); err != nil {
				slog.Warn("agent message attachment cleanup: delete stale metadata failed", "error", err, "path", clean)
			}
			continue
		}
		referenced[clean] = true
	}
	_ = filepath.WalkDir(operatorMessageAttachmentsBase, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return nil
		}
		if !referenced[filepath.Clean(path)] {
			if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) < agentMessageAttachmentOrphanGrace {
				return nil // request may still be copying bytes or committing metadata
			}
			_ = os.Remove(path)
		}
		return nil
	})
}
