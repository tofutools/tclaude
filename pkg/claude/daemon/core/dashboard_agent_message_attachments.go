package core

import (
	"mime"
	"net/http"
	"os"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ServeMessageAttachmentFile writes one attachment as a download, with the
// same headers as a human notification's file: a confirmed video or audio
// file goes out as its sniffed container type so the player gets it, and nosniff keeps the
// browser from second-guessing the declared type.
func ServeMessageAttachmentFile(w http.ResponseWriter, r *http.Request, f *os.File, a *db.HumanMessageAttachment) {
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Filename}))
	contentType := a.ContentType
	if mediaType := HumanMessageAttachmentMediaType(a); mediaType != "" {
		contentType = mediaType
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// ServeContent answers Range requests (and HEAD) for the video player.
	http.ServeContent(w, r, "", time.Time{}, f)
}
