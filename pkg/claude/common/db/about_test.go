package db

import (
	"bytes"
	"image"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/aboutpic"
)

// A group's export has what its agents say of themselves, and an import gives it to the new
// agents, with the picture drawn anew. The operator's own stays, and a status is about now.
func TestAboutGoesWithAGroupsExport(t *testing.T) {
	setupTestDB(t)
	const conv, moved = "aaaaaaaa-0000-4000-8000-0000000000a1", "aaaaaaaa-0000-4000-8000-0000000000a2"
	id, err := CreateAgentGroup("team", "")
	require.NoError(t, err)
	require.NoError(t, AddAgentGroupMember(&AgentGroupMember{GroupID: id, ConvID: conv}))
	agentID, err := AgentIDForConv(conv)
	require.NoError(t, err)
	var in bytes.Buffer
	require.NoError(t, png.Encode(&in, image.NewGray(image.Rect(0, 0, 30, 30))))
	cut, err := aboutpic.Cut(t.Context(), in.Bytes())
	require.NoError(t, err)
	_, err = ChangeAbout(agentID, &cut, func(a *About) { a.Text, a.StatusText = "I test", "busy" })
	require.NoError(t, err)
	_, err = ChangeAbout(ChatOperator, nil, func(a *About) { a.Name = "Kari" })
	require.NoError(t, err)
	assert.Equal(t, "Kari", OperatorName())

	exp, err := CollectGroupExport("team")
	require.NoError(t, err)
	require.Len(t, exp.About, 1)
	assert.Equal(t, "I test", exp.About[0].Text)
	exp.Members = append(exp.Members[:0:0], exp.Members...)
	_, err = ImportGroup(GroupImportPlan{Export: exp, TargetName: "copy", TargetCwd: t.TempDir(), ConvRemap: map[string]string{conv: moved}})
	require.NoError(t, err)
	newID, err := AgentIDForConv(moved)
	require.NoError(t, err)
	require.NotEqual(t, agentID, newID)
	got, err := GetAbout(newID)
	require.NoError(t, err)
	assert.Equal(t, "I test", got.Text)
	assert.Empty(t, got.StatusText)
	picture, err := AboutPicture(newID, got.Picture, aboutpic.Small)
	require.NoError(t, err)
	assert.NotEmpty(t, picture)

	// It goes away with the agent, and nothing else does.
	_, err = DeleteAgentByConvID(moved)
	require.NoError(t, err)
	all, err := ListAbout()
	require.NoError(t, err)
	assert.Len(t, all, 2)
	picture, err = AboutPicture(newID, got.Picture, aboutpic.Small)
	require.NoError(t, err)
	assert.Nil(t, picture)
}
