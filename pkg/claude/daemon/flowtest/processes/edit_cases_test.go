package processes_test

import (
	"os"

	_ "github.com/tofutools/tclaude/pkg/claude/agentd/jstest" // a change of a fixture alone runs these tests too, by the graph of PR CI's selector
	"github.com/tofutools/tclaude/pkg/claude/daemon/processes"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
)

// miniEditCaseTemplate parses one case of the inline mini editor's
// fixture (jstest/process-mini-edit-cases.json) as the dashboard's save does,
// so a flow test runs exactly the template the editor builds.
func miniEditCaseTemplate(key string) (*model.Template, error) {
	return editCaseTemplate("../../../agentd/jstest/process-mini-edit-cases.json", key)
}

// referenceRecipeTemplate is one of the operator's reference
// processes as the inline editor builds it (jstest/process-reference-recipes.json):
// "simple" or "advanced", validated as the editor saves it.
func referenceRecipeTemplate(key string) (*model.Template, error) {
	return editCaseTemplate("../../../agentd/jstest/process-reference-recipes.json", key)
}

func editCaseTemplate(path, key string) (*model.Template, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return processes.EditCaseForTest(raw, key)
}
