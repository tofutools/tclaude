package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// vibeConvStore lists Vibe's saved sessions, one folder each under
// <VIBE_HOME>/logs/session/unified. Checked at VibePinnedVersion:
//
//   - meta.json holds the id, the working directory, the title and the times.
//   - listing-summary.json is what Vibe's own picker lists from. Its preview
//     is the first prompt. It can be missing; the session is listed without.
//   - The conversation itself is in checksummed chunks and journals, which a
//     listing never opens.
//
// Nothing here writes to that folder. Vibe drops a title that was put into
// meta.json from outside at the session's next turn.
type vibeConvStore struct {
	// dir overrides the folder; tests set it.
	dir string
}

var _ ConvStore = vibeConvStore{}

// vibeListingMaxBytes is far above any real meta.json or listing summary.
const vibeListingMaxBytes = 1 << 20

func (s vibeConvStore) root() string {
	if s.dir != "" {
		return s.dir
	}
	home := vibeHome()
	if home == "" {
		return ""
	}
	return filepath.Join(home, "logs", "session", "unified")
}

type vibeSessionMeta struct {
	SessionID       string `json:"session_id"`
	ParentSessionID string `json:"parent_session_id"`
	StartTime       string `json:"start_time"`
	EndTime         string `json:"end_time"`
	BumpedAt        string `json:"bumped_at"`
	ArchivedAt      string `json:"archived_at"`
	GitBranch       string `json:"git_branch"`
	Title           string `json:"title"`
	TitleSource     string `json:"title_source"`
	Environment     struct {
		WorkingDirectory string `json:"working_directory"`
	} `json:"environment"`
}

type vibeListingSummary struct {
	Entry struct {
		Session struct {
			Preview string `json:"preview"`
		} `json:"session"`
		Identity struct {
			Kind string `json:"kind"`
		} `json:"identity"`
	} `json:"entry"`
}

// vibeSession is one listed session. named is whether the person gave the
// title, rather than Vibe making it up.
type vibeSession struct {
	convops.SessionEntry
	named bool
}

func readVibeJSON(path string, into any) (fs.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > vibeListingMaxBytes {
		return nil, fmt.Errorf("%s is no listing file", filepath.Base(path))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return info, json.Unmarshal(raw, into)
}

func vibeTime(value string) string {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return ""
	}
	return parsed.UTC().Format(time.RFC3339)
}

// readVibeSession reads one session's folder, whose name is the id. False for
// a subagent's session and for a folder that holds no readable session.
func readVibeSession(dir string) (vibeSession, bool) {
	id := filepath.Base(dir)
	var meta vibeSessionMeta
	info, err := readVibeJSON(filepath.Join(dir, "meta.json"), &meta)
	if err != nil || meta.SessionID != id {
		// Vibe writes these files while tclaude reads them.
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("vibe convstore: session skipped", "conv", id, "error", err)
		}
		return vibeSession{}, false
	}
	var summary vibeListingSummary
	_, err = readVibeJSON(filepath.Join(dir, "listing-summary.json"), &summary)
	if err != nil {
		summary = vibeListingSummary{}
	}
	switch kind := summary.Entry.Identity.Kind; {
	case kind == "" && meta.ParentSessionID != "", kind != "" && kind != "root":
		return vibeSession{}, false
	}
	modified := ""
	for _, t := range []string{meta.StartTime, meta.EndTime, meta.BumpedAt} {
		modified = max(modified, vibeTime(t))
	}
	return vibeSession{named: meta.TitleSource == "manual" && meta.Title != "", SessionEntry: convops.SessionEntry{
		SessionID:   id,
		FileMtime:   info.ModTime(),
		FirstPrompt: summary.Entry.Session.Preview,
		Summary:     meta.Title,
		Created:     vibeTime(meta.StartTime),
		Modified:    modified,
		GitBranch:   meta.GitBranch,
		ProjectPath: meta.Environment.WorkingDirectory,
		ArchivedAt:  vibeTime(meta.ArchivedAt),
		Harness:     VibeName,
	}}, true
}

func (s vibeConvStore) scan() ([]vibeSession, error) {
	root := s.root()
	if root == "" {
		return nil, errors.New("vibe: cannot determine Vibe's home directory")
	}
	dirs, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("vibe: read the session store: %w", err)
	}
	var sessions []vibeSession
	for _, dir := range dirs {
		if !dir.IsDir() || !clcommon.IsValidUUID(dir.Name()) {
			continue
		}
		if session, ok := readVibeSession(filepath.Join(root, dir.Name())); ok {
			sessions = append(sessions, session)
		}
	}
	return sessions, nil
}

// ListConvs lists the sessions of cwd, or all of them for an empty one, the
// last used first.
func (s vibeConvStore) ListConvs(cwd string) ([]convops.SessionEntry, error) {
	sessions, err := s.scan()
	if err != nil {
		return nil, err
	}
	syncVibeConvIndex(sessions)
	filter := newCopilotCwdFilter(cwd)
	entries := make([]convops.SessionEntry, 0, len(sessions))
	for _, session := range sessions {
		if cwd == "" || filter.matches(session.ProjectPath) {
			entries = append(entries, session.SessionEntry)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Modified != entries[j].Modified {
			return entries[i].Modified > entries[j].Modified
		}
		return entries[i].SessionID < entries[j].SessionID
	})
	return entries, nil
}

// overlayVibeTitle sets the title to show, given the session's cache row (nil
// for none), and reports whether the row must take it over.
//
// A session has up to two names: Vibe's own, from /rename, and one that
// tclaude gave while no pane ran, which lives in the row alone. The later one
// counts. The row's summary is Vibe's title as last seen, so a title of Vibe's
// that differs from it is the later one.
func overlayVibeTitle(session *vibeSession, row *db.ConvIndexRow) bool {
	if row != nil && row.CustomTitle != "" && (!session.named || row.Summary == session.Summary) {
		session.CustomTitle = row.CustomTitle
		return false
	}
	if session.named {
		session.CustomTitle = session.Summary
	}
	return session.named
}

// syncVibeConvIndex mirrors the listing into tclaude's cache and lays the
// title and the archived flag that tclaude keeps over the entries. It only
// adds and updates: another VIBE_HOME's sessions keep their rows.
func syncVibeConvIndex(sessions []vibeSession) {
	if len(sessions) == 0 {
		return
	}
	cached := map[string]*db.ConvIndexRow{}
	if rows, err := db.ListAllConvIndex(); err != nil {
		slog.Warn("vibe convstore: conv_index unreadable; tclaude's titles and archived state unavailable", "error", err)
	} else {
		for _, row := range rows {
			if row.Harness == VibeName {
				cached[row.ConvID] = row
			}
		}
	}
	for i := range sessions {
		if err := syncVibeSession(&sessions[i], cached[sessions[i].SessionID]); err != nil {
			slog.Warn("vibe convstore: conv_index update failed", "conv", sessions[i].SessionID, "error", err)
		}
	}
}

// syncVibeSession does that for one session, whose cache row was read before;
// a rename may have come in since. The title goes first: once the row's
// summary says that Vibe's title was seen, the row's own title counts.
func syncVibeSession(session *vibeSession, row *db.ConvIndexRow) error {
	if row != nil && !row.ArchivedAt.IsZero() {
		session.ArchivedAt = row.ArchivedAt.UTC().Format(time.RFC3339)
	}
	if overlayVibeTitle(session, row) && row != nil && row.CustomTitle != session.CustomTitle {
		if err := db.ReplaceConvIndexCustomTitle(session.SessionID, row.CustomTitle, session.CustomTitle, VibeName); err != nil {
			return err
		}
	}
	return db.UpsertConvIndexColdScan(&db.ConvIndexRow{
		ConvID:      session.SessionID,
		ProjectDir:  session.ProjectPath,
		FileMtime:   session.FileMtime,
		FirstPrompt: session.FirstPrompt,
		Summary:     session.Summary,
		CustomTitle: session.CustomTitle,
		Created:     session.Created,
		Modified:    session.Modified,
		GitBranch:   session.GitBranch,
		ProjectPath: session.ProjectPath,
		IndexedAt:   time.Now(),
		Harness:     VibeName,
	})
}

// Resolve maps a full id or the start of one onto a session. Ids are unique
// across folders, so global only widens which sessions are looked at.
func (s vibeConvStore) Resolve(prefix, cwd string, global bool) (*ConvRef, error) {
	if prefix == "" {
		return nil, nil
	}
	sessions, err := s.scan()
	if err != nil {
		return nil, fmt.Errorf("resolve Vibe conversation %q: %w", prefix, err)
	}
	filter := newCopilotCwdFilter(cwd)
	var match *ConvRef
	for _, session := range sessions {
		if !strings.HasPrefix(session.SessionID, prefix) || !global && cwd != "" && !filter.matches(session.ProjectPath) {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("ambiguous conversation id %q: matches multiple Vibe conversations", prefix)
		}
		match = &ConvRef{ConvID: session.SessionID, ProjectPath: session.ProjectPath, Harness: VibeName}
	}
	return match, nil
}

func (s vibeConvStore) find(convID string) (vibeSession, bool) {
	root := s.root()
	if root == "" || !clcommon.IsValidUUID(convID) {
		return vibeSession{}, false
	}
	return readVibeSession(filepath.Join(root, convID))
}

func (s vibeConvStore) Exists(convID, _ string) (bool, error) {
	_, ok := s.find(convID)
	return ok, nil
}

func (s vibeConvStore) Title(convID string) (string, error) {
	session, ok := s.find(convID)
	row, err := db.GetConvIndex(convID)
	if err != nil || row != nil && row.Harness != VibeName {
		row = nil
	}
	if !ok {
		if row != nil {
			return row.CustomTitle, nil
		}
		return "", nil
	}
	overlayVibeTitle(&session, row)
	return session.DisplayTitle(), nil
}

// SetTitle names a session that no pane is running; a live one is renamed in
// its pane. The name is tclaude's own: Vibe's picker keeps showing its title.
// The session need not be stored yet, as an agent is named before its first
// turn.
func (s vibeConvStore) SetTitle(convID, title string) error {
	title = strings.TrimSpace(title)
	if !clcommon.IsValidUUID(convID) || title == "" {
		return errors.New("vibe SetTitle: a session id and a title are needed")
	}
	if session, ok := s.find(convID); ok {
		// Record Vibe's present title as seen, so that this one is the later.
		syncVibeConvIndex([]vibeSession{session})
	}
	return db.SetConvIndexCustomTitle(convID, title, VibeName)
}
