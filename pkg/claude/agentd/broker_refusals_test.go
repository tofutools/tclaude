package agentd

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestRefusalRecorder(now *time.Time) *brokerRefusalRecorder {
	return newBrokerRefusalRecorder(func() time.Time { return *now })
}

// The attribution rule is the whole security property of this recorder,
// so it is pinned rather than left to the call sites: what appears on an
// agent row comes from the row the DAEMON resolved, and there is no path
// by which a caller-supplied session id can put a mark on any row.
//
// The recorder cannot enforce that by itself — it only ever sees the
// string its caller passes — so what this pins is the shape that makes
// the rule checkable: one entry point that takes the resolved row, and
// one that takes no identifier at all. That the CALL SITES pass the right
// one is pinned end-to-end by the flow tests.
func TestBrokerRefusals_AttributeToTheResolvedRow(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)

	r.recordClaimMismatch("spwn-resolved", "hook: claimed session id disagrees")

	got := r.forSession("spwn-resolved")
	require.NotNil(t, got, "the resolved row carries the refusal")
	assert.Equal(t, 1, got.Count)
	assert.Equal(t, now, got.First)

	total, unplaceable := r.counts()
	assert.Equal(t, 1, total, "an attributed refusal still counts towards the machine-level total")
	assert.Zero(t, unplaceable, "...but it is not an unplaceable one")
}

// An unplaceable caller has no trustworthy identifier at all, so it is
// counted and never attributed. A test is worth having because the
// tempting shortcut — falling back to the claimed id "just for the
// unplaceable case" — is exactly the spoof the design refuses.
func TestBrokerRefusals_UnplaceableIsCountOnly(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)

	r.recordUnplaceable("hook: caller could not be placed")
	r.recordUnplaceable("hook: caller could not be placed")

	total, unplaceable := r.counts()
	assert.Equal(t, 2, unplaceable)
	assert.Equal(t, 2, total)

	r.mu.Lock()
	attributed := len(r.bySession)
	r.mu.Unlock()
	assert.Zero(t, attributed, "an unplaceable refusal must not name any row")
}

// An empty resolved id must not silently become an attribution — it
// degrades to the counter instead.
func TestBrokerRefusals_EmptyResolvedIDFallsToTheCounter(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)

	r.recordClaimMismatch("", "hook: claimed session id disagrees")

	total, unplaceable := r.counts()
	assert.Equal(t, 1, unplaceable, "no row means no attribution, not a blank key")
	assert.Equal(t, 1, total)

	r.mu.Lock()
	_, blankKey := r.bySession[""]
	r.mu.Unlock()
	assert.False(t, blankKey, "a blank key would render as a badge on nothing")
}

// The total is what the operator sees when the badge lands somewhere they
// are not looking, so it has to be the sum of both kinds — a total that
// only counted the unplaceable ones would go quiet in exactly the
// pid-reuse case this feature exists for.
func TestBrokerRefusals_TotalCoversBothKinds(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)

	r.recordClaimMismatch("spwn-a", "hook: claimed session id disagrees")
	r.recordClaimMismatch("spwn-a", "hook: claimed session id disagrees")
	r.recordClaimMismatch("spwn-b", "statusline: claimed session id disagrees")
	r.recordUnplaceable("hook: caller could not be placed")

	total, unplaceable := r.counts()
	assert.Equal(t, 4, total)
	assert.Equal(t, 1, unplaceable)
}

// The condition has to stop being shown once it stops happening, without
// needing a daemon restart — otherwise an operator who fixes it keeps
// seeing the badge and learns to ignore the badge.
func TestBrokerRefusals_ExpireOutOfTheWindow(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)

	r.recordClaimMismatch("spwn-a", "hook: claimed session id disagrees")
	r.recordUnplaceable("hook: caller could not be placed")
	require.NotNil(t, r.forSession("spwn-a"))

	now = now.Add(brokerRefusalWindow + time.Minute)
	assert.Nil(t, r.forSession("spwn-a"), "a refusal that stopped must stop showing")

	total, unplaceable := r.counts()
	assert.Zero(t, total)
	assert.Zero(t, unplaceable)
}

// A run of refusals reports how long it has been going, so the operator
// can tell a momentary blip from a permanently starved agent.
func TestBrokerRefusals_RunReportsItsStart(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)

	start := now
	for range 5 {
		r.recordClaimMismatch("spwn-a", "hook: claimed session id disagrees")
		now = now.Add(time.Minute)
	}

	got := r.forSession("spwn-a")
	require.NotNil(t, got)
	assert.Equal(t, 5, got.Count)
	assert.Equal(t, start, got.First, "First must stay the start of the run, not the last event")

	// A fresh run after a quiet spell starts its own clock.
	now = now.Add(brokerRefusalWindow + time.Minute)
	r.recordClaimMismatch("spwn-a", "hook: claimed session id disagrees")
	got = r.forSession("spwn-a")
	require.NotNil(t, got)
	assert.Equal(t, 1, got.Count, "a new run does not inherit the old count")
	assert.Equal(t, now, got.First)
}

// forSession must not hand out the live record — the dashboard reads it
// on a poll while request handlers keep writing.
func TestBrokerRefusals_ForSessionReturnsACopy(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)

	r.recordClaimMismatch("spwn-a", "hook: claimed session id disagrees")
	got := r.forSession("spwn-a")
	require.NotNil(t, got)
	got.Count = 9999

	again := r.forSession("spwn-a")
	require.NotNil(t, again)
	assert.Equal(t, 1, again.Count, "a caller mutating its copy must not corrupt the recorder")
}

// Refusals are rare by construction, but a pathological caller must not
// grow the map without bound.
func TestBrokerRefusals_PruneExpiredEntries(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)

	r.recordClaimMismatch("spwn-old", "hook: claimed session id disagrees")
	now = now.Add(brokerRefusalWindow + time.Minute)

	// Pruning runs on a write cadence; drive enough writes to trip it.
	for range brokerRefusalPruneEvery {
		r.recordClaimMismatch("spwn-new", "hook: claimed session id disagrees")
	}

	r.mu.Lock()
	_, stillThere := r.bySession["spwn-old"]
	r.mu.Unlock()
	assert.False(t, stillThere, "an entry outside the window must not live forever")
}

// A refusal must reach the daemon log, not only the dashboard: the notice
// text promises "the daemon log has the caller pid". The throttle exists
// because a statusline renders several times a second, so a permanently
// refused agent would otherwise write a line per render. The first refusal
// of a run always logs; the next line reports how many were suppressed.
func TestBrokerRefusals_LogDecisionIsThrottledPerRun(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)

	first := r.recordClaimMismatch("spwn-resolved", "hook: failed live-pane proof")
	assert.True(t, first.Log, "the first refusal of a run is always logged")
	assert.Zero(t, first.Suppressed)
	assert.Equal(t, 1, first.Count)

	now = now.Add(time.Second)
	second := r.recordClaimMismatch("spwn-resolved", "hook: failed live-pane proof")
	assert.False(t, second.Log, "a refusal inside the log interval is counted, not logged")

	now = now.Add(brokerRefusalLogInterval)
	third := r.recordClaimMismatch("spwn-resolved", "hook: failed live-pane proof")
	assert.True(t, third.Log)
	assert.Equal(t, 1, third.Suppressed, "the next line reports what the throttle swallowed")
	assert.Equal(t, 3, third.Count)

	// Rows throttle independently: a second agent's first refusal is not
	// hidden behind the first agent's interval.
	other := r.recordClaimMismatch("spwn-other", "hook: failed live-pane proof")
	assert.True(t, other.Log)

	// So does the unplaceable counter.
	unplaced := r.recordUnplaceable("hook: caller could not be placed")
	assert.True(t, unplaced.Log)
	assert.False(t, r.recordUnplaceable("hook: caller could not be placed").Log)
}

// A run that expired out of the window starts a fresh throttle too: the
// operator fixed something, it broke again, and the first refusal of the
// new episode should be as loud as the first one ever was.
func TestBrokerRefusals_LogThrottleResetsWithTheRun(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)

	require.True(t, r.recordClaimMismatch("spwn-resolved", "x").Log)
	now = now.Add(brokerRefusalWindow + time.Second)
	d := r.recordClaimMismatch("spwn-resolved", "x")
	assert.True(t, d.Log)
	assert.Equal(t, 1, d.Count, "a new run counts from one")
	assert.Zero(t, d.Suppressed)
}

// Unplaceable refusals share one dashboard counter but NOT one log
// throttle: a chatty orphan's refused renders must not swallow the only
// refusal a different caller ever produces, and a line's counts must
// describe the caller it names. The key is the socket peer pid, a kernel
// fact, never a caller string.
func TestBrokerRefusals_UnplaceableLogThrottleIsPerCaller(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)

	require.True(t, r.recordUnplaceableFor(100, "statusline: caller could not be placed").Log)
	for range 5 {
		now = now.Add(200 * time.Millisecond)
		assert.False(t, r.recordUnplaceableFor(100, "statusline: caller could not be placed").Log)
	}

	other := r.recordUnplaceableFor(200, "hook: caller could not be placed")
	assert.True(t, other.Log, "a different caller's first refusal is not hidden behind pid 100's interval")
	assert.Equal(t, 1, other.Count, "the line's count describes the caller it names")
	assert.Zero(t, other.Suppressed)

	total, unplaceable := r.counts()
	assert.Equal(t, 7, unplaceable, "the dashboard counter stays daemon-wide")
	assert.Equal(t, 7, total)
}

// The "omitted its claim" reason is wrong when the caller did send one and
// the daemon simply could not load the row to check it.
func TestBrokerClaimReason(t *testing.T) {
	const fallback = "hook: tclaude’s sandbox callback omitted its session claim"
	assert.Equal(t, fallback, brokerClaimReason(fallback, "", "loading claimed row failed: busy"),
		"no claim sent: the fallback is the truth")
	assert.Equal(t, fallback, brokerClaimReason(fallback, "spwn-x", ""),
		"claim sent but no proof detail: nothing better to say")
	assert.Equal(t, "hook: claimed session could not be loaded to check the claim",
		brokerClaimReason(fallback, "spwn-x", "loading claimed row failed: busy"))
	assert.Equal(t, "statusline: claimed session could not be loaded to check the claim",
		brokerClaimReason("statusline: caller could not be placed", "spwn-x", "err"))
}

// A refusal stops counting once tmux no longer lists its owning session with
// a live pane, on both the per-row badge and the machine-level counts; an
// unknown owner ("") keeps counting for the window, and so does everything
// when tmux could not be read.
func TestBrokerRefusals_GoneOwnersStopCounting(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)
	panes := map[string]brokerPaneEntry{
		"spwn-a": {panePID: 100, panes: 1},
		"spwn-b": {panePID: 200, panes: 1},
	}
	r.panes = func() map[string]brokerPaneEntry { return panes }

	r.recordClaimMismatchOwned("row-x", "spwn-a", "x")
	r.recordClaimMismatchOwned("row-x", "spwn-b", "x")
	r.recordUnplaceableOwned(11, "spwn-a", "y")
	r.recordUnplaceableOwned(12, "", "y")

	total, unplaceable := r.counts()
	assert.Equal(t, 4, total)
	assert.Equal(t, 2, unplaceable)

	panes = map[string]brokerPaneEntry{"spwn-b": {panePID: 200, panes: 1}}
	total, unplaceable = r.counts()
	assert.Equal(t, 2, total)
	assert.Equal(t, 1, unplaceable, "an unknown owner keeps counting")
	got := r.forSession("row-x")
	require.NotNil(t, got)
	assert.Equal(t, 1, got.Count)

	panes = map[string]brokerPaneEntry{"spwn-b": {panePID: 200, dead: true, panes: 1}}
	assert.Nil(t, r.forSession("row-x"), "a dead pane counts as gone")

	panes = nil
	total, _ = r.counts()
	assert.Equal(t, 4, total, "an unreadable tmux must not hide anything")
}

// The dashboard polls counts() every 2s. With no owned refusal on record it
// must not touch tmux at all.
func TestBrokerRefusals_QuietPollReadsNoPaneTable(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)
	reads := 0
	r.panes = func() map[string]brokerPaneEntry { reads++; return nil }

	r.counts()
	r.forSession("row-x")
	r.recordUnplaceableOwned(11, "", "y")
	r.counts()
	assert.Zero(t, reads, "nothing owned on record: no pane-table read")

	r.recordUnplaceableOwned(11, "spwn-a", "y")
	r.counts()
	assert.Equal(t, 1, reads)
}

// The owner is found from tmux and kernel facts only: the nearest ancestor
// tmux reports as a pane pid, else the claimed row's session. Process names
// play no part — the harness here runs as a version string, as a sandboxed
// Claude Code does.
func TestBrokerCallerOwner_UsesPanesNotProcessNames(t *testing.T) {
	const hook, harness, bwrap, pane = 9301, 9300, 9299, 9200
	t.Cleanup(SetProcTreeForTest(
		map[int]string{hook: "sh", harness: "2.1.295", bwrap: "bwrap", pane: "tclaude"},
		map[int]int{hook: harness, harness: bwrap, bwrap: pane}))
	procs := newBrokerProcTable()
	panes := map[string]brokerPaneEntry{
		"spwn-b": {panePID: pane, panes: 1},
		"spwn-a": {panePID: 7104, panes: 1},
	}

	assert.Equal(t, "spwn-b", brokerCallerOwner(procs, panes, hook, "spwn-a"),
		"the caller's own pane wins over whatever it claimed")
	assert.Equal(t, "spwn-gone", brokerCallerOwner(procs, map[string]brokerPaneEntry{}, hook, "spwn-gone"),
		"no pane in the ancestry: the claimed row's session decides")
	assert.Empty(t, brokerCallerOwner(procs, map[string]brokerPaneEntry{}, hook, ""))
	assert.Equal(t, "spwn-a", brokerCallerOwner(procs, nil, hook, "spwn-a"),
		"unreadable tmux: the claim still names the owner, so a later read can retire it")
	assert.Empty(t, brokerCallerOwner(procs, nil, hook, ""), "unreadable tmux and no claim: unknown")
}

// Refusal-side pane reads back off after a failed one: a wedged tmux must not
// cost every refusal and every dashboard poll a fresh list-panes. And a
// refusal whose owner cannot depend on tmux — the cheap pre-identity
// rate-limit path, with no process table and no claim — never reads it.
func TestBrokerRefusals_PaneReadsBackOffAndCheapPathSkipsThem(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)
	reads := 0
	r.panes = func() map[string]brokerPaneEntry { reads++; return nil }

	r.refuseUnplaceable("rate", brokerRefusalContext{Endpoint: "/v1/whoami/hook", CallerPID: 42})
	assert.Zero(t, reads, "no procs and no claim: owner is unknown without asking tmux")

	ctx := brokerRefusalContext{Endpoint: "/v1/whoami/hook", CallerPID: 42, claimedTmux: "spwn-a"}
	r.refuseUnplaceable("x", ctx)
	r.refuseUnplaceable("x", ctx)
	r.counts()
	assert.Equal(t, 1, reads, "after a failed read, refusal-side reads back off")
}

// Callers queued behind a hanging pane read must not each run their own read
// once it fails: they wait for the one in flight and then honour the backoff.
func TestBrokerRefusals_PaneReadIsSingleFlightAcrossAFailure(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)
	var reads atomic.Int32
	release := make(chan struct{})
	r.panes = func() map[string]brokerPaneEntry {
		reads.Add(1)
		<-release
		return nil
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.Nil(t, r.paneTable())
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	assert.EqualValues(t, 1, reads.Load(), "ten concurrent callers share one failed read")
}

// Dismissing silences the notice on screen until a NEWER refusal arrives;
// per-row badges are untouched.
func TestBrokerRefusals_DismissHidesUntilANewerRefusal(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)
	r.recordClaimMismatch("row-a", "x")
	r.recordUnplaceable("y")

	now = now.Add(time.Second)
	r.dismiss()
	total, unplaceable := r.counts()
	assert.Zero(t, total)
	assert.Zero(t, unplaceable)
	assert.NotNil(t, r.forSession("row-a"), "the per-row badge stays")

	now = now.Add(time.Second)
	r.recordUnplaceable("y")
	total, unplaceable = r.counts()
	assert.Equal(t, 3, total, "a newer refusal brings the notice back")
	assert.Equal(t, 2, unplaceable)
}

// The dismiss route is a dashboard mutation: without the dashboard cookie +
// Origin it must refuse and leave the notice alone.
func TestBrokerRefusals_DismissRouteRequiresDashboardAuth(t *testing.T) {
	withDashboardAuth(t)
	brokerRefusals.resetForTest()
	t.Cleanup(brokerRefusals.resetForTest)
	brokerRefusals.recordUnplaceable("y")
	brokerRefusals.recordUnplaceable("y")

	rec := httptest.NewRecorder()
	handleDashboardBrokerRefusalsDismiss(rec, httptest.NewRequest(http.MethodPost, "/api/broker-refusals/dismiss", nil))
	assert.GreaterOrEqual(t, rec.Code, 400, "an unauthenticated dismiss must be refused")
	total, _ := brokerRefusals.counts()
	assert.Equal(t, 2, total, "...and must not silence the notice")

	rec = httptest.NewRecorder()
	handleDashboardBrokerRefusalsDismiss(rec, dashboardRequest(http.MethodPost, "/api/broker-refusals/dismiss", ""))
	assert.Equal(t, http.StatusNoContent, rec.Code)
	total, _ = brokerRefusals.counts()
	assert.Zero(t, total)
}

// A caller that vanished promptly was dropped by its harness and is INFO;
// one that waited at least half its client's timeout plausibly timed out on
// a slow daemon and is a WARN. The connection's accept time wins over the
// handler's start when both are known.
func TestNoteCallerGone_LevelFollowsTheCallersWait(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cases := []struct {
		name     string
		endpoint string
		conn     time.Duration // 0: not recorded
		request  time.Duration
		want     string
	}{
		{"prompt statusline", "/v1/whoami/statusline", 20 * time.Millisecond, 5 * time.Millisecond, "INFO"},
		{"statusline near its timeout", "/v1/whoami/statusline", 2500 * time.Millisecond, 10 * time.Millisecond, "WARN"},
		{"no accept time falls back to the handler", "/v1/whoami/statusline", 0, 2 * time.Second, "WARN"},
		{"hook well inside its timeout", "/v1/whoami/hook", 2500 * time.Millisecond, 10 * time.Millisecond, "INFO"},
		{"hook near its timeout", "/v1/whoami/hook", 15 * time.Second, 10 * time.Millisecond, "WARN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(ResetBrokerLimiterForTest())
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(previous) })

			ctx := brokerRefusalContext{Endpoint: tc.endpoint, CallerPID: 42, requestStartedAt: now.Add(-tc.request)}
			if tc.conn > 0 {
				ctx.connAcceptedAt = now.Add(-tc.conn)
			}
			newTestRefusalRecorder(&now).noteCallerGone(ctx)

			var rec map[string]any
			require.NoError(t, json.Unmarshal(logs.Bytes(), &rec), "log %q", logs.String())
			assert.Equal(t, tc.want, rec["level"])
			assert.EqualValues(t, tc.request.Milliseconds(), rec["request_age_ms"])
			if tc.conn > 0 {
				assert.EqualValues(t, tc.conn.Milliseconds(), rec["conn_age_ms"])
			} else {
				assert.NotContains(t, rec, "conn_age_ms")
			}
		})
	}
}

// Frequent prompt-exit INFO lines on a row must not throttle away the WARN
// a slow daemon earns on that same row.
func TestNoteCallerGone_InfoDoesNotSwallowAWarn(t *testing.T) {
	t.Cleanup(ResetBrokerLimiterForTest())
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	now := time.Unix(1_700_000_000, 0)
	rec := newTestRefusalRecorder(&now)
	base := brokerRefusalContext{Endpoint: "/v1/whoami/statusline", CallerPID: 42, Resolved: "row-1"}
	prompt, slow := base, base
	prompt.requestStartedAt = now.Add(-5 * time.Millisecond)
	slow.requestStartedAt = now.Add(-2500 * time.Millisecond)
	rec.noteCallerGone(prompt)
	rec.noteCallerGone(slow)

	assert.Contains(t, logs.String(), `"level":"WARN"`, "got %s", logs.String())
}

// A refusal ends with the launch that made it. Stopping an agent hid it
// (session gone) and restarting under the same tmux session name used to
// bring it back, so the notice appeared on every start of an agent that had
// refused anything at its previous shutdown.
func TestBrokerRefusals_ARestartedSessionDoesNotReviveItsRefusals(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)
	panes := map[string]brokerPaneEntry{"bd1ed35b": {panePID: 100, panes: 1, generation: "gen-1"}}
	r.panes = func() map[string]brokerPaneEntry { return panes }

	r.refuseUnplaceable("hook: failed live-pane proof", brokerRefusalContext{Endpoint: "/v1/whoami/hook", CallerPID: 11, claimedTmux: "bd1ed35b"})
	total, _ := r.counts()
	require.Equal(t, 1, total, "counted while its launch runs")

	panes = map[string]brokerPaneEntry{}
	total, _ = r.counts()
	require.Equal(t, 0, total, "stopped: the session is gone")

	panes = map[string]brokerPaneEntry{"bd1ed35b": {panePID: 200, panes: 1, generation: "gen-2"}}
	total, _ = r.counts()
	assert.Equal(t, 0, total, "restarted under the same name: the earlier launch's refusal stays gone")
	assert.Empty(t, r.recentRefusals(), "and is not listed either")

	// Recorded after the proof's own probe found its pane gone (a
	// shutdown's last hook): it never counts, whatever runs under that name
	// later.
	panes = map[string]brokerPaneEntry{}
	r.refuseUnplaceable("hook: failed live-pane proof", brokerRefusalContext{Endpoint: "/v1/whoami/hook", CallerPID: 12, claimedTmux: "bd1ed35b", claimedPaneGone: true})
	panes = map[string]brokerPaneEntry{"bd1ed35b": {panePID: 300, panes: 1, generation: "gen-3"}}
	total, _ = r.counts()
	assert.Equal(t, 0, total)

	// A refusal of the live launch still counts.
	r.refuseUnplaceable("hook: failed live-pane proof", brokerRefusalContext{Endpoint: "/v1/whoami/hook", CallerPID: 13, claimedTmux: "bd1ed35b"})
	total, _ = r.counts()
	assert.Equal(t, 1, total)

	panes = nil
	total, _ = r.counts()
	assert.Equal(t, 3, total, "an unreadable tmux must not hide anything")
}

// The shared pane cache can be a launch behind right after a restart. A
// refusal in those first seconds is stamped from the proof's own probe, so it
// is not lost; and a cache that has not seen the session yet stamps nothing
// rather than "gone".
func TestBrokerRefusals_AStaleCacheDoesNotLoseANewLaunchsRefusal(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)
	stale := map[string]brokerPaneEntry{"bd1ed35b": {panePID: 100, panes: 1, generation: "gen-1"}}
	panes := stale
	r.panes = func() map[string]brokerPaneEntry { return panes }

	// The cache still shows the old launch; the proof probed the new one.
	r.refuseUnplaceable("hook: failed live-pane proof", brokerRefusalContext{Endpoint: "/v1/whoami/hook", CallerPID: 11, claimedTmux: "bd1ed35b", claimedPaneGen: "gen-2"})
	// The cache has not seen the new launch at all, and the proof saw no pane.
	panes = map[string]brokerPaneEntry{}
	r.refuseUnplaceable("hook: failed live-pane proof", brokerRefusalContext{Endpoint: "/v1/whoami/hook", CallerPID: 12, claimedTmux: "bd1ed35b"})

	panes = map[string]brokerPaneEntry{"bd1ed35b": {panePID: 200, panes: 1, generation: "gen-2"}}
	total, _ := r.counts()
	assert.Equal(t, 2, total, "both belong to the launch now running")
	assert.Len(t, r.recentRefusals(), 2)
}

// A flood shed before identity counts, but cannot push the refusals that
// name an agent out of the notice's details.
func TestBrokerRefusals_RateLimitedRefusalsStayOutOfTheDetails(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)
	r.panes = func() map[string]brokerPaneEntry { return nil }
	r.refuseUnplaceable("hook: failed live-pane proof", brokerRefusalContext{
		Endpoint: "/v1/whoami/hook", CallerPID: 21, Cause: refusalCauseOutsidePane,
		Subject: brokerRefusalSubject{Conv: "conv-lead"},
	})
	for i := range brokerRefusalRecentMax * 2 {
		r.refuseUnplaceable("hook: caller could not be placed", brokerRefusalContext{Endpoint: "/v1/whoami/hook", CallerPID: 100 + i, rateLimited: true})
	}
	total, _ := r.counts()
	assert.Equal(t, 1+brokerRefusalRecentMax*2, total)
	recent := r.recentRefusals()
	require.Len(t, recent, 1)
	assert.Equal(t, "conv-lead", recent[0].Subject.Conv)
}

// The notice names who and why: a daemon-resolved agent plainly, a claimed
// one labelled unverified (operator ruling), each with the daemon's reason.
func TestBrokerRefusals_RecentNamesTheAgentAndTheReason(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestRefusalRecorder(&now)
	r.panes = func() map[string]brokerPaneEntry { return nil }

	r.refuseUnplaceable("hook: failed live-pane proof", brokerRefusalContext{
		Endpoint: "/v1/whoami/hook", Event: "Stop", CallerPID: 21, Cause: refusalCauseOutsidePane,
		Subject: brokerRefusalSubject{Conv: "conv-lead", Harness: "claude"},
	})
	now = now.Add(time.Second)
	r.refuseAttributed("hook: claimed session id disagrees with the resolved row", brokerRefusalContext{
		Endpoint: "/v1/whoami/hook", CallerPID: 22, Resolved: "row-w", Cause: refusalCauseClaimMismatch,
		Subject: brokerRefusalSubject{Conv: "conv-worker", Harness: "codex", Verified: true},
	})
	now = now.Add(time.Second)
	r.refuseUnplaceable("statusline: caller could not be placed", brokerRefusalContext{
		Endpoint: "/v1/whoami/statusline", CallerPID: 23, Cause: refusalCauseUnplaced,
		Subject: brokerRefusalSubject{Conv: "conv-not-listed"},
	})

	rows := dashboardBrokerRefusalsRecent(r.recentRefusals(), []dashboardAgent{
		{ConvID: "conv-lead", AgentID: "agt_lead", Title: "lead"},
		{ConvID: "conv-worker", AgentID: "agt_worker", Title: "worker-2"},
	})
	require.Len(t, rows, 3)
	assert.Equal(t, "/v1/whoami/statusline", rows[0].Endpoint, "newest first")
	assert.Empty(t, rows[0].Agent, "a conv the snapshot does not list stays unnamed")
	assert.Equal(t, "worker-2", rows[1].Agent)
	assert.True(t, rows[1].AgentVerified)
	assert.Equal(t, "lead", rows[2].Agent)
	assert.False(t, rows[2].AgentVerified, "a claim is never presented as verified")
	assert.Equal(t, "its Claude Code is running outside its tclaude pane", rows[2].Reason)
	assert.Contains(t, rows[2].Hint, "restart the agent from tclaude")
	assert.Equal(t, "Stop", rows[2].Event)

	// No badge from a claim: only the daemon-resolved row is attributed.
	assert.Nil(t, r.forSession("conv-lead"))
	require.NotNil(t, r.forSession("row-w"))

	r.dismiss()
	assert.Empty(t, r.recentRefusals(), "a dismissal clears the details with the notice")
}
