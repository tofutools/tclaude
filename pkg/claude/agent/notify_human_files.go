package agent

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/filelink"
)

// notifyHumanFileOffer is the daemon's challenge for the files a sent message
// names by path. The daemon made it from the text alone; it says nothing about
// the files.
type notifyHumanFileOffer struct {
	Post  string   `json:"post"` // the post in the chat, "" for a notification
	Nonce string   `json:"nonce"`
	Paths []string `json:"paths"`
	Over  []string `json:"over"`
}

// notifyHumanFileBudget bounds the reading of all files, so a disk that hangs
// costs the links and not the command. A var for tests.
var notifyHumanFileBudget = 20 * time.Second

// offerNotifyHumanFiles reads the files a sent message names, proves that to
// the daemon, and says what became of each path. It runs where the agent runs,
// so it reads exactly what the agent may read.
//
// The message is out already: nothing here fails the command. The daemon's
// answer is the same whatever it finds, so the output must not read as "the
// human has a link".
func offerNotifyHumanFiles(id int64, offer *notifyHumanFileOffer, stdout, stderr io.Writer) {
	if offer == nil {
		return
	}
	proofs, unread, ok := proveFiles(id, offer, stderr)
	if !ok {
		return
	}
	for _, path := range offer.Paths {
		switch {
		case unread[path]:
			fmt.Fprintf(stdout, "  stays plain text, you cannot read it as a file with content: %s\n", path)
		case proofs[path].MAC == "":
			fmt.Fprintf(stdout, "  stays plain text, reading it took too long: %s\n", path)
		default:
			fmt.Fprintf(stdout, "  offered as a download link: %s\n", path)
		}
	}
	for _, path := range offer.Over {
		fmt.Fprintf(stdout, "  stays plain text, a message links at most %d files: %s\n", filelink.MaxPaths, path)
	}
	if len(proofs) > 0 {
		fmt.Fprintln(stdout, "An offered path becomes a link in the dashboard only if tclaude finds the same file there. You are not told whether it did.")
	}
}

// offerChatFiles does the same for a post, or a message that is one, in a line: agents name
// files to each other all the time.
func offerChatFiles(offer *notifyHumanFileOffer, stdout, stderr io.Writer) {
	if offer == nil {
		return
	}
	switch proofs, _, ok := proveFiles(0, offer, stderr); {
	case !ok || len(proofs) == 0:
	case len(proofs) == 1:
		fmt.Fprintln(stdout, "The operator is offered a download link to the file that the text names.")
	default:
		fmt.Fprintf(stdout, "The operator is offered download links to %d files that the text names.\n", len(proofs))
	}
}

// proveFiles reads the files and sends the proofs. unread are the paths that are no readable
// file; ok is false when nothing came through.
func proveFiles(id int64, offer *notifyHumanFileOffer, stderr io.Writer) (proofs map[string]filelink.Proof, unread map[string]bool, ok bool) {
	nonce, err := base64.StdEncoding.DecodeString(offer.Nonce)
	if err != nil {
		return nil, nil, false
	}
	type result struct {
		path  string
		proof filelink.Proof
		err   error
	}
	results := make(chan result, len(offer.Paths))
	go func() {
		for _, path := range offer.Paths {
			proof, err := filelink.Answer(nonce, path)
			results <- result{path, proof, err}
		}
	}()
	proofs, unread = map[string]filelink.Proof{}, map[string]bool{}
	deadline := time.After(notifyHumanFileBudget)
wait:
	for range offer.Paths {
		select {
		case r := <-results:
			if r.err == nil {
				proofs[r.path] = r.proof
			} else {
				unread[r.path] = true
			}
		case <-deadline:
			break wait
		}
	}
	if len(proofs) > 0 {
		err := agentwire.DaemonRequest(http.MethodPost, "/v1/notify-human/file-proofs",
			map[string]any{"id": id, "post": offer.Post, "nonce": offer.Nonce, "proofs": proofs}, nil, agentwire.DaemonOpts{})
		if err != nil {
			fmt.Fprintf(stderr, "Warning: the message was sent, but its file paths stay plain text: %v\n", err)
			return nil, nil, false
		}
	}
	return proofs, unread, true
}
