// Package backupcmd implements `tclaude backup`: back up every agent and
// group on this machine, and see how the backups are doing. See
// docs/backup.md.
package backupcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
	"github.com/tofutools/tclaude/pkg/common"
)

type Params struct{}

// Cmd returns the `backup` command group.
func Cmd() *cobra.Command {
	return boa.CmdT[Params]{
		Use:   "backup",
		Short: "Back up every agent and group on this machine, and restore them",
		Long: "Back up every agent and group on this machine, with their conversations, to an\n" +
			"encrypted restic repository. Scheduled backups are off until backup.enabled is\n" +
			"set in config.json. For the operator only: agents cannot use it.\n\n" +
			"Harness logins are never backed up. See docs/backup.md.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds:     []*cobra.Command{runCmd(), statusCmd(), lsCmd(), checkCmd(), restoreCmd(), releaseHoldCmd()},
		RunFunc:     func(_ *Params, cmd *cobra.Command, _ []string) { _ = cmd.Help() },
	}.ToCobra()
}

// errOperatorOnly: the backup holds every agent's conversations and the
// machine's own keys.
var errOperatorOnly = errors.New("tclaude backup is for the operator; run it in your own terminal")

// command runs one subcommand's body with an interruptible context.
func command(cmd *cobra.Command, body func(ctx context.Context, out io.Writer) error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	err := errOperatorOnly
	if !agentipc.ManagedAgentProcess() {
		err = body(ctx, cmd.OutOrStdout())
	}
	if err != nil {
		stop()
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// settings is the configured backup block, with the repository given on the
// command line in its place.
func settings(repository string) (config.BackupConfig, error) {
	cfg, err := config.Load()
	if err != nil {
		return config.BackupConfig{}, err
	}
	b := cfg.BackupSettings()
	if repository != "" {
		b.Repository = repository
	}
	return b, nil
}

// openStore is replaced in tests.
var openStore = func(b config.BackupConfig) (fleetbackup.Store, error) { return fleetbackup.OpenRestic(b) }

func open(repository string) (config.BackupConfig, fleetbackup.Store, error) {
	b, err := settings(repository)
	if err != nil {
		return b, nil, err
	}
	store, err := openStore(b)
	return b, store, err
}

type runParams struct {
	Repository string `long:"repository" optional:"true" help:"Use this restic repository instead of the configured one"`
	Git        bool   `long:"git" optional:"true" help:"Bring the readable Git copy up to date instead"`
}

func runCmd() *cobra.Command {
	return boa.CmdT[runParams]{
		Use:         "run",
		Short:       "Take a backup now",
		Long:        "Take a full backup now. The daemon and the agents may keep running. The\nrepository is created if it does not exist.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *runParams, cmd *cobra.Command, _ []string) {
			command(cmd, func(ctx context.Context, out io.Writer) error { return runBackup(ctx, out, p) })
		},
	}.ToCobra()
}

func runGit(ctx context.Context, out io.Writer) error {
	b, err := settings("")
	if err != nil {
		return err
	}
	g := b.GitSettings()
	state, err := fleetbackup.RunGit(ctx, g)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Readable copy in %s: commit %s, %d files, %s, in %.1f s\nIt is not encrypted: messages in it are readable by anyone who can read the folder.\n",
		g.Repository, short(state.Snapshot), state.Files, size(state.Bytes), state.Seconds)
	for _, w := range state.Warnings {
		fmt.Fprintf(out, "  warning: %s\n", w)
	}
	return nil
}

func runBackup(ctx context.Context, out io.Writer, p *runParams) error {
	if p.Git {
		if p.Repository != "" {
			return errors.New("--repository is for the encrypted backup; the Git copy goes to backup.git.repository")
		}
		return runGit(ctx, out)
	}
	b, store, err := open(p.Repository)
	if err != nil {
		return err
	}
	state, err := fleetbackup.Run(ctx, b, store)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Backup %s: %d files, %s (%s new) in %.1f s\n", short(state.Snapshot),
		state.Files, size(state.Bytes), size(state.Added), state.Seconds)
	for _, w := range state.Warnings {
		fmt.Fprintf(out, "  warning: %s\n", w)
	}
	return nil
}

type statusParams struct {
	JSON bool `long:"json" help:"Print the status as JSON"`
}

type statusJSON struct {
	Enabled    bool   `json:"enabled"`
	Repository string `json:"repository"`
	Every      string `json:"every"`
	Problem    string `json:"problem,omitempty"`
	Held       bool   `json:"held,omitempty"`
	fleetbackup.State
	// Git is the readable copy; nil when it was never used.
	Git *statusJSON `json:"git,omitempty"`
}

func statusCmd() *cobra.Command {
	return boa.CmdT[statusParams]{
		Use:         "status",
		Short:       "Show the last good backup and any trouble",
		Long:        "Show whether scheduled backups are on, the last good backup and any trouble\nsince. Reads this machine's own record, not the repository. Exits 1 when the\nbackups need attention.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *statusParams, cmd *cobra.Command, _ []string) {
			command(cmd, func(_ context.Context, out io.Writer) error { return showStatus(out, p, time.Now()) })
		},
	}.ToCobra()
}

func showStatus(out io.Writer, p *statusParams, now time.Time) error {
	b, err := settings("")
	if err != nil {
		return err
	}
	state, err := fleetbackup.LoadStateFor(fleetbackup.Encrypted, b.Repository)
	if err != nil {
		return err
	}
	gitState, err := fleetbackup.LoadStateFor(fleetbackup.GitForm, b.GitSettings().Repository)
	if err != nil {
		return err
	}
	s := statusJSON{Enabled: b.Enabled, Repository: b.Repository, Every: b.EveryDuration().String(), Held: restorehold.Held(), State: state}
	if b.Enabled && !s.Held {
		s.Problem = fleetbackup.Overdue(b.EveryDuration(), state, now)
	}
	if g := b.GitSettings(); g.Enabled || !gitState.LastAttempt.IsZero() {
		gitState.Credentials = nil // The warning has the count.
		s.Git = &statusJSON{Enabled: g.Enabled, Repository: g.Repository, Every: g.EveryDuration().String(), State: gitState}
		if g.Enabled && !s.Held {
			s.Git.Problem = fleetbackup.Overdue(g.EveryDuration(), gitState, now)
		}
	}
	if p.JSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		err = enc.Encode(s)
	} else {
		printStatus(out, s, now)
	}
	if err == nil && (s.Problem != "" || s.Git != nil && s.Git.Problem != "") {
		return errors.New("the backups need attention")
	}
	return err
}

func printStatus(out io.Writer, s statusJSON, now time.Time) {
	if s.Held {
		fmt.Fprintf(out, "This machine is held after a restore%s. No backups are taken until\n`tclaude backup release-hold`.\n", heldFrom())
	}
	printForm(out, "Scheduled backups:", s, now)
	if s.Git != nil {
		fmt.Fprintln(out)
		printForm(out, "Readable Git copy:", *s.Git, now)
	}
}

func printForm(out io.Writer, name string, s statusJSON, now time.Time) {
	if s.Enabled {
		fmt.Fprintf(out, "%s on, every %s, to %s\n", name, s.Every, s.Repository)
	} else {
		fmt.Fprintln(out, name, "off")
	}
	if s.LastSuccess.IsZero() {
		fmt.Fprintln(out, "Last good backup:  none")
	} else {
		fmt.Fprintf(out, "Last good backup:  %s (%s ago), %s, %d files, %s\n", s.LastSuccess.Format("2006-01-02 15:04"),
			now.Sub(s.LastSuccess).Round(time.Minute), short(s.Snapshot), s.Files, size(s.Bytes))
	}
	if s.Failures > 0 {
		fmt.Fprintf(out, "Failed since then: %d, last at %s: %s\n", s.Failures, s.LastAttempt.Format("2006-01-02 15:04"), s.LastError)
	}
	for _, w := range s.Warnings {
		fmt.Fprintf(out, "Warning: %s\n", w)
	}
}

type lsParams struct {
	Repository string `long:"repository" optional:"true" help:"Use this restic repository instead of the configured one"`
	JSON       bool   `long:"json" help:"Print the backups as JSON"`
}

func lsCmd() *cobra.Command {
	return boa.CmdT[lsParams]{
		Use:         "ls",
		Short:       "List the backups in the repository",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *lsParams, cmd *cobra.Command, _ []string) {
			command(cmd, func(ctx context.Context, out io.Writer) error { return list(ctx, out, p) })
		},
	}.ToCobra()
}

func list(ctx context.Context, out io.Writer, p *lsParams) error {
	_, store, err := open(p.Repository)
	if err != nil {
		return err
	}
	snaps, err := store.Snapshots(ctx, fleetbackup.Tag)
	if err != nil {
		return err
	}
	if p.JSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(snaps)
	}
	if len(snaps) == 0 {
		fmt.Fprintln(out, "No backups.")
	}
	for _, s := range snaps {
		line := fmt.Sprintf("%s  %s  %s", short(s.ID), s.Time.Local().Format("2006-01-02 15:04:05"), s.Hostname)
		if s.Summary != nil {
			line += fmt.Sprintf("  %d files, %s (%s new)", s.Summary.TotalFilesProcessed, size(s.Summary.TotalBytesProcessed), size(s.Summary.DataAddedPacked))
		}
		fmt.Fprintln(out, line)
	}
	return nil
}

type checkParams struct {
	Repository string `long:"repository" optional:"true" help:"Use this restic repository instead of the configured one"`
	ReadData   string `long:"read-data" optional:"true" help:"Also read this share of the stored data back, such as 10% or 1/7"`
}

func checkCmd() *cobra.Command {
	return boa.CmdT[checkParams]{
		Use:         "check",
		Short:       "Check the repository for damage",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *checkParams, cmd *cobra.Command, _ []string) {
			command(cmd, func(ctx context.Context, out io.Writer) error {
				_, store, err := open(p.Repository)
				if err != nil {
					return err
				}
				said, err := store.Check(ctx, p.ReadData)
				fmt.Fprint(out, said)
				return err
			})
		},
	}.ToCobra()
}

func short(id string) string { return id[:min(8, len(id))] }

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f kB", float64(n)/(1<<10))
}
