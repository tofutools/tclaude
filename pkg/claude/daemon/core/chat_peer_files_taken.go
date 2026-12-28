package core

import (
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

// ChatTakenPiece is what one request may carry, as an upload between machines.
const ChatTakenPiece = PeerUploadChunk

const chatStagedFor = time.Hour

// ChatFilesOnTheWayDir has what is being sent: from machines in "in", to them in "out".
func ChatFilesOnTheWayDir(way string) string {
	return filepath.Join(config.DataDir(), "chat-files-on-the-way", way)
}

// ChatStagedMu is held while a piece is added.
var ChatStagedMu sync.Mutex

// TidyChatFilesOnTheWay removes what was sent for posts that did not come.
func TidyChatFilesOnTheWay() {
	for way, after := range map[string]time.Duration{"in": chatStagedFor, "out": 24 * time.Hour} {
		folders, _ := filepath.Glob(filepath.Join(ChatFilesOnTheWayDir(way), "*"))
		for _, folder := range folders {
			files, _ := filepath.Glob(filepath.Join(folder, "*"))
			for _, file := range files {
				if info, err := os.Lstat(file); err == nil && time.Since(info.ModTime()) > after {
					_ = os.Remove(file)
				}
			}
			if way == "in" {
				ChatStagedMu.Lock()
			}
			if info, err := os.Lstat(folder); err == nil && time.Since(info.ModTime()) > after {
				_ = os.Remove(folder) // only when empty
			}
			if way == "in" {
				ChatStagedMu.Unlock()
			}
		}
	}
}
