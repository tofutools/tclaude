package agentd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"syscall"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/sandboxproxy"
)

// A browser's "Copy image" puts one still frame of a moving picture on the clipboard, and
// beside it the picture's address. The dashboard's chat asks here for the picture itself, as
// the page may not read another site's answer.
//
// So agentd requests an address that some web page chose. That must not become a way into
// what only this machine can reach: only the operator's dashboard may ask, only a public
// address is connected to, whatever a name or a redirect leads to, nothing of the operator
// is sent along, and only a picture comes back.

const (
	chatOriginalMaxBytes     = spawnAttachmentMaxFileBytes
	chatOriginalMaxRedirects = 4
	chatOriginalTimeout      = 10 * time.Second
	chatOriginalMaxURL       = 8 << 10
	// chatOriginalAtOnce bounds the memory that the pictures take.
	chatOriginalAtOnce = 3
)

var chatOriginalSlots = make(chan struct{}, chatOriginalAtOnce)

// errChatOriginalAddress is a refusal of an address, before anything is sent to it.
var errChatOriginalAddress = errors.New("this address is not one on the public web")

// chatOriginalMayDial decides on every connection, by the address that is really connected
// to. Tests swap it, as their servers are on this machine.
var chatOriginalMayDial = publicWebAddress

// publicWebAddress reports whether to is a web server's port at a public address outside of
// this machine's own networks.
func publicWebAddress(to netip.AddrPort) bool {
	addr := to.Addr().Unmap().WithZone("")
	if to.Port() != 80 && to.Port() != 443 {
		return false
	}
	if !addr.IsGlobalUnicast() || sandboxproxy.IsReservedDestination(addr) {
		return false
	}
	if addr.Is6() && (!globalIPv6.Contains(addr) || ietfIPv6.Contains(addr)) {
		return false
	}
	own, err := chatOriginalOwnAddrs()
	if err != nil {
		return false
	}
	for _, a := range own {
		if n, ok := a.(*net.IPNet); ok && ownNetwork(n).Contains(addr) {
			return false
		}
	}
	return true
}

// chatOriginalOwnAddrs are the addresses of this machine. Tests swap it.
var chatOriginalOwnAddrs = net.InterfaceAddrs

// ownNetwork is the network around one of this machine's addresses. With IPv6 a router or
// a printer beside it has a public address too, and a site's other subnets are in the same
// /48 at the most.
func ownNetwork(n *net.IPNet) netip.Prefix {
	ip, ok := netip.AddrFromSlice(n.IP)
	if !ok {
		return netip.Prefix{}
	}
	ip = ip.Unmap()
	bits, _ := n.Mask.Size()
	if ip.Is6() {
		bits = min(bits, 48)
	}
	return netip.PrefixFrom(ip, bits).Masked()
}

var (
	// All public IPv6 addresses are in here so far.
	globalIPv6 = netip.MustParsePrefix("2000::/3")
	// Teredo, which has an IPv4 address inside, and other special ones.
	ietfIPv6 = netip.MustParsePrefix("2001::/23")
)

// chatOriginalURL checks what can be seen in an address itself. Where it leads is checked at
// the connection.
func chatOriginalURL(u *url.URL) error {
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return errChatOriginalAddress
	}
	return nil
}

func newChatOriginalClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		to, err := netip.ParseAddrPort(address)
		if err != nil || !chatOriginalMayDial(to) {
			return errChatOriginalAddress
		}
		return nil
	}}
	return &http.Client{
		Timeout: chatOriginalTimeout,
		// No proxy: it would connect in our place, unchecked. No cookie jar.
		Transport: &http.Transport{
			Proxy: nil, DialContext: dialer.DialContext, ForceAttemptHTTP2: true,
			DisableKeepAlives: true, DisableCompression: true,
			TLSHandshakeTimeout: 5 * time.Second, MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > chatOriginalMaxRedirects {
				return errors.New("too many redirects")
			}
			// Go names the address before in it.
			req.Header.Del("Referer")
			return chatOriginalURL(req.URL)
		},
	}
}

// fetchChatOriginal answers the picture at address and its type, which its bytes say.
func fetchChatOriginal(ctx context.Context, address string) ([]byte, string, error) {
	u, err := url.Parse(address)
	if err != nil || len(address) > chatOriginalMaxURL {
		return nil, "", errChatOriginalAddress
	}
	if err := chatOriginalURL(u); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", errChatOriginalAddress
	}
	req.Header.Set("Accept", "image/gif,image/webp,image/apng,image/*;q=0.8")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; tclaude)")
	resp, err := newChatOriginalClient().Do(req)
	if err != nil {
		if errors.Is(err, errChatOriginalAddress) {
			return nil, "", errChatOriginalAddress
		}
		return nil, "", errors.New("its site did not answer")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("its site answered %d", resp.StatusCode)
	}
	if resp.ContentLength > chatOriginalMaxBytes {
		return nil, "", errors.New("it is too large")
	}
	// The beginning is enough to turn away what is no picture.
	head := make([]byte, 12)
	if _, err := io.ReadFull(resp.Body, head); err != nil {
		return nil, "", errors.New("it is not a picture")
	}
	kind := ""
	for mediaType := range previewableHumanImageTypes {
		if humanImageHeaderMatches(mediaType, head) {
			kind = mediaType
		}
	}
	if kind == "" {
		return nil, "", errors.New("it is not a picture")
	}
	rest, err := io.ReadAll(io.LimitReader(resp.Body, chatOriginalMaxBytes-int64(len(head))+1))
	if err != nil {
		return nil, "", errors.New("its site did not send all of it")
	}
	if len(head)+len(rest) > chatOriginalMaxBytes {
		return nil, "", errors.New("it is too large")
	}
	return append(head, rest...), kind, nil
}

// handleDashboardChatOriginal answers the picture that the operator copied from a web page.
func handleDashboardChatOriginal(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	var in struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*chatOriginalMaxURL)).Decode(&in); err != nil || in.URL == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "url is the picture's address")
		return
	}
	select {
	case chatOriginalSlots <- struct{}{}:
		defer func() { <-chatOriginalSlots }()
	default:
		writeError(w, http.StatusTooManyRequests, "busy", "other pictures are being fetched")
		return
	}
	picture, kind, err := fetchChatOriginal(r.Context(), in.URL)
	if err != nil {
		slog.Debug("chat: a copied picture's original was not fetched", "error", err)
		code := "no_picture"
		if errors.Is(err, errChatOriginalAddress) {
			code = "address"
		}
		writeError(w, http.StatusUnprocessableEntity, code, "the picture could not be fetched: "+err.Error())
		return
	}
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("Content-Length", strconv.Itoa(len(picture)))
	h.Set("Content-Disposition", "attachment")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	_, _ = w.Write(picture)
}
