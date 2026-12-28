package core

import (
	"strings"
)

// ProcessRunTemplateID is the template id of a run's template ref
// (<id>@sha256:<hash>).
func ProcessRunTemplateID(ref string) string {
	id, _, _ := strings.Cut(ref, "@")
	return id
}
