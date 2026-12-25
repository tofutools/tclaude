package backupcmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
	"github.com/tofutools/tclaude/pkg/common"
)

type restoreParams struct {
	Snapshot   string   `positional:"true" optional:"true" help:"Backup to restore, from 'tclaude backup ls'. Default: the newest"`
	Repository string   `long:"repository" optional:"true" help:"The restic repository. Give its password with RESTIC_PASSWORD_FILE or type it when asked"`
	Git        string   `long:"git" optional:"true" help:"Restore from the readable Git copy in this folder, or a clone of it, instead of a restic repository"`
	Host       string   `long:"host" optional:"true" help:"Take the newest backup of this machine, when the repository holds several"`
	Home       string   `long:"home" optional:"true" help:"Restore into this home folder instead of yours"`
	Map        []string `long:"map" optional:"true" help:"Where a folder of the old machine is on this one, as OLD=NEW. Repeatable. The home folder needs no entry"`
	Preview    bool     `long:"preview" optional:"true" help:"Say what would change, and write nothing"`
}

func restoreCmd() *cobra.Command {
	return boa.CmdT[restoreParams]{
		Use:   "restore",
		Short: "Restore every agent and group into an empty home folder",
		Long: "Restore a backup on a new machine. It may have another user name, home folder or\n" +
			"system: the old folders are replaced where tclaude or a harness looks something\n" +
			"up, and left alone in messages and conversations.\n\n" +
			"The home folder must not have agents, groups\n" +
			"or harness conversations yet: restore before you run `tclaude setup` or log in\n" +
			"to a harness.\n\n" +
			"The machine then starts held: it launches no agents, runs no schedules and does\n" +
			"not connect to federation until you run `tclaude backup release-hold`. Do that\n" +
			"only when the old machine is gone: two machines with one identity get in each\n" +
			"other's way.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *restoreParams, cmd *cobra.Command, _ []string) {
			command(cmd, func(ctx context.Context, out io.Writer) error { return restore(ctx, out, p) })
		},
	}.ToCobra()
}

func restore(ctx context.Context, out io.Writer, p *restoreParams) error {
	store, err := restoreStore(p)
	if err != nil {
		return err
	}
	folders := map[string]string{}
	for _, m := range p.Map {
		from, to, ok := strings.Cut(m, "=")
		if !ok {
			return fmt.Errorf("--map %s: write it as OLD=NEW", m)
		}
		folders[from] = to
	}
	report, err := fleetbackup.Restore(ctx, store, fleetbackup.RestoreOptions{
		Snapshot: p.Snapshot, Host: p.Host, Home: p.Home, Map: folders, Preview: p.Preview,
		Progress: func(s string) { fmt.Fprintln(out, s+"…") },
	})
	if err != nil {
		return err
	}
	printReport(out, report, p.Preview)
	return nil
}

func restoreStore(p *restoreParams) (fleetbackup.Store, error) {
	if p.Git != "" {
		if p.Repository != "" {
			return nil, errors.New("give --git or --repository, not both")
		}
		return fleetbackup.OpenGitForm(p.Git)
	}
	b, err := settings(p.Repository)
	if err != nil {
		return nil, err
	}
	if b.PasswordFile == "" && b.PasswordCommand == "" {
		if err := askPassword(); err != nil {
			return nil, err
		}
	}
	return openStore(b)
}

// askPassword asks for the repository's password when nothing else gives it.
func askPassword() error {
	for _, name := range []string{"RESTIC_PASSWORD", "RESTIC_PASSWORD_FILE", "RESTIC_PASSWORD_COMMAND"} {
		if os.Getenv(name) != "" {
			return nil
		}
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil // Opening the repository says what is missing.
	}
	fmt.Fprint(os.Stderr, "Repository password: ")
	raw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	return os.Setenv("RESTIC_PASSWORD", string(raw))
}

func printReport(out io.Writer, r *fleetbackup.RestoreReport, preview bool) {
	did := "Restored"
	if preview {
		did = "Would restore"
	}
	fmt.Fprintf(out, "\n%s %d agents and %d groups into %s.\n", did, r.Agents, r.Groups, r.Home)
	if r.SetAside != "" {
		fmt.Fprintf(out, "The unused ~/.tclaude that was there is now %s.\n", r.SetAside)
	}
	printList(out, "An earlier restore was interrupted. What it had put in place is now here, and you can\ndelete it if you have not worked in it:", r.Interrupted)
	var changes []string
	for _, c := range r.Changes {
		changes = append(changes, fmt.Sprintf("%-50s %d", c.Where, c.Count))
	}
	title := "The old machine's folders were replaced here:"
	if preview {
		title = "The old machine's folders would be replaced in the database, and in the harnesses'\nsettings and conversation files, which a preview does not unpack:"
	}
	printList(out, title, changes)
	printList(out, "Note:", r.Notes)
	var missing []string
	for _, f := range r.MissingFolders {
		if f.Command != "" {
			missing = append(missing, f.Command)
		} else {
			missing = append(missing, "copy or create "+f.Path)
		}
	}
	printList(out, "These working folders are not on this machine. Bring them back before you resume\ntheir agents; work that was not committed and pushed is not in a backup:", missing)
	printList(out, "These process runs were under way and go on after the release. A run keeps the\nfolders it was started with, so check any that names an old one:", r.OpenRuns)
	if preview {
		return
	}
	printList(out, "These links lead to something that was not backed up:", r.BrokenLinks)
	var moved []string
	for _, root := range r.RestoredAsFolders {
		moved = append(moved, "~/"+root.Dest+" (was "+root.Source+")")
	}
	printList(out, "These were links, or lay outside the home folder. They are now ordinary files:", moved)
	fmt.Fprint(out, "\nThe machine is HELD: no agents, schedules or federation yet.\n\n"+
		"  1. Log in to your harnesses again; logins are not in a backup.\n"+
		"  2. Start tclaude and look around.\n"+
		"  3. When the old machine is gone for good: tclaude backup release-hold\n")
}

func printList(out io.Writer, title string, items []string) {
	const most = 30
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(out, "\n%s\n", title)
	for _, item := range items[:min(most, len(items))] {
		fmt.Fprintf(out, "  %s\n", item)
	}
	if len(items) > most {
		fmt.Fprintf(out, "  and %d more\n", len(items)-most)
	}
}

type releaseHoldParams struct {
	OldMachineIsGone bool `long:"old-machine-is-gone" help:"Confirm without being asked"`
}

func releaseHoldCmd() *cobra.Command {
	return boa.CmdT[releaseHoldParams]{
		Use:   "release-hold",
		Short: "Let a restored machine start its agents, schedules and federation",
		Long: "End the hold a restore leaves behind. Only do this when the machine the backup\n" +
			"came from is gone for good: from then on this one answers for it. A running\n" +
			"agentd restarts and begins its work.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *releaseHoldParams, cmd *cobra.Command, _ []string) {
			command(cmd, func(_ context.Context, out io.Writer) error {
				return releaseHold(out, os.Stdin, term.IsTerminal(int(os.Stdin.Fd())), p)
			})
		},
	}.ToCobra()
}

// heldFrom names the backup a held machine came from, as far as it is known.
func heldFrom() string {
	info, err := restorehold.Load()
	if err != nil || info.Host == "" {
		return ""
	}
	return fmt.Sprintf(" of %s's backup from %s", info.Host, info.BackupTime.Local().Format("2006-01-02 15:04"))
}

func releaseHold(out io.Writer, in io.Reader, terminal bool, p *releaseHoldParams) error {
	if !restorehold.Held() {
		fmt.Fprintln(out, "This machine is not held.")
		return nil
	}
	if !p.OldMachineIsGone {
		if !terminal {
			return errors.New("confirm with --old-machine-is-gone")
		}
		fmt.Fprintf(out, "This machine is held after a restore%s.\nIs the old machine gone for good? Type yes: ", heldFrom())
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if strings.TrimSpace(strings.ToLower(answer)) != "yes" {
			return errors.New("still held")
		}
	}
	if err := restorehold.Release(); err != nil {
		return err
	}
	fmt.Fprintln(out, "Released. A running agentd restarts within seconds and begins its work.")
	return nil
}
