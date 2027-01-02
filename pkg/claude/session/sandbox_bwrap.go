package session

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/sandboxproxy"
)

// TclaudeLayerLaunchContract carries writable paths required by the launched
// harness itself rather than granted by the operator's sandbox profile.
type TclaudeLayerLaunchContract struct {
	HarnessName       string   `json:"harness_name"`
	StateRoot         string   `json:"state_root"`
	StateDirs         []string `json:"state_dirs,omitempty"`
	ReadOnlyStateDirs []string `json:"read_only_state_dirs,omitempty"`
	// HarnessConfigFloor freezes the harness's own policy/code-execution
	// surface as read-only. See sandbox_harness_config_floor.go for what is in
	// it and why.
	//
	// An empty list does NOT mean the floor was off. Entries drop for per-path
	// reasons too — a symlinked name, an absent file, an operator reopen or
	// deny — so a dotfiles-managed host can freeze a contract with this field
	// absent from the JSON entirely while the floor did apply. Read
	// Effective.HarnessConfig to tell the two apart; never infer it from the
	// length of this list.
	HarnessConfigFloor []string `json:"harness_config_floor,omitempty"`
	// HarnessConfigFloorDirs names which floor entries are directories. The
	// rest are files. Directories are created when missing; files are not,
	// except those in HarnessConfigFloorEmptyFiles, which are created empty.
	HarnessConfigFloorDirs []string `json:"harness_config_floor_dirs,omitempty"`
	// HarnessConfigFloorEmptyFiles names the floored files whose harness takes
	// an empty one as none.
	HarnessConfigFloorEmptyFiles []string                         `json:"harness_config_floor_empty_files,omitempty"`
	Environment                  []sandboxpolicy.EnvironmentEntry `json:"environment,omitempty"`
	FinalHideDirs                []string                         `json:"final_hide_dirs,omitempty"`
	ReadOnlyBinds                []TclaudeLayerReadOnlyBind       `json:"read_only_binds,omitempty"`
	WriteDirs                    []string                         `json:"write_dirs"`
	ProfileFilesystem            []sandboxpolicy.FilesystemGrant  `json:"profile_filesystem"`
	// MaterializedUnixSocketPaths freezes the exact launch-time socket
	// observation shared with disclosure. A non-nil empty list means the
	// authored selectors materialized to no live sockets.
	MaterializedUnixSocketPaths *[]string `json:"materialized_unix_socket_paths,omitempty"`
	// omitempty keeps pre-TCL-779 v2 rows byte-compatible for new readers:
	// absent means no private reopen. An older strict reader encountering the
	// field refuses the newer contract instead of silently dropping it.
	PrivateWriteDirs []TclaudeLayerPrivateWriteDir `json:"private_write_dirs,omitempty"`
	// OpenCodeControl is present only in the v4 Unix-relay contract. The
	// pathname is host-side replay authority: the server receives only an
	// already-bound descriptor and never sees this path inside its mount
	// namespace.
	OpenCodeControl *TclaudeLayerOpenCodeControl `json:"opencode_control,omitempty"`
	// NetworkEngine carries the engine a layer selected for this launch, after
	// most-explicit-wins resolution. It is launch input rather than authored
	// policy: nothing in a profile spells it yet, and an omitted value is the
	// pre-engine behavior byte for byte. Whether the selection deploys anything
	// is decided by sandboxpolicy.DeployedNetworkEngine, never here.
	NetworkEngine sandboxpolicy.NetworkEngine `json:"network_engine,omitempty"`
	// DarwinRouteSlots is the exact bounded TCP pool admitted by a
	// route-capable Darwin launch. It has no effect on Linux.
	DarwinRouteSlots       []int                       `json:"darwin_route_slots,omitempty"`
	DarwinRouteReservation *DarwinRouteSlotReservation `json:"-"`
	RouteHelper            *TclaudeLayerRouteHelper    `json:"route_helper,omitempty"`
}

type TclaudeLayerOpenCodeControl struct {
	Transport  string `json:"transport"`
	SocketPath string `json:"socket_path"`
}

// TclaudeLayerRouteHelper is the launch-owned identity used by the Linux
// namespace-local group-route helper. It is deliberately opt-in: ordinary
// tclaude-layer launches receive no route watcher and retain their existing
// network semantics byte-for-byte.
type TclaudeLayerRouteHelper struct {
	BinaryPath        string  `json:"binary_path,omitempty"`
	SocketPath        string  `json:"socket_path"`
	AgentID           string  `json:"agent_id"`
	ConvID            string  `json:"conv_id"`
	LaunchGeneration  string  `json:"launch_generation"`
	HandoffSocketPath string  `json:"-"`
	CredentialFD      int     `json:"-"`
	GroupIDs          []int64 `json:"group_ids"`
	// ProxyOnly carries the same launch-scoped capability to the host Darwin
	// filtering proxy, where no namespace-local Linux helper is needed.
	ProxyOnly bool `json:"proxy_only,omitempty"`
}

// TclaudeLayerPrivateWriteDir hides a daemon-owned shared parent and reopens
// only the current session's child. It is applied after policy replay so
// profile grants cannot expose sibling sessions.
type TclaudeLayerPrivateWriteDir struct {
	Parent  string `json:"parent"`
	Current string `json:"current"`
}

// TclaudeLayerReadOnlyBind is a daemon-final source→target bind. Unlike a
// profile read grant it cannot be weakened by a later operator-authored rule.
type TclaudeLayerReadOnlyBind struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

// tclaudeLayerRenderInput is what a launch spec renders an outer-layer
// boundary from: the platform's sandbox binary and the spec's cleaned paths
// and plan (tclaudeLayerSpecRenderInput). Named rather than positional: three
// of these are []string, and a swapped pair would still compile.
type tclaudeLayerRenderInput struct {
	Binary           string
	Phase0WriteDirs  []string
	PrivateWriteDirs []TclaudeLayerPrivateWriteDir
	FinalHideDirs    []string
	ReadOnlyBinds    []TclaudeLayerReadOnlyBind
	SocketPaths      []string
	Plan             sandboxpolicy.MountPlan
}

// tclaudeLayerLaunchOpts are a pane launch's optional authorities, each the
// platform renderer's to honour or refuse: one loopback listener, a Darwin
// route-slot pool (with its pre-reservation), and a group-route helper.
type tclaudeLayerLaunchOpts struct {
	LoopbackBindPort int
	RouteSlots       []int
	RouteReservation *DarwinRouteSlotReservation
	RouteHelper      *TclaudeLayerRouteHelper
	// ForwardTerminalInterrupts asks the Linux relay to pass a pane's
	// terminal ^C/^\ on to the sandbox (harness descriptor
	// ForwardTerminalInterruptsInSandbox).
	ForwardTerminalInterrupts bool
}

// TclaudeLayerLaunchSpec is the complete, versioned input to the outer-layer
// renderer. It is deliberately independent of NewParams and daemon launch
// types so pane-authoritative harnesses and agentd-owned executors can render
// the same boundary.
type TclaudeLayerLaunchSpec struct {
	Version   int                            `json:"version"`
	Effective sandboxpolicy.EffectiveProfile `json:"effective"`
	Contract  TclaudeLayerLaunchContract     `json:"contract"`
}

const (
	TclaudeLayerLaunchSpecVersion       = 3
	TclaudeLayerLegacyLaunchSpecVersion = 2
	TclaudeLayerUnixRelaySpecVersion    = 4
	TclaudeLayerUnixRelayTransport      = "unix-relay"
)

// TclaudeLayerLaunchInput carries the trusted launch identities used to build
// a TclaudeLayerLaunchSpec. GitWriteDirs must already be daemon-pinned for a
// managed launch; direct human launches derive them before this seam.
type TclaudeLayerLaunchInput struct {
	HarnessName      string
	Cwd              string
	GitWriteDirs     []string
	Snapshot         *sandboxpolicy.Snapshot
	PrivateWriteDirs []TclaudeLayerPrivateWriteDir
	StateRoot        string
	StateDirs        []string
	Environment      []sandboxpolicy.EnvironmentEntry
	FinalHideDirs    []string
	ReadOnlyBinds    []TclaudeLayerReadOnlyBind
	// HarnessReadPaths are host-resolved launch requirements, such as a
	// harness-native runtime closure. They become ordinary read grants so the
	// same policy ordering and constructed-root renderer govern them.
	HarnessReadPaths []string
	OpenCodeControl  *TclaudeLayerOpenCodeControl
	// NetworkEngine is the resolved engine selection for this launch. See the
	// contract field of the same name; production callers leave it unset until
	// the selection surface exists.
	NetworkEngine sandboxpolicy.NetworkEngine
	// DarwinRouteSlots is populated only by the route-capable Darwin launch
	// seam. Registry authority and leases remain in agentd.
	DarwinRouteSlots       []int
	DarwinRouteReservation *DarwinRouteSlotReservation
	RouteHelper            *TclaudeLayerRouteHelper
}

func validateTclaudeLayerRouteHelper(effective sandboxpolicy.EffectiveProfile, helper *TclaudeLayerRouteHelper) error {
	if helper == nil {
		return nil
	}
	if helper.ProxyOnly {
		if runtime.GOOS != "darwin" {
			return fmt.Errorf("darwin route proxy authority is unavailable on %s", runtime.GOOS)
		}
	} else if runtime.GOOS != "linux" {
		return fmt.Errorf("linux group-route helper is unavailable on %s", runtime.GOOS)
	}
	if strings.TrimSpace(helper.SocketPath) == "" || !filepath.IsAbs(filepath.Clean(helper.SocketPath)) {
		return fmt.Errorf("route helper agentd socket path must be absolute")
	}
	if helper.BinaryPath != "" && !filepath.IsAbs(filepath.Clean(helper.BinaryPath)) {
		return fmt.Errorf("route helper binary path must be absolute")
	}
	if strings.TrimSpace(helper.AgentID) == "" || (helper.ProxyOnly && strings.TrimSpace(helper.ConvID) == "") || strings.TrimSpace(helper.LaunchGeneration) == "" || strings.TrimSpace(helper.HandoffSocketPath) == "" || !filepath.IsAbs(filepath.Clean(helper.HandoffSocketPath)) {
		return fmt.Errorf("route helper launch identity is incomplete")
	}
	if len(helper.GroupIDs) == 0 {
		return fmt.Errorf("route helper requires at least one explicit group id")
	}
	seen := make(map[int64]struct{}, len(helper.GroupIDs))
	for _, groupID := range helper.GroupIDs {
		if groupID < 0 {
			return fmt.Errorf("route helper selector must be a positive group id or zero for host-only discovery")
		}
		if _, exists := seen[groupID]; exists {
			return fmt.Errorf("route helper group id %d is duplicated", groupID)
		}
		seen[groupID] = struct{}{}
	}
	posture, err := TclaudeLayerNetworkPosture(effective)
	if err != nil {
		return fmt.Errorf("resolve route helper network posture: %w", err)
	}
	if posture == sandboxpolicy.NetworkHostOpen {
		return fmt.Errorf("route helper requires a private network namespace in tclaude’s sandbox; host-open launches cannot establish a publisher-local target claim")
	}
	return nil
}

// tclaudeLayerContractNetworkEngine derives the launch contract's engine from
// the ONE place that composes it: the effective profile's resolved network
// axis. A caller that also names an engine is not merged with, it is checked
// against — the profile is the authority, and a disagreement means the caller
// is about to launch something the operator did not author.
//
// Deriving here rather than at each construction site is deliberate. A launch
// path that forgot to copy the field would otherwise silently run pre-engine
// behavior for a profile that authored an engine, which is exactly the
// disclosure-does-not-match-launch failure the selection surface exists to
// prevent; there is no site left that can forget.
func tclaudeLayerContractNetworkEngine(
	effective sandboxpolicy.EffectiveProfile,
	input TclaudeLayerLaunchInput,
) (sandboxpolicy.NetworkEngine, error) {
	if err := sandboxpolicy.ValidateNetworkEngine(input.NetworkEngine); err != nil {
		return sandboxpolicy.NetworkEngineUnset, err
	}
	axes, err := sandboxpolicy.PlannedEffectiveAccessAxes(effective)
	if err != nil {
		return sandboxpolicy.NetworkEngineUnset, err
	}
	authored := axes.Network.Engine
	if err := sandboxpolicy.ValidateNetworkEngine(authored); err != nil {
		return sandboxpolicy.NetworkEngineUnset, err
	}
	if input.NetworkEngine != sandboxpolicy.NetworkEngineUnset &&
		input.NetworkEngine != authored {
		return sandboxpolicy.NetworkEngineUnset, fmt.Errorf(
			"tclaude’s sandbox launch names network filtering engine %q but the effective sandbox profile authors %q",
			input.NetworkEngine, authored,
		)
	}
	return authored, nil
}

// TclaudeLayerNetworkPosture derives the launch posture after applying any
// persisted per-rule degradation notices. Access lists and default-allow
// denies intentionally have no legacy network_access spelling, so launch and
// resume consumers must not inspect that compatibility field alone.
func TclaudeLayerNetworkPosture(
	effective sandboxpolicy.EffectiveProfile,
) (sandboxpolicy.NetworkPosture, error) {
	axes, err := sandboxpolicy.PlannedEffectiveAccessAxes(effective)
	if err != nil {
		return sandboxpolicy.NetworkHostOpen, err
	}
	return sandboxpolicy.NetworkPostureForRules(axes.Network)
}

// TclaudeLayerNetworkEngine reports the filtering engine a resolved profile
// DEPLOYS, from the same planned axes TclaudeLayerNetworkPosture reads.
//
// It is the resume path's route to the answer the spawn and launch paths get
// from their own axes. Without it a resumed launch would re-derive the floor
// from the posture alone, probe the packet gateway's prerequisites for a launch
// that calls neither pasta nor nft, and record the packet gateway's boundary
// sentence for a session running behind a proxy.
func TclaudeLayerNetworkEngine(
	effective sandboxpolicy.EffectiveProfile,
) (sandboxpolicy.NetworkEngine, error) {
	axes, err := sandboxpolicy.PlannedEffectiveAccessAxes(effective)
	if err != nil {
		return sandboxpolicy.NetworkEngineUnset, err
	}
	return sandboxpolicy.DeployedNetworkEngineForRules(axes.Network)
}

// BuildTclaudeLayerLaunchSpec freezes the launch-active filesystem rows, then
// constructs the exact launch contract the outer
// renderer consumes. Callers may persist the result and re-render it later
// without consulting launch-time UI or profile-registry state.
func BuildTclaudeLayerLaunchSpec(input TclaudeLayerLaunchInput) (TclaudeLayerLaunchSpec, error) {
	if err := ValidateDarwinRouteSlots(input.DarwinRouteSlots); err != nil {
		return TclaudeLayerLaunchSpec{}, err
	}
	if input.DarwinRouteReservation != nil && !slices.Equal(input.DarwinRouteSlots, input.DarwinRouteReservation.Slots()) {
		return TclaudeLayerLaunchSpec{}, fmt.Errorf("darwin route reservation does not match launch slots")
	}
	cwd := CanonicalSandboxPath(input.Cwd)
	if cwd == "" {
		return TclaudeLayerLaunchSpec{}, fmt.Errorf("tclaude’s sandbox launch cwd %q is not an absolute canonical path", input.Cwd)
	}
	effective := sandboxpolicy.EffectiveProfile{}
	if input.Snapshot != nil {
		effective = input.Snapshot.Effective
		effective.Environment = sandboxpolicy.EnvironmentForLaunch(input.Snapshot)
		filesystem, err := sandboxpolicy.FilesystemForLaunch(effective)
		if err != nil {
			return TclaudeLayerLaunchSpec{}, fmt.Errorf("freeze tclaude’s sandbox filesystem: %w", err)
		}
		effective.Filesystem = filesystem
	}
	if err := validateTclaudeLayerRouteHelper(effective, input.RouteHelper); err != nil {
		return TclaudeLayerLaunchSpec{}, err
	}
	profileFilesystem := append([]sandboxpolicy.FilesystemGrant(nil), effective.Filesystem...)
	gitWriteDirs := RepositoryDirs(profileFilesystem, cwd, input.GitWriteDirs)
	launchContractReadDirs := sandboxLaunchContractReadDirsForEffective(
		effective, append([]string{cwd}, gitWriteDirs...)...)
	launchWriteDirs := append(gitWriteDirs,
		sandboxDirsForEffective(effective, sandboxpolicy.AccessWrite)...)
	launchWriteDirs = AppendUniqueDir(launchWriteDirs, cwd)
	launchReadDirs := append(
		sandboxDirsForEffective(effective, sandboxpolicy.AccessRead),
		launchContractReadDirs...,
	)
	launchReadDirs = append(launchReadDirs, input.HarnessReadPaths...)
	launchDenyDirs := sandboxDirsForEffective(effective, sandboxpolicy.AccessDeny)
	remappedGrants := remappedGrantsForEffective(effective)
	var err error
	stateRoot := strings.TrimSpace(input.StateRoot)
	if stateRoot == "" {
		stateRoot, err = TclaudeLayerHarnessStateRoot(input.HarnessName)
		if err != nil {
			return TclaudeLayerLaunchSpec{}, err
		}
	}
	stateRoot, err = canonicalTclaudeLayerStatePath(stateRoot)
	if err != nil {
		return TclaudeLayerLaunchSpec{}, fmt.Errorf(
			"resolve tclaude’s sandbox harness state root: %w", err)
	}
	contractWriteDirs := append(append([]string(nil), gitWriteDirs...), cwd)
	// Harness-required paths are declared, not wired: each harness's catalog
	// (Copilot's TCL-975 baseline, OpenCode's state layout) resolves to typed
	// requirement rows, and one shared fold translates every row into the
	// contract buckets. Catalog refusals ride along unchanged — a
	// COPILOT_HOME pointed at $HOME or an agentd socket inside
	// ~/.tclaude/data fails the launch here rather than becoming a mount
	// rule — and the fold's kind invariants guarantee a socket or file can
	// never reach the buckets that directory preparation materializes.
	requirements, err := tclaudeLayerHarnessRequirements(input, cwd, stateRoot)
	if err != nil {
		return TclaudeLayerLaunchSpec{}, err
	}
	buckets, err := foldTclaudeLayerRequirements(stateRoot, requirements)
	if err != nil {
		return TclaudeLayerLaunchSpec{}, err
	}
	stateDirs := buckets.StateDirs
	readOnlyStateDirs := buckets.ReadOnlyStateDirs
	contractWriteDirs = append(contractWriteDirs, buckets.ContractWriteDirs...)
	launchReadDirs = append(launchReadDirs, buckets.LaunchReadDirs...)
	for _, dir := range buckets.LaunchWriteDirs {
		launchWriteDirs = AppendUniqueDir(launchWriteDirs, dir)
	}
	// The harness-config floor rides in as ordinary read grants so the same
	// most-specific-wins ordering, constructed-root renderer, and Seatbelt
	// translation govern it — there is no second enforcement path to keep in
	// step. It is derived from the OPERATOR-AUTHORED rows (profileFilesystem),
	// not the contract-flattened set, so a launch-contract write cannot read as
	// an operator opting a surface back out.
	floorEntries, err := harnessConfigFloorPaths(
		input.HarnessName, stateRoot, effective.HarnessConfig, profileFilesystem)
	if err != nil {
		return TclaudeLayerLaunchSpec{}, err
	}
	var floorPaths, floorDirs, floorEmptyFiles []string
	for _, entry := range floorEntries {
		floorPaths = append(floorPaths, entry.Path)
		if entry.IsDir {
			floorDirs = append(floorDirs, entry.Path)
		}
		if entry.EmptyIsAbsent {
			floorEmptyFiles = append(floorEmptyFiles, entry.Path)
		}
		launchReadDirs = append(launchReadDirs, entry.Path)
	}
	// GrantsFromDirs flattens the launch-composed policy back into bare paths,
	// which can only express same-path rules. Remapped grants are therefore
	// carried around it and re-attached: they occupy their own sandbox paths, so
	// they never fold with a contract dir, and dropping them here would silently
	// launch without the mount the operator authored.
	// The launch's own reopens, harness state included, may not fall under the
	// spawn-time deny overlay: it covers each path's whole subtree.
	if input.Snapshot != nil {
		if err := sandboxpolicy.ValidateDenyOverlayHeld(input.Snapshot.DenyOverlay,
			launchReadDirs, launchWriteDirs, contractWriteDirs, stateDirs, readOnlyStateDirs); err != nil {
			return TclaudeLayerLaunchSpec{}, err
		}
	}
	effective.Filesystem = append(
		sandboxpolicy.GrantsFromDirs(launchReadDirs, launchWriteDirs, launchDenyDirs),
		remappedGrants...)
	agentDirectoryNames := make(map[string]bool, len(effective.AgentDirectories))
	for _, name := range effective.AgentDirectories {
		agentDirectoryNames[name] = true
	}
	for _, entry := range effective.Environment {
		if agentDirectoryNames[entry.Name] {
			contractWriteDirs = append(contractWriteDirs, entry.Value)
		}
	}
	// After the agent directories are in contractWriteDirs, not before: they are
	// launch-required in exactly the same way, and a mount shadowing one would
	// otherwise slip past the named refusal and silently hide it.
	contractGuestDirs := append(
		append(
			append(append([]string(nil), contractWriteDirs...), launchContractReadDirs...),
			input.HarnessReadPaths...,
		),
		agentipc.CanonicalSocketDir(), agentipc.CanonicalSocketPath(),
	)
	if err := validateRemappedGuestPathsAgainstContract(
		remappedGrants, contractGuestDirs,
	); err != nil {
		return TclaudeLayerLaunchSpec{}, err
	}
	// A tmpfs shadows exactly as a remapped mount does, and it is the more
	// likely mistake of the two: an operator reaching for scratch space at
	// ~/.codex or at the workspace itself would mount an empty filesystem over
	// the harness's own state and lose it for the life of the launch. The
	// protected-root wall in normalizeTmpfs does not cover this — the launch
	// contract's paths are not protected roots — so the refusal belongs here,
	// where the contract is known.
	if err := validateTmpfsPathsAgainstContract(
		effective.Tmpfs, contractGuestDirs,
	); err != nil {
		return TclaudeLayerLaunchSpec{}, err
	}
	contract := TclaudeLayerLaunchContract{
		HarnessName:                  input.HarnessName,
		StateRoot:                    stateRoot,
		StateDirs:                    stateDirs,
		ReadOnlyStateDirs:            readOnlyStateDirs,
		HarnessConfigFloor:           floorPaths,
		HarnessConfigFloorDirs:       floorDirs,
		HarnessConfigFloorEmptyFiles: floorEmptyFiles,
		Environment:                  append([]sandboxpolicy.EnvironmentEntry(nil), input.Environment...),
		FinalHideDirs:                append([]string(nil), input.FinalHideDirs...),
		ReadOnlyBinds:                append([]TclaudeLayerReadOnlyBind(nil), input.ReadOnlyBinds...),
		WriteDirs:                    contractWriteDirs,
		ProfileFilesystem:            profileFilesystem,
		OpenCodeControl:              input.OpenCodeControl,
		DarwinRouteSlots:             append([]int(nil), input.DarwinRouteSlots...),
		DarwinRouteReservation:       input.DarwinRouteReservation,
	}
	contract.NetworkEngine, err = tclaudeLayerContractNetworkEngine(effective, input)
	if err != nil {
		return TclaudeLayerLaunchSpec{}, err
	}
	if input.RouteHelper != nil {
		routeHelper := *input.RouteHelper
		routeHelper.GroupIDs = append([]int64(nil), input.RouteHelper.GroupIDs...)
		contract.RouteHelper = &routeHelper
		if binaryPath := filepath.Clean(strings.TrimSpace(routeHelper.BinaryPath)); binaryPath != "." && binaryPath != "" {
			if info, statErr := os.Stat(binaryPath); statErr != nil || !info.Mode().IsRegular() {
				if statErr == nil {
					statErr = errors.New("not a regular file")
				}
				return TclaudeLayerLaunchSpec{}, fmt.Errorf("route helper binary %q is unavailable: %w", binaryPath, statErr)
			}
			contract.ReadOnlyBinds = append(contract.ReadOnlyBinds, TclaudeLayerReadOnlyBind{Source: binaryPath, Target: binaryPath})
		}
	}
	if input.Snapshot != nil && input.Snapshot.UnixSocketMaterialization != nil {
		paths := append([]string(nil), input.Snapshot.UnixSocketMaterialization.Paths...)
		contract.MaterializedUnixSocketPaths = &paths
	}
	privateWriteDirs, err := cleanTclaudeLayerPrivateWriteDirs(input.PrivateWriteDirs)
	if err != nil {
		return TclaudeLayerLaunchSpec{}, err
	}
	contract.PrivateWriteDirs = privateWriteDirs
	phase0WriteDirs, err := tclaudeLayerPhase0WriteDirs(contract, effective)
	if err != nil {
		return TclaudeLayerLaunchSpec{}, err
	}
	contract.StateRoot = phase0WriteDirs[0]
	contract.WriteDirs = append([]string(nil), phase0WriteDirs[1:]...)
	version := TclaudeLayerLaunchSpecVersion
	if contract.OpenCodeControl != nil {
		version = TclaudeLayerUnixRelaySpecVersion
	}
	return TclaudeLayerLaunchSpec{
		Version:   version,
		Effective: effective,
		Contract:  contract,
	}, nil
}

// CanonicalTclaudeLayerGeneratedPath freezes a daemon-owned path even when its
// leaf does not exist yet. Generated paths bypass the authored-profile
// protected root check because the daemon-final contract deliberately re-closes
// those roots; they still need the same stable parent identity on replay.
//
// Persisted-spec consumers must use this same identity function when
// recognizing generated contract rows, rather than comparing textual paths
// that can differ through a supported symlinked HOME.
func CanonicalTclaudeLayerGeneratedPath(path string) string {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "." || !filepath.IsAbs(path) {
		return ""
	}
	ancestor := path
	var suffix []string
	for {
		if _, err := os.Lstat(ancestor); err == nil {
			resolved, resolveErr := filepath.EvalSymlinks(ancestor)
			if resolveErr != nil {
				return path
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Clean(resolved)
		} else if !os.IsNotExist(err) {
			return path
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return path
		}
		suffix = append(suffix, filepath.Base(ancestor))
		ancestor = parent
	}
}

// validateTclaudeLayerFilteredPolicy proves the compiled policy is one the
// engine this plan deploys can actually enforce, before any namespace is built.
//
// Each engine is asked in its own vocabulary, and only its own: the packet
// gateway must be able to render its nftables policy, and the proxy must be
// able to compile its evaluator. Asking the proxy engine for an nft rendering
// would refuse launches over a limitation of a mechanism that is not running,
// and asking neither would let an unenforceable policy reach the floor.
func validateTclaudeLayerFilteredPolicy(plan sandboxpolicy.MountPlan) error {
	if plan.FilteredNetwork == nil {
		return fmt.Errorf("filtered network posture has no compiled gateway policy")
	}
	if tclaudeLayerPlanDeploysProxy(plan) {
		if _, err := sandboxproxy.NewEvaluatorFromRuleSet(
			*plan.FilteredNetwork); err != nil {
			return fmt.Errorf("validate filtered network proxy policy: %w", err)
		}
		return nil
	}
	if _, err := sandboxpolicy.RenderFilteredNetworkNFT(*plan.FilteredNetwork); err != nil {
		return fmt.Errorf("validate filtered network gateway policy: %w", err)
	}
	return nil
}

// TclaudeLayerFloorPosture maps a network posture and the engine deployed for
// it onto the bubblewrap floor the launch actually builds.
//
// The proxy engine's floor IS the isolated posture's construction — empty
// network namespace, PID namespace, constructed root, agentd socket allowlisted
// — and the mapping says so once, here, instead of adding a parallel case to
// every switch that builds, probes, or describes a floor. That is the whole of
// "reuse NetworkIsolatedWithAgentd unchanged": the packet posture's user
// namespace, uid-0 mapping, capability grants, nft policy, resolver reopen and
// pasta prerequisites are not skipped by a flag, they are never reached.
func TclaudeLayerFloorPosture(
	posture sandboxpolicy.NetworkPosture,
	engine sandboxpolicy.NetworkEngine,
) sandboxpolicy.NetworkPosture {
	if posture == sandboxpolicy.NetworkFiltered &&
		engine == sandboxpolicy.NetworkEngineProxy {
		return sandboxpolicy.NetworkIsolatedWithAgentd
	}
	return posture
}

// tclaudeLayerPlanFloorPosture is TclaudeLayerFloorPosture for a rendered plan.
func tclaudeLayerPlanFloorPosture(
	plan sandboxpolicy.MountPlan,
) sandboxpolicy.NetworkPosture {
	return TclaudeLayerFloorPosture(plan.NetworkPosture, plan.NetworkEngine)
}

// TclaudeLayerDeploysProxy reports whether a launch at this posture and engine
// runs the host-side filtering proxy. Both halves are required and neither is
// sufficient: a filtered posture under the packet engine runs pasta and nft
// instead, and a proxy engine on a policy that widened away from filtered runs
// no filtering at all.
//
// It is exported because a disclosure ABOUT the proxy must be emitted on
// exactly the launches that deploy one, and answering that question a second
// way is how a notice ends up describing a launch that never happened.
func TclaudeLayerDeploysProxy(
	posture sandboxpolicy.NetworkPosture,
	engine sandboxpolicy.NetworkEngine,
) bool {
	return posture == sandboxpolicy.NetworkFiltered &&
		engine == sandboxpolicy.NetworkEngineProxy
}

// tclaudeLayerPlanDeploysProxy reports whether this plan runs the host-side
// filtering proxy. It reads the engine the plan already resolved rather than
// re-deciding it, so the launch and any preview answer from one predicate.
func tclaudeLayerPlanDeploysProxy(plan sandboxpolicy.MountPlan) bool {
	return TclaudeLayerDeploysProxy(plan.NetworkPosture, plan.NetworkEngine)
}

// ResolveTclaudeLayerForEngine verifies the host capability for a launch whose
// filtering engine is already resolved. The engine can only make the floor
// LESS demanding — the proxy floor needs no user namespace, capabilities, nft
// or pasta — so probing the mapped floor is the honest prerequisite check
// rather than a relaxed one.
func ResolveTclaudeLayerForEngine(
	posture sandboxpolicy.NetworkPosture,
	root sandboxpolicy.RootPosture,
	engine sandboxpolicy.NetworkEngine,
) (string, harness.LaunchOSSandbox, error) {
	return resolveTclaudeLayerForEngine(ResolveTclaudeLayer, posture, root, engine)
}

// ResolveTclaudeLayerForEngineWithIdentity is retained for callers compiled
// against the former identity selection. Packet filtering now always probes
// and launches with the caller identity, regardless of the legacy argument.
func ResolveTclaudeLayerForEngineWithIdentity(
	posture sandboxpolicy.NetworkPosture,
	root sandboxpolicy.RootPosture,
	engine sandboxpolicy.NetworkEngine,
	preserveCallerIdentity bool,
) (string, harness.LaunchOSSandbox, error) {
	return resolveTclaudeLayerForEngine(
		ResolveTclaudeLayer, posture, root, engine, preserveCallerIdentity)
}

// ResolveTclaudeLayerServerForEngine is ResolveTclaudeLayerForEngine for the
// non-interactive server boundary. It exists so a server-boundary harness
// reaches the proxy floor through the same mapping an interactive one does: a
// launch that resolved the packet floor's prerequisites here would refuse a
// proxy-engine profile on a host that will never run pasta.
func ResolveTclaudeLayerServerForEngine(
	posture sandboxpolicy.NetworkPosture,
	root sandboxpolicy.RootPosture,
	engine sandboxpolicy.NetworkEngine,
) (string, harness.LaunchOSSandbox, error) {
	return resolveTclaudeLayerForEngine(ResolveTclaudeLayerServer, posture, root, engine)
}

// ResolveTclaudeLayerServerForEngineWithIdentity is the non-interactive twin
// of ResolveTclaudeLayerForEngineWithIdentity.
func ResolveTclaudeLayerServerForEngineWithIdentity(
	posture sandboxpolicy.NetworkPosture,
	root sandboxpolicy.RootPosture,
	engine sandboxpolicy.NetworkEngine,
	preserveCallerIdentity bool,
) (string, harness.LaunchOSSandbox, error) {
	return resolveTclaudeLayerForEngine(
		ResolveTclaudeLayerServer, posture, root, engine, preserveCallerIdentity)
}

func resolveTclaudeLayerForEngine(
	resolve func(sandboxpolicy.NetworkPosture, sandboxpolicy.RootPosture, ...bool) (
		string, harness.LaunchOSSandbox, error),
	posture sandboxpolicy.NetworkPosture,
	root sandboxpolicy.RootPosture,
	engine sandboxpolicy.NetworkEngine,
	_ ...bool,
) (string, harness.LaunchOSSandbox, error) {
	floor := TclaudeLayerFloorPosture(posture, engine)
	preserve := floor == sandboxpolicy.NetworkFiltered
	binary, sandbox, err := resolve(floor, root, preserve)
	if err != nil {
		return "", sandbox, err
	}
	if floor != posture {
		sandbox = tclaudeLayerProxyLaunchOSSandbox()
	}
	return binary, sandbox, nil
}

// tclaudeLayerProxyLaunchOSSandbox names the mechanism a proxy-engine launch
// actually runs. Disclosure must never inherit the isolated posture's sentence
// just because the floor is shared: the floor is the same, what runs on top of
// it is not.
func tclaudeLayerProxyLaunchOSSandbox() harness.LaunchOSSandbox {
	return harness.LaunchOSSandbox{
		State: "on",
		Source: "tclaude-layer (bubblewrap; filtered network via supervised " +
			"loopback filtering proxy; isolated PIDs; constructed root; " +
			"agentd socket allowlisted)",
		FilteredNetwork: true,
	}
}

// ResolveTclaudeLayer verifies the host capability before a launch is
// committed. Callers record the returned verdict even when verification fails.
//
// Both postures are required because since TCL-798 they are independent: a
// constructed root under the host network namespace needs a PID namespace the
// plain host-open probe never exercised.
func ResolveTclaudeLayer(
	posture sandboxpolicy.NetworkPosture,
	root sandboxpolicy.RootPosture,
	preserveCallerIdentity ...bool,
) (string, harness.LaunchOSSandbox, error) {
	binary, err := resolveBwrapBinary(posture, root, preserveCallerIdentity...)
	if err != nil {
		return "", harness.LaunchOSSandbox{
			State:  "off",
			Source: "tclaude-layer unavailable",
		}, err
	}
	return binary, TclaudeLayerLaunchOSSandbox(posture, root, preserveCallerIdentity...), nil
}

// ResolveTclaudeLayerServer verifies the host capability needed by a
// non-interactive server boundary. Unlike ResolveTclaudeLayer, it does not
// require terminal-resize relay support that the server renderer never uses.
func ResolveTclaudeLayerServer(
	posture sandboxpolicy.NetworkPosture,
	root sandboxpolicy.RootPosture,
	preserveCallerIdentity ...bool,
) (string, harness.LaunchOSSandbox, error) {
	binary, err := resolveBwrapServerBinary(posture, root, preserveCallerIdentity...)
	if err != nil {
		return "", harness.LaunchOSSandbox{
			State:  "off",
			Source: "tclaude-layer unavailable",
		}, err
	}
	return binary, TclaudeLayerLaunchOSSandbox(posture, root, preserveCallerIdentity...), nil
}

// TclaudeLayerHostAvailability reports whether THIS HOST can create the
// interactive tclaude-layer boundary: bubblewrap plus its terminal relay on
// Linux, or Seatbelt on macOS. nil means available. The returned error names
// the concrete missing capability. Relay-free server callers use
// TclaudeLayerServerHostAvailability instead.
//
// It shares one predicate with the launch boundary — both call
// resolveBwrapBinary — so a pre-flight answer can never disagree with the
// refusal that actually decides. What differs is only the posture, and
// deliberately: this probes the LEAST demanding posture (host-open), because
// the posture a launch really uses derives from the resolved sandbox profile's
// network_access, and isolated-with-agentd needs strictly more (network + PID
// namespaces). So a nil result here rules out an obviously-doomed launch; it
// never claims an isolated launch will succeed. The posture-exact check at the
// launch boundary remains the authority.
//
// Callers that REFUSE on this answer must call it live rather than caching:
// an operator who has just installed bwrap must not be refused by a stale
// negative. Caching is for disclosure only. See TCL-769.
func TclaudeLayerHostAvailability() error {
	_, err := resolveBwrapBinary(
		sandboxpolicy.NetworkHostOpen, sandboxpolicy.RootHostInherited)
	return err
}

// ErrBwrapNamespaces marks a refusal of TclaudeLayerHostAvailability where a
// trusted bubblewrap ran and couldn't create its namespaces.
var ErrBwrapNamespaces = errors.New("unprivileged user namespaces may be unavailable")

// TclaudeLayerServerHostAvailability reports whether this host can create the
// non-interactive server boundary, without imposing interactive relay
// capabilities on a topology that has no terminal.
func TclaudeLayerServerHostAvailability() error {
	_, err := resolveBwrapServerBinary(
		sandboxpolicy.NetworkHostOpen, sandboxpolicy.RootHostInherited)
	return err
}

// TclaudeLayerHostToolingPresence reports whether the tclaude-layer's required
// TOOLING IS INSTALLED — bubblewrap on PATH (Linux) or /usr/bin/sandbox-exec
// (macOS) — WITHOUT executing any of it.
//
// This is a strictly weaker question than TclaudeLayerHostAvailability, and it
// exists for one reason: the availability predicate EXECUTES the sandbox engine
// (Linux forks bwrap to build a throwaway namespace; macOS runs sandbox-exec),
// and the dashboard was asking it on a 2-second poll. A disclosure surface does
// not need a live namespace to tell an operator "bubblewrap is not installed",
// which is the actionable half of the answer and the only half a poll can
// afford.
//
// nil therefore means INSTALLED, never WORKING. A host with bwrap present but
// unprivileged user namespaces disabled answers nil here and still fails the
// launch — correctly, because the launch runs the full posture-exact probe.
// Nothing that REFUSES may call this; see TclaudeLayerHostAvailability.
func TclaudeLayerHostToolingPresence() error {
	return tclaudeLayerToolingPresence(true)
}

// TclaudeLayerServerHostToolingPresence is the relay-free server sibling: same
// installed-not-working semantics, minus the interactive terminal-relay
// capability an unattended server boundary never needs.
func TclaudeLayerServerHostToolingPresence() error {
	return tclaudeLayerToolingPresence(false)
}

// FilteredNetworkPrerequisite is the live control-plane result for the Linux
// filtered gateway. Detected does not itself mean NetworkList is enforced:
// the exact launch remains gated on policy installation and gateway readiness.
type FilteredNetworkPrerequisite struct {
	Detected bool   `json:"detected"`
	Detail   string `json:"detail"`
}

// ProbeFilteredNetworkPrerequisite checks the exact host building blocks named
// by the filtered-network design. Every prerequisite it names is re-read on
// each call, so a resolved launch cannot carry a stale answer after the
// operator installs or removes one.
//
// One qualification since TCL-1204: the bubblewrap namespace half of this
// answer runs through the launch-context probe, which memoises a PASSING
// posture for bwrapProbeMemoTTL within one tmux server's life. A negative is
// never memoised, so installing a prerequisite still takes effect on the next
// call; removing one can be reported as still-detected for up to that window.
func ProbeFilteredNetworkPrerequisite() FilteredNetworkPrerequisite {
	return probeFilteredNetworkPrerequisite()
}

// ValidateFilteredNetworkHarnessSupport is the harness activation seam. All
// currently registered tclaude-layer harnesses consume the Linux filtered
// gateway; provider-specific model transport remains independently fail-closed.
//
// Ordinary filtered rules retain the historical widen-and-disclose behavior
// when the gateway is unavailable. An explicitly private namespace is
// different: its topology is the policy, so falling back to host networking
// would violate the operator's selection. Refuse it here, where the exact live
// probe detail is still available, rather than later in the capability table
// after that result has been reduced to a boolean.
func ValidateFilteredNetworkHarnessSupport(
	_ *harness.Harness,
	_ sandboxpolicy.Implementation,
	axes sandboxpolicy.ResolvedAxes,
	probe FilteredNetworkPrerequisite,
) error {
	if axes.Network.Namespace == sandboxpolicy.NetworkNamespacePrivate &&
		!probe.Detected {
		detail := strings.TrimSpace(probe.Detail)
		if detail == "" {
			detail = "the prerequisite probe returned no detail"
		}
		return fmt.Errorf(
			"network.namespace %q requires the Linux private-network prerequisites: %s",
			axes.Network.Namespace, detail)
	}
	return nil
}

// LaunchWhy is persisted in the resolved snapshot and therefore reaches both
// launch notes/warnings and the dashboard badge.
func (p FilteredNetworkPrerequisite) LaunchWhy(enforcing bool) string {
	if p.Detected && enforcing {
		return "filtered-network prerequisite probe: detected (" + p.Detail +
			"); launch remains gated on atomic nft policy installation before the supervised pasta route becomes available"
	}
	if p.Detected {
		return "filtered-network prerequisite probe: detected (" + p.Detail +
			"); this launch cannot consume the filtered network rules, so they remain unenforced and outbound remains open"
	}
	return "filtered-network prerequisite probe: unavailable (" + p.Detail +
		"); the filtered network rules remain unenforced and outbound remains open"
}

// FilteredNetworkPrerequisiteNotice turns one exact live probe result into the
// durable disclosure shared by agentd's resolved-launch response and the
// session boundary's final persisted snapshot.
func FilteredNetworkPrerequisiteNotice(
	probe FilteredNetworkPrerequisite,
	enforcing bool,
) sandboxpolicy.AccessNotice {
	effect := sandboxpolicy.AccessNoticeEffectNotEnforced
	if probe.Detected && enforcing {
		effect = sandboxpolicy.AccessNoticeEffectLaunchGated
	}
	return sandboxpolicy.AccessNotice{
		Class:  sandboxpolicy.AccessNoticeClassDegradation,
		Axis:   "network",
		Reason: sandboxpolicy.AccessNoticeReasonFilteredPrerequisite,
		Effect: effect,
		Detail: probe.LaunchWhy(enforcing),
	}
}

// ProxyEngineFloorApplies reports whether this policy's filtered posture is
// carried by the PROXY engine's floor rather than the packet gateway's.
//
// It is the one predicate every surface that must tell the two floors apart
// asks — the spawn guard's posture gate, the session boundary's posture gate,
// and the pasta/nft prerequisite disclosure below. The proxy floor reaches the
// isolated posture's plain unshare and has none of the packet gateway's
// prerequisites (§2.5): no pasta, no nft, no CAP_NET_ADMIN, no port-53 broker.
// Its own spawn-time gate is bubblewrap plus pidfd, which the posture-exact
// resolve at the launch boundary already probes, so this predicate decides
// WHICH gate runs rather than duplicating either one.
//
// An unresolvable engine answers false — the packet answer. Failing to resolve
// the engine is not evidence that a proxy is deployed, and the packet branch is
// the one that probes MORE and discloses MORE, so an unresolvable policy is
// gated and disclosed rather than quietly admitted through the cheaper floor.
func ProxyEngineFloorApplies(network sandboxpolicy.NetworkRules) bool {
	engine, err := sandboxpolicy.DeployedNetworkEngineForRules(network)
	return err == nil && engine == sandboxpolicy.NetworkEngineProxy
}

// FilteredNetworkPrerequisiteNoticeApplies reports whether the packet
// gateway's pasta/nft prerequisite disclosure describes THIS policy's launch.
//
// The probe behind that notice is the packet gateway's, so disclosing it under
// the proxy engine would name a launch gate that does not gate this launch —
// and a failing pasta on a host that will never call pasta would read as the
// reason the rules are not enforced.
//
// It is exported because the notice is appended from two launch surfaces — the
// session boundary and the daemon spawn guard — and a gate applied at only one
// of them would let the two disagree about the same profile. It is the exact
// complement of ProxyEngineFloorApplies rather than a second derivation, so the
// disclosure and the gate can never answer differently.
func FilteredNetworkPrerequisiteNoticeApplies(
	network sandboxpolicy.NetworkRules,
) bool {
	return !ProxyEngineFloorApplies(network)
}

func appendFilteredNetworkPrerequisiteNotice(
	notices []sandboxpolicy.AccessNotice,
	outerLayer bool,
	network sandboxpolicy.NetworkRules,
	enforcing bool,
	probe func() FilteredNetworkPrerequisite,
) []sandboxpolicy.AccessNotice {
	posture, err := sandboxpolicy.NetworkPostureForRules(network)
	if !outerLayer || err != nil || posture != sandboxpolicy.NetworkFiltered {
		return notices
	}
	if !FilteredNetworkPrerequisiteNoticeApplies(network) {
		return notices
	}
	return append(notices, FilteredNetworkPrerequisiteNotice(probe(), enforcing))
}

// TclaudeLayerLaunchOSSandbox records the resolved platform/posture boundary.
// Partial host-open implementations stay visibly unverified; a constructed
// isolated root can report the stronger boundary it actually enforces.
func TclaudeLayerLaunchOSSandbox(
	posture sandboxpolicy.NetworkPosture,
	root sandboxpolicy.RootPosture,
	_ ...bool,
) harness.LaunchOSSandbox {
	resolved := tclaudeLayerLaunchOSSandbox(posture, root)
	if runtime.GOOS == "linux" && posture == sandboxpolicy.NetworkFiltered {
		resolved.Source += "; harness preserves invoking numeric UID/GID"
	}
	return resolved
}

// TclaudeLayerLaunchOSSandboxForEngine is TclaudeLayerLaunchOSSandbox for a
// launch whose filtering engine is known. A filtered posture carried by the
// proxy engine runs no pasta, no nft and no DNS broker, so it must not be
// described with the packet gateway's sentence — the badge and the persisted
// record are read as statements about the mechanism this launch runs.
func TclaudeLayerLaunchOSSandboxForEngine(
	posture sandboxpolicy.NetworkPosture,
	root sandboxpolicy.RootPosture,
	engine sandboxpolicy.NetworkEngine,
	preserveCallerIdentity ...bool,
) harness.LaunchOSSandbox {
	if TclaudeLayerFloorPosture(posture, engine) != posture {
		return tclaudeLayerProxyLaunchOSSandbox()
	}
	return TclaudeLayerLaunchOSSandbox(posture, root, preserveCallerIdentity...)
}

// TclaudeLayerLaunchOSSandboxForHarness describes the actual process boundary.
// OpenCode's attach TUI is deliberately outside the wall; its agentd-owned
// server is the process that executes tools and is the component we confine.
//
// The engine is taken rather than re-derived because the boundary sentence must
// name the mechanism this launch RUNS. A filtered posture carried by the proxy
// engine runs no pasta, no nft and no DNS broker, so inheriting the packet
// gateway's sentence for it would be a disclosure that does not match the
// rendered surface — the same failure the floor mapping exists to prevent.
func TclaudeLayerLaunchOSSandboxForHarness(
	harnessName string,
	posture sandboxpolicy.NetworkPosture,
	root sandboxpolicy.RootPosture,
	engine sandboxpolicy.NetworkEngine,
	preserveCallerIdentity ...bool,
) harness.LaunchOSSandbox {
	resolved := TclaudeLayerLaunchOSSandboxForEngine(
		posture, root, engine, preserveCallerIdentity...)
	if harnessName == harness.OpenCodeName {
		if posture == sandboxpolicy.NetworkFiltered {
			resolved.Source += "; OpenCode tool-executing server confined; " +
				"attach client outside boundary over authenticated Unix relay"
			return resolved
		}
		return tclaudeLayerOpenCodeLaunchOSSandbox()
	}
	return resolved
}

// TclaudeLayerRootPosture answers the TCL-798 question for one launch: does it
// build its own filesystem root? It exists so the surfaces that must agree
// about the boundary — the capability probe, the launch badge, the agent-socket
// environment — derive the answer from one place instead of each re-deciding
// it.
//
// The NETWORK posture is taken from the caller rather than re-derived, because
// the launch boundary may have settled on a weaker one than the profile asked
// for: a filtered launch whose live gateway prerequisites fail runs host-open.
// Re-deriving here would report a constructed root for a launch that is not
// going to build one. The SOCKET half is read from the profile, since nothing
// at the launch boundary can widen it after the capability ladder has run.
//
// Planned axes are used rather than authored ones so a socket rule the ladder
// already widened cannot keep requesting a root the launch will not enforce
// with.
func TclaudeLayerRootPosture(
	posture sandboxpolicy.NetworkPosture,
	effective sandboxpolicy.EffectiveProfile,
) (sandboxpolicy.RootPosture, error) {
	axes, err := sandboxpolicy.PlannedEffectiveAccessAxes(effective)
	if err != nil {
		return sandboxpolicy.RootHostInherited, err
	}
	return sandboxpolicy.RootPostureForMode(
		posture, axes.UnixSockets.Mode, effective.FilesystemRoot), nil
}

// TclaudeLayerLaunchRootPosture is TclaudeLayerRootPosture for a launch surface
// that runs BEFORE the capability ladder, where the socket tier is still the
// authored one.
//
// The extra gate matters because the socket-driven constructed root is a Linux
// tclaude-layer mechanism only for harness renderers with matching launch
// coverage. Everywhere else the ladder is about to widen the axis away, and
// the applier will render an inherited root — so deriving a constructed root
// here would make the probe demand a namespace the launch does not need, and,
// worse, make ApplyAgentSocketEnv refuse an operator's explicit agentd socket
// for a launch that never confines sockets at all.
func TclaudeLayerLaunchRootPosture(
	h *harness.Harness,
	implementation sandboxpolicy.Implementation,
	posture sandboxpolicy.NetworkPosture,
	effective sandboxpolicy.EffectiveProfile,
) (sandboxpolicy.RootPosture, error) {
	axes, err := sandboxpolicy.PlannedEffectiveAccessAxes(effective)
	if err != nil {
		return sandboxpolicy.RootHostInherited, err
	}
	if err := harness.ValidateExplicitFilesystemRoot(
		h, implementation, effective.FilesystemRoot, runtime.GOOS,
	); err != nil {
		return sandboxpolicy.RootHostInherited, err
	}
	sockets := axes.UnixSockets.Mode
	if !harness.SupportsHostOpenConstructedRoot(
		h, implementation, axes, runtime.GOOS) {
		// Keep only the network posture's own implication.
		sockets = sandboxpolicy.AccessModeUnset
	}
	return sandboxpolicy.RootPostureForMode(
		posture, sockets, effective.FilesystemRoot), nil
}

// openCodeUnresolvedModelNotice says, at launch, what the silent pass-through
// above used to leave unsaid: tclaude did not check the OpenCode model
// endpoint against the filtered network, so a model that cannot be reached is
// the network policy doing its job, and the fix is in the policy. It adds no
// access.
func openCodeUnresolvedModelNotice(
	mode sandboxpolicy.AccessMode,
	resolved harness.ResolvedModelTransport,
) sandboxpolicy.AccessNotice {
	fix := "allow the provider's API host in every layer that has a network allow list"
	if mode == sandboxpolicy.AccessModeOpen {
		fix = "remove or narrow the deny rule that matches the provider's API host"
	}
	what := "tclaude could not resolve this OpenCode model's provider endpoint"
	if strings.TrimSpace(resolved.Model) == "" {
		what = "no launch model was selected, so OpenCode picks its own default model and provider"
	}
	detail := "Filtered network: " + what + "; tclaude did not check that endpoint against the network rules and added no model access. If OpenCode cannot reach its model, " + fix + ", or use network open. tclaude resolves only an explicit openai-compatible provider with options.baseURL in OPENCODE_CONFIG_CONTENT; see docs/harnesses.md#opencode-under-a-filtered-network."
	if reason := strings.TrimSpace(resolved.UnresolvedReason); reason != "" {
		detail += " Resolution stopped at: " + reason
	}
	return sandboxpolicy.AccessNotice{
		Class:  sandboxpolicy.AccessNoticeClassDegradation,
		Axis:   "network",
		Reason: sandboxpolicy.AccessNoticeReasonFilteredModelTraffic,
		Effect: sandboxpolicy.AccessNoticeEffectPreviewIncomplete,
		Detail: detail,
	}
}

// ValidateTclaudeLayerNetwork refuses an isolated whole-process launch unless
// both the harness descriptor and the operator's resolved profile assert a
// model transport that functions across the selected platform's boundary
// (a network namespace on Linux, Seatbelt network denies on Darwin).
func ValidateTclaudeLayerNetwork(
	h *harness.Harness,
	effective sandboxpolicy.EffectiveProfile,
	resolvedModel harness.ResolvedModelTransport,
) ([]sandboxpolicy.AccessNotice, error) {
	axes, err := sandboxpolicy.PlannedEffectiveAccessAxes(effective)
	if err != nil {
		return nil, err
	}
	if sandboxpolicy.NetworkRulesArePrivateRoutedOpen(axes.Network) {
		return nil, nil
	}
	// The embedded language server binds a random TCP port even with
	// --no-server. Seatbelt cannot express a bind to port zero alone.
	if runtime.GOOS == "darwin" && h != nil && h.Name == harness.AgyName && ProxyEngineFloorApplies(axes.Network) {
		return nil, fmt.Errorf("%s", harness.AgyMacProxyRefusal)
	}
	switch axes.Network.Mode {
	case sandboxpolicy.AccessModeUnset:
		return nil, nil
	case sandboxpolicy.AccessModeOpen:
		if len(axes.Network.Deny) == 0 {
			return nil, nil
		}
		if h != nil && h.UsesCommandInput() {
			return nil, nil
		}
		fallthrough
	case sandboxpolicy.AccessModeList:
		if h != nil && h.UsesCommandInput() {
			return nil, nil
		}
		deployedEngine, engineErr :=
			sandboxpolicy.DeployedNetworkEngineForRules(axes.Network)
		if engineErr != nil {
			return nil, engineErr
		}
		// An Antigravity model ID doesn't identify a network endpoint. Never
		// open a destination implicitly. The packet engine enforces the list
		// on setup, inference, and every child process.
		if h != nil && h.Name == harness.AgyName && deployedEngine != sandboxpolicy.NetworkEngineProxy && runtime.GOOS == "linux" {
			return []sandboxpolicy.AccessNotice{{Class: sandboxpolicy.AccessNoticeClassDegradation, Axis: "network", Reason: sandboxpolicy.AccessNoticeReasonFilteredModelTraffic, Effect: sandboxpolicy.AccessNoticeEffectLaunchGated, Detail: "Antigravity chooses its provider endpoint. Only your network rules apply. Check that they allow the provider host and port."}}, nil
		}
		// OpenCode has no reliable effective-config read for every provider route.
		// When resolution is unknown, the authored rules are the complete policy:
		// do not invent model access or refuse the launch merely because inference
		// may be unreachable.
		if h != nil && (h.Name == harness.OpenCodeName || h.Name == harness.OpenCode2Name) &&
			!resolvedModel.ProviderResolved {
			notice := openCodeUnresolvedModelNotice(axes.Network.Mode, resolvedModel)
			if h.Name == harness.OpenCode2Name {
				notice.Detail = "OpenCode 2 selects its provider in the terminal. Only your network rules apply. Check that they allow the provider host and port."
			}
			return []sandboxpolicy.AccessNotice{notice}, nil
		}
		if resolvedModel.SessionGateway && h != nil && h.SupportsModelProxy() {
			return []sandboxpolicy.AccessNotice{{Class: sandboxpolicy.AccessNoticeClassDegradation, Axis: "network", Reason: sandboxpolicy.AccessNoticeReasonFilteredModelTraffic, Effect: sandboxpolicy.AccessNoticeEffectLaunchGated, Detail: "Model traffic uses the launch-bound loopback gateway and authenticated daemon socket, authorized separately by models.proxy. The authored IP network rules still govern tool traffic; no upstream model IP access is added."}}, nil
		}
		if endpointErr := validateModelTransportLoopbackForPlatform(
			h, resolvedModel, runtime.GOOS, deployedEngine,
		); endpointErr != nil {
			return nil, endpointErr
		}
		requirement, resolveErr := harness.ResolveModelTransportRequirement(h, resolvedModel)
		if resolveErr != nil {
			return nil, resolveErr
		}
		if coverageErr := harness.ValidateModelTransportCoverageWithNotices(
			h, axes.Network, requirement, effective.AccessNotices); coverageErr != nil {
			return nil, coverageErr
		}
		detail := describeModelTransportRequirementForPlatform(
			axes.Network, requirement, runtime.GOOS)
		if requirement.Template != "" {
			detail += " Hosted endpoint coverage was empirically audited by the pinned M2c real-harness origin smoke (Claude Code 2.1.220; Codex CLI 0.145.0)."
		}
		if h.Name == harness.DefaultName {
			detail += " Claude Code also loads remote managed settings, which its own loader re-fetches on a background poll and applies in-process, so provider routing can move after this preflight without any local file changing. tclaude inspects the cached remote settings it can see; when the route moves anyway, the unauthored destination is denied fail-closed for new flows at the packet floor."
		}
		if h.Name == harness.CodexName {
			detail += " The provider route above is Codex's own effective config, read through its app-server, so enterprise cloud-config and MDM layers are included rather than guessed. Codex snapshots that bundle at process start and its background refresher only warms the cache for later starts, so a running session does not re-route; a refresh landing between this preflight and process start is denied fail-closed at the packet floor."
			if len(resolvedModel.Provenance) > 0 {
				detail += " Remotely delivered provider routing in effect: " +
					strings.Join(resolvedModel.Provenance, "; ") + "."
			}
		}
		if h.Name == harness.OpenCodeName {
			detail += " This OpenCode route was resolved from an explicit-provider config: the launch model and OPENCODE_CONFIG_CONTENT name one inspected openai-compatible provider, model without a provider override, and concrete options.baseURL. The isolated server retains OpenCode's required config, install, auth, and runtime-state projections; tclaude’s sandbox packet boundary remains authoritative if those inputs select a different route at runtime. OpenCode's built-in webfetch/websearch permission rules are soft tool policy; this tclaude’s sandbox nft boundary is the packet-enforced floor."
		}
		notices := []sandboxpolicy.AccessNotice{{
			Class:  sandboxpolicy.AccessNoticeClassDegradation,
			Axis:   "network",
			Reason: sandboxpolicy.AccessNoticeReasonFilteredModelTraffic,
			Effect: sandboxpolicy.AccessNoticeEffectLaunchGated,
			Detail: detail,
		}}
		// A subscription login refreshes its token at a host besides the model
		// endpoint. Missing it breaks the launch hours later, not now, so it is
		// a warning rather than a coverage refusal.
		if h.Name == harness.DefaultName {
			if notice, ok := harness.ClaudeLoginRefreshNotice(axes.Network, resolvedModel); ok {
				notices = append(notices, notice)
			}
		}
		return notices, nil
	case sandboxpolicy.AccessModeClosed:
		if h != nil && h.UsesCommandInput() {
			return nil, nil
		}
	default:
		return nil, fmt.Errorf("unsupported tclaude sandbox network mode %q", axes.Network.Mode)
	}
	if !h.SupportsOfflineModelTransport() {
		return nil, fmt.Errorf(
			"unsupported_sandbox_profile_network: network_access none isolates the whole process in tclaude’s sandbox, but harness %q requires hosted model traffic; see docs/sandboxing.md#isolated-with-agentd-network-posture",
			h.Name,
		)
	}
	for _, entry := range effective.Environment {
		if entry.Name == sandboxpolicy.OfflineModelTransportEnv && entry.Value == "1" {
			return nil, nil
		}
	}
	return nil, fmt.Errorf(
		"unsupported_sandbox_profile_network: network_access none requires %s=1 in the resolved sandbox profile, asserting a model transport that functions across the isolated network boundary; see docs/sandboxing.md#isolated-with-agentd-network-posture",
		sandboxpolicy.OfflineModelTransportEnv,
	)
}

// WrapTclaudeLayer renders one effective profile and applies the resulting
// mount plan around the complete harness command.
func WrapTclaudeLayer(
	binary string,
	effective sandboxpolicy.EffectiveProfile,
	contract TclaudeLayerLaunchContract,
	harnessCommand string,
) (string, error) {
	return WrapTclaudeLayerSpec(binary, TclaudeLayerLaunchSpec{
		Version:   TclaudeLayerLaunchSpecVersion,
		Effective: effective,
		Contract:  contract,
	}, harnessCommand)
}

// WrapTclaudeLayerSpec renders and applies one materialized launch spec.
func WrapTclaudeLayerSpec(
	binary string,
	spec TclaudeLayerLaunchSpec,
	harnessCommand string,
) (string, error) {
	return WrapTclaudeLayerSpecWithLoopbackBind(binary, spec, 0, harnessCommand)
}

// WrapTclaudeLayerSpecWithLoopbackBind renders a pane boundary that permits
// one daemon-minted loopback listener. Darwin Seatbelt needs the explicit bind
// slot; Linux's private network namespace permits loopback binds intrinsically.
func WrapTclaudeLayerSpecWithLoopbackBind(
	binary string,
	spec TclaudeLayerLaunchSpec,
	loopbackBindPort int,
	harnessCommand string,
) (string, error) {
	if loopbackBindPort < 0 || loopbackBindPort > 65535 {
		return "", fmt.Errorf("invalid tclaude’s sandbox loopback bind port %d", loopbackBindPort)
	}
	if err := validateTclaudeLayerRouteHelper(spec.Effective, spec.Contract.RouteHelper); err != nil {
		return "", err
	}
	in, err := tclaudeLayerSpecRenderInput(spec)
	if err != nil {
		return "", err
	}
	in.Binary = binary
	if spec.Contract.HarnessName == harness.OpenCode2Name {
		// The default cache belongs to V1 and is not writable inside the layer.
		harnessCommand = `export XDG_CACHE_HOME="$HOME/.local/state/tclaude-opencode2/opencode/cache"; ` + harnessCommand
	}
	opts := tclaudeLayerLaunchOpts{LoopbackBindPort: loopbackBindPort, RouteHelper: spec.Contract.RouteHelper}
	if h, ok := harness.Get(spec.Contract.HarnessName); ok {
		opts.ForwardTerminalInterrupts = h.ForwardTerminalInterruptsInSandbox
	}
	if len(spec.Contract.DarwinRouteSlots) > 0 {
		if runtime.GOOS != "darwin" {
			return "", fmt.Errorf("darwin route slots are unsupported on %s", runtime.GOOS)
		}
		opts.RouteSlots = spec.Contract.DarwinRouteSlots
		opts.RouteReservation = spec.Contract.DarwinRouteReservation
	}
	return tclaudeLayerCommand(in, opts, harnessCommand)
}

func cleanTclaudeLayerPrivateWriteDirs(
	privateWriteDirs []TclaudeLayerPrivateWriteDir,
) ([]TclaudeLayerPrivateWriteDir, error) {
	if len(privateWriteDirs) == 0 {
		return nil, nil
	}
	out := make([]TclaudeLayerPrivateWriteDir, 0, len(privateWriteDirs))
	for i, privateDir := range privateWriteDirs {
		parent := filepath.Clean(strings.TrimSpace(privateDir.Parent))
		current := filepath.Clean(strings.TrimSpace(privateDir.Current))
		if parent == "." || !filepath.IsAbs(parent) {
			return nil, fmt.Errorf(
				"private write entry %d has non-absolute parent %q",
				i,
				parent,
			)
		}
		if current == "." || !filepath.IsAbs(current) {
			return nil, fmt.Errorf(
				"private write entry %d has non-absolute current path %q",
				i,
				current,
			)
		}
		relative, err := filepath.Rel(parent, current)
		if err != nil || relative == "." || relative == ".." ||
			strings.HasPrefix(relative, ".."+string(filepath.Separator)) ||
			filepath.Dir(relative) != "." {
			return nil, fmt.Errorf(
				"private write entry %d current path %q must be a direct child of parent %q",
				i,
				current,
				parent,
			)
		}
		for _, item := range []struct {
			label string
			path  string
		}{
			{label: "parent", path: parent},
			{label: "current", path: current},
		} {
			label, path := item.label, item.path
			info, statErr := os.Lstat(path)
			if statErr != nil {
				return nil, fmt.Errorf(
					"private write entry %d %s %q: %w",
					i,
					label,
					path,
					statErr,
				)
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return nil, fmt.Errorf(
					"private write entry %d %s %q is not a real directory",
					i,
					label,
					path,
				)
			}
		}
		resolvedParent, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return nil, fmt.Errorf("resolve private write entry %d parent: %w", i, err)
		}
		resolvedCurrent, err := filepath.EvalSymlinks(current)
		if err != nil {
			return nil, fmt.Errorf("resolve private write entry %d current: %w", i, err)
		}
		resolvedRelative, err := filepath.Rel(resolvedParent, resolvedCurrent)
		if err != nil || filepath.Dir(resolvedRelative) != "." ||
			resolvedRelative == "." || resolvedRelative == ".." {
			return nil, fmt.Errorf(
				"private write entry %d current path resolves outside its direct parent",
				i,
			)
		}
		out = append(out, TclaudeLayerPrivateWriteDir{
			Parent:  parent,
			Current: current,
		})
	}
	return out, nil
}

// WrapTclaudeLayerServerSpec renders a materialized launch spec for a
// non-interactive, agentd-owned server. Unlike the pane renderer it does not
// add the terminal WINCH relay: the server has no terminal to resize, and
// keeping that extra tclaude process out of its ancestry makes the persisted
// wrapper PID the actual containment boundary.
func WrapTclaudeLayerServerSpec(
	binary string,
	spec TclaudeLayerLaunchSpec,
	serverCommand string,
) (string, error) {
	return WrapTclaudeLayerServerSpecWithLoopbackBind(
		binary, spec, 0, serverCommand)
}

// WrapTclaudeLayerServerSpecWithLoopbackBind renders an agentd-owned server
// boundary whose runtime control listener is known only after the frozen spec
// was built. Darwin uses the port to carve exactly that bind out of the proxy
// floor's listener deny; Linux refuses a nonzero value because its filtered
// OpenCode control plane is an inherited Unix listener rather than a TCP bind.
func WrapTclaudeLayerServerSpecWithLoopbackBind(
	binary string,
	spec TclaudeLayerLaunchSpec,
	loopbackBindPort int,
	serverCommand string,
) (string, error) {
	if err := validateTclaudeLayerRouteHelper(spec.Effective, spec.Contract.RouteHelper); err != nil {
		return "", err
	}
	in, err := tclaudeLayerSpecRenderInput(spec)
	if err != nil {
		return "", err
	}
	in.Binary = binary
	if spec.Contract.RouteHelper != nil {
		wrapped, helperErr := wrapTclaudeLayerRouteHelper(binary, *spec.Contract.RouteHelper, serverCommand)
		if helperErr != nil {
			return "", helperErr
		}
		serverCommand = wrapped
	}
	return tclaudeLayerServerCommand(in, loopbackBindPort, serverCommand)
}

// TclaudeLayerUnixRelayServerExecArgs renders the v4 server boundary as argv
// so agentd can pass an already-bound Unix listener and the tclaude relay
// executable without either authority being reopened by pathname inside the
// sandbox. preserveFDs is the exact count inherited above stderr.
func TclaudeLayerUnixRelayServerExecArgs(
	binary string,
	spec TclaudeLayerLaunchSpec,
	preserveFDs int,
	serverArgv []string,
) ([]string, error) {
	if spec.Version != TclaudeLayerUnixRelaySpecVersion {
		return nil, fmt.Errorf("unix-relay server renderer requires tclaude’s sandbox v4")
	}
	if preserveFDs != 2 || len(serverArgv) == 0 {
		return nil, fmt.Errorf("unix-relay server renderer requires inherited descriptors and a command")
	}
	if spec.Contract.RouteHelper != nil {
		return nil, fmt.Errorf("linux group-route helper requires a shell-wrapped pane launch; unix-relay server argv cannot supervise it")
	}
	in, err := tclaudeLayerSpecRenderInput(spec)
	if err != nil {
		return nil, err
	}
	opaqueStateRoot := ""
	var opaqueStateDirs []string
	if spec.Contract.OpenCodeControl != nil &&
		filepath.Dir(spec.Contract.OpenCodeControl.SocketPath) ==
			filepath.Clean(spec.Contract.StateRoot) {
		opaqueStateRoot = spec.Contract.StateRoot
		opaqueStateDirs = spec.Contract.StateDirs
	}
	args, err := bwrapArgsWithDaemonFinal(
		in.Phase0WriteDirs, in.Plan, in.PrivateWriteDirs, in.FinalHideDirs, in.ReadOnlyBinds,
		in.SocketPaths, opaqueStateRoot, opaqueStateDirs)
	if err != nil {
		return nil, err
	}
	// Upstream bubblewrap deliberately passes non-CLOEXEC descriptors to the
	// sandbox command; it has no --preserve-fds option. ExtraFiles supplies
	// exactly fd 3 (listener) and fd 4 (relay executable).
	args = append(args, "--")
	args = append(args, serverArgv...)
	return tclaudeLayerUnixRelayServerCommandArgs(
		spec, append([]string{binary}, args...))
}

// The inherited-descriptor contract, stated once for every filtering engine.
//
// runTclaudeLayerWinchRelay installs the launcher's two preserved descriptors
// LAST in bubblewrap's ExtraFiles — after bubblewrap's own status pipe, and
// after whatever sealed inputs the deployed engine contributed. What the
// harness inside the sandbox sees is therefore determined by exactly one
// engine-specific number: how many descriptors that engine contributes. These
// constants are that number, and nothing else about the two engines differs
// here.
//
// Writing the contract this way is what let the proxy engine join it without a
// second copy of the layout. Each count is pinned at compile time against the
// engine's own fd constants, beside those constants, so a descriptor added to
// either engine is a build failure here rather than a launch that names the
// wrong fds.
const (
	// tclaudeLayerRelayStatusFD is bubblewrap's --json-status-fd, which the
	// supervisor always owns and always installs first.
	tclaudeLayerRelayStatusFD = 3
	// tclaudeLayerPacketEngineDescriptors: sealed bootstrap image, nft policy,
	// hosts and resolv.conf (fds 4-7). See filtered_network_gateway_linux.go.
	tclaudeLayerPacketEngineDescriptors = 4
	// tclaudeLayerProxyEngineDescriptors: sealed bootstrap image and the
	// loopback-only hosts file (fds 4-5). See proxy_network_bridge_linux.go.
	// The proxy engine needs neither an nft policy nor a resolver, which is
	// the whole of why its count is smaller.
	tclaudeLayerProxyEngineDescriptors = 2
)

// tclaudeLayerRelayEngineDescriptors reports how many sealed descriptors the
// engine this plan deploys hands bubblewrap ahead of the launcher's own two,
// and whether a supervisor is interposed at all.
//
// The engine question is asked through tclaudeLayerPlanDeploysProxy — the one
// deployment predicate — rather than re-derived from posture and engine here.
func tclaudeLayerRelayEngineDescriptors(
	plan sandboxpolicy.MountPlan,
) (count int, relayed bool) {
	if plan.NetworkPosture != sandboxpolicy.NetworkFiltered {
		return 0, false
	}
	if tclaudeLayerPlanDeploysProxy(plan) {
		return tclaudeLayerProxyEngineDescriptors, true
	}
	return tclaudeLayerPacketEngineDescriptors, true
}

// TclaudeLayerUnixRelayServerFDs returns the descriptors the inherited relay
// command must name, for whichever filtering engine this plan deploys: the
// packet gateway preserves the launcher's listener and executable as fds 8 and
// 9, the filtering proxy as fds 6 and 7. Without a supervisor interposed at all
// the launcher descriptors pass directly to bubblewrap as fds 3 and 4.
//
// It answers from tclaudeLayerRelayEngineDescriptors, which is also what
// tclaudeLayerUnixRelayServerCommandArgs renders against, so the fds the
// command NAMES and the fds the supervisor INSTALLS cannot disagree.
func TclaudeLayerUnixRelayServerFDs(
	spec TclaudeLayerLaunchSpec,
) (listenerFD, executableFD int, err error) {
	rendered, err := tclaudeLayerSpecRenderInput(spec)
	if err != nil {
		return 0, 0, err
	}
	engineDescriptors, relayed := tclaudeLayerRelayEngineDescriptors(rendered.Plan)
	if !relayed {
		return 3, 4, nil
	}
	base := tclaudeLayerRelayStatusFD + 1 + engineDescriptors
	return base, base + 1, nil
}

func tclaudeLayerSpecRenderInput(spec TclaudeLayerLaunchSpec) (tclaudeLayerRenderInput, error) {
	if !supportedTclaudeLayerLaunchSpecVersion(spec.Version) {
		return tclaudeLayerRenderInput{},
			fmt.Errorf("unsupported tclaude sandbox launch spec version %d", spec.Version)
	}
	if err := validateTclaudeLayerOpenCodeControl(spec); err != nil {
		return tclaudeLayerRenderInput{}, err
	}
	plan, err := sandboxpolicy.RenderMountPlanWithEngine(
		spec.Effective, spec.Contract.NetworkEngine)
	if err != nil {
		return tclaudeLayerRenderInput{},
			fmt.Errorf("render mount plan: %w", err)
	}
	phase0WriteDirs, err := tclaudeLayerPhase0WriteDirs(spec.Contract, spec.Effective)
	if err != nil {
		return tclaudeLayerRenderInput{}, err
	}
	if err := validateTclaudeLayerHarnessStateRules(
		tclaudeLayerHarnessStateRules(spec.Contract, phase0WriteDirs[0]),
		spec.Contract.ProfileFilesystem,
	); err != nil {
		return tclaudeLayerRenderInput{}, err
	}
	privateWriteDirs, err := cleanTclaudeLayerPrivateWriteDirs(
		spec.Contract.PrivateWriteDirs,
	)
	if err != nil {
		return tclaudeLayerRenderInput{}, err
	}
	finalHideDirs, err := cleanTclaudeLayerAbsoluteDirs(
		"daemon-final hide", spec.Contract.FinalHideDirs)
	if err != nil {
		return tclaudeLayerRenderInput{}, err
	}
	readOnlyBinds, err := cleanTclaudeLayerReadOnlyBinds(spec.Contract.ReadOnlyBinds)
	if err != nil {
		return tclaudeLayerRenderInput{}, err
	}
	protectedRoots, err := sandboxpolicy.ProtectedPaths()
	if err != nil {
		return tclaudeLayerRenderInput{},
			fmt.Errorf("resolve protected paths for daemon-final read-only binds: %w", err)
	}
	for _, bind := range readOnlyBinds {
		for _, path := range []string{bind.Source, bind.Target} {
			for _, protected := range protectedRoots {
				if sandboxpolicy.GuardContainsOrEqual(protected, path) {
					return tclaudeLayerRenderInput{},
						fmt.Errorf(
							"daemon-final read-only bind path %q is at or below protected root %q",
							path, protected)
				}
			}
		}
	}
	socketPaths := sandboxpolicy.AgentdSocketFloor()
	if tclaudeLayerPlanUsesConstructedRoot(plan) &&
		spec.Effective.UnixSockets != nil {
		var authoredSockets []string
		if spec.Contract.MaterializedUnixSocketPaths != nil {
			authoredSockets = *spec.Contract.MaterializedUnixSocketPaths
			if socketErr := sandboxpolicy.ValidateMaterializedUnixSocketPaths(
				*spec.Effective.UnixSockets, authoredSockets); socketErr != nil {
				return tclaudeLayerRenderInput{},
					fmt.Errorf("validate tclaude’s sandbox unix socket allowlist: %w", socketErr)
			}
		} else {
			var socketErr error
			authoredSockets, socketErr = sandboxpolicy.MaterializeUnixSocketPaths(
				*spec.Effective.UnixSockets)
			if socketErr != nil {
				return tclaudeLayerRenderInput{},
					fmt.Errorf("materialize tclaude’s sandbox unix socket allowlist: %w", socketErr)
			}
		}
		for _, socket := range authoredSockets {
			socketPaths = AppendUniqueDir(socketPaths, socket)
		}
	}
	return tclaudeLayerRenderInput{
		Phase0WriteDirs:  phase0WriteDirs,
		PrivateWriteDirs: privateWriteDirs,
		FinalHideDirs:    finalHideDirs,
		ReadOnlyBinds:    readOnlyBinds,
		SocketPaths:      socketPaths,
		Plan:             plan,
	}, nil
}

func validateTclaudeLayerOpenCodeControl(spec TclaudeLayerLaunchSpec) error {
	control := spec.Contract.OpenCodeControl
	if spec.Version != TclaudeLayerUnixRelaySpecVersion {
		if control != nil {
			return fmt.Errorf(
				"tclaude’s sandbox launch spec version %d unexpectedly carries OpenCode Unix control authority",
				spec.Version)
		}
		return nil
	}
	if spec.Contract.HarnessName != harness.OpenCodeName {
		return fmt.Errorf("tclaude’s sandbox v4 Unix control authority is OpenCode-only")
	}
	if control == nil || control.Transport != TclaudeLayerUnixRelayTransport {
		return fmt.Errorf("tclaude’s sandbox v4 launch spec has no Unix-relay control authority")
	}
	posture, err := TclaudeLayerNetworkPosture(spec.Effective)
	if err != nil {
		return err
	}
	if posture != sandboxpolicy.NetworkIsolatedWithAgentd &&
		posture != sandboxpolicy.NetworkFiltered {
		return fmt.Errorf(
			"tclaude’s sandbox v4 Unix relay requires the isolated or filtered network posture")
	}
	rawPath := strings.TrimSpace(control.SocketPath)
	path := filepath.Clean(rawPath)
	if rawPath != control.SocketPath || path != rawPath ||
		!filepath.IsAbs(path) || filepath.Base(path) != "control.sock" {
		return fmt.Errorf("tclaude’s sandbox v4 OpenCode control path %q is invalid", control.SocketPath)
	}
	if len(path) >= 108 {
		return fmt.Errorf("tclaude’s sandbox v4 OpenCode control path exceeds Linux sockaddr capacity")
	}
	parent := filepath.Dir(path)
	agentID := filepath.Base(parent)
	if !strings.HasPrefix(agentID, "agt_") || len(agentID) != len("agt_")+32 {
		return fmt.Errorf("tclaude’s sandbox v4 OpenCode control path is not under a stable agent child")
	}
	for _, r := range strings.TrimPrefix(agentID, "agt_") {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return fmt.Errorf("tclaude’s sandbox v4 OpenCode control path has invalid agent identity")
		}
	}
	info, err := os.Lstat(parent)
	if err != nil {
		return fmt.Errorf("inspect tclaude’s sandbox v4 OpenCode control parent: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return fmt.Errorf("tclaude’s sandbox v4 OpenCode control parent must be a real mode-0700 directory")
	}
	if resolved, err := filepath.EvalSymlinks(parent); err != nil || resolved != parent {
		return fmt.Errorf("tclaude’s sandbox v4 OpenCode control parent is not canonical")
	}
	stateRoot := filepath.Clean(spec.Contract.StateRoot)
	privateAuthority := stateRoot == parent
	legacyAuthority := false
	for _, hidden := range spec.Contract.FinalHideDirs {
		if filepath.Clean(hidden) == filepath.Dir(parent) {
			legacyAuthority = true
			break
		}
	}
	if !privateAuthority && !legacyAuthority {
		return fmt.Errorf(
			"tclaude’s sandbox v4 OpenCode control path is outside its private or legacy authority")
	}
	if privateAuthority && len(spec.Contract.StateDirs) == 0 {
		return fmt.Errorf(
			"tclaude’s sandbox v4 OpenCode private control authority has no state-only reopens")
	}
	protectedRoots, err := sandboxpolicy.ProtectedPaths()
	if err != nil {
		return fmt.Errorf("resolve protected paths for OpenCode control authority: %w", err)
	}
	for _, protected := range protectedRoots {
		if sandboxpolicy.GuardContainsOrEqual(protected, path) {
			return fmt.Errorf(
				"tclaude’s sandbox v4 OpenCode control path %q is at or below protected root %q",
				path, protected)
		}
	}
	return nil
}

// ValidateTclaudeLayerLaunchSpec applies the renderer's complete structural
// validation without producing a platform command.
func ValidateTclaudeLayerLaunchSpec(spec TclaudeLayerLaunchSpec) error {
	_, err := tclaudeLayerSpecRenderInput(spec)
	return err
}

// PrepareTclaudeLayerHarnessState materializes the harness-owned state roots
// named explicitly by a frozen launch spec, plus the fixed protected-root
// mountpoints every outer layer hides. Operator-authored profile paths remain
// non-creating: a future allow path must not appear on the host merely because
// a launch mentioned it.
//
// Protected mountpoints must exist before bubblewrap starts. Its root is
// read-only, so `--tmpfs ~/.claude/sessions` cannot create a missing target at
// mount time. This matters on a Codex-only host where ~/.claude/sessions has
// never existed: the path is still hidden to prevent cross-harness state
// disclosure, but it is not harness state Codex would otherwise prepare.
func PrepareTclaudeLayerHarnessState(spec TclaudeLayerLaunchSpec) error {
	if !supportedTclaudeLayerLaunchSpecVersion(spec.Version) {
		return fmt.Errorf("unsupported tclaude sandbox launch spec version %d", spec.Version)
	}
	stateDirs := append([]string{spec.Contract.StateRoot}, spec.Contract.StateDirs...)
	if spec.Contract.HarnessName == harness.OpenCodeName && len(spec.Contract.StateDirs) == 0 {
		return fmt.Errorf("OpenCode with tclaude’s sandbox launch spec has no mutable state directories")
	}
	if spec.Contract.HarnessName == harness.OpenCodeName &&
		len(spec.Contract.ReadOnlyStateDirs) == 0 &&
		len(spec.Contract.ReadOnlyBinds) == 0 {
		return fmt.Errorf("OpenCode with tclaude’s sandbox launch spec does not protect its executable state")
	}
	if err := validateTclaudeLayerHarnessStateRules(
		tclaudeLayerHarnessStateRules(spec.Contract, spec.Contract.StateRoot),
		spec.Contract.ProfileFilesystem,
	); err != nil {
		return err
	}
	protectedRoots, err := sandboxpolicy.ProtectedPaths()
	if err != nil {
		return fmt.Errorf("resolve protected paths before preparing harness state: %w", err)
	}
	if err := prepareTclaudeLayerProtectedMountpoints(protectedRoots); err != nil {
		return err
	}
	resolvedStateRoot := filepath.Clean(spec.Contract.StateRoot)
	if evaluated, err := filepath.EvalSymlinks(resolvedStateRoot); err == nil {
		resolvedStateRoot = filepath.Clean(evaluated)
	}
	for index, path := range stateDirs {
		path = filepath.Clean(strings.TrimSpace(path))
		if path == "." || !filepath.IsAbs(path) {
			return fmt.Errorf("tclaude’s sandbox harness state path %q is not absolute", path)
		}
		for _, protected := range protectedRoots {
			if sandboxpolicy.GuardContainsOrEqual(protected, path) {
				return fmt.Errorf(
					"tclaude’s sandbox harness state path %q is at or below protected root %q",
					path, protected)
			}
		}
		// Guard before any mutation: a frozen spec whose state bucket names an
		// existing non-directory (the TCL-1201 socket shape) is refused with a
		// typed error rather than reaching mkdir. Stat (not Lstat) keeps a
		// symlinked spelling of a real directory acceptable, as MkdirAll
		// always treated it.
		if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
			return fmt.Errorf(
				"tclaude’s sandbox harness state path %q exists and is not a directory; refusing to materialize a %s as harness state",
				path, describeNonDirectoryMode(info.Mode()))
		}
		if err := os.MkdirAll(path, 0o700); err != nil {
			return fmt.Errorf("prepare tclaude’s sandbox harness state %q: %w", path, err)
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("inspect tclaude’s sandbox harness state %q: %w", path, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("tclaude’s sandbox harness state path %q is not a directory", path)
		}
		if index > 0 {
			resolved := path
			if evaluated, err := filepath.EvalSymlinks(path); err == nil {
				resolved = filepath.Clean(evaluated)
			}
			// Older frozen Copilot specs repeated StateRoot in StateDirs.
			// StateRoot is inherently the first writable contract path, so that
			// duplicate needs no separate WriteDirs entry.
			if resolved == resolvedStateRoot {
				continue
			}
			inWriteContract := false
			for _, writeDir := range spec.Contract.WriteDirs {
				writeDir = filepath.Clean(writeDir)
				if evaluated, err := filepath.EvalSymlinks(writeDir); err == nil {
					writeDir = filepath.Clean(evaluated)
				}
				if writeDir == resolved {
					inWriteContract = true
					break
				}
			}
			if !inWriteContract {
				return fmt.Errorf(
					"tclaude’s sandbox harness state path %q is not in the writable launch contract",
					path)
			}
		}
	}
	stateRoot := filepath.Clean(spec.Contract.StateRoot)
	for _, path := range spec.Contract.ReadOnlyStateDirs {
		path = filepath.Clean(strings.TrimSpace(path))
		if path == "." || !filepath.IsAbs(path) {
			return fmt.Errorf("tclaude’s sandbox read-only harness state path %q is not absolute", path)
		}
		if path == stateRoot || !sandboxpolicy.PathContainsOrEqual(stateRoot, path) {
			return fmt.Errorf(
				"tclaude’s sandbox read-only harness state path %q is not below state root %q",
				path, stateRoot)
		}
		for _, protected := range protectedRoots {
			if sandboxpolicy.GuardContainsOrEqual(protected, path) {
				return fmt.Errorf(
					"tclaude’s sandbox read-only harness state path %q is at or below protected root %q",
					path, protected)
			}
		}
		if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
			return fmt.Errorf(
				"tclaude’s sandbox read-only harness state path %q exists and is not a directory; refusing to materialize a %s as harness state",
				path, describeNonDirectoryMode(info.Mode()))
		}
		if err := os.MkdirAll(path, 0o700); err != nil {
			return fmt.Errorf("prepare tclaude’s sandbox read-only harness state %q: %w", path, err)
		}
		access, covered := sandboxpolicy.EffectiveAccessAt(spec.Effective.Filesystem, path)
		if !covered || access != sandboxpolicy.AccessRead {
			return fmt.Errorf(
				"tclaude’s sandbox read-only harness state path %q is not read-only in the rendered launch contract",
				path)
		}
	}
	named := func(paths []string) map[string]bool {
		set := make(map[string]bool, len(paths))
		for _, path := range paths {
			set[filepath.Clean(strings.TrimSpace(path))] = true
		}
		return set
	}
	if err := prepareHarnessConfigFloor(spec.Contract.HarnessConfigFloor,
		named(spec.Contract.HarnessConfigFloorDirs), named(spec.Contract.HarnessConfigFloorEmptyFiles)); err != nil {
		return err
	}
	for _, path := range spec.Contract.HarnessConfigFloor {
		// Same assertion the read-only state dirs carry: if the rendered
		// contract does not actually make the path read-only, the floor is a
		// claim rather than a boundary, and the launch must refuse instead.
		access, covered := sandboxpolicy.EffectiveAccessAt(spec.Effective.Filesystem, path)
		if !covered || access != sandboxpolicy.AccessRead {
			return fmt.Errorf(
				"harness config floor path %q is not read-only in the rendered launch contract",
				path)
		}
	}
	if _, err := cleanTclaudeLayerAbsoluteDirs(
		"daemon-final hide", spec.Contract.FinalHideDirs); err != nil {
		return err
	}
	if _, err := cleanTclaudeLayerReadOnlyBinds(spec.Contract.ReadOnlyBinds); err != nil {
		return err
	}
	return nil
}

func supportedTclaudeLayerLaunchSpecVersion(version int) bool {
	return version == TclaudeLayerLaunchSpecVersion ||
		version == TclaudeLayerLegacyLaunchSpecVersion ||
		version == TclaudeLayerUnixRelaySpecVersion
}

func cleanTclaudeLayerAbsoluteDirs(label string, paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for i, path := range paths {
		path = filepath.Clean(strings.TrimSpace(path))
		if path == "." || !filepath.IsAbs(path) {
			return nil, fmt.Errorf("%s entry %d has non-absolute path %q", label, i, path)
		}
		out = AppendUniqueDir(out, path)
	}
	return out, nil
}

func cleanTclaudeLayerReadOnlyBinds(
	binds []TclaudeLayerReadOnlyBind,
) ([]TclaudeLayerReadOnlyBind, error) {
	out := make([]TclaudeLayerReadOnlyBind, 0, len(binds))
	for i, bind := range binds {
		source := filepath.Clean(strings.TrimSpace(bind.Source))
		target := filepath.Clean(strings.TrimSpace(bind.Target))
		if source == "." || !filepath.IsAbs(source) {
			return nil, fmt.Errorf("daemon-final read-only bind %d has non-absolute source %q", i, source)
		}
		if target == "." || !filepath.IsAbs(target) {
			return nil, fmt.Errorf("daemon-final read-only bind %d has non-absolute target %q", i, target)
		}
		sourceInfo, err := os.Lstat(source)
		if err != nil {
			return nil, fmt.Errorf("daemon-final read-only bind %d source %q: %w", i, source, err)
		}
		targetInfo, err := os.Lstat(target)
		if err != nil {
			return nil, fmt.Errorf("daemon-final read-only bind %d target %q: %w", i, target, err)
		}
		if sourceInfo.Mode()&os.ModeSymlink != 0 || targetInfo.Mode()&os.ModeSymlink != 0 ||
			sourceInfo.IsDir() != targetInfo.IsDir() {
			return nil, fmt.Errorf(
				"daemon-final read-only bind %d source and target must be real paths of the same type", i)
		}
		resolvedSource, err := filepath.EvalSymlinks(source)
		if err != nil {
			return nil, fmt.Errorf("resolve daemon-final read-only bind %d source: %w", i, err)
		}
		resolvedTarget, err := filepath.EvalSymlinks(target)
		if err != nil {
			return nil, fmt.Errorf("resolve daemon-final read-only bind %d target: %w", i, err)
		}
		out = append(out, TclaudeLayerReadOnlyBind{
			Source: resolvedSource,
			Target: resolvedTarget,
		})
	}
	return out, nil
}

// bwrapArgs applies the launch contract, ordered MountPlan, and fixed
// bubblewrap hygiene. Policy/profile interpretation belongs before this
// boundary.
//
// The four precedence classes are established at their normal positions in
// the argument stream, but read-only hardening of class-2 and class-3 hides is
// deferred until plan replay finishes. Bubblewrap creates missing bind
// destinations as it executes filesystem arguments, so remounting an ancestor
// hide immediately would prevent narrower launch-contract and
// most-specific-wins mounts from landing. The deferred tracker records whether
// a hide is still the topmost mount at its exact path; a later exact bind
// cancels its pending remount, while child mounts survive because
// --remount-ro is non-recursive. The isolated posture's constructed tmpfs root
// joins the same flush so unbound paths cannot accept throwaway writes. Class 4
// is materialized and hardened only after that flush, so host control remains
// the final, unshadowable phase.
func bwrapArgs(
	phase0WriteDirs []string,
	plan sandboxpolicy.MountPlan,
	privateWriteDirs ...TclaudeLayerPrivateWriteDir,
) ([]string, error) {
	return bwrapArgsWithDaemonFinal(
		phase0WriteDirs, plan, privateWriteDirs, nil, nil,
		sandboxpolicy.AgentdSocketFloor(), "", nil)
}

// tclaudeLayerAmbientNamespaceArgs renders the namespaces every posture takes,
// including the walking skeleton that keeps the host network namespace and the
// read-only host root. Both close ambient channels that no mount plan can
// reach, so neither is conditioned on the posture the way --unshare-net and
// --unshare-pid are.
//
// --unshare-ipc closes BOTH System V IPC and POSIX message queues, and both
// halves matter. Neither is a filesystem object the mount plan can reach:
// shmget/semget/msgget take integer keys, and mq_open resolves its name
// against the IPC namespace's own internal mount rather than any path — the
// optional /dev/mqueue mount (bwrap's separate --mqueue, which nothing here
// passes) only makes queues browsable, it is not what makes them work. Both
// are permission-checked by uid, and the sandbox runs as the invoking user, so
// before this flag either one carried a bidirectional channel to any host
// process of that user. This is the same shape as the abstract-socket
// remainder documented for the host-network constructed root, except that a
// namespace closes it without giving up host networking.
//
// IPC is a hard flag while cgroup below is a soft one, and the asymmetry is
// the point: an enforcement claim now rests on the IPC namespace, so a kernel
// that cannot build one must refuse the launch rather than run it with the
// claim quietly false. Nothing rests on the cgroup namespace.
//
// --unshare-cgroup-try is an information boundary rather than a containment
// one, and a partial one. Escaping a cgroup needs a writable /sys/fs/cgroup,
// which no posture provides, so nothing is being contained here. What it
// closes is /proc/self/cgroup naming agentd's delegated node and the session
// inside it — and it closes that fully only under a CONSTRUCTED root, which
// binds no /sys at all (see tclaudeLayerStaticOSPaths). Under the walking
// skeleton's recursive read-only host root, /sys/fs/cgroup is still mounted
// from the parent namespace; a cgroup namespace re-roots /proc/PID/cgroup and
// freshly mounted cgroup2 filesystems, not an inherited mount, and that
// posture has no PID namespace either, so the sandbox can still recover the
// layout by finding its own host PID under cgroup.procs. The flag is worth
// taking there for the spelling it does change, but the disclosure is only
// really closed where /sys is absent.
//
// Hence -try rather than the hard flag: cgroup namespaces need kernel 4.6 and
// CONFIG_CGROUPS, and refusing a launch over a partial disclosure fix that
// backs no enforcement claim would be the wrong trade.
//
// The workload's resource ceiling is unaffected. `session resource-limit-exec`
// runs OUTSIDE bubblewrap: it forks a gated shell, writes that child's PID
// into the prepared cgroup, and only then releases the gate so the child execs
// the launch command — so the ceiling is already in force before bubblewrap
// starts, and the namespace changes only what the path inside reads as. The
// cost lands on a nested tclaude instead — see resourceDelegationDeniedHint,
// which names this sandbox among the cgroup namespaces that flatten the
// delegated-parent derivation.
//
// UTS is deliberately absent. Changing a hostname needs CAP_SYS_ADMIN in the
// user namespace owning that UTS namespace, which for the host's is the
// initial one; bubblewrap drops all capabilities, and a nested unshare only
// grants capabilities over namespaces the process itself creates. So the
// sandbox already cannot sethostname, and a bare --unshare-uts would buy
// nothing. Concealing the host's name is a separate decision with a real cost:
// /etc is bound whole from the host, so a synthetic --hostname would leave
// /etc/hosts mapping the real one and break getaddrinfo(gethostname()).
func tclaudeLayerAmbientNamespaceArgs() []string {
	return []string{"--unshare-ipc", "--unshare-cgroup-try"}
}

func bwrapArgsWithDaemonFinal(
	phase0WriteDirs []string,
	plan sandboxpolicy.MountPlan,
	privateWriteDirs []TclaudeLayerPrivateWriteDir,
	finalHideDirs []string,
	readOnlyBinds []TclaudeLayerReadOnlyBind,
	socketPaths []string,
	opaqueStateRoot string,
	opaqueStateDirs []string,
) ([]string, error) {
	var hideRemounts tclaudeLayerHideRemounts
	// Set only when root construction reopens the host resolver file, so plan
	// replay can repair it beneath an ordinary ancestor deny.
	resolverTarget := ""
	if plan.NetworkPosture == sandboxpolicy.NetworkFiltered {
		if plan.FilteredNetwork == nil {
			return nil, fmt.Errorf("filtered network posture has no compiled gateway policy")
		}
		if err := validateTclaudeLayerFilteredPolicy(plan); err != nil {
			return nil, err
		}
	} else if plan.FilteredNetwork != nil {
		return nil, fmt.Errorf("non-filtered network posture unexpectedly carries a gateway policy")
	}
	args := []string{
		"--die-with-parent",
		// Give the wrapped process a new terminal session so a copied tmux
		// client or TIOCSTI-capable process cannot inject input into the host
		// pane shell outside this namespace.
		"--new-session",
	}
	args = append(args, tclaudeLayerAmbientNamespaceArgs()...)
	// The floor, not the posture: a filtered plan under the proxy engine builds
	// the isolated posture's namespace exactly, so it takes that case rather
	// than a copy of it (see TclaudeLayerFloorPosture).
	switch tclaudeLayerPlanFloorPosture(plan) {
	case sandboxpolicy.NetworkHostOpen:
		if tclaudeLayerPlanUsesConstructedRoot(plan) {
			// TCL-798: the host network namespace is kept, but the root is
			// built rather than inherited, so ambient filesystem sockets are
			// absent unless a later bind reopens them.
			//
			// --unshare-pid is not optional here even though the network stays
			// shared. Without it the host's own processes remain visible in
			// /proc, and any of them the sandboxed user may ptrace exposes
			// /proc/<pid>/root — a live path back into the host mount namespace
			// and therefore back to every socket this posture just hid. The
			// isolated posture has always relied on the same property.
			args = append(args, "--unshare-pid")
			args = hideRemounts.appendHide(args, "/")
			break
		}
		// Preserve the walking skeleton: the host namespace and read-only host
		// root stay visible, including ambient pathname sockets.
		args = append(args, "--ro-bind", "/", "/")
	case sandboxpolicy.NetworkIsolatedWithAgentd:
		// Bubblewrap brings loopback up in the newly created namespace. Start
		// from a fresh root so filesystem AF_UNIX sockets are absent unless a
		// later launch-contract or policy bind explicitly exposes them. Keep
		// bubblewrap as PID 1 (do not use --as-pid-1) so it reaps orphaned
		// harness subprocesses and host processes cannot reopen the host mount
		// namespace through /proc/<pid>/root.
		args = append(args, "--unshare-net", "--unshare-pid")
		args = hideRemounts.appendHide(args, "/")
	case sandboxpolicy.NetworkFiltered:
		// The caller-identity launch omits an explicit uid/gid selection: --dev
		// makes rootless bubblewrap use
		// an outer uid-0 setup namespace (which owns the netns) and a nested user
		// namespace that maps back to the invoking ids. Supervisor nft/pasta setup
		// still joins the owning outer namespace.
		args = append(args,
			"--unshare-user",
		)
		args = append(args, "--unshare-net", "--unshare-pid")
		args = hideRemounts.appendHide(args, "/")
	default:
		return nil, fmt.Errorf("mount plan has invalid network posture %d", plan.NetworkPosture)
	}
	args = append(args,
		"--dev", "/dev",
		"--proc", "/proc",
		// Never share the host's scratch directory by default.
		"--tmpfs", "/tmp",
	)
	if tclaudeLayerPlanFloorPosture(plan) == sandboxpolicy.NetworkFiltered {
		// Keep /run ambient-free while creating its private filesystem before
		// any explicitly authorized Unix sockets beneath it are rebound. The
		// filtered relay may later add only the resolver symlink target. The
		// proxy floor has no in-namespace resolver to rebind, so it never
		// reaches here.
		args = append(args, "--tmpfs", "/run")
	}
	if tclaudeLayerPlanUsesConstructedRoot(plan) {
		var err error
		args, err = appendTclaudeLayerAliases(args, plan.Aliases)
		if err != nil {
			return nil, err
		}
		args, err = appendTclaudeLayerStaticOSRoot(args)
		if err != nil {
			return nil, err
		}
		args, err = appendTclaudeLayerTclaudeCLI(args, tclaudeLayerTclaudeCLIPath())
		if err != nil {
			return nil, err
		}
		args, resolverTarget, err = appendTclaudeLayerHostResolver(args, plan)
		if err != nil {
			return nil, err
		}
	}
	// Class 1 baseline: the harness process itself runs inside this wall,
	// unlike the harness-native sandboxes which confine only tools. Reopen only its
	// launch-contract state/workspace paths here; protected children are hidden
	// on top next. An ordinary ancestor hide triggers a narrower repair during
	// plan replay.
	existingPhase0WriteDirs := make([]string, 0, len(phase0WriteDirs))
	planWriteDirs := make(map[string]bool, len(plan.Entries))
	for _, entry := range plan.Entries {
		path := filepath.Clean(entry.Path)
		if entry.Mode == sandboxpolicy.MountRW &&
			filepath.Clean(entry.SourcePath()) == path {
			planWriteDirs[path] = true
		}
	}
	for i, path := range phase0WriteDirs {
		path = filepath.Clean(path)
		if path == "." || !filepath.IsAbs(path) {
			return nil, fmt.Errorf("launch-contract write entry %d has non-absolute path %q", i, path)
		}
		exists, err := bwrapBindSourceExists(path)
		if err != nil {
			return nil, fmt.Errorf("launch-contract write entry %d source %q: %w", i, path, err)
		}
		if exists {
			// BuildTclaudeLayerLaunchSpec also carries launch-contract write
			// directories through the composed policy plan. Let that later plan
			// entry materialize an identical same-path RW bind once. Keep the
			// directory in existingPhase0WriteDirs so an ancestor hide can still
			// trigger the contract repair that preserves class-1 authority.
			if !planWriteDirs[path] {
				args = append(args, "--bind", path, path)
				args, err = appendTclaudeLayerProtectedAncestorPins(args, path, &hideRemounts, false)
				if err != nil {
					return nil, err
				}
			}
			existingPhase0WriteDirs = append(existingPhase0WriteDirs, path)
		}
	}
	// Class 3 baseline: protected state is hidden after the harness root is
	// writable. EffectiveProfile deliberately excludes this baseline because
	// ordinary rules may never name these paths at all: normalizeFilesystem
	// refuses any read/write rule at or below a protected root, and TCL-791
	// removed break-glass, the one former exception. No policy input can
	// therefore reopen a protected root: a plan entry on an ordinary ancestor
	// still lands, appendTclaudeLayerProtectedAncestorPins pins the directories
	// between it and the protected root, and appendTclaudeLayerProtectedRehides
	// restores the hides on top of it.
	//
	protectedRoots, err := sandboxpolicy.ProtectedPaths()
	if err != nil {
		return nil, fmt.Errorf("resolve protected sandbox roots: %w", err)
	}
	for _, writeDir := range phase0WriteDirs {
		for _, protected := range protectedRoots {
			if sandboxpolicy.GuardContainsOrEqual(protected, writeDir) {
				return nil, fmt.Errorf(
					"tclaude’s sandbox launch-contract path %q is at or below protected root %q",
					writeDir,
					protected,
				)
			}
		}
	}
	for _, root := range protectedRoots {
		args = hideRemounts.appendHide(args, root)
	}
	socketBinds := make([]TclaudeLayerReadOnlyBind, 0, len(socketPaths))
	if tclaudeLayerPlanUsesConstructedRoot(plan) {
		for i, socket := range socketPaths {
			if socket == "" || !filepath.IsAbs(socket) {
				return nil, fmt.Errorf("resolve agentd socket floor entry %d for isolated tclaude sandbox", i)
			}
			isCanonical := filepath.Clean(socket) == filepath.Clean(agentipc.CanonicalSocketPath())
			bind := TclaudeLayerReadOnlyBind{Source: socket, Target: socket}
			if isCanonical {
				// Socket selection happened once, before the harness command was
				// rendered. This seam only projects the narrow parent directory; it
				// must not independently reselect an endpoint from a later liveness
				// observation and race the authoritative harness environment.
				bind.Source = filepath.Dir(socket)
				bind.Target = filepath.Dir(socket)
				if !agentipc.CanonicalSocketDirAvailable() {
					return nil, fmt.Errorf("isolated tclaude sandbox requires the canonical agentd socket directory %s", bind.Source)
				}
			}
			exists, err := bwrapBindSourceExists(bind.Source)
			if err != nil {
				return nil, fmt.Errorf("agentd socket source %q: %w", bind.Source, err)
			}
			if !exists {
				if i == 0 {
					return nil, fmt.Errorf("isolated tclaude sandbox requires the canonical agentd socket %s", socket)
				}
				if i >= len(sandboxpolicy.AgentdSocketFloor()) {
					return nil, fmt.Errorf(
						"materialized unix socket %q disappeared before tclaude’s sandbox adapter rendered it",
						socket)
				}
				continue
			}
			args = append(args, "--ro-bind", bind.Source, bind.Target)
			socketBinds = append(socketBinds, bind)
		}
	}
	// Class 2: replay the policy plan exactly as rendered. Repair mounts do not
	// reorder or deduplicate plan entries; they preserve the higher-precedence
	// launch contract after an ordinary ancestor hide.
	for i, entry := range plan.Entries {
		path := filepath.Clean(entry.Path)
		if path == "." || !filepath.IsAbs(path) {
			return nil, fmt.Errorf("mount plan entry %d has non-absolute path %q", i, entry.Path)
		}
		// path is the SANDBOX-side location; source is the host directory whose
		// authority the entry carries. They differ only for a mount_path grant
		// (TCL-866), and a hide is always same-path because a deny names a host
		// path rather than projecting one.
		// A tmpfs entry has no host side at all, so every host-path question
		// below is skipped for it: SourcePath() would answer with the guest path
		// and invite an applier to treat it as a directory to bind FROM.
		source := path
		if entry.HasHostSource() {
			source = filepath.Clean(entry.SourcePath())
			if source == "." || !filepath.IsAbs(source) {
				return nil, fmt.Errorf("mount plan entry %d has non-absolute source %q", i, entry.Source)
			}
		} else if entry.Source != "" {
			return nil, fmt.Errorf(
				"mount plan entry %d mounts a temporary filesystem at %q but names host source %q; a tmpfs has no host side",
				i, path, entry.Source)
		}
		if entry.IsRemapped() && entry.Mode == sandboxpolicy.MountHide {
			return nil, fmt.Errorf(
				"mount plan entry %d hides sandbox path %q but names host source %q; a hide is always same-path",
				i, path, source)
		}
		if !entry.IsRemapped() && tclaudeLayerPlanUsesConstructedRoot(plan) &&
			path == filepath.Clean(agentipc.CanonicalSocketDir()) {
			switch entry.Mode {
			case sandboxpolicy.MountRO, sandboxpolicy.MountRW, sandboxpolicy.MountHide,
				sandboxpolicy.MountTmpfs:
				// The initial directory projection is the immutable read/connect
				// floor. An exact ordinary row cannot widen, hide, or mount
				// scratch space over it.
				continue
			default:
				return nil, fmt.Errorf("mount plan entry %d has invalid mode %d", i, entry.Mode)
			}
		}
		switch entry.Mode {
		case sandboxpolicy.MountTmpfs:
			if err := requireTclaudeLayerGuestMountpoint(i, entry, plan); err != nil {
				return nil, err
			}
			args = hideRemounts.appendTmpfs(args, path, entry.SizeBytes)
			// A tmpfs is a mount like any other, so it shadows a class-3 hide it
			// covers. normalizeTmpfs already refuses a row that intersects a
			// protected root, but the rehide is emitted anyway: it makes the
			// invariant hold in this file, structurally, rather than by
			// reference to a validation several packages away.
			args = appendTclaudeLayerProtectedRehides(
				args,
				path,
				protectedRoots,
				&hideRemounts,
			)
		case sandboxpolicy.MountRO, sandboxpolicy.MountRW:
			exists, err := bwrapBindSourceExists(source)
			if err != nil {
				return nil, fmt.Errorf("mount plan entry %d source %q: %w", i, source, err)
			}
			if !exists {
				continue
			}
			if err := requireTclaudeLayerGuestMountpoint(i, entry, plan); err != nil {
				return nil, err
			}
			if real, ok := visibleLinkedFile(plan, i, protectedRoots); ok {
				source, path = real, real
			}
			hideRemounts.noteReplacement(path)
			flag := "--ro-bind"
			if entry.Mode == sandboxpolicy.MountRW {
				flag = "--bind"
				// bubblewrap deliberately separates ordinary writable binds from
				// device-authorizing binds. A profile row for /dev/dri otherwise
				// looks writable in the plan but its character devices still cannot
				// be opened by GPU workloads. Keep the stronger primitive scoped to
				// an explicit writable row at or below /dev.
				if sandboxpolicy.PathContainsOrEqual("/dev", source) {
					flag = "--dev-bind"
				}
			}
			args = append(args, flag, source, path)
			if entry.Mode == sandboxpolicy.MountRW && !entry.IsRemapped() {
				args, err = appendTclaudeLayerProtectedAncestorPins(args, path, &hideRemounts, true)
				if err != nil {
					return nil, err
				}
			}
			args = appendTclaudeLayerProtectedRehides(
				args,
				path,
				protectedRoots,
				&hideRemounts,
			)
		case sandboxpolicy.MountHide:
			args = hideRemounts.appendHide(args, path)
			if tclaudeLayerPlanUsesConstructedRoot(plan) {
				args = appendTclaudeLayerAliasRepairs(
					args,
					path,
					plan.Aliases,
					protectedRoots,
					&hideRemounts,
				)
			}
			args = appendTclaudeLayerContractRepairs(
				args,
				path,
				existingPhase0WriteDirs,
				protectedRoots,
				&hideRemounts,
			)
			args = appendTclaudeLayerSocketBindRepairs(
				args,
				path,
				socketBinds,
				&hideRemounts,
			)
			// The resolver file is reopened during root construction, so an
			// ordinary deny on an ancestor — /run is the realistic one — would
			// otherwise shadow it and break name resolution with no notice.
			// Repaired like the agentd socket rather than left to chance.
			if resolverTarget != "" {
				args = appendTclaudeLayerSocketRepairs(
					args,
					path,
					[]string{resolverTarget},
					&hideRemounts,
				)
			}
		default:
			return nil, fmt.Errorf("mount plan entry %d has invalid mode %d", i, entry.Mode)
		}
	}
	// The attachment parent is daemon-owned shared state. Hide it after all
	// policy mounts, then reopen only this session's direct child. The parent's
	// read-only remount is non-recursive, so the child remains writable while
	// sibling names stay absent.
	//
	// The path comes from the session identity via
	// SpawnAttachmentsPrivateDir, so neither a profile nor the agent can steer
	// it. What becomes visible is this session's own attachment area, not
	// another session's directory. It is daemon-created and session-writable;
	// it holds the promoted attachment batch.
	for _, privateDir := range privateWriteDirs {
		args = hideRemounts.appendHide(args, privateDir.Parent)
		args = append(args, "--bind", privateDir.Current, privateDir.Current)
		hideRemounts.noteReplacement(privateDir.Current)
	}
	// These invariants are daemon-owned and deliberately land after both
	// profile replay and private-child reopening. A broad profile grant can
	// therefore neither reveal legacy OpenCode roots nor make shared install
	// and global-config trees writable.
	for _, path := range finalHideDirs {
		args = hideRemounts.appendHide(args, path)
	}
	if opaqueStateRoot != "" {
		args, err = appendTclaudeLayerOpaqueState(
			args, opaqueStateRoot, opaqueStateDirs)
		if err != nil {
			return nil, err
		}
	}
	for _, bind := range readOnlyBinds {
		exists, err := bwrapBindSourceExists(bind.Source)
		if err != nil {
			return nil, fmt.Errorf("daemon-final read-only source %q: %w", bind.Source, err)
		}
		if !exists {
			return nil, fmt.Errorf("daemon-final read-only source %q does not exist", bind.Source)
		}
		targetExists, err := bwrapBindSourceExists(bind.Target)
		if err != nil {
			return nil, fmt.Errorf("daemon-final read-only target %q: %w", bind.Target, err)
		}
		if !targetExists {
			return nil, fmt.Errorf("daemon-final read-only target %q does not exist", bind.Target)
		}
		hideRemounts.noteReplacement(bind.Target)
		args = append(args, "--ro-bind", bind.Source, bind.Target)
	}
	// Class 4: host tmux control is never profile-reachable.
	// This hide must be last: unlike ProtectedPaths, an ordinary profile may
	// grant a parent of the socket directory, and a later bind would otherwise
	// reopen the host tmux server.
	tmuxSocketDir, err := clcommon.TclaudeTmuxSocketDir()
	if err != nil {
		return nil, fmt.Errorf("resolve tclaude tmux socket directory: %w", err)
	}
	// If an ordinary ancestor hide is pending, create the class-4 mountpoint
	// while that tmpfs is still mutable. No wrapped process runs until all
	// setup operations finish, and the final tmpfs below still supplies the
	// unshadowable host-control view.
	if hideRemounts.hasActiveAncestor(tmuxSocketDir) {
		args = append(args, "--dir", tmuxSocketDir)
	}
	args = hideRemounts.appendRemounts(args)
	args = append(args,
		"--tmpfs", tmuxSocketDir,
		"--remount-ro", tmuxSocketDir,
	)
	return args, nil
}

// requireTclaudeLayerGuestMountpoint states the one host-side precondition a
// remapped mount has, and states it as a refusal rather than letting bubblewrap
// fail with an unattributable error.
//
// Under a CONSTRUCTED root the sandbox root is a fresh tmpfs, so bubblewrap
// creates the destination directory inside the namespace and nothing on the
// host has to exist. Under an INHERITED root the sandbox root IS the host root,
// bound read-only, so there is nowhere to create a new mountpoint: the directory
// must already exist on the host. This mirrors the existing daemon-final
// source→target bind, which has required an existing target since it was
// introduced.
//
// The condition is the root posture, not the network posture. Until TCL-798 the
// two were the same question, and this refusal was reachable for every host-open
// launch; a host-open plan that constructs its root to confine Unix sockets now
// creates the mountpoint like any other constructed root, so the refusal no
// longer applies there.
//
// A TMPFS entry has the same precondition for the same reason — bubblewrap has
// to ensure the destination directory exists before mounting on it — and it hits
// the case far more often than a remap does, because a scratch path like
// /scratch is precisely the kind of name that is not supposed to exist on the
// host. That is why the refusal names the root posture as the fix.
//
// tclaude deliberately does not mkdir the mountpoint itself. Creating host
// directories as a side effect of launching is the same failure the missing-
// source rule already refuses (see RenderMountPlanFromGrants): it would leave
// real directories behind on the operator's box for a rule that may never
// launch again.
func requireTclaudeLayerGuestMountpoint(
	index int,
	entry sandboxpolicy.MountEntry,
	plan sandboxpolicy.MountPlan,
) error {
	needsMountpoint := entry.IsRemapped() || entry.Mode == sandboxpolicy.MountTmpfs
	if !needsMountpoint || tclaudeLayerPlanUsesConstructedRoot(plan) {
		return nil
	}
	const inheritedRootRemedy = "or use a posture where tclaude constructs the root " +
		"(closed or filtered network access, an explicit unix_sockets rule, or filesystem_root: separate)"
	exists, err := bwrapBindSourceExists(entry.Path)
	if err != nil {
		return fmt.Errorf("mount plan entry %d sandbox mount point %q: %w", index, entry.Path, err)
	}
	if entry.Mode == sandboxpolicy.MountTmpfs {
		// A tmpfs has no source, so the remaining checks are stated in its own
		// terms: the mount point must exist, and it must be a directory, because
		// a temporary filesystem is always one.
		if !exists {
			return fmt.Errorf(
				"tclaude_layer_missing_mount_point: mount plan entry %d cannot mount a temporary filesystem at sandbox path %q because the sandbox root is the host root under the %s network posture with an inherited root, so the mount point must already exist on the host; create %q, %s",
				index, entry.Path, plan.NetworkPosture, entry.Path, inheritedRootRemedy)
		}
		targetIsFile, err := bwrapBindSourceIsFile(entry.Path)
		if err != nil {
			return fmt.Errorf("mount plan entry %d sandbox mount point %q: %w", index, entry.Path, err)
		}
		if targetIsFile {
			return fmt.Errorf(
				"tclaude_layer_mount_point_kind: mount plan entry %d cannot mount a temporary filesystem at sandbox path %q because the host path is a file and a temporary filesystem is a directory",
				index, entry.Path)
		}
		return nil
	}
	if !exists {
		return fmt.Errorf(
			"tclaude_layer_missing_mount_point: mount plan entry %d cannot mount %q at sandbox path %q because the sandbox root is the host root under the %s network posture with an inherited root, so the mount point must already exist on the host; create %q, %s",
			index, entry.SourcePath(), entry.Path, plan.NetworkPosture, entry.Path, inheritedRootRemedy)
	}
	// A file cannot be mounted over a directory, nor a directory over a file.
	// bubblewrap refuses the combination with a message that names neither the
	// rule nor the profile it came from, so state it here instead. Only the
	// inherited-root arm needs this: under a constructed root bubblewrap creates
	// the mount point itself, in the shape the source requires.
	sourceIsFile, err := bwrapBindSourceIsFile(entry.SourcePath())
	if err != nil {
		return fmt.Errorf("mount plan entry %d source %q: %w", index, entry.SourcePath(), err)
	}
	targetIsFile, err := bwrapBindSourceIsFile(entry.Path)
	if err != nil {
		return fmt.Errorf("mount plan entry %d sandbox mount point %q: %w", index, entry.Path, err)
	}
	if sourceIsFile != targetIsFile {
		return fmt.Errorf(
			"tclaude_layer_mount_point_kind: mount plan entry %d cannot mount %q at sandbox path %q because %s is a file and %s is a directory; an inherited root mounts onto the host mount point, so the two must be the same kind",
			index, entry.SourcePath(), entry.Path,
			mountKindSubject(sourceIsFile, entry.SourcePath(), entry.Path),
			mountKindSubject(!sourceIsFile, entry.SourcePath(), entry.Path))
	}
	return nil
}

func mountKindSubject(sourceSide bool, source, target string) string {
	if sourceSide {
		return "the host path " + source
	}
	return "the sandbox mount point " + target
}

// tclaudeLayerPlanUsesConstructedRoot is the applier's single reading of the
// TCL-798 decision. Every operation that only makes sense against a root
// tclaude built — the static OS surface, symlink aliases, socket binds, the
// mountpoint refusal above — asks this rather than re-deriving it from the
// network posture, which no longer answers the question.
func tclaudeLayerPlanUsesConstructedRoot(plan sandboxpolicy.MountPlan) bool {
	return plan.EffectiveRootPosture() == sandboxpolicy.RootConstructed
}

func appendTclaudeLayerOpaqueState(
	args []string,
	root string,
	stateDirs []string,
) ([]string, error) {
	root = filepath.Clean(root)
	if !filepath.IsAbs(root) || len(stateDirs) == 0 {
		return nil, fmt.Errorf("invalid OpenCode v4 opaque state contract")
	}
	cleanDirs := make([]string, len(stateDirs))
	for i, stateDir := range stateDirs {
		stateDir = filepath.Clean(stateDir)
		if !filepath.IsAbs(stateDir) || stateDir == root ||
			!sandboxpolicy.PathContainsOrEqual(root, stateDir) {
			return nil, fmt.Errorf("OpenCode v4 state-only reopen %q is outside %q",
				stateDir, root)
		}
		cleanDirs[i] = stateDir
	}
	// Cover the host agent child, including control.sock, then reopen only the
	// mutable XDG state directories. Bubblewrap resolves bind sources from the
	// host mount namespace before applying the operations, while destinations
	// are resolved in the new namespace; a same-path bind therefore reopens the
	// original host directory beneath the tmpfs without exposing control.sock.
	// The inherited listener fd remains the sole control authority inside the
	// server namespace.
	args = append(args, "--tmpfs", root)
	for _, stateDir := range cleanDirs {
		args = append(args,
			"--dir", filepath.Dir(stateDir),
			"--dir", stateDir,
			"--bind", stateDir, stateDir,
		)
	}
	return args, nil
}

// tclaudeLayerHideRemounts tracks the topmost exact-path operation without
// disturbing MountPlan order. The first sighting fixes deterministic flush
// order; later hide/replacement operations only update which mount currently
// owns that path.
type tclaudeLayerHideRemounts struct {
	order  []string
	active map[string]bool
}

func (r *tclaudeLayerHideRemounts) appendHide(args []string, path string) []string {
	if r.active == nil {
		r.active = make(map[string]bool)
	}
	r.noteAncestorReplacement(path)
	if _, seen := r.active[path]; !seen {
		r.order = append(r.order, path)
	}
	r.active[path] = true
	return append(args, "--tmpfs", path)
}

// appendTmpfs mounts a fresh writable temporary filesystem at path. It is
// exactly appendHide except for the flush: the operator asked for scratch
// space, so the mount must NOT be remounted read-only at the end. Recording the
// path as inactive rather than skipping the tracker entirely is what makes a
// later hide at the same path — or a later exact bind over it — behave the same
// way it does for every other mount.
func (r *tclaudeLayerHideRemounts) appendTmpfs(args []string, path string, sizeBytes uint64) []string {
	if r.active == nil {
		r.active = make(map[string]bool)
	}
	r.noteAncestorReplacement(path)
	if _, seen := r.active[path]; !seen {
		r.order = append(r.order, path)
	}
	r.active[path] = false
	// --size applies to the NEXT filesystem operation, so it must immediately
	// precede its own --tmpfs. Zero means the kernel default, which is what
	// bubblewrap does with no modifier at all.
	if sizeBytes > 0 {
		args = append(args, "--size", strconv.FormatUint(sizeBytes, 10))
	}
	return append(args, "--tmpfs", path)
}

func (r *tclaudeLayerHideRemounts) noteReplacement(path string) {
	r.noteAncestorReplacement(path)
	if _, tracked := r.active[path]; tracked {
		r.active[path] = false
	}
}

func describeModelTransportRequirementForPlatform(
	rules sandboxpolicy.NetworkRules,
	requirement harness.ModelTransportRequirement,
	goos string,
) string {
	detail := harness.DescribeModelTransportRequirementForRules(rules, requirement)
	// Same swap as the endpoint check above: the proxy engine installs no
	// synthetic name, so the requirement must be described in the spelling the
	// operator actually has to configure.
	if engine, err := sandboxpolicy.DeployedNetworkEngineForRules(rules); err == nil &&
		engine == sandboxpolicy.NetworkEngineProxy {
		return strings.ReplaceAll(
			detail, sandboxpolicy.FilteredNetworkHostLoopbackName, "localhost")
	}
	if goos == "darwin" {
		detail = strings.ReplaceAll(
			detail,
			sandboxpolicy.FilteredNetworkHostLoopbackName,
			"localhost",
		)
	}
	return detail
}

// validateModelTransportLoopbackForPlatform keeps the abstract loopback
// selector honest at the platform boundary. Linux's network namespace owns
// 127.0.0.1/::1 and reaches the host only through the synthetic mapping;
// Darwin Seatbelt filters the real host loopback directly and does not install
// the Linux-only synthetic hostname.
func validateModelTransportLoopbackForPlatform(
	h *harness.Harness,
	resolved harness.ResolvedModelTransport,
	goos string,
	engine sandboxpolicy.NetworkEngine,
) error {
	if strings.TrimSpace(resolved.BaseURL) == "" {
		return nil
	}
	parsed, err := url.Parse(strings.TrimSpace(resolved.BaseURL))
	if err != nil || parsed.Hostname() == "" {
		return nil // The harness-owned resolver reports the malformed endpoint.
	}
	host := strings.ToLower(parsed.Hostname())
	harnessName := ""
	if h != nil {
		harnessName = h.Name
	}
	// The proxy engine removes the asymmetry this function exists to police.
	// It installs no synthetic host-loopback mapping at all; the loopback
	// selector means "CONNECT localhost:P through the tclaude proxy, which
	// reaches real host loopback" (§4.5), identically on Linux and Darwin. So
	// under this engine the platform-specific spellings swap: localhost is
	// correct everywhere and needs no remedy, and the packet engine's synthetic
	// name resolves to nothing on either platform.
	if engine == sandboxpolicy.NetworkEngineProxy {
		if host != sandboxpolicy.FilteredNetworkHostLoopbackName {
			return nil
		}
		return &harness.SandboxCapabilityError{
			Harness: harnessName,
			Kind:    harness.SandboxCapabilityModelTransport,
			Message: fmt.Sprintf(
				"resolved provider endpoint %q uses the synthetic host-loopback name, which only the packet filtering engine installs; under the proxy filtering engine configure the provider for localhost, 127.0.0.1, or ::1 at the same port and author a loopback rule for it, choose a resolvable non-loopback provider, or use network open",
				resolved.BaseURL,
			),
		}
	}
	if goos == "darwin" &&
		host == sandboxpolicy.FilteredNetworkHostLoopbackName {
		return &harness.SandboxCapabilityError{
			Harness: harnessName,
			Kind:    harness.SandboxCapabilityModelTransport,
			Message: fmt.Sprintf(
				"resolved provider endpoint %q uses the Linux-only synthetic host-loopback name; on macOS configure the provider for localhost, 127.0.0.1, or ::1 at the same port, choose a resolvable non-loopback provider, or use network open",
				resolved.BaseURL,
			),
		}
	}
	if goos != "linux" {
		return nil
	}
	isLoopback := host == "localhost"
	if address, parseErr := netip.ParseAddr(host); parseErr == nil {
		isLoopback = address.IsLoopback()
	}
	if !isLoopback {
		return nil
	}
	port := 443
	if parsed.Scheme == "http" {
		port = 80
	}
	if rawPort := parsed.Port(); rawPort != "" {
		if parsedPort, parseErr := strconv.Atoi(rawPort); parseErr == nil {
			port = parsedPort
		}
	}
	return &harness.SandboxCapabilityError{
		Harness: harnessName,
		Kind:    harness.SandboxCapabilityModelTransport,
		Message: fmt.Sprintf(
			"resolved provider endpoint %q uses sandbox-private localhost on Linux; configure the provider for %s:%d to reach an explicitly allowed host-loopback service, choose a resolvable non-loopback provider, or use network open",
			resolved.BaseURL, sandboxpolicy.FilteredNetworkHostLoopbackName, port,
		),
	}
}

// noteAncestorReplacement deactivates child hides shadowed by a later mount.
// A protected re-hide emitted after the replacement will reactivate its exact
// path; a child left covered only by the new ancestor is not itself a visible
// mountpoint and must not receive --remount-ro at flush time.
//
// Both of this type's comparisons stay byte-exact. They are bookkeeping over
// paths bwrap will match literally, and their under-detection direction is
// already the conservative one: an unrecognized ancestor leaves a child hide
// ACTIVE rather than dropping it. Guard bias here would delete remounts, which
// is the widening direction.
func (r *tclaudeLayerHideRemounts) noteAncestorReplacement(path string) {
	for candidate, active := range r.active {
		if active && candidate != path && sandboxpolicy.PathContainsOrEqual(path, candidate) {
			r.active[candidate] = false
		}
	}
}

func (r *tclaudeLayerHideRemounts) hasActiveAncestor(path string) bool {
	for candidate, active := range r.active {
		if active && sandboxpolicy.PathContainsOrEqual(candidate, path) {
			return true
		}
	}
	return false
}

func (r *tclaudeLayerHideRemounts) appendRemounts(args []string) []string {
	for _, path := range r.order {
		if r.active[path] {
			args = append(args, "--remount-ro", path)
		}
	}
	return args
}

var tclaudeLayerStaticOSPaths = []string{
	"/usr",
	"/bin",
	"/sbin",
	"/lib",
	"/lib64",
	"/lib32",
	"/libx32",
	"/etc",
	"/opt",
}

const (
	tclaudeLayerConstructedRootTclaudeDir  = "/.tclaude"
	tclaudeLayerConstructedRootTclaudeBin  = "/.tclaude/bin"
	tclaudeLayerConstructedRootTclaudePath = "/.tclaude/bin/tclaude"
)

// TclaudeLayerConstructedRootTclaudePath is where a constructed root puts the
// tclaude CLI, for a resume that hands it to an in-pane extension.
const TclaudeLayerConstructedRootTclaudePath = tclaudeLayerConstructedRootTclaudePath

// tclaudeLayerTclaudeCLIPath is a seam for the real bubblewrap smoke, whose
// renderer runs inside a Go test executable but must project the separately
// built tclaude CLI. Production always resolves the active CLI through the
// shared sibling/PATH-aware resolver.
var tclaudeLayerTclaudeCLIPath = clcommon.SelfTclaudePath

func appendTclaudeLayerConstructedRootPathExport(exports string) string {
	return exports + "if [ -n \"${PATH:-}\" ]; then export PATH=" +
		tclaudeLayerConstructedRootTclaudeBin + ":\"$PATH\"; else export PATH=" +
		tclaudeLayerConstructedRootTclaudeBin + "; fi; "
}

// appendTclaudeLayerStaticOSRoot constructs the fixed executable/runtime
// surface approved for the isolated posture. Merged-usr aliases remain
// symlinks instead of becoming separate recursive host binds.
func appendTclaudeLayerStaticOSRoot(args []string) ([]string, error) {
	for _, path := range tclaudeLayerStaticOSPaths {
		info, err := os.Lstat(path)
		switch {
		case err == nil:
		case os.IsNotExist(err):
			continue
		default:
			return nil, fmt.Errorf("inspect isolated-root path %q: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return nil, fmt.Errorf("read isolated-root symlink %q: %w", path, err)
			}
			args = append(args, "--symlink", target, path)
			continue
		}
		args = append(args, "--ro-bind", path, path)
	}
	return args, nil
}

// appendTclaudeLayerTclaudeCLI keeps the coordination client available inside
// a constructed root. That root already allowlists the agentd socket, but a
// tclaude installed outside the fixed OS surface (for example ~/go/bin) would
// otherwise disappear with its parent directory.
//
// Exactly one resolved executable file is exposed, read-only, at a fixed PATH
// destination. The bind deliberately lands before operator policy replay: a
// later filesystem hide or replacement therefore still wins, and this
// coordination convenience cannot weaken any authored filesystem decision.
// SelfTclaudePath is resolved by the caller so the standalone tclaude-agentd
// binary selects the real tclaude CLI rather than binding itself.
func appendTclaudeLayerTclaudeCLI(args []string, candidate string) ([]string, error) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return nil, fmt.Errorf("resolve tclaude CLI for constructed root: path is empty")
	}
	absolute, err := filepath.Abs(candidate)
	if err != nil {
		return nil, fmt.Errorf("resolve tclaude CLI path %q: %w", candidate, err)
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, fmt.Errorf("resolve tclaude CLI path %q: %w", absolute, err)
	}
	resolved = filepath.Clean(resolved)
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("inspect tclaude CLI path %q: %w", resolved, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return nil, fmt.Errorf("tclaude CLI path %q is not an executable regular file", resolved)
	}
	path := os.Getenv("PATH")
	if path == "" {
		path = tclaudeLayerConstructedRootTclaudeBin
	} else {
		path = tclaudeLayerConstructedRootTclaudeBin + string(os.PathListSeparator) + path
	}
	return append(args,
		"--dir", tclaudeLayerConstructedRootTclaudeDir,
		"--dir", tclaudeLayerConstructedRootTclaudeBin,
		"--ro-bind", resolved, tclaudeLayerConstructedRootTclaudePath,
		"--setenv", "PATH", path,
	), nil
}

// tclaudeLayerHostResolverRuntimeRoot is the only directory outside the static
// OS surface a resolver symlink may point into. Distributions that manage
// /etc/resolv.conf dynamically (systemd-resolved, resolvconf, NetworkManager)
// all park the real file under /run.
// These two are variables only so a test can point the traversal below at a
// fixture instead of the developer's real resolver and real /run. Neither is
// reassigned in production.
var (
	tclaudeLayerHostResolverPath        = "/etc/resolv.conf"
	tclaudeLayerHostResolverRuntimeRoot = "/run"
)

// appendTclaudeLayerHostResolver keeps DNS working for a constructed root that
// still has the HOST network namespace.
//
// The static OS surface binds /etc read-only, so /etc/resolv.conf is present
// either way. On a systemd-resolved-class host it is a SYMLINK into /run, which
// the constructed root does not have, and following it inside the namespace
// lands on nothing. The isolated posture never noticed: it has no route to
// resolve names over. The filtered posture never noticed either: it installs
// its own broker resolv.conf. A host-open constructed root is the first posture
// where the host's real resolver has to survive root construction, so the
// target file is reopened read-only and its parents created.
//
// Only the resolver FILE is bound, never its directory. /run is exactly where
// the ambient sockets this posture exists to hide tend to live, so reopening
// the surrounding directory would hand back what the constructed root just took
// away.
//
// A target outside /run is deliberately not chased. tclaude does not know what
// such a layout means, and silently binding an arbitrary host path to make DNS
// work would be a wider hole than the failure it prevents; the launch proceeds
// and name resolution behaves as it does in any other constructed root.
// It returns the reopened target so plan replay can repair it after an ordinary
// ancestor hide, the same way the agentd socket is repaired; "" means nothing
// was reopened.
func appendTclaudeLayerHostResolver(
	args []string,
	plan sandboxpolicy.MountPlan,
) ([]string, string, error) {
	if plan.NetworkPosture != sandboxpolicy.NetworkHostOpen ||
		plan.EffectiveRootPosture() != sandboxpolicy.RootConstructed {
		// An inherited root already carries the real /run, and an isolated or
		// filtered posture has no host resolver to preserve. The caller only
		// reaches here for a constructed root; this restates the precondition
		// so the reopen cannot be moved somewhere it would widen a plan.
		return args, "", nil
	}
	resolver := tclaudeLayerHostResolverPath
	info, err := os.Lstat(resolver)
	switch {
	case err == nil:
	case os.IsNotExist(err):
		return args, "", nil
	default:
		return nil, "", fmt.Errorf("inspect host resolver %q: %w", resolver, err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		// A regular file arrives with the read-only /etc bind.
		return args, "", nil
	}
	target, err := filepath.EvalSymlinks(resolver)
	if err != nil {
		// A dangling resolver symlink is already broken on the host. Leave the
		// namespace matching it rather than failing the launch.
		return args, "", nil
	}
	target = filepath.Clean(target)
	if tclaudeLayerStaticOSRootProvides(target) {
		return args, "", nil
	}
	if !sandboxpolicy.PathContainsOrEqual(tclaudeLayerHostResolverRuntimeRoot, target) ||
		target == tclaudeLayerHostResolverRuntimeRoot {
		return args, "", nil
	}
	// The target must be a REGULAR FILE, and this check is load-bearing rather
	// than defensive. bwrap binds whatever it is given: a resolver symlink
	// pointing at a directory would recursively expose that whole /run subtree —
	// which is exactly where the ambient sockets this posture exists to hide
	// live — and one pointing at a socket would reopen an ambient socket
	// directly. Either would make the capability row's Partial rating untrue
	// while it discloses only the abstract-socket remainder. A host whose
	// resolv.conf points at a non-file cannot resolve names anyway, so refusing
	// to follow it costs nothing real.
	targetInfo, err := os.Stat(target)
	if err != nil || !targetInfo.Mode().IsRegular() {
		return args, "", nil
	}
	parents := []string{}
	for parent := filepath.Dir(target); ; parent = filepath.Dir(parent) {
		parents = append([]string{parent}, parents...)
		if parent == tclaudeLayerHostResolverRuntimeRoot {
			break
		}
	}
	for _, parent := range parents {
		args = append(args, "--dir", parent)
	}
	return append(args, "--ro-bind", target, target), target, nil
}

func appendTclaudeLayerAliases(
	args []string,
	aliases []sandboxpolicy.MountAlias,
) ([]string, error) {
	for i, alias := range aliases {
		link := filepath.Clean(alias.Link)
		target := filepath.Clean(alias.Target)
		if link == "." || !filepath.IsAbs(link) || link == string(filepath.Separator) {
			return nil, fmt.Errorf("mount alias %d has invalid link %q", i, alias.Link)
		}
		if target == "." || !filepath.IsAbs(target) {
			return nil, fmt.Errorf("mount alias %d has non-absolute target %q", i, alias.Target)
		}
		if tclaudeLayerStaticOSRootProvides(link) {
			continue
		}
		args = append(args, "--symlink", target, link)
	}
	return args, nil
}

func tclaudeLayerStaticOSRootProvides(path string) bool {
	for _, static := range tclaudeLayerStaticOSPaths {
		if sandboxpolicy.PathContainsOrEqual(static, path) {
			return true
		}
	}
	return false
}

func appendTclaudeLayerAliasRepairs(
	args []string,
	hide string,
	aliases []sandboxpolicy.MountAlias,
	protectedRoots []string,
	hideRemounts *tclaudeLayerHideRemounts,
) []string {
	for _, alias := range aliases {
		link := filepath.Clean(alias.Link)
		if hide == link || !sandboxpolicy.PathContainsOrEqual(hide, link) {
			continue
		}
		args = append(args, "--symlink", filepath.Clean(alias.Target), link)
		args = appendTclaudeLayerProtectedRehides(
			args,
			link,
			protectedRoots,
			hideRemounts,
		)
	}
	return args
}

func appendTclaudeLayerSocketRepairs(
	args []string,
	hide string,
	socketPaths []string,
	hideRemounts *tclaudeLayerHideRemounts,
) []string {
	for _, socket := range socketPaths {
		if hide != socket && sandboxpolicy.PathContainsOrEqual(hide, socket) {
			hideRemounts.noteReplacement(socket)
			args = append(args, "--ro-bind", socket, socket)
		}
	}
	return args
}

func appendTclaudeLayerSocketBindRepairs(
	args []string,
	hide string,
	binds []TclaudeLayerReadOnlyBind,
	hideRemounts *tclaudeLayerHideRemounts,
) []string {
	for _, bind := range binds {
		target := filepath.Clean(bind.Target)
		if hide != target && sandboxpolicy.PathContainsOrEqual(hide, target) {
			hideRemounts.noteReplacement(target)
			args = append(args, "--ro-bind", filepath.Clean(bind.Source), target)
		}
	}
	return args
}

// appendTclaudeLayerProtectedRehides is the Linux twin of the Seatbelt emitter's
// appendSeatbeltProtectedRehides, and carries the same bias for the same reason.
// A true answer EMITS A HIDE, so an unsettled case/NFC-folded nomination re-hides
// the protected root instead of leaving it exposed.
//
// Ordinary Linux filesystems are case-sensitive and the validator rejects
// ambiguous variant spellings upstream, so this is defense in depth rather than
// a currently open hole. The residual exposure it closes is a case-insensitive
// mount — vfat, exFAT, CIFS, ext4 casefold — hosting a protected root or grant.
func appendTclaudeLayerProtectedRehides(
	args []string,
	mountedPath string,
	protectedRoots []string,
	hideRemounts *tclaudeLayerHideRemounts,
) []string {
	for _, protected := range protectedRoots {
		if sandboxpolicy.GuardPathsIntersect(mountedPath, protected) {
			args = hideRemounts.appendHide(args, protected)
		}
	}
	return args
}

// appendTclaudeLayerProtectedAncestorPins self-binds every directory strictly
// between a writable same-path bind and a protected root beneath it.
// The protected re-hide is a mount on the protected root's dentry, and a
// mount moves with its parent: under a writable `~`, `mv ~/.tclaude ~/x`
// would succeed and leave a symlink-able hole at the protected path for the
// host daemon's next write. A directory that is itself a mount point cannot
// be renamed or removed (EBUSY), so pinning the chain closes that. The pin
// binds the same host directory the writable bind just exposed at the same
// path, so it changes nothing about what is visible or writable — new entries
// created under `~` or inside a pinned directory stay live. It must be emitted
// right after the writable bind and before the protected re-hides, which
// re-establish the protected roots on top of it.
//
// A missing chain directory is created first: the protected re-hide would
// create it anyway, after the pins, leaving it unpinned. A chain directory
// that is a SYMLINK (a dotfile-managed ~/.claude) cannot be pinned at all —
// a mount lands on the target, not the link — so the agent could replace the
// link and capture the host's next write. strict refuses that launch; the
// launch-contract callers pass false, keeping their pre-existing behavior.
func appendTclaudeLayerProtectedAncestorPins(
	args []string,
	mountedPath string,
	hideRemounts *tclaudeLayerHideRemounts,
	strict bool,
) ([]string, error) {
	pins, err := tclaudeLayerProtectedAncestorPins(mountedPath, strict)
	if err != nil {
		return nil, err
	}
	for _, pin := range pins {
		hideRemounts.noteReplacement(pin.path)
		if pin.create {
			args = append(args, "--perms", "0700", "--dir", pin.path)
		}
		args = append(args, "--bind", pin.path, pin.path)
	}
	return args, nil
}

// appendTclaudeLayerProtectedAncestorPinsBestEffort is the repair-path form:
// the repairs run inside helpers that cannot fail, and a pin source that
// cannot be inspected is simply not pinned there — the same directory was
// already pinned when its writable bind was first emitted.
func appendTclaudeLayerProtectedAncestorPinsBestEffort(
	args []string,
	mountedPath string,
	hideRemounts *tclaudeLayerHideRemounts,
) []string {
	pinned, err := appendTclaudeLayerProtectedAncestorPins(args, mountedPath, hideRemounts, false)
	if err != nil {
		return args
	}
	return pinned
}

type tclaudeLayerAncestorPin struct {
	path   string
	create bool
}

func tclaudeLayerProtectedAncestorPins(mountedPath string, strict bool) ([]tclaudeLayerAncestorPin, error) {
	resolved, err := sandboxpolicy.ProtectedPaths()
	if err != nil {
		return nil, fmt.Errorf("resolve protected sandbox roots: %w", err)
	}
	lexical, err := sandboxpolicy.LexicalProtectedPaths()
	if err != nil {
		return nil, err
	}
	mountedPath = filepath.Clean(mountedPath)
	seen := map[string]bool{}
	var pins []tclaudeLayerAncestorPin
	for _, protected := range append(resolved, lexical...) {
		if protected == mountedPath || !sandboxpolicy.PathContainsOrEqual(mountedPath, protected) {
			continue
		}
		// Walk up from the protected root's parent to just below the bind.
		var chain []string
		for dir := filepath.Dir(protected); dir != mountedPath; dir = filepath.Dir(dir) {
			if dir == filepath.Dir(dir) {
				chain = nil
				break
			}
			chain = append(chain, dir)
		}
		// Outermost first, so each pin lands on the view the previous one set.
		for i := len(chain) - 1; i >= 0; i-- {
			dir := chain[i]
			if seen[dir] {
				continue
			}
			info, err := os.Lstat(dir)
			switch {
			case os.IsNotExist(err):
				seen[dir] = true
				pins = append(pins, tclaudeLayerAncestorPin{path: dir, create: true})
				continue
			case err != nil:
				return nil, fmt.Errorf("protected-root ancestor %q: %w", dir, err)
			case info.Mode()&os.ModeSymlink != 0:
				if strict {
					return nil, fmt.Errorf(
						"tclaude’s sandbox cannot keep protected directory %q sealed under the writable rule for %q: %q is a symlink, which a mount cannot pin against replacement; grant narrower directories instead of %q",
						protected, mountedPath, dir, mountedPath)
				}
				// Nothing beneath a symlink is on this lexical chain.
				i = -1
				continue
			case !info.IsDir():
				// Not a directory: the protected root cannot exist beneath it.
				i = -1
				continue
			}
			seen[dir] = true
			pins = append(pins, tclaudeLayerAncestorPin{path: dir})
		}
	}
	return pins, nil
}

func appendTclaudeLayerContractRepairs(
	args []string,
	hide string,
	existingWriteDirs, protectedRoots []string,
	hideRemounts *tclaudeLayerHideRemounts,
) []string {
	repaired := make([]string, 0, len(existingWriteDirs))
	for _, writeDir := range existingWriteDirs {
		// An exact or narrower policy row wins. The launch seam refuses an
		// ordinary profile row at/below the harness state root separately;
		// workspace and agent-directory rows retain normal plan precedence.
		//
		// This comparison — like the alias and socket repairs above it — REOPENS
		// a path beneath a hide, so it keeps byte-exact containment. Only the
		// protected re-hides below it are refusal guards, and only they carry the
		// guard bias.
		if hide != writeDir && sandboxpolicy.PathContainsOrEqual(hide, writeDir) {
			hideRemounts.noteReplacement(writeDir)
			args = append(args, "--bind", writeDir, writeDir)
			args = appendTclaudeLayerProtectedAncestorPinsBestEffort(args, writeDir, hideRemounts)
			repaired = append(repaired, writeDir)
		}
	}
	// A repaired parent bind would cover an earlier protected child hide.
	// Restore every overlapping protected root after all repairs so protected
	// state still outranks launch-contract authority. Since TCL-791 these hides
	// are final: no later plan entry can reopen a protected path.
	for _, protected := range protectedRoots {
		for _, writeDir := range repaired {
			if sandboxpolicy.GuardPathsIntersect(writeDir, protected) {
				args = hideRemounts.appendHide(args, protected)
				break
			}
		}
	}
	return args
}

type tclaudeLayerHarnessStateRule struct {
	Path   string
	Access sandboxpolicy.Access
	// AllowNarrowerWrite admits an operator write grant STRICTLY BELOW this
	// rule instead of refusing the launch. Only the harness-config floor sets
	// it: the floor is tclaude's own default rather than a functional
	// requirement of the harness, so an operator naming a path inside a
	// floored directory is expressing intent, not conflicting with the
	// contract. The mount plan renders ancestors first, so the narrower RW
	// bind lands on top of the RO one and the floor still covers everything
	// the operator did not name.
	AllowNarrowerWrite bool
}

func tclaudeLayerHarnessStateRules(
	contract TclaudeLayerLaunchContract,
	stateRoot string,
) []tclaudeLayerHarnessStateRule {
	rules := make([]tclaudeLayerHarnessStateRule, 0,
		1+len(contract.StateDirs)+len(contract.ReadOnlyStateDirs)+
			len(contract.HarnessConfigFloor)+2*len(contract.ReadOnlyBinds))
	appendRule := func(path string, access sandboxpolicy.Access) {
		rules = append(rules, tclaudeLayerHarnessStateRule{Path: path, Access: access})
	}
	appendFloorRule := func(path string) {
		rules = append(rules, tclaudeLayerHarnessStateRule{
			Path: path, Access: sandboxpolicy.AccessRead, AllowNarrowerWrite: true,
		})
	}
	appendRule(stateRoot, sandboxpolicy.AccessWrite)
	for _, path := range contract.StateDirs {
		appendRule(path, sandboxpolicy.AccessWrite)
	}
	for _, path := range contract.ReadOnlyStateDirs {
		appendRule(path, sandboxpolicy.AccessRead)
	}
	for _, path := range contract.HarnessConfigFloor {
		appendFloorRule(path)
	}
	for _, bind := range contract.ReadOnlyBinds {
		appendRule(bind.Source, sandboxpolicy.AccessRead)
		appendRule(bind.Target, sandboxpolicy.AccessRead)
	}
	return rules
}

// validateTclaudeLayerHarnessStateRules is guard-biased like the protected-root
// checks around it, but the trade it makes is a different one and worth naming.
// Its refusal is FUNCTIONAL rather than a containment deny: it rejects an
// ordinary profile rule that would change the access the launch contract needs
// for harness state. A same-access row is redundant, not conflicting: profiles
// commonly grant a shared cache writable for every harness, and Copilot's
// generated baseline may independently require that exact cache writable.
// Refusing the duplicate would make two compatible sources of authority less
// composable than either source alone.
//
// The most-specific contract rule wins, just like an emitted mount plan. That
// distinction matters for OpenCode's read-only bin subtree inside its writable
// state root. The containment comparison remains guard-biased: if a
// case-folded spelling might reach state, only the selected rule's access is
// admitted; a different access still refuses rather than silently changing the
// contract.
func validateTclaudeLayerHarnessStateRules(
	stateRules []tclaudeLayerHarnessStateRule,
	profileFilesystem []sandboxpolicy.FilesystemGrant,
) error {
	for _, grant := range profileFilesystem {
		var matched *tclaudeLayerHarnessStateRule
		for index := range stateRules {
			candidate := &stateRules[index]
			if !sandboxpolicy.GuardContainsOrEqual(candidate.Path, grant.Path) {
				continue
			}
			if matched == nil || sandboxPathDepth(candidate.Path) > sandboxPathDepth(matched.Path) {
				matched = candidate
				continue
			}
			if sandboxPathDepth(candidate.Path) == sandboxPathDepth(matched.Path) &&
				candidate.Access != matched.Access {
				return fmt.Errorf(
					"tclaude’s sandbox harness state rules %q (%s) and %q (%s) ambiguously cover profile filesystem rule %q",
					matched.Path, matched.Access, candidate.Path, candidate.Access, grant.Path)
			}
		}
		if matched == nil || grant.Access == matched.Access {
			continue
		}
		if matched.AllowNarrowerWrite &&
			grant.Access == sandboxpolicy.AccessWrite &&
			filepath.Clean(grant.Path) != filepath.Clean(matched.Path) {
			// A deliberate narrower reopen beneath the harness-config floor,
			// not a conflict. The floor keeps the rest of the directory.
			continue
		}
		return fmt.Errorf(
			"tclaude’s sandbox profile filesystem rule %q (%s) is at or below harness state root %q, which requires %s access; refusing a launch with conflicting harness-state authority",
			grant.Path,
			grant.Access,
			matched.Path,
			matched.Access,
		)
	}
	return nil
}

func sandboxPathDepth(path string) int {
	path = filepath.Clean(path)
	if path == string(filepath.Separator) {
		return 0
	}
	return strings.Count(path, string(filepath.Separator))
}

func tclaudeLayerPhase0WriteDirs(
	contract TclaudeLayerLaunchContract,
	effective sandboxpolicy.EffectiveProfile,
) ([]string, error) {
	stateRoot := strings.TrimSpace(contract.StateRoot)
	if stateRoot == "" {
		var err error
		stateRoot, err = TclaudeLayerHarnessStateRoot(contract.HarnessName)
		if err != nil {
			return nil, err
		}
	}
	candidates := append([]string{stateRoot}, contract.WriteDirs...)
	runtimeWriteDirs, err := tclaudeLayerHarnessRuntimeWriteDirs(contract.HarnessName, effective.DarwinDisableKeychainWrite)
	if err != nil {
		return nil, err
	}
	candidates = append(candidates, runtimeWriteDirs...)
	agentDirectoryNames := make(map[string]bool, len(effective.AgentDirectories))
	for _, name := range effective.AgentDirectories {
		agentDirectoryNames[name] = true
	}
	for _, entry := range effective.Environment {
		if agentDirectoryNames[entry.Name] {
			candidates = append(candidates, entry.Value)
		}
	}
	out := make([]string, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, path := range candidates {
		path = filepath.Clean(strings.TrimSpace(path))
		if path == "." || !filepath.IsAbs(path) {
			return nil, fmt.Errorf("tclaude’s sandbox launch-contract path %q is not absolute", path)
		}
		if resolved, resolveErr := filepath.EvalSymlinks(path); resolveErr == nil {
			path = filepath.Clean(resolved)
		}
		if !seen[path] {
			seen[path] = true
			out = append(out, path)
		}
	}
	return out, nil
}

// TclaudeLayerHarnessStateRoot answers "where does THIS host keep the state
// root of the named harness", from the daemon's own environment. It is the
// answer BuildTclaudeLayerLaunchSpec uses when a caller supplies no state root
// of its own.
//
// Exported so a caller that must decide whether a persisted contract's state
// root is the host-derived one asks this question here rather than restating
// the formula: two places deriving "the OpenCode install state root" could
// disagree, and the disagreement would show up as a refused legitimate launch
// (TCL-907).
func TclaudeLayerHarnessStateRoot(harnessName string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory for harness state: %w", err)
	}
	switch harnessName {
	case harness.DefaultName:
		return filepath.Join(home, ".claude"), nil
	case harness.CodexName:
		if root := strings.TrimSpace(os.Getenv("CODEX_HOME")); root != "" {
			return root, nil
		}
		return filepath.Join(home, ".codex"), nil
	case harness.CopilotName:
		// Mirrors Copilot's own resolver (COPILOT_HOME ?? $HOME/.copilot) —
		// deliberately the same rule harness.CopilotSandboxBaseline applies, so
		// the launch contract's state root and the pre-approved grant catalog
		// can never name two different directories for one launch.
		if root := strings.TrimSpace(os.Getenv(harness.CopilotHomeEnvVar)); root != "" {
			return root, nil
		}
		return filepath.Join(home, ".copilot"), nil
	case harness.OpenCodeName:
		return filepath.Join(home, ".opencode"), nil
	case harness.GeminiName:
		// Gemini's own resolver: GEMINI_CLI_HOME replaces the home directory
		// and the state lives in its .gemini (harness.GeminiStateDir), so the
		// launch contract and the conversation store name one directory.
		if root := harness.GeminiStateDir(); root != "" {
			return root, nil
		}
		return filepath.Join(home, ".gemini"), nil
	case harness.PiName:
		// A pi launch passes its own walled agent directory, one per
		// conversation (harness.PreparePiWalledAgentDir), as the state root.
		// Without one (a plan preview) this names the directory holding the
		// walled directories for the operator's agent directory
		// ($PI_CODING_AGENT_DIR, else ~/.pi/agent). The operator's
		// directory is a read-only requirement and its session store a
		// writable one (piLayerPathRequirements).
		host := harness.PiAgentDir()
		if host == "" {
			host = filepath.Join(home, ".pi", "agent")
		}
		return harness.PiWalledAgentDir(host, "")
	case harness.AgyName:
		path := filepath.Join(home, ".gemini", "antigravity-cli")
		resolved, err := canonicalTclaudeLayerStatePath(path)
		if err != nil {
			return "", err
		}
		if resolved != path {
			return "", fmt.Errorf("agy sandbox directory %q must not contain links", path)
		}
		return path, nil
	case harness.OpenCode2Name:
		return openCode2LayerDir(home, ".local/share")
	case harness.VibeName:
		if root := harness.VibeHome(); root != "" {
			return root, nil
		}
		return filepath.Join(home, ".vibe"), nil
	case harness.ShellName:
		// Shell has no native state directory; keep a dedicated writable root
		// for the shared tclaude-layer launch contract rather than borrowing a
		// coding harness's credentials or runtime state.
		return filepath.Join(home, ".tclaude", "shell"), nil
	default:
		return "", fmt.Errorf("tclaude’s sandbox has no launch-contract state root for harness %q", harnessName)
	}
}

func tclaudeLayerOpenCodeStateDirs() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home directory for OpenCode state: %w", err)
	}
	xdgRoot := func(envName string, fallback ...string) string {
		if root := strings.TrimSpace(os.Getenv(envName)); root != "" {
			return root
		}
		return filepath.Join(append([]string{home}, fallback...)...)
	}
	dirs := []string{
		filepath.Join(xdgRoot("XDG_DATA_HOME", ".local", "share"), "opencode"),
		filepath.Join(xdgRoot("XDG_CACHE_HOME", ".cache"), "opencode"),
		filepath.Join(xdgRoot("XDG_CONFIG_HOME", ".config"), "opencode"),
		filepath.Join(xdgRoot("XDG_STATE_HOME", ".local", "state"), "opencode"),
	}
	for index, path := range dirs {
		path, err = canonicalTclaudeLayerStatePath(path)
		if err != nil {
			return nil, fmt.Errorf("resolve OpenCode state directory %q: %w", dirs[index], err)
		}
		dirs[index] = path
	}
	return dirs, nil
}

func canonicalTclaudeLayerStatePath(path string) (string, error) {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "." || !filepath.IsAbs(path) {
		return "", fmt.Errorf("path %q is not absolute", path)
	}
	ancestor := path
	var suffix []string
	for {
		_, err := os.Lstat(ancestor)
		if err == nil {
			resolved, err := filepath.EvalSymlinks(ancestor)
			if err != nil {
				return "", err
			}
			info, err := os.Stat(resolved)
			if err != nil {
				return "", err
			}
			if !info.IsDir() {
				return "", fmt.Errorf("existing ancestor %q is not a directory", ancestor)
			}
			for index := len(suffix) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, suffix[index])
			}
			return filepath.Clean(resolved), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return "", err
		}
		suffix = append(suffix, filepath.Base(ancestor))
		ancestor = parent
	}
}

func sandboxDirsForEffective(
	effective sandboxpolicy.EffectiveProfile,
	access sandboxpolicy.Access,
) []string {
	out := make([]string, 0, len(effective.Filesystem))
	for _, grant := range effective.Filesystem {
		// A remapped grant has no single path that means both "the host
		// directory" and "where it appears", so it cannot ride a bare path list.
		// remappedGrantsForEffective carries it instead.
		if grant.Access == access && !grant.IsRemapped() {
			out = append(out, grant.Path)
		}
	}
	return out
}

// remappedGrantsForEffective returns the rules a bare path list cannot express.
func remappedGrantsForEffective(
	effective sandboxpolicy.EffectiveProfile,
) []sandboxpolicy.FilesystemGrant {
	var out []sandboxpolicy.FilesystemGrant
	for _, grant := range effective.Filesystem {
		if grant.IsRemapped() {
			out = append(out, grant)
		}
	}
	return out
}

// validateRemappedGuestPathsAgainstContract refuses a mount that would land on
// top of a path the launch itself requires. Launch-contract and agentd-floor
// binds are applied BEFORE the policy plan replays, so a remapped mount covering
// one of them would shadow it — the workspace, a Git admin directory, harness
// state, or the control socket would simply be gone, and the harness would fail
// in a way that points nowhere near the rule that caused it.
func validateRemappedGuestPathsAgainstContract(
	remapped []sandboxpolicy.FilesystemGrant,
	contractDirs []string,
) error {
	for _, grant := range remapped {
		guest := grant.GuestPath()
		for _, dir := range contractDirs {
			dir = CanonicalSandboxPath(dir)
			if dir == "" {
				continue
			}
			if sandboxpolicy.GuardContainsOrEqual(guest, dir) {
				return fmt.Errorf(
					"unsupported_sandbox_profile_mount_path: mounting %q at sandbox path %q would shadow the launch-required directory %q",
					grant.Path, guest, dir)
			}
		}
	}
	return nil
}

// validateTmpfsPathsAgainstContract refuses a temporary filesystem that would
// cover a directory the launch itself requires. Containment runs in the same
// direction the remapped-mount check uses: a tmpfs AT or ABOVE a contract
// directory hides it, while one strictly beneath is ordinary
// most-specific-wins and is allowed.
//
// BOTH spellings of the mount are compared, and that is the whole subtlety. An
// authored tmpfs path stays lexical — it names a position in a namespace that
// does not exist yet, so normalization deliberately does not resolve it — while
// the contract directories here are canonicalized. Comparing only the lexical
// spelling would let a row authored through an existing symlink (say
// /scratch-link, which resolves to the workspace) pass this gate and then have
// bubblewrap resolve the destination through that symlink and mount an empty
// filesystem over the workspace. This mirrors what normalizeTmpfs already does
// for the protected roots, and for the same reason.
func validateTmpfsPathsAgainstContract(
	mounts []sandboxpolicy.TmpfsMount,
	contractDirs []string,
) error {
	for _, mount := range mounts {
		spellings := []string{mount.Path}
		if canonical := CanonicalSandboxPath(mount.Path); canonical != "" &&
			canonical != mount.Path {
			spellings = append(spellings, canonical)
		}
		for _, dir := range contractDirs {
			dir = CanonicalSandboxPath(dir)
			if dir == "" {
				continue
			}
			for _, spelling := range spellings {
				if sandboxpolicy.GuardContainsOrEqual(spelling, dir) {
					return fmt.Errorf(
						"unsupported_sandbox_profile_tmpfs: a temporary filesystem at sandbox path %q would shadow the launch-required directory %q",
						mount.Path, dir)
				}
			}
		}
	}
	return nil
}

// sandboxDenyCoversEffectivePath stays on the byte-exact lexical comparison, and
// the audit that converted this file's protected-root guards deliberately left it
// alone. A true answer here does not refuse anything: it adds the path to the
// launch-contract READ dirs, reopening it despite the deny. Guard bias at a site
// where true grants access is a fail-open, not a hardening.
func sandboxDenyCoversEffectivePath(
	effective sandboxpolicy.EffectiveProfile,
	path string,
) bool {
	path = CanonicalSandboxPath(path)
	if path == "" {
		return false
	}
	for _, grant := range effective.Filesystem {
		if grant.Access != sandboxpolicy.AccessDeny || grant.Path == path {
			continue
		}
		if sandboxpolicy.PathContainsOrEqual(grant.Path, path) {
			return true
		}
	}
	return false
}

func sandboxLaunchContractReadDirsForEffective(
	effective sandboxpolicy.EffectiveProfile,
	candidates ...string,
) []string {
	all := append([]string(nil), candidates...)
	all = append(all, sandboxDirsForEffective(effective, sandboxpolicy.AccessWrite)...)
	agentDirectoryNames := make(map[string]bool, len(effective.AgentDirectories))
	for _, name := range effective.AgentDirectories {
		agentDirectoryNames[name] = true
	}
	for _, entry := range effective.Environment {
		if agentDirectoryNames[entry.Name] {
			all = append(all, entry.Value)
		}
	}
	var out []string
	for _, candidate := range all {
		candidate = CanonicalSandboxPath(candidate)
		if candidate == "" || !sandboxDenyCoversEffectivePath(effective, candidate) {
			continue
		}
		out = AppendUniqueDir(out, candidate)
	}
	sort.Strings(out)
	return out
}

// ValidateTclaudeLayerHarness rejects unsupported platforms and topologies
// where the wrapped pane cannot contain the process that executes tools.
func ValidateTclaudeLayerHarness(harnessName string) error {
	return validateTclaudeLayerHarness(harnessName)
}

func tclaudeLayerWrapsPane(harnessName string) bool {
	return harnessName != harness.OpenCodeName
}

// TclaudeLayerUsesServerBoundary reports whether the harness's authoritative
// tool executor is a separately managed, non-interactive server rather than
// the pane process.
func TclaudeLayerUsesServerBoundary(harnessName string) bool {
	return !tclaudeLayerWrapsPane(harnessName)
}

// bwrapBindSourceIsFile reports whether a bind endpoint is a regular file
// rather than a directory. A missing path answers false; the caller has already
// established that both endpoints exist before asking.
func bwrapBindSourceIsFile(path string) (bool, error) {
	info, err := os.Stat(path)
	switch {
	case err == nil:
		return info.Mode().IsRegular(), nil
	case os.IsNotExist(err):
		return false, nil
	default:
		return false, err
	}
}

// visibleLinkedFile returns the real location of a read-only file entry that
// names a symlink the sandbox sees anyway, through the host root. bubblewrap
// can't use an absolute link as a mountpoint ("Can't create file at …"): it
// would follow it out of the root it is building. Installers do put such links
// on PATH, Homebrew's casks among them. Where the link itself is hidden, the
// entry still creates it, as a file with the target's content.
func visibleLinkedFile(plan sandboxpolicy.MountPlan, index int, protectedRoots []string) (string, bool) {
	entry := plan.Entries[index]
	path := filepath.Clean(entry.Path)
	if entry.Mode != sandboxpolicy.MountRO || entry.IsRemapped() || tclaudeLayerPlanUsesConstructedRoot(plan) {
		return "", false
	}
	// Every step of the chain has to be the host's own, seen at its own path:
	// mounting at the end of it must not reopen what an earlier entry hid. A
	// folder that is itself a link is left alone.
	hostOwn := func(step string) bool {
		if dir, err := filepath.EvalSymlinks(filepath.Dir(step)); err != nil || dir != filepath.Dir(step) {
			return false
		}
		if slices.ContainsFunc(protectedRoots, func(root string) bool { return sandboxpolicy.PathContainsOrEqual(root, step) }) {
			return false
		}
		for _, earlier := range slices.Backward(plan.Entries[:index]) {
			if sandboxpolicy.PathContainsOrEqual(filepath.Clean(earlier.Path), step) {
				return !earlier.IsRemapped() && (earlier.Mode == sandboxpolicy.MountRO || earlier.Mode == sandboxpolicy.MountRW)
			}
		}
		return true
	}
	step := path
	for range 40 {
		info, err := os.Lstat(step)
		if err != nil || !hostOwn(step) {
			return "", false
		}
		if info.Mode()&os.ModeSymlink == 0 {
			// Clean drops a ".." before a linked folder is followed, so ask the
			// system where the chain really ends.
			real, err := filepath.EvalSymlinks(path)
			return step, err == nil && real == step && step != path && info.Mode().IsRegular()
		}
		target, err := os.Readlink(step)
		if err != nil {
			return "", false
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(step), target)
		}
		step = filepath.Clean(target)
	}
	return "", false
}

func bwrapBindSourceExists(path string) (bool, error) {
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return true, nil
	case os.IsNotExist(err):
		// Policy authoring intentionally permits future paths. Never create one
		// on the host merely to make a bind possible.
		return false, nil
	default:
		return false, err
	}
}

const tclaudeLayerRouteHelperCommand = "tclaude-layer-route-helper"
const tclaudeLayerRouteHelperBootstrapCommand = "tclaude-layer-route-helper-bootstrap"
const tclaudeLayerRouteHelperCLI = "tclaude"

func wrapTclaudeLayerRouteHelper(binary string, helper TclaudeLayerRouteHelper, harnessCommand string) (string, error) {
	if runtime.GOOS != "linux" {
		return "", fmt.Errorf("linux group-route helper is unavailable on %s", runtime.GOOS)
	}
	if strings.TrimSpace(binary) == "" {
		return "", errors.New("route helper launch binary is required")
	}
	if helper.CredentialFD <= 0 {
		return "", errors.New("route helper credential FD is required")
	}
	cli := tclaudeLayerRouteHelperCLI
	if path := strings.TrimSpace(helper.BinaryPath); path != "" {
		cli = path
	}
	args := []string{
		clcommon.ShellQuoteArg(cli), "session", tclaudeLayerRouteHelperCommand,
		"--socket", clcommon.ShellQuoteArg(helper.SocketPath),
		"--agent-id", clcommon.ShellQuoteArg(helper.AgentID),
		"--conv-id", clcommon.ShellQuoteArg(helper.ConvID),
		"--launch-generation", clcommon.ShellQuoteArg(helper.LaunchGeneration),
		"--credential-fd", strconv.Itoa(helper.CredentialFD),
	}
	for _, groupID := range helper.GroupIDs {
		args = append(args, "--group-id", clcommon.ShellQuoteArg(strconv.FormatInt(groupID, 10)))
	}
	command := strings.Join(args, " ")
	// Keep the bearer read in the helper process and wait for its readiness
	// marker before the harness is exec'd. The helper and shell close the
	// inherited descriptor before the harness starts.
	readyFIFO := "/tmp/tclaude-route-helper-ready-$$"
	bootstrap := "route_helper_ready_fifo=" + readyFIFO + "; " +
		"mkfifo \"$route_helper_ready_fifo\" || exit 126; " +
		command + " >\"$route_helper_ready_fifo\" 2>&1 & route_helper_pid=$!; " +
		"IFS= read -r route_helper_ready <\"$route_helper_ready_fifo\"; route_helper_ready_status=$?; " +
		"rm -f -- \"$route_helper_ready_fifo\"; " +
		"if [ $route_helper_ready_status -ne 0 ] || [ \"$route_helper_ready\" != ready ]; then " +
		"kill \"$route_helper_pid\" 2>/dev/null; wait \"$route_helper_pid\" 2>/dev/null; exit 126; fi; "
	closeCredentialFD := fmt.Sprintf("eval 'exec %d<&-' || exit 126; ", helper.CredentialFD)
	// Keep the shell as the helper's parent until the harness exits. The EXIT
	// cleanup therefore covers normal completion, terminal teardown, and a
	// harness crash; the helper cannot be reparented as an orphan inside the
	// Bubblewrap namespace. It retries agentd failures itself, preserving route
	// channels across daemon restarts.
	return bootstrap + closeCredentialFD + "route_helper_cleanup() { kill \"$route_helper_pid\" 2>/dev/null; wait \"$route_helper_pid\" 2>/dev/null; }; trap route_helper_cleanup EXIT; trap 'exit 129' HUP; trap 'exit 130' INT; trap 'exit 143' TERM; " + harnessCommand + "; route_helper_status=$?; exit $route_helper_status", nil
}

func bwrapCommand(
	binary string,
	phase0WriteDirs []string,
	privateWriteDirs []TclaudeLayerPrivateWriteDir,
	finalHideDirs []string,
	readOnlyBinds []TclaudeLayerReadOnlyBind,
	socketPaths []string,
	plan sandboxpolicy.MountPlan,
	harnessCommand string,
) (string, error) {
	args, err := bwrapArgsWithDaemonFinal(
		phase0WriteDirs, plan, privateWriteDirs, finalHideDirs, readOnlyBinds,
		socketPaths, "", nil)
	if err != nil {
		return "", err
	}
	command := clcommon.ShellQuoteArg(binary)
	for _, arg := range args {
		command += " " + clcommon.ShellQuoteArg(arg)
	}
	// Harness spawners return a safe shell command rather than argv. Keep that
	// contract intact inside the namespace instead of reparsing it here.
	command += sandboxExecShellPrefix() + clcommon.ShellQuoteArg(harnessCommand)
	return command, nil
}
