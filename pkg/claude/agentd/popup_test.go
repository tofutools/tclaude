package agentd

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/notify"
)

func TestSnapshotRequestBodyAttachmentLeavesBinaryStreamUntouched(t *testing.T) {
	const binary = "a large-ish binary body \x00 that must survive"
	req, err := http.NewRequest(http.MethodPost, "/v1/notify-human/attachment", strings.NewReader(binary))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Tclaude-Notify-Metadata", base64.RawURLEncoding.EncodeToString(
		[]byte(`{"body":"report ready","name":"report.zip"}`)))
	preview := snapshotRequestBody(req)
	if !strings.Contains(preview, "report ready") || !strings.Contains(preview, "binary attachment omitted") {
		t.Fatalf("unexpected approval preview: %q", preview)
	}
	got, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != binary {
		t.Fatalf("binary stream changed: got %q want %q", got, binary)
	}
}

func TestSnapshotApprovalRequestBodyLeavesGenericClipboardPreviewBehaviorUnchanged(t *testing.T) {
	const body = `{"text":"clipboard preview remains generic"}`
	req, err := http.NewRequest(http.MethodPost, "/v1/clipboard", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	preview := snapshotApprovalRequestBody(req, PermHumanClipboard)
	if !strings.Contains(preview, "clipboard preview remains generic") {
		t.Fatalf("generic preview = %q", preview)
	}
	got, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Fatalf("restored generic body changed: got %q want %q", got, body)
	}
}

// TestEscapeForCmdExe pins the cmd.exe metachar escaping that makes
// --slop survive the cmd /c start "" URL path on WSL and native
// Windows. Without this, the `&slop=1` query parameter was lost (cmd
// treated `&` as a command separator), so the browser opened
// `http://…?init_token=X` and the slop theme never activated.
func TestEscapeForCmdExe(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"plain", "http://localhost:1234/?init_token=abc", "http://localhost:1234/?init_token=abc"},
		{"single ampersand", "?a=1&b=2", "?a=1^&b=2"},
		{
			"slop dashboard url",
			"http://localhost:1234/?init_token=abc123&slop=1",
			"http://localhost:1234/?init_token=abc123^&slop=1",
		},
		{"pre-existing caret", "x^y&z", "x^^y^&z"},
		{"all metachars", "&<>|^", "^&^<^>^|^^"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := escapeForCmdExe(tc.in)
			if got != tc.want {
				t.Fatalf("escapeForCmdExe(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestRequestHumanApproval_DefaultDoesNotOpenBrowserOrNotify(t *testing.T) {
	setupTestDB(t)
	ResetApprovalsForTest()
	// Browser delivery, so a banner would land in the dashboard's queue
	// rather than on this machine's desktop.
	requireConfigSave(t, &config.Config{
		Notifications: &config.NotificationConfig{Enabled: true, Delivery: config.NotifyDeliveryBrowser},
	})

	var opened atomic.Int32
	prevOpen := approvalBrowserOpener
	approvalBrowserOpener = func(string) error {
		opened.Add(1)
		return nil
	}
	t.Cleanup(func() { approvalBrowserOpener = prevOpen })

	// The real notifier runs: it gates the desktop banner on
	// access_request_system_notification itself (and a push on the push
	// categories, with no device subscribed here).
	req := testApprovalRequest()
	req.convTitle = "quiet " + req.id[:8]
	done := make(chan bool, 1)
	go func() { done <- realRequestHumanApproval(req, "http://127.0.0.1:1234") }()
	req.decision <- outcomeDeny

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("approval waiter did not finish")
	}
	if got := opened.Load(); got != 0 {
		t.Fatalf("default config opened browser %d time(s), want 0", got)
	}
	// Only the banners of this request: with the config above, whatever an earlier test's
	// goroutine still sends lands in the queue too.
	mine := func() int {
		banners, _, err := db.ListBrowserNotificationsSince(0)
		require.NoError(t, err)
		return len(slices.DeleteFunc(banners, func(b db.BrowserNotification) bool { return !strings.Contains(b.Body, req.convTitle) }))
	}
	require.Zero(t, mine(), "the default config sends no banner for an access request")
	requireConfigSave(t, &config.Config{
		Notifications: &config.NotificationConfig{Enabled: true, Delivery: config.NotifyDeliveryBrowser},
		Agent:         &config.AgentConfig{AccessRequestSystemNotification: true},
	})
	accessRequestNotify(notify.Sender{Title: req.convTitle}, "", req.perm, req.path)
	require.Equal(t, 1, mine(), "the banner would have been found")
}

func TestRequestHumanApproval_OptInOpensBrowserAndNotifies(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ResetApprovalsForTest()
	requireConfigSave(t, &config.Config{
		Notifications: &config.NotificationConfig{Enabled: true},
		Agent: &config.AgentConfig{
			AccessRequestAutoOpenBrowser:    true,
			AccessRequestSystemNotification: true,
		},
	})

	var opened, notified atomic.Int32
	openedCh := make(chan struct{}, 1)
	openedURL := make(chan string, 1)
	prevOpen := approvalBrowserOpener
	approvalBrowserOpener = func(url string) error {
		opened.Add(1)
		openedURL <- url
		openedCh <- struct{}{}
		return nil
	}
	t.Cleanup(func() { approvalBrowserOpener = prevOpen })
	prevNotify := accessRequestNotify
	accessRequestNotify = func(_ notify.Sender, _, _, _ string) {
		notified.Add(1)
	}
	t.Cleanup(func() { accessRequestNotify = prevNotify })

	req := testApprovalRequest()
	done := make(chan bool, 1)
	go func() { done <- realRequestHumanApproval(req, "http://127.0.0.1:1234") }()
	select {
	case <-openedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("approval waiter did not invoke the stubbed browser opener")
	}
	req.decision <- outcomeDeny

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("approval waiter did not finish")
	}
	if got := opened.Load(); got != 1 {
		t.Fatalf("opt-in config opened browser %d time(s), want 1", got)
	}
	if got := notified.Load(); got != 1 {
		t.Fatalf("opt-in config sent access-request notification %d time(s), want 1", got)
	}
	// The raised window must land on this request, not merely on the dashboard.
	url := <-openedURL
	if want := accessRequestDeepLinkQuery(req.id); !strings.Contains(url, want) {
		t.Fatalf("auto-raised URL %q missing deep link %q", url, want)
	}
}

func testApprovalRequest() *approvalRequest {
	return &approvalRequest{
		id:        newApprovalID(),
		perm:      "human.notify",
		convID:    "conv-access",
		convTitle: "access tester",
		path:      "POST /v1/notify-human",
		timeout:   time.Second,
		createdAt: time.Now(),
		decision:  make(chan approvalOutcome, 1),
		extend:    make(chan time.Duration, 1),
	}
}

func requireConfigSave(t *testing.T, cfg *config.Config) {
	t.Helper()
	if err := config.Save(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
}

// Raw bytes tell a person nothing, wherever they arrive from.
func TestSnapshotRequestBodyOmitsBinary(t *testing.T) {
	for name, body := range map[string]string{
		"nul":     "PK\x03\x04\x00\x00archive",
		"invalid": "not text \xff\xfe\xfd\xfc here",
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/anything", strings.NewReader(body))
			preview := snapshotRequestBody(req)
			assert.Contains(t, preview, "binary request body omitted")
			assert.NotContains(t, preview, "archive")
			restored, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			assert.Equal(t, body, string(restored))
		})
	}
	// A cut through a rune is still text.
	text := strings.Repeat("a", maxApprovalBodyPreview-1) + "é tail"
	preview := snapshotRequestBody(httptest.NewRequest(http.MethodPost, "/v1/anything", strings.NewReader(text)))
	assert.NotContains(t, preview, "binary request body omitted")
}
