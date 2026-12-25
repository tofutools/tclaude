package agent

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/common"
)

// `tclaude agent notify-human` — send the human a notification that
// lands in the dashboard Messages tab. Permission-gated on human.notify
// (group owners always pass); the human reads it on the dashboard
// instead of scrolling the PO's busy terminal.

type notifyHumanParams struct {
	Body     string   `pos:"true" optional:"true" help:"Notification text (or use --file; optional when --subject accompanies --attach)."`
	Subject  string   `long:"subject" short:"s" optional:"true" help:"One-line subject. Optional, except when sending --attach with no body."`
	File     string   `long:"file" short:"f" optional:"true" help:"Read the body from this file ('-' reads stdin). Sidesteps shell quoting — best for long, multi-line, or backtick-containing bodies."`
	Attach   []string `long:"attach" collection:"array" short:"a" optional:"true" help:"Publish a file or directory for the human to download. Repeat for several paths; a few files arrive as separate downloads, a large set or a directory as one zip."`
	Name     string   `long:"name" optional:"true" help:"Download filename override. Implies --zip when several paths are attached."`
	Zip      bool     `long:"zip" optional:"true" help:"Always package the attached paths as one zip."`
	Separate bool     `long:"separate" optional:"true" help:"Always publish the attached files separately (fails on a directory or more than 20 files)."`
	AskHuman string   `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`

	Option    []string `long:"option" collection:"array" short:"o" optional:"true" help:"Put a decision to the human: one choice per flag, 2 to 6 of them. They answer with a button and the pick comes back to you as mail."`
	Recommend int      `long:"recommend" optional:"true" help:"The --option you recommend, counting from 1."`
	// OptionImage pairs an option with the picture it stands for, so the form
	// shows each option on its own image.
	OptionImage []string `long:"option-image" collection:"array" optional:"true" help:"Pair an --option with its image: N=FILE, N counting from 1 (repeat per option). FILE is attached if it is not already an --attach path; the form then shows that option as a picture card."`

	Action string `long:"action" optional:"true" help:"Put a button on the message from a fixed list: terminal (your own directory), drawing_board:<id>, pr:<url> (a GitHub PR you presented), tab:<name>. Nothing happens until the human clicks it."`
}

func notifyHumanCmd() *cobra.Command {
	return boa.CmdT[notifyHumanParams]{
		Use:   "notify-human",
		Short: "Send the human a notification (shown in the dashboard Messages tab)",
		Long: "Sends a message to the human — it lands in the agentd dashboard's Messages tab, letting a coordinating agent reach the human off the busy terminal.\n\n" +
			"Sending is gated: it passes for the human, for holders of the `human.notify` permission (which the human grants to a trusted coordinating agent such as the PO), and for any group owner (owning a group is a trusted coordinating role, so an owner may send slug or not). Agents with none of these are refused.\n\n" +
			"Give the body inline or with --file (--file - reads stdin). Add --attach to publish a file or directory through agentd; the human gets a download button on the message. Repeat --attach for several files: up to 20 arrive as separate downloads (so an image stays viewable), while a directory or a larger set is packaged as one zip. --zip / --separate force either shape.\n\n" +
			"For a file too big to attach, name it in the body by its absolute path, or as [label](file:///absolute/path). If you can read the file, and tclaude finds the same file at that path, the human gets a download link; the file is served from where it lies, so leave it there and do not change it afterwards. Otherwise the path stays plain text.\n\n" +
			"The body may be omitted when the message is the attachment: --subject plus at least one --attach is a complete notification on its own. Either alone is not — a subject with nothing published, or a file with nothing naming it, is refused.\n\n" +
			"Repeat --option to put a decision to the human instead of only informing them: the message shows the choices as buttons (in the companion window and in Messages), with --recommend marking the one you suggest. Their pick comes back to your inbox as a message starting \"Decision: <option>\", even if you are offline by then. Use it for taste and direction calls — which design, which trade-off — and attach a rendered mock with --attach when the choice is visual. Do not wait idle for the answer when there is other work.\n\n" +
			"When each option stands for a picture (one design per option), pair them with --option-image N=FILE: the form shows those options as picture cards, each on its own image, and keeps other attachments in the gallery above. FILE is attached if no --attach names it; the attachments are then published as separate files, so --zip does not combine with it.\n\n" +
			"Add --action to put one button on the message, chosen from a fixed list, never a free URL or command: terminal opens a shell in your own tracked directory, drawing_board:<id> opens a drawing board, pr:<url> opens a GitHub PR you presented with present-pr, and tab:<name> goes to a dashboard tab (groups, terminals, automations, processes, plugins, access, messages, usage, diagnostics, config). The daemon resolves the target and writes the button's text, including the directory and that the shell runs outside your sandbox. Nothing happens until the human clicks, and you get no output back. A message is a decision or an action, not both.\n\n" +
			"When a decision you asked no longer matters, withdraw it with `notify-human dismiss <id>` (or --all for every open one of yours); the human can dismiss it from the dashboard too, and you then get an inbox message saying so. (A body that is only the word dismiss runs that subcommand; to send it as text, use --file, e.g. `echo dismiss | tclaude agent notify-human --file -`.)",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds:     []*cobra.Command{notifyHumanDismissCmd()},
		InitFuncCtx: func(ctx *boa.HookContext, p *notifyHumanParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *notifyHumanParams, _ *cobra.Command, _ []string) {
			os.Exit(runNotifyHuman(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runNotifyHuman(p *notifyHumanParams, stdin io.Reader, stdout, stderr io.Writer) int {
	body, rc := resolveBodyInput(p.Body, p.File, "the body argument", stdin, stderr)
	if rc != rcOK {
		return rc
	}
	if !notifyHumanHasContent(body, p) {
		fmt.Fprintln(stderr,
			"Error: a notification body is required — pass it inline or via --file"+
				" (or send --subject with --attach and no body)")
		return rcInvalidArg
	}
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}

	if n := len(p.Option); n == 1 || n > 6 {
		fmt.Fprintf(stderr, "Error: a decision takes 2 to 6 --option flags, got %d\n", n)
		return rcInvalidArg
	}
	if p.Recommend != 0 && (p.Recommend < 1 || p.Recommend > len(p.Option)) {
		fmt.Fprintf(stderr, "Error: --recommend must name one of the %d --option choices (1-%d)\n", len(p.Option), len(p.Option))
		return rcInvalidArg
	}
	optionImages, rc := resolveOptionImages(p, stderr)
	if rc != rcOK {
		return rc
	}
	payload := map[string]any{"body": body}
	if s := strings.TrimSpace(p.Subject); s != "" {
		payload["subject"] = s
	}
	if action := strings.TrimSpace(p.Action); action != "" {
		payload["action"] = action
	}
	if len(p.Option) > 0 {
		payload["options"] = p.Option
		if p.Recommend > 0 {
			payload["recommended"] = p.Recommend
		}
		if optionImages != nil {
			payload["option_attachments"] = optionImages
		}
	}
	var resp struct {
		ID        int64                 `json:"id"`
		FileLinks *notifyHumanFileOffer `json:"file_links"`
	}
	if len(p.Attach) == 0 {
		if strings.TrimSpace(p.Name) != "" {
			fmt.Fprintln(stderr, "Error: --name requires at least one --attach path")
			return rcInvalidArg
		}
		if err := DaemonRequest(http.MethodPost, "/v1/notify-human", payload, &resp, DaemonOpts{AskHuman: ask}); err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return MapDaemonErrorToRC(err)
		}
		if len(p.Option) > 0 {
			fmt.Fprintf(stdout, "Put the decision to the human (message #%d); their pick will arrive in your inbox.\n", resp.ID)
			offerNotifyHumanFiles(resp.ID, resp.FileLinks, stdout, stderr)
			return rcOK
		}
		fmt.Fprintf(stdout, "Notified the human (message #%d) — it will show in the dashboard Messages tab.\n", resp.ID)
		offerNotifyHumanFiles(resp.ID, resp.FileLinks, stdout, stderr)
		return rcOK
	}
	mode, modeRC := resolveNotifyHumanAttachMode(p, stderr)
	if modeRC != rcOK {
		return modeRC
	}
	if optionImages != nil {
		// A picture is paired by its place among the uploaded files, so each
		// must arrive as its own attachment.
		if mode == notifyAttachZip {
			fmt.Fprintln(stderr, "Error: --option-image needs the attachments published separately, so it does not combine with --zip or a --name for several files")
			return rcInvalidArg
		}
		mode = notifyAttachSeparate
	}
	data, name, contentType, summary, buildRC := buildNotifyHumanPayload(p, mode, stderr)
	if buildRC != rcOK {
		return buildRC
	}
	if len(data) > maxExportArtifactBytes {
		fmt.Fprintf(stderr, "Error: attachment is %s, over the %d MiB limit\n",
			humanBytes(len(data)), maxExportArtifactBytes>>20)
		return rcInvalidArg
	}
	payload["name"] = name
	metadata, err := json.Marshal(payload)
	if err != nil {
		fmt.Fprintf(stderr, "Error: encode attachment metadata: %v\n", err)
		return rcIOFailure
	}
	headers := make(http.Header)
	headers.Set("X-Tclaude-Notify-Metadata", base64.RawURLEncoding.EncodeToString(metadata))
	if err := DaemonPostRawWithOptions("/v1/notify-human/attachment", contentType, data, headers, &resp, DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Notified the human (message #%d) with %s ready to download.\n", resp.ID, summary)
	offerNotifyHumanFiles(resp.ID, resp.FileLinks, stdout, stderr)
	return rcOK
}

// notifyHumanHasContent reports whether the notification says anything at all.
// A body is normally what makes it readable — but when the message IS the
// attachment, a subject already names what arrived and the file itself is the
// content, so demanding prose on top of it only invites filler. A subject alone
// is still not enough: with nothing published, the message would be a headline
// over an empty page.
func notifyHumanHasContent(body string, p *notifyHumanParams) bool {
	if strings.TrimSpace(body) != "" {
		return true
	}
	return strings.TrimSpace(p.Subject) != "" && len(p.Attach) > 0
}

// notifyHumanAutoZipFileCount is where automatic packaging kicks in. Below it,
// the human gets each file as its own download — which is what makes an
// attached image viewable in the dashboard instead of buried in an archive.
// Above it a message would turn into a file listing, so one zip is kinder. It
// also matches the daemon's per-message file cap
// (maxNotifyHumanAttachmentsPerMessage).
const notifyHumanAutoZipFileCount = 20

// maxSeparateAttachmentBytes bounds the assembled multipart body. Separate
// attachments are uncompressed, so this is the same total budget the zip path
// enforces — reached sooner. A var only so tests can exercise the boundary
// without writing 256 MiB.
var maxSeparateAttachmentBytes = maxExportArtifactBytes

type notifyAttachMode int

const (
	notifyAttachAuto notifyAttachMode = iota
	notifyAttachZip
	notifyAttachSeparate
)

func resolveNotifyHumanAttachMode(p *notifyHumanParams, stderr io.Writer) (notifyAttachMode, int) {
	switch {
	case p.Zip && p.Separate:
		fmt.Fprintln(stderr, "Error: --zip and --separate are mutually exclusive")
		return notifyAttachAuto, rcInvalidArg
	case p.Zip:
		return notifyAttachZip, rcOK
	case p.Separate:
		if strings.TrimSpace(p.Name) != "" {
			fmt.Fprintln(stderr, "Error: --name renames a single download, so it cannot be combined with --separate")
			return notifyAttachAuto, rcInvalidArg
		}
		return notifyAttachSeparate, rcOK
	// Naming the download only makes sense for one artifact, so it selects
	// packaging rather than being rejected against the auto default.
	case strings.TrimSpace(p.Name) != "" && len(p.Attach) > 1:
		return notifyAttachZip, rcOK
	}
	return notifyAttachAuto, rcOK
}

// buildNotifyHumanPayload produces the upload body: either one artifact (raw
// body, the historical shape) or a multipart body carrying each file
// separately. summary describes what was published for the CLI's confirmation.
func buildNotifyHumanPayload(p *notifyHumanParams, mode notifyAttachMode, stderr io.Writer) (
	data []byte, name, contentType, summary string, rc int,
) {
	files, fileCount, hasDir, rc := expandAttachPaths(p.Attach, stderr)
	if rc != rcOK {
		return nil, "", "", "", rc
	}
	separate := mode == notifyAttachSeparate ||
		(mode == notifyAttachAuto && !hasDir && len(files) > 1 && fileCount <= notifyHumanAutoZipFileCount)
	if separate {
		if hasDir {
			fmt.Fprintln(stderr, "Error: --separate cannot publish a directory — attach its files, or use --zip")
			return nil, "", "", "", rcInvalidArg
		}
		if len(files) > notifyHumanAutoZipFileCount {
			fmt.Fprintf(stderr, "Error: %d files is over the %d-file limit for separate attachments — use --zip\n",
				len(files), notifyHumanAutoZipFileCount)
			return nil, "", "", "", rcInvalidArg
		}
		data, contentType, tooLarge, rc := buildMultipartAttachments(nil, files, stderr)
		switch {
		case rc != rcOK:
			return nil, "", "", "", rc
		// Separate attachments are sent uncompressed, so a file set that fits
		// the limit as an archive can overflow it here. In auto mode that is
		// exactly when packaging is the better answer, so fall back to it
		// rather than refusing an upload that used to work.
		case tooLarge && mode == notifyAttachAuto:
			break
		case tooLarge:
			fmt.Fprintf(stderr,
				"Error: the attached files exceed the %d MiB limit when published separately — use --zip\n",
				maxExportArtifactBytes>>20)
			return nil, "", "", "", rcInvalidArg
		default:
			return data, "", contentType, fmt.Sprintf("%d files (%s)", len(files), humanBytes(len(data))), rcOK
		}
	}
	data, name, contentType, rc = buildExportArtifact(p.Attach, p.Name, mode == notifyAttachZip, stderr)
	if rc != rcOK {
		return nil, "", "", "", rc
	}
	return data, name, contentType, fmt.Sprintf("%s (%s)", name, humanBytes(len(data))), rcOK
}

// expandAttachPaths validates the attached paths and returns the individually
// attachable regular files among them, the total file count including directory
// contents (what the auto mode weighs), and whether any path was a directory.
// A directory is never expanded into separate attachments — it is zipped so its
// layout survives — so its files are counted, not listed.
func expandAttachPaths(paths []string, stderr io.Writer) (files []string, fileCount int, hasDir bool, rc int) {
	for _, p := range paths {
		info, err := os.Lstat(p)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return nil, 0, false, rcInvalidArg
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			fmt.Fprintf(stderr, "Error: %q is a symlink — attach its resolved file or directory explicitly\n", p)
			return nil, 0, false, rcInvalidArg
		case info.IsDir():
			hasDir = true
			n, err := countFilesUnder(p)
			if err != nil {
				fmt.Fprintf(stderr, "Error: reading %q: %v\n", p, err)
				return nil, 0, false, rcIOFailure
			}
			fileCount += n
		case info.Mode().IsRegular():
			files = append(files, p)
			fileCount++
		default:
			fmt.Fprintf(stderr, "Error: %q is not a regular file or directory\n", p)
			return nil, 0, false, rcInvalidArg
		}
	}
	return files, fileCount, hasDir, rcOK
}

func countFilesUnder(root string) (int, error) {
	n := 0
	err := filepath.WalkDir(root, func(_ string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			n++
		}
		return nil
	})
	return n, err
}

// buildMultipartAttachments packages each file as its own part, so the
// dashboard shows (and can preview) them individually. Base names collide
// across directories, so duplicates are disambiguated the same way zip entries
// are. The body accumulates into a capped buffer — the same total budget the
// zip path enforces — and reports tooLarge instead of growing without bound.
// post, unless nil, goes in front of them as the field of that name.
func buildMultipartAttachments(post []byte, files []string, stderr io.Writer) (
	data []byte, contentType string, tooLarge bool, rc int,
) {
	buf := &cappedArtifactBuffer{limit: maxSeparateAttachmentBytes}
	writer := multipart.NewWriter(buf)
	if post != nil {
		if err := writer.WriteField("post", string(post)); err != nil {
			fmt.Fprintf(stderr, "Error: building upload: %v\n", err)
			return nil, "", false, rcIOFailure
		}
	}
	seen := make(map[string]int)
	for _, file := range files {
		name := uniqueZipName(safeZipComponent(filepath.Base(filepath.Clean(file))), seen)
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition",
			mime.FormatMediaType("form-data", map[string]string{"name": "files", "filename": name}))
		header.Set("Content-Type", contentTypeForName(name))
		part, err := writer.CreatePart(header)
		if err == nil {
			err = copyAttachmentPart(part, file)
		}
		if errors.Is(err, errExportArtifactTooLarge) {
			return nil, "", true, rcOK
		}
		if err != nil {
			fmt.Fprintf(stderr, "Error: reading %q: %v\n", file, err)
			return nil, "", false, rcIOFailure
		}
	}
	if err := writer.Close(); err != nil {
		if errors.Is(err, errExportArtifactTooLarge) {
			return nil, "", true, rcOK
		}
		fmt.Fprintf(stderr, "Error: building upload: %v\n", err)
		return nil, "", false, rcIOFailure
	}
	return buf.Bytes(), writer.FormDataContentType(), false, rcOK
}

// copyAttachmentPart streams one file into its multipart part, so only the
// assembled body — not another whole copy of every file — is held in memory.
func copyAttachmentPart(part io.Writer, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(part, f)
	return err
}

// resolveOptionImages reads --option-image N=FILE into one entry per option:
// the 1-based place of its file among the attachments, 0 for an option with no
// image. A FILE no --attach names is attached. It returns nil without pairs.
func resolveOptionImages(p *notifyHumanParams, stderr io.Writer) ([]int, int) {
	if len(p.OptionImage) == 0 {
		return nil, rcOK
	}
	if len(p.Option) == 0 {
		fmt.Fprintln(stderr, "Error: --option-image pairs an image with an --option; give the options too")
		return nil, rcInvalidArg
	}
	if strings.TrimSpace(p.Name) != "" || p.Zip {
		fmt.Fprintln(stderr, "Error: --option-image publishes each file as itself, so it does not combine with --name or --zip")
		return nil, rcInvalidArg
	}
	key := func(path string) string {
		if abs, err := filepath.Abs(path); err == nil {
			return abs
		}
		return filepath.Clean(path)
	}
	out := make([]int, len(p.Option))
	for _, pair := range p.OptionImage {
		n, file, ok := strings.Cut(pair, "=")
		index, err := strconv.Atoi(strings.TrimSpace(n))
		file = strings.TrimSpace(file)
		if !ok || err != nil || file == "" {
			fmt.Fprintf(stderr, "Error: --option-image %q: want N=FILE, N the option counting from 1\n", pair)
			return nil, rcInvalidArg
		}
		if index < 1 || index > len(p.Option) {
			fmt.Fprintf(stderr, "Error: --option-image %q: there are %d options (1-%d)\n", pair, len(p.Option), len(p.Option))
			return nil, rcInvalidArg
		}
		if out[index-1] != 0 {
			fmt.Fprintf(stderr, "Error: option %d has two --option-image files\n", index)
			return nil, rcInvalidArg
		}
		at := slices.IndexFunc(p.Attach, func(path string) bool { return key(path) == key(file) })
		if at < 0 {
			p.Attach = append(p.Attach, file)
			at = len(p.Attach) - 1
		}
		if slices.Contains(out, at+1) {
			fmt.Fprintf(stderr, "Error: --option-image %q: that file is already another option's picture\n", pair)
			return nil, rcInvalidArg
		}
		out[index-1] = at + 1
	}
	return out, rcOK
}
