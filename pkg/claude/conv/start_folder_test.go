package conv

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/resumeprovenance"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestAskStartFolder(t *testing.T) {
	for name, tc := range map[string]struct {
		mode, accepted, answer string
		terminal, start, asked bool
	}{
		"yes":                {harness.ClaudeSandboxOn, "", "y\n", true, true, true},
		"no":                 {harness.ClaudeSandboxOn, "", "\n", true, false, true},
		"no terminal":        {harness.ClaudeSandboxOn, "", "y\n", false, false, true},
		"accepted before":    {harness.ClaudeSandboxOn, "new", "", false, true, false},
		"another one before": {harness.ClaudeSandboxOn, "work-before", "", false, false, true},
		"no sandbox":         {harness.ClaudeSandboxOff, "", "", false, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			setupTestDB(t)
			root := testutil.CanonicalTempDir(t)
			at := func(name string) string { return filepath.Join(root, name) }
			require.NoError(t, os.Mkdir(at("work"), 0o755))
			require.NoError(t, os.Mkdir(at("new"), 0o755))
			captured, err := resumeprovenance.Capture(at("work"))
			require.NoError(t, err)
			recorded, err := resumeprovenance.Encode(captured)
			require.NoError(t, err)
			require.NoError(t, db.SaveSession(&db.SessionRow{ID: "start-folder", ConvID: resumeConvClaude, Harness: harness.DefaultName,
				Cwd: at("work"), HarnessBuiltinMode: tc.mode, ResumeProvenance: recorded}))
			rc := &resolvedConv{ConvID: resumeConvClaude, Harness: harness.DefaultName, ProjectPath: at("work")}

			var out bytes.Buffer
			folder, start, err := askStartFolder(rc, "", strings.NewReader(""), false, &out)
			require.NoError(t, err)
			assert.True(t, start, "the way hasn't changed")
			assert.Equal(t, at("work"), folder)

			require.NoError(t, os.Rename(at("work"), at("work-before")))
			require.NoError(t, os.Symlink(at("new"), at("work")))
			accepted := tc.accepted
			if accepted != "" {
				accepted = at(accepted)
			}
			folder, start, err = askStartFolder(rc, accepted, strings.NewReader(tc.answer), tc.terminal, &out)
			require.NoError(t, err)
			assert.Equal(t, tc.start, start)
			assert.Equal(t, tc.asked, strings.Contains(out.String(), "now leads to  "+at("new")))
			if start && tc.mode == harness.ClaudeSandboxOn {
				assert.Equal(t, at("new"), folder)
			}

			// After a start in the new folder that's the one, whatever the
			// conversation names as its own.
			captured, err = resumeprovenance.Capture(at("new"))
			require.NoError(t, err)
			recorded, err = resumeprovenance.Encode(captured)
			require.NoError(t, err)
			require.NoError(t, db.SetSessionResumeProvenance("start-folder", recorded))
			require.NoError(t, os.Remove(at("work")))
			require.NoError(t, os.Mkdir(at("work"), 0o755))
			folder, start, err = askStartFolder(rc, "", strings.NewReader(""), false, &out)
			require.NoError(t, err)
			assert.True(t, start)
			if tc.mode == harness.ClaudeSandboxOn {
				assert.Equal(t, at("new"), folder)
			}
		})
	}
}
