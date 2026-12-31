package agentd_test

// docshots_link_test.go is the sample behind the guide on linking two machines: the reader's
// laptop with alice, a hub, and the desktop with dora in a process of its own. They are linked
// for real, on loopback ports and under throwaway homes.

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/skillroots"
	"github.com/tofutools/tclaude/pkg/federation/hub"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// How far the two are linked when a walk-through begins: each fixture is what the one before
// ends with.
var linkFixtures = map[string]int{
	"learn-link":         linkNothing,
	"learn-link-joined":  linkJoined,
	"learn-link-trusted": linkTrusted,
	"learn-link-shared":  linkShared,
	"learn-link-admin":   linkAdmin,
}

const (
	linkNothing = iota // the hub runs, and the desktop is on it
	linkJoined
	linkTrusted
	linkShared
	linkAdmin
)

const (
	linkSpace = "home"
	// shownHub is the hub's address on the pictures. The real one is on a loopback port that
	// is another one each time.
	shownHub = "wss://hub.example:8470"
	// shownInvite is no invite of any hub. shots.json pastes the join code made of it.
	shownInvite = "tchi_000102030405060708090a0b0c0d0e0f1011121314151617"
	linkDora    = "d0d00000-0000-4000-8000-000000000001"
)

// linkCert is a certificate as the guide has the reader make one. The hub here has none: it's
// only for what the setup guide says of a code. Nobody has its key.
const linkCert = `-----BEGIN CERTIFICATE-----
MIIBTzCCAQGgAwIBAgIUPfM3Ewe7T3ovFVXYe+Yxah5cq84wBQYDK2VwMA4xDDAK
BgNVBAMMA2h1YjAeFw0yNjEyMzAwMzE4MTJaFw0zNjEyMjcwMzE4MTJaMA4xDDAK
BgNVBAMMA2h1YjAqMAUGAytlcAMhANb4GlmktHZXXxv0fhsKLHc+JD/omX8LzwSk
4aU+eKC3o3EwbzAdBgNVHQ4EFgQU3GgItmC2NUYCvC2rFHJbTyqj1nEwHwYDVR0j
BBgwFoAU3GgItmC2NUYCvC2rFHJbTyqj1nEwDwYDVR0TAQH/BAUwAwEB/zAcBgNV
HREEFTATggtodWIuZXhhbXBsZYcEwKgBCjAFBgMrZXADQQDm1LpXxuFsJTY+5eek
XNfTlZckKISJ9RnPCYAUbVKqcXvGR303aczsupJwxl5UTFSh0jowcCWTByIUuyLf
xoUO
-----END CERTIFICATE-----
`

// linkIdentity gives an instance always the same key, so that its ID and its fingerprint are
// the same on each picture. The key is no secret: it's in this file.
func linkIdentity(t *testing.T, seed byte) *proto.Identity {
	t.Helper()
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
	identity := &proto.Identity{Priv: priv, Pub: priv.Public().(ed25519.PublicKey)}
	require.NoError(t, proto.SaveIdentity(agentd.FederationKeyPath(), identity))
	return identity
}

func nameLinkNode(t *testing.T, name string) {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Federation = &config.FederationConfig{Name: name}
	require.NoError(t, config.Save(cfg))
}

// TestDocDesktop is the other machine, which linkLaptop starts as a child process.
func TestDocDesktop(t *testing.T) {
	if os.Getenv("TCLAUDE_DOC_DESKTOP") != "1" {
		t.Skip("fixture process for the pictures of the guide on linking two machines")
	}
	serveFleetFixtureInstance(t, func(f *testharness.Flow) {
		linkIdentity(t, 2)
		nameLinkNode(t, "desktop")
		f.HaveGroup("builders")
		seedLearnSession(t, f, learnAgent{conv: linkDora, title: "dora", model: "Sonnet 5.5", status: "idle", dir: learnProject, age: 40 * time.Minute, last: 2 * time.Minute})
		f.HaveMemberWithRole("builders", linkDora, "")
	})
}

// shownJoinCode is the join code on the pictures.
func shownJoinCode(t *testing.T) string {
	t.Helper()
	code, err := proto.EncodeJoinCode(proto.JoinCode{Hub: shownHub, Invite: shownInvite, Space: linkSpace, Expires: time.Now().UTC().Add(24 * time.Hour)})
	require.NoError(t, err)
	return code
}

// linkLaptop starts the hub and the desktop, and links them with the laptop, which mux serves,
// as far as the fixture says.
func linkLaptop(t *testing.T, mux http.Handler, stage int) http.Handler {
	t.Helper()
	agentd.ResetFederationForTest()
	t.Cleanup(agentd.ResetFederationForTest)
	identity := linkIdentity(t, 1)
	nameLinkNode(t, "laptop")

	store, err := hub.OpenStore(filepath.Join(t.TempDir(), "hub.sqlite"))
	require.NoError(t, err)
	h, err := hub.New(store, hub.Config{})
	require.NoError(t, err)
	hubSrv := httptest.NewServer(h.Handler())
	t.Cleanup(func() { h.Close(); hubSrv.Close(); _ = store.Close() })
	hubURL := "ws" + strings.TrimPrefix(hubSrv.URL, "http")
	joinCode := func() string {
		invite, err := store.CreateInvite(linkSpace, 24*time.Hour)
		require.NoError(t, err)
		code, err := proto.EncodeJoinCode(proto.JoinCode{Hub: hubURL, Invite: invite, Space: linkSpace, Expires: time.Now().UTC().Add(24 * time.Hour), CA: linkCert})
		require.NoError(t, err)
		return code
	}

	self := httptest.NewServer(sandboxStageReferer(mux))
	t.Cleanup(self.Close)
	laptop := &journeyNode{url: self.URL, client: &http.Client{Timeout: 10 * time.Second}}
	desktop := startFixtureNode(t, fixtureNodeOptions{testName: "TestDocDesktop", env: []string{"TCLAUDE_DOC_DESKTOP=1"}, timeout: "0"})
	status := func(n *journeyNode) map[string]any { return n.call(t, "GET", "/api/federation/status", nil, 200) }
	id := func(n *journeyNode) string { return status(n)["instance_id"].(string) }
	trust := func(n, peer *journeyNode, label string) {
		n.call(t, "POST", "/api/federation/peers/trust", map[string]any{"instance": id(peer), "level": "restricted", "label": label}, 200)
	}
	share := func(n, peer *journeyNode, group string) {
		for _, slug := range []string{agentd.PermMessageDirect, agentd.PermGroupsRosterRead, agentd.PermGroupsPresenceRead} {
			n.call(t, "POST", "/api/federation/grants", map[string]any{"peer": id(peer), "slug": slug, "scope": "group=" + group}, 200)
		}
	}

	desktop.call(t, "POST", "/api/federation/join", map[string]any{"code": joinCode()}, 200)
	if stage >= linkJoined {
		laptop.call(t, "POST", "/api/federation/join", map[string]any{"code": joinCode()}, 200)
		journeyAwait(t, "both machines on the hub", func() bool {
			return len(journeyRows(t, status(laptop)["peers"])) == 1 && len(journeyRows(t, status(desktop)["peers"])) == 1
		})
	}
	if stage >= linkTrusted {
		trust(laptop, desktop, "desktop")
		trust(desktop, laptop, "laptop")
	}
	if stage >= linkShared {
		share(laptop, desktop, "hello")
		share(desktop, laptop, "builders")
		journeyAwait(t, "what the desktop shares", func() bool {
			return laptop.status(t, "GET", "/api/peer/"+id(desktop)+"/snapshot", nil) == http.StatusOK
		})
	}
	if stage == linkAdmin {
		seedDocFleetAdmin(t, laptop, id(desktop), store, identity)
	}
	return shownAsLinked(mux, hubURL, shownJoinCode(t), joinCode())
}

// shownAsLinked has the browser see shownHub for the hub's address, and takes the join code of
// the pictures for the real one.
func shownAsLinked(next http.Handler, hubURL, shownCode, code string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		update := r.Method == http.MethodGet && r.URL.Path == "/api/node/update/settings"
		if !update && !strings.HasPrefix(r.URL.Path, "/api/federation/") {
			next.ServeHTTP(w, r)
			return
		}
		asked, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		asked = bytes.ReplaceAll(asked, []byte(shownCode), []byte(code))
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(asked)), int64(len(asked))
		r.Header.Del("Accept-Encoding")
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		maps.Copy(w.Header(), rec.Header())
		w.Header().Del("Content-Length")
		w.WriteHeader(rec.Code)
		body := rec.Body.Bytes()
		// Keep the recorder's account and installation paths out of the examples.
		if rec.Code == http.StatusOK && (update || r.URL.Path == "/api/federation/hub/run") {
			var status map[string]any
			if json.Unmarshal(body, &status) == nil && status != nil {
				if update {
					status["detected"] = map[string]any{"method": "go_install", "recognized": true, "reason": "tclaude was built with go install (/home/alex/go/bin/tclaude)."}
					delete(status, "detection_error")
					delete(status, "warnings")
				} else if status["service_user"] != nil {
					status["service_user"] = "hub"
				}
				body, _ = json.Marshal(status)
			}
		}
		_, _ = w.Write(bytes.ReplaceAll(body, []byte(hubURL), []byte(shownHub)))
	})
}

// Seed the linked laptop with a local board item and a capped grant. No
// provider calls, real credentials or external machines are involved.
func seedDocFleetAdmin(t *testing.T, laptop *journeyNode, desktop string, store *hub.Store, identity *proto.Identity) {
	t.Helper()
	token, err := store.PrepareAdminClaim(true, time.Now())
	require.NoError(t, err)
	require.NoError(t, store.ClaimAdmin(identity.ID(), identity.Pub, token, time.Now()))

	root, err := skillroots.Claude()
	require.NoError(t, err)
	source := filepath.Join(root, "review")
	require.NoError(t, os.MkdirAll(source, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(source, "SKILL.md"), []byte("# Review\nCheck the changed code and run the relevant tests.\n"), 0600))
	board := laptop.call(t, "POST", "/api/federation/boards", map[string]any{"name": "Team tools"}, 200)["id"].(string)
	laptop.call(t, "POST", "/api/federation/boards/"+board+"/items", map[string]any{"name": "Review", "only": []string{"skills/review"}, "skill_root": "claude"}, 200)

	cfg, err := config.Load()
	require.NoError(t, err)
	if cfg.Agent == nil {
		cfg.Agent = &config.AgentConfig{}
	}
	cfg.Agent.HTTPProxies = map[string]config.HTTPProxyConfig{"review": {
		URL: "https://provider.example", Header: "X-Api-Key",
		ModelPolicy: &config.ModelProxyPolicy{
			Enabled: true, Models: []string{"demo-model"},
			DailyRequests: 30, DailyTokens: 3000, PeerDailyRequests: 30, PeerDailyTokens: 3000,
			SessionDailyRequests: 30, SessionDailyTokens: 3000, MaxInputTokens: 50,
			MaxOutputTokens: 20, MaxConcurrent: 3, RequestsPerMinute: 30,
		},
	}}
	require.NoError(t, config.Save(cfg))
	laptop.call(t, "POST", "/api/federation/grants", map[string]any{"peer": desktop, "slug": agentd.PermModelsProxy, "scope": "http_proxy=review", "spawn_policy": map[string]any{"max_usd": 25}, "expires_at": time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)}, 200)
}
