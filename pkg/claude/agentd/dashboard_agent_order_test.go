package agentd

import (
	"math/rand"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Agents of the same title come out of a map: they are listed in the same order each time.
func TestDashboardAgentsOfTheSameTitleKeepTheirOrder(t *testing.T) {
	want := []dashboardAgent{{Title: "eb-lead", AgentID: "agt_9"}, {Title: "lead", ConvID: "a"}, {Title: "lead", ConvID: "b"}, {Title: "lead", AgentID: "agt_1"}, {Title: "lead", AgentID: "agt_2"}, {Title: "lead", AgentID: "agt_3"}}
	order := func(a, b dashboardAgent) int {
		if dashboardAgentBefore(&a, &b) {
			return -1
		}
		return 1
	}
	for seed := range int64(50) {
		got := slices.Clone(want)
		rand.New(rand.NewSource(seed)).Shuffle(len(got), func(i, j int) { got[i], got[j] = got[j], got[i] })
		slices.SortFunc(got, order)
		assert.Equal(t, want, got)
	}
}
