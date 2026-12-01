package hub

// SetDirectoryBroadcastHooksForTest installs the directory broadcast test
// seams: starting runs before a broadcast takes its lock, snapshot between
// its presence snapshot and its sends.
func SetDirectoryBroadcastHooksForTest(h *Hub, starting, snapshot func()) {
	h.dirBroadcastStartingHook.Store(&starting)
	h.dirSnapshotHook.Store(&snapshot)
}
