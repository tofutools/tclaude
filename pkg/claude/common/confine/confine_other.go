//go:build !linux && !darwin

package confine

import (
	"os"
	"os/exec"
	"path/filepath"
)

// Available says whether Command can work here.
func Available() error { return ErrUnavailable }

// AttributesAvailable says whether files' modes, owners and times stay alone.
func AttributesAvailable() error { return ErrUnavailable }

func openFolder(path string) (*os.File, error) { return os.Open(path) }

func pathOf(folder *os.File) (string, error) { return filepath.EvalSymlinks(folder.Name()) }

func makeFolderIn(folder *os.File, name string, mode os.FileMode) error {
	return os.Mkdir(filepath.Join(folder.Name(), name), mode)
}

func openBelow(*os.File, []string) (*os.File, error) { return nil, ErrUnavailable }

func createIn(*os.File, string) (*os.File, error) { return nil, ErrUnavailable }

func openFolderIn(*os.File, string) (*os.File, error) { return nil, ErrUnavailable }

func linkIn(*os.File, string, string) error { return ErrUnavailable }

func renameIn(*os.File, string, string) error { return ErrUnavailable }

func removeIn(*os.File, string) error { return ErrUnavailable }

func command(*exec.Cmd, []*Folder) error { return ErrUnavailable }

// RunHelper is for Linux only.
func RunHelper([]string) error { return ErrUnavailable }
