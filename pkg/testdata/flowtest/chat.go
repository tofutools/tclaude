package flowtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type ChatAbsentAnswer struct {
	ID         string   `json:"id"`
	Unresolved []string `json:"unresolved"`
	Mentioned  []struct {
		ID string `json:"id"`
	} `json:"mentioned"`
	Absent []struct {
		ID   string   `json:"id"`
		Name string   `json:"name"`
		May  []string `json:"may"`
	} `json:"absent"`
}

// May is what the author may do for each that is absent, by name.
func (a ChatAbsentAnswer) May() map[string]string {
	out := map[string]string{}
	for _, one := range a.Absent {
		out[one.Name] = strings.Join(one.May, " ")
	}
	return out
}

func (h *ChatFlow) Naming(conv, method, path string, body map[string]any) (out ChatAbsentAnswer) {
	h.T.Helper()
	rec := h.Call(conv, method, path, body)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (h *ChatFlow) LetIn(conv, path, channel, who, post string) int {
	return h.Call(conv, http.MethodPost, "/v1/chat/"+path, map[string]any{"channel": channel, "agent": who, "post": post}).Code
}

// ToldOf counts the agent's messages with the post's text.
func (h *ChatFlow) ToldOf(conv, text string) (n int) {
	h.T.Helper()
	for _, m := range InboxOf(h.T, conv) {
		rec := h.Call(conv, http.MethodGet, "/v1/messages/"+fmt.Sprint(m.ID), nil)
		require.Equal(h.T, http.StatusOK, rec.Code)
		if strings.Contains(rec.Body.String(), text) {
			n++
		}
	}
	return n
}

func (h *ChatFlow) SetAdmin(conv, method, channel, who string) (code int, admins int) {
	h.T.Helper()
	path, body := "/v1/chat/admins", any(map[string]any{"channel": channel, "agent": who})
	if method == http.MethodDelete {
		path, body = path+"?"+url.Values{"channel": {channel}, "agent": {who}}.Encode(), nil
	}
	rec := h.Call(conv, method, path, body)
	var out struct {
		Admins int `json:"admins"`
	}
	if rec.Code == http.StatusOK {
		require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return rec.Code, out.Admins
}

type chatChannelNow struct {
	ID             string   `json:"id"`
	Address        string   `json:"address"`
	Admins         []string `json:"admins"`
	Version        int64    `json:"version"`
	MembersVersion int64    `json:"members_version"`
}

// ChannelNow is the channel in the operator's list and at the top of its history, which say
// the same of it.
func (h *ChatFlow) ChannelNow(address string) chatChannelNow {
	h.T.Helper()
	var list struct {
		Channels []chatChannelNow `json:"channels"`
	}
	rec := h.Call("", http.MethodGet, "/v1/chat/channels?along=1", nil)
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &list))
	i := slices.IndexFunc(list.Channels, func(c chatChannelNow) bool { return c.Address == address })
	require.GreaterOrEqual(h.T, i, 0, rec.Body.String())
	var top struct {
		Channel chatChannelNow `json:"channel"`
	}
	rec = h.Call("", http.MethodGet, "/v1/chat/history?channel="+address, nil)
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &top))
	assert.Equal(h.T, list.Channels[i], top.Channel)
	return top.Channel
}

func (h *ChatFlow) Ask(conv, channel, who string) int {
	return h.Call(conv, http.MethodPost, "/v1/chat/invitations", map[string]any{"channel": channel, "agent": who}).Code
}

func (h *ChatFlow) Answer(conv, channel string, join bool) int {
	return h.Call(conv, http.MethodPost, "/v1/chat/invitations/answer", map[string]any{"channel": channel, "join": join}).Code
}

// Pending names who is invited to the channel and has not answered.
func (h *ChatFlow) Pending(channel string) []string {
	h.T.Helper()
	var out struct {
		Pending []struct {
			Name string `json:"name"`
		} `json:"pending"`
	}
	rec := h.Call("", http.MethodGet, "/v1/chat/members?channel="+channel, nil)
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	names := []string{}
	for _, p := range out.Pending {
		names = append(names, p.Name)
	}
	return names
}

// Along gives, by address, how the operator reads each channel of their list
// along; "" is one that they are in.
func (h *ChatFlow) Along(query string) map[string]string {
	h.T.Helper()
	rec := h.Call("", http.MethodGet, "/v1/chat/channels"+query, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Channels []struct {
			Address, Kind, Along string
			Unread               *struct{ Posts int }
		}
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	list := map[string]string{}
	for _, c := range out.Channels {
		if c.Along != "" {
			assert.Nil(h.T, c.Unread, "%s is read along and never marks anything", c.Address)
		}
		if c.Along == "direct" {
			c.Address = "between"
		}
		list[c.Address] = c.Along
	}
	return list
}

// chatListed is a list of channels with how many there are of what grows.
type chatListed struct {
	Channels []struct {
		ID, Name, Kind, Along string
		ReadOnly              bool `json:"read_only"`
	}
	Totals map[string]int
}

// Of gives the names, that of a direct message with its two members in alphabetical order: they
// were added at the same moment, and then their random ids say who comes first.
func (l chatListed) Of(along, kind string) (names []string) {
	for _, c := range l.Channels {
		if c.Along == along && c.Kind == kind {
			members := strings.Split(c.Name, ", ")
			slices.Sort(members)
			names = append(names, strings.Join(members, ", "))
		}
	}
	return names
}

func (h *ChatFlow) Listed(conv, query string) (out chatListed) {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/channels?"+query, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

type ChatChoicePost struct {
	ID      string
	Body    string
	Version int64
	Choices *struct {
		Options   []struct{ Label, Description string }
		Multi     bool
		Recommend int
		Asked     string
		CanPick   bool `json:"can_pick"`
		Picked    []int
		PickedBy  string `json:"picked_by"`
		Answer    string
	}
	Pick *struct {
		Question string
		Options  []int
		Labels   []string
		Was      []string
		Words    string
	}
}

type chatChoiceThread struct {
	First   ChatChoicePost
	Replies []ChatChoicePost
}

func (h *ChatFlow) ChoiceThread(conv, id string) chatChoiceThread {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/threads?post="+id, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out chatChoiceThread
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (h *ChatFlow) SendCode(conv string, body map[string]any) int {
	h.T.Helper()
	return h.Call(conv, http.MethodPost, "/v1/chat/posts", body).Code
}

var BlueOrGreen = []map[string]any{{"label": "Blue", "description": "as now"}, {"label": "Green"}}

func (h *ChatFlow) AskColour(conv, who string) ChatSent {
	h.T.Helper()
	return h.Send(conv, map[string]any{"channel": "ch:alpha", "body": "Which colour?", "ask": who, "options": BlueOrGreen, "recommend": 2})
}

type chatDirectRow struct {
	ID, Address   string
	Closed, Waits bool
	RecentAt      string `json:"recent_at"`
	LastSeq       int64  `json:"last_seq"`
	Unread        *struct{ Posts, Named int }
}

// DirectRow is the row of the operator's direct message with the agent.
func (h *ChatFlow) DirectRow(conv string) chatDirectRow {
	h.T.Helper()
	address := "dm:" + ChatAgentID(h.T, conv)
	rec := h.Call("", http.MethodGet, "/v1/chat/channels", nil)
	var out struct{ Channels []chatDirectRow }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	for _, c := range out.Channels {
		if c.Address == address {
			return c
		}
	}
	h.T.Fatal("no direct message with " + conv)
	return chatDirectRow{}
}

func (h *ChatFlow) DirectList(body map[string]any) int {
	h.T.Helper()
	return h.Call("", http.MethodPost, "/v1/chat/direct", body).Code
}

// Quiet is how much the operator has not seen in the channel's done threads, by thread.
func (h *ChatFlow) Quiet(address string) map[string]int {
	h.T.Helper()
	var out struct {
		Channels []struct {
			Address string
			Unread  *struct {
				Quiet map[string]struct{ Named int }
			}
		}
	}
	require.NoError(h.T, json.Unmarshal(h.Call("", http.MethodGet, "/v1/chat/channels", nil).Body.Bytes(), &out))
	got := map[string]int{}
	for _, c := range out.Channels {
		if c.Address == address && c.Unread != nil {
			for id, t := range c.Unread.Quiet {
				got[id] = t.Named
			}
		}
	}
	return got
}

func (h *ChatFlow) SetDone(conv, post string, done bool) {
	h.T.Helper()
	rec := h.Call(conv, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": post, "done": done})
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
}

func LinkedMachine(t *testing.T, label, name string) string {
	t.Helper()
	id, err := proto.NewIdentity()
	require.NoError(t, err)
	require.NoError(t, db.TrustFederationPeer(db.FederationPeer{InstanceID: id.ID(), PubKey: id.Pub, Label: label, Name: name}))
	return id.ID()
}

type ChatSentFile struct {
	ID       int64
	Filename string
	URL      string
}

type ChatFileFlow struct {
	*ChatFlow
	Staging, Stored string
}

func NewChatFileFlow(t *testing.T) *ChatFileFlow {
	h := &ChatFileFlow{NewChatFlow(t), t.TempDir(), t.TempDir()}
	t.Cleanup(agentd.SetOperatorMessageAttachmentBasesForTest(h.Staging, h.Stored))
	return h
}

// Upload stages files as the dashboard's upload does.
func (h *ChatFileFlow) Upload(token string, names ...string) {
	h.T.Helper()
	require.NoError(h.T, os.MkdirAll(filepath.Join(h.Staging, token), 0o700))
	for _, name := range names {
		require.NoError(h.T, os.WriteFile(filepath.Join(h.Staging, token, name), []byte("bytes of "+name), 0o600))
	}
}

type ChatTestFile struct{ Name, Data string }

// PostFiles sends a post with files behind it, as the CLI does.
func (h *ChatFileFlow) PostFiles(conv string, body map[string]any, files ...ChatTestFile) *httptest.ResponseRecorder {
	h.T.Helper()
	return h.WithFiles(conv, "/v1/chat/posts", "post", body, files...)
}

// WithFiles sends files behind a first part of that name.
func (h *ChatFileFlow) WithFiles(conv, path, name string, body map[string]any, files ...ChatTestFile) *httptest.ResponseRecorder {
	h.T.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	post, err := json.Marshal(body)
	require.NoError(h.T, err)
	require.NoError(h.T, w.WriteField(name, string(post)))
	for _, f := range files {
		part, err := w.CreateFormFile("files", f.Name)
		require.NoError(h.T, err)
		_, err = part.Write([]byte(f.Data))
		require.NoError(h.T, err)
	}
	require.NoError(h.T, w.Close())
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if conv == "" {
		return testharness.Serve(h.F.Mux, agentd.AsHumanPeer(req))
	}
	return testharness.Serve(h.F.Mux, agentd.AsAgentPeer(req, conv))
}

// SentFiles reads the post and its files from an answer.
func (h *ChatFileFlow) SentFiles(rec *httptest.ResponseRecorder) (post string, files []ChatSentFile) {
	h.T.Helper()
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		ID    string
		Files []ChatSentFile
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.ID, out.Files
}

// InStore counts the files that are stored.
func (h *ChatFileFlow) InStore() (n int) {
	h.T.Helper()
	require.NoError(h.T, filepath.WalkDir(h.Stored, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	}))
	return n
}

type ChatFilteredPage struct {
	Posts []struct {
		ID, Body string
		Seq      int64
		Found    *struct {
			Post  string
			Piece []struct {
				Text  string
				Match bool
			}
		}
	}
	Filter struct {
		Matched, Total int
		HiddenNew      int   `json:"hidden_new"`
		HiddenNewFrom  int64 `json:"hidden_new_from"`
		Whole          bool
	}
	Gone             []string
	Older, Newer     bool
	NextChangedAfter int64 `json:"next_changed_after"`
}

func (p ChatFilteredPage) Texts() []string {
	out := []string{}
	for _, x := range p.Posts {
		text := x.Body
		if x.Found != nil {
			text += " <- "
			for _, piece := range x.Found.Piece {
				if piece.Match {
					text += "[" + piece.Text + "]"
				} else {
					text += piece.Text
				}
			}
		}
		out = append(out, text)
	}
	return out
}

func (h *ChatFlow) Filtered(conv, channel string, q url.Values) (page ChatFilteredPage) {
	h.T.Helper()
	q.Set("channel", channel)
	rec := h.Call(conv, http.MethodGet, "/v1/chat/history?"+q.Encode(), nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &page))
	return page
}

func (h *ChatFlow) SetPostTime(id, at string) {
	h.T.Helper()
	d, err := db.Open()
	require.NoError(h.T, err)
	_, err = d.Exec(`UPDATE chat_posts SET created_at = CAST(strftime('%s', ?) AS INTEGER) * 1000000000 WHERE id = ?`, at, id)
	require.NoError(h.T, err)
}

const (
	ChatAnn = "chat-ann-aaaa-bbbb-cccc-000000000001"
	ChatBob = "chat-bob-aaaa-bbbb-cccc-000000000002"
	ChatEve = "chat-eve-aaaa-bbbb-cccc-000000000003" // in the group beta only
)

type ChatFlow struct {
	T *testing.T
	F *testharness.Flow
}

// NewChatFlow has the group alpha with Ann and Bob, and beta with Eve.
func NewChatFlow(t *testing.T) *ChatFlow {
	f := NewFlow(t)
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(true)}}))
	h := &ChatFlow{t, f}
	f.HaveGroup("alpha")
	f.HaveGroup("beta")
	for conv, group := range map[string]string{ChatAnn: "alpha", ChatBob: "alpha", ChatEve: "beta"} {
		f.HaveConvWithTitle(conv, strings.Split(conv, "-")[1])
		f.HaveMember(group, conv)
	}
	return h
}

// Call sends a request as conv, "" for the operator.
func (h *ChatFlow) Call(conv, method, path string, body any) *httptest.ResponseRecorder {
	req := testharness.JSONRequest(h.T, method, path, body)
	if conv == "" {
		req = agentd.AsHumanPeer(req)
	} else {
		req = agentd.AsAgentPeer(req, conv)
	}
	return testharness.Serve(h.F.Mux, req)
}

func (h *ChatFlow) Post(conv, channel, text string) *httptest.ResponseRecorder {
	return h.Call(conv, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": channel, "body": text})
}

func (h *ChatFlow) MustPost(conv, channel, text string) {
	h.T.Helper()
	rec := h.Post(conv, channel, text)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
}

// History returns the status and the texts of the newest page.
func (h *ChatFlow) History(conv, query string) (int, []string) {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/history?"+query, nil)
	var out struct {
		Posts []struct {
			Body string `json:"body"`
		} `json:"posts"`
	}
	texts := []string{}
	if rec.Code == http.StatusOK {
		require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
		for _, p := range out.Posts {
			texts = append(texts, p.Body)
		}
	}
	return rec.Code, texts
}

func (h *ChatFlow) Channels(conv, query string) []string {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/channels"+query, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Channels []struct {
			Address string `json:"address"`
		} `json:"channels"`
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	addresses := []string{}
	for _, c := range out.Channels {
		addresses = append(addresses, c.Address)
	}
	return addresses
}

// Create makes a channel and returns its id.
func (h *ChatFlow) Create(conv, group, name string) string {
	h.T.Helper()
	rec := h.Call(conv, http.MethodPost, "/v1/chat/channels", map[string]any{"group": group, "name": name})
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		ID string `json:"id"`
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.ID
}

// Cli runs a chat command as conv, "" for the operator.
func (h *ChatFlow) Cli(conv string, args ...string) (stdout, stderr string, rc int) {
	h.T.Helper()
	if conv == "" {
		BridgeAgentClientToMux(h.T, h.F.Mux)
		BridgeRawPostToMux(h.T, h.F.Mux)
	} else {
		BridgeAgentClientToMuxAsAgent(h.T, h.F.Mux, conv)
		bridgeRawPostToMuxWithPeer(h.T, h.F.Mux, func(r *http.Request) *http.Request { return agentd.AsAgentPeer(r, conv) })
	}
	var out, errs bytes.Buffer
	rc = agent.RunChatCLI(args, &out, &errs)
	return out.String(), errs.String(), rc
}

func (h *ChatFlow) Edit(conv, channel string, change map[string]any) int {
	change["channel"] = channel
	return h.Call(conv, http.MethodPatch, "/v1/chat/channels", change).Code
}

// TeamPost is a post as a page shows it.
type TeamPost struct {
	ID         string `json:"id"`
	Thread     string `json:"thread"`
	Author     string `json:"author"`
	AuthorName string `json:"author_name"`
	Body       string `json:"body"`
	DeletedAt  string `json:"deleted_at"`
	State      struct{ Name string }
	Mentions   []struct{ ID, Name string }
}

func (h *ChatFlow) TeamPosts(conv, channel string) []TeamPost {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/history?limit=100&channel="+url.QueryEscape(channel), nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Posts []TeamPost }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Posts
}

func (h *ChatFlow) Export(conv, query string) *httptest.ResponseRecorder {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/groups/team/export?"+query, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	return rec
}

// SetChatMachines switches the chat, and says whether the operator was told of the links there are.
func SetChatMachines(t *testing.T, chat, machines bool) {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	if cfg.Features == nil {
		cfg.Features = &config.FeaturesConfig{}
	}
	cfg.Features.Chat = &chat
	require.NoError(t, config.Save(cfg))
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE federation_group_links SET channels_told = ?`, machines)
	require.NoError(t, err)
}

type chatMailPost struct {
	ID, Thread, Author, Title, Body string
	Cut                             bool
	Earlier                         bool                    `json:"earlier_generation"`
	AlsoTo                          []struct{ Name string } `json:"also_to"`
	Files                           []struct{ Name string }
}

func (h *ChatFlow) Mail(conv string, body map[string]any) *httptest.ResponseRecorder {
	return h.Call(conv, http.MethodPost, "/v1/messages", body)
}

func (h *ChatFlow) SentMail(rec *httptest.ResponseRecorder) string {
	h.T.Helper()
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ ID int64 }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return strconv.FormatInt(out.ID, 10)
}

// Direct returns the direct messages that conv has with the agent called who:
// the posts, or a thread's answers.
func (h *ChatFlow) Direct(conv, who, thread string) []chatMailPost {
	h.T.Helper()
	path, name := "/v1/chat/history?channel=dm:"+who, "posts"
	if thread != "" {
		path, name = "/v1/chat/threads?post="+thread, "replies"
	}
	rec := h.Call(conv, http.MethodGet, path, nil)
	if rec.Code == http.StatusNotFound {
		return nil
	}
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var raw map[string]json.RawMessage
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &raw))
	var out []chatMailPost
	require.NoError(h.T, json.Unmarshal(raw[name], &out))
	return out
}

func InboxOf(t *testing.T, conv string) []*db.AgentMessage {
	t.Helper()
	got, err := db.ListAgentMessagesForConv(conv, 100)
	require.NoError(t, err)
	return got
}

type ChatMailbox struct {
	ID          string `json:"id"`
	Waiting     int    `json:"waiting"`
	Undelivered int    `json:"undelivered"`
	Unprocessed int    `json:"unprocessed"`
	Full        bool   `json:"full"`
	OldestAt    string `json:"oldest_at"`
	Received    int    `json:"received"`
	Read        int    `json:"read"`
	Last        *struct {
		Post  string `json:"post"`
		State string `json:"state"`
	} `json:"last"`
}

func (h *ChatFlow) Mailboxes(query string) []ChatMailbox {
	h.T.Helper()
	rec := h.Call("", http.MethodGet, "/v1/chat/mailboxes"+query, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Mailboxes []ChatMailbox `json:"mailboxes"`
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Mailboxes
}

type chatMarks struct {
	Waiting int
	ForYou  int  `json:"for_you"`
	Clicks  bool `json:"click_opens_thread"`
	Tasks   bool `json:"click_opens_task"`
	Undo    int  `json:"undo_seconds"`
	Folds   bool `json:"fold_long"`
	Formats bool `json:"format_on_phone"`
	Smileys bool `json:"smileys"`
	Unread  struct{ Posts, Named int }
	Groups  map[string]struct{ Posts, Named int }
	Agents  map[string]struct {
		Posts, Named          int
		Channel, Thread, Post string
	}
}

// Marks is the snapshot's part of the chat, nil without one.
func (h *ChatFlow) Marks() *chatMarks {
	h.T.Helper()
	h.T.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(h.T, http.MethodGet, "/api/snapshot", nil))
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Chat *chatMarks }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Chat
}

// Of is an agent's mark as "posts named post thread".
func (m *chatMarks) Of(t *testing.T, conv string) string {
	a, ok := m.Agents[ChatAgentID(t, conv)]
	if !ok {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%d %d %s %s", a.Posts, a.Named, a.Post, a.Thread))
}

type chatUnreadWindow struct {
	Rows []struct {
		Channel     string
		ChannelName string `json:"channel_name"`
		Thread      string
		Post        struct {
			ID, Body   string
			AuthorName string `json:"author_name"`
		}
		New          int
		Named, Waits bool
	}
	Channels []map[string]any
	Main     string
}

func (h *ChatFlow) Window(query string) (out chatUnreadWindow) {
	h.T.Helper()
	rec := h.Call("", http.MethodGet, "/v1/chat/unread?"+query, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (w chatUnreadWindow) Lines() []string {
	out := []string{}
	for _, r := range w.Rows {
		line := fmt.Sprintf("%s: %s %d", r.ChannelName, r.Post.Body, r.New)
		if r.Named {
			line += " named"
		}
		if r.Waits {
			line += " waits"
		}
		out = append(out, line)
	}
	return out
}

type ChatMuteRow struct{ Until, From, Group string }

func (h *ChatFlow) Mute(body map[string]any) int {
	h.T.Helper()
	return h.Call("", http.MethodPost, "/v1/chat/mutes", body).Code
}

func (h *ChatFlow) Unmute(kind, what string) {
	h.T.Helper()
	rec := h.Call("", http.MethodDelete, "/v1/chat/mutes?"+url.Values{kind: {what}}.Encode(), nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
}

// Muted is the channel's mute in the operator's list, nil without one.
func (h *ChatFlow) Muted(address string) *ChatMuteRow {
	h.T.Helper()
	rec := h.Call("", http.MethodGet, "/v1/chat/channels", nil)
	var out struct {
		Channels []struct {
			Address string
			Mute    *ChatMuteRow
		}
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	for _, c := range out.Channels {
		if c.Address == address {
			return c.Mute
		}
	}
	h.T.Fatal("no channel " + address)
	return nil
}

type chatPageView struct {
	Posts []struct {
		Seq     int64  `json:"seq"`
		Body    string `json:"body"`
		LeftOut int    `json:"left_out"`
	} `json:"posts"`
	Replies []struct {
		Seq int64 `json:"seq"`
	} `json:"replies"`
	More         *bool `json:"more"`
	Older, Newer bool
	FirstSeq     int64 `json:"first_seq"`
	LastSeq      int64 `json:"last_seq"`
	Whole        int
}

func (v chatPageView) String() string {
	out := []string{}
	for _, p := range v.Posts {
		out = append(out, fmt.Sprint(p.Seq))
	}
	for _, p := range v.Replies {
		out = append(out, fmt.Sprint(p.Seq))
	}
	side := map[bool]string{true: "+"}
	return side[v.Older] + strings.Join(out, " ") + side[v.Newer]
}

func (h *ChatFlow) Page(conv, path string) (v chatPageView) {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, path, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &v))
	return v
}

type chatMemberRow struct {
	Name   string
	Online bool
	Owner  bool
	State  *struct {
		Status  string
		Waiting int
	}
}

func (h *ChatFlow) MemberRows(conv, channel string) map[string]chatMemberRow {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/members?state=1&channel="+channel, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Members []chatMemberRow }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	rows := map[string]chatMemberRow{}
	for _, m := range out.Members {
		rows[m.Name] = m
	}
	return rows
}

const ChatCat = "chat-cat-aaaa-bbbb-cccc-000000000004"

func (h *ChatFlow) Invite(conv, channel, who string) int {
	return h.Call(conv, http.MethodPost, "/v1/chat/members", map[string]any{"channel": channel, "agent": who}).Code
}

func (h *ChatFlow) Uninvite(conv, channel, who string) int {
	q := url.Values{"channel": {channel}, "agent": {who}}
	return h.Call(conv, http.MethodDelete, "/v1/chat/members?"+q.Encode(), nil).Code
}

func (h *ChatFlow) Private(conv, name string) {
	h.T.Helper()
	rec := h.Call(conv, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": name, "private": true})
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
}

func NewChatFlowWithCat(t *testing.T) *ChatFlow {
	h := NewChatFlow(t)
	h.F.HaveConvWithTitle(ChatCat, "cat")
	h.F.HaveMember("alpha", ChatCat)
	return h
}

// Change sends a change of a thread's state, and returns who proposes it to whom, "done" or
// "open" after it.
func (h *ChatFlow) Change(conv, thread string, body map[string]any) string {
	h.T.Helper()
	body["thread"] = thread
	rec := h.Call(conv, http.MethodPatch, "/v1/chat/threads", body)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	return ProposedState(h.T, rec.Body.Bytes())
}

func ProposedState(t *testing.T, raw []byte) string {
	t.Helper()
	var out struct {
		Done     bool
		Proposed *struct {
			By, To struct{ Name string }
			Post   string
		}
	}
	require.NoError(t, json.Unmarshal(raw, &out))
	switch {
	case out.Done:
		assert.Nil(t, out.Proposed)
		return "done"
	case out.Proposed != nil:
		assert.NotEmpty(t, out.Proposed.Post)
		return out.Proposed.By.Name + " to " + out.Proposed.To.Name
	}
	return "open"
}

// State is the thread's, read anew.
func (h *ChatFlow) State(thread string) string {
	h.T.Helper()
	rec := h.Call("", http.MethodGet, "/v1/chat/threads?post="+thread, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		First struct{ State json.RawMessage }
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	if len(out.First.State) == 0 {
		return "open"
	}
	return ProposedState(h.T, out.First.State)
}

// ToConfirm are the texts of the proposals that wait for conv.
func (h *ChatFlow) ToConfirm(conv string) []string {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/waiting?on=me", nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Confirm []struct{ Proposal struct{ Body string } }
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	texts := []string{}
	for _, c := range out.Confirm {
		texts = append(texts, c.Proposal.Body)
	}
	return texts
}

type chatAskedView struct {
	Words      bool
	CanEnd     bool `json:"can_end"`
	CanReopen  bool `json:"can_reopen"`
	CanDismiss bool `json:"can_dismiss"`
	Ended      *struct {
		By  struct{ ID, Name string }
		How string
		Why string
	}
}

func (h *ChatFlow) Asked(conv, thread, id string) (chatAskedView, []string) {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/threads?post="+thread, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	type post struct {
		ID, Body string
		Question *chatAskedView
	}
	var out struct {
		First   post
		Replies []post
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	var view chatAskedView
	texts := []string{}
	for i, p := range append([]post{out.First}, out.Replies...) {
		if p.ID == id && p.Question != nil {
			view = *p.Question
		}
		if i > 0 {
			texts = append(texts, p.Body)
		}
	}
	return view, texts
}

func (h *ChatFlow) EndQuestion(conv, id string, body map[string]any) int {
	h.T.Helper()
	body["question"] = id
	return h.Call(conv, http.MethodPatch, "/v1/chat/questions", body).Code
}

type reactedPost struct {
	ID        string `json:"id"`
	Seq       int64  `json:"seq"`
	Body      string `json:"body"`
	Version   int64  `json:"version"`
	EditedAt  string `json:"edited_at"`
	Reactions []struct {
		Emoji string `json:"emoji"`
		Count int    `json:"count"`
		Who   []struct{ ID, Name string }
	} `json:"reactions"`
}

// Shown is the reactions as "👀 ann bob, ✅ operator".
func (p reactedPost) Shown() string {
	var all []string
	for _, r := range p.Reactions {
		one := r.Emoji
		for _, who := range r.Who {
			one += " " + who.Name
		}
		all = append(all, one)
	}
	return strings.Join(all, ", ")
}

func (h *ChatFlow) TryReact(conv, post, emoji string) *httptest.ResponseRecorder {
	return h.Call(conv, http.MethodPost, "/v1/chat/reactions", map[string]any{"post": post, "emoji": emoji})
}

func (h *ChatFlow) TryUnreact(conv, post, emoji string) *httptest.ResponseRecorder {
	return h.Call(conv, http.MethodDelete, "/v1/chat/reactions?"+url.Values{"post": {post}, "emoji": {emoji}}.Encode(), nil)
}

func (h *ChatFlow) Reacted(rec *httptest.ResponseRecorder) reactedPost {
	h.T.Helper()
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Post reactedPost }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Post
}

func (h *ChatFlow) Refused(rec *httptest.ResponseRecorder, status int, code string) {
	h.T.Helper()
	assert.Equal(h.T, status, rec.Code, rec.Body.String())
	assert.Contains(h.T, rec.Body.String(), `"`+code+`"`)
}

// Changes returns the channel's posts that changed after the version, and the version now.
func (h *ChatFlow) Changes(channel string, after int64) (posts []reactedPost, next int64) {
	h.T.Helper()
	rec := h.Call("", http.MethodGet, "/v1/chat/history?channel="+url.QueryEscape(channel)+"&changed_after="+strconv.FormatInt(after, 10), nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Posts []reactedPost `json:"posts"`
		Next  int64         `json:"next_changed_after"`
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Posts, out.Next
}

// NewFor returns what is new for the agent in its channels, by the channel's kind.
func (h *ChatFlow) NewFor(conv string) map[string]db.ChatUnread {
	h.T.Helper()
	all, err := db.ChatUnreadOf(ChatAgentID(h.T, conv), nil)
	require.NoError(h.T, err)
	out := map[string]db.ChatUnread{}
	for id, u := range all {
		c, err := db.GetChatChannel(id)
		require.NoError(h.T, err)
		out[c.Kind] = *u
	}
	return out
}

type ChatUnreadRow struct {
	Address string
	LastSeq int64  `json:"last_seq"`
	ReadSeq *int64 `json:"read_seq"`
	Unread  *struct {
		Posts, Named int
		Threads      map[string]struct{ Named int }
	}
}

// numbers are the row's as "posts named", with "threads" behind when some name
// the operator; "" when nothing is new.
func (r ChatUnreadRow) numbers() string {
	if r.Unread == nil {
		return ""
	}
	out := fmt.Sprintf("%d %d", r.Unread.Posts, r.Unread.Named)
	if n := len(r.Unread.Threads); n > 0 {
		out += fmt.Sprintf(" threads %d", n)
	}
	return out
}

func (h *ChatFlow) Unread(address string) string {
	h.T.Helper()
	rec := h.Call("", http.MethodGet, "/v1/chat/channels", nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Channels []ChatUnreadRow }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	for _, c := range out.Channels {
		if c.Address == address {
			require.NotNil(h.T, c.ReadSeq)
			return c.numbers()
		}
	}
	h.T.Fatal("no channel " + address)
	return ""
}

// Read marks something read, and returns the row's numbers.
func (h *ChatFlow) Read(body map[string]any) string {
	h.T.Helper()
	rec := h.Call("", http.MethodPost, "/v1/chat/read", body)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Channel ChatUnreadRow }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Channel.numbers()
}

type ChatRefSeen struct {
	Kind      string
	ID        string
	Hidden    bool
	Gone      string
	Text      string
	Replies   int
	Done      bool
	Title     string
	Name      string
	StageName string `json:"stage_name"`
	Blocked   string
	Brief     string
	Assignee  struct{ Name string }
	PR        struct{ Number int }
	Channel   struct{ Address string }
	File      *struct{ Filename string }
}

func (h *ChatFlow) Refs(conv string, ids ...string) map[string]ChatRefSeen {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/refs?ids="+strings.Join(ids, ","), nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Refs map[string]ChatRefSeen }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Refs
}

func (h *ChatFlow) BoardTask(body map[string]any) string {
	h.T.Helper()
	rec := h.Call("", http.MethodPost, "/v1/groups/alpha/taskboard/tasks", body)
	require.Equal(h.T, http.StatusCreated, rec.Code, rec.Body.String())
	var out struct{ ID string }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotEmpty(h.T, out.ID, rec.Body.String())
	return out.ID
}

type chatFound struct {
	Agents []struct {
		ID      string `json:"agent_id"`
		Name    string
		Retired bool
	}
	Channels, Direct []struct{ Address, Name, Along string }
	Messages, More   bool
	Hits             []struct {
		Post struct {
			ID, Thread, Body string
			AuthorName       string `json:"author_name"`
		}
		Channel struct{ Address, Name, Along string }
		Piece   []struct {
			Text  string
			Match bool
		}
	}
}

func (h *ChatFlow) Search(conv string, query ...string) (out chatFound) {
	h.T.Helper()
	q := url.Values{}
	for i := 0; i < len(query); i += 2 {
		q.Set(query[i], query[i+1])
	}
	rec := h.Call(conv, http.MethodGet, "/v1/chat/search?"+q.Encode(), nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// Posts gives the texts that a search for messages finds.
func (h *ChatFlow) Posts(conv string, query ...string) []string {
	h.T.Helper()
	texts := []string{}
	for _, hit := range h.Search(conv, append(query, "messages", "1")...).Hits {
		text := ""
		for _, piece := range hit.Piece {
			text += piece.Text
		}
		texts = append(texts, text)
	}
	return texts
}

func (f chatFound) Names() []string {
	names := []string{}
	for _, a := range f.Agents {
		names = append(names, a.Name)
	}
	for _, c := range append(f.Channels, f.Direct...) {
		names = append(names, c.Address)
	}
	return names
}

func (h *ChatFlow) AgentID(conv string) string {
	h.T.Helper()
	id, err := db.AgentIDForConv(conv)
	require.NoError(h.T, err)
	require.NotEmpty(h.T, id)
	return id
}

type chatThreadListPage struct {
	Threads []struct {
		Thread        string
		Replies       int
		Done          bool
		At            string
		UpdatedByName string                 `json:"updated_by_name"`
		WaitsFor      *struct{ Name string } `json:"waits_for"`
		Channel       struct{ Address, Along string }
		First         struct{ Body string }
		Last          *struct {
			ID, Body   string
			AuthorName string `json:"author_name"`
			DeletedAt  string `json:"deleted_at"`
		}
	}
	More bool
	Next string
}

func (h *ChatFlow) ThreadList(conv, query string) chatThreadListPage {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/threads"+query, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out chatThreadListPage
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (p chatThreadListPage) Firsts() []string {
	out := []string{}
	for _, t := range p.Threads {
		out = append(out, t.First.Body)
	}
	return out
}

type ThreadPRSeen struct {
	URL, Title, Summary, State, Task string
	Number                           int
	Checks                           *struct{ State string }
	By                               *struct{ Name string }
}

type ThreadPRsSeen struct {
	PRs  []ThreadPRSeen `json:"prs"`
	More int            `json:"prs_more"`
}

func (s ThreadPRsSeen) Numbers() []int {
	out := []int{}
	for _, pr := range s.PRs {
		out = append(out, pr.Number)
	}
	return out
}

// opened are the pull requests of the thread as conv sees them when it opens it.
func (h *ChatFlow) OpenedPRs(conv, thread string) ThreadPRsSeen {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/threads?post="+thread, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ First struct{ State ThreadPRsSeen } }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.First.State
}

func (h *ChatFlow) LinkPR(conv, thread, field, url string) int {
	return h.Call(conv, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": thread, field: url}).Code
}

// ThreadTasks are the tasks of the thread that begins with that post, as conv sees them.
func (h *ChatFlow) ThreadTasks(conv, thread string) []ChatRefSeen {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/threads?post="+thread, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		First struct{ State struct{ Tasks []ChatRefSeen } }
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.First.State.Tasks
}

type ChatSent struct {
	ID         string `json:"id"`
	Thread     string `json:"thread"`
	Mentioned  []struct{ ID, Name string }
	Unresolved []string
}

func (s ChatSent) Names() []string {
	out := []string{}
	for _, m := range s.Mentioned {
		out = append(out, m.Name)
	}
	return out
}

// Send posts with more than a text and returns the answer.
func (h *ChatFlow) Send(conv string, body map[string]any) ChatSent {
	h.T.Helper()
	rec := h.Call(conv, http.MethodPost, "/v1/chat/posts", body)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out ChatSent
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (h *ChatFlow) Say(conv, text string) ChatSent {
	h.T.Helper()
	return h.Send(conv, map[string]any{"channel": "ch:alpha", "body": text})
}

// Waiting lists the threads that wait, as conv sees them.
func (h *ChatFlow) Waiting(conv, query string) []string {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/waiting"+query, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Waiting []struct {
			Thread string `json:"thread"`
		} `json:"waiting"`
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	ids := []string{}
	for _, w := range out.Waiting {
		ids = append(ids, w.Thread)
	}
	return ids
}

func ChatAgentID(t *testing.T, conv string) string {
	t.Helper()
	id, err := db.AgentIDForConv(conv)
	require.NoError(t, err)
	require.NotEmpty(t, id)
	return id
}

// ServeSocketAs serves the daemon to conv on a real socket, by which the CLI
// downloads files.
func (h *ChatFileFlow) ServeSocketAs(conv string) {
	h.T.Helper()
	// Not under t.TempDir(): a socket's path must be short.
	dir, err := os.MkdirTemp("/tmp", "tclaude-chat-")
	require.NoError(h.T, err)
	h.T.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", path)
	require.NoError(h.T, err)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.F.Mux.ServeHTTP(w, agentd.AsAgentPeer(r, conv))
	}))
	_ = server.Listener.Close()
	server.Listener = listener
	server.Start()
	h.T.Cleanup(server.Close)
	h.T.Setenv(agentipc.SocketEnv, path)
}

type chatMadeChannel struct {
	ID, Address string
	Group       string
	NoGroup     bool `json:"no_group"`
	Private     bool
	ReadOnly    bool `json:"read_only"`
	Deleted     bool `json:"group_deleted"`
	Added       []struct{ ID, Name string }
	NotAdded    []struct{ Agent, Name, Group, Reason string } `json:"not_added"`
}

func (h *ChatFlow) MakeChannel(conv string, body map[string]any) chatMadeChannel {
	h.T.Helper()
	rec := h.Call(conv, http.MethodPost, "/v1/chat/channels", body)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out chatMadeChannel
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

type ChatMemberSeen struct {
	ID                             string
	Invited, Guest, Admin, Steward bool
}

func (h *ChatFlow) MembersOf(conv, channel string) (members []ChatMemberSeen, steward bool) {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/members?channel="+channel, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Members []ChatMemberSeen
		Steward bool
	}
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Members, out.Steward
}

type ChatWokenJSON struct {
	Name     string `json:"name"`
	Why      string `json:"why"`
	Online   bool   `json:"online"`
	CanStart bool   `json:"can_start"`
}

type chatWakePost struct {
	ID    string          `json:"id"`
	Wakes []ChatWokenJSON `json:"wakes"`
}

func (h *ChatFlow) Wakes(conv, path string, body map[string]any) (post chatWakePost, why map[string]string) {
	h.T.Helper()
	rec := h.Call(conv, http.MethodPost, path, body)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &post))
	why = map[string]string{}
	for _, w := range post.Wakes {
		why[w.Name] = w.Why
	}
	return post, why
}

func (h *ChatFlow) Mutes(conv string, body map[string]any) (post string, mute string) {
	h.T.Helper()
	var out struct {
		ID    string `json:"id"`
		Wakes []struct {
			Name string `json:"name"`
			Mute string `json:"mute"`
		} `json:"wakes"`
	}
	rec := h.Call(conv, http.MethodPost, "/v1/chat/posts", body)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	for _, w := range out.Wakes {
		if w.Name == "bob" {
			mute = w.Mute
		} else {
			assert.Empty(h.T, w.Mute, w.Name)
		}
	}
	return out.ID, mute
}

type inboxStatusItem struct {
	Kind     string  `json:"kind"`
	Messages []int64 `json:"messages"`
	Subject  string  `json:"subject"`
	Thread   string  `json:"thread"`
	Posts    int     `json:"posts"`
	AsksYou  bool    `json:"asks_you"`
	Read     string  `json:"read"`
}

type inboxStatusJSON struct {
	Waiting  []inboxStatusItem `json:"waiting"`
	Channels []struct {
		Channel string `json:"channel"`
		Posts   int    `json:"posts"`
		Threads []struct {
			Thread, Title, Read string
			Posts               int
			Wrote               bool   `json:"you_wrote"`
			Task                string `json:"your_task"`
		} `json:"threads"`
		ThreadCount    int `json:"thread_count"`
		ThreadsWithYou int `json:"threads_with_you"`
	} `json:"channels"`
}

func (h *ChatFlow) Status(conv string) (out inboxStatusJSON, text string) {
	h.T.Helper()
	raw, errs, rc := h.Cli(conv, "status", "--json")
	require.Zero(h.T, rc, errs)
	require.NoError(h.T, json.Unmarshal([]byte(raw), &out))
	text, errs, rc = h.Cli(conv, "status")
	require.Zero(h.T, rc, errs)
	return out, text
}

// gapFlow is a sender and a working recipient, with a clock that the test moves.
type gapFlow struct {
	*testharness.Flow
	t     *testing.T
	Mu    sync.Mutex
	Now   time.Time
	Later []gapTimer
}

type gapTimer struct {
	at  time.Time
	run func()
}

func NewGapFlow(t *testing.T) *gapFlow {
	t.Helper()
	g := &gapFlow{Flow: NewFlow(t), t: t}
	g.HaveGroup("team")
	g.HaveConvWithTitle(UrSender, "po-coordinator")
	g.HaveMember("team", UrSender)
	g.HaveMember("team", UrRecipient)
	g.HaveAliveSession(UrRecipient, UrLabel, UrTmux, g.TestCwd("work"))
	g.SetSessionStatus(UrRecipient, session.StatusWorking)
	g.Now = time.Now() // after the session was started
	t.Cleanup(agentd.SetNoticeGapForTest(3 * time.Second))
	t.Cleanup(agentd.SetNoticeClockForTest(func() time.Time {
		g.Mu.Lock()
		defer g.Mu.Unlock()
		return g.Now
	}, func(d time.Duration, f func()) {
		g.Mu.Lock()
		defer g.Mu.Unlock()
		g.Later = append(g.Later, gapTimer{g.Now.Add(d), f})
	}))
	t.Cleanup(agentd.WaitForBackgroundForTest)
	return g
}

// Pass moves the clock second by second, and runs what is due.
func (g *gapFlow) Pass(d time.Duration) {
	g.t.Helper()
	for ; d > 0; d -= time.Second {
		g.Mu.Lock()
		g.Now = g.Now.Add(time.Second)
		var due []func()
		var rest []gapTimer
		for _, x := range g.Later {
			if x.at.After(g.Now) {
				rest = append(rest, x)
			} else {
				due = append(due, x.run)
			}
		}
		g.Later = rest
		g.Mu.Unlock()
		for _, run := range due {
			run()
		}
		agentd.WaitForBackgroundForTest()
	}
}

func (g *gapFlow) Timers() int {
	g.Mu.Lock()
	defer g.Mu.Unlock()
	return len(g.Later)
}

func (g *gapFlow) Send(text string) int64 {
	g.t.Helper()
	rec := PostMessage(g.t, g.Flow, UrSender, map[string]any{"to": UrRecipient, "subject": text, "body": "text of " + text})
	require.Equal(g.t, http.StatusOK, rec.Code, rec.Body.String())
	var out SendRespView
	require.NoError(g.t, json.Unmarshal(rec.Body.Bytes(), &out))
	agentd.WaitForBackgroundForTest()
	return out.ID
}

func (g *gapFlow) SendAsOperator(text string) int64 {
	g.t.Helper()
	id, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: UrRecipient, Subject: text, Body: "text of " + text, OperatorAuthored: true})
	require.NoError(g.t, err)
	agentd.EnqueueDeliveryForTest(UrRecipient)
	agentd.WaitForBackgroundForTest()
	return id
}

// Notices are what the agent got, oldest first.
func (g *gapFlow) Notices() []string {
	var out []string
	for _, sk := range g.World.Tmux.Sent() {
		if sk.Target == UrTarget && strings.Contains(sk.Text, "[system: ") {
			out = append(out, sk.Text)
		}
	}
	return out
}

// Took is the prompt hook of the harness, which gives the notice to the model.
func (g *gapFlow) Took(ids ...int64) {
	g.t.Helper()
	g.Mu.Lock()
	defer g.Mu.Unlock()
	require.NoError(g.t, db.MarkAgentNoticeTaken(UrRecipient, ids, g.Now))
}

func (g *gapFlow) Message(id int64) *db.AgentMessage {
	g.t.Helper()
	m, err := db.GetAgentMessage(id)
	require.NoError(g.t, err)
	require.NotNil(g.t, m)
	return m
}

type StartedFor struct{ ID, Name, State, Why string }

type StartPost struct {
	ID, Author, Body, Source string
	Mentions                 []struct{ ID string }
	AuthorName               string      `json:"author_name"`
	TaskFor                  *StartedFor `json:"task_for"`
	Retry                    *struct{ Name, Profile string }
	Version                  int64
	State                    *struct {
		Replies int
		Start   *StartedFor
	}
}

type StartAnswer struct {
	Code    int
	Raw     string
	ConvID  string               `json:"conv_id"`
	AgentID string               `json:"agent_id"`
	Chat    *agentwire.SpawnChat `json:"chat"`
}

// Spawn starts an agent in alpha as conv, "" for the operator.
func (h *ChatFlow) Spawn(conv string, body map[string]any) (out StartAnswer) {
	h.T.Helper()
	f := h.F.AsHuman()
	if conv != "" {
		f = h.F.AsAgent(conv)
	}
	resp := f.SpawnWith("alpha", body)
	_ = json.Unmarshal(resp.Raw, &out)
	out.Code, out.Raw = resp.Code, string(resp.Raw)
	return out
}

func (h *ChatFlow) MustSpawn(conv string, body map[string]any) StartAnswer {
	h.T.Helper()
	out := h.Spawn(conv, body)
	require.Equal(h.T, http.StatusOK, out.Code, out.Raw)
	return out
}

func (h *ChatFlow) StartPosts(conv, query string) []StartPost {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/history?"+query, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Posts []StartPost }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Posts
}

// ThreadPosts are the answers in a thread.
func (h *ChatFlow) ThreadPosts(id string) []StartPost {
	h.T.Helper()
	rec := h.Call("", http.MethodGet, "/v1/chat/threads?post="+id, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Replies []StartPost }
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotEmpty(h.T, out.Replies, rec.Body.String())
	return out.Replies
}

func (h *ChatFlow) MayStart(conv string) {
	h.T.Helper()
	require.NoError(h.T, db.GrantAgentPermission(conv, agentd.PermGroupsMembersSpawn, "test"))
}

// SetChatMachine puts answer behind every linked machine. as is nil for the operator.
func SetChatMachine(answer func(peer string, as *proto.PeerViewAgent, r *http.Request) *httptest.ResponseRecorder) (restore func()) {
	return chat.SetChatMachineForTest(agentd.PeerViewPrincipalForTest, answer)
}
