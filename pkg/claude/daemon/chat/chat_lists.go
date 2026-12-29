package chat

import (
	"io"
	"net/http"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// need is what the chat has from agentd. The chat's files use nothing else of it.
var need chatseam.Agentd

// SetAgentd hands it in. Call it before anything is served.
func SetAgentd(a chatseam.Agentd) { need = a }

// ForAgentd is what agentd has from the chat. Where the chat has a type of its own, a few lines
// put the interface in its place, so that none is nil inside.
func ForAgentd() chatseam.Chat {
	return chatseam.Chat{
		Routes: chatseam.Routes{
			Register: registerChatRoutes, RegisterDashboard: registerDashboardChatRoutes, Live: chatRoute(serveChatLive),
			FileLink: handleChatFileLink, GroupCounts: handleGroupChatCounts, PeerHumanSwitch: handleFederationPeerHumanChat, Error: writeChatError,
			Peer:       func() map[string]chatseam.PeerRoute { return peerChatRoutes },
			PeerAdmits: chatPeerAdmits, PeerGroup: chatGroupForMachine,
			PeerHuman: peerHumanChatRoutes, PeerHumanOpen: peerHumanChatOpen, PeerHumanAdmits: peerHumanChatAdmits,
		},
		Reads: chatseam.Reads{
			May: chatReads, Refuse: refuseChatCaller, ShownTo: peersShownTo, Address: chatAddress, ReadableIDs: chatReadableIDs,
			Operators: chatOperatorNames, OverPRs: chatOverPRLines, PRHint: chatThreadForPRHint,
			StampTasks: stampTaskThreads, TaskThread: taskboardNewTaskThread, GroupsThere: chatGroupIDsThere, Places: chatPlacesFor,
		},
		Posts: chatseam.Posts{
			NoFiles: func() chatseam.PostFiles { return &chatPostFiles{} },
			ReadFiles: func(w http.ResponseWriter, r *http.Request, name string, decode func(first io.Reader) bool) (chatseam.PostFiles, bool) {
				return readWithFiles(w, r, name, decode)
			},
			CheckRoom: checkMessageFileQuota, OfferLinks: offerChatFileLinks,
			Answer: func(w http.ResponseWriter, r *http.Request, conv string, messageID int64, a chatseam.Answer) bool {
				return answerChatMessage(w, r, conv, messageID, chatPostBody{Body: a.Body, title: a.Title, Only: !a.All, Crossed: a.Crossed, ReadUpTo: a.Seen}, a.Files.(*chatPostFiles))
			},
			AnswerThere: func(w http.ResponseWriter, r *http.Request, conv string, m *db.AgentMessage, a chatseam.Answer) bool {
				return answerChatThere(w, r, conv, m, a)
			},
			Replace: replaceChatMail,
		},
		Notices: chatseam.Notices{
			Of: func(m *db.AgentMessage) (chatseam.Wake, error) {
				wake, err := chatWakeOf(m)
				if wake == nil || err != nil {
					return nil, err
				}
				return wake, nil
			},
			Fill:    fillChatWake,
			OfThere: func(m *db.AgentMessage) chatseam.ThereNotice { return asThereNotice(chatThereNoticeOf(m)) },
			FillThere: func(m *db.AgentMessage, text *core.ChatThereText) chatseam.ThereNotice {
				return asThereNotice(fillChatThere(m, text))
			},
			ReadThere: readChatThereFor,
			CanAnswer: func(m *db.AgentMessage, there chatseam.ThereNotice) bool {
				n, _ := there.(*chatThereNotice)
				return chatAnswerOpen(m, n)
			},
			ToldWhole: chatToldWhole, MayGoTo: chatNoticeMayGoTo, WithoutOld: withoutChatUnread,
			Reactions: reactionNews, WithNews: withReactionNews,
		},
		Starts: chatseam.Starts{
			Resolve: func(w http.ResponseWriter, r *http.Request, s chatseam.Spawn) (chatseam.Thread, *core.SpawnFailure) {
				if thread, fail := resolveChatStart(w, r, s); thread != nil {
					return thread, fail
				} else {
					return nil, fail
				}
			},
			Say: sayChatStart, PlaceOf: chatStartPlaceOf, MayThere: chatStartMayThere, Settle: settleChatStarts,
		},
		Groups: chatseam.Groups{
			RequireDelete: requireChatDelete, Export: groupChatForExport, Import: settleImportChat,
			StartChannel: groupChatStartChannel, StartShown: groupChatStartShown,
		},
		Upkeep: chatseam.Upkeep{
			Decide: decideChatNow, TidyFiles: tidyChatFilesThere, TellOfLinks: tellOfLinkChannelsNow, RunLinksNotice: runLinkChannelsNotice,
			SettleUntold: settleChatUntold, PassProposals: passChatProposals, Push: func(now time.Time) { tellChatBack(); chatPushes.release(now) },
			SendNotices: flushChatNotices, NoticeCurrent: chatNoticeRowCurrent, AcceptNotice: acceptChatNotice,
		},
		Missing: func() []string { return chatseam.Missing(need) },
		Snapshot: func(cfg *config.Config) any {
			if s := collectChatSnapshot(cfg); s != nil {
				return s
			}
			return nil
		},
	}
}

func asThereNotice(n *chatThereNotice) chatseam.ThereNotice {
	if n == nil {
		return nil
	}
	return n
}

func (n *chatThereNotice) Row() db.ChatNoticeThere { return n.ChatNoticeThere }
func (n *chatThereNotice) ThreadThere() string     { return n.thread() }
func (n *chatThereNotice) Address() string         { return n.address() }
func (n *chatThereNotice) AuthorName() string      { return n.author() }
func (n *chatThereNotice) FromName() string        { return n.from() }
func (n *chatThereNotice) Ended() bool             { return n.text.Ended }
func (n *chatThereNotice) Nudge(messageID int64) (string, bool) {
	return n.nudge(messageID)
}

func (m *chatWakeMessage) Posts() []db.ChatWokenBy { return m.posts }
func (m *chatWakeMessage) Why() string             { return m.why }
func (m *chatWakeMessage) Closed() bool            { return m.closed }
func (m *chatWakeMessage) Nudge(messageID int64) (string, bool) {
	return m.nudge(messageID)
}

func (f *chatPostFiles) Multipart() bool                                      { return f.parts != nil }
func (f *chatPostFiles) Any() bool                                            { return f.any() }
func (f *chatPostFiles) SetInline(files []proto.AttachmentPayload)            { f.payload = files }
func (f *chatPostFiles) SetCopies(n int)                                      { f.copies = n }
func (f *chatPostFiles) Store(w http.ResponseWriter, by chatseam.Caller) bool { return f.store(w, by) }
func (f *chatPostFiles) Stored() []db.ChatFile                                { return f.stored }
func (f *chatPostFiles) Finish()                                              { f.finish() }
