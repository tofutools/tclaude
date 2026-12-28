package agentd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"fyne.io/systray"
	"github.com/GiGurra/boa/pkg/boa"
	"github.com/gofrs/flock"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/claude/common/terminal"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/harnessops"
	"github.com/tofutools/tclaude/pkg/launcher"
)

type serveParams struct {
	Socket                       string `long:"socket" short:"s" optional:"true" help:"Unix socket path. Default: bind the canonical agent-reachable ~/.tclaude/api/agentd-socket/agentd.sock and retained compatibility paths. Passing a path binds ONLY that socket, which sandboxed agents will not reach unless their sandbox settings allow it."`
	NoTray                       bool   `long:"no-tray" help:"Don't show a system tray icon. Use on headless / CI hosts. Also settable via agent.disable_tray in config.json."`
	AutoLaunchDashboard          bool   `long:"auto-launch-dashboard" help:"Open the agentd dashboard in your browser on startup (also settable via agent.auto_launch_dashboard in config.json)."`
	Slop                         bool   `long:"slop" help:"Open the auto-launched dashboard in 🎰 slop machine theme — a purely cosmetic re-skin, same data."`
	Wizard                       bool   `long:"wizard" help:"Open the auto-launched dashboard in 🧙 wizard theme — a purely cosmetic re-skin, same data. Mutually exclusive with --slop (slop wins)."`
	Terminal                     string `long:"terminal" optional:"true" help:"Terminal emulator for agent shell windows (ghostty, kitty, wezterm, alacritty, foot, iterm2, konsole, gnome-terminal, …). Default: auto-detect. Also settable via the 'terminal' field in config.json."`
	AgentCloneCooldown           string `long:"agent-clone-cooldown" optional:"true" help:"Minimum cooldown between two clones of the same agent (Go duration, e.g. 1m, 30s; 0 disables). Overrides agent.clone_cooldown in config.json. Default 1m."`
	ResourceDelegationDir        string `long:"resource-delegation-dir" optional:"true" help:"External delegated cgroup v2 root owned by the long-lived tmux runtime unit. Overrides TCLAUDE_RESOURCE_DELEGATION_DIR and agent.resource_delegation_dir."`
	DashboardPort                int    `long:"dashboard-port" optional:"true" help:"Fixed loopback port for the dashboard + approval popup. 0 (default) picks a random free port each start. Overrides agent.dashboard_port in config.json. A configured port already in use (or out of range) fails startup rather than falling back to random."`
	DashboardBind                string `long:"dashboard-bind" optional:"true" help:"Additional host/interface the dashboard + approval server binds to (host only; set the port via --dashboard-port). The 127.0.0.1 loopback endpoint remains available when a concrete non-loopback interface is selected. Set e.g. 0.0.0.0 or :: to expose the dashboard on the network — ONLY behind your own auth (reverse proxy / VPN / mesh), since its own gate is just a cookie + operator token. Overrides agent.dashboard_bind in config.json."`
	PersistOperatorToken         bool   `long:"persist-operator-token" help:"Persist the operator token across restarts in a 0600 ~/.tclaude/data/operator_token file instead of minting a fresh in-memory one each start. ORs with agent.persist_operator_token in config.json. Default: off (fresh token every boot)."`
	PersistOperatorTokenKeychain bool   `long:"persist-operator-token-keychain" help:"Explicitly persist the operator token in the OS keychain instead of the private file. Implies persistence and ORs with agent.persist_operator_token_keychain in config.json. Existing tokens are not migrated between stores."`
	PrintHumanToken              string `long:"print-human-token" default:"auto" help:"Operator token and TUI sign-in link output: auto (only when stdout and stderr are terminals), always (including logs), or never."`
	NoPrintHumanToken            bool   `long:"no-print-human-token" help:"Alias for --print-human-token=never; conflicts with always. The token is still minted and honored."`
	TUI                          bool   `long:"tui" help:"Run a terminal UI in this window — a simplified dashboard that lists agents, starts new ones, and goes to an agent's tmux session with enter. On its own it REPLACES the web dashboard: no loopback dashboard listener is started, so browser deep links and human-approval requests are unavailable (grant access with 'tclaude agent permissions grant' instead). Pass --dashboard-port, --dashboard-bind or --auto-launch-dashboard alongside it to run the web dashboard as well. Startup output other than schema migrations goes to output.log instead of stdout, which the UI owns, and the operator token is shown inside the UI. Quitting the TUI shuts the daemon down. Pass --own-tmux-server to tie the tclaude tmux server's lifetime to this daemon as well."`
	Pprof                        bool   `long:"pprof" help:"Serve Go pprof profiling endpoints plus tclaude counters on a private 0600 Unix socket (~/.tclaude/data/agentd-pprof.sock) for 'tclaude agentd profile'. Off by default. The dashboard's Diagnostics › Performance captures work without it."`
	PprofAddr                    string `long:"pprof-addr" optional:"true" help:"Also serve the profiling endpoints on this loopback TCP address (e.g. 127.0.0.1:6060) so 'go tool pprof http://127.0.0.1:6060/debug/pprof/profile' can attach directly. Must name a loopback host."`
	OwnTmuxServer                bool   `long:"own-tmux-server" help:"With --tui, own the tclaude tmux server for this daemon's lifetime WHEN IT STARTS ONE: with no server running it starts an empty one (with exit-empty off, so it stays up with no agents on it) and kills it on exit IF IT IS STILL EMPTY, reporting on exit whether it was shut down or left running with sessions on it. A server that was already running — from an earlier daemon, a session started outside it, or an external resource-delegation unit — is left alone in both directions. Default: off, leaving the tmux server to come and go as tmux itself decides, and leaving agent panes running for the next daemon to pick up. Has no effect without --tui."`

	// See attachment_limits.go. Pointers tell an empty value from an unset flag.
	AttachmentMaxBytesPerAgent *string `long:"attachment-max-bytes-per-agent" short:"-" optional:"true" help:"Most bytes of notify-human attachments stored for one agent, e.g. 512MiB, 2GiB or a plain number of bytes. Overrides TCLAUDE_ATTACHMENT_MAX_BYTES_PER_AGENT. Default 512MiB."`
	AttachmentMaxBytesTotal    *string `long:"attachment-max-bytes-total" short:"-" optional:"true" help:"Most bytes of notify-human attachments stored for all agents together, e.g. 2GiB or a plain number of bytes. Overrides TCLAUDE_ATTACHMENT_MAX_BYTES_TOTAL. Default 2GiB."`
	AttachmentMaxFilesPerAgent *string `long:"attachment-max-files-per-agent" short:"-" optional:"true" help:"Most notify-human attachment files stored for one agent. Overrides TCLAUDE_ATTACHMENT_MAX_FILES_PER_AGENT. Default 1000."`
	AttachmentMaxFilesTotal    *string `long:"attachment-max-files-total" short:"-" optional:"true" help:"Most notify-human attachment files stored for all agents together. Overrides TCLAUDE_ATTACHMENT_MAX_FILES_TOTAL. Default 10000."`
}

func serveCmd() *cobra.Command {
	return boa.CmdT[serveParams]{
		Use:         "serve",
		Short:       "Run the agent daemon in the foreground",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *serveParams, _ *cobra.Command, _ []string) {
			// Returns only when no re-exec happened. It must stay here,
			// before runServe: an exec after systray.Run (Cocoa), the
			// singleton lock, the sockets or the DB would carry them into
			// the new image broken (a re-exec after Cocoa init loses the
			// tray icon). Only the root pre-run (config read, log setup)
			// precedes it, and Go opens those files close-on-exec.
			// TestLaunchdLoginEnvReExecsBeforeServeStarts pins this.
			adoptLaunchdLoginEnv(productionLoginEnvDeps())
			if err := runServe(p); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				if errors.Is(err, errAgentdAlreadyRunning) {
					os.Exit(launcher.AlreadyRunningExitCode(os.Getenv("XPC_SERVICE_NAME")))
				}
				os.Exit(1)
			}
			if err := performSelfUpdateRestart(); err != nil {
				fmt.Fprintf(os.Stderr, "Restart failed: %v\n", err)
				os.Exit(1)
			}
		},
	}.ToCobra()
}

// popupBaseURL is set during runServe once the loopback listener has
// chosen a port. requestHumanApproval reads it to build the URL it
// hands to xdg-open. Empty when no popup listener is up — in that
// case ask-human flows return immediately denied.
var popupBaseURL string

func acquireAgentdSingletonLock() (func(), error) {
	dataDir := common.TclaudeDataDir()
	if dataDir == "" {
		return nil, fmt.Errorf("could not determine private agentd data directory")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create agentd data directory: %w", err)
	}
	lock := flock.New(filepath.Join(dataDir, "agentd.lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return nil, fmt.Errorf("lock agentd data directory: %w", err)
	}
	if !locked {
		return nil, fmt.Errorf("%w: another agentd already owns %s", errAgentdAlreadyRunning, dataDir)
	}
	var once sync.Once
	return func() { once.Do(func() { _ = lock.Unlock() }) }, nil
}

// errAgentdAlreadyRunning: another agentd holds the singleton lock. serve
// exits with launcher.AlreadyRunningExitCode for it, which the autostart
// unit treats as final, so a unit that starts next to a running agentd stops
// instead of restart-looping.
var errAgentdAlreadyRunning = errors.New("agentd already running")

// errSocketInUse marks a path a live daemon is already serving. It stays fatal
// even for a best-effort legacy endpoint: two daemons sharing an endpoint would
// split agent traffic across two runtimes, which is a correctness problem rather
// than an unavailable convenience.
var errSocketInUse = errors.New("socket already in use")

// prepareSocketPath creates the parent and removes a stale Unix socket without
// ever clobbering a regular file or a live daemon endpoint.
func prepareSocketPath(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir socket dir: %w", err)
	}
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect socket path %s: %w", path, err)
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("refusing to remove non-socket path %s", path)
	}
	if c, derr := net.Dial("unix", path); derr == nil {
		_ = c.Close()
		return fmt.Errorf("agentd is already listening on %s: %w", path, errSocketInUse)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove stale socket %s: %w", path, err)
	}
	return nil
}

func closeListeners(listeners []net.Listener) {
	for _, ln := range listeners {
		_ = ln.Close()
	}
}

// prepareServeSockets prepares every endpoint agentd is about to bind and
// reports which optional ones survived.
//
// required — the canonical directory-backed socket, or whatever --socket named — is the
// daemon's reason to exist, so any problem with it fails startup. The optional
// endpoints are migration-window aliases; one alias
// (~/.tclaude-agentd.sock) sits in $HOME, which an operator
// may deliberately keep unwritable by tclaude. Losing an optional endpoint
// must not cost the operator a working daemon, so those failures warn and drop
// the path.
func prepareServeSockets(required string, optional []string, warn func(string, error)) ([]string, error) {
	prepareRequired := prepareSocketPath
	if filepath.Clean(required) == filepath.Clean(agentipc.CanonicalSocketPath()) {
		prepareRequired = prepareCanonicalSocketPath
	}
	if err := prepareRequired(required); err != nil {
		return nil, err
	}
	kept := make([]string, 0, len(optional))
	for _, path := range optional {
		if err := prepareSocketPath(path); err != nil {
			if errors.Is(err, errSocketInUse) {
				return nil, err
			}
			warn(path, err)
			continue
		}
		kept = append(kept, path)
	}
	return kept, nil
}

func prepareCanonicalSocketPath(path string) error {
	dir := agentipc.CanonicalSocketDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create canonical socket directory %s: %w", dir, err)
	}
	if !agentipc.CanonicalSocketDirAvailable() {
		return fmt.Errorf("canonical socket parent %s is not a direct directory", dir)
	}
	return prepareSocketPath(path)
}

// listenUnixSockets binds required strictly and each optional endpoint on a
// best-effort basis, mirroring prepareServeSockets. A required-socket failure
// tears down everything already bound. An optional endpoint stays fatal only
// when a daemon is actually LIVE there, matching prepareServeSockets.
//
// Liveness is decided by dialling, never by the errno: AF_UNIX bind reports
// EADDRINUSE for any pre-existing directory entry — a live socket, a socket left
// behind by an abrupt exit, or an unrelated regular file all produce it. Reading
// it as "a second daemon" would let a stray file in $HOME kill a daemon whose
// canonical socket bound fine, which is the failure this split exists to remove.
//
// On success the returned paths begin with required, so callers may treat
// index 0 as the canonical socket and the tail as the aliases that bound.
func listenUnixSockets(required string, optional []string, warn func(string, error)) ([]net.Listener, []string, error) {
	listeners := make([]net.Listener, 0, 1+len(optional))
	createdPaths := make([]string, 0, 1+len(optional))
	fail := func(err error) ([]net.Listener, []string, error) {
		closeListeners(listeners)
		removeSocketPaths(createdPaths)
		return nil, nil, err
	}
	bind := func(path string) error {
		ln, err := net.Listen("unix", path)
		if err != nil {
			return fmt.Errorf("listen %s: %w", path, err)
		}
		// Drop a socket we could not lock down rather than recording it, so
		// createdPaths stays exactly the set that is bound AND 0600. Close()
		// unlinks the path Go itself created; removing it again here would risk
		// unlinking the endpoint of whoever bound the name in between.
		if err := os.Chmod(path, 0o600); err != nil {
			_ = ln.Close()
			return fmt.Errorf("chmod socket %s: %w", path, err)
		}
		createdPaths = append(createdPaths, path)
		listeners = append(listeners, ln)
		return nil
	}
	if err := bind(required); err != nil {
		return fail(err)
	}
	for _, path := range optional {
		if err := bind(path); err != nil {
			if agentipc.SocketReachable(path) {
				return fail(err)
			}
			warn(path, err)
		}
	}
	return listeners, createdPaths, nil
}

func removeSocketPaths(paths []string) {
	for _, path := range paths {
		fi, err := os.Lstat(path)
		if err == nil && fi.Mode()&os.ModeSocket != 0 {
			_ = os.Remove(path)
		}
	}
}

func appendSocketPath(paths []string, path string) []string {
	if path == "" {
		return paths
	}
	want := filepath.Clean(path)
	for _, existing := range paths {
		if filepath.Clean(existing) == want {
			return paths
		}
	}
	return append(paths, path)
}

func serveSocketPaths(requested string) []string {
	if requested != "" {
		return []string{requested}
	}
	paths := []string{SocketPath()}
	for _, legacy := range LegacySocketPaths() {
		paths = appendSocketPath(paths, legacy)
	}
	return paths
}

func configureServeSocketEnv(requested string) error {
	if requested == "" {
		return nil
	}
	abs, err := filepath.Abs(requested)
	if err != nil {
		return fmt.Errorf("resolve custom socket path %s: %w", requested, err)
	}
	if err := os.Setenv(agentipc.SocketEnv, abs); err != nil {
		return fmt.Errorf("export custom socket path: %w", err)
	}
	return nil
}

// dashboardRequested reports whether this daemon should serve the web
// dashboard on its loopback listener.
//
// Without --tui it always does — that is the only operator surface there is.
// With --tui the terminal console is the surface, so the web dashboard comes
// up only when the operator asks for it in the same breath: naming a port or
// a bind host, or asking for the browser to be opened. Those flags say "I want
// the web dashboard" plainly enough that honouring them beats making the
// operator choose one surface. --tui with none of them is the deliberate
// terminal-only daemon.
//
// A --dashboard-port of 0 is "not set" everywhere else in this file (see
// resolveDashboardPort), so it does not count as a request here either. Nor do
// the config-file equivalents: an ambient agent.dashboard_port from months ago
// should not silently re-open a listener a --tui operator did not ask for.
// Once the dashboard IS requested, those config values resolve normally.
func dashboardRequested(p *serveParams) bool {
	if !p.TUI {
		return true
	}
	return p.AutoLaunchDashboard ||
		p.DashboardPort > 0 ||
		strings.TrimSpace(p.DashboardBind) != ""
}

// serveStdout is where serve's startup narration goes: the operator's terminal
// normally, nowhere under --tui. The console owns that screen — its alt screen
// hides anything printed before it and anything printed after it lands on top
// of the UI — so narrating into it is at best invisible and at worst damage.
// Nothing is lost: slog keeps the durable record in output.log either way, and
// the one line the operator genuinely needs from startup, the operator token,
// moves into the console itself (see tokenBannerInTUI).
//
// Schema migrations are the deliberate exception and print to os.Stdout
// regardless — see their call site in runServe.
func serveStdout(p *serveParams) io.Writer {
	if p.TUI {
		return io.Discard
	}
	return os.Stdout
}

// tokenBannerInTUI moves the banner into the console only when the shared
// output policy allows secrets. Otherwise neither the TUI banner nor its
// credential-bearing dashboard sign-in link is shown.
func tokenBannerInTUI(p *serveParams) bool {
	return p.TUI && humanTokenSecretsAllowed(p)
}

func runServe(p *serveParams) error {
	if err := CheckFiles(); err != nil {
		return err
	}
	// First, so every child (tmux, harnesses, hooks) gets it. See
	// serve_locale.go.
	ensureUTF8Locale(productionLocaleDeps())
	syncTmuxServerLocale(os.Environ(), tmuxOutputWithTimeout)
	if _, err := humanTokenOutputMode(p); err != nil {
		return err
	}
	limits, err := resolveAttachmentLimits(p, os.Getenv)
	if err != nil {
		return err
	}
	// Startup narration target. Under --tui this is io.Discard: the console
	// owns the terminal, so every fmt.Fprintf below goes nowhere while slog
	// still records the same events in output.log.
	out := serveStdout(p)

	if err := configureServeSocketEnv(p.Socket); err != nil {
		return err
	}
	socketPaths := serveSocketPaths(p.Socket)
	sockPath := socketPaths[0]
	if sockPath == "" {
		return fmt.Errorf("could not determine socket path; pass --socket")
	}
	releaseSingleton, err := acquireAgentdSingletonLock()
	if err != nil {
		return err
	}
	defer releaseSingleton()
	limits.apply(out)
	warnTmuxMissing(out, exec.LookPath)
	// Log each dropped alias as it happens, but hold the operator-facing line
	// until the listening banner: these fire before the SQLite migration
	// narration, which can run for minutes, and an indented sub-bullet stranded
	// above unrelated output reads as belonging to whatever follows it.
	var skippedOptionalSocks []string
	skipOptionalSocket := func(path string, err error) {
		slog.Warn("agentd: optional socket unavailable; skipping",
			"socket", path, "error", err)
		skippedOptionalSocks = appendSocketPath(skippedOptionalSocks, path)
	}
	optionalSockPaths, err := prepareServeSockets(sockPath, socketPaths[1:], skipOptionalSocket)
	if err != nil {
		return err
	}

	// Relocate any pre-split daemon state into ~/.tclaude/data BEFORE opening
	// the DB. The per-data-directory singleton lock above covers custom socket
	// paths too, so exactly one process ever migrates or drives runtime state.
	// The DB and its sidecars must be moved as a group before the first Open() so
	// we never open a db.sqlite whose -wal/-shm were left behind at the old path.
	if err := migrateStateIntoDataDir(); err != nil {
		return fmt.Errorf("relocate daemon state into data dir: %w", err)
	}
	if err := cleanupStaleOneShotHandoffs(); err != nil {
		slog.Warn("agentd: could not remove stale one-shot handoffs", "error", err)
	}
	if name, err := loadOrCreateDashboardCookieName(config.DataDir()); err != nil {
		// Cookie isolation is defense against independent loopback dashboards,
		// not a prerequisite for serving this one. The deterministic
		// per-data-directory fallback remains stable across local restarts.
		slog.Warn("dashboard session: could not load cookie namespace; using data-directory fallback",
			"error", err)
	} else {
		dashboardCookieName = name
	}
	// P0 intentionally wipes only obsolete process run data. The process root
	// also holds template versions, heads, layout-bearing sources, and
	// authorship; those authoring paths must survive the engine replacement.
	if err := removeLegacyProcessRuntimeData(); err != nil {
		return err
	}

	// Open (and, if needed, migrate) the SQLite DB now — AFTER claiming the
	// data-directory singleton above, but BEFORE net.Listen and
	// every listener/dashboard/goroutine below. The daemon owns the DB and all
	// of those depend on it, so a failed schema migration must fail startup
	// here, loudly, before anything comes up on a half-migrated store.
	// Migrations run lazily inside the first Open(); installing a reporter
	// first surfaces their progress (and which one failed) on the operator's
	// terminal. CLI commands install no reporter, so they migrate silently —
	// this output is agentd-only.
	// Migrations are the one startup narration that survives --tui, so this
	// takes os.Stdout rather than `out`. They run BEFORE the console starts,
	// so they cannot land on its screen; a first run can spend a while in
	// here; and a schema upgrade the operator cannot see is exactly the wait
	// that looks like a hang.
	if err := openDatabaseReportingMigrations(os.Stdout); err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	// The M2 broker is deliberately in-process. The opt-in Darwin adapter
	// attaches its exact-slot listeners through this supervised instance;
	// close both on every daemon exit so no route channel survives shutdown.
	defer func() {
		shutdownHostRoutes()
		routeAdapterCloseAll()
		if err := GroupRouteBroker().Close(); err != nil {
			slog.Warn("group-route broker: shutdown incomplete", "error", err)
		}
	}()
	// The Take2 runtime keeps one checkpoint schema and no migrators: a schema
	// change before graduation wipes incompatible run rows (and their cascading
	// evidence) while template authoring and every other table stay untouched.
	if err := wipeIncompatibleProcessRuns(); err != nil {
		return err
	}
	if err := restoreDashboardGraceSessions(); err != nil {
		// Restart handoff is convenience, not an availability or auth
		// prerequisite. Fail closed to the existing sign-in path if the private
		// grace store cannot be read.
		slog.Warn("dashboard session: could not restore restart grace cookies", "error", err)
	}

	// Config drives the dashboard-port resolution below, the auto-launch
	// decision, the clone cooldown, and the spawn guardrails. Load it once
	// up front so every startup knob reads the same snapshot.
	cfg, _ := config.Load()
	// Before any background loop starts: it swaps clcommon.Default.
	stopTmuxControlMode := startTmuxControlMode(cfg)
	defer stopTmuxControlMode()

	listeners, createdSocketPaths, err := listenUnixSockets(sockPath, optionalSockPaths, skipOptionalSocket)
	if err != nil {
		return err
	}
	defer removeSocketPaths(createdSocketPaths)
	defer closeListeners(listeners)
	if p.Socket == "" {
		common.MarkPostSplitDaemonServing()
	}
	// Hot read-only paths (permission checks, per-request flags) read config
	// from memory; the watcher picks up external edits within a few seconds.
	configWatchCtx, stopConfigWatch := context.WithCancel(context.Background())
	defer stopConfigWatch()
	config.WatchShared(configWatchCtx, 5*time.Second)

	// Opt-in profiling endpoint. Started before the background loops below so
	// a capture taken right after startup sees them from their first tick.
	stopProfiling, err := startProfilingServer(p.Pprof, p.PprofAddr, out)
	if err != nil {
		return fmt.Errorf("start profiling endpoint: %w", err)
	}
	defer stopProfiling()

	srv := &http.Server{
		Handler:           withIdentity(buildMux()),
		ReadHeaderTimeout: 5 * time.Second,
		// Stash the underlying *net.UnixConn so the identity middleware
		// can read peer credentials from it, and the accept time so a
		// brokered handler can tell how long its caller had been waiting.
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			ctx = withConnAcceptedAt(ctx, time.Now())
			if uc, ok := c.(*net.UnixConn); ok {
				ctx = context.WithValue(ctx, unixConnKey{}, uc)
				return context.WithValue(ctx, httpProxyProofSubjectKey{}, &httpProxyProofSubject{})
			}
			return ctx
		},
	}

	resourceDelegationDir, resourceDelegationSource := resolveResourceDelegationDir(
		p.ResourceDelegationDir, cfg)
	if resourceDelegationDir != "" {
		validated, validateErr := session.ValidateResourceDelegationDir(resourceDelegationDir)
		if validateErr != nil {
			return validateErr
		}
		if setErr := os.Setenv(session.ResourceDelegationDirEnv, validated); setErr != nil {
			return fmt.Errorf("export resource delegation directory: %w", setErr)
		}
		if runtimeErr := session.PropagateResourceDelegationToTmux(); runtimeErr != nil {
			return runtimeErr
		}
		slog.Info("external resource delegation enabled",
			"directory", validated, "source", resourceDelegationSource)
		fmt.Fprintf(out, "  resource delegation: %s (%s)\n", validated, resourceDelegationSource)
	} else if clearErr := session.ClearResourceDelegationFromTmux(); clearErr != nil {
		return clearErr
	}

	// With --tui AND --own-tmux-server the daemon owns the tclaude tmux server
	// for the console's lifetime — but only one it started itself: with no
	// server running it starts an empty one with exit-empty off, so it stays up
	// with no agents in it, and kills it on the way out if it is still empty
	// then. A server that was already there is left alone in both directions,
	// and so is an owned one that has picked up sessions.
	//
	// It is opt-in because tying the server's lifetime to a daemon changes what
	// quitting costs: agent panes normally outlive it. Without --tui the flag has
	// nothing to attach to — no console, so no lifetime to tie the server to — so
	// it is inert there, but says so rather than doing nothing quietly.
	//
	// Placed after the resource-delegation resolution above because that decides
	// whether this daemon may own a server at all, and before anything that can
	// create a session, so the probe sees the host as the operator left it.
	//
	// Shutdown order, since it is easy to misread: defers run LIFO, so this one
	// — registered here, before the cron/sweep defer far below — runs AFTER
	// `close(cronStop)`, after stopTUI has given the terminal back, and after
	// the graceful drain at the end of this function, which is inline rather
	// than deferred and so has already completed.
	//
	// close(cronStop) signals the background sweeps; it does not await them, and
	// none of them register with a WaitGroup. A sweep can therefore still be
	// mid-tick when the kill lands. That is deliberate: what a late sweep does
	// is read tmux and conclude the sessions are gone (true — the kill ends
	// them) or relaunch one, which the next daemon's reaper reconciles the way
	// it reconciles any pane that died while nothing was watching. Awaiting
	// every sweep instead would put shutdown behind whatever the slowest one is
	// doing, several of which poll the network, turning a self-correcting race
	// into a hang on the way out.
	ownsTmuxServer := false
	switch {
	case tmuxServerOwnershipRequested(p):
		// os.Stdout, not `out`: `out` is io.Discard under --tui because the
		// console owns the terminal, but by the time this teardown runs the
		// console has handed it back, and whether the operator's tmux sessions
		// survived the quit is the last thing they need to read.
		stopTmuxServer, owned := startTUITmuxServer(os.Stdout)
		ownsTmuxServer = owned
		defer stopTmuxServer()
	case p.OwnTmuxServer:
		slog.Warn("--own-tmux-server ignored: it only applies to the terminal UI (--tui)")
		fmt.Fprintln(out, "  --own-tmux-server ignored: it only applies with --tui")
	}

	// HTTP listeners for the human-approval popup (Phase B of the
	// permission story) — the dashboard rides on the same listener. The
	// port is resolved flag > config > random (0): a fixed port gives a
	// stable, bookmarkable URL, while the default :0 never collides with
	// another daemon or app. The URL is derived from ln.Addr() and fed to
	// xdg-open / `tclaude agent dashboard`, never persisted. A concrete
	// non-loopback bind is additive: startPopupServer keeps the same port
	// available on 127.0.0.1 for local dashboard actions.
	//
	// Bind failure is FATAL: the dashboard + approval popup are essential,
	// and a configured fixed port that is already in use must surface at
	// startup, not silently degrade to a random port (which would break the
	// bookmark / reverse-proxy / firewall rule the fixed port was set up
	// for). An out-of-range port likewise fails the bind and aborts here.
	//
	// A bare --tui replaces this LOOPBACK surface with an in-terminal console:
	// the listener is not started and popupBaseURL stays empty. Every reader
	// of popupBaseURL already handles that (the tray's dashboard entry,
	// `tclaude agent dashboard`, /v1/info) — with one consequence worth
	// stating plainly: an agent's ask-human approval request keys on
	// popupBaseURL, so it has nowhere to appear and fails closed. Grants must
	// then come from `tclaude agent permissions grant`, and that holds even
	// when the separate remote-access listener below is enabled, which --tui
	// does not disable (it is its own explicit opt-in). Asking for the web
	// dashboard alongside --tui (see dashboardRequested) brings all of that
	// back — the two surfaces run side by side over the same daemon.
	var popupSrv *http.Server
	if !dashboardRequested(p) {
		slog.Info("dashboard listener not started: --tui with no dashboard flag; " +
			"the terminal UI is the only operator surface")
	} else {
		dashPort, dashPortSrc := resolveDashboardPort(p.DashboardPort, cfg)
		dashboardFixedPort.Store(int64(dashPort))
		dashBind, dashBindSrc := resolveDashboardBind(p.DashboardBind, cfg)
		dashboardBindHost = dashBind
		srv, popupURL, err := startPopupServer(dashBind, dashPort)
		if err != nil {
			return fmt.Errorf("start dashboard/approval-popup server (port source: %s, bind source: %s): %w", dashPortSrc, dashBindSrc, err)
		}
		popupSrv = srv
		popupBaseURL = popupURL
		if isLoopbackHost(dashBind) {
			slog.Info("dashboard listener", "bind", dashBind, "bind_source", dashBindSrc, "port", dashPort, "port_source", dashPortSrc, "url", popupBaseURL)
		} else {
			// A non-loopback bind is network-exposed — call it out loudly so an
			// accidental 0.0.0.0 (no auth in front) can't hide in a quiet log line.
			slog.Warn("dashboard listener bound NON-LOOPBACK — exposed on the network; put your own auth (reverse proxy / VPN) in front",
				"bind", dashBind, "bind_source", dashBindSrc, "port", dashPort, "port_source", dashPortSrc, "url", popupBaseURL)
			fmt.Fprintf(out, "  ⚠ dashboard bound to %s (non-loopback) — network-exposed; front it with your own auth\n", dashBind)
		}
	}

	if hint := agent.ChatSkillHint(); hint != "" {
		fmt.Fprintf(out, "  ⚠ %s\n", hint)
	}

	// Operator token — positively authenticates the human operator on the
	// CLI / Unix-socket path so the daemon can fail closed instead of
	// assuming "no Claude Code ancestor => human". By default minted fresh
	// each daemon lifetime and held only in memory; with persistence opted
	// in (flag ORs config) it is generated once and stored in a 0600 private
	// file by default; the OS keychain requires a separate explicit opt-in.
	// Never written through slog
	// (slog → output.log); the banner below prints it only to a TTY.
	persist, useKeychain := resolveOperatorTokenPersistence(
		p.PersistOperatorToken, p.PersistOperatorTokenKeychain, cfg)
	operatorTok, tokenSrc := resolveOperatorToken(persist, useKeychain)
	operatorTokenStore.Store(string(tokenSrc.kind))
	slog.Info("operator token", "source", tokenSrc.kind, "persisted", tokenSrc.kind != tokenSourceEphemeral)

	// Auto-launch the dashboard in the browser when the human opted in
	// — either via --auto-launch-dashboard or the persistent
	// agent.auto_launch_dashboard config field. Saves a separate
	// `tclaude agent dashboard` after every daemon start. Best-effort:
	// a failed launch is logged, never fatal.
	// Gated on a listener actually being up rather than on the flag alone:
	// with a bare --tui there is nothing to open, and a config-file
	// auto_launch_dashboard must not send a browser at a port nobody bound.
	// The theme re-skins below are the browser's business only — the terminal
	// console has no theming at all.
	// This must stay synchronous and before the socket's srv.Serve below: the
	// desktop launcher reads /v1/info's auto_launched_dashboard as soon as
	// the socket answers, to decide whether to open a tab of its own.
	if popupBaseURL != "" && shouldAutoLaunchDashboard(p.AutoLaunchDashboard, cfg) {
		// slop and wizard are mutually exclusive re-skins; slop wins if both
		// flags are set, matching the client's applySlopThemeIfRequested.
		theme := ""
		if p.Slop {
			theme = "slop"
		} else if p.Wizard {
			theme = "wizard"
		}
		autoLaunchDashboard(theme, out)
	}

	// Optional network-exposed dashboard listener (LAN / mesh / tunnel),
	// off unless remote_access.enabled + bind are set. A SEPARATE HTTPS
	// server with mTLS + passphrase auth; the loopback dashboard above is
	// untouched. Best-effort: a missing material / failed bind is logged and
	// surfaced on the banner, never fatal — the rest of the daemon runs.
	var remoteSrv *http.Server
	if cfg.RemoteAccessEnabled() {
		if rs, err := startRemoteServer(cfg.RemoteAccessBind()); err != nil {
			slog.Error("remote-access: failed to start listener", "bind", cfg.RemoteAccessBind(), "err", err)
			fmt.Fprintf(os.Stderr, "  remote access: FAILED to start on %s: %v\n", cfg.RemoteAccessBind(), err)
		} else {
			remoteSrv = rs
			slog.Info("remote-access listener started", "bind", cfg.RemoteAccessBind())
			fmt.Fprintf(out, "  remote access (mTLS+passphrase): https://%s\n", cfg.RemoteAccessBind())
		}
	}

	// Clone cooldown (see CloneCooldown). Resolved once here at startup,
	// tier order flag > config > default; the clone handler reads
	// CloneCooldown per request.
	cooldown, source := resolveCloneCooldown(p.AgentCloneCooldown, cfg)
	CloneCooldown = cooldown
	slog.Info("clone cooldown", "cooldown", cooldown, "source", source)

	// Spawn guardrails — resolve the runaway-prevention knobs from the
	// config.json `agent` section into the agentd package vars once,
	// here at startup; handleGroupSpawn reads them per request. Absent
	// fields keep the built-in defaults. See spawn_guardrails.go.
	slog.Info("agent-spawn guardrails", "config", resolveSpawnGuardrailConfig(cfg))

	// Branch-history PR enrichment — off by default. When on, the
	// dashboard's branch-link resolver also stamps resolved PRs onto
	// the conv_branch_history table. The branch re-scan and hook append
	// run regardless. See branchlinks.go. Reset before the conditional
	// assignment so a config without an `agent` section can't leave a
	// stale value from an earlier resolve.
	branchHistoryPREnrichment = false
	if cfg != nil && cfg.Agent != nil {
		branchHistoryPREnrichment = cfg.Agent.BranchHistoryPREnrichment
	}
	slog.Info("branch-history PR enrichment", "enabled", branchHistoryPREnrichment)

	// Terminal preference. claude.go's PersistentPreRun already applied
	// the config file's `terminal` field (tier 2); the --terminal flag
	// (tier 1) overrides it here. Resolve then runs the one-time
	// terminal detection now, at startup, so every later agent spawn
	// opens a window with no fresh PATH / bundle / osascript lookups.
	resolveTerminalPreference(p.Terminal, out)

	// Recurring agent_cron_jobs scheduler. Runs in its own goroutine
	// and stops when the daemon-wide quit channel closes.
	cronStop := make(chan struct{})
	defer close(cronStop)
	// Everything that acts on its own starts here, and only here: on a machine
	// restored from a backup none of it may run before the operator releases
	// the hold (restore_hold.go).
	startWork := func() error {
		// Before the first link is up, so that nothing is asked of this machine meanwhile.
		tellOfLinkChannelsNow()
		go runLinkChannelsNotice(cronStop)
		startFederation()
		startBoardUpdateChecker(cronStop)
		startResilienceScheduler(cronStop)
		startMorphWatcher(cronStop)
		startCronScheduler(cronStop)
		startStandingOrderDebounceScheduler(cronStop)
		startTriggerScheduler(cronStop)
		startTriggerSourcePollers(cronStop)
		if err := startAWBReadyPollers(cronStop, cfg); err != nil {
			return err
		}
		// Processes runtime: one bounded startup page plus a coarse fallback sweep.
		// Each actively advancing run is claimed by exactly one daemon-owned drive;
		// SQLite remains the only authoritative checkpoint writer.
		startProcessRunRuntime(cronStop)

		// Staged-spawn wave runner (JOH-244). Advances any in-flight deploy
		// choreography: spawns each deferred wave once the prior wave's agents are
		// up and idle (or a per-template max-wait cap fires). Restart-safe — the
		// durable group_wave_choreography table is the whole state, re-armed on the
		// first sweep. Shares the daemon-wide stop channel. See waves.go.
		startWaveChoreographyRunner(cronStop)

		// agent_sudo_grants housekeeping. Hard-deletes expired rows
		// older than sudoGrantsRetention so the table stays bounded.
		// Shares the same stop channel — both sweeps shut down together
		// when the daemon quits.
		startSudoGrantsCleanup(cronStop)
		// The last run's --ask-human prompts died with it: their board questions
		// close (taskboard_mirror.go).
		sweepMirroredApprovals()
		migrateStewardDefaultPermissions(cfg)
		reconcileStewardAccess(cfg)
		startOneShotDirectoryCleanup(cronStop)

		// audit_log retention sweep (JOH-268). Hard-deletes audit rows older
		// than the configured retention window (default 30 days) so the command
		// trail stays bounded. Shares the daemon-wide stop channel. See
		// audit_cleanup.go.
		startAuditLogCleanup(cronStop)

		// Pages saved with a group that the last run left open have no stage
		// now: they show as closed and reopen on request (pages_saved.go).
		closeSavedPagesAtStart()

		// Subscription usage history retention. The current-value caches stay
		// untouched; only 15-minute graph samples older than the default 90-day
		// window are removed. See usage_history_cleanup.go.
		startSubscriptionUsageCleanup(cronStop)

		// Opt-in backup of every agent and group on this machine (fleet_backup.go).
		startFleetBackup(cronStop)

		// Unread-message reminder sweep. Re-nudges an online, idle, non-retired
		// agent every ~10 minutes about a delivered message it hasn't read yet;
		// a pane blocked on a permission/elicitation dialog is left alone until
		// it clears. Shares the daemon-wide stop channel. See unread_reminder.go.
		startUnreadReminderSweep(cronStop)

		// Long-horizon retired-agent cleanup (JOH-269). OPT-IN: when the human
		// enables agent.retired_cleanup, permanently deletes agents/convs that
		// have been retired longer than the configured window (~1 year by
		// default). Off by default — retire stays the non-destructive half of
		// cleanup. Shares the daemon-wide stop channel. See retired_cleanup.go.
		startRetiredAgentCleanup(cronStop)

		// Session reaper. Sweeps for sessions whose tmux session + process
		// are gone and stamps status=exited — a crashed or kill -9'd agent
		// fires no SessionEnd hook, so without this its row would stay
		// frozen at its last hook status. Shares the daemon-wide stop
		// channel.
		startSessionReaper(cronStop)
		startAgentRecovery(cronStop)

		// Export-job housekeeping (JOH-265). Times out requested/running export
		// jobs whose agent never delivered, and TTL-prunes terminal jobs + their
		// on-disk artifacts under ~/.tclaude/exports. Shares the stop channel.
		startExportJobsCleanup(cronStop)
		startHumanMessageAttachmentCleanup(cronStop)
		startAgentMessageAttachmentCleanup(cronStop)
		startPiWalledAuthSync(cronStop)

		// Pending-spawn sweeper. Finishes enrollment for non-blocking spawns
		// whose conv-id materialised only after the spawn returned PENDING —
		// the JOH-205 inc2 back-fill: a Codex held behind a startup gate
		// (untrusted dir / new-hooks-config / OpenAI auth modal) takes no first
		// turn, so its conv-id never appears synchronously; once the operator
		// clears the gate and the first turn lands, this sweep enrolls the agent
		// and drops the pending_spawns row. Restart-safe. Shares the daemon-wide
		// stop channel.
		startPendingSpawnSweeper(cronStop)

		// Group task board housekeeping: archives and purges done and dropped
		// tasks, hourly. Does nothing while features.taskboard is off.
		startTaskboardSweep(cronStop)
		startTaskboardIdleSweep(cronStop)

		// Size-based rotation of ~/.tclaude/output.log. agentd holds the
		// log fd for its whole life, so rotation renames the file and
		// reopens a fresh one in-process. Shares the daemon-wide stop
		// channel. See logrotate.go.
		startLogRotation(cronStop, common.ActiveLogRotator(), cfg)

		// Plugin status checker. Re-probes every plugins.json step-check
		// each minute and caches the results, so the dashboard's Plugins
		// tab + warning badge stay fresh without the 2s snapshot poll ever
		// spawning a subprocess. Shares the daemon-wide stop channel.
		startPluginChecker(cronStop)

		// Tells the operator when an external steward's credential runs out with its
		// workers still running. Shares the daemon-wide stop channel.
		startExternalStewardExpiryWatch(cronStop)

		// Says in Messages when agentd started without the login shell's
		// environment (serve_login_env.go).
		reportLoginEnvFailure()

		// One cross-repository PR poll feeds the footer and every Groups PR badge.
		// The GraphQL response carries open/recent state plus CI rollups into the
		// canonical per-PR caches; the 2s snapshot only reads those shared caches.
		startAuthoredOpenPRPoller(cronStop)
		startTrackedPRAuthorsPoller(cronStop)
		// The GitLab counterpart for the footer's Open MRs indicator: one GraphQL
		// query per configured instance, every 30 seconds (openmrs.go).
		startAuthoredOpenMRPoller(cronStop)

		// Subscription-usage poller. Disabled by default; when
		// usage.poll_anthropic_api is enabled it keeps the SQLite usage_cache
		// row fresh via the Anthropic usage API even when no Claude Code
		// statusbar is running to populate it. Shares the daemon-wide stop
		// channel.
		startUsagePoller(cronStop)
		startCostOpeningRefresher(cronStop)
		startUsageFleetPoller(cronStop)
		startHostMetricsPoller(cronStop)
		// Launches capacity-queued spawns, in order, as capacity frees.
		startSpawnQueue(cronStop)

		// Codex subscription-usage poller. Codex has no usage API wired into
		// tclaude, so this lifts the 5h/weekly rate limits off Codex's local
		// rollout files into an in-memory snapshot the dashboard reads beside
		// the Claude figures. Cheap (only recently-touched rollouts are read)
		// and a no-op when Codex isn't installed. Shares the daemon-wide stop
		// channel.
		startCodexUsagePoller(cronStop)

		// Copilot live-usage sweep. Copilot's durable event log cannot carry a
		// per-call token meter (the events that would are `ephemeral` and never
		// written), but the CLI keeps the same accounting in its own SQLite store,
		// which this reads STRICTLY read-only on a 2s tick — one batched query per
		// COPILOT_HOME covering every live pane under it, never a connection per
		// conversation. A host that doesn't run Copilot opens nothing at all, and
		// every failure degrades to the durable-log follower rather than the
		// daemon. Shares the daemon-wide stop channel.
		startCopilotUsagePoller(cronStop)

		// Codex app-server processes belong to their panes, not to agentd. Re-adopt
		// surviving generations by proving their pid/socket/version/exact thread;
		// the durable CAS in that sweep prevents concurrent daemon starts from both
		// registering one generation. Until proof completes the selected drive
		// remains fail-closed and holds mail.
		if session.ValidateCodexNativeRegistrySetup() == nil {
			if err := adoptLiveCodexProfilesIntoInstalledRegistry(); err != nil {
				slog.Warn("adopt live generated Codex profiles into installed registry", "error", err)
			}
		}
		if err := session.ReconcileCodexNativePermissionRegistry(); err != nil {
			slog.Warn("reconcile native Codex permission registry", "error", err)
		}
		startCodexAppServerRecovery(cronStop)

		// Copilot model-catalog mirror. The send-keys drive cannot ask its pane for
		// model capabilities, so this refreshes Copilot's authenticated remote
		// catalog once at startup and hourly, keeping a 24-hour last-known-good
		// snapshot in tclaude's SQLite database. Missing optional CLIs are an info-
		// only no-op; installed but unauthenticated/broken tooling logs as an error.
		startCopilotModelCatalogMirror(cronStop)
		// Copilot exposes its finite monthly premium-request allowance through the
		// authenticated account.getQuota RPC. Retain a 15-minute account-wide
		// history for the Usage tab and the Groups top-bar glance.
		startCopilotQuotaPoller(cronStop)

		// Live conv_index monitor. One fsnotify watcher over
		// ~/.claude/projects/ keeps the conv_index SQLite cache fresh as
		// conversation .jsonl files change, so the dashboard (and any other
		// reader) can trust cached rows instead of re-stat+reparsing each
		// .jsonl on every access. Shares the daemon-wide stop channel.
		startConvMonitor(cronStop)

		// Web Push: send the pushes notifications queue for the operator's
		// subscribed devices (push.go).
		startPushSender(cronStop)

		// Codex writes app-tool "Always allow" choices into the active -p config
		// profile. For tclaude's launch-unique managed profiles that file is
		// temporary, so watch verified profile additions and promote only those
		// explicit choices into the persistent Codex config. The pane cleanup path
		// performs the same reconciliation once more before deleting the profile.
		startCodexApprovalMonitor(cronStop)

		// Launch bootstrap scripts self-delete as their pane's first action; a
		// pane killed before that leaves a stale script carrying the exported
		// environment. Each launch sweeps too, but a startup sweep bounds a
		// stranded script's lifetime by daemon restarts rather than by whenever
		// the next launch happens to run.
		session.SweepStaleLaunchScripts()
		return nil
	}
	if restorehold.Held() {
		announceRestoreHold(out)
		restartOnRelease(cronStop)
	} else if err := startWork(); err != nil {
		return err
	}

	// Copilot API reconnect. Handles live in process memory, so this daemon
	// starts with none while every `copilot --ui-server` pane from before the
	// restart is still running and still holding its conversation. Since
	// TCL-1058 those conversations HOLD their messages rather than falling back
	// to keystrokes, so without this they stay mute until somebody relaunches
	// them. One-shot rather than a sweep: there is no drop to observe, only
	// state that does not exist yet. A restored database has no such
	// conversations, held or not. See copilot_api_reconnect.go.
	startCopilotAPIReconnect(cronStop)

	// Online conversations are enrolled as agents by the session reaper's
	// continuous liveness sweep (its first tick fires immediately at
	// startup) — see enrollOnlineSession. That subsumes the one-shot
	// startup reconcile this used to run and keeps enrolling convs that
	// come online later, so terminal-launched sessions (`tclaude conv
	// new`) surface on the dashboard like web-UI spawns do.

	// Both the Unix-socket server and the popup server run in
	// goroutines so the main goroutine is free for the tray loop
	// (systray needs the main thread on every supported platform).
	serveErrCh := make(chan error, len(listeners))
	// Report what is actually bound, not what was attempted. listenUnixSockets
	// returns the canonical socket first, so the tail is exactly the optional
	// restart-stable and compatibility endpoints that came up.
	boundOptional := createdSocketPaths[1:]
	slog.Info("agentd listening", "socket", sockPath, "additional_sockets", boundOptional,
		"skipped_additional_sockets", skippedOptionalSocks, "popup", popupBaseURL)
	fmt.Fprintf(out, "tclaude agentd listening on %s\n", sockPath)
	for _, additional := range boundOptional {
		fmt.Fprintf(out, "  additional agent socket: %s\n", additional)
	}
	for _, skipped := range skippedOptionalSocks {
		fmt.Fprintf(out, "  additional agent socket unavailable (skipped): %s\n", skipped)
	}
	if popupBaseURL != "" {
		dashLoc := "loopback"
		if !isLoopbackHost(dashboardBindHost) {
			dashLoc = "bind " + dashboardBindHost
		}
		fmt.Fprintf(out, "  agent dashboard:        run `tclaude agent dashboard` (%s %s)\n", dashLoc, popupBaseURL)
		fmt.Fprintf(out, "  human approvals + access requests appear in the dashboard's Messages tab\n")
	}
	// With a console running, the token always moves into it (see
	// tokenBannerInTUI): stdout is discarded there, so this banner would go
	// nowhere.
	if !tokenBannerInTUI(p) {
		printOperatorTokenBanner(operatorTok, tokenSrc, p)
	}
	for _, ln := range listeners {
		ln := ln
		go func() { serveErrCh <- srv.Serve(ln) }()
	}

	quit := newQuitter()
	configureSelfUpdateRestart(quit.signal)
	// After the restart hook: update_on_start may apply and restart.
	startSelfUpdateScheduler()
	defer stopSelfUpdateScheduler()
	linkNotice, stopLinkNotice := context.WithCancel(context.Background())
	defer stopLinkNotice()
	go runGroupLinkNotice(linkNotice)
	// A self-update or a moved binary leaves a managed app launcher naming
	// the old one; rewrite it now that this binary runs.
	go refreshStaleAppLauncher(context.Background())
	// Fleet release metadata polling belongs to the federation runtime
	// (fleet_metadata.go): a standalone daemon adds no network traffic, and
	// explicit local update/install requests still work.
	defer stopHarnessOperations()
	defer stopNodeRuns()
	defer stopNodeUpdateScripts()
	if home, err := canonicalOperatorHome(); err == nil {
		if err := harnessops.EnableUserPath(home); err != nil {
			return err
		}
	}
	// Build the spawn dialog's harness catalog off the poll path before the
	// first dashboard poll asks for it (harness_catalog_cache.go). After
	// EnableUserPath: the build looks up harness CLIs (pi) on PATH, and a
	// managed install is only on it from here on.
	warmHarnessCatalog()

	// Translate any of: SIGINT/SIGTERM, the socket server dying,
	// "Quit" from the tray menu, into a single shutdown signal.
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		select {
		case <-sig:
			slog.Info("agentd received shutdown signal")
		case err := <-serveErrCh:
			if err != nil && err != http.ErrServerClosed {
				slog.Error("agentd socket server failed", "error", err)
			}
		}
		quit.signal()
	}()

	// The tray probe runs BEFORE the terminal UI starts: on a headless host —
	// exactly where --tui is most useful — an unavailable tray is the normal
	// outcome, and its stderr line would otherwise land on top of the freshly
	// entered alt screen, where bubbletea's diff renderer never repaints over
	// it.
	trayDisabled := shouldDisableTray(p.NoTray, cfg)
	if !trayDisabled {
		if err := checkTrayPrerequisites(); err != nil {
			// fyne.io/systray's Linux backend leaves its DBus connection nil
			// when startup fails, then unconditionally closes it from Quit.
			// Skipping the tray here keeps headless/WSL shutdown on the normal
			// graceful path instead of turning Ctrl+C into a nil-pointer panic.
			slog.Warn("system tray unavailable; continuing without it", "error", err)
			fmt.Fprintf(os.Stderr, "system tray unavailable; continuing without it: %v\n", err)
			trayDisabled = true
		}
	}
	// A restart on macOS must not exec in place once the tray has run.
	trayShown.Store(!trayDisabled)

	// Terminal UI (--tui): the simplified in-terminal dashboard. It runs on
	// its own goroutine — the main goroutine still belongs to the tray loop —
	// and stops when the daemon-wide quit channel closes, whichever end
	// requests the shutdown first. Started last so every startup line, the
	// operator-token banner included, is already on the scrollback the alt
	// screen restores on exit.
	stopTUI := func() error { return nil }
	if p.TUI {
		startup := tuiStartup{
			dashboardURL:    popupBaseURL,
			suppressSecrets: !humanTokenSecretsAllowed(p),
			ownsTmuxServer:  ownsTmuxServer,
		}
		if tokenBannerInTUI(p) {
			startup.operatorToken, startup.tokenSource = operatorTok, tokenSrc
		}
		stopTUI = startServeTUI(quit, startup)
	}
	defer func() { _ = stopTUI() }()

	var unexpectedTrayErr error
	if trayDisabled {
		// Legacy / headless path: just block on shutdown.
		<-quit.ch
	} else {
		// Tray path: when shutdown is requested for any reason
		// (signal, server error, tray Quit), call systray.Quit() to
		// unblock systray.Run on the main goroutine.
		go func() {
			<-quit.ch
			systray.Quit()
		}()
		trayErr := runTrayBlocking(trayConfig{
			SocketPath:   sockPath,
			PopupBaseURL: popupBaseURL,
		}, quit.signal)
		if trayErr != nil {
			select {
			case <-quit.ch:
				// A shutdown request was already in flight. This is the
				// known systray Linux teardown defect; keep Ctrl+C clean.
				slog.Warn("system tray teardown failed", "error", trayErr)
			default:
				// A tray panic outside shutdown should still stop the daemon
				// cleanly, but remain visible to the caller as an error.
				unexpectedTrayErr = trayErr
				quit.signal()
			}
		}
	}

	// Give the terminal back before the drain below: shutdown can take
	// several seconds, and the operator should not be watching a frozen
	// alt-screen while it runs. Idempotent — the deferred call is only a
	// backstop for the early-return paths above.
	tuiErr := stopTUI()

	// Graceful shutdown.
	stopCodexContextRefreshes()
	stopCopilotContextRefreshes()
	stopGeminiContextRefreshes()
	stopCopilotUsagePoller()
	stopCopilotAPIStateConsumers()
	if err := preserveDashboardSessionForRestart(); err != nil {
		// The live daemon remains secure; the only loss is that browsers will
		// need to sign in again after this restart.
		slog.Warn("dashboard session: could not preserve restart grace cookie", "error", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	if err := processRuns.shutdown(ctx); err != nil {
		slog.Warn("process runtime: shutdown did not drain", "error", err)
	}
	shutdownHostRoutes()
	routeAdapterCloseAll()
	if err := GroupRouteBroker().Close(); err != nil {
		slog.Warn("group-route broker: shutdown incomplete", "error", err)
	}
	_ = srv.Shutdown(ctx)
	if popupSrv != nil {
		_ = popupSrv.Shutdown(ctx)
	}
	if remoteSrv != nil {
		_ = remoteSrv.Shutdown(ctx)
	}
	cancel()

	// Reserve a separate bounded window for durability work. HTTP/process
	// draining may legitimately consume its full budget, but that should not
	// make an otherwise graceful exit skip the checkpoint flush entirely.
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer flushCancel()
	if saved, err := flushCodexTelemetryCheckpoints(flushCtx); err != nil {
		slog.Warn("codex-telemetry: graceful checkpoint flush incomplete",
			"saved", saved, "error", err, "module", "agentd")
	} else if saved > 0 {
		slog.Info("codex-telemetry: flushed checkpoints on graceful shutdown",
			"saved", saved, "module", "agentd")
	}
	// Both are nil on an ordinary shutdown; errors.Join keeps whichever
	// surface actually failed (a tray panic, a console that could not run)
	// in the exit status.
	return errors.Join(unexpectedTrayErr, tuiErr)
}

// openDatabaseReportingMigrations opens the singleton SQLite DB, printing
// schema-migration progress to out — the operator's terminal, including under
// --tui, where every other startup line is discarded (see serveStdout). It is the
// first thing runServe does so a migration failure aborts startup before any
// listener, dashboard, or goroutine comes up (see the call site).
//
// The reporter prints to stdout — the same channel as the rest of the startup
// banner — and mirrors the summary bookends (begin/done/failure/already-current)
// into output.log via slog so the Logs tab keeps a durable record. A restart
// with no pending migration prints a single "already up to date" line (via
// AlreadyCurrent) rather than staying silent, so the operator can always tell a
// clean no-op apart from a migration that failed before reporting. It is set
// only here, before the first Open(), so no CLI command ever inherits it.
func openDatabaseReportingMigrations(out io.Writer) error {
	db.SetMigrationReporter(&db.MigrationReporter{
		AlreadyCurrent: func(version, _ int) {
			fmt.Fprintf(out, "database schema already up to date (v%d); no migrations needed\n", version)
			slog.Info("db: schema already up to date; no migrations applied", "version", version)
		},
		Begin: func(from, to int) {
			slog.Info("db: applying schema migrations", "from", from, "to", to)
			fmt.Fprintf(out, "migrating database schema v%d → v%d…\n", from, to)
		},
		Applying: func(version int) {
			// No trailing newline: reportApplied / reportFailed completes the line.
			fmt.Fprintf(out, "  applying migration v%d… ", version)
		},
		Applied: func(_ int) {
			fmt.Fprintln(out, "ok")
		},
		Failed: func(version int, err error) {
			fmt.Fprintf(out, "FAILED: %v\n", err)
			slog.Error("db: schema migration failed", "version", version, "error", err)
		},
		Notice: func(version int, message string) {
			// Fires between Applying and Applied, whose line is still open.
			// Break it so the disclosure does not run into "  applying…".
			fmt.Printf("\n\nNOTICE (migration v%d):\n%s\n\n", version, message)
			slog.Warn("db: schema migration disclosure", "version", version, "message", message)
		},
		Done: func(to int) {
			fmt.Fprintf(out, "database schema up to date (v%d)\n", to)
			slog.Info("db: schema migrations complete", "version", to)
		},
	})
	if _, err := db.Open(); err != nil {
		return err
	}
	// A previous daemon may have died after claiming a nudge but before it
	// could complete/release it. No worker from that process survives this
	// startup, so every residual lease is orphaned and safe to release.
	if n, err := db.ReleaseAllAgentMessageNudgeClaims(); err != nil {
		return fmt.Errorf("release orphaned nudge claims: %w", err)
	} else if n > 0 {
		slog.Warn("released orphaned nudge claims at startup", "count", n)
	}
	return nil
}

// shouldDisableTray reports whether `tclaude agentd serve` should skip
// the system tray icon. The --no-tray flag (flagSet) and the persistent
// agent.disable_tray config field OR together — either one suppresses
// the tray — so a service/autostart launch can stay tray-less without
// carrying the flag. Mirrors shouldAutoLaunchDashboard (inverted polarity).
func shouldDisableTray(flagSet bool, cfg *config.Config) bool {
	if flagSet {
		return true
	}
	return cfg != nil && cfg.Agent != nil && cfg.Agent.DisableTray
}

// quitter funnels multiple shutdown sources (signal, tray, server
// error) into one idempotent close on the quit channel.
type quitter struct {
	once sync.Once
	ch   chan struct{}
}

func newQuitter() *quitter {
	return &quitter{ch: make(chan struct{})}
}

func (q *quitter) signal() {
	q.once.Do(func() { close(q.ch) })
}

// resolveTerminalPreference applies the --terminal flag (the highest
// priority tier) over whatever the config file already set, then runs
// the one-time terminal detection and prints the picked terminal as
//
//	selected terminal: <os>/<terminal>
//
// An unknown --terminal value is warned about, not fatal — auto-detect
// still applies. A detection failure is logged but never aborts
// startup; the daemon runs fine, agent shell windows just won't open.
func resolveTerminalPreference(flagValue string, out io.Writer) {
	if flagValue != "" {
		if id := terminal.CanonicalTerminalID(flagValue); id != "" {
			terminal.SetPreferred(id)
		} else {
			slog.Warn("unknown --terminal value; falling back to auto-detect",
				"value", flagValue, "known", terminal.KnownTerminalIDs())
		}
	}
	if err := terminal.Resolve(); err != nil {
		slog.Warn("terminal detection failed; agent shell windows will be unavailable",
			"error", err)
		return
	}
	fmt.Fprintf(out, "selected terminal: %s/%s\n", runtime.GOOS, terminal.ResolvedTerminal())
}

// resolveCloneCooldown resolves the clone cooldown — the minimum
// cooldown between two clones of the same source conv (see
// CloneCooldown). Priority, highest first:
//
//  1. the --agent-clone-cooldown serve flag
//  2. the agent.clone_cooldown config.json field
//  3. the built-in defaultCloneCooldown (1m)
//
// The value is a Go duration string; "0" disables the cooldown. A
// missing value at a tier is skipped silently; a present-but-invalid
// (unparseable or negative) value is warned about and skipped. Either
// way the next tier is consulted. Returns the resolved duration and
// the tier it came from, for the startup log line.
func resolveCloneCooldown(flagValue string, cfg *config.Config) (time.Duration, string) {
	if d, ok := parseCloneCooldown(flagValue, "--agent-clone-cooldown"); ok {
		return d, "flag"
	}
	if cfg != nil && cfg.Agent != nil {
		if d, ok := parseCloneCooldown(cfg.Agent.CloneCooldown, "agent.clone_cooldown"); ok {
			return d, "config"
		}
	}
	return defaultCloneCooldown, "default"
}

// resolveResourceDelegationDir applies the operator-facing precedence for the
// external cgroup root: serve flag, environment, config file, then unset.
func resolveResourceDelegationDir(flagValue string, cfg *config.Config) (string, string) {
	if value := strings.TrimSpace(flagValue); value != "" {
		return value, "flag"
	}
	if value := strings.TrimSpace(os.Getenv(session.ResourceDelegationDirEnv)); value != "" {
		return value, "environment"
	}
	if cfg != nil && cfg.Agent != nil {
		if value := strings.TrimSpace(cfg.Agent.ResourceDelegationDir); value != "" {
			return value, "config"
		}
	}
	return "", "legacy self-cgroup derivation"
}

// parseCloneCooldown parses one tier's raw value. An empty string
// means "tier not set" — returns ok=false with no warning. A non-empty
// but unparseable or negative value is warned about (source names the
// tier) and also returns ok=false so the caller falls through.
func parseCloneCooldown(value, source string) (time.Duration, bool) {
	if value == "" {
		return 0, false
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		slog.Warn("invalid "+source+"; ignoring", "value", value, "error", err)
		return 0, false
	}
	if d < 0 {
		slog.Warn("negative "+source+"; ignoring", "value", value)
		return 0, false
	}
	return d, true
}

// resolveDashboardPort resolves the loopback port the dashboard +
// human-approval popup bind to. Priority, highest first:
//
//  1. the --dashboard-port serve flag (when > 0)
//  2. the agent.dashboard_port config.json field (when > 0)
//  3. 0 — let the OS pick a random free port (the default)
//
// A non-positive value at a tier means "not set here" and resolution
// falls through to the next tier; passing 0 on the flag therefore can't
// force a random port over a configured one, which is the right default
// (a fixed config port is the deliberate setting). An out-of-range
// positive value is returned as-is and surfaces as a fatal bind error in
// startPopupServer — an explicitly requested port that can't be honoured
// must crash startup, not silently fall back (the config editor's
// Validate catches the same mistake earlier, with a friendly message).
// Returns the resolved port (0 = random) and the tier it came from, for
// the startup log line + the bind-error message.
func resolveDashboardPort(flagValue int, cfg *config.Config) (int, string) {
	if flagValue > 0 {
		return flagValue, "flag"
	}
	if cfg != nil && cfg.Agent != nil && cfg.Agent.DashboardPort > 0 {
		return cfg.Agent.DashboardPort, "config"
	}
	return 0, "default (random)"
}

// defaultDashboardBind is the loopback-only host the dashboard + approval
// listener binds to unless the operator widens it. Keeping it here (rather
// than inline "127.0.0.1") lets resolveDashboardBind and the loopback test
// share the one canonical default.
const defaultDashboardBind = "127.0.0.1"

// dashboardBindHost is the resolved configured host the dashboard/popup server
// bound to, set in runServe before the origin checks run. It governs the
// same-origin model: a loopback host keeps the strict popupBaseURL pin; a
// non-loopback host (in addition to the mandatory loopback endpoint) switches
// the dashboard origin check to host-relative
// (mirroring the remote listener), so a browser reaching the dashboard
// through a LAN IP / proxy hostname still authenticates. Defaults to
// loopback so tests and any pre-runServe reader see the safe value.
var dashboardBindHost = defaultDashboardBind

// resolveDashboardBind resolves the host the dashboard + human-approval
// listener binds to. Priority, highest first:
//
//  1. the --dashboard-bind serve flag (when non-empty)
//  2. the agent.dashboard_bind config.json field (when non-empty)
//  3. "127.0.0.1" — loopback only (the default)
//
// A host is trimmed of surrounding whitespace; an all-whitespace value at a
// tier is treated as unset and falls through. Returns the resolved host and
// the tier it came from, for the startup log line + bind-error message. The
// value is a HOST only; the port comes from resolveDashboardPort.
func resolveDashboardBind(flagValue string, cfg *config.Config) (string, string) {
	if v := strings.TrimSpace(flagValue); v != "" {
		return v, "flag"
	}
	if cfg != nil && cfg.Agent != nil {
		if v := strings.TrimSpace(cfg.Agent.DashboardBind); v != "" {
			return v, "config"
		}
	}
	return defaultDashboardBind, "default (loopback)"
}

// isLoopbackHost reports whether host binds only the local machine — the
// empty/default host, the literal "localhost", the IPv4/IPv6 loopback literals,
// or any IP in 127.0.0.0/8 or ::1. Any OTHER hostname (not a bare loopback IP
// and not "localhost") is treated conservatively as NON-loopback: it may
// resolve anywhere, so it takes the host-relative origin path rather than the
// strict loopback pin (and trips the network-exposed startup warning).
func isLoopbackHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" || host == defaultDashboardBind || host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// buildMux is the Unix socket's surface with what every request passes: the
// idempotency keys, the log and the audit trail.
func buildMux() http.Handler {
	return idempotencyRequests(logRequest(auditRequests(countSudoUses(dispatchHTTPProxyGateway(newV1Mux())))))
}

// newV1Mux holds the /v1 routes alone, so a test can list them.
func newV1Mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/info", handleInfo)
	mux.HandleFunc("/v1/dashboard/open", handleDashboardOpen)
	mux.HandleFunc("/v1/whoami", handleWhoami)
	mux.HandleFunc("/v1/whoami/full", handleWhoamiFull)
	mux.HandleFunc("/v1/whoami/rename", handleWhoamiRename)
	mux.HandleFunc("/v1/whoami/compact", handleWhoamiCompact)
	mux.HandleFunc("/v1/whoami/pi-drive", handleWhoamiPiDrive)
	mux.HandleFunc("/v1/whoami/interrupt", handleWhoamiInterrupt)
	mux.HandleFunc("/v1/whoami/remote-control", handleWhoamiRemoteControl)
	mux.HandleFunc("/v1/whoami/reincarnate", handleWhoamiReincarnate)
	mux.HandleFunc("/v1/whoami/morph", handleWhoamiMorph)
	mux.HandleFunc("/v1/whoami/morph/handoff", handleWhoamiMorphHandoff)
	mux.HandleFunc("/v1/whoami/clone", handleWhoamiClone)
	mux.HandleFunc("/v1/whoami/context", handleWhoamiContext)
	mux.HandleFunc("/v1/whoami/debug-export", handleWhoamiDebugExport)
	mux.HandleFunc("/v1/whoami/codex-app-server", handleWhoamiCodexAppServerStatus)
	mux.HandleFunc("/v1/whoami/seance", handleWhoamiSeance)
	mux.HandleFunc("/v1/whoami/seance/run", handleWhoamiSeanceRun)
	mux.HandleFunc("/v1/whoami/hook", handleWhoamiHook)
	mux.HandleFunc("/v1/whoami/auto-name", handleWhoamiAutoName)
	mux.HandleFunc("/v1/whoami/statusline", handleWhoamiStatusline)
	mux.HandleFunc("/v1/whoami/dir", handleWhoamiDir)
	mux.HandleFunc("/v1/whoami/dir/repair", handleWhoamiDirRepair)
	mux.HandleFunc("/v1/whoami/task", handleWhoamiTask)
	mux.HandleFunc("/v1/whoami/prs", handleWhoamiPRs)
	mux.HandleFunc("/v1/whoami/tags", handleWhoamiTags)
	mux.HandleFunc("/v1/lookup", handleLookup)
	mux.HandleFunc("GET /v1/usage", handleUsage)
	mux.HandleFunc("GET /v1/usage/summary", handleAccountUsage)
	mux.HandleFunc("GET /v1/host/status", handleHostStatus)
	mux.HandleFunc("GET /v1/steward", handleStewardRoster)
	mux.HandleFunc("GET /v1/steward/handover", handleStewardHandoverPreview)
	mux.HandleFunc("POST /v1/steward/handover", handleStewardHandover)
	mux.HandleFunc("POST /v1/steward/step-down", handleStewardStepDown)
	mux.HandleFunc("POST /v1/steward/roster/remove", handleStewardRosterRemove)
	mux.HandleFunc("GET /v1/external-stewards", handleExternalStewardsList)
	mux.HandleFunc("POST /v1/external-stewards", handleExternalStewardCreate)
	mux.HandleFunc("POST /v1/external-stewards/{name}/renew", handleExternalStewardRenew)
	mux.HandleFunc("POST /v1/external-stewards/{name}/revoke", handleExternalStewardRevoke)
	mux.HandleFunc("POST /v1/external-stewards/{name}/spawn", handleExternalStewardSpawnPin)
	mux.HandleFunc("GET /v1/dashboard/view", handleDashboardViewRead)
	mux.HandleFunc("POST /v1/dashboard/cue", handleDashboardCue)
	mux.HandleFunc("POST /v1/dashboard/capture", handleDashboardCapture)
	mux.HandleFunc("POST /v1/dashboard/fill", handleDashboardFill)
	mux.HandleFunc("GET /v1/dashboard/captures", handleDashboardCaptureList)
	mux.HandleFunc("GET /v1/dashboard/captures/{id}", handleDashboardCaptureRead)
	mux.HandleFunc("POST /v1/dashboard/marks", handleDashboardMarkCreate)
	mux.HandleFunc("GET /v1/dashboard/marks", handleDashboardMarkList)
	mux.HandleFunc("DELETE /v1/dashboard/marks", handleDashboardMarkClearAll)
	mux.HandleFunc("DELETE /v1/dashboard/marks/{id}", handleDashboardMarkClear)
	mux.HandleFunc("GET /v1/fleet", handleFleet)
	mux.HandleFunc("GET /v1/knowledge/status", handleKnowledgeStatus)
	mux.HandleFunc("GET /v1/knowledge/ls", handleKnowledgeList)
	mux.HandleFunc("GET /v1/knowledge/read", handleKnowledgeRead)
	mux.HandleFunc("GET /v1/knowledge/search", handleKnowledgeSearch)
	registerWheelRoutes(mux)
	mux.HandleFunc("GET /v1/drawing-boards", handleDrawingBoardList)
	mux.HandleFunc("POST /v1/drawing-boards", handleDrawingBoardCreate)
	mux.HandleFunc("GET /v1/drawing-boards/{id}", handleDrawingBoardRead)
	mux.HandleFunc("PATCH /v1/drawing-boards/{id}", handleDrawingBoardPatch)
	mux.HandleFunc("GET /v1/drawing-boards/{id}/snapshot", handleDrawingBoardSnapshot)
	mux.HandleFunc("POST /v1/drawing-boards/{id}/export", handleDrawingBoardExport)
	mux.HandleFunc("POST /v1/drawing-boards/{id}/session", handleDrawingBoardSessionOpen)
	mux.HandleFunc("DELETE /v1/drawing-boards/{id}/session", handleDrawingBoardSessionClose)
	mux.HandleFunc("POST /v1/resource-locks", handleAgentResourceLock)
	mux.HandleFunc("GET /v1/groups/{name}/resources", handleAgentGroupResources)
	mux.HandleFunc("DELETE /v1/groups/{name}/resources/{id}", handleAgentGroupResourceDelete)
	mux.HandleFunc("GET /v1/pages", handlePageList)
	mux.HandleFunc("POST /v1/pages", handlePageShow)
	mux.HandleFunc("DELETE /v1/pages/{name}", handlePageClose)
	mux.HandleFunc("POST /v1/pages/{name}/delete", handlePageDelete)
	mux.HandleFunc("GET /v1/pages/{name}/marks", handlePageMarks)
	mux.HandleFunc("POST /v1/pages/{name}/dom", handlePageDOM)
	mux.HandleFunc("POST /v1/pages/{name}/snapshot", handlePageSnapshot)
	mux.HandleFunc("POST /v1/pages/{name}/snapshot/watch", handlePageSnapshotWatch)
	mux.HandleFunc("POST /v1/pages/{name}/snapshot/watch/{session}/capture", handlePageSnapshotCapture)
	mux.HandleFunc("GET /v1/pages/{name}/patches", handlePagePatches)
	mux.HandleFunc("POST /v1/pages/{name}/patches", handlePagePatch)
	mux.HandleFunc("DELETE /v1/pages/{name}/patches", handlePagePatchesReset)
	mux.HandleFunc("POST /v1/pages/{name}/eval", handlePageEval)
	mux.HandleFunc("GET /v1/costs", handleAccountCosts)
	registerUsageRuleRoutes(mux)
	mux.HandleFunc("/v1/peers", handlePeers)
	registerFederationRoutes(mux)
	mux.HandleFunc("/v1/messages", handleMessages)
	mux.HandleFunc("/v1/message-files", handleMessageFiles)
	mux.HandleFunc("/v1/messages/", handleMessageByIDOrReply)
	mux.HandleFunc("/v1/inbox", handleInbox)
	mux.HandleFunc("/v1/inbox/status", handleInboxStatus)
	mux.HandleFunc("/v1/inbox/prune", handleInboxPrune)
	// Head aliases: most-specific path goes first so HandleFunc's
	// pattern table picks `/v1/agent/aliases` over `/v1/agent/`.
	mux.HandleFunc("/v1/agent/aliases", handleHeadAliases)
	mux.HandleFunc("/v1/agent/aliases/", handleHeadAliasByHandle)
	mux.HandleFunc("/v1/agent/", handleAgentByConv)
	mux.HandleFunc("/v1/groups", handleGroups)
	// M1 group-route authority/lifecycle contract. These endpoints only
	// register routes and leases; stream forwarding and platform adapters are
	// deliberately deferred to later milestones.
	mux.HandleFunc("/v1/routes", handleRoutes)
	mux.HandleFunc("POST /v1/routes/publish", handleRoutePublish)
	mux.HandleFunc("POST /v1/routes/open", handleRouteOpenCollection)
	mux.HandleFunc("GET /v1/routes/leases", handleRouteLeasesList)
	mux.HandleFunc("POST /v1/routes/leases/{lease}/endpoint", handleRouteLeaseEndpointStatus)
	mux.HandleFunc("DELETE /v1/routes/leases/{lease}", handleRouteLeaseClose)
	mux.HandleFunc("POST /v1/routes/{route}/{action}", handleRouteByID)
	mux.HandleFunc("/v1/routes/{route}", handleRouteByID)
	registerV1RouteAdapter(mux)
	// Spawn worktrees (spawn_worktree.go): the launch-directory half of
	// `tclaude agent spawn --worktree`, resolved daemon-side so a
	// sandboxed caller's own filesystem restrictions do not apply to a
	// checkout it never touches. Gated on groups.members.spawn plus, for
	// creation, the dir write-proof over the repo and the worktree's
	// parent. Distinct from the console-only POST /v1/worktrees
	// (tui_worktree.go), which stays human-only.
	mux.HandleFunc("POST "+worktreePreparePath, handleWorktreePrepare)
	mux.HandleFunc("POST "+worktreeDiscardPath, handleWorktreeDiscard)
	// Scribe summon (JOH-361): summon a pre-briefed, pre-granted scribe agent.
	// Human always passes; an agent caller needs groups.members.spawn + permissions.grant.
	mux.HandleFunc("POST /v1/scribe", handleScribeSummon)
	mux.HandleFunc("POST /v1/groups/import", handleGroupImport)
	mux.HandleFunc("POST /v1/groups/import/inspect", handleGroupImportInspect)
	mux.HandleFunc("GET /v1/groups/transfers", handleGroupTransfers)
	registerV1GroupRoutes(mux)
	registerTaskboardRoutes(mux)
	registerChatRoutes(mux)
	registerAboutRoutes(mux)
	registerManagedInstructionRoutes(mux)
	// Per-agent export (JOH-265). The agent half: `tclaude agent export
	// show` reads the brief, `… submit` uploads the artifact. Self-scoped —
	// requireExportJobAccess gates each on owning the job.
	mux.HandleFunc("GET /v1/export-jobs/{id}", handleExportShow)
	mux.HandleFunc("POST /v1/export-jobs/{id}/artifact", handleExportSubmit)
	// Group templates. The bare /v1/templates and /v1/templates/{name}
	// patterns dispatch their own methods; the two POST-specific routes
	// carry a literal segment ("from-group" / "instantiate") so the mux
	// picks them over the {name} wildcard without ambiguity.
	mux.HandleFunc("/v1/templates", handleTemplates)
	mux.HandleFunc("POST /v1/templates/from-group", handleTemplateFromGroup)
	mux.HandleFunc("POST /v1/templates/import", handleTemplateImport)
	mux.HandleFunc("POST /v1/templates/{name}/instantiate", handleTemplateInstantiate)
	mux.HandleFunc("POST /v1/templates/{name}/deploy", handleTemplateDeploy)
	mux.HandleFunc("POST /v1/templates/{name}/reinforce", handleTemplateReinforce)
	mux.HandleFunc("GET /v1/templates/{name}/export", handleTemplateExport)
	mux.HandleFunc("GET /v1/agent-bundle/export", handleAgentBundleExport)
	mux.HandleFunc("POST /v1/agent-bundle/import", handleAgentBundleImport)
	mux.HandleFunc("POST /v1/import/reveal", handleImportReveal)
	mux.HandleFunc("POST /v1/agent-bundle/summary", handleExportSummaryRequest)
	mux.HandleFunc("GET /v1/agent-bundle/summary/{id}", handleExportSummaryStatus)
	mux.HandleFunc("POST /v1/snapshots", handleSnapshotCreate)
	registerResilienceRoutes(mux)
	mux.HandleFunc("GET /v1/snapshots", handleSnapshotList)
	mux.HandleFunc("POST /v1/snapshots/prune", handleSnapshotPrune)
	mux.HandleFunc("GET /v1/snapshots/{name}", handleSnapshotShow)
	mux.HandleFunc("DELETE /v1/snapshots/{name}", handleSnapshotRemove)
	mux.HandleFunc("GET /v1/snapshots/{name}/export", handleSnapshotExport)
	mux.HandleFunc("POST /v1/snapshots/{name}/spawn", handleSnapshotSpawn)
	mux.HandleFunc("POST /v1/paf/consent", handlePAFConsent)
	mux.HandleFunc("POST /v1/paf/publish", handlePAFPublish)
	mux.HandleFunc("GET /v1/config-bundle/export", handleConfigBundleExport)
	mux.HandleFunc("POST /v1/config-bundle/import", handleConfigBundleImport)
	mux.HandleFunc("/v1/templates/{name}", handleTemplateByName)
	// Bundled starter task forces (JOH-246). Their own /v1/starters prefix
	// (not under /v1/templates/) sidesteps a ServeMux pattern conflict with the
	// /v1/templates/{name}/{export,instantiate,deploy} routes. Reads open;
	// install writes a template through the shared import path (templates.manage).
	mux.HandleFunc("GET /v1/starters", handleStarters)
	mux.HandleFunc("GET /v1/starters/{name}", handleStarterByName)
	mux.HandleFunc("POST /v1/starters/{name}/install", handleStarterInstall)
	// Spawn profiles (JOH-210). Reads open, writes gated on profiles.manage.
	// from-agent (JOH-393) is a manage-gated capture: it reads a live agent's
	// launch config into an unsaved seed. Register the literal segment before the
	// {name} wildcard so it isn't read as a profile named "from-agent".
	mux.HandleFunc("/v1/spawn-profiles", handleSpawnProfiles)
	mux.HandleFunc("/v1/spawn-profile-default", handleGlobalDefaultSpawnProfile)
	mux.HandleFunc("/v1/spawn-launch-defaults", handleSpawnLaunchDefaults)
	mux.HandleFunc("POST /v1/spawn-profiles/from-agent", handleSpawnProfileFromAgent)
	mux.HandleFunc("GET /v1/spawn-profiles/export", handleSpawnProfilesExport)
	mux.HandleFunc("POST /v1/spawn-profiles/import/inspect", handleSpawnProfilesImportInspect)
	mux.HandleFunc("POST /v1/spawn-profiles/import", handleSpawnProfilesImport)
	mux.HandleFunc("/v1/spawn-profiles/{name}", handleSpawnProfileByName)
	mux.HandleFunc("GET /v1/spawn-profiles/{name}/running-agents", handleSpawnProfileRunningAgents)
	mux.HandleFunc("POST /v1/spawn-profiles/{name}/reapply", handleSpawnProfileReapply)
	// Sandbox profiles are additive host capability policy, separate from spawn
	// profiles. Payload reads and mutations use sandbox-profiles.manage because
	// an operator can accidentally place sensitive environment data in one.
	mux.HandleFunc("/v1/sandbox-profiles", handleSandboxProfiles)
	mux.HandleFunc("/v1/harness-config-repairs", handleHarnessConfigRepairs)
	mux.HandleFunc("/v1/orphaned-dependents", handleOrphanedDependents)
	mux.HandleFunc("/v1/relaunch-policy", serveRelaunchPolicy)
	mux.HandleFunc("/v1/relaunch-sandbox/prepare", handleStandaloneRelaunchPrepare)
	mux.HandleFunc("/v1/relaunch-sandbox/settle", handleStandaloneRelaunchSettle)
	mux.HandleFunc("/v1/sandbox-profile-read-exclusions", handleSandboxCommonRuleCatalog)
	mux.HandleFunc("/v1/sandbox-profile-default", handleGlobalSandboxProfile)
	mux.HandleFunc("/v1/sandbox-impl-default", handleSandboxDefaultImplementation)
	mux.HandleFunc("GET /v1/sandbox-profiles/export", handleSandboxProfilesExport)
	mux.HandleFunc("POST /v1/sandbox-profiles/import", handleSandboxProfilesImport)
	mux.HandleFunc("POST /v1/sandbox-profiles/import/inspect", handleSandboxProfilesImportInspect)
	mux.HandleFunc("GET /v1/sandbox-profiles/{name}/enforcement", handleSandboxProfileEnforcement)
	mux.HandleFunc("POST /v1/sandbox-profile-enforcement", handleSandboxProfileDraftEnforcement)
	mux.HandleFunc("POST /v1/sandbox-profile-plan", handleSandboxProfilePlan)
	mux.HandleFunc("/v1/sandbox-profiles/{name}", handleSandboxProfileByName)
	mux.HandleFunc("POST /v1/sandbox-profile-drafts/{token}", handleSandboxProfileDraftSubmit)
	mux.HandleFunc("/v1/groups/{group}/sandbox-profile", handleGroupSandboxProfile)
	// Role library (JOH-240). Reads open, writes gated on roles.manage.
	mux.HandleFunc("/v1/saved-prompts", handleSavedPrompts)
	mux.HandleFunc("/v1/saved-prompts/{name}", handleSavedPromptByName)
	mux.HandleFunc("/v1/roles", handleRoles)
	mux.HandleFunc("/v1/roles/{name}", handleRoleByName)
	mux.HandleFunc("POST /v1/library/rename", handleLibraryRename)
	mux.HandleFunc("/v1/claude-settings/default-model", handleClaudeDefaultModel)
	mux.HandleFunc("/v1/links", handleLinksAll)
	mux.HandleFunc("/v1/can-message", handleCanMessage)
	mux.HandleFunc("/v1/permissions", handlePermissions)
	mux.HandleFunc("/v1/permissions/slugs", handlePermissionsSlugs)
	mux.HandleFunc("/v1/permissions/grant", handlePermissionsGrant)
	mux.HandleFunc("/v1/permissions/deny", handlePermissionsDeny)
	mux.HandleFunc("/v1/permissions/revoke", handlePermissionsRevoke)
	mux.HandleFunc("/v1/permissions/peer-reach", handlePermissionsPeerReach)
	mux.HandleFunc("/v1/cron", handleCron)
	mux.HandleFunc("/v1/cron/", handleCronByID)
	mux.HandleFunc("/v1/triggers", handleTriggers)
	mux.HandleFunc("/v1/triggers/", handleTriggerRead)
	// Sudo: most-specific path goes first so the trailing-slash form
	// catches /v1/sudo/{id} and the bare form catches POST/GET/DELETE
	// against the collection.
	mux.HandleFunc("/v1/sudo", handleSudo)
	mux.HandleFunc("/v1/sudo/", handleSudoByID)
	mux.HandleFunc("/v1/notify-human", handleNotifyHuman)
	registerPushSocketRoutes(mux)
	mux.HandleFunc("/v1/notify-human/attachment", handleNotifyHumanAttachment)
	mux.HandleFunc("/v1/notify-human/dismiss", handleNotifyHumanDismiss)
	mux.HandleFunc("/v1/notify-human/file-proofs", handleNotifyHumanFileProofs)
	mux.HandleFunc("/v1/clipboard", handleClipboard)
	// Operator-only status and reset surface for the AWB ready pollers
	// (`tclaude pickup`). Human-token gated; no agent path. Deliberately
	// outside /v1/awb/, which is the agent-facing credential proxy.
	mux.HandleFunc("GET /v1/pickup", handleAWBPickupList)
	mux.HandleFunc("POST /v1/pickup/{process}/reset", handleAWBPickupReset)
	// Git-remote / GitHub proxy. agentd runs git and gh on the host with its
	// own credentials so a sandboxed agent never holds them. Gated on the
	// git.*/github.* slugs (none default-granted) AND on the operator's
	// agent.git_proxy allow-list; the repository is derived from the caller's
	// own recorded launch directory, never from a request parameter. The
	// network reads are POSTs so the audit middleware records them — a
	// credentialed outbound call is exactly what an operator reviews later.
	mux.HandleFunc("GET /v1/git/remotes", handleGitProxyRemotes)
	mux.HandleFunc("POST /v1/git/ls-remote", handleGitProxyLsRemote)
	mux.HandleFunc("POST /v1/git/fetch", handleGitProxyFetch)
	mux.HandleFunc("POST /v1/git/push", handleGitProxyPush)
	mux.HandleFunc("POST /v1/github/pr/create", handleGHProxyPRCreate)
	mux.HandleFunc("POST /v1/github/pr/list", handleGHProxyPRList)
	mux.HandleFunc("POST /v1/github/pr/view", handleGHProxyPRView)
	mux.HandleFunc("POST /v1/github/pr/checks", handleGHProxyPRChecks)
	mux.HandleFunc("POST /v1/github/pr/comments", handleGHProxyPRComments)
	mux.HandleFunc("POST /v1/github/run/list", handleGHProxyRunList)
	mux.HandleFunc("POST /v1/github/run/log-failed", handleGHProxyRunLogFailed)
	mux.HandleFunc("POST /v1/github/run/artifacts", handleGHProxyRunArtifacts)
	mux.HandleFunc("POST /v1/github/run/download", handleGHProxyRunDownload)
	mux.HandleFunc("POST /v1/github/pr/comment", handleGHProxyPRComment)
	mux.HandleFunc("POST /v1/github/pr/edit", handleGHProxyPREdit)
	mux.HandleFunc("POST /v1/github/pr/ready", handleGHProxyPRReady)
	mux.HandleFunc("POST /v1/github/pr/merge", handleGHProxyPRMerge)
	mux.HandleFunc("POST /v1/github/issue/list", handleGHProxyIssueList)
	mux.HandleFunc("POST /v1/github/issue/view", handleGHProxyIssueView)
	mux.HandleFunc("POST /v1/github/issue/comment", handleGHProxyIssueComment)
	// GitLab proxy: the same contract against a GitLab instance the operator
	// configured (agent.git_proxy.gitlab_hosts, or gitlab.com). Merge
	// requests, issues, pipelines and jobs; every read is a POST for the same
	// audit reason as above.
	mux.HandleFunc("POST /v1/gitlab/mr/create", handleGLProxyMRCreate)
	mux.HandleFunc("POST /v1/gitlab/mr/list", handleGLProxyMRList)
	mux.HandleFunc("POST /v1/gitlab/mr/view", handleGLProxyMRView)
	mux.HandleFunc("POST /v1/gitlab/mr/checks", handleGLProxyMRChecks)
	mux.HandleFunc("POST /v1/gitlab/mr/comments", handleGLProxyMRComments)
	mux.HandleFunc("POST /v1/gitlab/mr/comment", handleGLProxyMRComment)
	mux.HandleFunc("POST /v1/gitlab/mr/edit", handleGLProxyMREdit)
	mux.HandleFunc("POST /v1/gitlab/mr/ready", handleGLProxyMRReady)
	mux.HandleFunc("POST /v1/gitlab/mr/merge", handleGLProxyMRMerge)
	mux.HandleFunc("POST /v1/gitlab/issue/list", handleGLProxyIssueList)
	mux.HandleFunc("POST /v1/gitlab/issue/view", handleGLProxyIssueView)
	mux.HandleFunc("POST /v1/gitlab/issue/comment", handleGLProxyIssueComment)
	mux.HandleFunc("POST /v1/gitlab/pipeline/list", handleGLProxyPipelineList)
	mux.HandleFunc("POST /v1/gitlab/job/log-failed", handleGLProxyJobLogFailed)
	mux.HandleFunc("POST /v1/gitlab/job/artifacts", handleGLProxyJobArtifacts)
	mux.HandleFunc("POST /v1/gitlab/job/download", handleGLProxyJobDownload)
	mux.HandleFunc("POST /v1/http/request", handleHTTPProxyRequest)
	mux.HandleFunc("/v1/http/proxy/{name}/{path...}", handleHTTPProxyGateway)
	mux.HandleFunc("GET /v1/http/environment", handleHTTPProxyEnvironment)
	mux.HandleFunc("POST /v1/models/bind", handleModelProxyBind)
	mux.HandleFunc("POST /v1/models/claude-subscription", handleClaudeSubscriptionToken)
	mux.HandleFunc("DELETE /v1/models/bind", handleModelProxyRevoke)
	mux.HandleFunc("/v1/models/request/{path...}", handleModelProxyRequest)
	mux.HandleFunc("GET /v1/models/leases", handleModelProxyLeases)
	mux.HandleFunc("POST /v1/models/leases", handleModelProxyLeases)
	mux.HandleFunc("GET /v1/models/usage", handleModelProxyUsage)
	mux.HandleFunc("GET /v1/models/shares", handleModelSharesGiven)
	mux.HandleFunc("GET /v1/models/shares/received", handleModelSharesReceived)
	mux.HandleFunc("GET /v1/models/control", handleModelProxyControl)
	mux.HandleFunc("POST /v1/models/control", handleModelProxyControl)
	mux.HandleFunc("POST /v1/linear/whoami", handleLinearProxyWhoami)
	mux.HandleFunc("POST /v1/linear/issue/view", handleLinearProxyIssueView)
	mux.HandleFunc("POST /v1/linear/issue/list", handleLinearProxyIssueList)
	mux.HandleFunc("POST /v1/linear/issue/search", handleLinearProxyIssueSearch)
	mux.HandleFunc("POST /v1/linear/issue/comments", handleLinearProxyIssueComments)
	mux.HandleFunc("POST /v1/linear/issue/comment", handleLinearProxyIssueComment)
	mux.HandleFunc("POST /v1/linear/issue/create", handleLinearProxyIssueCreate)
	mux.HandleFunc("POST /v1/linear/issue/update", handleLinearProxyIssueUpdate)
	mux.HandleFunc("POST /v1/linear/issue/link", handleLinearProxyIssueLink)
	// AWB proxy. agentd calls the operator's Agent Work Board server with the
	// operator's account so a sandboxed agent never holds its password. Gated
	// on the proxy.awb.* slugs (neither default-granted) AND on the operator's
	// agent.awb_proxy policy; the workspace the request may act in comes from the
	// allow-list and the caller's grant scope, never from a bare request
	// parameter that has not been through both.
	mux.HandleFunc("POST /v1/awb/whoami", handleAWBProxyWhoami)
	mux.HandleFunc("POST /v1/awb/issue/show", handleAWBProxyIssueShow)
	mux.HandleFunc("POST /v1/awb/issue/list", handleAWBProxyIssueList)
	mux.HandleFunc("POST /v1/awb/issue/ready", handleAWBProxyIssueReady)
	mux.HandleFunc("POST /v1/awb/issue/blocked", handleAWBProxyIssueBlocked)
	mux.HandleFunc("POST /v1/awb/issue/search", handleAWBProxyIssueSearch)
	mux.HandleFunc("POST /v1/awb/issue/create", handleAWBProxyIssueCreate)
	mux.HandleFunc("POST /v1/awb/issue/update", handleAWBProxyIssueUpdate)
	mux.HandleFunc("POST /v1/awb/issue/claim", handleAWBProxyIssueClaim)
	mux.HandleFunc("POST /v1/awb/issue/release", handleAWBProxyIssueRelease)
	mux.HandleFunc("POST /v1/awb/issue/close", handleAWBProxyIssueClose)
	mux.HandleFunc("POST /v1/awb/issue/make-ready", handleAWBProxyIssueMakeReady)
	mux.HandleFunc("POST /v1/awb/issue/reopen", handleAWBProxyIssueReopen)
	mux.HandleFunc("POST /v1/awb/issue/delete", handleAWBProxyIssueDelete)
	mux.HandleFunc("POST /v1/awb/label/add", handleAWBProxyLabelAdd)
	mux.HandleFunc("POST /v1/awb/label/rm", handleAWBProxyLabelRemove)
	mux.HandleFunc("POST /v1/awb/dep/add", handleAWBProxyDepAdd)
	mux.HandleFunc("POST /v1/awb/dep/rm", handleAWBProxyDepRemove)
	mux.HandleFunc("POST /v1/awb/dep/tree", handleAWBProxyDepTree)
	mux.HandleFunc("POST /v1/awb/comment/add", handleAWBProxyCommentAdd)
	mux.HandleFunc("POST /v1/awb/comment/list", handleAWBProxyCommentList)
	mux.HandleFunc("POST /v1/awb/activity/list", handleAWBProxyActivityList)
	mux.HandleFunc("POST /v1/awb/attach/add", handleAWBProxyAttachAdd)
	mux.HandleFunc("POST /v1/awb/attach/list", handleAWBProxyAttachList)
	mux.HandleFunc("POST /v1/awb/attach/show", handleAWBProxyAttachShow)
	mux.HandleFunc("POST /v1/awb/attach/get", handleAWBProxyAttachGet)
	mux.HandleFunc("POST /v1/awb/attach/delete", handleAWBProxyAttachDelete)
	mux.HandleFunc("GET /v1/process/templates", handleProcessTemplates)
	mux.HandleFunc("GET /v1/process/template-heads", handleProcessTemplateHeads)
	mux.HandleFunc("POST /v1/process/templates", handleProcessTemplateCreate)
	mux.HandleFunc("GET /v1/process/templates/{id}", handleProcessTemplate)
	mux.HandleFunc("POST /v1/process/templates/{id}", handleProcessTemplate)
	mux.HandleFunc("DELETE /v1/process/templates/{id}", handleProcessTemplate)
	mux.HandleFunc("POST /v1/process/templates/{id}/listing", handleProcessTemplateListing)
	mux.HandleFunc("POST /v1/process/groups/{group}/processes", handleProcessGroupPin)
	// Built-in ways of working: read from the binary, copied into a group on use.
	mux.HandleFunc("GET /v1/process/builtins", handleProcessBuiltins)
	mux.HandleFunc("GET /v1/process/builtins/{id}", handleProcessBuiltin)
	mux.HandleFunc("POST /v1/process/builtins/{id}/use", handleProcessBuiltinUse)
	mux.HandleFunc("DELETE /v1/process/groups/{group}/processes/{templateId}", handleProcessGroupUnpin)
	mux.HandleFunc("POST /v1/process/validate", handleProcessValidate)
	mux.HandleFunc("POST /v1/process/resolve-preview", handleProcessResolvePreview)
	// Workflow sharing (.pwf): export a template with its references; preview
	// or apply an import. Neither starts a run.
	mux.HandleFunc("GET /v1/process/templates/{id}/export", handleProcessTemplateExport)
	mux.HandleFunc("POST /v1/process/import", handleProcessImport)
	// Runtime mutations stay behind the same hot-reloaded feature flag, but are
	// daemon-owned and SQLite-backed rather than part of filesystem authoring.
	mux.HandleFunc("GET /v1/process/runs", handleProcessRuns)
	mux.HandleFunc("POST /v1/process/runs", handleProcessRuns)
	mux.HandleFunc("GET /v1/process/runs/{id}", handleProcessRun)
	mux.HandleFunc("GET /v1/process/runs/{id}/events", handleProcessRunEvents)
	mux.HandleFunc("POST /v1/process/runs/{id}/resume", handleProcessRunResume)
	mux.HandleFunc("POST /v1/process/runs/{id}/pause", handleProcessRunPause)
	mux.HandleFunc("POST /v1/process/runs/{id}/reissue", handleProcessRunReissue)
	mux.HandleFunc("POST /v1/process/runs/{id}/record-outcome", handleProcessRunRecordOutcome)
	mux.HandleFunc("POST /v1/process/runs/{id}/decide", handleProcessRunDecide)
	mux.HandleFunc("POST /v1/process/runs/{id}/resolve-blocked", handleProcessRunResolveBlocked)
	mux.HandleFunc("POST /v1/process/runs/{id}/skip-wait", handleProcessRunSkipWait)
	mux.HandleFunc("POST /v1/process/runs/{id}/check-now", handleProcessRunCheckNow)
	mux.HandleFunc("POST /v1/process/runs/{id}/cancel", handleProcessRunCancel)
	mux.HandleFunc("POST /v1/process/runs/{id}/block", handleProcessRunMarkBlocked)
	mux.HandleFunc("POST /v1/process/runs/{id}/send-back", handleProcessRunSendBack)
	mux.HandleFunc("POST /v1/process/runs/{id}/amendments", handleProcessRunAmend)
	mux.HandleFunc("GET /v1/process/runs/{id}/amendments", handleProcessRunAmendments)
	mux.HandleFunc("GET /v1/process/runs/{id}/template", handleProcessRunTemplate)
	mux.HandleFunc("POST /v1/process/runs/{id}/amendments/{amendment}/save-back", handleProcessRunAmendmentSaveBack)
	mux.HandleFunc("GET /v1/process/runs/{id}/amendments/{amendment}", handleProcessRunAmendmentTemplate)
	mux.HandleFunc("POST /v1/process/runs/{id}/concerns", handleProcessRunConcernRaise)
	mux.HandleFunc("POST /v1/process/runs/{id}/concerns/{concern}/answer", handleProcessRunConcernAnswer)
	mux.HandleFunc("POST /v1/process/runs/{id}/overseer", handleProcessRunOverseer)
	mux.HandleFunc("POST /v1/process/runs/{id}/nodes/{node}/assign", handleProcessRunAssign)
	mux.HandleFunc("POST /v1/process/report", handleProcessReport)
	mux.HandleFunc("POST /v1/process/runs/{id}/rescope", handleProcessRunRescope)
	mux.HandleFunc("GET /v1/process/context", handleProcessContext)
	return mux
}

func logRequest(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRec{ResponseWriter: w, code: 200}
		h.ServeHTTP(rec, r)
		p := peerFromContext(r.Context())
		slog.DebugContext(r.Context(), "http",
			"method", r.Method,
			"path", safeHTTPLogPath(r.URL.Path),
			"status", rec.code,
			"peer_pid", p.PID,
			"peer_conv", p.ConvID,
			"dur_ms", time.Since(start).Milliseconds())
	})
}

func safeHTTPLogPath(path string) string {
	projected, _ := projectSafeHTTPLogPath(path)
	return projected
}

func projectSafeHTTPLogPath(path string) (string, bool) {
	if strings.HasPrefix(path, "/v1/http/proxy/") {
		return "/v1/http/proxy/", true
	}
	return path, false
}

type statusRec struct {
	http.ResponseWriter
	code         int
	capture      *bytes.Buffer
	captureLimit int
	captureTrunc bool
}

// Unwrap lets http.ResponseController flush streaming responses through auditing.
func (r *statusRec) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRec) WriteHeader(c int) {
	r.code = c
	r.ResponseWriter.WriteHeader(c)
}

// Write forwards the response unchanged while optionally retaining a bounded
// copy for an audit caller. Most statusRec users only need the status code, so
// capture is opt-in; the spawn audit path uses it to preserve both successful
// JSON responses and useful error bodies without buffering arbitrary streams.
func (r *statusRec) Write(p []byte) (int, error) {
	if r.capture != nil {
		limit := r.captureLimit
		if limit <= 0 {
			limit = len(p)
		}
		remaining := limit - r.capture.Len()
		if remaining > 0 {
			if remaining < len(p) {
				_, _ = r.capture.Write(p[:remaining])
				r.captureTrunc = true
			} else {
				_, _ = r.capture.Write(p)
			}
		}
		if r.capture.Len() >= limit && len(p) > remaining {
			r.captureTrunc = true
		}
	}
	return r.ResponseWriter.Write(p)
}

// Hijack forwards to the wrapped ResponseWriter's http.Hijacker, which Go
// does NOT promote automatically: statusRec embeds the http.ResponseWriter
// *interface*, and method promotion through an embedded interface only
// forwards methods declared on that interface (Header/Write/WriteHeader) —
// never extra methods the concrete value underneath happens to implement.
// Without this, gorilla/websocket's Upgrade (which type-asserts for
// http.Hijacker) fails on every request routed through logRequest /
// auditRequests, breaking the dashboard's in-browser terminal WebSocket.
func (r *statusRec) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("statusRec: underlying ResponseWriter does not implement http.Hijacker")
	}
	return h.Hijack()
}

// warnTmuxMissing says loudly when tmux is not on agentd's PATH. Every
// agent lives in tclaude's tmux server, so without it no agent can be
// started or reached and all of them show offline; a daemon started with a
// bare environment (an app launcher installed from one) used to show that
// with no word of why.
func warnTmuxMissing(out io.Writer, lookPath func(string) (string, error)) {
	if _, err := lookPath("tmux"); err == nil {
		return
	}
	path := os.Getenv("PATH")
	slog.Error("agentd: tmux is not on PATH; agents cannot be started or reached, and all show offline", "PATH", path)
	fmt.Fprintf(out, "WARNING: tmux is not on agentd's PATH (%s): agents cannot be started or reached, and all show offline.\n", path)
}
