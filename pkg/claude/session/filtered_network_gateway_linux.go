//go:build linux

package session

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"golang.org/x/sys/unix"
)

const (
	tclaudeLayerFilteredBootstrapCommand = "tclaude-layer-filtered-bootstrap"
	filteredNetworkPolicyEncodingLimit   = 64 << 10
	filteredNetworkBootstrapBinaryFD     = 4
	filteredNetworkPolicyFD              = 5
	filteredNetworkHostsFD               = 6
	filteredNetworkResolvFD              = 7
	filteredNetworkPastaReadyTimeout     = 5 * time.Second
	filteredNetworkBootstrapSyncPath     = "/tmp/.tclaude-filtered-sync.sock"
	filteredNetworkDNSDescriptorCount    = 3
)

// The packet gateway's four sealed inputs end at filteredNetworkResolvFD, and
// the shared relay fd arithmetic in sandbox_bwrap.go is written against that
// count: the OpenCode launcher's preserved descriptors begin immediately after
// it. This is a compile-time pin, not a comment — adding a fifth sealed input
// here without raising tclaudeLayerPacketEngineDescriptors fails the build,
// rather than shipping an inherited relay that names two fds nothing installed.
var _ = [1]struct{}{}[filteredNetworkResolvFD-
	(tclaudeLayerRelayStatusFD+tclaudeLayerPacketEngineDescriptors)]

func filteredNetworkHelperEnv() []string {
	return []string{
		"PATH=/usr/sbin:/usr/bin:/sbin:/bin",
		"LANG=C",
		"LC_ALL=C",
	}
}

// filteredNetworkNsenterArgs is the argv (excluding the nsenter binary) the
// supervisor uses to install the base nft ruleset into the sandbox's private
// network namespace from OUTSIDE bubblewrap's AppArmor confinement. The two
// preserved descriptors are the netns's OWNING user namespace (fd 3) and the
// netns itself (fd 4); installBasePolicy opens them and passes them as
// ExtraFiles, which land at those fixed fd numbers in the nsenter child.
//
// --preserve-credentials is required: bubblewrap sets setgroups=deny on the
// sandbox userns, so nsenter's default setgroups() call would fail. The default
// namespace-root mode lands at uid 0. Caller-identity mode explicitly selects
// uid/gid 0 after setns so the helpers retain the capabilities granted in the
// owning user namespace. Keeping --preserve-credentials alongside those
// selectors suppresses nsenter's otherwise failing pre-setns setgroups call.
// This spelling is portable to util-linux releases before --keep-caps.
func filteredNetworkNsenterArgs(nftPath string, preserveCallerIdentity ...bool) []string {
	args := []string{
		"--preserve-credentials",
	}
	if len(preserveCallerIdentity) > 0 && preserveCallerIdentity[0] {
		args = append(args, "--setuid=0", "--setgid=0")
	}
	return append(args,
		"--user=/proc/self/fd/3",
		"--net=/proc/self/fd/4",
		"--",
		nftPath, "-f", "-",
	)
}

type preparedFilteredNetworkRelay struct {
	SetupArgs    []string
	Command      []string
	Files        []*os.File
	SyncListener *net.UnixListener
	Sync         *net.UnixConn
	PastaPath    string
	PastaPIDFile string
	Rules        sandboxpolicy.FilteredNetworkRuleSet
	// Policy is the rendered nft ruleset. It is installed by the supervisor via
	// installBasePolicy rather than inside the sandbox, because bubblewrap's
	// stock AppArmor profile denies all capabilities to the sandboxed process.
	Policy       string
	NsenterPath  string
	NFTPath      string
	DNSUpstreams []string
	DNSHosts     map[string][]netip.Addr
	DNSBroker    *filteredNetworkDNSBroker
	DNSWait      <-chan error
	// DNS descriptors are adopted in waitPolicyReady and consumed by
	// startDNSBroker, which runs only after the base policy is installed so the
	// broker never mutates sets the base ruleset has not yet declared.
	dnsUDP          *net.UDPConn
	dnsTCP          *net.TCPListener
	dnsNFTAuthority *os.File
	// sandboxNetns pins the sandbox network namespace at the moment its peer
	// identity is validated in waitPolicyReady, so installBasePolicy operates on
	// exactly that namespace and pasta is launched through its owning userns.
	sandboxNetns           *os.File
	preserveCallerIdentity bool
}

func encodeFilteredNetworkRelayPolicy(plan sandboxpolicy.MountPlan) (string, error) {
	if plan.NetworkPosture != sandboxpolicy.NetworkFiltered ||
		plan.FilteredNetwork == nil {
		return "", fmt.Errorf("filtered relay requires a compiled network plan")
	}
	if _, err := sandboxpolicy.RenderFilteredNetworkNFT(*plan.FilteredNetwork); err != nil {
		return "", err
	}
	data, err := json.Marshal(plan.FilteredNetwork)
	if err != nil {
		return "", fmt.Errorf("encode filtered network policy: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(data)
	if len(encoded) > filteredNetworkPolicyEncodingLimit {
		return "", fmt.Errorf("filtered network policy exceeds the relay encoding limit")
	}
	return encoded, nil
}

func prepareFilteredNetworkRelay(
	encoded string,
	preserveCallerIdentity ...bool,
) (_ preparedFilteredNetworkRelay, retErr error) {
	if strings.TrimSpace(encoded) == "" {
		return preparedFilteredNetworkRelay{}, nil
	}
	if len(encoded) > filteredNetworkPolicyEncodingLimit {
		return preparedFilteredNetworkRelay{}, fmt.Errorf("filtered network policy exceeds the relay encoding limit")
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return preparedFilteredNetworkRelay{}, fmt.Errorf("decode filtered network policy: %w", err)
	}
	var ir sandboxpolicy.FilteredNetworkRuleSet
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&ir); err != nil {
		return preparedFilteredNetworkRelay{}, fmt.Errorf("parse filtered network policy: %w", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return preparedFilteredNetworkRelay{}, err
	}
	policy, err := sandboxpolicy.RenderFilteredNetworkNFT(ir)
	if err != nil {
		return preparedFilteredNetworkRelay{}, fmt.Errorf("validate filtered network policy: %w", err)
	}
	preserve := len(preserveCallerIdentity) > 0 && preserveCallerIdentity[0]
	executables, err := resolveFilteredNetworkExecutables(preserve)
	if err != nil {
		return preparedFilteredNetworkRelay{}, err
	}
	hostHosts, err := os.ReadFile("/etc/hosts")
	if err != nil && !os.IsNotExist(err) {
		return preparedFilteredNetworkRelay{}, fmt.Errorf("read host /etc/hosts: %w", err)
	}
	dnsHosts, err := parseFilteredNetworkHostMappings(hostHosts)
	if err != nil {
		return preparedFilteredNetworkRelay{}, err
	}
	hosts, err := sandboxpolicy.FilteredNetworkHostsFile(hostHosts)
	if err != nil {
		return preparedFilteredNetworkRelay{}, err
	}
	resolvConf, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return preparedFilteredNetworkRelay{}, fmt.Errorf(
			"read host /etc/resolv.conf: %w", err)
	}
	resolvDestination, resolvDirs, err := filteredNetworkResolvMount(
		"/etc/resolv.conf", "/run")
	if err != nil {
		return preparedFilteredNetworkRelay{}, err
	}
	dnsUpstreams, err := parseFilteredNetworkDNSUpstreams(resolvConf)
	if err != nil {
		return preparedFilteredNetworkRelay{}, err
	}
	pidDir, err := os.MkdirTemp("", "tclaude-filtered-pasta-")
	if err != nil {
		return preparedFilteredNetworkRelay{}, fmt.Errorf("create pasta readiness directory: %w", err)
	}
	if err := os.Chmod(pidDir, 0o700); err != nil {
		_ = os.RemoveAll(pidDir)
		return preparedFilteredNetworkRelay{}, fmt.Errorf("secure pasta readiness directory: %w", err)
	}
	syncHostPath := filepath.Join(pidDir, "bootstrap.sock")
	syncListener, err := net.ListenUnix(
		"unixpacket",
		&net.UnixAddr{Name: syncHostPath, Net: "unixpacket"},
	)
	if err != nil {
		_ = os.RemoveAll(pidDir)
		return preparedFilteredNetworkRelay{}, fmt.Errorf(
			"create filtered-network readiness listener: %w", err)
	}
	if err := os.Chmod(syncHostPath, 0o600); err != nil {
		_ = syncListener.Close()
		_ = os.RemoveAll(pidDir)
		return preparedFilteredNetworkRelay{}, fmt.Errorf(
			"secure filtered-network readiness listener: %w", err)
	}
	files := []*os.File{}
	closePrepared := func() {
		_ = syncListener.Close()
		for _, file := range files {
			_ = file.Close()
		}
		_ = os.RemoveAll(pidDir)
	}
	defer func() {
		if retErr != nil {
			closePrepared()
		}
	}()
	self, err := os.Open("/proc/self/exe")
	if err != nil {
		return preparedFilteredNetworkRelay{}, fmt.Errorf("open filtered-network bootstrap image: %w", err)
	}
	files = append(files, self)
	policyFile, err := sealedFilteredNetworkData(
		"tclaude-filtered-policy", []byte(policy), 0o400)
	if err != nil {
		return preparedFilteredNetworkRelay{}, err
	}
	files = append(files, policyFile)
	hostsFile, err := sealedFilteredNetworkData(
		"tclaude-filtered-hosts", hosts, 0o444)
	if err != nil {
		return preparedFilteredNetworkRelay{}, err
	}
	files = append(files, hostsFile)
	resolvFile, err := sealedFilteredNetworkData(
		"tclaude-filtered-resolv", sandboxpolicy.FilteredNetworkResolvConf(), 0o444)
	if err != nil {
		return preparedFilteredNetworkRelay{}, err
	}
	files = append(files, resolvFile)
	// THE COUNT, checked against the constant the shared relay fd arithmetic is
	// written against, not merely commented. The compile-time pin beside those
	// constants catches a RENUMBERING; only this catches an APPENDED
	// descriptor, which shifts the launcher's preserved pair while every fd
	// constant still reads the same. Refusing here is fail-closed: the launch
	// does not start, rather than telling the inherited relay to name two
	// descriptors bubblewrap installed one higher.
	if len(files) != tclaudeLayerPacketEngineDescriptors {
		return preparedFilteredNetworkRelay{}, fmt.Errorf(
			"packet gateway prepared %d sealed descriptors, but the relay fd contract is written for %d",
			len(files), tclaudeLayerPacketEngineDescriptors)
	}
	setupArgs := []string{
		"--ro-bind", syncHostPath, filteredNetworkBootstrapSyncPath,
		"--perms", "0500",
		"--file", strconv.Itoa(filteredNetworkBootstrapBinaryFD),
		sandboxpolicy.FilteredNetworkBootstrapPath,
		"--perms", "0400",
		"--ro-bind-data", strconv.Itoa(filteredNetworkPolicyFD),
		sandboxpolicy.FilteredNetworkNFTPolicyPath,
		"--perms", "0444",
		"--ro-bind-data", strconv.Itoa(filteredNetworkHostsFD),
		"/etc/hosts",
	}
	setupArgs = appendFilteredNetworkResolvDirs(setupArgs, resolvDirs)
	setupArgs = append(setupArgs,
		"--perms", "0444",
		"--ro-bind-data", strconv.Itoa(filteredNetworkResolvFD),
		resolvDestination,
	)
	// The sandboxed bootstrap holds no capabilities: it only binds DNS listeners
	// in the fresh namespace and gates the harness exec. The base nft policy is
	// installed from the supervisor (installBasePolicy) after the namespace is up.
	return preparedFilteredNetworkRelay{
		SetupArgs: setupArgs,
		Command: []string{
			sandboxpolicy.FilteredNetworkBootstrapPath,
			"session",
			tclaudeLayerFilteredBootstrapCommand,
			"--",
		},
		Files:                  files,
		SyncListener:           syncListener,
		PastaPath:              executables.Pasta,
		PastaPIDFile:           filepath.Join(pidDir, "pasta.pid"),
		Rules:                  ir,
		Policy:                 policy,
		NsenterPath:            executables.Nsenter,
		NFTPath:                executables.NFT,
		DNSUpstreams:           dnsUpstreams,
		DNSHosts:               dnsHosts,
		preserveCallerIdentity: preserve,
	}, nil
}

func filteredNetworkResolvMount(
	path string,
	runtimeRoot string,
) (destination string, createDirs []string, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", nil, fmt.Errorf(
			"inspect host resolver path %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return filepath.Clean(path), nil, nil
	}
	destination, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, fmt.Errorf(
			"resolve host resolver symlink %s: %w", path, err)
	}
	destination = filepath.Clean(destination)
	runtimeRoot = filepath.Clean(runtimeRoot)
	configRoot := filepath.Dir(filepath.Clean(path))
	switch {
	case sandboxpolicy.PathContainsOrEqual(configRoot, destination):
		return destination, nil, nil
	case sandboxpolicy.PathContainsOrEqual(runtimeRoot, destination):
	default:
		return "", nil, fmt.Errorf(
			"host resolver symlink %s resolves outside supported %s or %s roots: %s",
			path, configRoot, runtimeRoot, destination)
	}
	parent := filepath.Dir(destination)
	relative, err := filepath.Rel(runtimeRoot, parent)
	if err != nil || relative == ".." ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", nil, fmt.Errorf(
			"host resolver target %s escapes runtime root %s",
			destination, runtimeRoot)
	}
	createDirs = append(createDirs, runtimeRoot)
	if relative != "." {
		current := runtimeRoot
		for _, part := range strings.Split(relative, string(filepath.Separator)) {
			current = filepath.Join(current, part)
			createDirs = append(createDirs, current)
		}
	}
	return destination, createDirs, nil
}

func appendFilteredNetworkResolvDirs(
	args []string,
	dirs []string,
) []string {
	for index, dir := range dirs {
		if index == 0 {
			// The main bubblewrap plan already created this private runtime
			// filesystem before any authored Unix-socket binds beneath it.
			continue
		}
		args = append(args, "--dir", dir)
	}
	return args
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); errors.Is(err, io.EOF) {
		return nil
	} else if err != nil {
		return fmt.Errorf("parse filtered network policy trailer: %w", err)
	}
	return fmt.Errorf("filtered network policy has trailing JSON data")
}

func sealedFilteredNetworkData(name string, data []byte, mode os.FileMode) (*os.File, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, fmt.Errorf("create sealed %s: %w", name, err)
	}
	file := os.NewFile(uintptr(fd), name)
	fail := func(err error) (*os.File, error) {
		_ = file.Close()
		return nil, err
	}
	if err := file.Chmod(mode); err != nil {
		return fail(fmt.Errorf("set sealed %s mode: %w", name, err))
	}
	if _, err := file.Write(data); err != nil {
		return fail(fmt.Errorf("write sealed %s: %w", name, err))
	}
	const seals = unix.F_SEAL_SEAL | unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_WRITE
	if _, err := unix.FcntlInt(file.Fd(), unix.F_ADD_SEALS, seals); err != nil {
		return fail(fmt.Errorf("seal %s: %w", name, err))
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return fail(fmt.Errorf("rewind sealed %s: %w", name, err))
	}
	return file, nil
}

func (p *preparedFilteredNetworkRelay) Close() {
	if p == nil {
		return
	}
	if p.Sync != nil {
		_ = p.Sync.Close()
	}
	if p.SyncListener != nil {
		_ = p.SyncListener.Close()
	}
	if p.DNSBroker != nil {
		p.DNSBroker.Close()
	}
	// Adopted DNS descriptors that startDNSBroker never consumed (e.g. a failed
	// base-policy install) are released here; the broker owns them otherwise.
	if p.dnsUDP != nil {
		_ = p.dnsUDP.Close()
	}
	if p.dnsTCP != nil {
		_ = p.dnsTCP.Close()
	}
	if p.dnsNFTAuthority != nil {
		_ = p.dnsNFTAuthority.Close()
	}
	if p.sandboxNetns != nil {
		_ = p.sandboxNetns.Close()
	}
	for _, file := range p.Files {
		_ = file.Close()
	}
	if p.PastaPIDFile != "" {
		_ = os.RemoveAll(filepath.Dir(p.PastaPIDFile))
	}
}

func (p *preparedFilteredNetworkRelay) waitPolicyReady(namespacePID int) error {
	if p == nil || p.SyncListener == nil {
		return nil
	}
	if err := p.SyncListener.SetDeadline(
		time.Now().Add(filteredNetworkPastaReadyTimeout),
	); err != nil {
		return err
	}
	sync, err := p.SyncListener.AcceptUnix()
	if err != nil {
		return fmt.Errorf("accept filtered-network bootstrap readiness: %w", err)
	}
	p.Sync = sync
	_ = p.SyncListener.Close()
	p.SyncListener = nil
	_ = os.Remove(filepath.Join(filepath.Dir(p.PastaPIDFile), "bootstrap.sock"))
	if err := validateFilteredNetworkSyncPeer(sync, namespacePID); err != nil {
		return err
	}
	// Pin the validated namespace by fd immediately, so installBasePolicy acts on
	// exactly this namespace even if the sandbox PID is later reused.
	netFD, err := unix.Open(
		filepath.Join("/proc", strconv.Itoa(namespacePID), "ns", "net"),
		unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("pin sandbox network namespace: %w", err)
	}
	p.sandboxNetns = os.NewFile(uintptr(netFD), "sandbox-netns")
	if err := sync.SetReadDeadline(time.Now().Add(filteredNetworkPastaReadyTimeout)); err != nil {
		return err
	}
	buffer := make([]byte, 128)
	oob := make([]byte, unix.CmsgSpace(filteredNetworkDNSDescriptorCount*4))
	n, oobn, flags, _, err := sync.ReadMsgUnix(buffer, oob)
	if err != nil {
		return fmt.Errorf("wait for filtered-network nft policy: %w", err)
	}
	if flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 {
		return fmt.Errorf("filtered-network bootstrap readiness was truncated")
	}
	if string(buffer[:n]) != sandboxpolicy.FilteredNetworkBootstrapReady {
		return fmt.Errorf("filtered-network bootstrap returned invalid readiness")
	}
	files, err := receiveFilteredNetworkDNSDescriptors(oob[:oobn])
	if err != nil {
		return err
	}
	defer func() {
		for _, file := range files {
			_ = file.Close()
		}
	}()
	packetConn, err := net.FilePacketConn(files[0])
	if err != nil {
		return fmt.Errorf("adopt filtered DNS UDP listener: %w", err)
	}
	udp, ok := packetConn.(*net.UDPConn)
	if !ok {
		_ = packetConn.Close()
		return fmt.Errorf("filtered DNS UDP descriptor has the wrong socket type")
	}
	listener, err := net.FileListener(files[1])
	if err != nil {
		_ = udp.Close()
		return fmt.Errorf("adopt filtered DNS TCP listener: %w", err)
	}
	tcp, ok := listener.(*net.TCPListener)
	if !ok {
		_ = udp.Close()
		_ = listener.Close()
		return fmt.Errorf("filtered DNS TCP descriptor has the wrong socket type")
	}
	nftAuthority, err := duplicateFilteredNetworkFile(files[2], "filtered-dns-nft")
	if err != nil {
		_ = udp.Close()
		_ = tcp.Close()
		return err
	}
	// The DNS broker is not started here. The base nft policy must be installed
	// first (installBasePolicy) so the broker never adds elements to sets the
	// ruleset has not yet declared; startDNSBroker consumes these descriptors.
	p.dnsUDP = udp
	p.dnsTCP = tcp
	p.dnsNFTAuthority = nftAuthority
	return sync.SetReadDeadline(time.Time{})
}

// installBasePolicy loads the rendered nft ruleset into the sandbox's private
// network namespace from the supervisor, which runs outside bubblewrap's
// AppArmor confinement. It joins the user namespace that OWNS the netns
// (resolved via NS_GET_USERNS, not the sandbox child's possibly-nested inner
// userns) and the netns itself, then runs nft. The join is delegated to nsenter
// because setns(CLONE_NEWUSER) is illegal from the multithreaded Go runtime;
// nsenter is single-threaded C.
func (p *preparedFilteredNetworkRelay) installBasePolicy(namespacePID int) error {
	if p == nil {
		return nil
	}
	// An active filtered relay with no rendered ruleset must fail closed rather
	// than launch the sandbox with pasta attached and no policy (unfiltered
	// egress). The nil no-op above covers only a zero-value non-filtered relay.
	if strings.TrimSpace(p.Policy) == "" {
		return fmt.Errorf(
			"filtered-network relay is active but has no rendered policy to install")
	}
	if p.NsenterPath == "" || p.NFTPath == "" {
		return fmt.Errorf("filtered-network policy install is missing its helper paths")
	}
	netFile := p.sandboxNetns
	if netFile == nil {
		if namespacePID <= 0 {
			return fmt.Errorf("filtered-network policy install requires a namespace pid")
		}
		netFD, err := unix.Open(
			filepath.Join("/proc", strconv.Itoa(namespacePID), "ns", "net"),
			unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("open sandbox network namespace: %w", err)
		}
		netFile = os.NewFile(uintptr(netFD), "sandbox-netns")
		defer func() { _ = netFile.Close() }()
	}
	// Keep a namespace pinned by waitPolicyReady open for pasta, which must join
	// this netns through its owning user namespace rather than the sandbox
	// child's nested identity namespace.
	ownerFD, err := unix.IoctlRetInt(int(netFile.Fd()), unix.NS_GET_USERNS)
	if err != nil {
		return fmt.Errorf("resolve owning user namespace of sandbox netns: %w", err)
	}
	ownerFile := os.NewFile(uintptr(ownerFD), "sandbox-owner-userns")
	defer func() { _ = ownerFile.Close() }()
	// ExtraFiles land at fd 3, 4 in the child with close-on-exec cleared, matching
	// the /proc/self/fd references in filteredNetworkNsenterArgs.
	cmd := exec.Command(
		p.NsenterPath,
		filteredNetworkNsenterArgs(p.NFTPath, p.preserveCallerIdentity)...,
	)
	cmd.Env = filteredNetworkHelperEnv()
	cmd.Stdin = strings.NewReader(p.Policy)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	cmd.ExtraFiles = []*os.File{ownerFile, netFile}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf(
			"install filtered-network base policy in sandbox namespace: %w", err)
	}
	return nil
}

// startDNSBroker builds and starts the DNS broker from the descriptors adopted
// in waitPolicyReady. It runs only after installBasePolicy so the sets the
// broker mutates already exist.
//
// The broker mutates nft sets from the supervisor over the NETLINK_NETFILTER
// socket the sandbox bootstrap opened (dnsNFTAuthority). That socket is now
// created with zero capabilities in the sandbox, yet the mutations succeed:
// nfnetlink gates each message on the sender's authority in the netns's owning
// user namespace, and the supervisor is that namespace's euid owner, so it
// holds CAP_NET_ADMIN there — the same authority installBasePolicy relies on.
func (p *preparedFilteredNetworkRelay) startDNSBroker() error {
	if p == nil || p.dnsUDP == nil {
		return nil
	}
	broker, err := newFilteredNetworkDNSBroker(
		p.Rules, p.dnsUDP, p.dnsTCP, p.dnsNFTAuthority,
		hostFilteredDNSExchange(p.DNSUpstreams, p.DNSHosts),
	)
	if err != nil {
		return err
	}
	// The broker now owns these descriptors and closes them on teardown.
	p.dnsUDP = nil
	p.dnsTCP = nil
	p.dnsNFTAuthority = nil
	p.DNSBroker = broker
	p.DNSWait = broker.Start()
	return nil
}

func receiveFilteredNetworkDNSDescriptors(oob []byte) ([]*os.File, error) {
	messages, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return nil, fmt.Errorf("parse filtered DNS descriptor handoff: %w", err)
	}
	var descriptors []int
	for _, message := range messages {
		rights, rightsErr := unix.ParseUnixRights(&message)
		if rightsErr != nil {
			for _, descriptor := range descriptors {
				_ = unix.Close(descriptor)
			}
			return nil, fmt.Errorf(
				"parse filtered DNS descriptor rights: %w", rightsErr)
		}
		descriptors = append(descriptors, rights...)
	}
	if len(descriptors) != filteredNetworkDNSDescriptorCount {
		for _, descriptor := range descriptors {
			_ = unix.Close(descriptor)
		}
		return nil, fmt.Errorf(
			"filtered DNS descriptor handoff has %d descriptors (want %d)",
			len(descriptors), filteredNetworkDNSDescriptorCount,
		)
	}
	files := make([]*os.File, 0, len(descriptors))
	for index, descriptor := range descriptors {
		files = append(files, os.NewFile(
			uintptr(descriptor), fmt.Sprintf("filtered-dns-%d", index)))
	}
	return files, nil
}

func duplicateFilteredNetworkFile(source *os.File, name string) (*os.File, error) {
	descriptor, err := unix.Dup(int(source.Fd()))
	if err != nil {
		return nil, fmt.Errorf("duplicate %s descriptor: %w", name, err)
	}
	unix.CloseOnExec(descriptor)
	return os.NewFile(uintptr(descriptor), name), nil
}

func validateFilteredNetworkSyncPeer(conn *net.UnixConn, namespacePID int) error {
	if conn == nil || namespacePID <= 0 {
		return fmt.Errorf("filtered-network readiness peer contract is invalid")
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return fmt.Errorf("inspect filtered-network readiness peer: %w", err)
	}
	var credential *unix.Ucred
	var socketErr error
	if err := raw.Control(func(fd uintptr) {
		credential, socketErr = unix.GetsockoptUcred(
			int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return fmt.Errorf("inspect filtered-network readiness socket: %w", err)
	}
	if socketErr != nil {
		return fmt.Errorf("authenticate filtered-network readiness peer: %w", socketErr)
	}
	if credential == nil || credential.Pid <= 0 {
		return fmt.Errorf("filtered-network readiness peer has no process identity")
	}
	expectedNamespace, err := os.Readlink(
		filepath.Join("/proc", strconv.Itoa(namespacePID), "ns/net"))
	if err != nil {
		return fmt.Errorf("inspect filtered-network namespace identity: %w", err)
	}
	peerNamespace, err := os.Readlink(
		filepath.Join("/proc", strconv.Itoa(int(credential.Pid)), "ns/net"))
	if err != nil {
		return fmt.Errorf("inspect filtered-network readiness peer namespace: %w", err)
	}
	if peerNamespace != expectedNamespace {
		return fmt.Errorf("filtered-network readiness peer is outside the sandbox network namespace")
	}
	return nil
}

func (p *preparedFilteredNetworkRelay) releaseHarness() error {
	if p == nil || p.Sync == nil {
		return nil
	}
	if _, err := p.Sync.Write([]byte("gateway-ready")); err != nil {
		return fmt.Errorf("release filtered-network harness gate: %w", err)
	}
	return nil
}

func (p *preparedFilteredNetworkRelay) startPasta(
	namespacePID int,
) (*exec.Cmd, <-chan error, error) {
	if p == nil || p.PastaPath == "" {
		return nil, nil, nil
	}
	if !p.preserveCallerIdentity {
		args := filteredNetworkPastaArgs(p.PastaPIDFile, namespacePID)
		cmd := exec.Command(p.PastaPath, args...)
		cmd.Env = filteredNetworkHelperEnv()
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
		cmd.SysProcAttr = filteredNetworkPastaProcAttr()
		return startFilteredNetworkPasta(cmd, p.PastaPIDFile)
	}
	if p.NsenterPath == "" {
		return nil, nil, fmt.Errorf("filtered-network pasta is missing the nsenter path")
	}
	if namespacePID <= 0 {
		return nil, nil, fmt.Errorf("filtered-network pasta requires a namespace pid")
	}
	netFile := p.sandboxNetns
	if netFile == nil {
		netFD, err := unix.Open(
			filepath.Join("/proc", strconv.Itoa(namespacePID), "ns", "net"),
			unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, nil, fmt.Errorf("open sandbox network namespace for pasta: %w", err)
		}
		netFile = os.NewFile(uintptr(netFD), "sandbox-netns-pasta")
		defer func() { _ = netFile.Close() }()
	}
	ownerFD, err := unix.IoctlRetInt(int(netFile.Fd()), unix.NS_GET_USERNS)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve owning user namespace for pasta: %w", err)
	}
	ownerFile := os.NewFile(uintptr(ownerFD), "sandbox-owner-userns-pasta")
	defer func() { _ = ownerFile.Close() }()

	args := filteredNetworkPastaLaunchArgs(
		p.PastaPath, p.PastaPIDFile, namespacePID)
	cmd := exec.Command(p.NsenterPath, args...)
	cmd.Env = filteredNetworkHelperEnv()
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	// Enter the user namespace that OWNS the network namespace before pasta
	// starts. pasta closes inherited descriptors during its initial isolation,
	// so it cannot consume the owner fd itself; nsenter consumes fd 3 first and
	// then execs pasta. pasta remains in the host network namespace until it
	// joins the live sandbox process's netns in --netns-only mode.
	cmd.ExtraFiles = []*os.File{ownerFile}
	cmd.SysProcAttr = filteredNetworkPastaProcAttr()
	return startFilteredNetworkPasta(cmd, p.PastaPIDFile)
}

// filteredNetworkPastaProcAttr ties pasta to the relay (it dies with it) and
// keeps it out of the pane's foreground process group. pasta runs in the
// foreground and handles no terminal ^C itself; in that group the soft
// exit's extra ^C presses would kill it, and the relay, seeing its gateway
// gone, would kill the sandbox fail-closed while the harness is still
// shutting down (see survivePaneTerminalInterrupts).
func filteredNetworkPastaProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL, Setpgid: true}
}

func startFilteredNetworkPasta(
	cmd *exec.Cmd,
	pidFile string,
) (*exec.Cmd, <-chan error, error) {
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("start filtered-network pasta gateway: %w", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	deadline := time.Now().Add(filteredNetworkPastaReadyTimeout)
	for {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr == nil {
				if pid != cmd.Process.Pid {
					_ = cmd.Process.Kill()
					<-waitCh
					return nil, nil, fmt.Errorf("pasta readiness pid is invalid")
				}
				return cmd, waitCh, nil
			}
		} else if !os.IsNotExist(err) {
			_ = cmd.Process.Kill()
			<-waitCh
			return nil, nil, fmt.Errorf("read pasta readiness: %w", err)
		}
		select {
		case waitErr := <-waitCh:
			return nil, nil, fmt.Errorf("pasta exited before readiness: %w", waitErr)
		default:
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			<-waitCh
			return nil, nil, fmt.Errorf("pasta readiness timed out after %s", filteredNetworkPastaReadyTimeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func filteredNetworkPastaArgs(pidFile string, namespacePID int) []string {
	return []string{
		"--foreground",
		"--quiet",
		"--config-net",
		// Give the namespace an IPv6 default route to pasta's emulated
		// gateway. The reserved fd00::2 host-loopback mapping must not depend
		// on an unrelated route existing in the host's selected template.
		"--gateway", sandboxpolicy.FilteredNetworkGatewayIPv6,
		"--no-map-gw",
		"--map-guest-addr", "none",
		"--map-host-loopback", sandboxpolicy.FilteredNetworkLoopbackIPv4,
		"--map-host-loopback", sandboxpolicy.FilteredNetworkLoopbackIPv6,
		"--tcp-ports", "none",
		"--udp-ports", "none",
		"--tcp-ns", "none",
		"--udp-ns", "none",
		"--no-splice",
		"--pid", pidFile,
		strconv.Itoa(namespacePID),
	}
}

func filteredNetworkPastaLaunchArgs(
	pastaPath string,
	pidFile string,
	namespacePID int,
) []string {
	return []string{
		"--preserve-credentials",
		"--setuid=0",
		"--setgid=0",
		"--user=/proc/self/fd/3",
		"--",
		pastaPath,
		"--foreground",
		"--quiet",
		"--config-net",
		// Give the namespace an IPv6 default route to pasta's emulated
		// gateway. The reserved fd00::2 host-loopback mapping must not depend
		// on an unrelated route existing in the host's selected template.
		"--gateway", sandboxpolicy.FilteredNetworkGatewayIPv6,
		"--no-map-gw",
		"--map-guest-addr", "none",
		"--map-host-loopback", sandboxpolicy.FilteredNetworkLoopbackIPv4,
		"--map-host-loopback", sandboxpolicy.FilteredNetworkLoopbackIPv6,
		"--tcp-ports", "none",
		"--udp-ports", "none",
		"--tcp-ns", "none",
		"--udp-ns", "none",
		"--no-splice",
		"--pid", pidFile,
		"--netns-only",
		"--netns", filepath.Join(
			"/proc", strconv.Itoa(namespacePID), "ns", "net"),
	}
}

func tclaudeLayerFilteredBootstrapCmd() *cobra.Command {
	return &cobra.Command{
		Use:    tclaudeLayerFilteredBootstrapCommand + " -- <command> [args...]",
		Short:  "Bind filtered-network DNS listeners and enter the harness (internal)",
		Hidden: true,
		Args:   cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return runTclaudeLayerFilteredBootstrap(args)
		},
	}
}

// runTclaudeLayerFilteredBootstrap runs INSIDE the sandbox. It no longer holds
// any capability and does not install the nft policy: it binds the DNS
// listeners in the fresh network namespace, hands them to the supervisor, waits
// for the gateway (base policy + pasta) to come up, then execs the harness. The
// supervisor installs the base nft policy from outside the sandbox, where it is
// not subject to bubblewrap's AppArmor capability denial.
func runTclaudeLayerFilteredBootstrap(command []string) error {
	if len(command) == 0 {
		return fmt.Errorf("filtered-network bootstrap contract is invalid")
	}
	dnsFiles, err := openFilteredNetworkDNSDescriptors()
	if err != nil {
		return err
	}
	defer func() {
		for _, file := range dnsFiles {
			_ = file.Close()
		}
	}()
	sync, err := net.DialUnix(
		"unixpacket",
		nil,
		&net.UnixAddr{Name: filteredNetworkBootstrapSyncPath, Net: "unixpacket"},
	)
	if err != nil {
		return fmt.Errorf("connect filtered-network readiness channel: %w", err)
	}
	rights := unix.UnixRights(
		int(dnsFiles[0].Fd()), int(dnsFiles[1].Fd()), int(dnsFiles[2].Fd()))
	if _, _, err := sync.WriteMsgUnix(
		[]byte(sandboxpolicy.FilteredNetworkBootstrapReady), rights, nil,
	); err != nil {
		_ = sync.Close()
		return fmt.Errorf("signal filtered-network namespace readiness: %w", err)
	}
	buffer := make([]byte, 64)
	n, err := sync.Read(buffer)
	if err != nil {
		_ = sync.Close()
		return fmt.Errorf("wait for filtered-network gateway readiness: %w", err)
	}
	if string(buffer[:n]) != "gateway-ready" {
		_ = sync.Close()
		return fmt.Errorf("filtered-network gateway returned invalid readiness")
	}
	if err := sync.Close(); err != nil {
		return fmt.Errorf("close filtered-network readiness authority: %w", err)
	}
	if err := dropFilteredNetworkBootstrapCapabilities(); err != nil {
		return err
	}
	_ = os.Remove(sandboxpolicy.FilteredNetworkBootstrapPath)
	_ = os.Remove(sandboxpolicy.FilteredNetworkNFTPolicyPath)
	executable := command[0]
	if !filepath.IsAbs(executable) {
		var err error
		executable, err = exec.LookPath(executable)
		if err != nil {
			return fmt.Errorf("resolve filtered-network harness executable: %w", err)
		}
	}
	return unix.Exec(executable, command, os.Environ())
}

func openFilteredNetworkDNSDescriptors() ([]*os.File, error) {
	address := net.JoinHostPort(
		sandboxpolicy.FilteredNetworkDNSIPv4,
		strconv.Itoa(sandboxpolicy.FilteredNetworkDNSListenerPort),
	)
	udpAddress, err := net.ResolveUDPAddr("udp4", address)
	if err != nil {
		return nil, fmt.Errorf("resolve filtered DNS UDP listener: %w", err)
	}
	udp, err := net.ListenUDP("udp4", udpAddress)
	if err != nil {
		return nil, fmt.Errorf("bind filtered DNS UDP listener: %w", err)
	}
	closeAll := func(files ...*os.File) {
		_ = udp.Close()
		for _, file := range files {
			if file != nil {
				_ = file.Close()
			}
		}
	}
	tcpAddress, err := net.ResolveTCPAddr("tcp4", address)
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("resolve filtered DNS TCP listener: %w", err)
	}
	tcp, err := net.ListenTCP("tcp4", tcpAddress)
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("bind filtered DNS TCP listener: %w", err)
	}
	udpFile, err := udp.File()
	if err != nil {
		_ = tcp.Close()
		closeAll()
		return nil, fmt.Errorf("export filtered DNS UDP listener: %w", err)
	}
	tcpFile, err := tcp.File()
	_ = udp.Close()
	_ = tcp.Close()
	if err != nil {
		closeAll(udpFile)
		return nil, fmt.Errorf("export filtered DNS TCP listener: %w", err)
	}
	nftFD, err := unix.Socket(
		unix.AF_NETLINK,
		unix.SOCK_RAW|unix.SOCK_CLOEXEC,
		unix.NETLINK_NETFILTER,
	)
	if err != nil {
		closeAll(udpFile, tcpFile)
		return nil, fmt.Errorf("create filtered DNS nft authority: %w", err)
	}
	if err := unix.Bind(nftFD, &unix.SockaddrNetlink{
		Family: unix.AF_NETLINK,
	}); err != nil {
		_ = unix.Close(nftFD)
		closeAll(udpFile, tcpFile)
		return nil, fmt.Errorf("bind filtered DNS nft authority: %w", err)
	}
	nftFile := os.NewFile(uintptr(nftFD), "filtered-dns-nft")
	return []*os.File{udpFile, tcpFile, nftFile}, nil
}

func dropFilteredNetworkBootstrapCapabilities() error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("set no-new-privileges before filtered harness exec: %w", err)
	}
	_ = unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0)
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	data := [2]unix.CapUserData{}
	if err := unix.Capset(&header, &data[0]); err != nil {
		return fmt.Errorf("drop filtered-network bootstrap capabilities: %w", err)
	}
	current := [2]unix.CapUserData{}
	if err := unix.Capget(&header, &current[0]); err != nil {
		return fmt.Errorf("verify filtered-network capability drop: %w", err)
	}
	for _, set := range current {
		if set.Effective != 0 || set.Permitted != 0 || set.Inheritable != 0 {
			return fmt.Errorf("filtered-network bootstrap retained Linux capabilities")
		}
	}
	return nil
}

func filteredNetworkRelayPrefix(plan sandboxpolicy.MountPlan) (string, error) {
	if plan.NetworkPosture != sandboxpolicy.NetworkFiltered {
		return "", nil
	}
	encoded, err := encodeFilteredNetworkRelayPolicy(plan)
	if err != nil {
		return "", err
	}
	prefix := " --filtered-network-policy " + clcommon.ShellQuoteArg(encoded)
	prefix += " --filtered-network-preserve-caller-identity"
	return prefix, nil
}
