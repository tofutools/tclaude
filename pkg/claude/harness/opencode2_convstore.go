package harness

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

type openCode2ConvStore struct{}

// Read only the standalone V2 store. V1 and V2 use different schemas even
// though both have a file named opencode.db and ids starting with ses_.
func openCode2Database() (*sql.DB, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(home, ".local/share/tclaude-opencode2/opencode/opencode.db")
	if _, err = os.Stat(path); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(1000)"}
	return sql.Open("sqlite", u.String())
}

func (openCode2ConvStore) read(cwd, id string) ([]convops.SessionEntry, error) {
	if id != "" && !IsPrefixedLaunchID(id) {
		return nil, nil
	}
	conn, err := openCode2Database()
	if err != nil || conn == nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	q := `SELECT s.id,s.directory,coalesce(s.title,''),s.time_created,s.time_updated,
 (SELECT count(*) FROM session_message WHERE session_id=s.id AND type IN ('user','assistant')),
 coalesce((SELECT CASE WHEN json_valid(data) THEN substr(json_extract(data,'$.text'),1,500) END
 FROM session_message WHERE session_id=s.id AND type='user' ORDER BY seq LIMIT 1),'')
 FROM session_v2 s WHERE s.time_archived IS NULL AND s.parent_id IS NULL`
	var args []any
	if id != "" {
		q += " AND s.id=?"
		args = append(args, id)
	}
	rows, err := conn.Query(q+" ORDER BY s.time_updated DESC,s.id", args...)
	if err != nil {
		return nil, fmt.Errorf("OpenCode 2 history: %w", err)
	}
	defer rows.Close()
	var result []convops.SessionEntry
	filter := newCopilotCwdFilter(cwd)
	for rows.Next() {
		var sess openCodeSession
		var n int
		var first string
		if err := rows.Scan(&sess.ID, &sess.Directory, &sess.Title, &sess.Created, &sess.Updated, &n, &first); err != nil {
			return nil, err
		}
		if !IsPrefixedLaunchID(sess.ID) || cwd != "" && !filter.matches(sess.Directory) {
			continue
		}
		e := openCodeSessionEntry(sess)
		e.Harness = OpenCode2Name
		e.MessageCount = n
		e.FirstPrompt = first
		result = append(result, e)
	}
	return result, rows.Err()
}

func (s openCode2ConvStore) ListConvs(cwd string) ([]convops.SessionEntry, error) {
	entries, err := s.read(cwd, "")
	if err == nil {
		syncColdConvIndex(OpenCode2Name, entries)
	}
	return entries, err
}

func (s openCode2ConvStore) Resolve(prefix, cwd string, global bool) (*ConvRef, error) {
	if !couldMatchOpenCodeID(prefix) {
		return nil, nil
	}
	if global {
		cwd = ""
	}
	var id string
	if IsPrefixedLaunchID(prefix) {
		id = prefix
	}
	entries, err := s.read(cwd, id)
	if err != nil {
		return nil, err
	}
	var match *ConvRef
	for _, e := range entries {
		if !strings.HasPrefix(e.SessionID, prefix) {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("ambiguous OpenCode 2 conversation id %q", prefix)
		}
		match = &ConvRef{ConvID: e.SessionID, ProjectPath: e.ProjectPath, Harness: OpenCode2Name}
	}
	return match, nil
}

func (s openCode2ConvStore) Exists(id, _ string) (bool, error) {
	if id == "" {
		return false, nil
	}
	rows, err := s.read("", id)
	return len(rows) > 0, err
}

func (s openCode2ConvStore) Title(id string) (string, error) {
	if !IsPrefixedLaunchID(id) {
		return "", nil
	}
	if row, err := db.GetConvIndex(id); err == nil && row != nil && row.Harness == OpenCode2Name && row.CustomTitle != "" {
		return row.CustomTitle, nil
	}
	rows, err := s.read("", id)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	return rows[0].DisplayTitle(), nil
}

func (s openCode2ConvStore) SetTitle(id, title string) error {
	if strings.TrimSpace(title) == "" {
		return fmt.Errorf("empty OpenCode 2 title")
	}
	// The pane can wait indefinitely for a first message before V2 writes
	// the session. Preserve a spawn title even while native history is absent.
	if !IsPrefixedLaunchID(id) {
		return fmt.Errorf("invalid OpenCode 2 conversation %q", id)
	}
	return db.SetConvIndexCustomTitle(id, title, OpenCode2Name)
}
