package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
)

const processTemplateYAML = `apiVersion: tclaude.dev/v1alpha1
kind: ProcessTemplate
id: demo
name: Demo
start: begin
nodes:
  begin:
    type: start
    next:
      pass: done
  done:
    type: end
    result: success
`

func TestRunProcessTemplatesLsUsesSharedRESTSurface(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{"templates":[{"id":"demo","name":"Demo","description":"d","versionCount":2,"latestVersion":{"ref":"demo@sha256:abc","actor":"agent:agt_writer"}}]}`))
	var stdout, stderr bytes.Buffer

	rc := runProcessTemplatesLs(&processTemplatesLsParams{}, &stdout, &stderr)

	require.Equal(t, rcOK, rc, "stderr=%q", stderr.String())
	require.Len(t, calls, 1)
	assert.Equal(t, http.MethodGet, calls[0].method)
	assert.Equal(t, "/v1/process/templates?all=1", calls[0].path, "group drafts are listed by default")
	assert.Contains(t, stdout.String(), "demo")
	assert.Contains(t, stdout.String(), "versions=2")
	assert.Contains(t, stdout.String(), "actor=agent:agt_writer")
}

// fullDaemonTemplateListing is a complete GET /v1/process/templates payload:
// every field processTemplateListView and processTemplateVersionView can emit,
// including a version-history entry and both attributed and unattributed
// versions. `--json` must hand all of it through untouched.
const fullDaemonTemplateListing = `{"templates":[
  {"id":"demo","name":"Demo","description":"d",
   "latestVersion":{"ref":"demo@sha256:abc","semanticHash":"abc","sourceHash":"src2",
                    "storedAt":"2026-07-20T10:11:12Z","actor":"agent:agt_writer",
                    "authoredAt":"2026-07-20T10:11:00Z"},
   "versionCount":2,
   "listed":true,
   "versions":[{"ref":"demo@sha256:abc","semanticHash":"abc","sourceHash":"src2",
                "storedAt":"2026-07-20T10:11:12Z","actor":"agent:agt_writer",
                "authoredAt":"2026-07-20T10:11:00Z"},
               {"ref":"demo@sha256:old","semanticHash":"old","sourceHash":"src1",
                "storedAt":"2026-07-19T08:00:00Z","actor":"human:johan"}]},
  {"id":"other",
   "latestVersion":{"ref":"other@sha256:def","semanticHash":"def","sourceHash":"src3",
                    "storedAt":"2026-07-18T07:06:05Z"},
   "versionCount":1,
   "listed":false,
   "versions":[{"ref":"other@sha256:def","semanticHash":"def","sourceHash":"src3",
                "storedAt":"2026-07-18T07:06:05Z"}]}]}`

func TestRunProcessTemplatesLsJSONForwardsTheFullDaemonListing(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(fullDaemonTemplateListing))
	var stdout, stderr bytes.Buffer

	rc := runProcessTemplatesLs(&processTemplatesLsParams{JSON: true}, &stdout, &stderr)

	require.Equal(t, rcOK, rc, "stderr=%q", stderr.String())
	require.Len(t, calls, 1)
	assert.Equal(t, "/v1/process/templates?all=1", calls[0].path)
	assert.Empty(t, stderr.String(), "--json must keep stderr clean on success")

	// Field-for-field equality against the daemon payload, so a field added to
	// the shared listing view but forgotten in the CLI types fails here rather
	// than silently disappearing from the contract.
	var want, got any
	require.NoError(t, json.Unmarshal([]byte(fullDaemonTemplateListing), &want))
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &got), "stdout must be pure JSON: %q", stdout.String())
	assert.Equal(t, want, got, "--json must forward the whole bounded listing without dropping fields")

	var decoded struct {
		Templates []processTemplateListJSON `json:"templates"`
	}
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &decoded))
	require.Len(t, decoded.Templates, 2)
	assert.Equal(t, []string{"demo", "other"}, []string{decoded.Templates[0].ID, decoded.Templates[1].ID},
		"--json must preserve the daemon's ordering")
	demo := decoded.Templates[0]
	require.Len(t, demo.Versions, 2, "version history must survive")
	assert.Equal(t, []string{"demo@sha256:abc", "demo@sha256:old"},
		[]string{demo.Versions[0].Ref, demo.Versions[1].Ref}, "version order must survive")
	assert.Equal(t, time.Date(2026, 7, 20, 10, 11, 12, 0, time.UTC), demo.LatestVersion.StoredAt)
	require.NotNil(t, demo.LatestVersion.AuthoredAt)
	assert.Equal(t, time.Date(2026, 7, 20, 10, 11, 0, 0, time.UTC), *demo.LatestVersion.AuthoredAt)
	assert.Equal(t, "agent:agt_writer", demo.LatestVersion.Actor)
	assert.NotContains(t, stdout.String(), "versions=", "--json must not mix in the human table")
}

// Attribution is optional by design: legacy and hand-written versions carry no
// actor or authoredAt, and the bundled skill tells scribes to expect that.
func TestRunProcessTemplatesLsJSONOmitsAbsentAttribution(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(fullDaemonTemplateListing))
	var stdout, stderr bytes.Buffer

	rc := runProcessTemplatesLs(&processTemplatesLsParams{JSON: true}, &stdout, &stderr)
	require.Equal(t, rcOK, rc, "stderr=%q", stderr.String())

	var decoded struct {
		Templates []processTemplateListJSON `json:"templates"`
	}
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &decoded))
	require.Len(t, decoded.Templates, 2)
	unattributed := decoded.Templates[1].LatestVersion
	assert.Empty(t, unattributed.Actor)
	assert.Nil(t, unattributed.AuthoredAt)
	assert.False(t, unattributed.StoredAt.IsZero(), "storedAt is always present, unlike attribution")

	// Optional fields must be absent rather than emitted as null/"".
	var raw map[string]any
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &raw))
	entry := raw["templates"].([]any)[1].(map[string]any)["latestVersion"].(map[string]any)
	assert.NotContains(t, entry, "actor")
	assert.NotContains(t, entry, "authoredAt")
}

// A group draft is what an agent asked from the editor works on, so ls lists
// it by default, marked, in the table and in --json ("listed": false), and
// --library alone leaves it out.
func TestRunProcessTemplatesLsListsGroupDraftsMarked(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(fullDaemonTemplateListing))
	var stdout, stderr bytes.Buffer
	require.Equal(t, rcOK, runProcessTemplatesLs(&processTemplatesLsParams{}, &stdout, &stderr), "stderr=%q", stderr.String())
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	var demo, other string
	for _, line := range lines {
		if strings.HasPrefix(line, "demo\t") {
			demo = line
		}
		if strings.HasPrefix(line, "other\t") {
			other = line
		}
	}
	assert.NotContains(t, demo, "draft", "a library template is not marked")
	assert.Contains(t, other, "draft (saved to a group, not in the library)")

	calls = nil
	stdout.Reset()
	require.Equal(t, rcOK, runProcessTemplatesLs(&processTemplatesLsParams{Library: true}, &stdout, &stderr))
	require.Len(t, calls, 1)
	assert.Equal(t, "/v1/process/templates", calls[0].path, "--library asks for the library only")
}

func TestRunProcessTemplatesLsAllIncludesUnpublished(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{"templates":[]}`))
	var stdout, stderr bytes.Buffer
	rc := runProcessTemplatesLs(&processTemplatesLsParams{JSON: true, All: true}, &stdout, &stderr)
	require.Equal(t, rcOK, rc, "stderr=%q", stderr.String())
	require.Len(t, calls, 1)
	assert.Equal(t, "/v1/process/templates?all=1", calls[0].path)
}

func TestRunProcessTemplatesLsJSONEmitsEmptyCollectionsNotNull(t *testing.T) {
	tests := map[string]struct{ response, want string }{
		"empty array": {`{"templates":[]}`, `{"templates":[]}`},
		"absent key":  {`{}`, `{"templates":[]}`},
		"template without versions": {
			`{"templates":[{"id":"demo","versionCount":0,"listed":true,` +
				`"latestVersion":{"ref":"","semanticHash":"","sourceHash":"","storedAt":"0001-01-01T00:00:00Z"}}]}`,
			`{"templates":[{"id":"demo","versionCount":0,"listed":true,` +
				`"latestVersion":{"ref":"","semanticHash":"","sourceHash":"","storedAt":"0001-01-01T00:00:00Z"},` +
				`"versions":[]}]}`,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			var calls []capturedReq
			stubDaemon(t, &calls, ok(test.response))
			var stdout, stderr bytes.Buffer

			rc := runProcessTemplatesLs(&processTemplatesLsParams{JSON: true}, &stdout, &stderr)

			require.Equal(t, rcOK, rc, "stderr=%q", stderr.String())
			assert.JSONEq(t, test.want, stdout.String())
			assert.NotContains(t, stdout.String(), "No process templates.")
		})
	}
}

func TestRunProcessTemplatesLsJSONKeepsDaemonErrorsOffStdout(t *testing.T) {
	prevAvail, prevReq := DaemonAvailableImpl, agentwire.DaemonRequestImpl
	t.Cleanup(func() { DaemonAvailableImpl, agentwire.DaemonRequestImpl = prevAvail, prevReq })
	DaemonAvailableImpl = func() bool { return true }
	agentwire.DaemonRequestImpl = func(string, string, any, any, agentwire.DaemonOpts) error {
		return &agentwire.DaemonError{
			Status: http.StatusForbidden, Code: "permission",
			Msg: `caller is not granted permission "process.templates.read"`,
		}
	}
	var stdout, stderr bytes.Buffer

	rc := runProcessTemplatesLs(&processTemplatesLsParams{JSON: true}, &stdout, &stderr)

	assert.Equal(t, rcAuth, rc, "--json must not change how daemon errors map to exit codes")
	assert.Empty(t, stdout.String(), "a denied read must not emit a JSON document")
	assert.Contains(t, stderr.String(), "process.templates.read")
}

func TestRunProcessTemplatesLsJSONRejectsInvalidAskHumanBeforeRequest(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{"templates":[]}`))
	var stdout, stderr bytes.Buffer

	rc := runProcessTemplatesLs(&processTemplatesLsParams{JSON: true, AskHuman: "later"}, &stdout, &stderr)

	assert.Equal(t, rcInvalidArg, rc)
	assert.Empty(t, calls, "--json must not reorder validation ahead of the ask-human check")
	assert.Empty(t, stdout.String())
	assert.Contains(t, stderr.String(), "invalid --ask-human value")
}

func TestProcessTemplatesLsExposesJSONFlagAndKeepsTableDefault(t *testing.T) {
	command := processTemplatesLsCmd()

	flag := command.Flags().Lookup("json")
	require.NotNil(t, flag)
	assert.Equal(t, "false", flag.DefValue, "the human table stays the default")
	assert.Contains(t, flag.Usage, "JSON")
	assert.Contains(t, command.Long, "--json")
	assert.Nil(t, command.Flags().Lookup("json-lines"), "one bounded collection needs no streaming variant")
}

func TestProcessTemplateReadCommandsExposeAskHumanFlagAndCompletion(t *testing.T) {
	for name, command := range map[string]*cobra.Command{
		"ls":       processTemplatesLsCmd(),
		"show":     processTemplatesShowCmd(),
		"validate": processTemplatesValidateCmd(),
	} {
		t.Run(name, func(t *testing.T) {
			flag := command.Flags().Lookup("ask-human")
			require.NotNil(t, flag)
			assert.Empty(t, flag.DefValue)
			assert.Contains(t, flag.Usage, "permission denial")

			complete, ok := command.GetFlagCompletionFunc("ask-human")
			require.True(t, ok)
			suggestions, _ := complete(command, nil, "3")
			assert.Contains(t, suggestions, "30s")
		})
	}
}

func TestProcessTemplateReadCommandsPassAskHuman(t *testing.T) {
	tests := map[string]struct {
		response string
		run      func(stdout, stderr *bytes.Buffer) int
		wantPath string
	}{
		"ls": {
			response: `{"templates":[]}`,
			run: func(stdout, stderr *bytes.Buffer) int {
				return runProcessTemplatesLs(&processTemplatesLsParams{AskHuman: "45s"}, stdout, stderr)
			},
			wantPath: "/v1/process/templates?all=1",
		},
		"show": {
			response: `{"source":"","sourceHash":"src","semanticHash":"sem","currentRef":"demo@sha256:sem"}`,
			run: func(stdout, stderr *bytes.Buffer) int {
				return runProcessTemplatesShow(&processTemplatesShowParams{ID: "demo", AskHuman: "45s"}, stdout, stderr)
			},
			wantPath: "/v1/process/templates/demo",
		},
		"validate": {
			response: `{"sourceHash":"src","semanticHash":"sem","diagnostics":[]}`,
			run: func(stdout, stderr *bytes.Buffer) int {
				return runProcessTemplatesValidate(
					&processTemplatesValidateParams{File: "-", AskHuman: "45s"},
					strings.NewReader(processTemplateYAML), stdout, stderr,
				)
			},
			wantPath: "/v1/process/validate",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			var calls []capturedReq
			stubDaemon(t, &calls, ok(test.response))
			var stdout, stderr bytes.Buffer

			rc := test.run(&stdout, &stderr)

			require.Equal(t, rcOK, rc, "stderr=%q", stderr.String())
			require.Len(t, calls, 1)
			assert.Equal(t, test.wantPath, calls[0].path)
			assert.Equal(t, 45*time.Second, calls[0].opts.AskHuman)
		})
	}
}

func TestProcessTemplateReadCommandsRejectInvalidAskHumanBeforeRequest(t *testing.T) {
	tests := map[string]func(stdout, stderr *bytes.Buffer) int{
		"ls": func(stdout, stderr *bytes.Buffer) int {
			return runProcessTemplatesLs(&processTemplatesLsParams{AskHuman: "later"}, stdout, stderr)
		},
		"show": func(stdout, stderr *bytes.Buffer) int {
			return runProcessTemplatesShow(&processTemplatesShowParams{ID: "demo", AskHuman: "later"}, stdout, stderr)
		},
		"validate": func(stdout, stderr *bytes.Buffer) int {
			return runProcessTemplatesValidate(
				&processTemplatesValidateParams{File: "-", AskHuman: "later"},
				strings.NewReader(processTemplateYAML), stdout, stderr,
			)
		},
	}
	for name, run := range tests {
		t.Run(name, func(t *testing.T) {
			var calls []capturedReq
			stubDaemon(t, &calls, ok(`{}`))
			var availabilityProbes int
			DaemonAvailableImpl = func() bool {
				availabilityProbes++
				return true
			}
			var stdout, stderr bytes.Buffer

			rc := run(&stdout, &stderr)

			assert.Equal(t, rcInvalidArg, rc)
			assert.Contains(t, stderr.String(), "invalid --ask-human value")
			assert.Zero(t, availabilityProbes, "invalid timeout must fail before probing agentd")
			assert.Empty(t, calls)
		})
	}
}

func TestRunProcessTemplatesShowEmitsEditableYAMLAndCASMetadata(t *testing.T) {
	var calls []capturedReq
	response, err := json.Marshal(processTemplateShowJSON{
		Source: processTemplateYAML, SourceHash: "source-1", SemanticHash: "semantic-1", CurrentRef: "demo@sha256:semantic-1",
	})
	require.NoError(t, err)
	stubDaemon(t, &calls, ok(string(response)))
	var stdout, stderr bytes.Buffer

	rc := runProcessTemplatesShow(&processTemplatesShowParams{ID: "demo"}, &stdout, &stderr)

	require.Equal(t, rcOK, rc, "stderr=%q", stderr.String())
	assert.Contains(t, stdout.String(), "# tclaude currentRef: demo@sha256:semantic-1")
	assert.Contains(t, stdout.String(), "# tclaude sourceHash: source-1")
	assert.Contains(t, stdout.String(), "# tclaude semanticHash: semantic-1")
	parsed, err := model.Parse(stdout.Bytes())
	require.NoError(t, err, "show output must remain directly editable YAML")
	assert.Equal(t, "demo", parsed.Template.ID)
	assert.Equal(t, "/v1/process/templates/demo", calls[0].path)
}

func TestRunProcessTemplatesValidatePostsRawSourceAndFailsOnErrors(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{"sourceHash":"src","semanticHash":"sem","diagnostics":[{"scope":"node","targetId":"begin","severity":"error","code":"broken","message":"fix it"}]}`))
	var stdout, stderr bytes.Buffer

	rc := runProcessTemplatesValidate(&processTemplatesValidateParams{File: "-"}, strings.NewReader(processTemplateYAML), &stdout, &stderr)

	assert.Equal(t, rcInvalidArg, rc)
	require.Len(t, calls, 1)
	assert.Equal(t, http.MethodPost, calls[0].method)
	assert.Equal(t, "/v1/process/validate", calls[0].path)
	body, ok := calls[0].body.(processTemplateSourceRequest)
	require.True(t, ok, "body type=%T", calls[0].body)
	assert.Equal(t, processTemplateYAML, body.Source)
	assert.Contains(t, stdout.String(), "ERROR broken [node:begin] fix it")
	assert.Contains(t, stdout.String(), "sourceHash=src")
}

func TestRunProcessTemplatesValidateRendersStableCardinalityCode(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{"sourceHash":"src","semanticHash":"","diagnostics":[{"scope":"template","severity":"error","code":"normalized_edge_limit","message":"normalized edge count exceeds 4096 (counted at least 4097, including the synthetic start edge when present)"}]}`))
	var stdout, stderr bytes.Buffer

	rc := runProcessTemplatesValidate(&processTemplatesValidateParams{File: "-"}, strings.NewReader(processTemplateYAML), &stdout, &stderr)

	assert.Equal(t, rcInvalidArg, rc)
	assert.Contains(t, stdout.String(), "ERROR normalized_edge_limit [template]")
	assert.NotContains(t, stdout.String(), "node-")
}

func TestRunProcessTemplatesSaveRejectsCompactAliasCardinalityLocally(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{}`))
	var stdout, stderr bytes.Buffer
	source := compactAliasProcessTemplate(64, 64)
	require.Less(t, len(source), 4<<20)

	rc := runProcessTemplatesSave(&processTemplatesSaveParams{File: "-"}, strings.NewReader(source), &stdout, &stderr)

	assert.Equal(t, rcInvalidArg, rc)
	assert.Empty(t, calls, "local raw guard rejects before contacting agentd")
	assert.Contains(t, stderr.String(), "ERROR normalized_edge_limit [template]")
}

func TestRunProcessTemplatesSaveRejectsMalformedGraphKeyLocally(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{}`))
	var stdout, stderr bytes.Buffer
	source := `apiVersion: tclaude.dev/v1alpha1
kind: ProcessTemplate
id: malformed-key
nodes:
  ? [malformed]
  : {type: end}
`

	rc := runProcessTemplatesSave(&processTemplatesSaveParams{File: "-"}, strings.NewReader(source), &stdout, &stderr)

	assert.Equal(t, rcInvalidArg, rc)
	assert.Empty(t, calls, "local raw guard rejects before contacting agentd")
	assert.Contains(t, stderr.String(), "ERROR invalid_graph_key [template]")
}

func TestRunProcessTemplatesSaveRejectsSemanticDiagnosticFloodLocally(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{}`))
	var stdout, stderr bytes.Buffer
	tmpl := &model.Template{
		APIVersion: model.APIVersion, Kind: model.Kind, ID: "semantic-budget", Start: "source",
		Nodes: map[string]model.Node{
			"source": {
				Type: model.NodeTypeTask,
				Performer: &model.Performer{Kind: model.PerformerAgent,
					Prompt: strings.Repeat("{{ params.missing }}", 100_000)},
				Next: model.Next{"pass": "target"},
			},
			"target": {Type: model.NodeTypeEnd},
		},
	}
	source, err := model.CanonicalYAML(tmpl)
	require.NoError(t, err)
	require.Less(t, len(source), model.MaxProcessTemplateSourceBytes)

	rc := runProcessTemplatesSave(&processTemplatesSaveParams{File: "-"}, bytes.NewReader(source), &stdout, &stderr)

	assert.Equal(t, rcInvalidArg, rc)
	assert.Empty(t, calls, "local diagnostic budget rejects before contacting agentd")
	assert.Contains(t, stderr.String(), "ERROR template_diagnostic_budget [template]")
}

func TestRenderLocalGraphCardinalityDiagnosticsIncludesPredecodeRejections(t *testing.T) {
	for _, code := range []string{
		model.DiagnosticCodeDiagnosticBudget,
		model.DiagnosticCodeInvalidGraphKey,
		model.DiagnosticCodeInvalidGraphShape,
	} {
		t.Run(code, func(t *testing.T) {
			var stderr bytes.Buffer
			found := renderLocalGraphCardinalityDiagnostics(model.Diagnostics{{
				Severity: model.SeverityError,
				Code:     code,
				Message:  "bounded predecode rejection",
			}}, &stderr)
			assert.True(t, found)
			assert.Contains(t, stderr.String(), "ERROR "+code+" [template]")
		})
	}
}

func compactAliasProcessTemplate(nodeCount, outcomes int) string {
	var source strings.Builder
	source.WriteString("apiVersion: tclaude.dev/v1alpha1\nkind: ProcessTemplate\nid: aliases\nstart: n000\nnodes:\n")
	for nodeIndex := 0; nodeIndex < nodeCount; nodeIndex++ {
		fmt.Fprintf(&source, "  n%03d:\n    type: end\n    next: ", nodeIndex)
		if nodeIndex == 0 {
			source.WriteString("&shared\n")
			for outcome := 0; outcome < outcomes; outcome++ {
				fmt.Fprintf(&source, "      outcome-%03d: n000\n", outcome)
			}
		} else {
			source.WriteString("*shared\n")
		}
	}
	return source.String()
}

func TestRunProcessTemplatesSaveSendsCASAndAskHuman(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{"ref":"demo@sha256:new","semanticHash":"new","sourceHash":"new-source","actor":"agent:agt_writer","diagnostics":[]}`))
	var stdout, stderr bytes.Buffer

	rc := runProcessTemplatesSave(&processTemplatesSaveParams{
		File: "-", ExpectSourceHash: "old-source", AskHuman: "30s",
	}, strings.NewReader(processTemplateYAML), &stdout, &stderr)

	require.Equal(t, rcOK, rc, "stderr=%q", stderr.String())
	require.Len(t, calls, 1)
	assert.Equal(t, "/v1/process/templates/demo", calls[0].path)
	body, ok := calls[0].body.(processTemplateSourceRequest)
	require.True(t, ok, "body type=%T", calls[0].body)
	assert.Equal(t, "old-source", body.SourceHash)
	assert.Equal(t, 30*time.Second, calls[0].opts.AskHuman)
	assert.Contains(t, stdout.String(), "Saved process template \"demo\"")
	assert.Contains(t, stdout.String(), "actor=agent:agt_writer")
}

func TestRunProcessTemplatesSavePreservesStructuredConflictGuidance(t *testing.T) {
	prevAvail, prevReq := DaemonAvailableImpl, agentwire.DaemonRequestImpl
	t.Cleanup(func() { DaemonAvailableImpl, agentwire.DaemonRequestImpl = prevAvail, prevReq })
	DaemonAvailableImpl = func() bool { return true }
	agentwire.DaemonRequestImpl = func(string, string, any, any, agentwire.DaemonOpts) error {
		raw := []byte(`{"error":"template head changed since it was opened","code":"process_template_conflict","currentSourceHash":"current-src","currentRef":"demo@sha256:current"}`)
		return &agentwire.DaemonError{
			Status: http.StatusConflict, Code: "process_template_conflict",
			Msg: "template head changed since it was opened", Raw: raw,
		}
	}
	var stdout, stderr bytes.Buffer

	rc := runProcessTemplatesSave(&processTemplatesSaveParams{
		File: "-", ExpectSourceHash: "stale-src",
	}, strings.NewReader(processTemplateYAML), &stdout, &stderr)

	assert.Equal(t, rcIOFailure, rc)
	assert.Contains(t, stderr.String(), "code=process_template_conflict")
	assert.Contains(t, stderr.String(), "currentRef=demo@sha256:current")
	assert.Contains(t, stderr.String(), "currentSourceHash=current-src")
	assert.Contains(t, stderr.String(), "show demo")
	assert.Contains(t, stderr.String(), "--expect-source-hash current-src")
	assert.Contains(t, stderr.String(), "Never blind-overwrite")
}
