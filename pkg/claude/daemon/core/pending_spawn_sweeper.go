package core

import (
	"sync"
)

// DeferredSpawnsRunning holds the labels of deferred launches this daemon is
// still running. A launch slower than pendingSpawnLaunchGrace loses its
// reservation but keeps its state.
var DeferredSpawnsRunning sync.Map

func DeferredSpawnRunning(label string) bool {
	_, running := DeferredSpawnsRunning.Load(label)
	return running
}
