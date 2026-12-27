// Package hubcmd supplies both `tclaude hub` and the standalone tclaude-hub CLI.
package hubcmd

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/cli"
	"github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/common/buildversion"
	"github.com/tofutools/tclaude/pkg/federation/hub"
	"github.com/tofutools/tclaude/pkg/federation/hubupdate"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

const long = `tclaude-hub relays messages between federated tclaude agentd instances.

Every agentd dials out to the hub, so no instance needs an inbound listener.
The hub admits instances (allow-list or single-use invites), scopes who can
see whom with spaces, rate-limits, and routes signed envelopes. It stores no
messages and cannot forge or alter them; each agentd enforces its own
permissions.

Admin commands edit the hub database directly; a running hub picks the
changes up within its policy refresh interval (default 15s).`

// Cmd returns the hub subtree for the main tclaude binary.
func Cmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "hub",
		Short:       "Federation hub for tclaude agentd instances",
		Long:        long,
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{
			serveCmd(), adminCmd(), identityCmd(), admitCmd(), revokeCmd(), spacesCmd(), inviteCmd(), lsCmd(), invitesCmd(),
		},
	}.ToCobra()
}

// RootCmd mounts the same commands directly under the standalone binary.
func RootCmd() *cobra.Command {
	cmd := Cmd()
	cmd.Use = "tclaude-hub"
	cli.ConfigureRoot(cmd)
	return cmd
}

// DefaultDBPath honors explicit configuration and existing legacy state before
// using the running user's sandbox-protected private data directory.
func DefaultDBPath() string {
	path, _ := defaultDBPath()
	return path
}

func defaultDBPath() (string, bool) {
	if d := os.Getenv("TCLAUDE_HUB_DIR"); d != "" {
		return filepath.Join(d, "hub.sqlite"), false
	}
	// First, as it keeps a test out of the legacy folder too.
	data := common.TclaudeDataDir()
	home, _ := os.UserHomeDir()
	legacy := filepath.Join(home, ".tclaude-hub")
	if info, err := os.Stat(legacy); err == nil && info.IsDir() {
		return filepath.Join(legacy, "hub.sqlite"), true
	}
	return filepath.Join(data, "hub", "hub.sqlite"), false
}

// DBParam exposes the shared database flag to Boa when embedded in command parameters.
type DBParam struct {
	DB string `long:"db" optional:"true" help:"Hub database path (default $TCLAUDE_HUB_DIR/hub.sqlite or ~/.tclaude/data/hub/hub.sqlite; existing ~/.tclaude-hub is retained)"`
}

func (p DBParam) open() (*hub.Store, error) {
	path := p.DB
	if path == "" {
		var legacy bool
		path, legacy = defaultDBPath()
		if legacy {
			home, _ := os.UserHomeDir()
			fmt.Fprintf(os.Stderr, "Hub state remains at %q; move it to %q while stopped for sandbox protection (no automatic migration).\n", filepath.Dir(path), filepath.Join(home, ".tclaude", "data", "hub"))
		}
	}
	return hub.OpenStore(path)
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "Error: %v\n", err)
	os.Exit(1)
}

type serveParams struct {
	ClaimOutputParams
	Supervised      bool   `long:"supervised" help:"Run a health-checking update guardian under systemd/launchd"`
	SupervisorLabel string `long:"supervisor-label" optional:"true" help:"launchd label for supervised mode"`
	GuardianWorker  bool   `long:"guardian-worker" hidden:"true"`
	DBParam
	AcceptRemoteScripts    bool          `long:"accept-remote-scripts" help:"Allow explicitly granted hub.exec administrators to run scripts as the hub service user (full host code execution)"`
	Listen                 string        `long:"listen" default:"127.0.0.1:8470" help:"Listen address"`
	TLSCert                string        `long:"tls-cert" optional:"true" help:"TLS certificate (PEM). Without it the hub serves plain HTTP, which clients only accept on loopback; front it with a TLS proxy otherwise"`
	TLSKey                 string        `long:"tls-key" optional:"true" help:"TLS private key (PEM)"`
	Open                   bool          `long:"open" help:"Admit any instance that proves key possession (development only)"`
	MaxConnections         int           `long:"max-connections" default:"1024" help:"Maximum concurrent instance connections"`
	ConnectionIdle         time.Duration `long:"connection-idle" default:"90s" help:"Instance control connection idle timeout"`
	StreamWait             time.Duration `long:"stream-wait" default:"30s" help:"How long a stream waits for its peer"`
	HelloTimeout           time.Duration `long:"hello-timeout" default:"10s" help:"Authentication handshake timeout"`
	FramesPerMinute        int           `long:"frames-per-minute" default:"600" help:"Per-instance send rate limit (frames)"`
	BytesPerMinute         int           `long:"bytes-per-minute" default:"104857600" help:"Per-instance send rate limit (bytes)"`
	IdentityRotationWindow time.Duration `long:"identity-rotation-window" default:"10m" help:"Detection window before signed key succession is admitted"`
	PolicyRefresh          time.Duration `long:"policy-refresh" default:"15s" help:"How often admin edits are re-read"`
	MaxStreams             int           `long:"max-streams" default:"128" help:"Per-instance limit on concurrent relayed route streams"`
	StreamBytes            int           `long:"stream-bytes-per-second" default:"10485760" help:"Per-instance relayed stream bandwidth (bytes/second)"`
	StreamIdle             time.Duration `long:"stream-idle" default:"90s" help:"How long a relayed route stream may sit idle, or blocked on a receiver that is not reading, before it is closed"`
}

func serveCmd() *cobra.Command {
	return serveDefinition().ToCobra()
}

func serveDefinition() boa.CmdT[serveParams] {
	return boa.CmdT[serveParams]{
		Use:         "serve",
		Short:       "Run the hub",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *serveParams, cmd *cobra.Command, _ []string) {
			if err := validateClaimOutput(p.PrintClaimToken); err != nil {
				fail(err)
			}
			if (p.TLSCert == "") != (p.TLSKey == "") {
				fail(fmt.Errorf("--tls-cert and --tls-key go together"))
			}
			if p.Supervised && !p.GuardianWorker {
				if err := serveSupervised(p); err != nil {
					fail(err)
				}
				return
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			var backend hub.UpdateBackend
			var onListen func(string) error
			var worker hubupdate.Client
			if p.GuardianWorker {
				config, err := hubupdate.ReadWorkerConfig()
				if err != nil {
					fail(err)
				}
				stop()
				ctx, stop, err = workerContext()
				if err != nil {
					fail(err)
				}
				defer stop()
				worker = hubupdate.Client(config)
				backend = worker
			}
			st, err := p.open()
			if err != nil {
				fail(err)
			}
			defer func() { _ = st.Close() }()
			token, err := st.PrepareAdminClaim(false, time.Now())
			if err != nil {
				fail(err)
			}
			if token != "" {
				printClaimOutput(os.Stderr, token, st.ClaimPath(), p.PrintClaimToken)
			}
			flags := []string{}
			flagKeys := map[string]string{"identity-rotation-window": "identity_rotation_window_seconds", "frames-per-minute": "frames_per_minute", "bytes-per-minute": "bytes_per_minute", "max-connections": "max_connections", "max-streams": "max_streams", "stream-bytes-per-second": "stream_bytes_per_second", "stream-wait": "stream_wait_seconds", "stream-idle": "stream_idle_seconds", "connection-idle": "connection_idle_seconds", "hello-timeout": "hello_timeout_seconds", "policy-refresh": "policy_refresh_seconds"}
			for flag, key := range flagKeys {
				if cmd.Flags().Changed(flag) {
					flags = append(flags, key)
				}
			}
			var scriptSwitch *bool
			if cmd.Flags().Changed("accept-remote-scripts") {
				scriptSwitch = &p.AcceptRemoteScripts
			}
			if p.GuardianWorker {
				id, err := st.HubID()
				if err != nil {
					fail(err)
				}
				onListen = func(address string) error {
					return worker.Ready(ctx, hubupdate.Ready{HubID: id, Version: buildversion.AppVersion(), Address: address})
				}
			}
			h, err := hub.New(st, hub.Config{
				UpdateBackend: backend, OnListen: onListen,
				AcceptRemoteScripts: scriptSwitch,
				Open:                p.Open, MaxConnections: p.MaxConnections, ConnectionIdle: p.ConnectionIdle, StreamWait: p.StreamWait, HelloTimeout: p.HelloTimeout, FlagSettings: flags, FramesPerMinute: p.FramesPerMinute, BytesPerMinute: p.BytesPerMinute,
				PolicyRefresh: p.PolicyRefresh, IdentityRotationWindow: p.IdentityRotationWindow, Version: buildversion.AppVersion(),
				MaxStreams: p.MaxStreams, StreamBytesPerSecond: p.StreamBytes, StreamIdle: p.StreamIdle,
			})
			if err != nil {
				fail(err)
			}
			scheme := "ws"
			if p.TLSCert != "" {
				scheme = "wss"
			}
			fmt.Fprintf(os.Stderr, "tclaude-hub %s listening on %s://%s (open=%v)\n", h.ID(), scheme, p.Listen, p.Open)
			srv := &http.Server{Addr: p.Listen, ReadHeaderTimeout: 10 * time.Second}
			if err := hub.ListenAndServe(ctx, srv, h, p.TLSCert, p.TLSKey); err != nil {
				fail(err)
			}
		},
	}
}

type admitParams struct {
	DBParam
	Instance string   `pos:"true" help:"Instance id (inst_…) as printed by 'tclaude federation identity'"`
	Space    []string `long:"space" optional:"true" help:"Space(s) to admit into (default: default)"`
}

func admitCmd() *cobra.Command {
	return boa.CmdT[admitParams]{
		Use:         "admit",
		Short:       "Admit an instance into one or more spaces",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *admitParams, _ *cobra.Command, _ []string) {
			st, err := p.open()
			if err != nil {
				fail(err)
			}
			defer func() { _ = st.Close() }()
			if err := st.Admit(p.Instance, p.Space...); err != nil {
				fail(err)
			}
			fmt.Println("admitted", p.Instance)
		},
	}.ToCobra()
}

type instanceParams struct {
	DBParam
	Instance string `pos:"true" help:"Instance id (inst_…)"`
}

func revokeCmd() *cobra.Command {
	return boa.CmdT[instanceParams]{
		Use:         "revoke",
		Short:       "Revoke an instance (drops its live connection at the next policy refresh)",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *instanceParams, _ *cobra.Command, _ []string) {
			st, err := p.open()
			if err != nil {
				fail(err)
			}
			defer func() { _ = st.Close() }()
			if err := st.Revoke(p.Instance); err != nil {
				fail(err)
			}
			fmt.Println("revoked", p.Instance)
		},
	}.ToCobra()
}

type spacesParams struct {
	DBParam
	Instance string `pos:"true" help:"Instance id (inst_…)"`
	Spaces   string `pos:"true" help:"Comma-separated spaces that replace the current set"`
}

func spacesCmd() *cobra.Command {
	return boa.CmdT[spacesParams]{
		Use:         "spaces",
		Short:       "Replace an instance's spaces",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *spacesParams, _ *cobra.Command, _ []string) {
			st, err := p.open()
			if err != nil {
				fail(err)
			}
			defer func() { _ = st.Close() }()
			var sp []string
			for _, s := range strings.Split(p.Spaces, ",") {
				if s = strings.TrimSpace(s); s != "" {
					sp = append(sp, s)
				}
			}
			if err := st.SetSpaces(p.Instance, sp); err != nil {
				fail(err)
			}
			fmt.Println("spaces set", p.Instance, sp)
		},
	}.ToCobra()
}

type inviteParams struct {
	DBParam
	Space  string        `long:"space" default:"default" help:"Space the invitee joins"`
	TTL    time.Duration `long:"ttl" default:"24h" help:"Invite validity"`
	URL    string        `long:"url" optional:"true" help:"Hub address nodes dial (wss://host[:port]); prints a join code bundling it with the invite instead of the bare invite"`
	CAFile string        `long:"ca-file" optional:"true" help:"With --url: PEM certificate(s) nodes should trust for the hub (for a private or self-signed certificate, e.g. the --tls-cert file)"`
}

func inviteCmd() *cobra.Command {
	return boa.CmdT[inviteParams]{
		Use:   "invite",
		Short: "Mint a single-use invite token, or a join code with --url",
		Long: `Mint a single-use invite token and print it once.

With --url, print a join code instead: one string holding the hub address, the
invite and (with --ca-file) the certificate to trust for the hub. A node joins
by pasting it in its dashboard (⚙ Fleet → Setup guide) or with
"tclaude federation join". Like the invite, it is a secret: deliver it
privately.`,
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *inviteParams, _ *cobra.Command, _ []string) {
			if err := runInvite(p, os.Stdout, os.Stderr); err != nil {
				fail(err)
			}
		},
	}.ToCobra()
}

// runInvite mints the invite and prints it, or the join code holding it.
// The address and CA are checked before the invite exists, so a typo never
// leaves an unused invite behind.
func runInvite(p *inviteParams, stdout, stderr io.Writer) error {
	if p.CAFile != "" && p.URL == "" {
		return fmt.Errorf("--ca-file goes into a join code: also pass --url")
	}
	var ca string
	if p.CAFile != "" {
		raw, err := os.ReadFile(p.CAFile)
		if err != nil {
			return err
		}
		ca = string(raw)
	}
	if p.URL != "" {
		if _, err := proto.EncodeJoinCode(proto.JoinCode{Hub: p.URL, CA: ca}); err != nil {
			return err
		}
	}
	st, err := p.open()
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	tok, err := st.CreateInvite(p.Space, p.TTL)
	if err != nil {
		return err
	}
	if p.URL == "" {
		_, _ = fmt.Fprintln(stdout, tok)
		return nil
	}
	space := p.Space
	if space == "" {
		space = hub.DefaultSpace
	}
	code, err := proto.EncodeJoinCode(proto.JoinCode{Hub: p.URL, Invite: tok, Space: space, Expires: time.Now().Add(p.TTL).UTC().Truncate(time.Second), CA: ca})
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stderr, "Join code for space %s, single use, expires in %s. Paste it in the node's dashboard (⚙ Fleet → Setup guide) or run: tclaude federation join --code-stdin\n", space, p.TTL)
	_, _ = fmt.Fprintln(stdout, code)
	return nil
}

func lsCmd() *cobra.Command {
	return boa.CmdT[DBParam]{
		Use:         "ls",
		Short:       "List known instances",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *DBParam, _ *cobra.Command, _ []string) {
			st, err := p.open()
			if err != nil {
				fail(err)
			}
			defer func() { _ = st.Close() }()
			all, err := st.List()
			if err != nil {
				fail(err)
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "INSTANCE\tNAME\tSPACES\tSTATE\tLAST SEEN\tVERSION")
			for _, in := range all {
				state := "admitted"
				if in.Revoked {
					state = "revoked"
				}
				seen := "-"
				if !in.LastSeen.IsZero() {
					seen = in.LastSeen.Local().Format(time.DateTime)
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", in.ID, in.Name, strings.Join(in.Spaces, ","), state, seen, in.Version)
			}
			_ = tw.Flush()
		},
	}.ToCobra()
}

func invitesCmd() *cobra.Command {
	return boa.CmdT[DBParam]{
		Use:         "invites",
		Short:       "List invites (hashes only)",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *DBParam, _ *cobra.Command, _ []string) {
			st, err := p.open()
			if err != nil {
				fail(err)
			}
			defer func() { _ = st.Close() }()
			all, err := st.ListInvites()
			if err != nil {
				fail(err)
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "HASH\tSPACE\tEXPIRES\tUSED BY")
			for _, in := range all {
				_, _ = fmt.Fprintf(tw, "%s…\t%s\t%s\t%s\n", in.Hash[:12], in.Space, in.ExpiresAt.Local().Format(time.DateTime), in.UsedBy)
			}
			_ = tw.Flush()
		},
	}.ToCobra()
}
