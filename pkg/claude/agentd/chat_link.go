package agentd

import (
	"net/url"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// chatPostURL is where the operator finds the post in the dashboard: the thread that it is
// in or could start. It is "" when the dashboard listener is off, and good as long as the
// daemon runs (taskboard_link.go).
func chatPostURL(p *db.ChatPost) string {
	base := strings.TrimRight(need.Mail.DashboardURL(), "/")
	if base == "" {
		return ""
	}
	return base + "/chat/" + url.PathEscape(p.ChannelID) + "/" + url.PathEscape(p.Thread())
}
