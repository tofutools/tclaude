package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// mp3Header opens an MP3 with its ID3 tag, padded with payload so a ranged
// read has something past the header to return.
const mp3Header = "ID3\x04\x00\x00\x00\x00\x00\x00" + "frame-payload-bytes"

// Scenario: an agent publishes recordings. The dashboard snapshot offers the
// audio player for the audio formats browsers play natively, decided from
// the bytes whatever the sender labelled them, and the download route serves
// them as their sniffed type, with nosniff, for the player's Range requests.
// Anything else stays a download, and videos keep the video player.
func TestNotifyHuman_AudioIsPlayable(t *testing.T) {
	f := newFlow(t)
	const conv = "aud0-1111-2222-3333-4444"
	f.HaveConvWithTitle(conv, "recorder")
	require.NoError(t, db.GrantAgentPermission(conv, agentd.PermHumanNotify, "test"))

	files := []struct {
		file      notifyFile
		audioType string // "" = not offered as audio
		video     bool
		why       string
	}{
		{notifyFile{"standup.mp3", "application/octet-stream", mp3Header}, "audio/mpeg", false, "an MP3 is playable even when sent as octet-stream"},
		{notifyFile{"frames.mp3", "audio/mpeg", "\xff\xfb\x90\x64\x00\x00"}, "audio/mpeg", false, "an MP3 without a tag opens on a frame sync"},
		{notifyFile{"voice.m4a", "audio/mp4", "\x00\x00\x00\x1cftypM4A \x00\x00\x00\x00"}, "audio/mp4", false, "an M4A is playable"},
		{notifyFile{"raw.aac", "audio/aac", "\xff\xf1\x50\x80\x00\x1f"}, "audio/aac", false, "ADTS AAC is playable"},
		{notifyFile{"note.ogg", "application/ogg", "OggS\x00\x02\x00\x00"}, "audio/ogg", false, "Ogg Vorbis is playable"},
		{notifyFile{"memo.opus", "", "OggS\x00\x02\x00\x00"}, "audio/ogg", false, "Ogg Opus is playable"},
		{notifyFile{"beep.wav", "audio/x-wav", "RIFF\x24\x00\x00\x00WAVEfmt "}, "audio/wav", false, "a WAV is playable"},
		{notifyFile{"song.flac", "audio/flac", "fLaC\x00\x00\x00\x22"}, "audio/flac", false, "a FLAC is playable"},
		{notifyFile{"talk.webm", "audio/webm", "\x1a\x45\xdf\xa3\x9f\x42\x86\x81\x01"}, "audio/webm", false, "an audio/webm file is audio although .webm is a video extension"},
		{notifyFile{"clip.webm", "video/webm", "\x1a\x45\xdf\xa3\x9f\x42\x86\x81\x01"}, "", true, "a video/webm file keeps the video player"},
		{notifyFile{"fake.mp3", "audio/mpeg", "<html><script>alert(1)</script></html>"}, "", false, "HTML cannot claim an .mp3 name"},
		{notifyFile{"tune.mid", "audio/midi", "MThd\x00\x00\x00\x06"}, "", false, "MIDI is not played natively: download only"},
		{notifyFile{"cover.svg", "audio/mpeg", "<svg xmlns=\"http://www.w3.org/2000/svg\"/>"}, "", false, "SVG cannot claim to be audio"},
	}
	upload := make([]notifyFile, len(files))
	for i, c := range files {
		upload[i] = c.file
	}
	rec := postNotifyMultipartAttachments(t, f.Mux, conv, upload)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	dash := dashHandlerForTest(t)
	var payload struct {
		Messages []struct {
			Attachments []struct {
				URL   string `json:"url"`
				Audio bool   `json:"audio"`
				Video bool   `json:"video"`
			} `json:"attachments"`
		} `json:"messages"`
	}
	snap := testharness.Serve(dash, testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
	require.Equal(t, http.StatusOK, snap.Code, snap.Body.String())
	testharness.DecodeJSON(t, snap, &payload)
	require.Len(t, payload.Messages, 1)
	attachments := payload.Messages[0].Attachments
	require.Len(t, attachments, len(files))

	for i, c := range files {
		got := attachments[i]
		assert.Equal(t, c.audioType != "", got.Audio, "%s: %s", c.file.name, c.why)
		assert.Equal(t, c.video, got.Video, "%s: video verdict", c.file.name)
		served := testharness.Serve(dash, testharness.JSONRequest(t, http.MethodGet, got.URL, nil))
		require.Equal(t, http.StatusOK, served.Code, c.file.name)
		assert.Equal(t, "nosniff", served.Header().Get("X-Content-Type-Options"), c.file.name)
		assert.Contains(t, served.Header().Get("Content-Disposition"), "attachment", c.file.name)
		if c.audioType != "" {
			assert.Equal(t, c.audioType, served.Header().Get("Content-Type"),
				"%s: a confirmed audio file is served as its sniffed type", c.file.name)
		} else {
			assert.NotContains(t, served.Header().Get("Content-Type"), "html", c.file.name)
		}
	}

	// The player seeks with Range requests.
	req := testharness.JSONRequest(t, http.MethodGet, attachments[0].URL, nil)
	req.Header.Set("Range", "bytes=0-2")
	ranged := testharness.Serve(dash, req)
	require.Equal(t, http.StatusPartialContent, ranged.Code, ranged.Body.String())
	assert.Equal(t, "ID3", ranged.Body.String())
	assert.Equal(t, "audio/mpeg", ranged.Header().Get("Content-Type"))
}
