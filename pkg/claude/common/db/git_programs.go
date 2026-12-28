package db

import (
	"database/sql"
	"errors"
	"log/slog"
	"time"
)

const (
	// Waiting entries, so that a repository can't fill the list: the ones seen longest ago go first.
	maxGitProgramsWaitingPerRepo = 20
	maxGitProgramsWaiting        = 200
	GitProgramTooLong            = "too_long"
	GitProgramBinary             = "binary"
	// How old seen_at may get before a check writes it anew.
	gitProgramSeenEvery = time.Hour
)

// GitProgram is a hook, filter or other program that a repository names, with exactly the content that
// was found. AllowedAt is zero while it waits for the operator.
type GitProgram struct {
	ID                         int64
	Repo, Kind, Name           string
	Fingerprint                string
	Origin                     string
	Content                    []byte
	File                       string
	FileContent                []byte
	Refused                    string // why it can't be allowed: GitProgramTooLong, GitProgramBinary, or ""
	FoundAt, SeenAt, AllowedAt time.Time
}

// GitProgramCheck is the answer for one program. ID is 0 when the list of what waits had no room for it.
type GitProgramCheck struct {
	ID      int64
	Allowed bool
	Changed bool // other content of the same repository, kind and name is allowed
}

const gitProgramColumns = `id, repo, kind, name, fingerprint, origin, content, file, file_content, refused, found_at, seen_at, allowed_at`

func scanGitProgram(row interface{ Scan(...any) error }) (*GitProgram, error) {
	var p GitProgram
	var found, seen, allowed int64
	if err := row.Scan(&p.ID, &p.Repo, &p.Kind, &p.Name, &p.Fingerprint, &p.Origin, &p.Content, &p.File, &p.FileContent,
		&p.Refused, &found, &seen, &allowed); err != nil {
		return nil, err
	}
	p.FoundAt, p.SeenAt = time.Unix(found, 0), time.Unix(seen, 0)
	if allowed != 0 {
		p.AllowedAt = time.Unix(allowed, 0)
	}
	return &p, nil
}

// CheckGitPrograms says for each program whether exactly its fingerprint is allowed, and writes down the
// others as waiting. It writes only when one is new or wasn't seen for a while. When it can't write, what
// is allowed stays so, and what is new has no ID.
func CheckGitPrograms(programs []GitProgram, now time.Time) ([]GitProgramCheck, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	out := make([]GitProgramCheck, len(programs))
	var allowedToo, waits []int
	write, waiting := false, map[string]int{}
	for i, p := range programs {
		var allowed, seen int64
		err := d.QueryRow(`SELECT id, allowed_at, seen_at FROM git_programs WHERE repo = ? AND kind = ? AND name = ? AND fingerprint = ?`,
			p.Repo, p.Kind, p.Name, p.Fingerprint).Scan(&out[i].ID, &allowed, &seen)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if out[i].Allowed = allowed != 0; !out[i].Allowed {
			if err := d.QueryRow(`SELECT EXISTS (SELECT 1 FROM git_programs WHERE repo = ? AND kind = ? AND name = ? AND allowed_at <> 0)`,
				p.Repo, p.Kind, p.Name).Scan(&out[i].Changed); err != nil {
				return nil, err
			}
			if waiting[p.Repo]++; waiting[p.Repo] > maxGitProgramsWaitingPerRepo {
				out[i].ID = 0
				continue
			}
			waits = append(waits, i)
		} else {
			allowedToo = append(allowedToo, i)
		}
		write = write || out[i].ID == 0 || now.Sub(time.Unix(seen, 0)) >= gitProgramSeenEvery
	}
	if !write {
		return out, nil
	}
	// All of them, so that making room for a new one doesn't take another of this call.
	ids, err := seeGitPrograms(d, programs, append(allowedToo, waits...), now)
	if err != nil {
		slog.Warn("git programs: writing down what was seen failed", "error", err)
		return out, nil
	}
	for i, id := range ids {
		out[i].ID = id
	}
	return out, nil
}

// seeGitPrograms writes down which programs were seen now, and lets go of the waiting ones there is no
// room for. It returns the IDs by index.
func seeGitPrograms(d *sql.DB, programs []GitProgram, which []int, now time.Time) (map[int]int64, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	ids := map[int]int64{}
	for _, i := range which {
		p := programs[i]
		var id int64
		if err := tx.QueryRow(`INSERT INTO git_programs
			(repo, kind, name, fingerprint, origin, content, file, file_content, refused, found_at, seen_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (repo, kind, name, fingerprint) DO UPDATE SET seen_at = excluded.seen_at, origin = excluded.origin
			RETURNING id`, p.Repo, p.Kind, p.Name, p.Fingerprint, p.Origin, nonNil(p.Content), p.File, nonNil(p.FileContent),
			p.Refused, now.Unix(), now.Unix()).Scan(&id); err != nil {
			return nil, err
		}
		ids[i] = id
		if _, err := tx.Exec(`DELETE FROM git_programs WHERE id IN (
			SELECT id FROM git_programs WHERE allowed_at = 0 AND repo = ? ORDER BY seen_at DESC, id DESC LIMIT -1 OFFSET ?)`,
			p.Repo, maxGitProgramsWaitingPerRepo); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(`DELETE FROM git_programs WHERE id IN (
		SELECT id FROM git_programs WHERE allowed_at = 0 ORDER BY seen_at DESC, id DESC LIMIT -1 OFFSET ?)`,
		maxGitProgramsWaiting); err != nil {
		return nil, err
	}
	return ids, tx.Commit()
}

func nonNil(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

// ListGitPrograms returns what is allowed, newest first, or what waits, last seen first. Without the contents.
func ListGitPrograms(allowed bool) ([]*GitProgram, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	where := `allowed_at = 0 ORDER BY seen_at DESC, id DESC`
	if allowed {
		where = `allowed_at <> 0 ORDER BY allowed_at DESC, id DESC`
	}
	rows, err := d.Query(`SELECT id, repo, kind, name, fingerprint, origin, x'', file, x'', refused, found_at, seen_at, allowed_at
		FROM git_programs WHERE repo <> '' AND ` + where)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*GitProgram
	for rows.Next() {
		p, err := scanGitProgram(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetGitProgram returns one with its content, and the content of the same repository, kind and name that
// was allowed last before it. Each is nil when there is none.
func GetGitProgram(id int64) (p, before *GitProgram, err error) {
	d, err := Open()
	if err != nil {
		return nil, nil, err
	}
	p, err = scanGitProgram(d.QueryRow(`SELECT `+gitProgramColumns+` FROM git_programs WHERE id = ? AND repo <> ''`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}
	before, err = scanGitProgram(d.QueryRow(`SELECT `+gitProgramColumns+` FROM git_programs
		WHERE repo = ? AND kind = ? AND name = ? AND id <> ? AND allowed_at <> 0 ORDER BY allowed_at DESC, id DESC LIMIT 1`,
		p.Repo, p.Kind, p.Name, p.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil, nil
	}
	return p, before, err
}

// AllowGitProgram allows one that waits, when its fingerprint is the one that was shown and it isn't one
// that can't be allowed. It returns nil when there is no such entry.
func AllowGitProgram(id int64, fingerprint string, now time.Time) (*GitProgram, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	p, err := scanGitProgram(d.QueryRow(`UPDATE git_programs SET allowed_at = CASE allowed_at WHEN 0 THEN ? ELSE allowed_at END
		WHERE id = ? AND repo <> '' AND fingerprint = ? AND refused = '' RETURNING `+gitProgramColumns, now.Unix(), id, fingerprint))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// DisallowGitProgram takes an approval back. The entry goes; it waits again once it is found again. It
// returns nil when there was none.
func DisallowGitProgram(id int64) (*GitProgram, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	p, err := scanGitProgram(d.QueryRow(`DELETE FROM git_programs WHERE id = ? AND repo <> '' AND allowed_at <> 0 RETURNING `+gitProgramColumns, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// The operator's switch for running all of them without asking is an approval of its own: a row that names
// no repository, there while it is on. So it is off on a new machine, also after a restore.
const gitProgramsWithoutAsking = "without_asking"

// GitProgramsWithoutAsking says whether the switch is on.
func GitProgramsWithoutAsking() (on bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	err = d.QueryRow(`SELECT EXISTS (SELECT 1 FROM git_programs WHERE repo = '' AND kind = ? AND name = '' AND fingerprint = '' AND allowed_at <> 0)`,
		gitProgramsWithoutAsking).Scan(&on)
	return on, err
}

// SetGitProgramsWithoutAsking turns the switch on or off.
func SetGitProgramsWithoutAsking(on bool, now time.Time) error {
	d, err := Open()
	if err != nil {
		return err
	}
	if !on {
		_, err = d.Exec(`DELETE FROM git_programs WHERE repo = '' AND kind = ?`, gitProgramsWithoutAsking)
		return err
	}
	_, err = d.Exec(`INSERT INTO git_programs (repo, kind, name, fingerprint, origin, content, file, file_content, refused, found_at, seen_at, allowed_at)
		VALUES ('', ?1, '', '', '', x'', '', x'', '', ?2, ?2, ?2) ON CONFLICT DO NOTHING`, gitProgramsWithoutAsking, now.Unix())
	return err
}
