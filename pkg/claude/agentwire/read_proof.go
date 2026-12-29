package agentwire

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/gitstore"
)

// When git works for an agent in a repository that borrows objects from others
// (objects/info/alternates), the daemon asks the agent to show that it can read
// those: with a sum over them, for a seed of the daemon's. This command runs in
// the agent's sandbox, so it can calculate it if the agent can read them. It does
// so for whatever request the question comes to, and nobody sees anything of it.

const (
	// ReadProofRequiredCode is the code of an answer that has a ReadProof.
	ReadProofRequiredCode = "read_proof_required"
	// ReadProofHeader has the token, and then the sum for each folder.
	ReadProofHeader = "X-Tclaude-Read-Proof"
	// WriteProofHeader has the token of a write-proof for a request whose body is a file. In
	// JSON it is write_proof_token.
	WriteProofHeader = "X-Tclaude-Write-Proof"

	// maxReadProofs is how often one request is answered: a chain of repositories
	// is asked for link by link, and once more when somebody worked in one.
	maxReadProofs = 24
	readProofTime = 2 * time.Minute
)

// ReadProof is what the daemon asks for.
type ReadProof struct {
	Token   string   `json:"token"`
	Seed    string   `json:"seed"`
	Folders []string `json:"folders"` // of objects
}

// answerReadProof is the header for the daemon's question, or "" when err isn't
// one.
func answerReadProof(err error) (string, error) {
	var refused *DaemonError
	if !errors.As(err, &refused) || refused.Code != ReadProofRequiredCode {
		return "", nil
	}
	var body struct {
		Proof ReadProof `json:"read_proof"`
	}
	if json.Unmarshal(refused.Raw, &body) != nil || body.Proof.Token == "" || len(body.Proof.Folders) == 0 {
		return "", nil
	}
	seed, err := hex.DecodeString(body.Proof.Seed)
	if err != nil {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), readProofTime)
	defer cancel()
	fields := []string{body.Proof.Token}
	for _, folder := range body.Proof.Folders {
		sum, err := gitstore.Answer(ctx, folder, seed)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			return "", fmt.Errorf("this repository borrows objects from %s, which can't be read from here (%w). "+
				"tclaude gives git only what you can read yourself. Either the sandbox profile lets you read that folder, "+
				"or the repository gets objects of its own: git repack -a -d, then remove .git/objects/info/alternates", folder, err)
		}
		if err != nil {
			return "", fmt.Errorf("this repository borrows objects from %s: %w", folder, err)
		}
		fields = append(fields, hex.EncodeToString(sum))
	}
	return strings.Join(fields, " "), nil
}
