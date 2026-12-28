package core

import (
	"mime"
	"strings"
)

// PeerAttachmentChunk is the most a chunk carries: base64 and the JSON
// envelope must stay under fedPeerViewResponseBodyLimit.
const PeerAttachmentChunk = 4 << 20

// PeerAttachmentType narrows a peer-declared type to what the dashboard can
// show inline without running it: raster images, video, audio and plain text.
// Anything else is served as an opaque download.
func PeerAttachmentType(declared string) string {
	media, _, err := mime.ParseMediaType(declared)
	if err != nil {
		return "application/octet-stream"
	}
	switch {
	case media == "image/svg+xml":
		return "application/octet-stream"
	case strings.HasPrefix(media, "image/"), strings.HasPrefix(media, "video/"), strings.HasPrefix(media, "audio/"):
		return media
	case strings.HasPrefix(media, "text/"):
		return "text/plain; charset=utf-8"
	}
	return "application/octet-stream"
}
