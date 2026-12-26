package agentd

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testGIF = append([]byte("GIF89a"), bytes.Repeat([]byte{1}, 64)...)

func TestPublicWebAddress(t *testing.T) {
	for _, ok := range []string{"93.184.215.14:443", "93.184.215.14:80", "[2606:2800:21f:cb07::1]:443", "[::ffff:93.184.215.14]:443"} {
		assert.True(t, publicWebAddress(netip.MustParseAddrPort(ok)), ok)
	}
	for _, no := range []string{
		"127.0.0.1:80", "127.8.8.8:443", "0.0.0.0:80", "10.1.2.3:80", "172.16.0.1:443", "192.168.1.1:80", "169.254.169.254:80",
		"100.100.100.100:80", "224.0.0.1:80", "255.255.255.255:80", "198.18.0.1:80", "192.0.0.8:80",
		"[::1]:80", "[::]:80", "[fe80::1]:80", "[fe80::1%1]:80", "[fc00::1]:80", "[fd7a:115c:a1e0::1]:80", "[ff02::1]:80", "[fec0::1]:80",
		"[::ffff:127.0.0.1]:80", "[::ffff:10.0.0.1]:80", "[::127.0.0.1]:80", "[::ffff:0:7f00:1]:80",
		"[64:ff9b::7f00:1]:80", "[64:ff9b:1::a00:1]:80", "[2002:7f00:1::]:80", "[2001:0:4136:e378:8000:63bf:80ff:fffe]:80",
		"93.184.215.14:22", "93.184.215.14:8080", "93.184.215.14:8123",
	} {
		assert.False(t, publicWebAddress(netip.MustParseAddrPort(no)), no)
	}
}

// Routers and printers beside this machine have public addresses too, with IPv6.
func TestPublicWebAddressRefusesTheOwnNetworks(t *testing.T) {
	was := chatOriginalOwnAddrs
	t.Cleanup(func() { chatOriginalOwnAddrs = was })
	chatOriginalOwnAddrs = func() ([]net.Addr, error) {
		var own []net.Addr
		for _, cidr := range []string{"127.0.0.1/8", "2a01:db8:1:2::5/64", "2a02:db8:7:8::9/128", "93.184.215.10/28", "fe80::1/64"} {
			ip, n, err := net.ParseCIDR(cidr)
			require.NoError(t, err)
			own = append(own, &net.IPNet{IP: ip, Mask: n.Mask})
		}
		return own, nil
	}
	for _, no := range []string{"[2a01:db8:1:2::5]:80", "[2a01:db8:1:2::1]:80", "[2a01:db8:1:ff::1]:443", "[2a02:db8:7:8::1]:80", "93.184.215.10:443", "93.184.215.14:80"} {
		assert.False(t, publicWebAddress(netip.MustParseAddrPort(no)), no)
	}
	for _, ok := range []string{"[2a01:db8:2::1]:443", "[2606:2800:21f:cb07::1]:443", "93.184.215.30:443"} {
		assert.True(t, publicWebAddress(netip.MustParseAddrPort(ok)), ok)
	}
	chatOriginalOwnAddrs = func() ([]net.Addr, error) { return nil, errors.New("no list") }
	assert.False(t, publicWebAddress(netip.MustParseAddrPort("93.184.215.30:443")), "not knowing is a no")
}

// allowOnly lets the client connect to one test server.
func allowOnly(t *testing.T, srv *httptest.Server) {
	t.Helper()
	was, only := chatOriginalMayDial, netip.MustParseAddrPort(srv.Listener.Addr().String())
	chatOriginalMayDial = func(to netip.AddrPort) bool { return to == only }
	t.Cleanup(func() { chatOriginalMayDial = was })
}

func TestFetchChatOriginalRefusesAddresses(t *testing.T) {
	reached := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		_, _ = w.Write(testGIF)
	}))
	t.Cleanup(srv.Close)
	port := srv.URL[strings.LastIndex(srv.URL, ":"):]
	for _, address := range []string{
		srv.URL, "http://localhost" + port, "http://2130706433" + port, "http://0x7f.1" + port, "http://[::ffff:127.0.0.1]" + port,
		"file:///etc/passwd", "ftp://example.com/a.gif", "gopher://example.com/", "//example.com/a.gif", "http://", "http://u:p@example.com/a.gif", "javascript:alert(1)", "data:image/gif;base64,AA==",
		"https://example.com/" + strings.Repeat("a", chatOriginalMaxURL),
	} {
		_, _, err := fetchChatOriginal(context.Background(), address)
		assert.Error(t, err, address)
	}
	assert.False(t, reached, "no request reaches this machine")
}

func TestFetchChatOriginal(t *testing.T) {
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a redirect led to an address that is refused")
		_, _ = w.Write(testGIF)
	}))
	t.Cleanup(inner.Close)
	var seen []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Clone())
		switch r.URL.Path {
		case "/a.gif":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(testGIF)
		case "/moved":
			http.SetCookie(w, &http.Cookie{Name: "id", Value: "1"})
			http.Redirect(w, r, "/a.gif", http.StatusFound)
		case "/inside":
			http.Redirect(w, r, inner.URL, http.StatusFound)
		case "/file":
			w.Header().Set("Location", "file:///etc/passwd")
			w.WriteHeader(http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/svg":
			w.Header().Set("Content-Type", "image/gif")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		case "/tiny":
			_, _ = w.Write([]byte("GIF89a"))
		case "/large":
			_, _ = w.Write(testGIF)
			for range chatOriginalMaxBytes>>20 + 1 {
				if _, err := w.Write(make([]byte, 1<<20)); err != nil {
					return
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	allowOnly(t, srv)

	for _, path := range []string{"/a.gif", "/moved"} {
		seen = nil
		picture, kind, err := fetchChatOriginal(context.Background(), srv.URL+path)
		require.NoError(t, err, path)
		assert.Equal(t, "image/gif", kind, "the bytes say what it is")
		assert.Equal(t, testGIF, picture)
		for _, h := range seen {
			assert.Empty(t, h.Get("Referer"), path)
			assert.Empty(t, h.Get("Cookie"), path)
			assert.Empty(t, h.Get("Authorization"), path)
		}
	}
	for path, want := range map[string]string{
		"/inside": errChatOriginalAddress.Error(), "/file": errChatOriginalAddress.Error(), "/loop": "did not answer",
		"/svg": "not a picture", "/tiny": "not a picture", "/large": "too large", "/gone": "404",
	} {
		seen = nil
		_, _, err := fetchChatOriginal(context.Background(), srv.URL+path)
		assert.ErrorContains(t, err, want, path)
		assert.LessOrEqual(t, len(seen), chatOriginalMaxRedirects+1, path)
	}
}
