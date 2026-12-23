package agent

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/filelink"
)

// notifyHumanFileOffer is the daemon's challenge for the files a sent message
// names by path. The daemon made it from the text alone; it says nothing about
// the files.
type notifyHumanFileOffer struct {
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
	nonce, err := base64.StdEncoding.DecodeString(offer.Nonce)
	if err != nil {
		return
	}
	type result struct{ path, proof string }
	results := make(chan result, len(offer.Paths))
	go func() {
		for _, path := range offer.Paths {
			results <- result{path, proveNotifyHumanFile(nonce, path)}
		}
	}()
	proofs := map[string]string{}
	deadline := time.After(notifyHumanFileBudget)
wait:
	for range offer.Paths {
		select {
		case r := <-results:
			if r.proof != "" {
				proofs[r.path] = r.proof
			}
		case <-deadline:
			break wait
		}
	}
	if len(proofs) > 0 {
		err := DaemonRequest(http.MethodPost, "/v1/notify-human/file-proofs",
			map[string]any{"id": id, "nonce": offer.Nonce, "proofs": proofs}, nil, DaemonOpts{})
		if err != nil {
			fmt.Fprintf(stderr, "Warning: the message was sent, but its file paths stay plain text: %v\n", err)
			return
		}
	}
	for _, path := range offer.Paths {
		if proofs[path] != "" {
			fmt.Fprintf(stdout, "  offered as a download link: %s\n", path)
		} else {
			fmt.Fprintf(stdout, "  stays plain text, you cannot read it as a file with content: %s\n", path)
		}
	}
	for _, path := range offer.Over {
		fmt.Fprintf(stdout, "  stays plain text, a message links at most %d files: %s\n", filelink.MaxPaths, path)
	}
	if len(proofs) > 0 {
		fmt.Fprintln(stdout, "An offered path becomes a link in the dashboard only if tclaude finds the same file there. You are not told whether it did.")
	}
}

func proveNotifyHumanFile(nonce []byte, path string) string {
	f, info, err := filelink.Open(path, 0)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	proof, err := filelink.Prove(nonce, path, f, info.Size())
	if err != nil {
		return ""
	}
	return proof
}
