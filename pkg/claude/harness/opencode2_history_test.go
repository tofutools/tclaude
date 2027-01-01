package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const oc2Source = "ses_eb20f3d2-3823-4142-a457-b73a486016b2"
const oc2Example = `{"info":{"id":"` + oc2Source + `","outcome":"succeeded","time":{"idle":2,"busy":1}},"messages":[
{"id":"msg_a","type":"user","text":"hello","files":[]},
{"id":"msg_b","type":"assistant","model":{"id":"mock","providerID":"lab"},"time":{"completed":1},"content":[{"type":"text","text":"world"}],"finish":"stop"},
{"id":"msg_c","type":"idle","outcome":"succeeded"}]}`

func TestOpenCode2Transfer(t *testing.T) {
	h := openCode2History{}
	require.NoError(t, h.Validate([]byte(oc2Example), oc2Source))
	require.Error(t, h.Validate([]byte(oc2Example), "ses_nativeV1"))
	for _, v := range [][2]string{
		{"msg_b", "msg_a"}, {"\"busy\":1", "\"busy\":3"}, {`"files":[]`, `"files":[{"url":"file:///home/test"}]`}, {`"info":{`, `"info":{"permission":"allow",`}, {`"type":"text"`, `"type":"tool"`}, {`"completed":1`, `"completed":0`}, {"msg_a", "../msg_a"},
	} {
		require.Error(t, h.Validate([]byte(strings.Replace(oc2Example, v[0], v[1], 1)), oc2Source), v[1])
	}
	require.Error(t, h.Validate([]byte(oc2Example+"{}"), oc2Source))
	require.Error(t, h.WithLimits(100, 0).Validate([]byte(oc2Example), oc2Source))
	require.Error(t, h.WithLimits(0, 40).Validate([]byte(oc2Example), oc2Source))
}

// Shapes from standalone 2.7.0 exports against a loopback provider.
func TestOpenCode2FinishedParts(t *testing.T) {
	for tool, metadata := range map[string]string{
		"read":    `{"truncated":false}`,
		"grep":    `{"matches":0,"truncated":false}`,
		"glob":    `{"count":2,"truncated":false}`,
		"shell":   `{"status":"completed","exit":0,"truncated":false}`,
		"write":   `{"files":[{"file":"hello","status":"added","patch":"example","additions":1,"deletions":0}],"truncated":false}`,
		"edit":    `{"files":[{"file":"hello","status":"modified","patch":"diff","additions":1,"deletions":1}],"truncated":false}`,
		"missing": "", "reasoning": "",
	} {
		t.Run(tool, func(t *testing.T) {
			state := `{"status":"completed","input":{"path":"hello"},"content":[{"type":"text","text":"ok"}],"metadata":` + metadata + `}`
			if tool == "missing" {
				state = `{"status":"error","input":{"path":"missing"},"error":{"type":"tool.execution","message":"File not found"}}`
			}
			part := `{"type":"tool","id":"call_demo","name":"` + tool + `","executed":false,"time":{"created":1,"completed":2},"state":` + state + `}`
			if tool == "reasoning" {
				part = `{"type":"reasoning","text":"example","time":{"created":1,"completed":2},"native":{"reasoningField":"reasoning_content"}}`
			}
			raw := strings.Replace(oc2Example, `{"type":"text","text":"world"}`, part, 1)
			h := openCode2History{}
			doc, err := h.decode(strings.NewReader(raw), oc2Source)
			require.NoError(t, err)
			b, err := json.Marshal(doc.Messages[1].Content[0])
			require.NoError(t, err)
			require.JSONEq(t, part, string(b))
		})
	}
}

func TestOpenCode2AmbiguousImport(t *testing.T) {
	const cli = `#!/bin/sh
set -eu
if [ "$1" = --version ]; then echo 2.7.0; exit; fi
case "$3" in
 import) cp "$4" "$HOME/saved";exit 1;;
 export) if [ "$MISMATCH" = yes ]; then sed 's/hello/other/' "$HOME/saved";else cat "$HOME/saved";fi;;
 delete) echo "$4" > "$HOME/deleted";;
 *) exit 2;;
esac
`
	for _, mismatch := range []string{"yes", "no"} {
		t.Run(mismatch, func(t *testing.T) {
			home := testutil.CanonicalTempDir(t)
			t.Setenv("HOME", home)
			t.Setenv("MISMATCH", mismatch)
			t.Setenv("PATH", home+":/usr/bin:/bin")
			require.NoError(t, os.WriteFile(filepath.Join(home, "opencode2"), []byte(cli), 0700))
			_, _, err := (openCode2History{}).Import([]byte(oc2Example), oc2Source, home)
			require.Error(t, err)
			saved, err := os.ReadFile(filepath.Join(home, "saved"))
			require.NoError(t, err)
			var doc oc2Document
			require.NoError(t, json.Unmarshal(saved, &doc))
			require.NotEqual(t, oc2Source, doc.Info.ID)
			deleted := filepath.Join(home, "deleted")
			if mismatch == "yes" {
				require.NoFileExists(t, deleted)
				return
			}
			got, err := os.ReadFile(deleted)
			require.NoError(t, err)
			require.Equal(t, doc.Info.ID, strings.TrimSpace(string(got)))
		})
	}
}

func TestOpenCode2OmitProviderMetadata(t *testing.T) {
	raw := strings.Replace(oc2Example, `{"type":"text","text":"world"}`, `{"type":"reasoning","text":"example","native":{"item_id":"opaque","signature":"private"}}`, 1)
	h := openCode2History{}
	doc, err := h.decode(strings.NewReader(raw), oc2Source)
	require.NoError(t, err)
	b, err := h.encode(doc)
	require.NoError(t, err)
	require.Contains(t, string(b), `"text":"example"`)
	require.NotContains(t, string(b), `"native"`)
}
