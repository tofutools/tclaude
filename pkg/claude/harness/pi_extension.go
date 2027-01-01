package harness

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/tofutools/tclaude/pkg/common"
)

// pi's live status comes from tclaude's own pi extension (piextension/
// tclaude-pi.ts), not from installed hooks: pi has no hook configuration, and
// tclaude never writes into ~/.pi. The extension is embedded in the binary,
// written read-only under ~/.tclaude/pi-extension at a path named by its
// content hash, checked byte-for-byte before every launch, and loaded with
// `pi -e <path>`. It runs the hook callback named by PiHookBinEnvVar.
//
// Not under the private data directory: tclaude's sandbox hides that from the
// pane, and the pane is where pi loads the extension. tclaude's sandbox mounts
// the hash directory read-only, and the per-launch check replaces a file that
// differs before pi reads it.

//go:embed piextension/tclaude-pi.ts
var piExtensionSource []byte

// The approval and tool permission extension (pi_approval.go) ships the same
// way, in the same directory: its hash covers both files.
//
//go:embed piextension/tclaude-pi-permissions.ts
var piPermissionExtensionSource []byte

const (
	// PiHookBinEnvVar carries the absolute tclaude path the extension runs.
	PiHookBinEnvVar = "TCLAUDE_PI_HOOK_BIN"
	// PiManagedRulesEnvVar names a managed launch's RULES.md, which the
	// status extension appends to the system prompt.
	PiManagedRulesEnvVar = "TCLAUDE_PI_MANAGED_RULES"
	// PiUploadDirEnvVar names the session's own upload folder, whose pictures
	// the status extension attaches to a message that names them.
	PiUploadDirEnvVar         = "TCLAUDE_PI_UPLOAD_DIR"
	piExtensionFile           = "tclaude-pi.ts"
	piPermissionExtensionFile = "tclaude-pi-permissions.ts"
)

// piExtensionFiles is what the extension directory holds.
func piExtensionFiles() map[string][]byte {
	return map[string][]byte{
		piExtensionFile:           piExtensionSource,
		piPermissionExtensionFile: piPermissionExtensionSource,
	}
}

// PiPermissionExtensionPath is the permission extension materialized next to
// the status extension at statusExtension (MaterializePiExtension).
func PiPermissionExtensionPath(statusExtension string) string {
	return filepath.Join(filepath.Dir(statusExtension), piPermissionExtensionFile)
}

// PiExtensionSource returns the embedded extension.
func PiExtensionSource() []byte { return bytes.Clone(piExtensionSource) }

// piExtensionCacheDir is a variable so tests can point it at a temp dir.
var piExtensionCacheDir = func() (string, error) {
	dir := common.TclaudeDir()
	if dir == "" {
		return "", errors.New("cannot resolve tclaude's directory")
	}
	return filepath.Join(dir, "pi-extension"), nil
}

// MaterializePiExtension returns the path of the embedded status extension
// on disk, writing the extension files first when absent. They live in a
// directory named by their content hash, are read-only, and are verified
// against the embedded bytes on every call; a file that differs (tampered
// with, or truncated by a crash) is replaced rather than loaded.
func MaterializePiExtension() (string, error) {
	root, err := piExtensionCacheDir()
	if err != nil {
		return "", fmt.Errorf("pi extension: %w", err)
	}
	dir, err := materializeHashedFiles(root, piExtensionFiles())
	if err != nil {
		return "", fmt.Errorf("pi extension: %w", err)
	}
	return filepath.Join(dir, piExtensionFile), nil
}

// openRegularFile opens a regular file for reading, following a final
// symlink only when follow is set. It opens before it checks, so the file
// it returns is the one it checked, and opens non-blocking, so a FIFO put in
// its place fails the check instead of hanging.
func openRegularFile(path string, follow bool) (*os.File, fs.FileInfo, error) {
	flags := syscall.O_RDONLY | syscall.O_NONBLOCK | syscall.O_CLOEXEC
	if !follow {
		flags |= syscall.O_NOFOLLOW
	}
	fd, err := syscall.Open(path, flags, 0)
	if err != nil {
		return nil, nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, &fs.PathError{Op: "open", Path: path, Err: errors.New("not a regular file")}
	}
	return file, info, nil
}

// readNoFollow reads a regular file, refusing a symlink in its place.
func readNoFollow(path string) ([]byte, error) {
	return readRegularFile(path, false, 1<<20)
}

// readRegularFile reads at most limit bytes of a regular file
// (openRegularFile).
func readRegularFile(path string, follow bool, limit int64) ([]byte, error) {
	file, info, err := openRegularFile(path, follow)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	if info.Size() > limit {
		return nil, &fs.PathError{Op: "read", Path: path, Err: fmt.Errorf("larger than %d bytes", limit)}
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, &fs.PathError{Op: "read", Path: path, Err: fmt.Errorf("larger than %d bytes", limit)}
	}
	return raw, nil
}
