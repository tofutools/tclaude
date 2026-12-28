package processes

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
)

func TestProcessSnippetEnvelopeParityWithClipboardAuthority(t *testing.T) {
	source, err := os.ReadFile("../../agentd/dashboard/js/process-editor-clipboard.js")
	require.NoError(t, err)
	text := string(source)
	stringConstant := func(name string) string {
		match := regexp.MustCompile(`export const ` + name + ` = '([^']+)';`).FindStringSubmatch(text)
		require.Len(t, match, 2, name)
		return match[1]
	}
	integerConstant := func(name string) int {
		match := regexp.MustCompile(`export const ` + name + ` = ([0-9_]+);`).FindStringSubmatch(text)
		require.Len(t, match, 2, name)
		value, err := strconv.Atoi(strings.ReplaceAll(match[1], "_", ""))
		require.NoError(t, err)
		return value
	}
	assert.Equal(t, processSnippetEnvelopeKind, stringConstant("PROCESS_CLIPBOARD_KIND"))
	assert.Equal(t, processSnippetEnvelopeVersion, integerConstant("PROCESS_CLIPBOARD_VERSION"))
	assert.Contains(t, text, "export const PROCESS_CLIPBOARD_MAX_BYTES = 256 * 1024;")
	assert.Equal(t, 256*1024, db.MaxProcessSnippetEnvelopeBytes)
	assert.Equal(t, model.MaxNormalizedNodes, integerConstant("PROCESS_CLIPBOARD_MAX_NODES"))
	assert.Equal(t, model.MaxNormalizedEdges, integerConstant("PROCESS_CLIPBOARD_MAX_EDGES"))
	assert.Equal(t, processSnippetMaxNodeIDBytes, integerConstant("PROCESS_CLIPBOARD_MAX_ID"))
	assert.Equal(t, processSnippetMaxOutcomeUnits, integerConstant("PROCESS_CLIPBOARD_MAX_OUTCOME"))
	assert.Equal(t, processSnippetMaxCoordinate, integerConstant("PROCESS_CLIPBOARD_MAX_COORDINATE"))
}

func TestProcessSnippetWireFixturesMatchBrowserAuthority(t *testing.T) {
	raw, err := os.ReadFile("../../agentd/jstest/process-snippet-wire-fixtures.json")
	require.NoError(t, err)
	var fixtures struct {
		Cases []struct {
			Name          string          `json:"name"`
			Accepted      bool            `json:"accepted"`
			Envelope      json.RawMessage `json:"envelope"`
			OutcomeRepeat *struct {
				Value string `json:"value"`
				Count int    `json:"count"`
			} `json:"outcomeRepeat"`
		} `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(raw, &fixtures))
	require.NotEmpty(t, fixtures.Cases)
	for _, fixture := range fixtures.Cases {
		t.Run(fixture.Name, func(t *testing.T) {
			envelopeJSON := fixture.Envelope
			if fixture.OutcomeRepeat != nil {
				var envelope processSnippetEnvelope
				require.NoError(t, json.Unmarshal(envelopeJSON, &envelope))
				require.Len(t, envelope.Edges, 1)
				envelope.Edges[0].Outcome = strings.Repeat(fixture.OutcomeRepeat.Value, fixture.OutcomeRepeat.Count)
				encoded, encodeErr := json.Marshal(envelope)
				require.NoError(t, encodeErr)
				envelopeJSON = encoded
			}
			_, err := canonicalizeProcessSnippetEnvelope(envelopeJSON)
			if fixture.Accepted {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestProcessSnippetCanonicalEncodingMatchesJSONStringifyCharacters(t *testing.T) {
	doc := strings.Repeat("<>&", 20_000) + "\u2028\u2029" + `\u2028`
	raw := []byte(`{"kind":"tclaude/process-selection","version":1,"nodes":[{"id":"task","node":{"type":"task","doc":` +
		strconv.Quote(doc) + `},"position":{"x":1,"y":2}}],"edges":[]}`)
	canonical, err := canonicalizeProcessSnippetEnvelope(raw)
	require.NoError(t, err, "JSON.stringify-sized markup must stay below the shared 256 KiB boundary")
	assert.Contains(t, string(canonical), "<>&")
	assert.Contains(t, string(canonical), "\u2028\u2029", "JavaScript line separators remain literal UTF-8")
	assert.Contains(t, string(canonical), `\\u2028`, "a caller's literal backslash-u text is not unescaped")
}
