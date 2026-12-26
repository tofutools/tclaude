package agentd

import (
	"context"
	"net/http"
	"os"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// SetFileLinkNowForTest replaces the clock of the file link nonce.
func SetFileLinkNowForTest(now func() time.Time) (restore func()) {
	prev := fileLinkNow
	fileLinkNow = now
	return func() { fileLinkNow = prev }
}

// ShowFileLinksAtOnceForTest leaves out the wait before posts are shown with their links.
func ShowFileLinksAtOnceForTest() (restore func()) {
	prev := showFileLinksAfter
	showFileLinksAfter = 0
	return func() { showFileLinksAfter = prev }
}

// SetOpenFileLinkForTest replaces how the daemon opens a linked file.
func SetOpenFileLinkForTest(open func(string) (*os.File, os.FileInfo, error)) (restore func()) {
	prev := openFileLink
	openFileLink = open
	return func() { openFileLink = prev }
}

// ServeHumanFileLinkForwardedForTest serves a file link request as one a peer's
// operator had forwarded to this node's dashboard.
func ServeHumanFileLinkForwardedForTest(w http.ResponseWriter, r *http.Request) {
	handleDashboardHumanMessageAttachment(w, r.Clone(context.WithValue(r.Context(), remoteAuthedCtxKey{}, true)))
}

// ServeHumanFileLinkRemoteLoginForTest serves one from the operator's own login
// on the remote listener, such as their phone.
func ServeHumanFileLinkRemoteLoginForTest(w http.ResponseWriter, r *http.Request) {
	handleDashboardHumanMessageAttachment(w, r.Clone(context.WithValue(r.Context(), remoteAuthedCtxKey{}, remoteAuthSession{})))
}

// FileLinkPinsForTest is what a message stored about its files.
func FileLinkPinsForTest(id int64) []db.HumanFileLink {
	m, err := db.GetHumanMessage(id)
	if err != nil || m == nil {
		return nil
	}
	return m.FileLinks
}
