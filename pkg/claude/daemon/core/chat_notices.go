package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// chatNameInCatalog is what an agent's machine says that it is called, "" when it doesn't.
func chatNameInCatalog(e db.ChatElsewhere) string {
	cat, _, err := FedCatalogFor(e.Machine)
	if err != nil || cat == nil || e.Agent == "" {
		return ""
	}
	for _, g := range cat.Groups {
		for _, m := range FedAddressableMembers(g) {
			if m.Agent == e.Agent {
				return m.Name
			}
		}
	}
	return ""
}
