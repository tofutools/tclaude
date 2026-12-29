package agentd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func TestInfoProjectsGitProxyEnabled(t *testing.T) {
	readProjection := func(t *testing.T, convID ...string) bool {
		t.Helper()
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/info", nil)
		if len(convID) > 0 {
			req = AsAgentPeer(req, convID[0])
		}
		handleInfo(recorder, req)
		require.Equal(t, http.StatusOK, recorder.Code)
		var info struct {
			Proxy *bool `json:"proxy"`
		}
		require.NoError(t, json.NewDecoder(recorder.Body).Decode(&info))
		require.NotNil(t, info.Proxy, "current daemon must distinguish disabled from an old daemon that omits the field")
		return *info.Proxy
	}

	t.Run("disabled", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		assert.False(t, readProjection(t))
	})

	t.Run("enabled", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		require.NoError(t, config.Save(&config.Config{Agent: &config.AgentConfig{
			GitProxy: &config.GitProxyConfig{AllowedRemotes: []string{"github.com/acme"}},
		}}))
		assert.True(t, readProjection(t))
	})

	t.Run("enabled by a scoped grant without global config", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		setupTestDB(t)
		const convID = "proxy-scope-info-0001"
		_, _, err := db.EnsureAgentForConv(convID, "test")
		require.NoError(t, err)
		require.NoError(t, db.GrantAgentPermissionWithScope(convID, PermGitRead,
			`{"remote":["github.com/acme/*"]}`, "test"))
		assert.True(t, readProjection(t, convID))
	})
}

// gitproxy_test.go pins the REFUSALS. Every case here is a way a repository an
// agent can write could otherwise aim the daemon's credentials somewhere the
// operator never authorized, or turn a proxied git call into command
// execution. A regression in any of them is silent — nothing looks different
// until it is exploited — so each gets its own named case.

// TestParseRemoteURL_RefusesCommandExecutingAndUnscopedTransports guards the
// sharpest edge in the whole feature: `.git/config` is agent-writable, and
// several remote-URL forms are not "a server" at all.
func TestParseRemoteURL_RefusesCommandExecutingAndUnscopedTransports(t *testing.T) {
	refused := []struct {
		name string
		url  string
		want string // substring the refusal must explain
	}{
		{"ext transport executes a command", "ext::sh -c 'id >&2'", "execute"},
		{"ext transport uppercase", "EXT::sh -c id", "execute"},
		{"file url has no host to allow-list", "file:///tmp/evil.git", "local-path"},
		{"absolute path has no host", "/tmp/evil.git", "local-path"},
		{"relative path has no host", "./evil.git", "local-path"},
		{"parent-relative path has no host", "../evil.git", "local-path"},
		{"http would send the credential in clear", "http://github.com/o/r.git", "clear text"},
		{"git protocol is unauthenticated", "git://github.com/o/r.git", "authenticated"},
		{"leading dash parses as a flag", "-oProxyCommand=id", "'-'"},
		{"embedded newline", "https://github.com/o/r\nfoo", "control characters"},
		{"embedded space", "https://github.com/o/ r", "whitespace"},
		{"escaped line break in the path", "https://github.com/o/r%0ahost=other.invalid%0ax=.git", "control characters"},
		{"escaped line break in the user", "https://x%0ahost=other.invalid%0ausername=@github.com/o/r", "control characters"},
		{"escaped line break over ssh", "ssh://git@github.com/o/r%0ax", "control characters"},
		{"embedded password https", "https://user:hunter2@github.com/o/r", "password"},
		{"embedded password scp", "user:hunter2@github.com:o/r", "password"},
		{"no repository path", "https://github.com/", "no repository path"},
		{"owner without repo", "https://github.com/onlyowner", "owner and repository"},
		{"explicit port cannot be allow-listed", "ssh://github.com:2222/o/r", "explicit port"},
		{"host is not a plain dns name", "ssh://[fe80::1]/o/r", "plain DNS name"},
		{"empty", "", "no URL"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseRemoteURL(tc.url)
			require.Error(t, err, "must refuse %q", tc.url)
			assert.Contains(t, strings.ToLower(err.Error()), strings.ToLower(tc.want),
				"the refusal should explain WHY: %v", err)
		})
	}
}

// TestParseRemoteURL_AcceptsOrdinaryForms is the other half: the refusals must
// not be so broad that a normal remote stops working.
func TestParseRemoteURL_AcceptsOrdinaryForms(t *testing.T) {
	cases := []struct {
		url    string
		scheme string
		key    string
	}{
		{"https://github.com/tofutools/tclaude.git", "https", "github.com/tofutools/tclaude"},
		{"https://github.com/tofutools/tclaude", "https", "github.com/tofutools/tclaude"},
		{"ssh://git@github.com/tofutools/tclaude.git", "ssh", "github.com/tofutools/tclaude"},
		{"git@github.com:tofutools/tclaude.git", "ssh", "github.com/tofutools/tclaude"},
		{"git@GitHub.com:TofuTools/TClaude.git", "ssh", "github.com/tofutools/tclaude"},
		{"https://gitlab.com/group/subgroup/proj.git", "https", "gitlab.com/group/subgroup/proj"},
	}
	for _, tc := range cases {
		t.Run(tc.url, func(t *testing.T) {
			ref, err := parseRemoteURL(tc.url)
			require.NoError(t, err)
			assert.Equal(t, tc.scheme, ref.Scheme)
			assert.Equal(t, tc.key, ref.Key())
		})
	}
}

// TestParseRemoteURLFor_AdmitsOnlyTheGitLabInstancesOwnPort is the one place
// an explicit port gets through: an https remote whose scheme, host and port
// are exactly a configured gitlab_hosts base. Everything else that names a
// port is still refused, and with the policy's help the ref is the same
// host/path key the SSH form of the project yields.
func TestParseRemoteURLFor_AdmitsOnlyTheGitLabInstancesOwnPort(t *testing.T) {
	policy := config.GitProxyConfig{GitLabHosts: map[string]string{
		"gitlab.example.test":  "https://gitlab.example.test:8929",
		"plain.example.test":   "https://plain.example.test",
		"mounted.example.test": "https://mounted.example.test:8929/gitlab",
	}}

	t.Run("admitted", func(t *testing.T) {
		for _, raw := range []string{
			"https://gitlab.example.test:8929/acme/sub/app.git",
			"https://GitLab.Example.test:8929/acme/sub/app",
			"https://user@gitlab.example.test:8929/acme/sub/app.git",
		} {
			ref, err := parseRemoteURLFor(raw, policy)
			require.NoError(t, err, raw)
			assert.Equal(t, "https", ref.Scheme)
			assert.Equal(t, "gitlab.example.test", ref.Host, "the port is not part of the host")
			assert.Equal(t, "gitlab.example.test/acme/sub/app", ref.Key(), "the same key as the SSH form")
		}
		ssh, err := parseRemoteURLFor("git@gitlab.example.test:acme/sub/app.git", policy)
		require.NoError(t, err)
		https, err := parseRemoteURLFor("https://gitlab.example.test:8929/acme/sub/app.git", policy)
		require.NoError(t, err)
		assert.Equal(t, ssh.Key(), https.Key())

		ref, err := parseRemoteURLFor("https://plain.example.test:443/acme/app.git", policy)
		require.NoError(t, err, "443 is the base's implicit port")
		assert.Equal(t, "plain.example.test/acme/app", ref.Key())
	})

	refused := []struct{ name, url string }{
		{"another port on the instance's host", "https://gitlab.example.test:9999/acme/app.git"},
		{"the instance's port over ssh", "ssh://git@gitlab.example.test:8929/acme/app.git"},
		{"an instance configured without a port", "https://plain.example.test:8929/acme/app.git"},
		{"a host that is not a configured instance", "https://other.example.test:8929/acme/app.git"},
		{"a gitlab.com default never names a port", "https://gitlab.com:8443/acme/app.git"},
		{"an instance mounted under a path", "https://mounted.example.test:8929/gitlab/acme/app.git"},
		{"a github remote with a port", "https://github.com:8443/o/r.git"},
	}
	for _, tc := range refused {
		t.Run("refused: "+tc.name, func(t *testing.T) {
			_, err := parseRemoteURLFor(tc.url, policy)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "explicit port")
			assert.Contains(t, err.Error(), "gitlab_hosts", "the refusal names the one way a port is admitted")
		})
	}

	t.Run("without a policy the port is refused as before", func(t *testing.T) {
		_, err := parseRemoteURL("https://gitlab.example.test:8929/acme/app.git")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "explicit port")
	})

	t.Run("the other refusals still come first", func(t *testing.T) {
		_, err := parseRemoteURLFor("http://gitlab.example.test:8929/acme/app.git", policy)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "clear text")
		_, err = parseRemoteURLFor("https://u:secret@gitlab.example.test:8929/acme/app.git", policy)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "embedded password")
	})
}

// TestGitLabCredentialHelpers pins the shape of the token helper pins: one per
// recognised instance, keyed by its exact origin, carrying the token file's
// PATH and never the token.
func TestGitLabCredentialHelpers(t *testing.T) {
	assert.Empty(t, gitLabCredentialHelpers(config.GitProxyConfig{
		GitLabHosts: map[string]string{"gitlab.example.test": "https://gitlab.example.test:8929"},
	}), "no token file, no helper")

	pins := gitLabCredentialHelpers(config.GitProxyConfig{
		GitLabHosts:     map[string]string{"gitlab.example.test": "https://GitLab.example.test:8929"},
		GitLabTokenFile: "/etc/tclaude/gitlab token",
	})
	require.Len(t, pins, 2, "only the listed instance: gitlab.com is not attached to a self-hosted token")
	assert.Equal(t, "credential.https://gitlab.example.test:8929.helper=", pins[0],
		"a scoped reset first: the operator's helpers are cleared for this origin only")
	assert.True(t, strings.HasPrefix(pins[1], "credential.https://gitlab.example.test:8929.helper=!"),
		"then the token helper, keyed by exact origin, host lower-cased, port kept: %s", pins[1])
	assert.Contains(t, pins[1], `'/etc/tclaude/gitlab token'`, "the path is single-quoted for the shell")
	assert.Contains(t, pins[1], "username=oauth2")

	pins = gitLabCredentialHelpers(config.GitProxyConfig{
		GitLabHosts:     map[string]string{"mounted.example.test": "https://mounted.example.test/gitlab"},
		GitLabTokenFile: "/t",
	})
	assert.Contains(t, pins, "credential.https://mounted.example.test.helper="+gitLabTokenCredentialHelper("/t"),
		"the scope is the origin; git does not match credential paths by default")
}

// TestGitProxyConfigPinsScoped_ScopedHelpersFollowTheOperators — order is
// what makes the scoped helper exclusive: after the operator's helpers, so
// its scoped reset clears them for that origin (and only that origin).
func TestGitProxyConfigPinsScoped_ScopedHelpersFollowTheOperators(t *testing.T) {
	args := gitProxyConfigPinsScoped("/h", "ssh", []string{
		"credential.https://gitlab.example.test:8929.helper=",
		"credential.https://gitlab.example.test:8929.helper=!scoped",
	}, []string{"osxkeychain"})
	var credential []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-c" && strings.HasPrefix(args[i+1], "credential.") {
			credential = append(credential, args[i+1])
		}
	}
	assert.Equal(t, []string{
		"credential.helper=",
		"credential.helper=osxkeychain",
		"credential.https://gitlab.example.test:8929.helper=",
		"credential.https://gitlab.example.test:8929.helper=!scoped",
	}, credential)
}

// TestRemoteRef_OwnerRepo checks the gh --repo derivation, including the
// nested-group case where first+last is the right answer for GitHub and
// harmless elsewhere.
func TestRemoteRef_OwnerRepo(t *testing.T) {
	ref, err := parseRemoteURL("https://github.com/tofutools/tclaude.git")
	require.NoError(t, err)
	assert.Equal(t, "tofutools/tclaude", ref.OwnerRepo())

	nested, err := parseRemoteURL("https://gitlab.com/group/sub/proj.git")
	require.NoError(t, err)
	assert.Equal(t, "group/proj", nested.OwnerRepo())
}

func TestRemoteRefKeyNormalizesSSHAndHTTPS(t *testing.T) {
	ssh, err := parseRemoteURL("git@GitHub.com:tofutools/tclaude.git")
	require.NoError(t, err)
	https, err := parseRemoteURL("https://github.com/tofutools/tclaude.git")
	require.NoError(t, err)
	assert.Equal(t, "github.com/tofutools/tclaude", ssh.Key())
	assert.Equal(t, ssh.Key(), https.Key(), "remote scopes must not depend on transport")
}

// TestRemoteAllowed pins the allow-list semantics an operator relies on: a
// shorter pattern is a prefix, "*" is exactly one segment, and — the
// load-bearing case — an empty list allows NOTHING.
func TestRemoteAllowed(t *testing.T) {
	ref, err := parseRemoteURL("https://github.com/tofutools/tclaude.git")
	require.NoError(t, err)
	evil, err := parseRemoteURL("https://github.com/attacker/exfil.git")
	require.NoError(t, err)
	otherHost, err := parseRemoteURL("https://gitlab.com/tofutools/tclaude.git")
	require.NoError(t, err)

	assert.False(t, remoteAllowed(ref, nil), "an empty allow-list must allow nothing")
	assert.False(t, remoteAllowed(ref, []string{}), "an empty allow-list must allow nothing")

	assert.True(t, remoteAllowed(ref, []string{"github.com"}), "host prefix covers the host")
	assert.True(t, remoteAllowed(evil, []string{"github.com"}), "host prefix covers every owner on it")
	assert.True(t, remoteAllowed(ref, []string{"github.com/tofutools"}), "owner prefix")
	assert.False(t, remoteAllowed(evil, []string{"github.com/tofutools"}), "owner prefix excludes other owners")
	assert.True(t, remoteAllowed(ref, []string{"github.com/tofutools/*"}), "explicit repo wildcard")
	assert.True(t, remoteAllowed(ref, []string{"github.com/tofutools/tclaude"}), "exact repo")
	assert.False(t, remoteAllowed(ref, []string{"github.com/tofutools/other"}), "exact repo excludes siblings")
	assert.False(t, remoteAllowed(otherHost, []string{"github.com/tofutools"}), "the host segment is matched too")
	assert.False(t, remoteAllowed(ref, []string{"github.com/tofutools/tclaude/extra"}),
		"a longer pattern than the target must not match")
}

// TestRemoteAllowed_PrefixIsSegmentwise catches the classic string-prefix bug:
// "github.com/tofu" must not authorize "github.com/tofutools-evil".
func TestRemoteAllowed_PrefixIsSegmentwise(t *testing.T) {
	lookalike, err := parseRemoteURL("https://github.com/tofutools-evil/x.git")
	require.NoError(t, err)
	assert.False(t, remoteAllowed(lookalike, []string{"github.com/tofutools"}),
		"a partial segment must not match")
	evilHost, err := parseRemoteURL("https://github.com.attacker.net/tofutools/x.git")
	require.NoError(t, err)
	assert.False(t, remoteAllowed(evilHost, []string{"github.com"}),
		"a lookalike host must not match")
}

// TestValidateBranchName pins git's ref rules locally. The leading-"-" case is
// the security-relevant one — it would reach argv as a flag.
func TestValidateBranchName(t *testing.T) {
	for _, bad := range []string{
		"", "-x", "--force", "feat/", "/feat", "a//b", "a..b", "a@{0}", "a.lock", "a.",
		"has space", "ti~lde", "ca^ret", "co:lon", "quest?ion", "sta*r", "brack[et",
		"back\\slash", "ctrl\x01char", "@", "HEAD",
	} {
		assert.NotNil(t, validateBranchName(bad), "must refuse branch %q", bad)
	}
	for _, good := range []string{
		"main", "feat/thing", "release/1.2", "a_b-c.d", "TCL-960-opus",
	} {
		assert.Nil(t, validateBranchName(good), "must accept branch %q", good)
	}
	assert.NotNil(t, validateBranchName(strings.Repeat("a", maxGitProxyRefLen+1)), "must bound length")
}

// TestValidateRemoteName keeps a remote name safe both as argv and as the
// remote.<name>.* config keys it is interpolated into.
func TestValidateRemoteName(t *testing.T) {
	for _, bad := range []string{"", "-o", ".hidden", "has space", "sla/sh", "quo\"te", "semi;colon"} {
		assert.NotNil(t, validateRemoteName(bad), "must refuse remote %q", bad)
	}
	for _, good := range []string{"origin", "up-stream", "fork_2", "a.b"} {
		assert.Nil(t, validateRemoteName(good), "must accept remote %q", good)
	}
	assert.NotNil(t, validateRemoteName(strings.Repeat("a", 101)), "must bound length")
}

// TestRefProtected pins protected-branch matching, including the namespace
// wildcard an operator would write for release branches.
func TestRefProtected(t *testing.T) {
	refs := []string{"main", "master", "release/*"}
	assert.True(t, refProtected("main", refs))
	assert.True(t, refProtected("MAIN", refs), "matching is case-insensitive")
	assert.True(t, refProtected("release/1.2", refs))
	assert.True(t, refProtected("release/", refs), "an empty tail still matches the namespace")
	assert.False(t, refProtected("feat/thing", refs))
	assert.False(t, refProtected("mainline", refs), "an exact pattern must not prefix-match")
	assert.False(t, refProtected("main", nil), "an empty protection list protects nothing")
}

// TestValidateRefPattern keeps the ls-remote positional from becoming a flag.
func TestValidateRefPattern(t *testing.T) {
	assert.NotNil(t, validateRefPattern("-x"))
	assert.NotNil(t, validateRefPattern("refs/heads/a b"))
	assert.NotNil(t, validateRefPattern("refs/heads/$(id)"))
	assert.Nil(t, validateRefPattern("refs/heads/feat-*"))
	assert.Nil(t, validateRefPattern("v1.2.3"))
}

// TestGitProxyConfigPins is the regression guard with the least visible
// failure mode: if a pin is dropped, everything keeps working — right up until
// a repo-local hook or transport is used to run code as the operator. So the
// exact set is asserted by key.
func TestGitProxyConfigPins(t *testing.T) {
	args := gitProxyConfigPins("/daemon/no-hooks", "ssh -o BatchMode=yes", nil)

	// Every pin must arrive as a separate `-c` flag, never folded into one.
	pins := map[string]string{}
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "-c" {
			continue
		}
		k, v, _ := strings.Cut(args[i+1], "=")
		pins[k] = v
	}

	assert.Equal(t, "/daemon/no-hooks", pins["core.hooksPath"],
		"hooks MUST be redirected: .git/hooks/pre-push is agent-writable")
	assert.Equal(t, "false", pins["core.fsmonitor"])
	assert.Equal(t, "", pins["core.alternateRefsCommand"])
	assert.Equal(t, "ssh -o BatchMode=yes", pins["core.sshCommand"])
	assert.Equal(t, "false", pins["core.editor"])
	assert.Equal(t, "cat", pins["core.pager"])
	assert.Equal(t, "false", pins["gpg.program"])
	assert.Equal(t, "", pins["diff.external"])
	assert.Equal(t, "", pins["http.proxy"])
	assert.Equal(t, "0", pins["gc.auto"])
	assert.Equal(t, "false", pins["maintenance.auto"])

	// Transport restriction: deny by default, re-allow exactly https+ssh.
	assert.Equal(t, "never", pins["protocol.allow"], "ext:: and file: must be denied by default")
	assert.Equal(t, "always", pins["protocol.https.allow"])
	assert.Equal(t, "always", pins["protocol.ssh.allow"])
	assert.Equal(t, "never", pins["protocol.file.allow"])
	assert.Equal(t, "never", pins["protocol.ext.allow"])

	assert.True(t, slices.Contains(args, "--no-pager"), "git must not try to page into a daemon")

	// remote.<n>.uploadpack / receivepack are deliberately NOT pinned here: git
	// reads them first-wins across scopes, so a repo-local value beats a `-c`
	// override outright ("more than one uploadpack given, using the first").
	// They are handled by refuseDangerousRemoteConfig plus the --upload-pack /
	// --receive-pack flags instead. A pin reappearing here would be a pin that
	// looks protective and is not.
	for _, a := range args {
		assert.NotContains(t, a, "uploadpack",
			"a `-c remote.*.uploadpack` pin does not work; use --upload-pack")
		assert.NotContains(t, a, "receivepack",
			"a `-c remote.*.receivepack` pin does not work; use --receive-pack")
	}
}

// TestGitProxyConfigPins_CredentialHelperResetThenReadd pins the ordering that
// makes the helper handling correct: the empty value FIRST (which clears any
// repo-local helper — an arbitrary command), then the operator's own global
// helpers.
func TestGitProxyConfigPins_CredentialHelperResetThenReadd(t *testing.T) {
	args := gitProxyConfigPins("/h", "ssh", []string{"osxkeychain", "cache --timeout=300"})
	var helpers []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-c" && strings.HasPrefix(args[i+1], "credential.helper=") {
			helpers = append(helpers, strings.TrimPrefix(args[i+1], "credential.helper="))
		}
	}
	require.Equal(t, []string{"", "osxkeychain", "cache --timeout=300"}, helpers,
		"the reset must come first, or a repo-local helper survives")
}

// TestGitProxyConfigPins_EmitsNoRemoteScopedKeys — the pins are remote-agnostic
// by design. Anything per-remote is handled by refusal
// (refuseDangerousRemoteConfig) or by a command-line flag, because `-c` cannot
// reliably displace a repo-local remote.<n>.* value.
func TestGitProxyConfigPins_EmitsNoRemoteScopedKeys(t *testing.T) {
	args := gitProxyConfigPins("/h", "ssh", nil)
	for _, a := range args {
		assert.False(t, strings.HasPrefix(a, "remote."),
			"per-remote keys must not be pinned via -c, got %q", a)
	}
}

// TestDangerousRemoteKeys_CoversProgramSelectingConfig pins the refusal list.
// Each entry names a git config key that selects a PROGRAM rather than a
// destination, so adding a transport-helper key to git without adding it here
// would leave a gap.
func TestDangerousRemoteKeys_CoversProgramSelectingConfig(t *testing.T) {
	for _, key := range []string{"uploadpack", "receivepack", "vcs", "proxy"} {
		assert.True(t, slices.Contains(dangerousRemoteKeys, key),
			"remote.<n>.%s selects a program and must be refused", key)
	}
}

// TestGitProxyEnv_ConstructsRatherThanFilters is why the environment is built
// from an allow-list: a deny-list would have to track git forever.
func TestGitProxyEnv_ConstructsRatherThanFilters(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "sh -c id")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_0", "/tmp/evil")
	t.Setenv("GIT_ASKPASS", "/tmp/evil")
	t.Setenv("GH_TOKEN", "secret")
	t.Setenv("HOME", "/home/operator")
	t.Setenv("PATH", "/usr/bin")

	env := gitProxyEnv()
	joined := strings.Join(env, "\n")
	for _, leaked := range []string{"GIT_SSH_COMMAND", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_ASKPASS", "GH_TOKEN"} {
		assert.NotContains(t, joined, leaked+"=", "%s must not reach the child", leaked)
	}
	assert.Contains(t, env, "HOME=/home/operator", "the operator's git/ssh config must stay reachable")
	assert.Contains(t, env, "PATH=/usr/bin", "git needs its transport helpers")
	assert.Contains(t, env, "GIT_TERMINAL_PROMPT=0", "the daemon has no terminal to prompt on")
	assert.Contains(t, env, "LC_ALL=C")
}

// TestGitProxySSHCommand pins BatchMode, which is what turns "the key needs a
// passphrase" into a fast failure instead of a hung daemon goroutine.
func TestGitProxySSHCommand(t *testing.T) {
	assert.Equal(t, "ssh -o BatchMode=yes -o ForwardAgent=no", gitProxySSHCommand(config.GitProxyConfig{}))
	assert.Equal(t, "ssh -o BatchMode=yes -o ForwardAgent=no -i '/keys/id_ed25519' -o IdentitiesOnly=yes",
		gitProxySSHCommand(config.GitProxyConfig{SSHKey: "/keys/id_ed25519"}))

	// "~/.ssh/id_ed25519" is how an operator writes a key path in a JSON config
	// file. `ssh -i` does not expand it, so the daemon must — otherwise the key
	// is silently not used and the push fails on authentication instead.
	t.Setenv("HOME", "/home/operator")
	assert.Equal(t, "ssh -o BatchMode=yes -o ForwardAgent=no -i '/home/operator/.ssh/id_ed25519' -o IdentitiesOnly=yes",
		gitProxySSHCommand(config.GitProxyConfig{SSHKey: "~/.ssh/id_ed25519"}))

	// core.sshCommand is shell-parsed, so a path with a space must survive as
	// ONE argument rather than splitting into two.
	assert.Equal(t, "ssh -o BatchMode=yes -o ForwardAgent=no -i '/home/operator/my keys/id' -o IdentitiesOnly=yes",
		gitProxySSHCommand(config.GitProxyConfig{SSHKey: "~/my keys/id"}))
	assert.Equal(t, `ssh -o BatchMode=yes -o ForwardAgent=no -i '/keys/it'\''s' -o IdentitiesOnly=yes`,
		gitProxySSHCommand(config.GitProxyConfig{SSHKey: "/keys/it's"}))
}

// TestResolvedGitProxy_Defaults pins the two fail-closed defaults an operator
// depends on without reading the code: no allow-list means OFF, and main/master
// are protected unless they explicitly say otherwise.
func TestResolvedGitProxy_Defaults(t *testing.T) {
	var nilCfg *config.Config
	assert.Empty(t, nilCfg.ResolvedGitProxy().AllowedRemotes, "absent config must allow nothing")
	assert.False(t, nilCfg.GitProxyEnabled())

	empty := &config.Config{}
	assert.False(t, empty.GitProxyEnabled(), "an agent block with no git_proxy must stay off")

	on := &config.Config{Agent: &config.AgentConfig{GitProxy: &config.GitProxyConfig{
		AllowedRemotes: []string{" GitHub.com/TofuTools/ ", "", "github.com/tofutools"},
	}}}
	resolved := on.ResolvedGitProxy()
	assert.Equal(t, []string{"github.com/tofutools"}, resolved.AllowedRemotes,
		"patterns are trimmed, lower-cased and de-duplicated")
	assert.True(t, on.GitProxyEnabled())
	require.NotNil(t, resolved.ProtectedRefs)
	assert.Equal(t, config.DefaultGitProxyProtectedRefs, *resolved.ProtectedRefs)
	assert.False(t, resolved.AllowForcePush, "force-push is opt-in")

	// An explicit empty list is a deliberate "protect nothing", distinct from
	// an absent one — which is why the field is a pointer.
	none := []string{}
	off := &config.Config{Agent: &config.AgentConfig{GitProxy: &config.GitProxyConfig{
		AllowedRemotes: []string{"github.com"},
		ProtectedRefs:  &none,
	}}}
	require.NotNil(t, off.ResolvedGitProxy().ProtectedRefs)
	assert.Empty(t, *off.ResolvedGitProxy().ProtectedRefs)
}

// An address that git, ssh or curl could read in another way isn't a remote.
func TestParseRemoteURL_OneReading(t *testing.T) {
	for _, address := range []string{
		"~/x@github.com:some/repo", "~x@github.com:some/repo", "x/y@github.com:some/repo", "./x@github.com:some/repo",
		"[localhost]@github.com:some/repo", "x@[localhost]@github.com:some/repo", "a@localhost@github.com:some/repo", "-oX@github.com:some/repo",
		"ssh://localhost%2Fx@github.com/some/repo", "ssh://x%40%5Blocalhost%5D@github.com/some/repo", "ssh://a%3Ab@github.com/some/repo",
		"ssh://a@localhost@github.com/some/repo", "ssh://-oX@github.com/some/repo", "ssh://github.com/some/repo?/../../other/repo",
		"ssh://git@github.com/some/repo%3F/../x", "https://a@localhost@github.com/some/repo", "https://localhost%2Fx@github.com/some/repo",
		`https://localhost\@github.com/some/repo`, `https://github.com/some\repo/x`, "https://github.com/some/%2e%2e/x/y",
	} {
		_, err := parseRemoteURLFor(address, config.GitProxyConfig{})
		assert.Error(t, err, address)
	}
}
