package db

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/wheel"
)

// Wheels of context (tk_823d8671): named lists of entries a draw picks one
// from. A wheel is a group resource (linked to at most one group, like a
// collab drawing board) and may be owned by one agent, which uses it as its
// memory. Access control is the daemon's (agentd/wheels.go); the draw engine
// is pkg/claude/common/wheel.

var (
	ErrWheelNotFound       = errors.New("wheel not found")
	ErrWheelEntryNotFound  = errors.New("wheel entry not found")
	ErrWheelExists         = errors.New("a wheel by that name already exists for that owner")
	ErrWheelRevision       = errors.New("the wheel changed since that revision")
	ErrWheelDisabled       = errors.New("the wheel is disabled")
	ErrWheelEmpty          = wheel.ErrEmpty
	ErrWheelTooManyEntries = &WheelInvalidError{Msg: fmt.Sprintf("a wheel holds at most %d entries", MaxWheelEntries)}
)

// Wheel limits.
const (
	MaxWheelEntries    = 500
	MaxWheelNameLen    = 100
	MaxWheelTextLen    = 16000
	MaxWheelSubject    = 200
	MaxWheelDescLen    = 2000
	DefaultWheelWeight = 50
)

// Wheel draw sources.
const (
	WheelSourceCron    = "cron"
	WheelSourceTrigger = "trigger"
	WheelSourceManual  = "manual"
)

type Wheel struct {
	ID          string
	Name        string
	Description string
	OwnerAgent  string // "" = the operator's
	GroupID     int64  // 0 = no group
	GroupName   string // "" when unlinked or the group is archived
	Mode        string
	NoRepeat    bool
	Enabled     bool
	Revision    int64
	BagEpoch    int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
	UpdatedBy   string
	Entries     []WheelEntry
}

type WheelEntry struct {
	ID       int64
	Position int
	Text     string
	Subject  string
	Weight   int
}

// WheelEntryInput is an entry to store. ID names an existing entry of the
// wheel to keep (in an entries replace); 0 adds one. A nil Weight is the
// default weight for a new entry and the current one for a kept entry.
type WheelEntryInput struct {
	ID      int64
	Text    string
	Subject string
	Weight  *int
}

type WheelSpec struct {
	Name        string
	Description string
	OwnerAgent  string
	GroupID     int64
	Mode        string
	NoRepeat    bool
	Enabled     bool
	Entries     []WheelEntryInput
	By          string
}

// WheelPatch changes the fields that are set. Entries replaces the whole
// list, in order.
type WheelPatch struct {
	Name        *string
	Description *string
	Mode        *string
	NoRepeat    *bool
	Enabled     *bool
	GroupID     *int64 // 0 unlinks
	Entries     *[]WheelEntryInput
	By          string
}

// WheelUser is something that draws from a wheel (a cron job, a trigger
// rule); a wheel in use cannot be deleted.
type WheelUser struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// WheelInvalidError is a wheel or entry the store refuses as malformed.
type WheelInvalidError struct{ Msg string }

func (e *WheelInvalidError) Error() string { return e.Msg }

func wheelInvalid(format string, args ...any) error {
	return &WheelInvalidError{Msg: fmt.Sprintf(format, args...)}
}

// WheelInUseError refuses a delete of a wheel something draws from.
type WheelInUseError struct{ Users []WheelUser }

func (e *WheelInUseError) Error() string {
	names := make([]string, len(e.Users))
	for i, u := range e.Users {
		names[i] = u.Kind + " " + wheelUserName(u)
	}
	return "the wheel is in use by " + strings.Join(names, ", ")
}

func wheelUserName(u WheelUser) string {
	if u.Name != "" {
		return fmt.Sprintf("%q (%s)", u.Name, u.ID)
	}
	return u.ID
}

var (
	wheelUsersMu   sync.RWMutex
	wheelUsers     = map[int]func(wheelID string) ([]WheelUser, error){}
	wheelUsersNext int
)

// RegisterWheelUsers adds a lookup of what draws from a wheel, and returns
// its removal. The cron and trigger integrations register theirs, so this
// store needs neither.
func RegisterWheelUsers(fn func(wheelID string) ([]WheelUser, error)) (unregister func()) {
	wheelUsersMu.Lock()
	defer wheelUsersMu.Unlock()
	key := wheelUsersNext
	wheelUsersNext++
	wheelUsers[key] = fn
	return func() {
		wheelUsersMu.Lock()
		defer wheelUsersMu.Unlock()
		delete(wheelUsers, key)
	}
}

// WheelUsers lists what draws from a wheel, through every registered lookup.
func WheelUsers(wheelID string) ([]WheelUser, error) {
	wheelUsersMu.RLock()
	keys := make([]int, 0, len(wheelUsers))
	for k := range wheelUsers {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	fns := make([]func(string) ([]WheelUser, error), len(keys))
	for i, k := range keys {
		fns[i] = wheelUsers[k]
	}
	wheelUsersMu.RUnlock()
	out := []WheelUser{}
	for _, fn := range fns {
		users, err := fn(wheelID)
		if err != nil {
			return nil, err
		}
		out = append(out, users...)
	}
	return out, nil
}

func newWheelID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "whl_" + hex.EncodeToString(b[:]), nil
}

func validWheelMode(mode string) bool {
	return mode == wheel.ModeWeighted || mode == wheel.ModeBag
}

// ValidateWheelEntry checks an entry's text, subject and weight.
func ValidateWheelEntry(in WheelEntryInput) error {
	if strings.TrimSpace(in.Text) == "" {
		return wheelInvalid("entry text is required")
	}
	if len(in.Text) > MaxWheelTextLen {
		return wheelInvalid("entry text is longer than %d bytes", MaxWheelTextLen)
	}
	if len(in.Subject) > MaxWheelSubject {
		return wheelInvalid("entry subject is longer than %d bytes", MaxWheelSubject)
	}
	if in.Weight != nil && (*in.Weight < 0 || *in.Weight > wheel.MaxWeight) {
		return wheelInvalid("entry weight must be 0..%d (0 parks it)", wheel.MaxWeight)
	}
	return nil
}

func validateWheelName(name string) error {
	if strings.TrimSpace(name) == "" {
		return wheelInvalid("wheel name is required")
	}
	if len(name) > MaxWheelNameLen {
		return wheelInvalid("wheel name is longer than %d bytes", MaxWheelNameLen)
	}
	return nil
}

func nullableGroup(id int64) any {
	if id > 0 {
		return id
	}
	return nil
}

func nullableOwner(agent string) any {
	if agent != "" {
		return agent
	}
	return nil
}

// CreateWheel stores a new wheel with its entries.
func CreateWheel(spec WheelSpec) (*Wheel, error) {
	if err := validateWheelName(spec.Name); err != nil {
		return nil, err
	}
	if spec.Mode == "" {
		spec.Mode = wheel.ModeWeighted
	}
	if !validWheelMode(spec.Mode) {
		return nil, wheelInvalid("unknown wheel mode %q (weighted or bag)", spec.Mode)
	}
	if len(spec.Description) > MaxWheelDescLen {
		return nil, wheelInvalid("description is longer than %d bytes", MaxWheelDescLen)
	}
	if len(spec.Entries) > MaxWheelEntries {
		return nil, ErrWheelTooManyEntries
	}
	for _, e := range spec.Entries {
		if err := ValidateWheelEntry(e); err != nil {
			return nil, err
		}
	}
	id, err := newWheelID()
	if err != nil {
		return nil, err
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now()
	if _, err := tx.Exec(`INSERT INTO wheels (id, name, description, owner_agent, group_id, mode, no_repeat, enabled, revision, bag_epoch, created_at, updated_at, updated_by)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, 1, ?, ?, ?)`,
		id, spec.Name, spec.Description, nullableOwner(spec.OwnerAgent), nullableGroup(spec.GroupID), spec.Mode,
		spec.NoRepeat, spec.Enabled, dbTime(now), dbTime(now), spec.By); err != nil {
		if isUniqueConstraintErr(err) {
			return nil, ErrWheelExists
		}
		return nil, err
	}
	for i, e := range spec.Entries {
		if _, err := insertWheelEntryTx(tx, id, i, e, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return GetWheel(id)
}

func insertWheelEntryTx(tx *sql.Tx, wheelID string, position int, e WheelEntryInput, now time.Time) (int64, error) {
	weight := DefaultWheelWeight
	if e.Weight != nil {
		weight = *e.Weight
	}
	res, err := tx.Exec(`INSERT INTO wheel_entries (wheel_id, position, text, subject, weight, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		wheelID, position, e.Text, e.Subject, weight, dbTime(now))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

const wheelColumns = `w.id, w.name, w.description, COALESCE(w.owner_agent, ''), COALESCE(w.group_id, 0),
 COALESCE((SELECT g.name FROM agent_groups g WHERE g.id = w.group_id AND g.archived_at IS NULL), ''),
 w.mode, w.no_repeat, w.enabled, w.revision, w.bag_epoch, w.created_at, w.updated_at, w.updated_by`

func scanWheel(row rowScanner) (*Wheel, error) {
	var w Wheel
	var created, updated dbTimestamp
	if err := row.Scan(&w.ID, &w.Name, &w.Description, &w.OwnerAgent, &w.GroupID, &w.GroupName,
		&w.Mode, &w.NoRepeat, &w.Enabled, &w.Revision, &w.BagEpoch, &created, &updated, &w.UpdatedBy); err != nil {
		return nil, err
	}
	w.CreatedAt, w.UpdatedAt = created.Time(), updated.Time()
	return &w, nil
}

type wheelQueryer interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func wheelEntriesTx(q wheelQueryer, wheelID string) ([]WheelEntry, error) {
	rows, err := q.Query(`SELECT id, position, text, subject, weight FROM wheel_entries WHERE wheel_id = ? ORDER BY position, id`, wheelID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []WheelEntry{}
	for rows.Next() {
		var e WheelEntry
		if err := rows.Scan(&e.ID, &e.Position, &e.Text, &e.Subject, &e.Weight); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func getWheelTx(q wheelQueryer, id string) (*Wheel, error) {
	w, err := scanWheel(q.QueryRow(`SELECT `+wheelColumns+` FROM wheels w WHERE w.id = ?`, strings.TrimSpace(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrWheelNotFound
	}
	if err != nil {
		return nil, err
	}
	if w.Entries, err = wheelEntriesTx(q, w.ID); err != nil {
		return nil, err
	}
	return w, nil
}

// GetWheel returns the wheel with its entries, or ErrWheelNotFound.
func GetWheel(id string) (*Wheel, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return getWheelTx(d, id)
}

// WheelFilter narrows ListWheels. Zero values do not filter.
type WheelFilter struct {
	GroupID    int64
	OwnerAgent string
	Name       string
}

// ListWheels lists wheels with their entries, by name.
func ListWheels(f WheelFilter) ([]Wheel, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	q := `SELECT ` + wheelColumns + ` FROM wheels w WHERE 1=1`
	var args []any
	if f.GroupID > 0 {
		q += ` AND w.group_id = ?`
		args = append(args, f.GroupID)
	}
	if f.OwnerAgent != "" {
		q += ` AND w.owner_agent = ?`
		args = append(args, f.OwnerAgent)
	}
	if f.Name != "" {
		q += ` AND w.name = ?`
		args = append(args, f.Name)
	}
	rows, err := d.Query(q+` ORDER BY w.name, w.id`, args...)
	if err != nil {
		return nil, err
	}
	var out []Wheel
	for rows.Next() {
		w, err := scanWheel(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, *w)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Entries, err = wheelEntriesTx(d, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// WheelIDsOwnedBy lists the wheels an agent owns.
func WheelIDsOwnedBy(agentID string) ([]string, error) {
	ws, err := ListWheels(WheelFilter{OwnerAgent: agentID})
	if err != nil || agentID == "" {
		return nil, err
	}
	ids := make([]string, len(ws))
	for i, w := range ws {
		ids[i] = w.ID
	}
	return ids, nil
}

// wheelWriteMu serializes wheel writes and draws, so a draw's
// read-decide-write of a cursor sees one consistent wheel.
var wheelWriteMu sync.Mutex

// bumpWheelTx records a change: revision always, bag epoch when reset.
func bumpWheelTx(tx *sql.Tx, id, by string, resetBags bool) error {
	epoch := 0
	if resetBags {
		epoch = 1
	}
	_, err := tx.Exec(`UPDATE wheels SET revision = revision + 1, bag_epoch = bag_epoch + ?, updated_at = ?, updated_by = ? WHERE id = ?`,
		epoch, dbTime(time.Now()), by, id)
	return err
}

// UpdateWheel applies p to the wheel at revision (ErrWheelRevision when it
// has moved on). A mode change, a removed entry or a changed weight resets
// every recipient's bag; renames, text edits and added entries do not.
func UpdateWheel(id string, revision int64, p WheelPatch) (*Wheel, error) {
	wheelWriteMu.Lock()
	defer wheelWriteMu.Unlock()
	d, err := Open()
	if err != nil {
		return nil, err
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	w, err := getWheelTx(tx, id)
	if err != nil {
		return nil, err
	}
	if w.Revision != revision {
		return nil, ErrWheelRevision
	}
	reset := false
	set := func(col string, v any) error {
		_, err := tx.Exec(`UPDATE wheels SET `+col+` = ? WHERE id = ?`, v, w.ID)
		if isUniqueConstraintErr(err) {
			return ErrWheelExists
		}
		return err
	}
	if p.Name != nil {
		if err := validateWheelName(*p.Name); err != nil {
			return nil, err
		}
		if err := set("name", *p.Name); err != nil {
			return nil, err
		}
	}
	if p.Description != nil {
		if len(*p.Description) > MaxWheelDescLen {
			return nil, wheelInvalid("description is longer than %d bytes", MaxWheelDescLen)
		}
		if err := set("description", *p.Description); err != nil {
			return nil, err
		}
	}
	if p.Mode != nil && *p.Mode != w.Mode {
		if !validWheelMode(*p.Mode) {
			return nil, wheelInvalid("unknown wheel mode %q (weighted or bag)", *p.Mode)
		}
		if err := set("mode", *p.Mode); err != nil {
			return nil, err
		}
		reset = true
	}
	if p.NoRepeat != nil {
		if err := set("no_repeat", *p.NoRepeat); err != nil {
			return nil, err
		}
	}
	if p.Enabled != nil {
		if err := set("enabled", *p.Enabled); err != nil {
			return nil, err
		}
	}
	if p.GroupID != nil {
		if err := set("group_id", nullableGroup(*p.GroupID)); err != nil {
			return nil, err
		}
	}
	if p.Entries != nil {
		changed, err := replaceWheelEntriesTx(tx, w, *p.Entries)
		if err != nil {
			return nil, err
		}
		reset = reset || changed
	}
	if err := bumpWheelTx(tx, w.ID, p.By, reset); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return GetWheel(w.ID)
}

// replaceWheelEntriesTx stores entries as the wheel's whole list, and
// reports whether the change resets bags (an entry removed or reweighted).
func replaceWheelEntriesTx(tx *sql.Tx, w *Wheel, entries []WheelEntryInput) (bool, error) {
	if len(entries) > MaxWheelEntries {
		return false, ErrWheelTooManyEntries
	}
	old := map[int64]WheelEntry{}
	for _, e := range w.Entries {
		old[e.ID] = e
	}
	kept := map[int64]bool{}
	reset := false
	now := time.Now()
	for i, in := range entries {
		if err := ValidateWheelEntry(in); err != nil {
			return false, err
		}
		if in.ID == 0 {
			if _, err := insertWheelEntryTx(tx, w.ID, i, in, now); err != nil {
				return false, err
			}
			continue
		}
		prev, ok := old[in.ID]
		if !ok || kept[in.ID] {
			return false, fmt.Errorf("entry %d is not on this wheel: %w", in.ID, ErrWheelEntryNotFound)
		}
		kept[in.ID] = true
		weight := prev.Weight
		if in.Weight != nil {
			weight = *in.Weight
		}
		reset = reset || weight != prev.Weight
		if _, err := tx.Exec(`UPDATE wheel_entries SET position = ?, text = ?, subject = ?, weight = ? WHERE id = ?`,
			i, in.Text, in.Subject, weight, in.ID); err != nil {
			return false, err
		}
	}
	for id := range old {
		if !kept[id] {
			if _, err := tx.Exec(`DELETE FROM wheel_entries WHERE id = ?`, id); err != nil {
				return false, err
			}
			reset = true
		}
	}
	return reset, nil
}

// AddWheelEntry appends an entry. It bumps the revision but keeps every
// bag: the engine shuffles the new entry's slips into each one.
func AddWheelEntry(id string, in WheelEntryInput, by string) (*Wheel, int64, error) {
	if err := ValidateWheelEntry(in); err != nil {
		return nil, 0, err
	}
	wheelWriteMu.Lock()
	defer wheelWriteMu.Unlock()
	d, err := Open()
	if err != nil {
		return nil, 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	w, err := getWheelTx(tx, id)
	if err != nil {
		return nil, 0, err
	}
	if len(w.Entries) >= MaxWheelEntries {
		return nil, 0, ErrWheelTooManyEntries
	}
	pos := 0
	for _, e := range w.Entries {
		pos = max(pos, e.Position+1)
	}
	entryID, err := insertWheelEntryTx(tx, w.ID, pos, in, time.Now())
	if err != nil {
		return nil, 0, err
	}
	if err := bumpWheelTx(tx, w.ID, by, false); err != nil {
		return nil, 0, err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	w, err = GetWheel(w.ID)
	return w, entryID, err
}

// RemoveWheelEntry deletes one entry; that resets every bag.
func RemoveWheelEntry(id string, entryID int64, by string) (*Wheel, error) {
	wheelWriteMu.Lock()
	defer wheelWriteMu.Unlock()
	d, err := Open()
	if err != nil {
		return nil, err
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	w, err := getWheelTx(tx, id)
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec(`DELETE FROM wheel_entries WHERE id = ? AND wheel_id = ?`, entryID, w.ID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrWheelEntryNotFound
	}
	if err := bumpWheelTx(tx, w.ID, by, true); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return GetWheel(w.ID)
}

// DeleteWheel deletes a wheel nothing draws from. revision 0 skips the CAS.
// Its draw log stays.
func DeleteWheel(id string, revision int64) error {
	users, err := WheelUsers(id)
	if err != nil {
		return err
	}
	if len(users) > 0 {
		return &WheelInUseError{Users: users}
	}
	wheelWriteMu.Lock()
	defer wheelWriteMu.Unlock()
	d, err := Open()
	if err != nil {
		return err
	}
	q, args := `DELETE FROM wheels WHERE id = ?`, []any{id}
	if revision > 0 {
		q += ` AND revision = ?`
		args = append(args, revision)
	}
	res, err := d.Exec(q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := GetWheel(id); err != nil {
			return err
		}
		return ErrWheelRevision
	}
	return nil
}

// DeleteWheelsOwnedBy deletes an agent's own wheels (its retirement takes
// them), skipping and returning the ones something still draws from.
func DeleteWheelsOwnedBy(agentID string) (deleted []Wheel, inUse []Wheel, err error) {
	ws, err := ListWheels(WheelFilter{OwnerAgent: agentID})
	if err != nil || agentID == "" {
		return nil, nil, err
	}
	for _, w := range ws {
		err := DeleteWheel(w.ID, 0)
		var used *WheelInUseError
		switch {
		case errors.As(err, &used):
			inUse = append(inUse, w)
		case err != nil && !errors.Is(err, ErrWheelNotFound):
			return deleted, inUse, err
		case err == nil:
			deleted = append(deleted, w)
		}
	}
	return deleted, inUse, nil
}

func engineEntries(es []WheelEntry) []wheel.Entry {
	out := make([]wheel.Entry, len(es))
	for i, e := range es {
		out[i] = wheel.Entry{ID: e.ID, Weight: e.Weight}
	}
	return out
}

func wheelCursorTx(q wheelQueryer, wheelID, recipient string) (wheel.Cursor, error) {
	var c wheel.Cursor
	var bag string
	err := q.QueryRow(`SELECT bag_epoch, seen_entry_id, bag_json, last_entry_id FROM wheel_cursors WHERE wheel_id = ? AND recipient = ?`,
		wheelID, recipient).Scan(&c.Epoch, &c.SeenEntryID, &bag, &c.LastEntryID)
	if errors.Is(err, sql.ErrNoRows) {
		return wheel.Cursor{}, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(bag), &c.Bag); err != nil {
		return wheel.Cursor{}, nil // an unreadable bag is dealt afresh
	}
	return c, nil
}

func entryByID(es []WheelEntry, id int64) WheelEntry {
	for _, e := range es {
		if e.ID == id {
			return e
		}
	}
	return WheelEntry{}
}

// DrawWheel draws one entry for recipient (an agent id; "" for a draw with
// no recipient), stores the recipient's cursor and logs the draw. It refuses
// a disabled wheel.
func DrawWheel(id, recipient, source, sourceID string, r wheel.Rand) (WheelEntry, int64, error) {
	wheelWriteMu.Lock()
	defer wheelWriteMu.Unlock()
	d, err := Open()
	if err != nil {
		return WheelEntry{}, 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return WheelEntry{}, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	w, err := getWheelTx(tx, id)
	if err != nil {
		return WheelEntry{}, 0, err
	}
	if !w.Enabled {
		return WheelEntry{}, 0, ErrWheelDisabled
	}
	cur, err := wheelCursorTx(tx, w.ID, recipient)
	if err != nil {
		return WheelEntry{}, 0, err
	}
	entryID, err := wheel.Draw(w.Mode, w.NoRepeat, w.BagEpoch, engineEntries(w.Entries), &cur, r)
	if err != nil {
		return WheelEntry{}, 0, err
	}
	bag, err := json.Marshal(cur.Bag)
	if err != nil {
		return WheelEntry{}, 0, err
	}
	if cur.Bag == nil {
		bag = []byte("[]")
	}
	if _, err := tx.Exec(`INSERT INTO wheel_cursors (wheel_id, recipient, bag_epoch, seen_entry_id, bag_json, last_entry_id) VALUES (?, ?, ?, ?, ?, ?)
 ON CONFLICT(wheel_id, recipient) DO UPDATE SET bag_epoch = excluded.bag_epoch, seen_entry_id = excluded.seen_entry_id,
 bag_json = excluded.bag_json, last_entry_id = excluded.last_entry_id`,
		w.ID, recipient, cur.Epoch, cur.SeenEntryID, string(bag), cur.LastEntryID); err != nil {
		return WheelEntry{}, 0, err
	}
	e := entryByID(w.Entries, entryID)
	res, err := tx.Exec(`INSERT INTO wheel_draws (wheel_id, wheel_name, entry_id, entry_text, subject, revision, recipient, source, source_id, drawn_at)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, w.ID, w.Name, e.ID, e.Text, e.Subject, w.Revision, recipient, source, sourceID, dbTime(time.Now()))
	if err != nil {
		return WheelEntry{}, 0, err
	}
	drawID, err := res.LastInsertId()
	if err != nil {
		return WheelEntry{}, 0, err
	}
	if err := tx.Commit(); err != nil {
		return WheelEntry{}, 0, err
	}
	return e, drawID, nil
}

// PreviewWheel simulates n draws for recipient from its current state and
// stores nothing. It previews a disabled wheel too.
func PreviewWheel(id, recipient string, n int, r wheel.Rand) ([]WheelEntry, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	w, err := getWheelTx(d, id)
	if err != nil {
		return nil, err
	}
	cur, err := wheelCursorTx(d, w.ID, recipient)
	if err != nil {
		return nil, err
	}
	ids, err := wheel.Preview(w.Mode, w.NoRepeat, w.BagEpoch, engineEntries(w.Entries), cur, n, r)
	if err != nil {
		return nil, err
	}
	out := make([]WheelEntry, len(ids))
	for i, id := range ids {
		out[i] = entryByID(w.Entries, id)
	}
	return out, nil
}

// WheelDraw is one logged draw. The entry's text is kept as drawn.
type WheelDraw struct {
	ID        int64
	WheelID   string
	WheelName string
	EntryID   int64
	EntryText string
	Subject   string
	Revision  int64
	Recipient string
	Source    string
	SourceID  string
	MessageID int64 // 0 = none (yet)
	DrawnAt   time.Time
}

// SetWheelDrawMessage records the message a draw went out in.
func SetWheelDrawMessage(drawID, messageID int64) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE wheel_draws SET message_id = ? WHERE id = ?`, messageID, drawID)
	return err
}

// WheelDrawFilter narrows ListWheelDraws. Zero values do not filter.
type WheelDrawFilter struct {
	WheelID    string
	MessageIDs []int64
	Recipient  string
	Source     string   // cron, trigger or manual
	SourceIDs  []string // cron: <job id>/<run id>; trigger: <firing id>/<action index>
	Limit      int      // default 50, at most 500
}

// ListWheelDraws lists logged draws, newest first.
func ListWheelDraws(f WheelDrawFilter) ([]WheelDraw, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	q := `SELECT id, wheel_id, wheel_name, entry_id, entry_text, subject, revision, recipient, source, source_id, COALESCE(message_id, 0), drawn_at FROM wheel_draws WHERE 1=1`
	var args []any
	if f.WheelID != "" {
		q += ` AND wheel_id = ?`
		args = append(args, f.WheelID)
	}
	if f.Recipient != "" {
		q += ` AND recipient = ?`
		args = append(args, f.Recipient)
	}
	if f.Source != "" {
		q += ` AND source = ?`
		args = append(args, f.Source)
	}
	if len(f.SourceIDs) > 0 {
		q += ` AND source_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(f.SourceIDs)), ",") + `)`
		for _, id := range f.SourceIDs {
			args = append(args, id)
		}
	}
	if len(f.MessageIDs) > 0 {
		q += ` AND message_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(f.MessageIDs)), ",") + `)`
		for _, id := range f.MessageIDs {
			args = append(args, id)
		}
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 500)
	rows, err := d.Query(q+` ORDER BY id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []WheelDraw{}
	for rows.Next() {
		var w WheelDraw
		var at dbTimestamp
		if err := rows.Scan(&w.ID, &w.WheelID, &w.WheelName, &w.EntryID, &w.EntryText, &w.Subject, &w.Revision,
			&w.Recipient, &w.Source, &w.SourceID, &w.MessageID, &at); err != nil {
			return nil, err
		}
		w.DrawnAt = at.Time()
		out = append(out, w)
	}
	return out, rows.Err()
}
