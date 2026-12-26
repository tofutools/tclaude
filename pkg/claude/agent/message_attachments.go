package agent

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// ReadAttachments reads the files for a message. The
// CLI reads them as the caller, so an agent can only attach what it can
// read itself; the daemon never opens a caller-supplied path.
func ReadAttachments(paths []string) ([]proto.AttachmentPayload, error) {
	if len(paths) > proto.MaxAttachments {
		return nil, fmt.Errorf("at most %d attachments per message", proto.MaxAttachments)
	}
	var out []proto.AttachmentPayload
	total := 0
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			return nil, fmt.Errorf("%s: not a regular file", path)
		}
		data, err := io.ReadAll(io.LimitReader(f, proto.MaxAttachmentBytes+1))
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		total += len(data)
		if total > proto.MaxAttachmentBytes {
			return nil, fmt.Errorf("attachments exceed %d KiB in total", proto.MaxAttachmentBytes/1024)
		}
		out = append(out, proto.AttachmentPayload{Name: filepath.Base(path), Data: data})
	}
	return out, nil
}

// sendMessageWithFiles sends a message with files. They go behind it, and the daemon reads them
// from there, but for a recipient elsewhere (another machine or a group), and for a daemon from
// before that, they are in the message, which holds less. rc is not rcOK when nothing was sent.
func sendMessageWithFiles(path string, payload map[string]any, attach []string, elsewhere bool, out any, stderr io.Writer) (rc int, err error) {
	if len(attach) == 0 {
		return rcOK, DaemonRequest(http.MethodPost, path, payload, out, DaemonOpts{})
	}
	var info struct {
		MessageFiles bool `json:"message_files"`
	}
	if !elsewhere {
		if err := DaemonGet("/v1/info", &info); err != nil {
			return rcOK, err
		}
	}
	if info.MessageFiles {
		if len(attach) > notifyHumanAutoZipFileCount {
			fmt.Fprintf(stderr, "Error: a message takes at most %d files; pack more as one archive first\n", notifyHumanAutoZipFileCount)
			return rcInvalidArg, nil
		}
		upload, rc := uploadWithFiles("message", payload, attach, stderr)
		if rc != rcOK {
			return rc, nil
		}
		return rcOK, DaemonPostUpload(path, upload, out, DaemonOpts{})
	}
	atts, err := ReadAttachments(attach)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		if !elsewhere {
			fmt.Fprintln(stderr, "The running agentd is older than this command. Once it is restarted, a message takes 20 files and 256 MiB.")
		}
		return rcInvalidArg, nil
	}
	payload["attachments"] = atts
	return rcOK, DaemonRequest(http.MethodPost, path, payload, out, DaemonOpts{})
}
