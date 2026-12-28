package core

import (
	"sync"

	"github.com/tofutools/tclaude/pkg/claude/process/store"
)

var ProcessStoreRootMu sync.RWMutex

var ProcessStoreRootOverride string

func ProcessStoreRoot() string {
	ProcessStoreRootMu.RLock()
	override := ProcessStoreRootOverride
	ProcessStoreRootMu.RUnlock()
	if override != "" {
		return override
	}
	return store.DefaultRoot()
}
