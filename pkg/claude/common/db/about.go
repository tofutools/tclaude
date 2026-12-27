package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/common/aboutpic"
	"github.com/tofutools/tclaude/pkg/claude/common/emoji"
)

// What an agent or the operator says of themselves (docs/about.md): a picture, a few words, a
// status, and for the operator a name. It belongs to the agent and not to a conversation, so
// that a new life of it keeps all of that; a clone is another agent and starts without.

const (
	AboutNameMax   = 40
	AboutTextMax   = 200
	AboutStatusMax = 60
)

// AboutColors are what an emoji can stand on.
var AboutColors = []string{"red", "blue", "green", "purple", "teal", "brown", "amber", "grey"}

// About is that of one participant. All of it can be empty.
type About struct {
	// Participant is an agent id or ChatOperator.
	Participant string
	// Name is the operator's own. An agent has its title.
	Name string
	Text string
	// Emoji on Color is a picture without an image. Never both it and Picture.
	Emoji, Color string
	// Picture names the image that is there now: another image, another name.
	Picture                 string
	StatusEmoji, StatusText string
	// StatusUntil is when the status ends, zero for one without an end.
	StatusUntil time.Time
	UpdatedAt   time.Time
}

// HasStatus reports whether there is a status at that time.
func (a *About) HasStatus(at time.Time) bool {
	return a.StatusEmoji+a.StatusText != "" && (a.StatusUntil.IsZero() || at.Before(a.StatusUntil))
}

// AboutInvalidError is a refusal of what somebody wants to say of themselves.
type AboutInvalidError struct{ message string }

func (e *AboutInvalidError) Error() string { return e.message }

func aboutInvalid(format string, args ...any) error {
	return &AboutInvalidError{fmt.Sprintf(format, args...)}
}

// aboutLine is s as one line of plain text: without control signs, and without those that
// turn the direction of what stands beside it or cannot be seen.
func aboutLine(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case r == '\u200d': // inside of emojis
			return r
		case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))), " ")
}

var (
	operatorNamePattern  = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{M}\p{N} ._'’-]*$`)
	operatorNameReserved = []string{ChatEveryone, ChatSteward, "everyone", "here", "me", "you"}
)

// clean puts what is said into its stored form, or refuses it.
func (a *About) clean() error {
	a.Name, a.Text, a.StatusText = aboutLine(a.Name), aboutLine(a.Text), aboutLine(a.StatusText)
	for _, one := range []struct {
		what, text string
		most       int
	}{{"the name", a.Name, AboutNameMax}, {"the text about you", a.Text, AboutTextMax}, {"the status", a.StatusText, AboutStatusMax}} {
		if n := utf8.RuneCountInString(one.text); n > one.most {
			return aboutInvalid("%s has %d characters; the most is %d", one.what, n, one.most)
		}
	}
	lower := strings.ToLower(a.Name)
	switch {
	case a.Name == "":
	case a.Participant != ChatOperator:
		return aboutInvalid("an agent's name is its title: tclaude agent rename")
	case lower == ChatOperator:
		a.Name = ""
	case !operatorNamePattern.MatchString(a.Name):
		return aboutInvalid("the name may have letters, digits, spaces and . _ ' -, and begins with a letter or a digit")
	case strings.HasPrefix(lower, "agt_") || slices.Contains(operatorNameReserved, lower):
		return aboutInvalid("%q means something else in the chat; take another name", a.Name)
	}
	for _, e := range []*string{&a.Emoji, &a.StatusEmoji} {
		if *e = strings.TrimSpace(*e); *e == "" {
			continue
		}
		found, ok := emoji.Find(*e)
		if !ok {
			return aboutInvalid("give one emoji, as 🦊, or its name, as fox_face")
		}
		*e = found
	}
	if a.Color != "" && !slices.Contains(AboutColors, a.Color) {
		return aboutInvalid("the colour is one of %s", strings.Join(AboutColors, ", "))
	}
	if a.Emoji != "" {
		a.Picture = ""
		if a.Color == "" {
			a.Color = AboutColors[1]
		}
	} else if a.Color != "" {
		return aboutInvalid("a colour stands behind an emoji: give one too")
	}
	if a.StatusEmoji+a.StatusText == "" {
		a.StatusUntil = time.Time{}
	}
	return nil
}

const aboutSelect = `SELECT participant, name, about, emoji, color, picture, status_emoji, status_text, status_until, updated_at FROM participant_about`

func scanAbout(s rowScanner) (a *About, err error) {
	a = &About{}
	var until, updated dbTimestamp
	err = s.Scan(&a.Participant, &a.Name, &a.Text, &a.Emoji, &a.Color, &a.Picture, &a.StatusEmoji, &a.StatusText, &until, &updated)
	a.StatusUntil, a.UpdatedAt = until.Time(), updated.Time()
	return a, err
}

// GetAbout returns what a participant says of themselves, never nil without an error.
func GetAbout(participant string) (*About, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return getAbout(d, participant)
}

func getAbout(q interface {
	QueryRow(query string, args ...any) *sql.Row
}, participant string) (*About, error) {
	a, err := scanAbout(q.QueryRow(aboutSelect+` WHERE participant = ?`, participant))
	if errors.Is(err, sql.ErrNoRows) {
		return &About{Participant: participant}, nil
	}
	return a, err
}

// ListAbout returns all that somebody says of themselves, by participant.
func ListAbout() (map[string]*About, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	list, err := queryRows(d, scanAbout, aboutSelect)
	out := map[string]*About{}
	for _, a := range list {
		out[a.Participant] = a
	}
	return out, err
}

// OperatorName is what the operator calls themselves, "" while they have not said. A failed
// read is "" too: they are the operator then.
func OperatorName() string {
	d, err := Open()
	if err != nil {
		return ""
	}
	operatorName.Lock()
	defer operatorName.Unlock()
	if operatorName.of != d {
		var name string
		if err := d.QueryRow(`SELECT name FROM participant_about WHERE participant = ?`, ChatOperator).Scan(&name); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ""
		}
		operatorName.of, operatorName.name = d, name
	}
	return operatorName.name
}

// operatorName keeps the name between changes: it is asked for at every name in the chat.
// Only the daemon changes it. of is the database it was read from.
var operatorName struct {
	sync.Mutex
	of   *sql.DB
	name string
}

// ChangeAbout changes what a participant says of themselves. picture is a new image, nil for
// none; change can take the image that is there away by emptying Picture.
func ChangeAbout(participant string, picture *aboutpic.Pictures, change func(*About)) (*About, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	a, err := changeAboutTx(tx, participant, picture, change)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	operatorName.Lock()
	operatorName.of = nil
	operatorName.Unlock()
	chatChanged()
	return a, nil
}

func changeAboutTx(tx *sql.Tx, participant string, picture *aboutpic.Pictures, change func(*About)) (*About, error) {
	if err := chatHere(participant); err != nil {
		return nil, err
	}
	a, err := getAbout(tx, participant)
	if err != nil {
		return nil, err
	}
	change(a)
	if picture != nil {
		sum := sha256.Sum256(picture.Large)
		a.Emoji, a.Color, a.Picture = "", "", hex.EncodeToString(sum[:8])
	}
	if err := a.clean(); err != nil {
		return nil, err
	}
	a.UpdatedAt = time.Now()
	var agentID, until any
	if participant != ChatOperator {
		agentID = participant
	}
	if !a.StatusUntil.IsZero() {
		until = dbTime(a.StatusUntil)
	}
	if _, err := tx.Exec(`INSERT INTO participant_about (participant, agent_id, name, about, emoji, color, picture, status_emoji, status_text, status_until, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (participant) DO UPDATE SET name = excluded.name, about = excluded.about, emoji = excluded.emoji, color = excluded.color, picture = excluded.picture,
			status_emoji = excluded.status_emoji, status_text = excluded.status_text, status_until = excluded.status_until, updated_at = excluded.updated_at`,
		participant, agentID, a.Name, a.Text, a.Emoji, a.Color, a.Picture, a.StatusEmoji, a.StatusText, until, dbTime(a.UpdatedAt)); err != nil {
		return nil, err
	}
	if picture != nil || a.Picture == "" {
		if _, err := tx.Exec(`DELETE FROM participant_pictures WHERE participant = ?`, participant); err != nil {
			return nil, err
		}
	}
	if picture != nil {
		for size, png := range map[int][]byte{aboutpic.Small: picture.Small, aboutpic.Large: picture.Large} {
			if _, err := tx.Exec(`INSERT INTO participant_pictures (participant, size, png) VALUES (?, ?, ?)`, participant, size, png); err != nil {
				return nil, err
			}
		}
	}
	return a, nil
}

// AboutPicture returns the image of a participant at one of aboutpic's sizes, and nil when
// there is none, or another one than version by now.
func AboutPicture(participant, version string, size int) ([]byte, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	var png []byte
	err = d.QueryRow(`SELECT i.png FROM participant_pictures i JOIN participant_about a USING (participant)
		WHERE i.participant = ? AND i.size = ? AND a.picture = ?`, participant, size, version).Scan(&png)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return png, err
}
