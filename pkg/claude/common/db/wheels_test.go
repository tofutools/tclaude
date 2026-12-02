package db

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// firstRand always takes the first candidate.
type firstRand struct{}

func (firstRand) IntN(int) int { return 0 }

func weight(n int) *int { return &n }

func TestWheelStoreCRUDAndCAS(t *testing.T) {
	setupTestDB(t)
	w, err := CreateWheel(WheelSpec{Name: "lessons", Mode: "bag", Enabled: true, By: "operator",
		Entries: []WheelEntryInput{{Text: "a"}, {Text: "b", Weight: weight(0)}}})
	require.NoError(t, err)
	require.Equal(t, int64(1), w.Revision)
	require.Len(t, w.Entries, 2)
	require.Equal(t, DefaultWheelWeight, w.Entries[0].Weight)

	_, err = CreateWheel(WheelSpec{Name: "lessons", Enabled: true})
	require.ErrorIs(t, err, ErrWheelExists, "names are unique per owner")

	name := "lessons learned"
	_, err = UpdateWheel(w.ID, 0, WheelPatch{Name: &name})
	require.ErrorIs(t, err, ErrWheelRevision)
	w2, err := UpdateWheel(w.ID, 1, WheelPatch{Name: &name})
	require.NoError(t, err)
	require.Equal(t, int64(2), w2.Revision)
	require.Equal(t, w.BagEpoch, w2.BagEpoch, "a rename keeps the bags")

	require.NoError(t, DeleteWheel(w.ID, 2))
	_, err = GetWheel(w.ID)
	require.ErrorIs(t, err, ErrWheelNotFound)
}

func TestWheelBagResetsOnlyOnUnfairChanges(t *testing.T) {
	setupTestDB(t)
	w, err := CreateWheel(WheelSpec{Name: "m", Mode: "bag", Enabled: true,
		Entries: []WheelEntryInput{{Text: "a", Weight: weight(10)}, {Text: "b", Weight: weight(10)}}})
	require.NoError(t, err)
	epoch := w.BagEpoch

	w, _, err = AddWheelEntry(w.ID, WheelEntryInput{Text: "c", Weight: weight(10)}, "agt_x")
	require.NoError(t, err)
	require.Equal(t, epoch, w.BagEpoch, "an append keeps the bags")

	es := []WheelEntryInput{{ID: w.Entries[0].ID, Text: "a!"}, {ID: w.Entries[1].ID, Text: "b"}, {ID: w.Entries[2].ID, Text: "c"}}
	w, err = UpdateWheel(w.ID, w.Revision, WheelPatch{Entries: &es})
	require.NoError(t, err)
	require.Equal(t, epoch, w.BagEpoch, "a text edit keeps the bags")

	es[0].Weight = weight(20)
	w, err = UpdateWheel(w.ID, w.Revision, WheelPatch{Entries: &es})
	require.NoError(t, err)
	require.Equal(t, epoch+1, w.BagEpoch, "a weight change resets them")

	w, err = RemoveWheelEntry(w.ID, w.Entries[2].ID, "operator")
	require.NoError(t, err)
	require.Equal(t, epoch+2, w.BagEpoch, "a removal resets them")
}

func TestWheelDrawKeepsABagPerRecipientAndLogs(t *testing.T) {
	setupTestDB(t)
	w, err := CreateWheel(WheelSpec{Name: "m", Mode: "bag", Enabled: true,
		Entries: []WheelEntryInput{{Text: "a", Weight: weight(10)}, {Text: "b", Weight: weight(10)}}})
	require.NoError(t, err)
	draw := func(recipient string) string {
		e, _, err := DrawWheel(w.ID, recipient, WheelSourceManual, "", firstRand{})
		require.NoError(t, err)
		return e.Text
	}
	require.Equal(t, "a", draw("agt_1"))
	require.Equal(t, "b", draw("agt_1"), "a is out of agt_1's bag")
	require.Equal(t, "a", draw("agt_2"), "agt_2 has its own bag")

	// An append is shuffled into agt_1's next round without dealing afresh.
	_, _, err = AddWheelEntry(w.ID, WheelEntryInput{Text: "c", Weight: weight(10)}, "agt_1")
	require.NoError(t, err)
	require.Equal(t, "b", draw("agt_2"), "agt_2's bag was [b], now [b c]")
	require.Equal(t, "c", draw("agt_2"), "the appended entry is in the same round")
	require.Equal(t, "a", draw("agt_2"), "then a new round")

	_, drawID, err := DrawWheel(w.ID, "agt_1", WheelSourceCron, "job-9", firstRand{})
	require.NoError(t, err)
	require.NoError(t, SetWheelDrawMessage(drawID, 77))
	log, err := ListWheelDraws(WheelDrawFilter{MessageIDs: []int64{77}})
	require.NoError(t, err)
	require.Len(t, log, 1)
	require.Equal(t, WheelSourceCron, log[0].Source)
	require.Equal(t, "job-9", log[0].SourceID)
	require.Equal(t, "agt_1", log[0].Recipient)
	bySource, err := ListWheelDraws(WheelDrawFilter{Source: WheelSourceCron, SourceIDs: []string{"job-9", "other"}})
	require.NoError(t, err)
	require.Len(t, bySource, 1)
	require.Equal(t, drawID, bySource[0].ID)

	off := false
	_, err = UpdateWheel(w.ID, mustWheel(t, w.ID).Revision, WheelPatch{Enabled: &off})
	require.NoError(t, err)
	_, _, err = DrawWheel(w.ID, "agt_1", WheelSourceCron, "", firstRand{})
	require.ErrorIs(t, err, ErrWheelDisabled)
}

func mustWheel(t *testing.T, id string) *Wheel {
	t.Helper()
	w, err := GetWheel(id)
	require.NoError(t, err)
	return w
}

func TestWheelDeleteRefusedWhileInUse(t *testing.T) {
	setupTestDB(t)
	w, err := CreateWheel(WheelSpec{Name: "m", Enabled: true})
	require.NoError(t, err)
	t.Cleanup(RegisterWheelUsers(func(id string) ([]WheelUser, error) {
		if id == w.ID {
			return []WheelUser{{Kind: "cron", ID: "j1", Name: "daily"}}, nil
		}
		return nil, nil
	}))
	err = DeleteWheel(w.ID, 0)
	var used *WheelInUseError
	require.ErrorAs(t, err, &used)
	require.Equal(t, "j1", used.Users[0].ID)
}
