package core

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ResolveGroupToken resolves the token after a "group:" prefix to a
// concrete group: by name first, then — for an all-digit token with no
// name match — by numeric id. The non-HTTP, error-returning twin of
// resolveMulticastGroup; the cron create/patch paths need a group
// without resolveMulticastGroup's response-writing and own-group
// ("group:" with an empty token) behaviour. A cron job is recurring and
// has no sender at fire time, so an empty token has no well-defined
// "own group" and is rejected here.
func ResolveGroupToken(token string) (*db.AgentGroup, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New(
			"a group: cron target needs a group name or id, e.g. group:my-team")
	}
	g, err := db.GetAgentGroupByName(token)
	if err != nil {
		return nil, err
	}
	if g != nil {
		return g, nil
	}
	// No name match — fall back to a numeric group id, all-digits only
	// (the documented grammar excludes signed forms like "+7").
	allDigits := true
	for _, r := range token {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		if id, perr := strconv.ParseInt(token, 10, 64); perr == nil {
			g, err = db.GetAgentGroupByID(id)
			if err != nil {
				return nil, err
			}
			if g != nil {
				return g, nil
			}
		}
	}
	return nil, fmt.Errorf("no group named or numbered %q", token)
}
