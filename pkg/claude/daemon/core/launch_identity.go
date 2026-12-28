package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

type LaunchIdentity struct {
	Roles      []*db.Role
	RoleRefs   []string
	Role       string
	Descr      string
	PromptRefs []string
	// StartupContext is the profile guidance with each role's brief appended.
	StartupContext     string
	StartupContextNote string
	IsOwner            bool
	Overrides          map[string]db.PermissionOverride
	// OverrideSources names, per slug of overrides, the spawn profile (and
	// role) it came from, when a profile tier won it. A slug the request,
	// a role the request named, an inline profile or worker defaults set has
	// no entry. enrollSpawnedConv records it as the row's birth_source.
	OverrideSources map[string]db.PermissionBirthSource
	// Notes disclose every access decision a tier other than the request made,
	// including a default-tier value the spawner could not confer.
	Notes []string
}

// LaunchNotes is every disclosure the resolution made, for a launch echo.
func (id LaunchIdentity) LaunchNotes() []string {
	if id.StartupContextNote == "" {
		return id.Notes
	}
	return append([]string{id.StartupContextNote}, id.Notes...)
}
