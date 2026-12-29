package agent

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

func TestStartInFolder(t *testing.T) {
	refusal := func(now, decide string) error {
		return &agentwire.DaemonError{Status: 409, Code: "start_folder_changed", Msg: "refused",
			Raw: []byte(`{"start_folder":{"was":"/a","now":"` + now + `","decide":` + decide + `}}`)}
	}
	for name, tc := range map[string]struct {
		answers, decide string
		terminal        bool
		sent            []string
		started, fails  bool
	}{
		"yes to each new folder": {"y\ny\n", "true", true, []string{"", "/b", "/c"}, true, false},
		"no":                     {"n\n", "true", true, []string{""}, false, false},
		"no terminal":            {"y\n", "true", false, []string{""}, false, false},
		"an agent":               {"y\n", "false", true, []string{""}, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			var sent []string
			prompt := startFolderPrompt{in: strings.NewReader(tc.answers), terminal: tc.terminal, out: &out}
			started, err := prompt.startInFolder("worker", "", func(folder string) error {
				sent = append(sent, folder)
				switch folder {
				case "":
					return refusal("/b", tc.decide)
				case "/b":
					return refusal("/c", tc.decide)
				}
				return nil
			})
			assert.Equal(t, tc.sent, sent)
			assert.Equal(t, tc.started, started)
			assert.Equal(t, tc.fails, err != nil)
		})
	}
	other := errors.New("other")
	_, err := startFolderPrompt{}.startInFolder("worker", "/b/", func(folder string) error {
		assert.Equal(t, "/b", folder)
		return other
	})
	require.ErrorIs(t, err, other)
}
