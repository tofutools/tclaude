// Package wheel is the draw engine of a wheel of context: it picks one entry
// from a wheel for a recipient. It is pure: the caller loads and stores the
// recipient's cursor and supplies the randomness, so draws are testable.
package wheel

import (
	"errors"
	"slices"
)

// Modes.
const (
	// ModeWeighted draws each time with probability proportional to weight.
	ModeWeighted = "weighted"
	// ModeBag deals every entry before any comes round again: a recipient's
	// bag holds each live entry's slips, and a draw takes one out.
	ModeBag = "bag"
)

// MaxWeight is the largest weight; 0 parks an entry.
const MaxWeight = 100

// ErrEmpty is a draw from a wheel with no entry of weight above 0.
var ErrEmpty = errors.New("the wheel has no live entries (every entry is parked at weight 0, or there are none)")

// Entry is what the engine needs of a wheel entry.
type Entry struct {
	ID     int64
	Weight int
}

// Cursor is one recipient's state on one wheel.
type Cursor struct {
	// Epoch is the wheel's bag epoch the bag was dealt under; a different
	// epoch deals a fresh bag.
	Epoch int64
	// SeenEntryID is the newest entry id the bag accounts for. Entry ids
	// only grow, so a live entry above it was appended since, and its slips
	// are shuffled into the bag rather than dealing a new one.
	SeenEntryID int64
	// Bag is the slips left in this round, one entry id per slip.
	Bag []int64
	// LastEntryID is the entry this recipient drew last (0 for none).
	LastEntryID int64
}

// Rand is the randomness a draw uses: IntN returns a uniform int in [0, n).
// *math/rand/v2.Rand satisfies it.
type Rand interface {
	IntN(n int) int
}

// Slips is how many slips an entry of weight puts in a bag: one per started
// ten weight, so 1..10, and none when parked. A bag keeps the weights'
// proportions to that precision.
func Slips(weight int) int {
	if weight <= 0 {
		return 0
	}
	return (min(weight, MaxWeight) + 9) / 10
}

// Draw picks one entry for the recipient whose state is cur, and updates cur.
// epoch is the wheel's current bag epoch. With noRepeat, the entry drawn last
// is not drawn again straight away while another live entry exists.
func Draw(mode string, noRepeat bool, epoch int64, entries []Entry, cur *Cursor, r Rand) (int64, error) {
	live := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if e.Weight > 0 {
			live = append(live, e)
		}
	}
	if len(live) == 0 {
		return 0, ErrEmpty
	}
	avoid := int64(0)
	if noRepeat && len(live) > 1 {
		avoid = cur.LastEntryID
	}
	var id int64
	if mode == ModeBag {
		id = drawBag(epoch, live, cur, avoid, r)
	} else {
		id = drawWeighted(live, avoid, r)
	}
	cur.LastEntryID = id
	return id, nil
}

func drawWeighted(live []Entry, avoid int64, r Rand) int64 {
	total := 0
	for _, e := range live {
		if e.ID != avoid {
			total += min(e.Weight, MaxWeight)
		}
	}
	n := r.IntN(total)
	for _, e := range live {
		if e.ID == avoid {
			continue
		}
		if n < min(e.Weight, MaxWeight) {
			return e.ID
		}
		n -= min(e.Weight, MaxWeight)
	}
	panic("unreachable: weighted pick past the total")
}

func deal(live []Entry, into []int64) []int64 {
	for _, e := range live {
		for range Slips(e.Weight) {
			into = append(into, e.ID)
		}
	}
	return into
}

func drawBag(epoch int64, live []Entry, cur *Cursor, avoid int64, r Rand) int64 {
	newest := int64(0)
	for _, e := range live {
		newest = max(newest, e.ID)
	}
	if cur.Epoch != epoch {
		cur.Epoch, cur.Bag = epoch, deal(live, nil)
	} else {
		// Shuffle appended entries into the bag, and drop slips of entries
		// that are gone or parked (such a change bumps the epoch, so this
		// is a guard, not the normal path).
		var added []Entry
		for _, e := range live {
			if e.ID > cur.SeenEntryID {
				added = append(added, e)
			}
		}
		cur.Bag = deal(added, slices.DeleteFunc(cur.Bag, func(id int64) bool {
			return !slices.ContainsFunc(live, func(e Entry) bool { return e.ID == id })
		}))
	}
	cur.SeenEntryID = max(cur.SeenEntryID, newest)
	if !slices.ContainsFunc(cur.Bag, func(id int64) bool { return id != avoid }) {
		// The round is spent, or only the entry to avoid is left in it:
		// deal the next round on top.
		cur.Bag = deal(live, cur.Bag)
	}
	var picks []int
	for i, id := range cur.Bag {
		if id != avoid {
			picks = append(picks, i)
		}
	}
	i := picks[r.IntN(len(picks))]
	id := cur.Bag[i]
	cur.Bag = slices.Delete(cur.Bag, i, i+1)
	return id
}

// Preview simulates n draws for a recipient from a copy of cur, leaving cur
// untouched.
func Preview(mode string, noRepeat bool, epoch int64, entries []Entry, cur Cursor, n int, r Rand) ([]int64, error) {
	cur.Bag = slices.Clone(cur.Bag)
	out := make([]int64, 0, n)
	for range n {
		id, err := Draw(mode, noRepeat, epoch, entries, &cur, r)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}
