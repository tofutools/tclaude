package fleetbackup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

// Snapshot is one backup in the repository.
type Snapshot struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Hostname string    `json:"hostname"`
	Tags     []string  `json:"tags"`
	Summary  *struct {
		TotalFilesProcessed int64 `json:"total_files_processed"`
		TotalBytesProcessed int64 `json:"total_bytes_processed"`
		DataAddedPacked     int64 `json:"data_added_packed"`
	} `json:"summary"`
}

// BackupRequest is one snapshot to take.
type BackupRequest struct {
	// Dir is the folder relative Paths are resolved in.
	Dir      string
	Paths    []string
	Excludes []string
	Tag      string
	Host     string
}

// BackupResult is what taking a snapshot did.
type BackupResult struct {
	harnesses  []string
	extra      int
	SnapshotID string `json:"snapshot_id"`
	Files      int64  `json:"total_files_processed"`
	Bytes      int64  `json:"total_bytes_processed"`
	Added      int64  `json:"data_added_packed"`
	// Incomplete means some files could not be read.
	Incomplete bool     `json:"-"`
	Problems   []string `json:"-"`
}

// Store is the repository backups go to. Restic is the real one; tests that
// are not about restic use a fake.
type Store interface {
	// Init creates the repository unless it exists.
	Init(ctx context.Context) error
	Backup(ctx context.Context, req BackupRequest) (BackupResult, error)
	// Snapshots lists the backups with a tag, oldest first.
	Snapshots(ctx context.Context, tag string) ([]Snapshot, error)
	// Forget applies the retention to one host's snapshots with a tag, and
	// with prune also frees the space.
	Forget(ctx context.Context, tag, host string, keep config.BackupKeepConfig, prune bool) error
	// Check verifies the repository; readData also reads a share of the
	// stored data, such as "5%".
	Check(ctx context.Context, readData string) (string, error)
	// List passes the name of everything in a snapshot, with a leading slash.
	List(ctx context.Context, snapshot string, fn func(name string)) error
	// Dump returns one file of a snapshot.
	Dump(ctx context.Context, snapshot, file string) ([]byte, error)
	// Restore unpacks into target the files of a snapshot that lie in folder
	// (the snapshot's top when empty) and are named by include (everything
	// when empty). Paths in target are relative to folder.
	Restore(ctx context.Context, snapshot, folder string, include []string, target string) error
}

// ErrNoRestic is returned when the restic program is not installed.
var ErrNoRestic = errors.New("restic is not installed; get it from https://restic.net or your package manager")

// ErrNoRepository is returned when the repository does not exist yet.
var ErrNoRepository = errors.New("the backup repository does not exist")

// Restic is a Store run by the restic program.
type Restic struct {
	repository string
	env        []string
	unlocked   bool
}

// ResticInstalled tells whether this process finds restic.
func ResticInstalled() bool {
	_, err := exec.LookPath("restic")
	return err == nil
}

// OpenRestic prepares restic for the configured repository. Without a
// configured password it leaves restic's own RESTIC_PASSWORD variables alone.
func OpenRestic(cfg config.BackupConfig) (*Restic, error) {
	if strings.TrimSpace(cfg.Repository) == "" {
		return nil, errors.New("no repository: set backup.repository in config.json or give --repository")
	}
	if !ResticInstalled() {
		return nil, ErrNoRestic
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	repository := config.ExpandHome(cfg.Repository, home)
	set := []string{"RESTIC_REPOSITORY=" + repository}
	drop := []string{"RESTIC_REPOSITORY", "RESTIC_REPOSITORY_FILE", "RESTIC_PROGRESS_FPS"}
	switch {
	case cfg.PasswordFile != "":
		set = append(set, "RESTIC_PASSWORD_FILE="+config.ExpandHome(cfg.PasswordFile, home))
	case cfg.PasswordCommand != "":
		// restic splits the command itself and runs no shell.
		set = append(set, "RESTIC_PASSWORD_COMMAND="+cfg.PasswordCommand)
	case os.Getenv("RESTIC_PASSWORD") == "" && os.Getenv("RESTIC_PASSWORD_FILE") == "" && os.Getenv("RESTIC_PASSWORD_COMMAND") == "":
		return nil, errors.New("no repository password: set backup.password_file or backup.password_command in config.json, or RESTIC_PASSWORD_FILE")
	}
	if len(set) > 1 {
		drop = append(drop, "RESTIC_PASSWORD", "RESTIC_PASSWORD_FILE", "RESTIC_PASSWORD_COMMAND")
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return slices.Contains(drop, key)
	})
	return &Restic{repository: repository, env: append(env, set...)}, nil
}

const (
	resticIncomplete   = 3
	resticNoRepository = 10
)

// run runs restic and returns its standard output. A failure carries what
// restic said about it.
func (r *Restic) run(ctx context.Context, dir string, args ...string) ([]byte, []string, error) {
	cmd := exec.CommandContext(ctx, "restic", args...)
	cmd.Env = r.env
	if dir != "" {
		cmd.Dir = dir
		cmd.Env = append(slices.Clone(r.env), "PWD="+dir)
	}
	holdPassLock(ctx, cmd)
	// An interrupt lets restic remove its lock on the repository.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGINT) }
	cmd.WaitDelay = 20 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if report, ok := ctx.Value(progressKey{}).(func(Progress)); ok && args[0] == "backup" {
		cmd.Stdout = io.MultiWriter(&stdout, &resticStatus{report: report})
	}
	err := cmd.Run()
	said := resticMessages(stderr.Bytes())
	if err == nil {
		return stdout.Bytes(), said, nil
	}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return stdout.Bytes(), said, ctx.Err()
	case errors.As(err, &exit) && exit.ExitCode() == resticNoRepository:
		return stdout.Bytes(), said, ErrNoRepository
	case len(said) > 0:
		return stdout.Bytes(), said, fmt.Errorf("restic %s: %w: %s", args[0], err, said[len(said)-1])
	}
	return stdout.Bytes(), said, fmt.Errorf("restic %s: %w", args[0], err)
}

// resticMessages reads what restic wrote to standard error: JSON objects with
// --json, plain lines otherwise.
func resticMessages(raw []byte) []string {
	var out []string
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimSpace(line)
		var m struct {
			Message string `json:"message"`
			Item    string `json:"item"`
			Error   struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &m) == nil {
			line, _, _ = strings.Cut(m.Message, "\n")
			if m.Error.Message != "" {
				line = m.Error.Message
			}
		}
		if line != "" {
			out = append(out, HideLogins(line))
		}
	}
	return out
}

// unlock removes the locks of a restic that was killed, which restic never
// does by itself: one killed while pruning would stop every later backup. It
// leaves those of a restic that may still be running: a live process on this
// machine, or less than half an hour old on another.
func (r *Restic) unlock(ctx context.Context) error {
	if r.unlocked {
		return nil
	}
	_, _, err := r.run(ctx, "", "unlock", "--json")
	r.unlocked = err == nil
	return err
}

func (r *Restic) Init(ctx context.Context) error {
	err := r.unlock(ctx)
	if !errors.Is(err, ErrNoRepository) {
		return err
	}
	_, _, err = r.run(ctx, "", "init", "--json")
	return err
}

func (r *Restic) Backup(ctx context.Context, req BackupRequest) (BackupResult, error) {
	excludes, err := os.CreateTemp("", "tclaude-backup-exclude-")
	if err != nil {
		return BackupResult{}, err
	}
	defer func() { _ = os.Remove(excludes.Name()) }()
	// restic expands $NAME in an exclude file; $$ is a plain dollar sign.
	_, err = excludes.WriteString(strings.ReplaceAll(strings.Join(req.Excludes, "\n"), "$", "$$") + "\n")
	if err = errors.Join(err, excludes.Close()); err != nil {
		return BackupResult{}, err
	}
	args := []string{"backup", "--json", "--retry-lock", "2m", "--group-by", "host,tags",
		"--tag", req.Tag, "--host", req.Host, "--exclude-file", excludes.Name(), "--"}
	// Only scan for callers showing totals. Scheduled and command-line
	// backups otherwise keep their low-I/O pass.
	if ctx.Value(progressKey{}) == nil {
		args = append([]string{"backup", "--no-scan"}, args[1:]...)
	}
	out, said, err := r.run(ctx, req.Dir, append(args, req.Paths...)...)
	var exit *exec.ExitError
	incomplete := errors.As(err, &exit) && exit.ExitCode() == resticIncomplete
	if err != nil && !incomplete {
		return BackupResult{}, err
	}
	var res BackupResult
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		if bytes.Contains(sc.Bytes(), []byte(`"message_type":"summary"`)) {
			if err := json.Unmarshal(sc.Bytes(), &res); err != nil {
				return BackupResult{}, fmt.Errorf("read restic's summary: %w", err)
			}
		}
	}
	if res.SnapshotID == "" {
		return BackupResult{}, errors.New("restic reported no snapshot")
	}
	res.Incomplete = incomplete
	if incomplete {
		res.Problems = said
	}
	return res, nil
}

func (r *Restic) Snapshots(ctx context.Context, tag string) ([]Snapshot, error) {
	out, _, err := r.run(ctx, "", "snapshots", "--json", "--no-lock", "--tag", tag)
	if err != nil {
		return nil, err
	}
	var snaps []Snapshot
	if err := json.Unmarshal(out, &snaps); err != nil {
		return nil, fmt.Errorf("read restic's snapshot list: %w", err)
	}
	slices.SortFunc(snaps, func(a, b Snapshot) int { return a.Time.Compare(b.Time) })
	return snaps, nil
}

func (r *Restic) Forget(ctx context.Context, tag, host string, keep config.BackupKeepConfig, prune bool) error {
	args := []string{"forget", "--json", "--retry-lock", "2m", "--tag", tag, "--host", host, "--group-by", "host,tags", "--keep-last", "1"}
	for _, k := range []struct {
		flag string
		n    int
	}{{"--keep-hourly", keep.Hourly}, {"--keep-daily", keep.Daily}, {"--keep-weekly", keep.Weekly}, {"--keep-monthly", keep.Monthly}} {
		if k.n > 0 {
			args = append(args, k.flag, strconv.Itoa(k.n))
		}
	}
	if _, _, err := r.run(ctx, "", args...); err != nil || !prune {
		return err
	}
	_, _, err := r.run(ctx, "", "prune", "--json", "--retry-lock", "2m")
	return err
}

func (r *Restic) Check(ctx context.Context, readData string) (string, error) {
	if err := r.unlock(ctx); err != nil {
		return "", err
	}
	args := []string{"check", "--retry-lock", "2m"}
	if readData != "" {
		args = append(args, "--read-data-subset", readData)
	}
	out, _, err := r.run(ctx, "", args...)
	return string(out), err
}

func (r *Restic) List(ctx context.Context, snapshot string, fn func(name string)) error {
	out, _, err := r.run(ctx, "", "ls", "--json", "--no-lock", snapshot)
	if err != nil {
		return err
	}
	for line := range bytes.Lines(out) {
		var node struct {
			Path string `json:"path"`
			Type string `json:"struct_type"`
		}
		if err := json.Unmarshal(line, &node); err != nil {
			return fmt.Errorf("read the list of files: %w", err)
		}
		if node.Type == "node" {
			fn(node.Path)
		}
	}
	return nil
}

func (r *Restic) Dump(ctx context.Context, snapshot, file string) ([]byte, error) {
	out, _, err := r.run(ctx, "", "dump", "--no-lock", snapshot, path.Join("/", file))
	return out, err
}

func (r *Restic) Restore(ctx context.Context, snapshot, folder string, include []string, target string) error {
	if err := r.unlock(ctx); err != nil {
		return err
	}
	from := snapshot
	if folder != "" {
		from += ":" + filepath.ToSlash(folder)
	}
	args := []string{"restore", from, "--json", "--retry-lock", "2m", "--target", target}
	for _, i := range include {
		args = append(args, "--include", escapeGlob(path.Join("/", i)))
	}
	_, _, err := r.run(ctx, "", args...)
	return err
}
