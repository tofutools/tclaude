package agentd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/launcher"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// resolveLimitsForTest parses args as `agentd serve` does and resolves the
// limits with env as the whole environment.
func resolveLimitsForTest(t *testing.T, env map[string]string, flags map[attachmentLimitKind]string) (resolvedAttachmentLimits, error) {
	t.Helper()
	var args []string
	for kind, value := range flags {
		args = append(args, "--"+attachmentLimitSpecs[kind].flag+"="+value)
	}
	p := parseServeArgsForTest(t, args...)
	return resolveAttachmentLimits(p, func(k string) string { return env[k] })
}

func parseServeArgsForTest(t *testing.T, args ...string) *serveParams {
	t.Helper()
	var got *serveParams
	cmd := boa.CmdT[serveParams]{
		Use: "serve", ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *serveParams, _ *cobra.Command, _ []string) { got = p },
	}.ToCobra()
	cmd.SetArgs(args)
	require.NoError(t, cmd.Execute())
	require.NotNil(t, got)
	return got
}

func applyLimitsForTest(t *testing.T, r resolvedAttachmentLimits) (log, out string) {
	t.Helper()
	old := humanMessageAttachmentLimits
	t.Cleanup(func() { humanMessageAttachmentLimits = old })
	logs := captureSlog(t)
	var buf bytes.Buffer
	r.apply(&buf)
	return logs.String(), buf.String()
}

func TestAttachmentLimitDefaults(t *testing.T) {
	want := attachmentLimits{512 << 20, 2 << 30, 1000, 10000}
	assert.Equal(t, want, humanMessageAttachmentLimits)
	r, err := resolveLimitsForTest(t, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, want, r.values)

	log, out := applyLimitsForTest(t, r)
	assert.Empty(t, out)
	assert.Equal(t, 1, strings.Count(log, "\n"), "one line: %s", log)
	assert.Contains(t, log, `level=INFO msg="attachment limits" max_bytes_per_agent="512 MiB" max_bytes_per_agent_source=default max_bytes_total="2 GiB" max_bytes_total_source=default max_files_per_agent="1000 files" max_files_per_agent_source=default max_files_total="10000 files" max_files_total_source=default`)
}

func TestAttachmentLimitPrecedence(t *testing.T) {
	for i, spec := range attachmentLimitSpecs {
		kind := attachmentLimitKind(i)
		t.Run(spec.flag, func(t *testing.T) {
			r, err := resolveLimitsForTest(t, map[string]string{spec.env: "7"}, nil)
			require.NoError(t, err)
			want := defaultAttachmentLimits()
			want[kind] = 7
			assert.Equal(t, want, r.values, "only the limit the variable names")
			assert.Equal(t, "variable", r.sources[kind])

			// A valid flag wins, also over a variable that is invalid.
			for _, env := range []string{"7", "lots"} {
				r, err = resolveLimitsForTest(t, map[string]string{spec.env: env}, map[attachmentLimitKind]string{kind: "9"})
				require.NoError(t, err)
				assert.EqualValues(t, 9, r.values[kind])
				assert.Equal(t, "flag", r.sources[kind])
				assert.Empty(t, r.ignored)
			}

			for _, empty := range []string{"", "  "} {
				r, err = resolveLimitsForTest(t, map[string]string{spec.env: empty}, nil)
				require.NoError(t, err)
				assert.Equal(t, defaultAttachmentLimits(), r.values)
				assert.Equal(t, "default", r.sources[kind])
				assert.Empty(t, r.ignored)
			}
		})
	}
	r, err := resolveLimitsForTest(t, map[string]string{"TCLAUDE_ATTACHMENT_MAX_BYTES_TOTAL": "1.5 GiB"}, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 3<<29, r.values[attachmentBytesTotal])
}

func TestAttachmentLimitInvalidValues(t *testing.T) {
	for i, spec := range attachmentLimitSpecs {
		kind := attachmentLimitKind(i)
		bad := []string{"lots", "0", "-1", "99999999999999999999"}
		if spec.bytes {
			bad = append(bad, "9000000000TiB", "0.5", "5 PiB")
		} else {
			bad = append(bad, "10KiB", "1.5")
		}
		for _, value := range bad {
			t.Run(spec.flag+"="+value, func(t *testing.T) {
				_, err := resolveLimitsForTest(t, nil, map[attachmentLimitKind]string{kind: value})
				require.Error(t, err)
				assert.Contains(t, err.Error(), `--`+spec.flag+` "`+value+`"`)
				assert.Contains(t, err.Error(), spec.format())

				// The same value in the variable: the other limits keep
				// theirs, this one is the default, and the log says so.
				other := (kind + 1) % attachmentLimitCount
				r, err := resolveLimitsForTest(t, map[string]string{spec.env: value, attachmentLimitSpecs[other].env: "123456"}, nil)
				require.NoError(t, err)
				assert.Equal(t, spec.def, r.values[kind])
				assert.Equal(t, "default", r.sources[kind])
				assert.EqualValues(t, 123456, r.values[other])
				log, out := applyLimitsForTest(t, r)
				assert.Equal(t, r.values, humanMessageAttachmentLimits)
				for _, line := range strings.Split(log, "\n") {
					if strings.Contains(line, "level=ERROR") {
						assert.Contains(t, line, "variable="+spec.env)
						assert.Contains(t, line, value)
						assert.Contains(t, line, spec.format())
						assert.Contains(t, line, `default="`+spec.show(spec.def)+`"`)
					}
				}
				assert.Equal(t, 1, strings.Count(log, "level=ERROR"), log)
				assert.Contains(t, out, spec.env)
			})
		}
	}
	_, err := resolveLimitsForTest(t, nil, map[attachmentLimitKind]string{attachmentBytesTotal: ""})
	require.ErrorContains(t, err, "--attachment-max-bytes-total", "a flag given empty is a mistake, not unset")
}

// The four flags parse, take no shorthand, and an invalid one stops the
// daemon before it takes the lock or opens anything.
func TestAttachmentLimitFlagStopsServe(t *testing.T) {
	t.Setenv("HOME", testutil.CanonicalTempDir(t))
	cmd := serveCmd()
	for _, spec := range attachmentLimitSpecs {
		f := cmd.Flags().Lookup(spec.flag)
		require.NotNil(t, f, spec.flag)
		assert.Empty(t, f.Shorthand)
		assert.Contains(t, f.Usage, spec.env)
	}
	bad := "none"
	require.ErrorContains(t, runServe(&serveParams{AttachmentMaxFilesTotal: &bad}), "--attachment-max-files-total")
	_, err := os.Stat(config.DataDir() + "/agentd.lock")
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// runServe puts the limits into effect. A regular file at the socket path
// stops it right after that, before the database or any listener.
func TestServeAppliesAttachmentLimits(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", home)
	t.Setenv(agentipc.SocketEnv, "")
	for _, spec := range attachmentLimitSpecs {
		t.Setenv(spec.env, "") // the machine's own
	}
	t.Setenv("TCLAUDE_ATTACHMENT_MAX_BYTES_TOTAL", "5GiB")
	old := humanMessageAttachmentLimits
	t.Cleanup(func() { humanMessageAttachmentLimits = old })
	sock := filepath.Join(home, "not-a-socket")
	require.NoError(t, os.WriteFile(sock, nil, 0o600))

	err := runServe(parseServeArgsForTest(t, "--socket", sock, "--attachment-max-files-total", "77"))
	require.ErrorContains(t, err, "refusing to remove non-socket path")
	assert.Equal(t, attachmentLimits{512 << 20, 5 << 30, 1000, 77}, humanMessageAttachmentLimits)
}

// The launch profile and the autostart unit refuse a limit that would stop
// the daemon they start.
func TestServiceFlagsRefuseInvalidAttachmentLimit(t *testing.T) {
	for _, spec := range attachmentLimitSpecs {
		require.NoError(t, validateServeFlags([]string{"--" + spec.flag + "=7"}))
		require.ErrorContains(t, validateServeFlags([]string{"--" + spec.flag + "=5GiBs"}), "--"+spec.flag)
	}
}

func TestAttachmentLimitPerAgentAboveTotalWarns(t *testing.T) {
	r, err := resolveLimitsForTest(t, map[string]string{"TCLAUDE_ATTACHMENT_MAX_BYTES_PER_AGENT": "3GiB"}, nil)
	require.NoError(t, err)
	log, out := applyLimitsForTest(t, r)
	assert.EqualValues(t, 3<<30, humanMessageAttachmentLimits[attachmentBytesPerAgent])
	assert.Equal(t, 1, strings.Count(log, "level=WARN"), log)
	assert.Contains(t, log, `per_agent="3 GiB"`)
	assert.Contains(t, log, `total="2 GiB"`)
	assert.Contains(t, out, "the total still applies")
}

// The limits survive every way the daemon is started again: a restart keeps
// its flags and TCLAUDE_ variables, and a launch profile taken from the
// running daemon has both.
func TestAttachmentLimitsSurviveRestarts(t *testing.T) {
	swapTerminalLoginEnv(t, []string{"PATH=/usr/bin"}, nil)
	argv := []string{"/usr/local/bin/tclaude", "agentd", "serve"}
	environ := []string{"PATH=/usr/bin"}
	var tokens []string
	for _, spec := range attachmentLimitSpecs {
		argv = append(argv, "--"+spec.flag, "77")
		tokens = append(tokens, "--"+spec.flag+"=77")
		environ = append(environ, spec.env+"=88")
	}
	for _, kind := range []string{launcher.KindShell, launcher.KindLaunchd, launcher.KindSystemdUser} {
		got := envMap(first(restartEnviron(context.Background(), environ, launcher.Info{Kind: kind}, nil)))
		for _, spec := range attachmentLimitSpecs {
			assert.Equal(t, "88", got[spec.env], "%s: %s", kind, spec.env)
		}
	}
	s, _ := suggestLaunch(launcher.Info{Kind: launcher.KindShell}, argv, envMap(environ))
	var flags []string
	for _, f := range s.Flags {
		flags = append(flags, f.Arg)
	}
	assert.Equal(t, tokens, flags)
	env := map[string]launchEnvSuggestion{}
	for _, e := range s.Env {
		env[e.Key] = e
	}
	for _, spec := range attachmentLimitSpecs {
		assert.Equal(t, launchEnvSuggestion{Key: spec.env, Value: "88", Mode: "set"}, env[spec.env])
	}
}
