package core

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

const MaxNotifyHumanAttachmentBytes = 256 << 20

// MaxNotifyHumanAttachmentsPerMessage bounds how many separate files one
// notification may publish. The CLI packages anything larger as a single
// archive (see notifyHumanAutoZipFileCount), so this is the daemon-side floor
// under that policy — a message stays a message, not a file browser.
const MaxNotifyHumanAttachmentsPerMessage = 20

var HumanMessageAttachmentUploadTimeout = 5 * time.Minute

// HumanMessageAttachmentStartUploadTimer is a test seam around the upload's
// real timeout. The returned function preserves time.Timer.Stop semantics at
// the only level the handler needs: best-effort cancellation after io.Copy.
var HumanMessageAttachmentStartUploadTimer = func(timeout time.Duration, onTimeout func()) func() {
	timer := time.AfterFunc(timeout, onTimeout)
	return func() { _ = timer.Stop() }
}

// LimitUploadTime ends the reading of an upload that takes too long. Closing the
// body is not enough: that waits for a read that waits for a silent sender.
func LimitUploadTime(w http.ResponseWriter, body io.Closer) (stop func(), timedOut *atomic.Bool) {
	timedOut = &atomic.Bool{}
	return HumanMessageAttachmentStartUploadTimer(HumanMessageAttachmentUploadTimeout, func() {
		timedOut.Store(true)
		if http.NewResponseController(w).SetReadDeadline(time.Now()) != nil {
			_ = body.Close()
		}
	}), timedOut
}

// ErrBadNotifyHumanUpload marks a malformed upload — the sender's fault, so it
// answers 400 rather than being reported as a daemon failure.
var ErrBadNotifyHumanUpload = errors.New("malformed attachment upload")

func WriteNotifyHumanAttachmentUploadError(w http.ResponseWriter, err error, timedOut bool) {
	if timedOut {
		WriteError(w, http.StatusRequestTimeout, "timeout", "attachment upload timed out")
		return
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "attachment exceeds the 256 MiB limit")
		return
	}
	// A malformed body is the sender's error, not the daemon's — the single-body
	// path already answers 400 for the same mistakes.
	if errors.Is(err, ErrBadNotifyHumanUpload) {
		WriteError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	WriteError(w, http.StatusInternalServerError, "io", "store attachment: "+err.Error())
}

func WriteHumanMessageAttachmentQuotaError(w http.ResponseWriter, err error) {
	var quota *AttachmentQuotaError
	if errors.As(err, &quota) {
		WriteError(w, http.StatusRequestEntityTooLarge, "quota", quota.Error())
		return
	}
	WriteError(w, http.StatusInternalServerError, "io", err.Error())
}

func SyncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

// DashboardHumanMessageAttachment is one downloadable file on a notification.
// URL is the download route for this exact file; Previewable is the daemon's
// verdict (raster image, content-sniff confirmed) on whether the dashboard may
// render it inline instead of only offering a download. Markdown is the
// equivalent verdict for the Markdown document viewer, and Video for the
// in-dashboard video player.
type DashboardHumanMessageAttachment struct {
	ID          int64  `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	URL         string `json:"url"`
	Previewable bool   `json:"previewable,omitempty"`
	Markdown    bool   `json:"markdown,omitempty"`
	Video       bool   `json:"video,omitempty"`
	Audio       bool   `json:"audio,omitempty"`
	// Width and Height are a picture's, in a post of the chat, so that its place is there first.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
}

var PreviewableHumanImageTypes = map[string]struct{}{
	"image/avif": {},
	"image/gif":  {},
	"image/jpeg": {},
	"image/png":  {},
	"image/webp": {},
}

// HumanMessageAttachmentVideoType is the daemon's verdict on whether the
// dashboard should offer its video player for this file, returned as the
// container's media type ("" means no). Like the image verdict it is decided
// from the bytes, not the agent-supplied Content-Type, which for a .mp4 is
// often application/octet-stream: Go's built-in extension table has no video
// entries, so the sender's type depends on the host's MIME database.
//
// Only the container is checked. Whether the browser has a decoder for the
// codec inside is something only the browser knows, so the player falls back
// to its own "can't play this" state and the download stays either way.
func HumanMessageAttachmentVideoType(a *db.HumanMessageAttachment) string {
	if a == nil || !declaresVideo(a) {
		return ""
	}
	return sniffHumanMessageAttachmentHeader(a.StoragePath, "#video", SniffVideoContainer)
}

// sniffHumanMessageAttachmentHeader runs sniff over the first bytes of the
// stored file and caches the verdict under storagePath and kind, so one
// completed sniff serves every later dashboard poll (the image probe's
// caching contract).
func sniffHumanMessageAttachmentHeader(storagePath, kind string, sniff func([]byte) string) string {
	cacheKey := storagePath + "\x00" + kind
	humanMessageAttachmentVideoCache.Lock()
	verdict, ok := humanMessageAttachmentVideoCache.entries[cacheKey]
	humanMessageAttachmentVideoCache.Unlock()
	if ok {
		return verdict
	}
	f, err := os.Open(storagePath)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	var header [16]byte
	n, err := io.ReadFull(f, header[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return ""
	}
	verdict = sniff(header[:n])
	humanMessageAttachmentVideoCache.Lock()
	if len(humanMessageAttachmentVideoCache.entries) >= MaxHumanMessageAttachmentPreviewCacheEntries {
		for key := range humanMessageAttachmentVideoCache.entries {
			delete(humanMessageAttachmentVideoCache.entries, key)
			break
		}
	}
	humanMessageAttachmentVideoCache.entries[cacheKey] = verdict
	humanMessageAttachmentVideoCache.Unlock()
	return verdict
}

// declaresVideo reports whether the attachment presents itself as a video, by
// media type or by filename extension; either alone is enough, for the reason
// given on humanMessageAttachmentVideoType.
func declaresVideo(a *db.HumanMessageAttachment) bool {
	return DeclaredMediaKind(a) == "video"
}

// declaresAudio is declaresVideo for audio.
func declaresAudio(a *db.HumanMessageAttachment) bool {
	return DeclaredMediaKind(a) == "audio"
}

// DeclaredMediaKind is "video", "audio" or "": a video/ or audio/ media type
// decides first, so an audio/webm file is audio although .webm is a video
// extension, and a video/ogg one video although .ogg is an audio one; any
// other type (often application/octet-stream) leaves it to the extension.
func DeclaredMediaKind(a *db.HumanMessageAttachment) string {
	if mediaType, _, err := mime.ParseMediaType(a.ContentType); err == nil {
		switch {
		case strings.HasPrefix(mediaType, "video/"):
			return "video"
		case strings.HasPrefix(mediaType, "audio/"):
			return "audio"
		}
	}
	ext := strings.ToLower(filepath.Ext(a.Filename))
	if _, ok := videoHumanAttachmentExtensions[ext]; ok {
		return "video"
	}
	if _, ok := audioHumanAttachmentExtensions[ext]; ok {
		return "audio"
	}
	return ""
}

// HumanMessageAttachmentAudioType is humanMessageAttachmentVideoType for the
// dashboard's audio player: the media type of the audio format the file's
// bytes start with, for a file that presents itself as audio ("" means no).
// The allowlist is the formats browsers play natively; anything else stays a
// download. As for video, only the container is checked.
func HumanMessageAttachmentAudioType(a *db.HumanMessageAttachment) string {
	if a == nil || !declaresAudio(a) {
		return ""
	}
	return sniffHumanMessageAttachmentHeader(a.StoragePath, "#audio", SniffAudioContainer)
}

// HumanMessageAttachmentMediaType is the type a confirmed video or audio file
// is served as, so its player gets a type it knows; "" for anything else.
func HumanMessageAttachmentMediaType(a *db.HumanMessageAttachment) string {
	if videoType := HumanMessageAttachmentVideoType(a); videoType != "" {
		return videoType
	}
	return HumanMessageAttachmentAudioType(a)
}

var audioHumanAttachmentExtensions = map[string]struct{}{
	".aac":  {},
	".flac": {},
	".m4a":  {},
	".mp3":  {},
	".oga":  {},
	".ogg":  {},
	".opus": {},
	".wav":  {},
	".weba": {},
}

// SniffAudioContainer maps a file header to the media type of the audio
// format it starts with, or "" when it is not one browsers play natively.
func SniffAudioContainer(header []byte) string {
	switch {
	case len(header) >= 3 && bytes.Equal(header[:3], []byte("ID3")):
		return "audio/mpeg" // an MP3 opening with its ID3 tag
	case len(header) >= 2 && header[0] == 0xff && header[1]&0xe0 == 0xe0:
		// An MPEG audio frame sync. Layer bits 00 mean ADTS, raw AAC.
		if header[1]&0x06 == 0 {
			return "audio/aac"
		}
		return "audio/mpeg"
	case len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")):
		switch string(header[8:12]) {
		case "avif", "avis", "heic", "heix", "mif1", "msf1":
			return ""
		}
		return "audio/mp4"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte("OggS")):
		return "audio/ogg" // Vorbis or Opus
	case len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WAVE")):
		return "audio/wav"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte("fLaC")):
		return "audio/flac"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}):
		return "audio/webm"
	}
	return ""
}

var videoHumanAttachmentExtensions = map[string]struct{}{
	".m4v":  {},
	".mov":  {},
	".mp4":  {},
	".ogv":  {},
	".webm": {},
}

// SniffVideoContainer maps a file header to the media type of the HTML5 video
// container it starts with, or "" when it is not one the dashboard offers.
func SniffVideoContainer(header []byte) string {
	switch {
	case len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")):
		// ISO-BMFF. The same box opens AVIF and HEIF stills, which are not
		// videos; QuickTime's own brand gets its own type.
		switch string(header[8:12]) {
		case "avif", "avis", "heic", "heix", "mif1", "msf1":
			return ""
		case "qt  ":
			return "video/quicktime"
		}
		return "video/mp4"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}):
		// EBML: WebM, or Matroska, which Chromium plays through the same path.
		return "video/webm"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte("OggS")):
		return "video/ogg"
	}
	return ""
}

// The video verdict is a media type rather than a bool, so it keeps a cache
// of its own beside the shared boolean preview cache.
var humanMessageAttachmentVideoCache = struct {
	sync.Mutex
	entries map[string]string
}{entries: make(map[string]string)}

const MaxHumanMessageAttachmentPreviewCacheEntries = 2048

// HumanMessageReply is an operator reply to a notify-human message: id is
// the human_messages row, and the optional token names a daemon-staged
// browser upload batch.
type HumanMessageReply struct {
	ID              int64  `json:"id"`
	Body            string `json:"body"`
	AttachmentToken string `json:"attachment_token"`
	// Choice answers a decision: the 1-based option the operator
	// picked. Body is then an optional note to go with it.
	Choice int `json:"choice"`
}

// HumanReplyFailure is why a reply was refused; write sends it.
type HumanReplyFailure struct {
	status    int
	Code, msg string
	// QueueFull, when set, is the agent's full inbox (writeQueueFull).
	QueueFull *db.AgentMessageQueueFullError
	Target    string
}

func (f *HumanReplyFailure) Write(w http.ResponseWriter) {
	if f.QueueFull != nil {
		WriteQueueFull(w, f.Target, f.QueueFull)
		return
	}
	WriteError(w, f.status, f.Code, f.msg)
}

func ReplyFail(status int, code, msg string) *HumanReplyFailure {
	return &HumanReplyFailure{status: status, Code: code, msg: msg}
}
