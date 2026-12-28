package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/agentbundle"
	"github.com/tofutools/tclaude/pkg/paf"
)

const PermAgentBundleExport = "agent.bundle.export"

func BundleFindings(fs []paf.Finding) []agentbundle.Finding {
	out := []agentbundle.Finding{}
	for _, f := range fs {
		out = append(out, agentbundle.Finding{Kind: f.Kind, Count: f.Count, Locations: f.Locations})
	}
	return out
}
