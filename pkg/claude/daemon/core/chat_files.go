package core

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ChatFilesMu is held from the last check of the limits until the files count.
var ChatFilesMu sync.Mutex

// RemoveChatFiles removes a deleted post's files. What fails here goes with the
// next cleanup.
func RemoveChatFiles(files []db.ChatFile) {
	for _, f := range files {
		// A message in a mailbox can have the same file.
		if used, err := db.IsMessageFile(f.StoragePath); used || err != nil {
			continue
		}
		if os.Remove(f.StoragePath) == nil {
			_ = os.Remove(filepath.Dir(f.StoragePath)) // only when empty
		}
	}
}
