package agentd

import (
	"net/http"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Short names for what agentd uses most of the core.

const PermAgentPR = core.PermAgentPR

const PermChatChannelsCreate = core.PermChatChannelsCreate

const PermChatChannelsCreateUngrouped = core.PermChatChannelsCreateUngrouped

const PermChatChannelsManage = core.PermChatChannelsManage

const PermChatMentionAll = core.PermChatMentionAll

const PermChatPost = core.PermChatPost

const PermChatRead = core.PermChatRead

const PermHumanChatAnswer = core.PermHumanChatAnswer

const PermHumanChatRead = core.PermHumanChatRead

const PermHumanNotify = core.PermHumanNotify

const PermMessageDirect = core.PermMessageDirect

const ScopeDimChannel = core.ScopeDimChannel

const ScopeDimMax = core.ScopeDimMax

const permAllow = core.PermAllow

const permDeny = core.PermDeny

func agentMessageQueueFull(err error) (*db.AgentMessageQueueFullError, bool) {
	return core.AgentMessageQueueFull(err)
}

func auditClip(s string, max int) string { return core.AuditClip(s, max) }

func chatEnabled() bool { return core.ChatEnabled() }

func chatMachinesOn() bool { return core.ChatMachinesOn() }

func chatParticipantName(id string) string { return core.ChatParticipantName(id) }

func fedCatalogFor(peer string) (*proto.CatalogPayload, time.Time, error) {
	return core.FedCatalogFor(peer)
}

func goBackground(f func()) { core.GoBackground(f) }

func guideText(s string, max int) string { return core.GuideText(s, max) }

func isConvOnline(convID string) bool { return core.IsConvOnline(convID) }

func isConvOnlineIn(convID string, alive map[string]struct{}) bool {
	return core.IsConvOnlineIn(convID, alive)
}

func peerDisplay(p *db.FederationPeer) string { return core.PeerDisplay(p) }

func resolveFederationPeerOpt(ref string, allowName bool) (*db.FederationPeer, error) {
	return core.ResolveFederationPeerOpt(ref, allowName)
}

func rfc3339(t time.Time) string { return core.Rfc3339(t) }

func spawnAttachmentsBaseDir() string { return core.SpawnAttachmentsBaseDir() }

func writeError(w http.ResponseWriter, status int, code string, msg string) {
	core.WriteError(w, status, code, msg)
}

func writeFedErr(w http.ResponseWriter, err error) { core.WriteFedErr(w, err) }

func writeJSON(w http.ResponseWriter, status int, v any) { core.WriteJSON(w, status, v) }

type PermissionScope = core.PermissionScope

type ScopeDim = core.ScopeDim

type fedOutgoing = core.FedOutgoing

type fedPeerViewRequest = core.FedPeerViewRequest

type prChecksSummary = core.PrChecksSummary

type spawnFailure = core.SpawnFailure

const PermAgentBundleExport = core.PermAgentBundleExport

const PermAgentProcess = core.PermAgentProcess

const PermGroupsMembersProcess = core.PermGroupsMembersProcess

const PermPermissionsGrant = core.PermPermissionsGrant

const PermProcessRunsManage = core.PermProcessRunsManage

const PermProcessRunsRead = core.PermProcessRunsRead

const PermProcessRunsStart = core.PermProcessRunsStart

const PermProcessTemplatesManage = core.PermProcessTemplatesManage

const PermProcessTemplatesRead = core.PermProcessTemplatesRead

const PermSelfProcess = core.PermSelfProcess

func FederationKeyPath() string { return core.FederationKeyPath() }

func harnessOrDefault(name string) string { return core.HarnessOrDefault(name) }

func peerAgentID(conv string) string { return core.PeerAgentID(conv) }

func processStoreRoot() string { return core.ProcessStoreRoot() }

func sameActor(a string, b string) bool { return core.SameActor(a, b) }

func sandboxProfilesDisabled(harnessName string, harnessBuiltinMode string, sandboxImplementation ...string) bool {
	return core.SandboxProfilesDisabled(harnessName, harnessBuiltinMode, sandboxImplementation...)
}

func short8(s string) string { return core.Short8(s) }

const PermSelfTaskboard = core.PermSelfTaskboard

const PermTaskboardAssign = core.PermTaskboardAssign

const PermTaskboardColumns = core.PermTaskboardColumns

const PermTaskboardManage = core.PermTaskboardManage

const PermTaskboardOptionsOwnRead = core.PermTaskboardOptionsOwnRead

const PermTaskboardOptionsOwnWrite = core.PermTaskboardOptionsOwnWrite

const PermTaskboardOptionsRead = core.PermTaskboardOptionsRead

const PermTaskboardOptionsWrite = core.PermTaskboardOptionsWrite

const PermTaskboardOwn = core.PermTaskboardOwn

const PermTaskboardRead = core.PermTaskboardRead

const PermTaskboardTransfer = core.PermTaskboardTransfer

const PermTaskboardWrite = core.PermTaskboardWrite
