// Package federationcmd is the operator CLI for federation:
// `tclaude federation …`. Every verb talks to the local agentd's
// human-only /v1/federation/* API; agents send remote mail with the
// ordinary `tclaude agent message member@peer`.
package federationcmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

const long = `Link this tclaude instance to others through a tclaude-hub.

Flow:
  1. tclaude federation identity            show this instance's id; give it to the hub admin
                                             (or get an invite token from them)
  2. tclaude federation connect <hub-url>   [--invite <token>]
  3. tclaude federation peers               see visible instances
     tclaude federation trust <instance> --label bob
  4. tclaude federation grant bob message.direct --scope group=<group>
                                             let bob see / mail a local group
  5. tclaude federation remote              see what peers share with you
     tclaude agent permissions grant <agent> message.direct --scope peer=bob/<group>
                                             let that agent address bob's group
  6. agents: tclaude agent message <member>@bob "..." (needs the
     message.direct slug scoped with peer=bob[/group]); replies need nothing extra.

  7. agents: tclaude federation spawn-request <group>@bob --brief "..."
     (needs the groups.members.spawn scoped with peer=bob/group, or agent.spawn scoped with peer=bob; bob's operator approves or denies)

Federation commands are for the operator, except that agents holding the permission may call nodes (node.read), spawn-request,
sessions (sessions.read), attach (sessions.watch or sessions.attach), share-agent (agent.share), move-agent (agent.move) and job runs (jobs.run).
Remote action permissions need the matching peer= scope; audit is an unscoped local read permission.`

// Cmd returns `tclaude federation`.
func Cmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "federation",
		Short:       "Link this instance with other tclaude instances through a hub",
		Long:        long,
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{
			proposalsCmd(), boardsCmd(), hubCmd(), accessCmd(), actionCmd(), linksCmd(), statusCmd(), nodeRunCmd(), nodeScriptSettingsCmd(), identityCmd(), connectCmd(), joinCmd(), disconnectCmd(), auditCmd(),
			jobsCmd(), reposCmd(), modelsCmd(), peersCmd(), trustCmd(), untrustCmd(), agentViewsCmd(), humanChatCmd(), nodeProfilesCmd(), enrollTokenCmd(), enrollCmd(), becomeNodeCmd(), enrollmentsCmd(),
			grantCmd(), extendCmd(), revokeCmd(), grantsCmd(), sharesCmd(), remoteCmd(), peerViewCmd(), nodesCmd(), nodeLabelsCmd(), sessionsCmd(), fileCmd(), humanInboxCmd(), attachCmd(), viewersCmd(), kickCmd(),
			sendCmd(), outboxCmd(), notifyCmd(), inboxCmd(), awayCmd(), returnCmd(), answerCmd(),
			spawnRequestCmd(), requestsCmd(), offerConfigCmd(), offersCmd(), shareAgentCmd(), moveAgentCmd(), movesCmd(), teleportControlCmd(),
		},
	}.ToCobra()
}

// --- wire types (mirror agentd federation_api.go) ---

type status struct {
	Enabled     bool   `json:"enabled"`
	InstanceID  string `json:"instance_id"`
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	HubURL      string `json:"hub_url"`
	Hub         *struct {
		State     string    `json:"state"`
		HubID     string    `json:"hub_id"`
		Spaces    []string  `json:"spaces"`
		LastError string    `json:"last_error"`
		Since     time.Time `json:"since"`
	} `json:"hub"`
	Peers      []statusPeer   `json:"peers"`
	PeerGrants []peerGrant    `json:"peer_grants"`
	Outbox     map[string]int `json:"outbox"`
	Remote     []struct {
		Peer       string    `json:"peer"`
		Label      string    `json:"label"`
		Online     bool      `json:"online"`
		ReceivedAt time.Time `json:"catalog_received_at"`
		Groups     []struct {
			SpawnProfiles []proto.CatalogSpawnProfile `json:"spawn_profiles,omitempty"`
			Name          string                      `json:"name"`
			Description   string                      `json:"description"`
			Caps          []string                    `json:"caps"`
			Members       []struct {
				Agent    string `json:"agent"`
				Name     string `json:"name"`
				Role     string `json:"role"`
				Presence string `json:"presence"`
			} `json:"members"`
			Routes []struct {
				Publisher string `json:"publisher"`
				Name      string `json:"name"`
			} `json:"routes"`
		} `json:"groups"`
	} `json:"remote"`
}

type statusPeer struct {
	Level       string    `json:"level"`
	InstanceID  string    `json:"instance_id"`
	Fingerprint string    `json:"fingerprint"`
	Label       string    `json:"label"`
	Name        string    `json:"name"`
	Trusted     bool      `json:"trusted"`
	Online      bool      `json:"online"`
	LastSeen    time.Time `json:"last_seen"`
	Version     string    `json:"version"`

	Self bool `json:"self,omitempty"`
}

func (st *status) displayPeers() []statusPeer {
	self := statusPeer{InstanceID: st.InstanceID, Fingerprint: st.Fingerprint, Name: st.Name, Label: "this node", Level: "self", Online: true, Self: true}
	return append([]statusPeer{self}, st.Peers...)
}

func fail(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "Error: %v\n", err)
	return agent.MapDaemonErrorToRC(err)
}

func loadStatus(stderr io.Writer) (*status, int) {
	if rc := agent.RequireDaemonOrExit(stderr); rc != 0 {
		return nil, rc
	}
	var st status
	if err := agent.DaemonGet("/v1/federation/status", &st); err != nil {
		return nil, fail(stderr, err)
	}
	return &st, 0
}

func printJSON(w io.Writer, v any) int {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return 0
}

func post(stderr io.Writer, path string, in, out any) int {
	if rc := agent.RequireDaemonOrExit(stderr); rc != 0 {
		return rc
	}
	if err := agent.DaemonPost(path, in, out); err != nil {
		return fail(stderr, err)
	}
	return 0
}

func del(stderr io.Writer, path string, in any) int {
	if rc := agent.RequireDaemonOrExit(stderr); rc != 0 {
		return rc
	}
	if err := agentwire.DaemonRequest(http.MethodDelete, path, in, nil, agentwire.DaemonOpts{}); err != nil {
		return fail(stderr, err)
	}
	return 0
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := time.Since(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return d.String() + " ago"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return t.Local().Format(time.DateOnly)
}

type jsonParam struct {
	JSON bool `long:"json" help:"Output JSON"`
}

// --- status / identity ---

func statusCmd() *cobra.Command {
	return boa.CmdT[statusParams]{
		Use:         "status",
		Short:       "Show identity, hub connection, peers, peer grants",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *statusParams, _ *cobra.Command, _ []string) {
			os.Exit(runStatusOptions(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runStatus(p *jsonParam, stdout, stderr io.Writer) int {
	st, rc := loadStatus(stderr)
	if st == nil {
		return rc
	}
	if p.JSON {
		return printJSON(stdout, st)
	}
	fmt.Fprintf(stdout, "Instance:    %s (%s)\n", st.InstanceID, st.Name)
	fmt.Fprintf(stdout, "Fingerprint: %s\n", st.Fingerprint)
	switch {
	case !st.Enabled:
		fmt.Fprintf(stdout, "Hub:         disabled (tclaude federation connect <hub-url>)\n")
	case st.Hub == nil:
		fmt.Fprintf(stdout, "Hub:         %s (not running)\n", st.HubURL)
	default:
		fmt.Fprintf(stdout, "Hub:         %s — %s", st.HubURL, st.Hub.State)
		if st.Hub.HubID != "" {
			fmt.Fprintf(stdout, " (%s, spaces %s)", st.Hub.HubID, strings.Join(st.Hub.Spaces, ","))
		}
		fmt.Fprintln(stdout)
		if st.Hub.LastError != "" {
			fmt.Fprintf(stdout, "             last error: %s\n", st.Hub.LastError)
		}
	}
	trusted, visible := 0, 0
	for _, pe := range st.Peers {
		if pe.Trusted {
			trusted++
		} else {
			visible++
		}
	}
	fmt.Fprintf(stdout, "  %s: this node (%s)\n", st.InstanceID, proto.StripControls(st.Name))
	fmt.Fprintf(stdout, "Peers:       %d trusted, %d visible untrusted\n", trusted, visible)
	for _, pe := range st.Peers {
		if pe.Trusted {
			fmt.Fprintf(stdout, "  %s: %s\n", pe.InstanceID, pe.Level)
		}
	}
	fmt.Fprintf(stdout, "Peer grants: %d\n", len(st.PeerGrants))
	if len(st.Outbox) > 0 {
		var parts []string
		for _, k := range []string{"queued", "sent", "accepted", "refused", "expired"} {
			if n := st.Outbox[k]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", k, n))
			}
		}
		fmt.Fprintf(stdout, "Outbox:      %s\n", strings.Join(parts, ", "))
	}
	return 0
}

func identityCmd() *cobra.Command {
	return boa.CmdT[jsonParam]{
		Use:         "identity",
		SubCmds:     identityActionCommands(),
		Short:       "Print this instance's federation id and fingerprint (give the id to a hub admin)",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *jsonParam, _ *cobra.Command, _ []string) {
			st, rc := loadStatus(cliStderr)
			if st == nil {
				os.Exit(rc)
			}
			if p.JSON {
				os.Exit(printJSON(cliStdout, map[string]string{"instance_id": st.InstanceID, "fingerprint": st.Fingerprint, "name": st.Name}))
			}
			fmt.Fprintln(cliStdout, st.InstanceID)
			fmt.Fprintf(cliStderr, "fingerprint %s  name %s\n", st.Fingerprint, st.Name)
		},
	}.ToCobra()
}

// --- connect / disconnect ---

type connectParams struct {
	HubURL string `pos:"true" help:"Hub URL: wss://host[:port], or ws:// to a loopback hub"`
	Invite string `long:"invite" optional:"true" help:"Single-use invite token from the hub admin"`
	Name   string `long:"name" optional:"true" help:"Display name on the hub (default user@hostname)"`
	CAFile string `long:"ca-file" optional:"true" help:"PEM bundle to trust for the hub's TLS certificate"`
}

func connectCmd() *cobra.Command {
	return boa.CmdT[connectParams]{
		Use:         "connect",
		Short:       "Configure and enable the hub connection",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *connectParams, _ *cobra.Command, _ []string) {
			on := true
			req := map[string]any{"enabled": on, "hub_url": p.HubURL}
			if p.Invite != "" {
				req["invite"] = p.Invite
			}
			if p.Name != "" {
				req["name"] = p.Name
			}
			if p.CAFile != "" {
				// agentd reads the file itself, from its own working
				// directory, so a relative path must be resolved here.
				ca, err := filepath.Abs(p.CAFile)
				if err != nil {
					fmt.Fprintln(cliStderr, err)
					os.Exit(1)
				}
				req["hub_ca_file"] = ca
			}
			if rc := post(cliStderr, "/v1/federation/config", req, nil); rc != 0 {
				os.Exit(rc)
			}
			fmt.Fprintln(cliStdout, "federation enabled; check with: tclaude federation status")
		},
	}.ToCobra()
}

func disconnectCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "disconnect",
		Short:       "Disable the hub connection (keeps peers, peer grants)",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(_ *struct{}, _ *cobra.Command, _ []string) {
			if rc := post(cliStderr, "/v1/federation/config", map[string]any{"enabled": false}, nil); rc != 0 {
				os.Exit(rc)
			}
			fmt.Fprintln(cliStdout, "federation disabled")
		},
	}.ToCobra()
}

// --- peers ---

func peersCmd() *cobra.Command {
	return boa.CmdT[jsonParam]{
		Use:         "peers",
		Short:       "List trusted peers and instances the hub makes visible",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *jsonParam, _ *cobra.Command, _ []string) {
			st, rc := loadStatus(cliStderr)
			if st == nil {
				os.Exit(rc)
			}
			os.Exit(printPeers(p, st, cliStdout))
		},
	}.ToCobra()
}

func printPeers(p *jsonParam, st *status, stdout io.Writer) int {
	if p.JSON {
		return printJSON(stdout, st.displayPeers())
	}
	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "INSTANCE\tLABEL\tNAME\tTRUSTED\tLEVEL\tONLINE\tLAST SEEN\tFINGERPRINT")
	for _, pe := range st.displayPeers() {
		online := "no"
		if pe.Online {
			online = "yes"
		}
		trusted := "no"
		if pe.Self {
			trusted = "—"
		}
		if pe.Trusted {
			trusted = "yes"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", pe.InstanceID, dash(pe.Label), dash(pe.Name), trusted, dash(pe.Level), online, ago(pe.LastSeen), pe.Fingerprint)
	}
	_ = tw.Flush()
	return 0
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

type trustParams struct {
	Profile          string `long:"profile" optional:"true" help:"Apply this local node profile at trust"`
	NoDefaultProfile bool   `long:"no-default-profile" help:"Skip the default peer profile"`
	Level            string `long:"level" optional:"true" help:"Local trust level: restricted or unrestricted (own machines only)"`
	Yes              bool   `long:"yes" help:"Confirm unrestricted access, links that are live again, or what stops with a lower level, without prompting"`
	Instance         string `pos:"true" help:"Instance id (or 8+ char prefix) from 'tclaude federation peers'"`
	Label            string `long:"label" optional:"true" help:"Short local name for the peer, used in addresses (member@label)"`
}

func trustCmd() *cobra.Command {
	return boa.CmdT[trustParams]{
		Use:         "trust",
		Short:       "Trust a visible instance (compare its fingerprint out of band first)",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *trustParams, _ *cobra.Command, _ []string) {
			if p.Level != "" && p.Level != "restricted" && p.Level != "unrestricted" {
				fmt.Fprintln(cliStderr, "level must be restricted or unrestricted")
				os.Exit(1)
			}
			in := map[string]any{"instance": p.Instance, "label": p.Label, "level": p.Level, "profile": p.Profile, "no_default_profile": p.NoDefaultProfile, "preview": true}
			var preview struct {
				InstanceID  string                        `json:"instance_id"`
				Fingerprint string                        `json:"fingerprint"`
				Level       string                        `json:"level"`
				Was         string                        `json:"was"`
				Links       []standingLink                `json:"links"`
				Stops       peerStops                     `json:"stops"`
				Plan        *db.FederationNodeProfilePlan `json:"plan"`
			}
			if rc := post(cliStderr, "/v1/federation/peers/trust", in, &preview); rc != 0 {
				os.Exit(rc)
			}
			if preview.Plan != nil {
				if rc := printJSON(cliStdout, preview.Plan); rc != 0 {
					os.Exit(rc)
				}
				if len(preview.Plan.Conflicts) > 0 {
					fmt.Fprintln(cliStderr, "profile has manual-edit conflicts")
					os.Exit(1)
				}
				in["preview_token"] = preview.Plan.Token
			}
			again := preview.Was == "" && len(preview.Links) > 0
			if again {
				printLinksAgain(cliStderr, preview.Links, preview.Level)
				if e := canAskAboutLinks(p.Yes, term.IsTerminal(int(os.Stdin.Fd()))); e != nil {
					os.Exit(fail(cliStderr, e))
				}
			}
			if preview.Level == "unrestricted" {
				if e := confirmNodeProfileUnrestricted(preview.Fingerprint, p.Yes); e != nil {
					os.Exit(fail(cliStderr, e))
				}
				in["confirm_fingerprint"] = preview.Fingerprint
			} else if again && !p.Yes {
				if e := confirmYes("Type yes to trust it: "); e != nil {
					os.Exit(fail(cliStderr, e))
				}
			}
			if preview.Was == "unrestricted" && preview.Level == "restricted" {
				if e := confirmPeerStops(preview.Stops, p.Yes, "Type yes to restrict it: "); e != nil {
					os.Exit(fail(cliStderr, e))
				}
			}
			in["preview"] = false
			var out struct {
				InstanceID  string         `json:"instance_id"`
				Fingerprint string         `json:"fingerprint"`
				Stopped     []db.PeerSetup `json:"stopped"`
				Links       []linkAgain    `json:"links_again"`
			}
			if rc := post(cliStderr, "/v1/federation/peers/trust", in, &out); rc != 0 {
				os.Exit(rc)
			}
			fmt.Fprintf(cliStdout, "trusted %s (fingerprint %s)\n", out.InstanceID, out.Fingerprint)
			if preview.Was == "unrestricted" && preview.Level == "restricted" {
				printLinksKept(cliStdout, preview.Links)
				printPeerStopped(cliStdout, out.Stopped)
			}
			printLinksWork(cliStdout, out.Links)
		},
	}.ToCobra()
}

type untrustParams struct {
	Peer string `pos:"true" help:"Peer label, name, or instance id"`
	Yes  bool   `long:"yes" help:"Don't ask, whatever stops with it"`
}

func untrustCmd() *cobra.Command {
	return boa.CmdT[untrustParams]{
		Use:         "untrust",
		Short:       "Stop trusting a peer; its grants and cached catalog are removed, and what it set up here is paused. Its links between groups stay, but carry nothing",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *untrustParams, _ *cobra.Command, _ []string) {
			var preview struct {
				Stops peerStops `json:"stops"`
			}
			if rc := post(cliStderr, "/v1/federation/peers/untrust", map[string]any{"instance": p.Peer, "preview": true}, &preview); rc != 0 {
				os.Exit(rc)
			}
			if e := confirmPeerStops(preview.Stops, p.Yes, "Type yes to untrust it: "); e != nil {
				os.Exit(fail(cliStderr, e))
			}
			var out struct {
				Stopped []db.PeerSetup `json:"stopped"`
			}
			if rc := post(cliStderr, "/v1/federation/peers/untrust", map[string]any{"instance": p.Peer}, &out); rc != 0 {
				os.Exit(rc)
			}
			fmt.Fprintln(cliStdout, "untrusted", p.Peer)
			printPeerStopped(cliStdout, out.Stopped)
		},
	}.ToCobra()
}

type agentViewsParams struct {
	Peer   string `pos:"true" help:"Peer label or instance id"`
	Policy string `pos:"true" optional:"true" help:"allow or deny; omit to show the current policy"`
}

func agentViewsCmd() *cobra.Command {
	return boa.CmdT[agentViewsParams]{
		Use:         "agent-views",
		Short:       "Show or set whether a peer's agents may use peer views here (default allow; the peer's grants still bound them)",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *agentViewsParams, _ *cobra.Command, _ []string) {
			var out struct {
				Label  string `json:"label"`
				Policy string `json:"policy"`
			}
			if p.Policy == "" {
				if rc := agent.RequireDaemonOrExit(cliStderr); rc != 0 {
					os.Exit(rc)
				}
				if e := agent.DaemonGet("/v1/federation/peers/agent-views?peer="+url.QueryEscape(p.Peer), &out); e != nil {
					os.Exit(fail(cliStderr, e))
				}
			} else if rc := post(cliStderr, "/v1/federation/peers/agent-views", map[string]any{"instance": p.Peer, "policy": p.Policy}, &out); rc != 0 {
				os.Exit(rc)
			}
			fmt.Fprintf(cliStdout, "agent views from %s: %s\n", out.Label, out.Policy)
		},
	}.ToCobra()
}

type humanChatParams struct {
	Peer string `pos:"true" help:"Trusted peer label or instance id"`
	Set  string `pos:"true" optional:"true" alts:"on,off" help:"on or off; omitted shows it"`
}

func humanChatCmd() *cobra.Command {
	return boa.CmdT[humanChatParams]{
		Use:         "human-chat",
		Short:       "Show or set whether a peer's operator may see and answer what waits for you in the chat here, also in private channels, and your direct messages (its rights still bound it)",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *humanChatParams, _ *cobra.Command, _ []string) {
			var out struct {
				Label   string `json:"label"`
				Reads   bool   `json:"reads"`
				Answers bool   `json:"answers"`
				Why     string `json:"why"`
			}
			if p.Set == "" {
				if rc := agent.RequireDaemonOrExit(cliStderr); rc != 0 {
					os.Exit(rc)
				}
				if e := agent.DaemonGet("/v1/federation/peers/human-chat?peer="+url.QueryEscape(p.Peer), &out); e != nil {
					os.Exit(fail(cliStderr, e))
				}
			} else if rc := post(cliStderr, "/v1/federation/peers/human-chat", map[string]any{"instance": p.Peer, "off": p.Set == "off"}, &out); rc != 0 {
				os.Exit(rc)
			}
			says := "cannot see it: " + out.Why
			if out.Answers {
				says = "can read and answer it"
			} else if out.Reads {
				says = "can read it, not answer"
			}
			fmt.Fprintf(cliStdout, "what waits for you in the chat: the operator of %s %s\n", out.Label, says)
		},
	}.ToCobra()
}

// --- peer grants ---
type peerGrant struct {
	PoolID       string     `json:"pool_id,omitempty"`
	PoolName     string     `json:"pool_name,omitempty"`
	Peer         string     `json:"peer"`
	Slug         string     `json:"slug"`
	Scope        string     `json:"scope"`
	GroupName    string     `json:"group_name,omitempty"`
	GroupDeleted bool       `json:"group_deleted,omitempty"`
	Inert        string     `json:"inert,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	SpawnPolicy  struct {
		PermissionSlugs []string `json:"permission_slugs,omitempty"`
		AllowedProfiles []string `json:"allowed_profiles,omitempty"`
		RequesterPays   string   `json:"requester_pays,omitempty"`
		JobApproval     string   `json:"job_approval,omitempty"`
		Profile         string   `json:"profile,omitempty"`
		Cwd             string   `json:"cwd,omitempty"`
		Harness         string   `json:"harness,omitempty"`
		Model           string   `json:"model,omitempty"`
		MaxLive         int      `json:"max_live,omitempty"`
		MaxUSD          float64  `json:"max_usd,omitempty"`
	} `json:"spawn_policy,omitempty"`
}
type grantParams struct {
	PermissionSlugs []string `long:"permission-slug" optional:"true" help:"agents.receive.permissions only: allowed carried permission slug (repeatable); omitted allows ordinary slugs."`
	AllowedProfiles []string `long:"allow-profile" optional:"true" help:"Selectable receiver profile (repeatable); groups.members.spawn only"`
	RequesterPays   string   `long:"requester-pays" optional:"true" help:"Receiving spawn policy: required, allowed or off"`
	JobApproval     string   `long:"job-approval" optional:"true" help:"jobs.run only: auto (default) or manual"`
	Peer            string   `pos:"true" help:"Trusted peer label or instance id"`
	Slug            string   `pos:"true" help:"Permission slug to grant"`
	Scope           string   `long:"scope" optional:"true" help:"group=<local name> or group_id=<ID>; omitted covers all current and future groups"`
	Profile         string   `long:"profile" optional:"true" help:"Receiver launch profile for groups.members.spawn"`
	Cwd             string   `long:"cwd" optional:"true" help:"Receiver worker directory"`
	Harness         string   `long:"harness" optional:"true" help:"Receiver worker harness"`
	Model           string   `long:"model" optional:"true" help:"Receiver worker model"`
	MaxLive         int      `long:"max-live" optional:"true" help:"Positive live auto-worker cap (default 2)"`
	MaxUSD          float64  `long:"max-usd" optional:"true" help:"models.proxy only: cap the peer's spend through the gateway at this many US dollars over the grant's life (usage sharing)"`
	For             string   `long:"for" optional:"true" help:"Grant for this long, e.g. 8h, 7d or 2w (at most a year); omitted grants permanently"`
	Until           string   `long:"until" optional:"true" help:"Grant until this time (RFC 3339 or YYYY-MM-DD, local midnight)"`
}

func grantCmd() *cobra.Command {
	return boa.CmdT[grantParams]{Use: "grant", Short: "Grant a trusted peer group or instance permission (human only)", ParamEnrich: common.DefaultParamEnricher(), RunFunc: func(p *grantParams, _ *cobra.Command, _ []string) {
		grant := peerGrant{Peer: p.Peer, Slug: p.Slug, Scope: p.Scope}
		grant.SpawnPolicy.PermissionSlugs = p.PermissionSlugs
		grant.SpawnPolicy.AllowedProfiles = p.AllowedProfiles
		grant.SpawnPolicy.Profile = p.Profile
		grant.SpawnPolicy.Cwd = p.Cwd
		grant.SpawnPolicy.Harness = p.Harness
		grant.SpawnPolicy.Model = p.Model
		grant.SpawnPolicy.MaxLive = p.MaxLive
		grant.SpawnPolicy.JobApproval = p.JobApproval
		grant.SpawnPolicy.RequesterPays = p.RequesterPays
		grant.SpawnPolicy.MaxUSD = p.MaxUSD
		expires, err := parseGrantExpiry(p.For, p.Until, time.Now())
		if err != nil {
			os.Exit(fail(cliStderr, err))
		}
		grant.ExpiresAt = expires
		var resp struct {
			Warnings []string    `json:"warnings"`
			Links    []linkAgain `json:"links_again"`
		}
		if rc := post(cliStderr, "/v1/federation/grants", grant, &resp); rc != 0 {
			os.Exit(rc)
		}
		for _, warning := range resp.Warnings {
			fmt.Fprintln(cliStderr, warning)
		}
		fmt.Fprintf(cliStdout, "granted %s to %s (%s)%s\n", p.Slug, p.Peer, p.Scope, expiryText(expires))
		printLinksWork(cliStdout, resp.Links)
	}}.ToCobra()
}

type extendParams struct {
	Peer  string `pos:"true" help:"Trusted peer label or instance id"`
	Slug  string `pos:"true" help:"Granted permission slug"`
	Scope string `long:"scope" optional:"true" help:"The grant's scope, as the grants listing shows it"`
	For   string `long:"for" optional:"true" help:"New lifetime from now, e.g. 8h, 7d or 2w"`
	Until string `long:"until" optional:"true" help:"New end time (RFC 3339 or YYYY-MM-DD, local midnight)"`
	Never bool   `long:"never" optional:"true" help:"Make the grant permanent"`
}

func extendCmd() *cobra.Command {
	return boa.CmdT[extendParams]{Use: "extend", Short: "Change when a peer grant expires, keeping its settings (human only)", ParamEnrich: common.DefaultParamEnricher(), RunFunc: func(p *extendParams, _ *cobra.Command, _ []string) {
		os.Exit(runExtend(p, cliStdout, cliStderr))
	}}.ToCobra()
}

func runExtend(p *extendParams, stdout, stderr io.Writer) int {
	if p.Never == (p.For != "" || p.Until != "") {
		return fail(stderr, fmt.Errorf("pass one of --for, --until or --never"))
	}
	expires, err := parseGrantExpiry(p.For, p.Until, time.Now())
	if err != nil {
		return fail(stderr, err)
	}
	if rc := agent.RequireDaemonOrExit(stderr); rc != 0 {
		return rc
	}
	body := map[string]any{"peer": p.Peer, "slug": p.Slug, "scope": p.Scope, "expires_at": expires}
	var resp struct {
		Links []linkAgain `json:"links_again"`
	}
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/federation/grants", body, &resp, agentwire.DaemonOpts{}); err != nil {
		return fail(stderr, err)
	}
	defer printLinksWork(stdout, resp.Links)
	if expires == nil {
		fmt.Fprintf(stdout, "%s for %s no longer expires\n", p.Slug, p.Peer)
	} else {
		fmt.Fprintf(stdout, "%s for %s%s\n", p.Slug, p.Peer, expiryText(expires))
	}
	return 0
}

// parseGrantExpiry turns --for or --until into a grant expiry; neither is a
// permanent grant (nil).
func parseGrantExpiry(forText, until string, now time.Time) (*time.Time, error) {
	if forText != "" && until != "" {
		return nil, fmt.Errorf("pass --for or --until, not both")
	}
	if forText != "" {
		d, err := parseGrantDuration(forText)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("--for must be a positive duration such as 8h, 7d or 2w")
		}
		at := now.Add(d).Truncate(time.Second)
		return &at, nil
	}
	if until != "" {
		at, err := time.Parse(time.RFC3339, until)
		if err != nil {
			at, err = time.ParseInLocation("2006-01-02", until, time.Local)
		}
		if err != nil {
			return nil, fmt.Errorf("--until must be RFC 3339 (2026-10-24T18:00:00+02:00) or a date (2026-10-24)")
		}
		if !at.After(now) {
			return nil, fmt.Errorf("--until must be in the future")
		}
		return &at, nil
	}
	return nil, nil
}

// parseGrantDuration is time.ParseDuration plus <n>d and <n>w.
func parseGrantDuration(s string) (time.Duration, error) {
	if n := len(s); n > 1 && (s[n-1] == 'd' || s[n-1] == 'w') {
		v, err := strconv.Atoi(s[:n-1])
		if err != nil || v < 0 {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		unit := 24 * time.Hour
		if s[n-1] == 'w' {
			unit *= 7
		}
		return time.Duration(v) * unit, nil
	}
	return time.ParseDuration(s)
}

// expiryText is " until <local time>" for a timed grant, "" for a permanent one.
func expiryText(at *time.Time) string {
	if at == nil {
		return ""
	}
	return " until " + at.Local().Format("2006-01-02 15:04 MST")
}

type revokeParams struct {
	Peer  string `pos:"true" help:"Trusted peer label or instance id"`
	Slug  string `pos:"true" help:"Permission slug to revoke"`
	Scope string `long:"scope" optional:"true" help:"group=<local name> or group_id=<ID> from grants listing; omitted revokes the unscoped grant"`
}

func revokeCmd() *cobra.Command {
	return boa.CmdT[revokeParams]{Use: "revoke", Short: "Revoke a peer grant (human only)", ParamEnrich: common.DefaultParamEnricher(), RunFunc: func(p *revokeParams, _ *cobra.Command, _ []string) {
		if rc := del(cliStderr, "/v1/federation/grants", map[string]any{"peer": p.Peer, "slug": p.Slug, "scope": p.Scope}); rc != 0 {
			os.Exit(rc)
		}
		fmt.Fprintf(cliStdout, "revoked %s from %s\n", p.Slug, p.Peer)
	}}.ToCobra()
}

type grantsParams struct {
	Peer string `pos:"true" help:"Trusted peer label or instance id"`
	JSON bool   `long:"json" optional:"true" help:"Print JSON"`
}

func grantsCmd() *cobra.Command {
	return boa.CmdT[grantsParams]{Use: "grants", Short: "List a peer's grants (human only)", ParamEnrich: common.DefaultParamEnricher(), RunFunc: func(p *grantsParams, _ *cobra.Command, _ []string) {
		var resp struct {
			Grants []peerGrant `json:"grants"`
		}
		if err := agent.DaemonGet("/v1/federation/grants?peer="+url.QueryEscape(p.Peer), &resp); err != nil {
			os.Exit(fail(cliStderr, err))
		}
		if p.JSON {
			if rc := printJSON(cliStdout, resp); rc != 0 {
				os.Exit(rc)
			}
			return
		}
		for _, g := range resp.Grants {
			fmt.Fprintf(cliStdout, "%s %s %s", g.Peer, g.Slug, g.Scope)
			if g.GroupDeleted {
				fmt.Fprint(cliStdout, " [group deleted]")
			} else if g.GroupName != "" {
				fmt.Fprintf(cliStdout, " [group %s]", g.GroupName)
			}
			if g.Inert != "" {
				fmt.Fprintf(cliStdout, " [inert: %s]", g.Inert)
			}
			if g.PoolName != "" && g.Peer != "group:"+g.PoolName {
				fmt.Fprintf(cliStdout, " [inherited from group:%s]", g.PoolName)
			}
			if g.SpawnPolicy.MaxUSD > 0 {
				fmt.Fprintf(cliStdout, " [max $%.2f]", g.SpawnPolicy.MaxUSD)
			}
			if g.ExpiresAt != nil {
				fmt.Fprintf(cliStdout, " [expires %s]", g.ExpiresAt.Local().Format("2006-01-02 15:04 MST"))
			}
			if g.Slug == "groups.members.spawn" {
				policy, _ := json.Marshal(g.SpawnPolicy)
				fmt.Fprintf(cliStdout, " %s", policy)
			}
			fmt.Fprintln(cliStdout)
		}
	}}.ToCobra()
}

func remoteCmd() *cobra.Command {
	return boa.CmdT[jsonParam]{
		Use:         "remote",
		Short:       "Show what each trusted peer grants you, plus your peer grants",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *jsonParam, _ *cobra.Command, _ []string) {
			os.Exit(runRemote(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runRemote(p *jsonParam, stdout, stderr io.Writer) int {
	st, rc := loadStatus(stderr)
	if st == nil {
		return rc
	}
	if p.JSON {
		return printJSON(stdout, map[string]any{"remote": st.Remote, "peer_grants": st.PeerGrants})
	}
	if len(st.Remote) == 0 {
		fmt.Fprintln(stdout, "No trusted peers. See: tclaude federation peers / trust")
	}
	for _, r := range st.Remote {
		state := "offline"
		if r.Online {
			state = "online"
		}
		fmt.Fprintf(stdout, "%s (%s, %s, catalog %s)\n", r.Label, r.Peer, state, ago(r.ReceivedAt))
		if len(r.Groups) == 0 {
			fmt.Fprintln(stdout, "  grants you nothing")
		}
		for _, g := range r.Groups {
			line := fmt.Sprintf("  %s/%s  [%s]", r.Label, g.Name, strings.Join(g.Caps, ","))
			fmt.Fprintln(stdout, line)
			for _, profile := range g.SpawnProfiles {
				fmt.Fprintf(stdout, "    profile %s  harness=%s model=%s effort=%s\n", profile.Name, profile.Harness, profile.Model, profile.Effort)
			}
			for _, m := range g.Members {
				extra := ""
				if m.Role != "" {
					extra += " role=" + m.Role
				}
				if m.Presence != "" {
					extra += " " + m.Presence
				}
				fmt.Fprintf(stdout, "    %s@%s%s\n", m.Name, r.Label, extra)
			}
			for _, rt := range g.Routes {
				fmt.Fprintf(stdout, "    route %s/%s@%s\n", rt.Publisher, rt.Name, r.Label)
			}
		}
	}
	if len(st.PeerGrants) > 0 {
		fmt.Fprintln(stdout, "\nPeer grants:")
		for _, g := range st.PeerGrants {
			fmt.Fprintf(stdout, "  %s %s %s\n", g.Peer, g.Slug, g.Scope)
		}
	}
	return 0
}

// --- mail ---

type sendParams struct {
	To      string   `pos:"true" help:"member@peer, or group:<group>@peer for every member of a remote group"`
	Body    string   `pos:"true" help:"Message body"`
	Subject string   `long:"subject" optional:"true" help:"Subject"`
	Role    string   `long:"role" optional:"true" help:"With group:<group>@peer, only members holding this role (needs the group's roster grant)"`
	Attach  []string `long:"attach" collection:"array" short:"a" optional:"true" help:"Attach a file (repeatable; the remote group must accept attachments)"`
}

func sendCmd() *cobra.Command {
	return boa.CmdT[sendParams]{
		Use:         "send",
		Short:       "Send remote mail as the human operator",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *sendParams, _ *cobra.Command, _ []string) {
			var out struct {
				EnvelopeID string `json:"envelope_id"`
				To         string `json:"to"`
				State      string `json:"state"`
				Connected  bool   `json:"hub_connected"`
			}
			req := map[string]any{"to": p.To, "body": p.Body, "subject": p.Subject}
			if p.Role != "" {
				req["role"] = p.Role
			}
			if len(p.Attach) > 0 {
				atts, err := agent.ReadAttachments(p.Attach)
				if err != nil {
					os.Exit(fail(cliStderr, err))
				}
				req["attachments"] = atts
			}
			if rc := post(cliStderr, "/v1/federation/send", req, &out); rc != 0 {
				os.Exit(rc)
			}
			fmt.Fprintf(cliStdout, "%s to %s (envelope %s)\n", out.State, out.To, out.EnvelopeID[:12])
			if !out.Connected {
				fmt.Fprintln(cliStderr, "hub not connected; the message will be sent when it is")
			}
		},
	}.ToCobra()
}

type notifyParams struct {
	Peer    string `pos:"true" help:"Trusted peer (label, name or instance id)"`
	Body    string `pos:"true" help:"Message body"`
	Subject string `long:"subject" optional:"true" help:"Subject"`
}

func notifyCmd() *cobra.Command {
	return boa.CmdT[notifyParams]{
		Use:         "notify",
		Short:       "Message a trusted peer's human operator (lands in their Messages inbox)",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *notifyParams, _ *cobra.Command, _ []string) {
			var out struct {
				EnvelopeID string `json:"envelope_id"`
				To         string `json:"to"`
				State      string `json:"state"`
				Connected  bool   `json:"hub_connected"`
			}
			if rc := post(cliStderr, "/v1/federation/notify", map[string]any{"peer": p.Peer, "body": p.Body, "subject": p.Subject}, &out); rc != 0 {
				os.Exit(rc)
			}
			fmt.Fprintf(cliStdout, "%s to %s (envelope %s)\n", out.State, out.To, out.EnvelopeID[:12])
			if !out.Connected {
				fmt.Fprintln(cliStderr, "hub not connected; the message will be sent when it is")
			}
		},
	}.ToCobra()
}

type inboxParams struct {
	JSON   bool `long:"json" help:"Output JSON"`
	Unread bool `long:"unread" help:"Only unread messages"`
}

func inboxCmd() *cobra.Command {
	return boa.CmdT[inboxParams]{
		Use:         "inbox",
		Short:       "Show messages remote operators sent you",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *inboxParams, _ *cobra.Command, _ []string) {
			if rc := agent.RequireDaemonOrExit(cliStderr); rc != 0 {
				os.Exit(rc)
			}
			type msg struct {
				ID         int64     `json:"id"`
				OfferID    string    `json:"offer_id,omitempty"`
				OfferState string    `json:"offer_state,omitempty"`
				From       string    `json:"from"`
				Instance   string    `json:"instance"`
				Subject    string    `json:"subject,omitempty"`
				Body       string    `json:"body"`
				CreatedAt  time.Time `json:"created_at"`
				Read       bool      `json:"read"`
			}
			var rows []msg
			if err := agent.DaemonGet("/v1/federation/inbox", &rows); err != nil {
				os.Exit(fail(cliStderr, err))
			}
			kept := rows[:0]
			for _, r := range rows {
				if !p.Unread || !r.Read {
					kept = append(kept, r)
				}
			}
			if p.JSON {
				os.Exit(printJSON(cliStdout, kept))
			}
			if len(kept) == 0 {
				fmt.Fprintln(cliStdout, "no remote operator messages")
				return
			}
			for _, r := range kept {
				state := "unread"
				if r.Read {
					state = "read"
				}
				if r.OfferID != "" {
					fmt.Fprintf(cliStdout, "offer %s  %s  %s\n", r.OfferID, r.From, r.OfferState)
				} else {
					fmt.Fprintf(cliStdout, "#%d  %s  %s  %s\n", r.ID, r.From, ago(r.CreatedAt), state)
				}
				if r.Subject != "" {
					fmt.Fprintf(cliStdout, "Subject: %s\n", r.Subject)
				}
				fmt.Fprintf(cliStdout, "%s\n\n", strings.TrimRight(r.Body, "\n"))
			}
		},
	}.ToCobra()
}

type outboxParams struct {
	JSON  bool `long:"json" help:"Output JSON"`
	Limit int  `long:"limit" default:"30" help:"Rows to show"`
}

func outboxCmd() *cobra.Command {
	return boa.CmdT[outboxParams]{
		Use:         "outbox",
		Short:       "Show outbound remote mail and its delivery state",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *outboxParams, _ *cobra.Command, _ []string) {
			if rc := agent.RequireDaemonOrExit(cliStderr); rc != 0 {
				os.Exit(rc)
			}
			var rows []struct {
				EnvelopeID string    `json:"envelope_id"`
				To         string    `json:"to"`
				From       string    `json:"from"`
				Preview    string    `json:"preview"`
				State      string    `json:"state"`
				Attempts   int       `json:"attempts"`
				LastError  string    `json:"last_error"`
				CreatedAt  time.Time `json:"created_at"`
			}
			if err := agent.DaemonGet(fmt.Sprintf("/v1/federation/outbox?limit=%d", p.Limit), &rows); err != nil {
				os.Exit(fail(cliStderr, err))
			}
			if p.JSON {
				os.Exit(printJSON(cliStdout, rows))
			}
			tw := tabwriter.NewWriter(cliStdout, 0, 2, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "ENVELOPE\tFROM\tTO\tSTATE\tTRIES\tSENT\tPREVIEW\tNOTE")
			for _, r := range rows {
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\n", r.EnvelopeID[:12], r.From, r.To, r.State, r.Attempts, ago(r.CreatedAt), r.Preview, r.LastError)
			}
			_ = tw.Flush()
		},
	}.ToCobra()
}

// --- remote spawn requests ---

type spawnRequestParams struct {
	Profile     string `long:"profile" optional:"true" help:"Select an advertised receiver profile; omitted uses its default"`
	Credentials string `long:"credentials" optional:"true" help:"local or proxy:<name>@self for requester-paid Claude workers"`
	Target      string `pos:"true" optional:"true" help:"<group>@<peer>: a remote group visible in the peer catalog (omit with --node)"`
	Node        string `long:"node" optional:"true" help:"Automatically select a node: auto or group:<pool>"`
	Group       string `long:"group" optional:"true" help:"Remote group for automatic placement; may be omitted only with one authorized group"`
	Require     string `long:"require" optional:"true" help:"Required node metadata: comma-separated os=, arch=, harness=, label="`
	Prefer      string `long:"prefer" optional:"true" help:"Placement ranking: least-loaded (default) or most-free-ram"`
	JSON        bool   `long:"json" help:"Output the request and placement explanation as JSON"`
	Brief       string `long:"brief" help:"What the worker should do (sent to the remote operator and, if approved, to the worker)"`
	Name        string `long:"name" optional:"true" help:"Requested worker name"`
	Role        string `long:"role" optional:"true" help:"Requested worker role"`
	Channel     string `long:"channel" optional:"true" help:"Channel there in which the brief starts a chat thread, for everybody in it to read (default: the group's for tasks; none: no thread)"`
	Thread      string `long:"thread" optional:"true" help:"Chat thread there that the brief goes into, as po_…"`
}

func spawnRequestCmd() *cobra.Command {
	return boa.CmdT[spawnRequestParams]{
		Use:   "spawn-request",
		Short: "Ask a remote instance to spawn a worker into one of its groups (its operator decides)",
		Long: "Agent-callable (needs the groups.members.spawn scoped with peer=bob/group, or agent.spawn scoped with peer=bob) as well as usable by the operator. The remote group must be visible in its catalog. " +
			"The peer either spawns under its granted policy or asks its operator; the decision arrives in your inbox. " +
			"Where a link lets you post in the channels of that group, the brief is a chat thread there in your name, which you can read and answer in; --channel none sends it to the worker alone.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *spawnRequestParams, _ *cobra.Command, _ []string) {
			os.Exit(runSpawnRequest(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type spawnRequestRow struct {
	Profile          string                       `json:"profile,omitempty"`
	Credentials      string                       `json:"credentials,omitempty"`
	ModelLease       string                       `json:"model_lease,omitempty"`
	Require          string                       `json:"require,omitempty"`
	PlacementVersion int                          `json:"placement_version,omitempty"`
	ID               int64                        `json:"id"`
	Position         int                          `json:"position,omitempty"`
	From             string                       `json:"from"`
	Group            string                       `json:"group"`
	Name             string                       `json:"name"`
	Role             string                       `json:"role"`
	Brief            string                       `json:"brief"`
	Status           string                       `json:"status"`
	ResultAgent      string                       `json:"result_agent"`
	Reason           string                       `json:"reason"`
	CreatedAt        time.Time                    `json:"created_at"`
	Overrides        *db.FederationSpawnOverrides `json:"overrides,omitempty"`
	WouldDrop        []string                     `json:"would_drop,omitempty"`
	Chat             *spawnRequestChat            `json:"chat,omitempty"`
}

// spawnRequestChat is where the brief stands or is going to in the chat, or why it doesn't.
type spawnRequestChat struct {
	Channel string `json:"channel,omitempty"`
	Thread  string `json:"thread,omitempty"`
	Reason  string `json:"reason,omitempty"`
	By      string `json:"by"`
}

// says is what a decision on the request does with its brief.
func (c *spawnRequestChat) says() string {
	switch {
	case c.Channel == "":
		return "no thread, the worker gets the brief directly: " + c.Reason
	case c.Thread != "":
		return "thread " + c.Thread + " in " + c.Channel + ", by " + c.By + ", for everybody in the channel to read"
	}
	return "a new thread in " + c.Channel + ", by " + c.By + ", for everybody in the channel to read"
}

type requestsParams struct {
	JSON bool `long:"json" help:"Output JSON"`
	All  bool `long:"all" help:"Include decided and expired requests"`
}

func requestsCmd() *cobra.Command {
	cmd := boa.CmdT[requestsParams]{
		Use:         "requests",
		Short:       "List spawn requests remote peers sent to your visible groups (pending and capacity-queued)",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *requestsParams, _ *cobra.Command, _ []string) {
			if rc := agent.RequireDaemonOrExit(cliStderr); rc != 0 {
				os.Exit(rc)
			}
			var rows []spawnRequestRow
			if err := agent.DaemonGet("/v1/federation/spawn-requests", &rows); err != nil {
				os.Exit(fail(cliStderr, err))
			}
			kept := rows[:0]
			for _, r := range rows {
				if p.All || r.Status == "pending" || r.Status == "queued" {
					kept = append(kept, r)
				}
			}
			if p.JSON {
				os.Exit(printJSON(cliStdout, kept))
			}
			if len(kept) == 0 {
				fmt.Fprintln(cliStdout, "no pending or queued spawn requests (--all shows decided ones)")
				return
			}
			for _, r := range kept {
				status := r.Status
				if r.Status == "queued" && r.Position > 0 {
					// Waits in this node's capacity queue; approve opens once it is handed on.
					status = fmt.Sprintf("queued (#%d)", r.Position)
				}
				fmt.Fprintf(cliStdout, "#%d  %s  from %s  into %s  %s\n", r.ID, status, r.From, r.Group, ago(r.CreatedAt))
				if r.Name != "" || r.Role != "" {
					fmt.Fprintf(cliStdout, "    name %q  role %q\n", r.Name, r.Role)
				}
				if r.Profile != "" {
					fmt.Fprintf(cliStdout, "    requested profile: %s\n", r.Profile)
				}
				if o := r.Overrides; o != nil {
					for _, kv := range [][2]string{{"directory", o.Cwd}, {"harness", o.Harness}, {"model", o.Model}, {"effort", o.Effort}} {
						if kv[1] != "" {
							fmt.Fprintf(cliStdout, "    requested %s: %q\n", kv[0], kv[1])
						}
					}
					if len(r.WouldDrop) > 0 {
						fmt.Fprintf(cliStdout, "    approve drops (no longer the peer's to choose): %s\n", strings.Join(r.WouldDrop, ", "))
					}
				}
				if r.Chat != nil {
					fmt.Fprintf(cliStdout, "    chat: %s\n", r.Chat.says())
				}
				if r.Credentials != "" {
					fmt.Fprintf(cliStdout, "    credentials: %s  requester lease: %s\n", r.Credentials, r.ModelLease)
				}
				if r.PlacementVersion != 0 {
					fmt.Fprintf(cliStdout, "    requires: %s (choose a compatible harness)\n", r.Require)
				}
				if r.ResultAgent != "" {
					fmt.Fprintf(cliStdout, "    spawned %s\n", r.ResultAgent)
				}
				if r.Reason != "" {
					fmt.Fprintf(cliStdout, "    reason: %s\n", r.Reason)
				}
				fmt.Fprintf(cliStdout, "    %s\n\n", strings.ReplaceAll(strings.TrimSpace(r.Brief), "\n", "\n    "))
			}
		},
	}.ToCobra()
	cmd.AddCommand(approveCmd(), denyCmd(), abandonCmd())
	return cmd
}

type approveParams struct {
	ID      int64  `pos:"true" help:"Request id"`
	Name    string `long:"name" optional:"true" help:"Override the worker name"`
	Profile string `long:"profile" optional:"true" help:"Spawn profile to launch with"`
	Cwd     string `long:"cwd" optional:"true" help:"Working directory"`
	Harness string `long:"harness" optional:"true" help:"Harness to launch"`
	Model   string `long:"model" optional:"true" help:"Model to launch"`
	Effort  string `long:"effort" optional:"true" help:"Reasoning effort to launch with"`
}

func approveCmd() *cobra.Command {
	return boa.CmdT[approveParams]{
		Use:         "approve",
		Short:       "Approve a spawn request: spawn the worker into the requested group",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *approveParams, _ *cobra.Command, _ []string) {
			var out struct {
				Group   string   `json:"group"`
				AgentID string   `json:"agent_id"`
				Label   string   `json:"label"`
				Dropped []string `json:"dropped_overrides"`
			}
			body := map[string]any{"name": p.Name, "profile": p.Profile, "cwd": p.Cwd, "harness": p.Harness, "model": p.Model, "effort": p.Effort}
			if rc := post(cliStderr, fmt.Sprintf("/v1/federation/spawn-requests/%d/approve", p.ID), body, &out); rc != 0 {
				os.Exit(rc)
			}
			fmt.Fprintf(cliStdout, "launch started for %s (%s) into %s; the requester is told after enrollment\n", out.Label, out.AgentID, out.Group)
			if len(out.Dropped) > 0 {
				fmt.Fprintf(cliStdout, "requested settings dropped (the peer may no longer choose them): %s\n", strings.Join(out.Dropped, ", "))
			}
		},
	}.ToCobra()
}

type denyParams struct {
	ID     int64  `pos:"true" help:"Request id"`
	Reason string `long:"reason" optional:"true" help:"Reason sent back to the requester"`
}

func denyCmd() *cobra.Command {
	return boa.CmdT[denyParams]{
		Use:         "deny",
		Short:       "Deny a spawn request",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *denyParams, _ *cobra.Command, _ []string) {
			if rc := post(cliStderr, fmt.Sprintf("/v1/federation/spawn-requests/%d/deny", p.ID), map[string]any{"reason": p.Reason}, nil); rc != 0 {
				os.Exit(rc)
			}
			fmt.Fprintf(cliStdout, "denied request #%d\n", p.ID)
		},
	}.ToCobra()
}

type abandonParams struct {
	ID          int64 `pos:"true" help:"Launching request id"`
	Acknowledge bool  `long:"acknowledge-late-worker" optional:"true" help:"Acknowledge that a late worker may still appear after abandonment"`
}

func abandonCmd() *cobra.Command {
	return boa.CmdT[abandonParams]{Use: "abandon", Short: "Return an unconfirmed launch to pending; WARNING a late worker may still appear", ParamEnrich: common.DefaultParamEnricher(), RunFunc: func(p *abandonParams, _ *cobra.Command, _ []string) {
		fmt.Fprintln(cliStderr, "WARNING: abandoning a launch permits another approval; a late worker may still appear")
		if rc := post(cliStderr, fmt.Sprintf("/v1/federation/spawn-requests/%d/abandon", p.ID), map[string]any{"acknowledge_late_worker": p.Acknowledge}, nil); rc != 0 {
			os.Exit(rc)
		}
		fmt.Fprintf(cliStdout, "request #%d returned to pending\n", p.ID)
	}}.ToCobra()
}
