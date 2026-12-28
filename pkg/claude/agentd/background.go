package agentd

import "github.com/tofutools/tclaude/pkg/claude/daemon/core"

// waitBackground blocks until no goBackground goroutine is running.
func waitBackground() {
	core.Bg.Mu.Lock()
	for core.Bg.N > 0 {
		core.Bg.Cond.Wait()
	}
	core.Bg.Mu.Unlock()
}
