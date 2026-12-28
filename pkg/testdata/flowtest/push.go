package flowtest

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/notify"
	"github.com/tofutools/tclaude/pkg/claude/common/webpush"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// FakePush is one push as the fake push service received it, decrypted
// with the device's private key.
type FakePush struct {
	Device  string
	Header  http.Header
	Claims  map[string]any
	Payload notify.PushPayload
}

// FakePushService stands in for a browser vendor's push service. It checks
// each push's VAPID signature against the key it carries, decrypts the body
// with the subscribed device's private key, and answers with the status set
// for that device (201 by default).
type FakePushService struct {
	t       *testing.T
	Srv     *httptest.Server
	Mu      sync.Mutex
	Devices map[string]*FakeDevice
	status  map[string]int
	retry   map[string]string
	got     []FakePush
	now     func() time.Time
}

// FakeDevice is a browser's half of a subscription.
type FakeDevice struct {
	Name string
	Key  *ecdh.PrivateKey
	Auth []byte
}

func newFakePushService(t *testing.T, now func() time.Time) *FakePushService {
	t.Helper()
	s := &FakePushService{t: t, Devices: map[string]*FakeDevice{}, status: map[string]int{}, retry: map[string]string{}, now: now}
	s.Srv = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Srv.Close)
	host, _, _ := strings.Cut(strings.TrimPrefix(s.Srv.URL, "https://"), ":")
	t.Cleanup(agentd.SetPushTransportForTest(s.Srv.Client(), host))
	return s
}

func (s *FakePushService) serve(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/push/")
	s.Mu.Lock()
	dev := s.Devices[name]
	status, retry := s.status[name], s.retry[name]
	s.Mu.Unlock()
	if dev == nil {
		http.Error(w, "unknown subscription", http.StatusNotFound)
		return
	}
	claims, err := webpush.VerifyAuthorization(r.Header.Get("Authorization"), s.Srv.URL, s.now())
	if err != nil {
		s.t.Errorf("push to %s: VAPID: %v", name, err)
		http.Error(w, "bad vapid", http.StatusUnauthorized)
		return
	}
	if r.Header.Get("Content-Encoding") != "aes128gcm" {
		s.t.Errorf("push to %s: Content-Encoding %q", name, r.Header.Get("Content-Encoding"))
	}
	body, _ := io.ReadAll(r.Body)
	plain, err := webpush.Decrypt(body, dev.Key, dev.Auth)
	if err != nil {
		s.t.Errorf("push to %s does not decrypt with the device's key: %v", name, err)
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	var payload notify.PushPayload
	require.NoError(s.t, json.Unmarshal(plain, &payload), "plaintext: %s", plain)
	s.Mu.Lock()
	s.got = append(s.got, FakePush{Device: name, Header: r.Header.Clone(), Claims: claims, Payload: payload})
	s.Mu.Unlock()
	if retry != "" {
		w.Header().Set("Retry-After", retry)
	}
	if status == 0 {
		status = http.StatusCreated
	}
	w.WriteHeader(status)
}

// Pushes returns what arrived so far and forgets it.
func (s *FakePushService) Pushes() []FakePush {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	out := s.got
	s.got = nil
	return out
}

func (s *FakePushService) Answer(device string, status int, retryAfter string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.status[device], s.retry[device] = status, retryAfter
}

// Subscribe makes a device and subscribes it through the dashboard the way
// the service worker will: fetch the key, then post the subscription. It
// returns the device id.
func (s *FakePushService) Subscribe(t *testing.T, dashboard http.Handler, name string) int64 {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	s.Mu.Lock()
	s.Devices[name] = &FakeDevice{Name: name, Key: key, Auth: auth}
	s.Mu.Unlock()

	rec := testharness.Serve(dashboard, testharness.JSONRequest(t, http.MethodPost, "/api/push/key", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = testharness.Serve(dashboard, testharness.JSONRequest(t, http.MethodPost, "/api/push/devices", map[string]any{
		"endpoint": s.Srv.URL + "/push/" + name,
		"keys": map[string]string{
			"p256dh": base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()),
			"auth":   base64.RawURLEncoding.EncodeToString(auth),
		},
		"label": name,
	}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Device struct {
			ID int64 `json:"id"`
		} `json:"device"`
		New bool `json:"new"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.True(t, out.New)
	return out.Device.ID
}

// PushFixture is a flow with notifications on, a pinned push clock, and a
// fake push service.
type PushFixture struct {
	F         *testharness.Flow
	Dashboard http.Handler
	Svc       *FakePushService
	mu        sync.Mutex
	now       time.Time
}

// NewPushFixtureOn is newPushFixture on a flow some other fixture made.
func NewPushFixtureOn(t *testing.T, f *testharness.Flow) *PushFixture {
	t.Helper()
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	p := &PushFixture{F: f, now: time.Now()}
	clock := func() time.Time {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.now
	}
	t.Cleanup(agentd.SetPushClockForTest(clock))
	t.Cleanup(notify.SetPushClockForTest(clock))
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Notifications.Enabled = true
	require.NoError(t, config.Save(cfg))
	p.Dashboard = agentd.BuildDashboardHandlerForTest()
	p.Svc = newFakePushService(t, clock)
	return p
}

func (p *PushFixture) Advance(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = p.now.Add(d)
}

// PushState reads GET /api/push.
func (p *PushFixture) PushState(t *testing.T) map[string]any {
	t.Helper()
	rec := testharness.Serve(p.Dashboard, testharness.JSONRequest(t, http.MethodGet, "/api/push", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var st map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &st))
	return st
}
