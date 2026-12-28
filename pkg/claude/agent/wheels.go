package agent

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

// `tclaude agent wheels` — wheels of context: named lists of entries a draw
// picks one from. A cron job or trigger draws a reminder from one per
// recipient; an agent keeps wheels of its own as a memory (lessons,
// reminders) and draws from them, or has a cron job draw for it.

var wheelsAskHuman askHumanValue

func wheelsOpts() agentwire.DaemonOpts { return agentwire.DaemonOpts{AskHuman: wheelsAskHuman.d} }

func wheelsCmd() *cobra.Command {
	cmd := boa.CmdT[struct{}]{
		Use:     "wheels",
		Aliases: []string{"wheel"},
		Short:   "Keep wheels of context: lists of reminders or memories to draw from",
		Long: "A wheel of context is a named list of entries (a subject and a text, up to 16 KB, multi-line kept) that a draw " +
			"picks one from. In weighted mode each draw picks by weight (0..100; 0 parks an entry); in bag mode every " +
			"entry comes round once (weight sets how many slips it has) before any repeats, with a bag of its own per " +
			"recipient. --no-repeat never draws the same entry twice in a row.\n\n" +
			"Use your own wheels as a memory: `wheels add lessons`, `wheels entry add lessons --file note.md`, and " +
			"`wheels draw lessons` when you want one back. A wheel you create is yours: you read and change it without a " +
			"grant. A wheel linked to a group (--group) is also its members' (groups.resources.read / .write); every " +
			"other wheel needs wheels.read / wheels.write. The operator can lock a wheel against agent changes; draws " +
			"still work. Cron jobs and triggers can draw from a wheel into their message, per recipient.\n\n" +
			"A <wheel> is its id (whl_…) or its name. A name is looked up among the wheels you can read, your own first.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{
			wheelsLsCmd(), wheelsShowCmd(), wheelsAddCmd(), wheelsEditCmd(), wheelsRmCmd(), wheelsEntryCmd(), wheelsDrawCmd(),
		},
	}.ToCobra()
	cmd.PersistentFlags().Var(&wheelsAskHuman, "ask-human",
		"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny.")
	_ = cmd.RegisterFlagCompletionFunc("ask-human", func(c *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return completeAskHumanDurations(c, args, toComplete), cobra.ShellCompDirectiveNoFileComp
	})
	return cmd
}

// ---- wire shapes ----

type wheelEntryWire struct {
	ID       int64  `json:"id"`
	Position int    `json:"position"`
	Text     string `json:"text"`
	Subject  string `json:"subject"`
	Weight   int    `json:"weight"`
}

type wheelWire struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Owner       *struct {
		Agent string `json:"agent"`
		Title string `json:"title"`
	} `json:"owner"`
	Group *struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"group"`
	Mode     string           `json:"mode"`
	NoRepeat bool             `json:"no_repeat"`
	Enabled  bool             `json:"enabled"`
	Revision int64            `json:"revision"`
	Locked   bool             `json:"locked"`
	Entries  []wheelEntryWire `json:"entries"`
	UsedBy   []struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"used_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (w *wheelWire) ownerLabel() string {
	if w.Owner == nil {
		return "operator"
	}
	if w.Owner.Title != "" {
		return w.Owner.Title
	}
	return w.Owner.Agent
}

func (w *wheelWire) groupLabel() string {
	if w.Group == nil {
		return "-"
	}
	return w.Group.Name
}

func wheelPath(id string, tail ...string) string {
	p := "/v1/wheels/" + url.PathEscape(id)
	for _, t := range tail {
		p += "/" + t
	}
	return p
}

func wheelsErr(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "Error: %v\n", err)
	return MapDaemonErrorToRC(err)
}

func listWheels(query string) ([]wheelWire, error) {
	var resp struct {
		Wheels []wheelWire `json:"wheels"`
	}
	path := "/v1/wheels"
	if query != "" {
		path += "?" + query
	}
	err := agentwire.DaemonRequest(http.MethodGet, path, nil, &resp, wheelsOpts())
	return resp.Wheels, err
}

// resolveWheel turns a <wheel> argument into a wheel: an id is fetched; a
// name is looked up among the readable wheels, the caller's own first.
func resolveWheel(ref string) (*wheelWire, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, errors.New("name a wheel (its id or name)")
	}
	if strings.HasPrefix(ref, "whl_") {
		var w wheelWire
		if err := agentwire.DaemonRequest(http.MethodGet, wheelPath(ref), nil, &w, wheelsOpts()); err != nil {
			return nil, err
		}
		return &w, nil
	}
	mine, err := listWheels("owner=me")
	if err == nil {
		for i := range mine {
			if mine[i].Name == ref {
				return &mine[i], nil
			}
		}
	}
	all, err := listWheels("")
	if err != nil {
		return nil, err
	}
	var hits []wheelWire
	for _, w := range all {
		if w.Name == ref {
			hits = append(hits, w)
		}
	}
	switch len(hits) {
	case 0:
		return nil, fmt.Errorf("no wheel %q among the wheels you can read (`tclaude agent wheels ls`)", ref)
	case 1:
		return &hits[0], nil
	}
	ids := make([]string, len(hits))
	for i, w := range hits {
		ids[i] = w.ID + " (" + w.ownerLabel() + ")"
	}
	return nil, fmt.Errorf("%d wheels are named %q; name one by id: %s", len(hits), ref, strings.Join(ids, ", "))
}

// readTextInput resolves the one text source of an entry: positional text,
// --file (or --file - for stdin), or --stdin.
func readTextInput(text, file string, stdin bool, in io.Reader) (string, bool, error) {
	n := 0
	for _, set := range []bool{text != "", file != "", stdin} {
		if set {
			n++
		}
	}
	if n > 1 {
		return "", false, errors.New("pass only one of the text, --file or --stdin")
	}
	switch {
	case stdin || file == "-":
		data, err := io.ReadAll(in)
		return string(data), true, err
	case file != "":
		data, err := os.ReadFile(file)
		return string(data), true, err
	}
	return text, text != "", nil
}

// splitEntries splits a file of entries on lines that are exactly "---".
// An entry may start with a "Subject: …" line.
func splitEntries(text string) []map[string]any {
	var out []map[string]any
	var cur []string
	flush := func() {
		body := strings.Trim(strings.Join(cur, "\n"), "\n")
		cur = nil
		if strings.TrimSpace(body) == "" {
			return
		}
		e := map[string]any{}
		if first, rest, ok := strings.Cut(body, "\n"); ok || strings.HasPrefix(body, "Subject:") {
			if s, found := strings.CutPrefix(first, "Subject:"); found {
				e["subject"] = strings.TrimSpace(s)
				body = strings.Trim(rest, "\n")
			}
		}
		if strings.TrimSpace(body) == "" {
			return
		}
		e["text"] = body
		out = append(out, e)
	}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if line == "---" {
			flush()
			continue
		}
		cur = append(cur, line)
	}
	flush()
	return out
}

func wheelOnOff(v, flag string) (*bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "":
		return nil, nil
	case "on", "true", "yes", "1":
		t := true
		return &t, nil
	case "off", "false", "no", "0":
		f := false
		return &f, nil
	}
	return nil, fmt.Errorf("--%s takes on or off", flag)
}

func snippet(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// ---- ls ----

type wheelsLsParams struct {
	Group string `long:"group" optional:"true" help:"Only the wheels linked to this group"`
	Mine  bool   `long:"mine" help:"Only your own wheels"`
	JSON  bool   `long:"json" help:"Output JSON"`
}

func wheelsLsCmd() *cobra.Command {
	return boa.CmdT[wheelsLsParams]{
		Use:         "ls",
		Short:       "List the wheels you can read",
		Args:        cobra.NoArgs,
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *wheelsLsParams, _ *cobra.Command, _ []string) {
			os.Exit(runWheelsLs(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runWheelsLs(p *wheelsLsParams, stdout, stderr io.Writer) int {
	q := url.Values{}
	if p.Group != "" {
		q.Set("group", p.Group)
	}
	if p.Mine {
		q.Set("owner", "me")
	}
	wheels, err := listWheels(q.Encode())
	if err != nil {
		return wheelsErr(stderr, err)
	}
	if p.JSON {
		return writeDrawingBoardJSON(stdout, map[string]any{"wheels": wheels})
	}
	if len(wheels) == 0 {
		fmt.Fprintln(stdout, "No wheels.")
		return rcOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tOWNER\tGROUP\tMODE\tENTRIES\tSTATE\tUSED BY")
	for _, w := range wheels {
		var state []string
		if !w.Enabled {
			state = append(state, "disabled")
		}
		if w.Locked {
			state = append(state, "locked")
		}
		if w.NoRepeat {
			state = append(state, "no-repeat")
		}
		if len(state) == 0 {
			state = []string{"-"}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\t%d\n", w.ID, w.Name, w.ownerLabel(), w.groupLabel(), w.Mode,
			len(w.Entries), strings.Join(state, ","), len(w.UsedBy))
	}
	_ = tw.Flush()
	return rcOK
}

// ---- show ----

type wheelsShowParams struct {
	Draws int  `long:"draws" help:"Also show this many of the latest draws" default:"0"`
	JSON  bool `long:"json" help:"Output JSON"`
}

func wheelsShowCmd() *cobra.Command {
	return boa.CmdT[wheelsShowParams]{
		Use:         "show <wheel>",
		Short:       "Show a wheel and its entries",
		Args:        cobra.ExactArgs(1),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *wheelsShowParams, _ *cobra.Command, args []string) {
			os.Exit(runWheelsShow(p, args[0], cliStdout, cliStderr))
		},
	}.ToCobra()
}

type wheelDrawWire struct {
	ID           int64     `json:"id"`
	EntryID      int64     `json:"entry_id"`
	EntryText    string    `json:"entry_text"`
	EntrySubject string    `json:"entry_subject"`
	Recipient    string    `json:"recipient"`
	Source       string    `json:"source"`
	SourceID     string    `json:"source_id"`
	DrawnAt      time.Time `json:"drawn_at"`
}

func runWheelsShow(p *wheelsShowParams, ref string, stdout, stderr io.Writer) int {
	w, err := resolveWheel(ref)
	if err != nil {
		return wheelsErr(stderr, err)
	}
	var draws struct {
		Draws []wheelDrawWire `json:"draws"`
	}
	if p.Draws > 0 {
		if err := agentwire.DaemonRequest(http.MethodGet, wheelPath(w.ID, "draws")+"?limit="+strconv.Itoa(p.Draws), nil, &draws, wheelsOpts()); err != nil {
			return wheelsErr(stderr, err)
		}
	}
	if p.JSON {
		if p.Draws > 0 {
			return writeDrawingBoardJSON(stdout, map[string]any{"wheel": w, "draws": draws.Draws})
		}
		return writeDrawingBoardJSON(stdout, w)
	}
	fmt.Fprintf(stdout, "%s  %s  (owner %s, group %s, %s", w.ID, w.Name, w.ownerLabel(), w.groupLabel(), w.Mode)
	if w.NoRepeat {
		fmt.Fprint(stdout, ", no-repeat")
	}
	if !w.Enabled {
		fmt.Fprint(stdout, ", disabled")
	}
	if w.Locked {
		fmt.Fprint(stdout, ", locked")
	}
	fmt.Fprintf(stdout, ", revision %d)\n", w.Revision)
	if w.Description != "" {
		fmt.Fprintln(stdout, w.Description)
	}
	for _, u := range w.UsedBy {
		fmt.Fprintf(stdout, "used by %s %s %s\n", u.Kind, u.ID, u.Name)
	}
	if len(w.Entries) == 0 {
		fmt.Fprintln(stdout, "No entries.")
	}
	for _, e := range w.Entries {
		head := fmt.Sprintf("#%d  weight %d", e.ID, e.Weight)
		if e.Weight == 0 {
			head += " (parked)"
		}
		if e.Subject != "" {
			head += "  " + e.Subject
		}
		fmt.Fprintf(stdout, "\n%s\n", head)
		for _, line := range strings.Split(e.Text, "\n") {
			fmt.Fprintf(stdout, "    %s\n", line)
		}
	}
	if len(draws.Draws) > 0 {
		fmt.Fprintln(stdout, "\nLatest draws:")
		for _, d := range draws.Draws {
			label := d.EntrySubject
			if label == "" {
				label = snippet(d.EntryText, 60)
			}
			fmt.Fprintf(stdout, "  %s  #%d  %s  %s  %s\n", d.DrawnAt.Local().Format("2006-01-02 15:04"), d.EntryID, d.Source, d.Recipient, label)
		}
	}
	return rcOK
}

// ---- add ----

type wheelsAddParams struct {
	Description string   `long:"description" optional:"true" help:"What the wheel is for"`
	Mode        string   `long:"mode" optional:"true" help:"weighted (default) or bag"`
	NoRepeat    bool     `long:"no-repeat" help:"Never draw the same entry twice in a row"`
	Group       string   `long:"group" optional:"true" help:"Link the wheel to a group you are in: its members read and change it"`
	Shared      bool     `long:"shared" help:"Do not own the wheel yourself (needs wheels.write, or groups.resources.write in --group)"`
	Entry       []string `long:"entry" optional:"true" help:"An entry's text (repeatable)"`
	File        string   `long:"file" short:"f" optional:"true" help:"Read entries from this file ('-' for stdin): entries are separated by lines of exactly '---', and may start with a 'Subject: …' line"`
	Stdin       bool     `long:"stdin" help:"Read entries from stdin, as --file does"`
	JSON        bool     `long:"json" help:"Output JSON"`
}

func wheelsAddCmd() *cobra.Command {
	return boa.CmdT[wheelsAddParams]{
		Use:         "add <name>",
		Short:       "Create a wheel (yours, unless --shared)",
		Args:        cobra.ExactArgs(1),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *wheelsAddParams, _ *cobra.Command, args []string) {
			os.Exit(runWheelsAdd(p, args[0], os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runWheelsAdd(p *wheelsAddParams, name string, stdin io.Reader, stdout, stderr io.Writer) int {
	var entries []map[string]any
	for _, e := range p.Entry {
		entries = append(entries, map[string]any{"text": e})
	}
	text, ok, err := readTextInput("", p.File, p.Stdin, stdin)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if ok {
		entries = append(entries, splitEntries(text)...)
	}
	body := map[string]any{"name": name, "description": p.Description, "mode": p.Mode, "no_repeat": p.NoRepeat, "group": p.Group}
	if p.Shared {
		body["owned"] = false
	}
	if len(entries) > 0 {
		body["entries"] = entries
	}
	var w wheelWire
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/wheels", body, &w, wheelsOpts()); err != nil {
		return wheelsErr(stderr, err)
	}
	if p.JSON {
		return writeDrawingBoardJSON(stdout, w)
	}
	fmt.Fprintf(stdout, "Created wheel %s %q (owner %s, %d entries).\n", w.ID, w.Name, w.ownerLabel(), len(w.Entries))
	return rcOK
}

// ---- edit ----

type wheelsEditParams struct {
	Name        string   `long:"name" optional:"true" help:"Rename the wheel"`
	Description string   `long:"description" optional:"true" help:"New description"`
	Mode        string   `long:"mode" optional:"true" help:"weighted or bag (resets every bag)"`
	NoRepeat    string   `long:"no-repeat" optional:"true" help:"on or off"`
	Enabled     string   `long:"enabled" optional:"true" help:"on or off: a disabled wheel is not drawn from"`
	Group       string   `long:"group" optional:"true" help:"Link the wheel to this group"`
	NoGroup     bool     `long:"no-group" help:"Unlink the wheel from its group"`
	Weight      []string `long:"weight" optional:"true" help:"Set an entry's weight, as <entry id>=<0..100> (repeatable; 0 parks it)"`
}

func wheelsEditCmd() *cobra.Command {
	return boa.CmdT[wheelsEditParams]{
		Use:         "edit <wheel>",
		Short:       "Change a wheel's settings or entry weights",
		Args:        cobra.ExactArgs(1),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *wheelsEditParams, _ *cobra.Command, args []string) {
			os.Exit(runWheelsEdit(p, args[0], cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runWheelsEdit(p *wheelsEditParams, ref string, stdout, stderr io.Writer) int {
	w, err := resolveWheel(ref)
	if err != nil {
		return wheelsErr(stderr, err)
	}
	body := map[string]any{"revision": w.Revision}
	if p.Name != "" {
		body["name"] = p.Name
	}
	if p.Description != "" {
		body["description"] = p.Description
	}
	if p.Mode != "" {
		body["mode"] = p.Mode
	}
	for flag, v := range map[string]string{"no-repeat": p.NoRepeat, "enabled": p.Enabled} {
		b, err := wheelOnOff(v, flag)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return rcInvalidArg
		}
		if b != nil {
			body[strings.ReplaceAll(flag, "-", "_")] = *b
		}
	}
	if p.Group != "" && p.NoGroup {
		fmt.Fprintln(stderr, "Error: pass --group or --no-group, not both")
		return rcInvalidArg
	}
	if p.Group != "" {
		body["group"] = p.Group
	}
	if p.NoGroup {
		body["group"] = ""
	}
	if len(p.Weight) > 0 {
		weights := map[int64]int{}
		for _, kv := range p.Weight {
			k, v, ok := strings.Cut(kv, "=")
			id, err1 := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(k), "#"), 10, 64)
			n, err2 := strconv.Atoi(strings.TrimSpace(v))
			if !ok || err1 != nil || err2 != nil {
				fmt.Fprintf(stderr, "Error: --weight takes <entry id>=<0..100>, not %q\n", kv)
				return rcInvalidArg
			}
			weights[id] = n
		}
		entries := make([]map[string]any, 0, len(w.Entries))
		for _, e := range w.Entries {
			weight := e.Weight
			if n, ok := weights[e.ID]; ok {
				weight = n
				delete(weights, e.ID)
			}
			entries = append(entries, map[string]any{"id": e.ID, "text": e.Text, "subject": e.Subject, "weight": weight})
		}
		for id := range weights {
			fmt.Fprintf(stderr, "Error: wheel %s has no entry #%d\n", w.ID, id)
			return rcInvalidArg
		}
		body["entries"] = entries
	}
	if len(body) == 1 {
		fmt.Fprintln(stderr, "Error: nothing to change")
		return rcInvalidArg
	}
	var out wheelWire
	if err := agentwire.DaemonRequest(http.MethodPatch, wheelPath(w.ID), body, &out, wheelsOpts()); err != nil {
		return wheelsErr(stderr, err)
	}
	fmt.Fprintf(stdout, "Wheel %s %q is at revision %d.\n", out.ID, out.Name, out.Revision)
	return rcOK
}

// ---- rm ----

func wheelsRmCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "rm <wheel>",
		Short:       "Delete a wheel (refused while a cron job or trigger draws from it)",
		Args:        cobra.ExactArgs(1),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(_ *struct{}, _ *cobra.Command, args []string) {
			os.Exit(runWheelsRm(args[0], cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runWheelsRm(ref string, stdout, stderr io.Writer) int {
	w, err := resolveWheel(ref)
	if err != nil {
		return wheelsErr(stderr, err)
	}
	if err := agentwire.DaemonRequest(http.MethodDelete, wheelPath(w.ID)+"?revision="+strconv.FormatInt(w.Revision, 10), nil, nil, wheelsOpts()); err != nil {
		return wheelsErr(stderr, err)
	}
	fmt.Fprintf(stdout, "Deleted wheel %s %q.\n", w.ID, w.Name)
	return rcOK
}

// ---- entry add / rm ----

func wheelsEntryCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "entry",
		Short:       "Add or remove a wheel's entries",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds:     []*cobra.Command{wheelsEntryAddCmd(), wheelsEntryRmCmd()},
	}.ToCobra()
}

type wheelsEntryAddParams struct {
	Wheel   string `pos:"true" help:"The wheel (id or name)"`
	Text    string `pos:"true" optional:"true" help:"The entry's text (or use --file / --stdin)"`
	Subject string `long:"subject" short:"s" optional:"true" help:"A short subject (what lists and logs show)"`
	Weight  int    `long:"weight" short:"w" help:"Weight 0..100 (0 parks it)" default:"50"`
	File    string `long:"file" short:"f" optional:"true" help:"Read the text from this file ('-' reads stdin); kept as is, multi-line included"`
	Stdin   bool   `long:"stdin" help:"Read the text from stdin"`
}

func wheelsEntryAddCmd() *cobra.Command {
	return boa.CmdT[wheelsEntryAddParams]{
		Use:   "add",
		Short: "Add an entry (it joins every recipient's current bag)",
		Long: "Adds one entry. Its text (up to 16 KB) comes from the argument, --file or --stdin, and is kept as " +
			"written. Adding does not reset the bags: the new entry is shuffled into each recipient's current round.",
		Args:        cobra.RangeArgs(1, 2),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *wheelsEntryAddParams, _ *cobra.Command, _ []string) {
			os.Exit(runWheelsEntryAdd(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runWheelsEntryAdd(p *wheelsEntryAddParams, stdin io.Reader, stdout, stderr io.Writer) int {
	text, ok, err := readTextInput(p.Text, p.File, p.Stdin, stdin)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if !ok || strings.TrimSpace(text) == "" {
		fmt.Fprintln(stderr, "Error: provide the entry text, --file or --stdin")
		return rcInvalidArg
	}
	w, err := resolveWheel(p.Wheel)
	if err != nil {
		return wheelsErr(stderr, err)
	}
	var resp struct {
		EntryID int64 `json:"entry_id"`
	}
	body := map[string]any{"text": text, "subject": p.Subject, "weight": p.Weight}
	if err := agentwire.DaemonRequest(http.MethodPost, wheelPath(w.ID, "entries"), body, &resp, wheelsOpts()); err != nil {
		return wheelsErr(stderr, err)
	}
	fmt.Fprintf(stdout, "Added entry #%d to wheel %s %q.\n", resp.EntryID, w.ID, w.Name)
	return rcOK
}

func wheelsEntryRmCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "rm <wheel> <entry id>",
		Short:       "Remove an entry (resets every bag)",
		Args:        cobra.ExactArgs(2),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(_ *struct{}, _ *cobra.Command, args []string) {
			os.Exit(runWheelsEntryRm(args[0], args[1], cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runWheelsEntryRm(ref, entry string, stdout, stderr io.Writer) int {
	entry = strings.TrimPrefix(strings.TrimSpace(entry), "#")
	if _, err := strconv.ParseInt(entry, 10, 64); err != nil {
		fmt.Fprintln(stderr, "Error: the entry is its id (see `wheels show`)")
		return rcInvalidArg
	}
	w, err := resolveWheel(ref)
	if err != nil {
		return wheelsErr(stderr, err)
	}
	if err := agentwire.DaemonRequest(http.MethodDelete, wheelPath(w.ID, "entries", entry), nil, nil, wheelsOpts()); err != nil {
		return wheelsErr(stderr, err)
	}
	fmt.Fprintf(stdout, "Removed entry #%s from wheel %s %q.\n", entry, w.ID, w.Name)
	return rcOK
}

// ---- draw ----

type wheelsDrawParams struct {
	N      int    `long:"count" short:"n" help:"How many to draw (1..100)" default:"1"`
	DryRun bool   `long:"dry-run" help:"Show what would be drawn, without moving the bag on or logging"`
	For    string `long:"for" optional:"true" help:"Draw for this agent (its own bag; needs write on the wheel)"`
	JSON   bool   `long:"json" help:"Output JSON"`
}

func wheelsDrawCmd() *cobra.Command {
	return boa.CmdT[wheelsDrawParams]{
		Use:         "draw <wheel>",
		Short:       "Draw entries from a wheel (for yourself by default)",
		Args:        cobra.ExactArgs(1),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *wheelsDrawParams, _ *cobra.Command, args []string) {
			os.Exit(runWheelsDraw(p, args[0], cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runWheelsDraw(p *wheelsDrawParams, ref string, stdout, stderr io.Writer) int {
	w, err := resolveWheel(ref)
	if err != nil {
		return wheelsErr(stderr, err)
	}
	var resp struct {
		Draws []struct {
			wheelEntryWire
			Entry *wheelEntryWire `json:"entry"`
		} `json:"draws"`
	}
	body := map[string]any{"n": p.N, "dry_run": p.DryRun, "recipient": p.For}
	if err := agentwire.DaemonRequest(http.MethodPost, wheelPath(w.ID, "draw"), body, &resp, wheelsOpts()); err != nil {
		return wheelsErr(stderr, err)
	}
	var entries []wheelEntryWire
	for _, d := range resp.Draws {
		if d.Entry != nil {
			entries = append(entries, *d.Entry)
		} else {
			entries = append(entries, d.wheelEntryWire)
		}
	}
	if p.JSON {
		return writeDrawingBoardJSON(stdout, map[string]any{"wheel": w.ID, "dry_run": p.DryRun, "entries": entries})
	}
	for i, e := range entries {
		if i > 0 {
			fmt.Fprintln(stdout, "---")
		}
		if e.Subject != "" {
			fmt.Fprintf(stdout, "Subject: %s\n", e.Subject)
		}
		fmt.Fprintln(stdout, strings.TrimRight(e.Text, "\n"))
	}
	if p.DryRun {
		fmt.Fprintln(stderr, "(dry run: nothing was drawn)")
	}
	return rcOK
}
