package agentd

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// The members of an imported group work in its target folder. So an agent in a sandbox
// shows first that it can write there, as for a spawn (spawn_dir_proof.go). People and
// agents without a sandbox aren't asked.

// errImportAnswered: the import stopped, and the response is written.
var errImportAnswered = errors.New("import: answered")

// importFolderOf is the target folder as an import by convID takes it, "" for none, and
// whether they have to show that they can write there. It's then a path without links to a
// folder that is there.
func importFolderOf(convID, into string) (folder string, asks bool, err error) {
	if into == "" {
		return "", false, nil
	}
	exempt, err := dirWriteProofCallerExempt(convID)
	if err != nil || exempt {
		return into, false, err
	}
	if folder, err = filepath.Abs(chosenFolder(into)); err != nil {
		return "", true, err
	}
	real, err := filepath.EvalSymlinks(folder)
	if err == nil {
		var info os.FileInfo
		if info, err = os.Stat(real); err == nil && !info.IsDir() {
			err = errors.New("it is no folder")
		}
	}
	if err != nil {
		return "", true, &importFolderError{fmt.Sprintf("the target folder %s has to be there already: %v", folder, err)}
	}
	return real, true, nil
}

// importFolderError is about the folder that the caller named.
type importFolderError struct{ msg string }

func (e *importFolderError) Error() string { return e.msg }

// importWriteDirs are the folders in which members that land so can write: the target, and
// what git keeps elsewhere for it.
func importWriteDirs(folder string, landings []*groupMemberLanding) ([]string, error) {
	dirs := []string{folder}
	if !slices.ContainsFunc(landings, func(l *groupMemberLanding) bool {
		return spawnUsesPinnedGitCommonDir(l.Harness, l.Posture.mode, l.Posture.SandboxImplementation)
	}) {
		return dirs, nil
	}
	common, err := harness.GitCommonDir(folder)
	if err != nil {
		return nil, err
	}
	return appendUniqueDirs(dirs, spawnRepositoryWriteDirs(folder, common, "")...), nil
}

// importProof asks whoever imports for a proof of the folders. done takes its traces away.
type importProof struct {
	w      http.ResponseWriter
	r      *http.Request
	convID string
	token  string
	dirs   []string
}

func (p *importProof) require(folder string, landings []*groupMemberLanding) error {
	dirs, err := importWriteDirs(folder, landings)
	if err != nil {
		return err
	}
	resolved, token, ok := requireDirWriteProofToken(p.w, p.r, p.convID, p.r.Header.Get(agentwire.WriteProofHeader), dirs)
	if !ok {
		return errImportAnswered
	}
	for _, dir := range resolved {
		p.dirs = appendUniqueDirs(p.dirs, dir)
	}
	p.token = token
	if resolved[folder] != folder {
		return &importFolderError{fmt.Sprintf("the target folder %s changed meanwhile: ask again", folder)}
	}
	return nil
}

func (p *importProof) done() {
	if p != nil {
		cleanupDirWriteProofMarkers(p.token, p.dirs)
	}
}

func writeImportFolderError(w http.ResponseWriter, err error) {
	if refused := (*importFolderError)(nil); errors.As(err, &refused) {
		writeError(w, http.StatusBadRequest, "invalid_cwd", "import: "+err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "io", "import: "+err.Error())
}
