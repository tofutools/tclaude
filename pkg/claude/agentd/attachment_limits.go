package agentd

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/common"
)

// The limits on stored notify-human attachments. Each is set by an
// `agentd serve` flag, else by an environment variable, else by its default.

// attachmentLimitKind indexes attachmentLimitSpecs and attachmentLimits.
type attachmentLimitKind int

const (
	attachmentBytesPerAgent attachmentLimitKind = iota
	attachmentBytesTotal
	attachmentFilesPerAgent
	attachmentFilesTotal
	attachmentLimitCount
)

type attachmentLimitSpec struct {
	flag     string
	env      string
	bytes    bool // a size, not a number of files
	perAgent bool
	def      int64
}

var attachmentLimitSpecs = [attachmentLimitCount]attachmentLimitSpec{
	attachmentBytesPerAgent: {flag: "attachment-max-bytes-per-agent", env: "TCLAUDE_ATTACHMENT_MAX_BYTES_PER_AGENT", bytes: true, perAgent: true, def: 512 * common.MB},
	attachmentBytesTotal:    {flag: "attachment-max-bytes-total", env: "TCLAUDE_ATTACHMENT_MAX_BYTES_TOTAL", bytes: true, def: 2 * common.GB},
	// The file counts guard database rows and filesystem inodes, not bytes.
	// One notification may publish up to maxNotifyHumanAttachmentsPerMessage
	// files, so they are sized well above the number of notifications.
	attachmentFilesPerAgent: {flag: "attachment-max-files-per-agent", env: "TCLAUDE_ATTACHMENT_MAX_FILES_PER_AGENT", perAgent: true, def: 1000},
	attachmentFilesTotal:    {flag: "attachment-max-files-total", env: "TCLAUDE_ATTACHMENT_MAX_FILES_TOTAL", def: 10000},
}

type attachmentLimits [attachmentLimitCount]int64

func defaultAttachmentLimits() attachmentLimits {
	var l attachmentLimits
	for kind, spec := range attachmentLimitSpecs {
		l[kind] = spec.def
	}
	return l
}

// humanMessageAttachmentLimits are the limits in effect. runServe sets them
// once, before anything is served.
var humanMessageAttachmentLimits = defaultAttachmentLimits()

func (s attachmentLimitSpec) parse(raw string) (int64, error) {
	var n int64
	var err error
	if s.bytes {
		n, err = common.ParseSize(raw)
	} else {
		n, err = strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		var numErr *strconv.NumError
		if errors.As(err, &numErr) {
			err = numErr.Err
		}
	}
	if err != nil {
		return 0, err
	}
	if n <= 0 {
		return 0, errors.New("must be above zero")
	}
	return n, nil
}

// parseFlag is parse for a flag's value, with an error that names the flag.
func (s attachmentLimitSpec) parseFlag(raw string) (int64, error) {
	n, err := s.parse(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid --%s %q: %w; want %s", s.flag, raw, err, s.format())
	}
	return n, nil
}

func (s attachmentLimitSpec) format() string {
	if s.bytes {
		return "a positive size: a number of bytes, or a number with KiB, MiB, GiB or TiB, such as 512MiB or 2GiB"
	}
	return "a positive whole number, such as 1000"
}

// show renders one value of the limit.
func (s attachmentLimitSpec) show(n int64) string {
	if s.bytes {
		return formatAttachmentBytes(n)
	}
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// formatAttachmentBytes renders n in the largest binary unit it reaches, and
// adds the exact count when that unit rounds it: a quota message whose use and
// limit read the same would explain nothing.
func formatAttachmentBytes(n int64) string {
	for _, u := range []struct {
		size int64
		name string
	}{{common.TB, "TiB"}, {common.GB, "GiB"}, {common.MB, "MiB"}, {common.KB, "KiB"}} {
		if n < u.size {
			continue
		}
		if n%u.size == 0 {
			return fmt.Sprintf("%d %s", n/u.size, u.name)
		}
		return fmt.Sprintf("%.1f %s (%d bytes)", float64(n)/float64(u.size), u.name, n)
	}
	return fmt.Sprintf("%d bytes", n)
}

// resolvedAttachmentLimits is the outcome of resolveAttachmentLimits.
type resolvedAttachmentLimits struct {
	values  attachmentLimits
	sources [attachmentLimitCount]string
	// ignored are the invalid variables whose limit fell back to its default.
	ignored []ignoredAttachmentVariable
}

type ignoredAttachmentVariable struct {
	kind  attachmentLimitKind
	value string
	err   error
}

// resolveAttachmentLimits picks each limit: flag, then variable, then default.
// An invalid flag is an error. An invalid variable is not: every agent on the
// machine runs under this daemon, so a typo in its environment must not keep
// it from starting. An empty variable counts as unset.
func resolveAttachmentLimits(p *serveParams, getenv func(string) string) (resolvedAttachmentLimits, error) {
	flags := [attachmentLimitCount]*string{
		attachmentBytesPerAgent: p.AttachmentMaxBytesPerAgent,
		attachmentBytesTotal:    p.AttachmentMaxBytesTotal,
		attachmentFilesPerAgent: p.AttachmentMaxFilesPerAgent,
		attachmentFilesTotal:    p.AttachmentMaxFilesTotal,
	}
	r := resolvedAttachmentLimits{values: defaultAttachmentLimits()}
	var errs []error
	for i, spec := range attachmentLimitSpecs {
		r.sources[i] = "default"
		if flags[i] != nil {
			n, err := spec.parseFlag(*flags[i])
			if err != nil {
				errs = append(errs, err)
				continue
			}
			r.values[i], r.sources[i] = n, "flag"
			continue
		}
		raw := getenv(spec.env)
		if strings.TrimSpace(raw) == "" {
			continue
		}
		n, err := spec.parse(raw)
		if err != nil {
			r.ignored = append(r.ignored, ignoredAttachmentVariable{kind: attachmentLimitKind(i), value: raw, err: err})
			continue
		}
		r.values[i], r.sources[i] = n, "variable"
	}
	return r, errors.Join(errs...)
}

// apply puts the limits into effect and reports them: the log has the four
// values and their sources, and problems also go to out.
func (r resolvedAttachmentLimits) apply(out io.Writer) {
	humanMessageAttachmentLimits = r.values
	for _, ig := range r.ignored {
		spec := attachmentLimitSpecs[ig.kind]
		slog.Error("attachment limits: ignoring an invalid environment variable; using the default",
			"variable", spec.env, "value", ig.value, "error", ig.err, "accepted", spec.format(), "default", spec.show(spec.def))
		fmt.Fprintf(out, "  ⚠ ignoring %s=%q: %v; want %s. Using the default, %s.\n",
			spec.env, ig.value, ig.err, spec.format(), spec.show(spec.def))
	}
	for _, pair := range [][2]attachmentLimitKind{
		{attachmentBytesPerAgent, attachmentBytesTotal},
		{attachmentFilesPerAgent, attachmentFilesTotal},
	} {
		agent, total := pair[0], pair[1]
		if r.values[agent] <= r.values[total] {
			continue
		}
		slog.Warn("attachment limits: the per-agent limit is above the total, which still applies",
			"per_agent", attachmentLimitSpecs[agent].show(r.values[agent]), "per_agent_flag", "--"+attachmentLimitSpecs[agent].flag,
			"total", attachmentLimitSpecs[total].show(r.values[total]), "total_flag", "--"+attachmentLimitSpecs[total].flag)
		fmt.Fprintf(out, "  ⚠ --%s (%s) is above --%s (%s); the total still applies\n",
			attachmentLimitSpecs[agent].flag, attachmentLimitSpecs[agent].show(r.values[agent]),
			attachmentLimitSpecs[total].flag, attachmentLimitSpecs[total].show(r.values[total]))
	}
	attrs := make([]any, 0, 4*attachmentLimitCount)
	for i, spec := range attachmentLimitSpecs {
		name := strings.ReplaceAll(strings.TrimPrefix(spec.flag, "attachment-"), "-", "_")
		attrs = append(attrs, name, spec.show(r.values[i]), name+"_source", r.sources[i])
	}
	slog.Info("attachment limits", attrs...)
}

// attachmentQuotaError is an upload refused by one or more limits.
type attachmentQuotaError struct{ msg string }

func (e *attachmentQuotaError) Error() string { return e.msg }

// check returns an attachmentQuotaError naming every limit that storing
// incoming on top of used would pass, or nil.
func (l attachmentLimits) check(used, incoming attachmentLimits) error {
	var hit []string
	for i, spec := range attachmentLimitSpecs {
		if !quotaWouldExceed(used[i], incoming[i], l[i]) {
			continue
		}
		who, scope := "all agents together have", "total"
		if spec.perAgent {
			who, scope = "this agent has", "per-agent"
		}
		hit = append(hit, fmt.Sprintf("%s %s stored and the upload adds %s, but the %s limit is %s (the operator can raise it with agentd's --%s or %s)",
			who, spec.show(used[i]), spec.show(incoming[i]), scope, spec.show(l[i]), spec.flag, spec.env))
	}
	if len(hit) == 0 {
		return nil
	}
	return &attachmentQuotaError{msg: "attachment storage quota is full: " + strings.Join(hit, "; ") +
		". Delete older message attachments first, or have the limit raised."}
}
