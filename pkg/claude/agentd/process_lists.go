package agentd

import (
	"context"

	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processseam"
)

// need is what the processes have from agentd. Their files use nothing else of it.
var need processseam.Agentd

// SetAgentdForProcesses hands it in. Call it before anything is served.
func SetAgentdForProcesses(a processseam.Agentd) { need = a }

// ProcessesForAgentd is what agentd has from the processes.
func ProcessesForAgentd() processseam.Processes {
	return processseam.Processes{
		Routes: processseam.Routes{
			Register: registerProcessRoutes, RegisterDashboard: registerDashboardProcessRoutes, RegisterSnippets: registerDashboardProcessSnippetRoutes,
		},
		Runs: processseam.Runs{
			Decode: decodeProcessRuntimeRequest, StartOwned: startProcessRunAs, Refuse: writeProcessRuntimeError,
			Cancel: func(runID, actor, note string) error {
				_, err := processRuns.submit(runID, actor, processRunInput{cancel: &processRunCancelInput{note: note}})
				return err
			},
			Wake: kickProcessAgentDispatch, Oversees: processRunIsOverseer, HoldsConcern: processRunHoldsConcern,
		},
		Machine: processseam.Machine{CanSpawn: processRunCanSpawn, Redact: redactPeerRunView, RedactEvents: redactPeerRunEvents},
		Cards:   processseam.Cards{Amendment: answerProcessAmendmentCard, Concern: answerProcessConcernCard, Waiting: answerProcessWaitingCard},
		Tasks:   processseam.Tasks{Valid: validateTaskProcessChoice, Start: startTaskProcess, OnStart: startTaskProcessOnStart},
		Saved: processseam.Saved{
			Of: func(ctx context.Context, groupID int64) []core.ProcessGroupProcess {
				return processSavedTemplates().groupProcesses(ctx, groupID)
			},
			Exists: processTemplateExists,
		},
		Carried: processseam.CarriedList{
			Load: loadCarriedWorkflows, OfAgent: agentOwnWorkflows, OfGroup: groupOwnWorkflows, Scan: scanWorkflowBundles, Write: writeCarriedWorkflows,
		},
		Upkeep: processseam.Upkeep{
			RemoveLegacy: removeLegacyProcessRuntimeData, WipeIncompatible: wipeIncompatibleProcessRuns, Run: startProcessRunRuntime,
			Shutdown: func(ctx context.Context) error { return processRuns.shutdown(ctx) },
			HoldStarts: func() func() {
				processRunPauseGate.Lock()
				return processRunPauseGate.Unlock
			},
		},
		Missing: func() []string { return processseam.Missing(need) },
	}
}
