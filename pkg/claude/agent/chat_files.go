package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

// chatFile is a file on a post.
type chatFile struct {
	ID          int64  `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	URL         string `json:"url"`
}

func (f chatFile) String() string {
	return fmt.Sprintf("  [file] %s  %s  %s", agentwire.ChatLine(f.Filename), agentwire.ChatLine(f.ContentType), humanSize(f.SizeBytes))
}

// chatPostWithFiles is the request body of a post with files.
func chatPostWithFiles(payload map[string]any, paths []string, stderr io.Writer) (*FileUpload, int) {
	files, _, hasDir, rc := expandAttachPaths(paths, stderr)
	switch {
	case rc != rcOK:
		return nil, rc
	case hasDir:
		fmt.Fprintln(stderr, "Error: attach files, not a folder; pack a folder as one archive first")
		return nil, rcInvalidArg
	case len(files) > notifyHumanAutoZipFileCount:
		fmt.Fprintf(stderr, "Error: a post takes at most %d files; pack more as one archive first\n", notifyHumanAutoZipFileCount)
		return nil, rcInvalidArg
	}
	return uploadWithFiles("post", payload, files, stderr)
}

// uploadWithFiles puts files behind a post or a message.
func uploadWithFiles(what string, payload map[string]any, files []string, stderr io.Writer) (*FileUpload, int) {
	first, err := json.Marshal(payload)
	if err != nil {
		return nil, chatFail(stderr, err)
	}
	upload, err := newFileUpload(what, first, files, maxExportArtifactBytes)
	if errors.Is(err, errUploadTooLarge) {
		fmt.Fprintf(stderr, "Error: a %s's files are at most %d MiB together\n", what, maxExportArtifactBytes>>20)
		return nil, rcInvalidArg
	} else if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return nil, rcInvalidArg
	}
	return upload, rcOK
}

type chatFilesParams struct {
	Post string `pos:"true" help:"The post (po_…, also one on another machine, po_…@laptop)"`
	Name string `pos:"true" optional:"true" help:"Only the file of this name"`
	Dir  string `long:"dir" optional:"true" help:"Folder to save them in (default: a new one under the temp dir). A file that is there already is not overwritten"`
}

func chatFilesCmd() *cobra.Command {
	return boa.CmdT[chatFilesParams]{
		Use: "files", Short: "Save a post's files and print where they are",
		Long: "Whoever can read a post can get its files. They are stored where agents can't reach them, so this is how you get to " +
			"them. History shows which posts have some. Send them with `tclaude agent chat post ch:… --attach <file>`.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatFilesParams, _ *cobra.Command, _ []string) {
			chatExit(runChatFiles(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatFiles(p *chatFilesParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	base := "/v1/chat/posts/" + url.PathEscape(p.Post) + "/files"
	var out struct {
		chatOutside
		Files []chatFile `json:"files"`
	}
	if err := DaemonGet(base, &out); err != nil {
		return chatFail(stderr, err)
	}
	wanted := []chatFile{}
	for _, f := range out.Files {
		if p.Name == "" || f.Filename == p.Name {
			wanted = append(wanted, f)
		}
	}
	if len(wanted) == 0 && p.Name != "" {
		fmt.Fprintf(stderr, "Error: the post has no file %q\n", p.Name)
		return rcInvalidArg
	} else if len(wanted) == 0 {
		fmt.Fprintln(stdout, "The post has no files.")
		return rcOK
	}
	out.print(stdout)
	dir, err := p.Dir, error(nil)
	if dir == "" {
		if dir, err = os.MkdirTemp("", "tclaude-chat-*"); err != nil {
			err = fmt.Errorf("%w. Name a folder that you can write in with --dir", err)
		}
	} else {
		err = os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcIOFailure
	}
	for _, f := range wanted {
		dest := filepath.Join(dir, filepath.Base(f.Filename))
		if _, err := os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, "Error: %s is there already\n", dest)
			return rcIOFailure
		}
		if err := saveDaemonFile(fmt.Sprintf("%s/%d", base, f.ID), dest); err != nil {
			return chatFail(stderr, fmt.Errorf("%s: %w", agentwire.ChatLine(f.Filename), err))
		}
		fmt.Fprintln(stdout, dest)
	}
	return rcOK
}

// chatSendingPause is between two questions how far a post is.
var chatSendingPause = time.Second

// waitForChatFiles waits for a post with files that is on its way to another machine, and returns
// the answer to it. Any other answer is returned as it is.
func waitForChatFiles(raw json.RawMessage, stderr io.Writer) (json.RawMessage, error) {
	var way struct {
		Sending bool   `json:"sending"`
		Key     string `json:"key"`
	}
	if json.Unmarshal(raw, &way) != nil || !way.Sending {
		return raw, nil
	}
	told := time.Now()
	for {
		var is struct {
			State, Code, Error string
			Post               json.RawMessage
			Crossed            json.RawMessage
			Sent               int64 `json:"sent_bytes"`
			Size               int64 `json:"size_bytes"`
		}
		err := agentwire.DaemonRequest(http.MethodGet, "/v1/chat/sending?key="+url.QueryEscape(way.Key), nil, &is, agentwire.DaemonOpts{})
		if err != nil {
			return nil, fmt.Errorf("%w (the post may still arrive; send it again with --key %s, and it is there once)", err, way.Key)
		}
		switch is.State {
		case "sent":
			return is.Post, nil
		case "failed":
			if len(is.Crossed) > 0 {
				held, err := json.Marshal(map[string]any{"code": is.Code, "error": is.Error, "crossed": is.Crossed})
				if err != nil {
					return nil, err
				}
				return nil, &agentwire.DaemonError{Status: http.StatusConflict, Code: is.Code, Msg: is.Error, Raw: held}
			}
			return nil, &agentwire.DaemonError{Status: http.StatusConflict, Code: is.Code, Msg: is.Error + ". Send it again: what has arrived of the files is kept there for an hour (with --key " + way.Key + " in the chat, it is there once)"}
		}
		if time.Since(told) > 10*time.Second {
			told = time.Now()
			fmt.Fprintf(stderr, "sending: %s of %s\n", humanSize(is.Sent), humanSize(is.Size))
		}
		time.Sleep(chatSendingPause)
	}
}
