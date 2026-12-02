package wheel

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// seq is a scripted Rand: it returns its values in turn, each taken modulo n.
type seq struct{ vals []int }

func (s *seq) IntN(n int) int {
	v := s.vals[0]
	s.vals = s.vals[1:]
	return v % n
}

func entries(weights ...int) []Entry {
	out := make([]Entry, len(weights))
	for i, w := range weights {
		out[i] = Entry{ID: int64(i + 1), Weight: w}
	}
	return out
}

func TestWeightedPicksByCumulativeWeight(t *testing.T) {
	es := entries(10, 0, 30) // 2 is parked
	var cur Cursor
	for _, c := range []struct {
		n    int
		want int64
	}{{0, 1}, {9, 1}, {10, 3}, {39, 3}} {
		id, err := Draw(ModeWeighted, false, 1, es, &cur, &seq{[]int{c.n}})
		require.NoError(t, err)
		require.Equal(t, c.want, id, "pick %d", c.n)
	}
}

func TestEveryEntryParkedIsEmpty(t *testing.T) {
	var cur Cursor
	_, err := Draw(ModeWeighted, false, 1, entries(0, 0), &cur, &seq{})
	require.ErrorIs(t, err, ErrEmpty)
	_, err = Draw(ModeBag, false, 1, nil, &cur, &seq{})
	require.ErrorIs(t, err, ErrEmpty)
}

func TestNoRepeatSkipsTheLastEntryWhileAnotherIsLive(t *testing.T) {
	es := entries(50, 50)
	cur := Cursor{LastEntryID: 1}
	for _, want := range []int64{2, 1, 2, 1} {
		id, err := Draw(ModeWeighted, true, 1, es, &cur, &seq{[]int{0}})
		require.NoError(t, err)
		require.Equal(t, want, id)
	}
	// One live entry: no-repeat cannot apply.
	cur = Cursor{LastEntryID: 1}
	id, err := Draw(ModeWeighted, true, 1, entries(50, 0), &cur, &seq{[]int{0}})
	require.NoError(t, err)
	require.Equal(t, int64(1), id)
}

func TestBagDealsEveryEntryBeforeRepeating(t *testing.T) {
	es := entries(10, 10, 10)
	var cur Cursor
	r := rand.New(rand.NewPCG(1, 2))
	for round := range 4 {
		var got []int64
		for range 3 {
			id, err := Draw(ModeBag, false, 1, es, &cur, r)
			require.NoError(t, err)
			got = append(got, id)
		}
		slices.Sort(got)
		require.Equal(t, []int64{1, 2, 3}, got, "round %d", round)
	}
}

func TestBagSlipsFollowWeight(t *testing.T) {
	require.Equal(t, []int{0, 1, 1, 5, 10, 10}, []int{Slips(0), Slips(1), Slips(10), Slips(50), Slips(100), Slips(500)})
	var cur Cursor
	counts := map[int64]int{}
	r := rand.New(rand.NewPCG(3, 4))
	for range 12 { // two rounds of 2+4 slips
		id, err := Draw(ModeBag, false, 1, entries(20, 40), &cur, r)
		require.NoError(t, err)
		counts[id]++
	}
	require.Equal(t, map[int64]int{1: 4, 2: 8}, counts)
}

func TestBagShufflesAnAppendedEntryIn(t *testing.T) {
	var cur Cursor
	es := entries(10, 10, 10)
	_, err := Draw(ModeBag, false, 1, es, &cur, &seq{[]int{0}})
	require.NoError(t, err)
	require.Len(t, cur.Bag, 2)
	// An append keeps the epoch: the round goes on, with the new slip in it.
	es = append(es, Entry{ID: 4, Weight: 10})
	id, err := Draw(ModeBag, false, 1, es, &cur, &seq{[]int{2}})
	require.NoError(t, err)
	require.Equal(t, int64(4), id)
	require.Len(t, cur.Bag, 2)
	require.Equal(t, int64(4), cur.SeenEntryID)
}

func TestBagEpochChangeDealsAFreshBag(t *testing.T) {
	var cur Cursor
	es := entries(10, 10, 10)
	_, err := Draw(ModeBag, false, 1, es, &cur, &seq{[]int{0}})
	require.NoError(t, err)
	_, err = Draw(ModeBag, false, 2, es, &cur, &seq{[]int{0}})
	require.NoError(t, err)
	require.Len(t, cur.Bag, 2, "a fresh bag of 3, less the one drawn")
	require.Equal(t, int64(2), cur.Epoch)
}

func TestBagNoRepeatAcrossRounds(t *testing.T) {
	es := entries(10, 10)
	cur := Cursor{Epoch: 1, SeenEntryID: 2, Bag: []int64{1}, LastEntryID: 1}
	// Only the last entry is left: the next round is dealt and 2 is drawn.
	id, err := Draw(ModeBag, true, 1, es, &cur, &seq{[]int{0}})
	require.NoError(t, err)
	require.Equal(t, int64(2), id)
}

func TestPreviewLeavesTheCursorAlone(t *testing.T) {
	cur := Cursor{Epoch: 1, SeenEntryID: 3, Bag: []int64{1, 2, 3}, LastEntryID: 3}
	got, err := Preview(ModeBag, false, 1, entries(10, 10, 10), cur, 3, &seq{[]int{0, 0, 0}})
	require.NoError(t, err)
	require.Equal(t, []int64{1, 2, 3}, got)
	require.Equal(t, []int64{1, 2, 3}, cur.Bag)
}
