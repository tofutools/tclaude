package proto

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// EnvelopeVersion is the current envelope format version.
const EnvelopeVersion = 2

// Envelope kinds.
const (
	KindCatalog    = "catalog"
	KindCatalogReq = "catalog_req"
	KindMail       = "mail"
	KindAck        = "ack"
	// KindOperatorMail is mail from one instance's human operator to
	// another's. It carries a MailPayload and no To.Agent.
	KindOperatorMail = "operator_mail"
	// KindSpawnReq asks the recipient to spawn a worker into one of its
	// exported groups. The recipient's operator decides; KindSpawnRes
	// (InReplyTo = the request) reports the decision.
	KindJobOutput       = "job_output"
	KindJobFollow       = "job_follow"
	KindJobFollowAnswer = "job_follow_answer"
	KindJobRequest      = "job_request"
	KindJobStatus       = "job_status"
	KindJobCancel       = "job_cancel"
	KindJobResult       = "job_result"
	KindSpawnReq        = "spawn_req"
	KindSpawnRes        = "spawn_res"
	// KindSpawnAttemptFailed is optional health telemetry, never a final decision.
	KindSpawnAttemptFailed = "spawn_attempt_failed"
	KindBundleOffer        = "bundle_offer"
	KindBundleFetch        = "bundle_fetch"
	KindBundleAnswer       = "bundle_answer"
	KindBundleResult       = "bundle_result"
	// KindResilienceRecall asks a custodian to return a resilience
	// snapshot it holds for the sender (ResilienceRecallPayload).
	KindResilienceRecall = "resilience_recall"
	KindAgentMoveConfirm = "agent_move_confirm"
	KindTeleportLease    = "teleport_lease"
	KindAgentPresence    = "agent_presence"
	KindAgentLocation    = "agent_location"
	KindHomeMail         = "home_mail"
	KindHomeMailReceipt  = "home_mail_receipt"
	// KindRouteOpen asks the recipient to open one TCP connection to one of
	// its exported routes; KindRouteAnswer accepts (then both dial the hub
	// stream relay) or refuses it. These are real-time control envelopes,
	// not queued in the outbox.
	KindRouteOpen   = "route_open"
	KindRouteAnswer = "route_answer"
	// KindGroupMail is mail to every current member of an exported group
	// (optionally narrowed by role). The receiver resolves the members:
	// it, not the sender's catalog, is the authority on its roster.
	KindGroupMail        = "group_mail"
	KindAwayNotice       = "away_notice"
	KindChatNotice       = "chat_notice"
	KindAwayAnswer       = "away_answer"
	KindSessionsUpdate   = "sessions_update"
	KindTerminalUpload   = "terminal_upload"
	KindTerminalFile     = "terminal_file"
	KindSessionOpen      = "session_open"
	KindSessionAnswer    = "session_answer"
	KindModelOpen        = "model_open"
	KindModelAnswer      = "model_answer"
	KindModelLease       = "model_lease"
	KindModelLeaseAnswer = "model_lease_answer"
)

// Export capabilities a catalog group can grant.
const (
	CapRoster   = "roster"
	CapPresence = "presence"
	CapMail     = "mail"
	// CapAttachments lets mail from the peer carry files. It only means
	// something together with CapMail.
	CapAttachments = "attachments"
	// CapSpawn lets the peer ask for a worker to be spawned into the group.
	// Every request still waits for the local operator's approval.
	CapSpawn = "spawn"
	CapJobs  = "jobs"
	// CapRoutes lists the group's ready routes in the catalog and lets the
	// peer open connections to them through the hub stream relay.
	CapRoutes            = "routes"
	CapSessions          = "sessions"
	CapSessionsWatch     = "sessions_watch"
	CapSessionsAttach    = "sessions_attach"
	CapSessionsFilesRead = "sessions_files_read"
	CapSessionsTakeover  = "sessions_takeover" // disconnect a session's other clients
	// CapSessionsShell opens (or attaches) a raw tclaude shell on the peer: a
	// group's shell in its default directory, or a member agent's directory
	// shell. Host shell access, so a grant of its own (not sessions_attach).
	CapSessionsShell            = "sessions_shell"
	CapAgentsReceivePermissions = "agents_receive_permissions"
	CapAgentsReceive            = "agents_receive"
	CapTeleportReceive          = "teleport_receive"
)

// AllCaps lists every known capability in canonical order.
var AllCaps = []string{CapGroupVisibility, CapGroupLinkAccept, CapJobs, CapAgentStatus, CapRoster, CapPresence, CapMail, CapAttachments, CapSpawn, CapRoutes, CapSessions, CapSessionsWatch, CapSessionsAttach, CapSessionsTakeover, CapSessionsFilesRead, CapSessionsShell, CapAgentsReceive, CapAgentsReceivePermissions, CapTeleportReceive}

// MaxMailBody caps a mail envelope's body in bytes.
const MaxMailBody = 16 * 1024

// Attachment limits per mail. Files travel inline in the encrypted payload,
// so they are base64-encoded twice on the wire; MaxEnvelopeBytes leaves room
// for that.
const (
	MaxAttachments     = 4
	MaxAttachmentBytes = 512 * 1024
)

// MaxEnvelopeBytes caps a sealed envelope's encoded size.
const MaxEnvelopeBytes = 1024 * 1024

// Endpoint names an instance and optionally one of its agents.
type Endpoint struct {
	Instance string `json:"instance"`
	Agent    string `json:"agent,omitempty"`
	Name     string `json:"name,omitempty"`
}

// Envelope is the signed unit of instance-to-instance communication. The
// hub routes it on To.Instance but cannot alter it: the signature covers
// the exact encoded bytes.
type Envelope struct {
	V         int       `json:"v"`
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	From      Endpoint  `json:"from"`
	To        Endpoint  `json:"to"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	InReplyTo string    `json:"in_reply_to,omitempty"`
	// Payload is the plaintext payload. It never travels: Seal encrypts it
	// into Enc for the recipient and Open restores it.
	Payload json.RawMessage `json:"payload,omitempty"`
	Enc     *Encrypted      `json:"enc,omitempty"`
}

// Sealed is an encoded envelope plus the origin instance's signature over
// those exact bytes.
type Sealed struct {
	Env []byte `json:"env"`
	Sig []byte `json:"sig"`
}

// MailPayload is the payload of a KindMail envelope.
type MailPayload struct {
	Link        *GroupLinkMailAuthority `json:"link,omitempty"`
	Subject     string                  `json:"subject,omitempty"`
	Body        string                  `json:"body"`
	Attachments []AttachmentPayload     `json:"attachments,omitempty"`
	// TaskboardAnswer, when set, names a question the recipient asked the
	// sender's operator (ask-operator --peer): the task id for its first
	// question, "<task id>#<n>" for a later one. The recipient's node lets
	// the mail in once if it recorded that question.
	TaskboardAnswer string `json:"taskboard_answer,omitempty"`
}

// AttachmentPayload is one file carried by a mail. The receiver derives
// the content type from the (sanitized) name; senders do not get to claim
// one.
type AttachmentPayload struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// AttachmentBytes is the total size of p's attachments.
func (p *MailPayload) AttachmentBytes() int {
	n := 0
	for _, a := range p.Attachments {
		n += len(a.Data)
	}
	return n
}

// MaxSpawnBrief caps a spawn request's brief.
const MaxSpawnBrief = 8 * 1024

// SpawnRequestPayload is the payload of a KindSpawnReq envelope.
type SpawnRequestPayload struct {
	Profile          string `json:"profile,omitempty"`
	Credentials      string `json:"credentials,omitempty"`
	ModelLease       string `json:"model_lease,omitempty"`
	PlacementVersion int    `json:"placement_version,omitempty"`
	Require          string `json:"require,omitempty"`
	Group            string `json:"group"`
	Name             string `json:"name,omitempty"`
	Role             string `json:"role,omitempty"`
	Brief            string `json:"brief"`
	// Chat asks for the brief as a thread in the receiver's chat, nil for none. It is sent only
	// to a node whose catalog has SpawnThreads.
	Chat *SpawnChatPlace `json:"chat,omitempty"`
}

// SpawnChatPlace is where a spawn request's brief is to stand in the receiver's chat: in a channel,
// in a thread that is there, or with neither where the group has its new agents' tasks.
type SpawnChatPlace struct {
	Channel string `json:"channel,omitempty"`
	Thread  string `json:"thread,omitempty"`
	// Groups are the identities (grp_…) of the receiver's groups in whose channels the sender may
	// post by a link: which of its agents a link is for, only the sender's node knows.
	Groups []string `json:"groups,omitempty"`
}

// Spawn result statuses.
const (
	SpawnApproved = "approved"
	SpawnDenied   = "denied"
)

// SpawnResultPayload is the payload of a KindSpawnRes envelope.
type SpawnResultPayload struct {
	Status string `json:"status"`
	Agent  string `json:"agent,omitempty"`
	Name   string `json:"name,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Chat says what became of the request's Chat, nil when it had none.
	Chat *SpawnChatResult `json:"chat,omitempty"`
}

// SpawnChatResult has the thread that a brief stands in, or without one the reason why not.
type SpawnChatResult struct {
	Thread  string `json:"thread,omitempty"`
	Channel string `json:"channel,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// Ack statuses.
const (
	AckAccepted = "accepted"
	AckRefused  = "refused"
)

// AckPayload is the payload of a KindAck envelope; InReplyTo names the
// acknowledged envelope.
type AckPayload struct {
	Status string `json:"status"`
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Delivered counts the recipients of an accepted group_mail.
	Delivered int `json:"delivered,omitempty"`
}

// ChatNoticePayload tells of a post in the chat of the sending node that is for the agent to whom
// the envelope goes, or without one for the operator. It has ids alone: they read the post there.
type ChatNoticePayload struct {
	// Group is the identity (grp_…) of the group whose channel it is in.
	Group   string `json:"group"`
	Channel string `json:"channel"`
	Thread  string `json:"thread"`
	Post    string `json:"post"`
	// Why is "asked", "named" or "thread", for an answer in a thread that they are in.
	Why string `json:"why"`
	// Confirm goes with "asked": the post proposes the thread as done, and they are to confirm it.
	Confirm bool `json:"confirm,omitempty"`
	// Settled: the question that Post asks needs no answer from them any more.
	Settled bool `json:"settled,omitempty"`
}

// GroupMailPayload is mail to an exported group's members.
type GroupMailPayload struct {
	Link    *GroupLinkMailAuthority `json:"link,omitempty"`
	Group   string                  `json:"group"`
	Role    string                  `json:"role,omitempty"`
	Subject string                  `json:"subject,omitempty"`
	Body    string                  `json:"body"`
}

// ResilienceRecallPayload asks for a held snapshot of SourceAgent back:
// the one with offer id Offer, or the newest when Offer is empty.
type ResilienceRecallPayload struct {
	Recall      string `json:"recall"`
	SourceAgent string `json:"source_agent"`
	Offer       string `json:"offer,omitempty"`
}

// CatalogPayload lists what an instance exports to the receiving peer.
type CatalogPayload struct {
	PeerProposals     bool `json:"peer_proposals,omitempty"`
	AgentBundleChunks bool `json:"agent_bundle_chunks,omitempty"`
	RequesterPays     int  `json:"requester_pays,omitempty"`
	// ClaudeSubscription 1: the node runs a peer operator's spawn on that
	// operator's own Claude subscription token, held in memory only.
	// 2: it also lands that operator's teleports on it.
	ClaudeSubscription int  `json:"claude_subscription,omitempty"`
	TeleportBackups    bool `json:"teleport_backups,omitempty"`
	AgentTeleports     int  `json:"agent_teleports,omitempty"`
	// ResilienceSnapshots is the resilience snapshot custody version this
	// node accepts (bundle type "snapshot"); 0 means none, 2 adds
	// returning held snapshots on a resilience_recall.
	ResilienceSnapshots int  `json:"resilience_snapshots,omitempty"`
	JobOutput           bool `json:"job_output,omitempty"`
	DirectAgentMoves    bool `json:"direct_agent_moves,omitempty"`
	HomeRoutedMail      bool `json:"home_routed_mail,omitempty"`
	StableAgentIdentity bool `json:"stable_agent_identity,omitempty"`
	AgentMoves          bool `json:"agent_moves,omitempty"`
	// PeerViewAgents: the node serves peer views for the sending node's
	// agents (PeerViewOpenPayload.Agent) under an agent principal.
	PeerViewAgents bool `json:"peer_view_agents,omitempty"`
	// ChatNotices: the node tells its agents and its operator of posts elsewhere (KindChatNotice).
	ChatNotices bool `json:"chat_notices,omitempty"`
	// ChatConfirms: they can confirm there that a thread is done (ChatNoticePayload.Confirm).
	ChatConfirms bool `json:"chat_confirms,omitempty"`
	// ChatReplies: a post from here can say which one it answers, and tell its author alone.
	ChatReplies bool `json:"chat_replies,omitempty"`
	// SpawnThreads: the node takes SpawnRequestPayload.Chat.
	SpawnThreads bool `json:"spawn_threads,omitempty"`
	// PAFVersions lists the PAF versions (MAJOR.MINOR) this peer imports
	// agent transfers in. A sender writes the newest version both share
	// (paf.NegotiateVersion), and agent bundle v1 when they share none.
	ManagedInstructions int            `json:"managed_instructions,omitempty"`
	PAFVersions         []string       `json:"paf_versions,omitempty"`
	Node                *NodeMetadata  `json:"node,omitempty"`
	NodeAt              time.Time      `json:"node_at,omitempty"`
	NodeReceivedAt      time.Time      `json:"node_received_at,omitempty"` // receiver-owned; overwritten on receipt
	Groups              []CatalogGroup `json:"groups"`
}

// CatalogGroup is one exported group as seen by one peer.
type CatalogGroup struct {
	ID                      string                `json:"id,omitempty"`
	MemberCount             *int                  `json:"member_count,omitempty"`
	SpawnProfiles           []CatalogSpawnProfile `json:"spawn_profiles,omitempty"`
	AgentStatuses           []AgentStatus         `json:"agent_statuses,omitempty"`
	AgentStatusesUpdatedAt  time.Time             `json:"agent_statuses_updated_at,omitempty"`
	AgentStatusesAt         time.Time             `json:"agent_statuses_at,omitempty"`
	AgentStatusesReceivedAt time.Time             `json:"agent_statuses_received_at,omitempty"` // overwritten by receiver
	Name                    string                `json:"name"`
	Description             string                `json:"description,omitempty"`
	Caps                    []string              `json:"caps"`
	Members                 []CatalogMember       `json:"members,omitempty"`
	Routes                  []CatalogRoute        `json:"routes,omitempty"`
	Sessions                []CatalogSession      `json:"sessions,omitempty"`
	SessionsAt              time.Time             `json:"sessions_at,omitempty"`
}

// CatalogSpawnProfile is the safe, selectable projection of a local profile.
type CatalogSpawnProfile struct {
	Name    string `json:"name"`
	Harness string `json:"harness"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
}

// CatalogSession describes a group member's current live pane. Agent is the
// stable attach target; Incarnation distinguishes reused runtime session IDs.
// WaitingObservedSince is a lower bound, reset when the observer restarts.
type CatalogSession struct {
	Agent                string     `json:"agent"`
	Session              string     `json:"session"`
	Incarnation          string     `json:"incarnation,omitempty"`
	Name                 string     `json:"name"`
	Harness              string     `json:"harness,omitempty"`
	State                string     `json:"state"`
	WaitingReason        string     `json:"waiting_reason,omitempty"`
	WaitingObservedSince *time.Time `json:"waiting_observed_since,omitempty"`
}

// SessionsUpdatePayload replaces session snapshots only, leaving catalog
// capabilities and roster/presence freshness untouched.
type SessionsUpdatePayload struct {
	Groups []SessionGroupUpdate `json:"groups"`
}
type SessionGroupUpdate struct {
	Name     string           `json:"name"`
	Sessions []CatalogSession `json:"sessions"`
	At       time.Time        `json:"at"`
}

// CatalogRoute is one ready route of an exported group (CapRoutes).
type CatalogRoute struct {
	ID        string `json:"id"`
	Publisher string `json:"publisher"`
	Name      string `json:"name"`
}

// RouteOpenPayload is the payload of a KindRouteOpen envelope.
type RouteOpenPayload struct {
	Route  string `json:"route"`
	Stream string `json:"stream"`
	Key    []byte `json:"key"`
}

// RouteAnswerPayload is the payload of a KindRouteAnswer envelope.
// InReplyTo names the open; Key is set on acceptance.
type RouteAnswerPayload struct {
	Stream string `json:"stream"`
	OK     bool   `json:"ok"`
	Key    []byte `json:"key,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// HasCap reports whether the group grants capability c.
func (g CatalogGroup) HasCap(c string) bool {
	for _, x := range g.Caps {
		if x == c {
			return true
		}
	}
	return false
}

// CatalogMember is one member of an exported group. Presence is only set
// when the group exports CapPresence.
// FederationAgentPresence is a public location projection; continuation
// credentials and reservation metadata stay private on each node.
type FederationAgentPresence struct {
	HomeInstance    string `json:"home_instance"`
	State           string `json:"state"`
	CurrentInstance string `json:"current_instance"`
	HopCount        int    `json:"hop_count"`
}

type CatalogMember struct {
	FederationPresence *FederationAgentPresence `json:"federation_presence,omitempty"`
	Agent              string                   `json:"agent"`
	Name               string                   `json:"name"`
	Role               string                   `json:"role,omitempty"`
	Harness            string                   `json:"harness,omitempty"`
	Presence           string                   `json:"presence,omitempty"`
}

// NewEnvelopeID returns a random 128-bit hex id.
func NewEnvelopeID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err))
	}
	return hex.EncodeToString(b[:])
}

// NewEnvelope builds an envelope from id's instance with a JSON payload.
func NewEnvelope(id *Identity, kind string, from, to Endpoint, ttl time.Duration, payload any) (*Envelope, error) {
	from.Instance = id.ID()
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	return &Envelope{
		V: EnvelopeVersion, ID: NewEnvelopeID(), Kind: kind,
		From: from, To: to,
		CreatedAt: now, ExpiresAt: now.Add(ttl),
		Payload: raw,
	}, nil
}

// Seal encrypts env's payload to the recipient's identity key, then encodes
// and signs the envelope with id. env.From.Instance must be id's own and
// recipient must be the key of env.To.Instance. env itself is not modified.
func Seal(id *Identity, env *Envelope, recipient ed25519.PublicKey) (*Sealed, error) {
	if env.From.Instance != id.ID() {
		return nil, errors.New("envelope from.instance does not match signing identity")
	}
	if InstanceID(recipient) != env.To.Instance {
		return nil, errors.New("recipient key does not match envelope to.instance")
	}
	payload := env.Payload
	if len(payload) == 0 {
		payload = json.RawMessage("{}")
	}
	enc, err := encryptPayload(recipient, env.ID, headerAAD(env), payload)
	if err != nil {
		return nil, err
	}
	wire := *env
	wire.Payload = nil
	wire.Enc = enc
	raw, err := json.Marshal(&wire)
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxEnvelopeBytes {
		return nil, fmt.Errorf("%w (%d bytes)", ErrTooLarge, len(raw))
	}
	return &Sealed{Env: raw, Sig: ed25519.Sign(id.Priv, raw)}, nil
}

// ErrTooLarge is returned by Seal when the encoded envelope exceeds
// MaxEnvelopeBytes.
var ErrTooLarge = errors.New("envelope too large")

// Errors returned by Open.
var (
	ErrBadSignature = errors.New("envelope signature does not verify")
	ErrWrongSender  = errors.New("envelope from.instance does not match the signing key")
	ErrWrongTarget  = errors.New("envelope is addressed to another instance")
	ErrExpired      = errors.New("envelope expired")
	ErrMalformed    = errors.New("malformed envelope")
)

// Open verifies s against the sender's pinned key and that it is addressed
// to self, then decrypts its payload. now bounds expiry.
func Open(s *Sealed, senderPub ed25519.PublicKey, self *Identity, now time.Time) (*Envelope, error) {
	if len(s.Env) == 0 || len(s.Env) > MaxEnvelopeBytes || len(senderPub) != ed25519.PublicKeySize {
		return nil, ErrMalformed
	}
	if !ed25519.Verify(senderPub, s.Env, s.Sig) {
		return nil, ErrBadSignature
	}
	var env Envelope
	if err := json.Unmarshal(s.Env, &env); err != nil {
		return nil, ErrMalformed
	}
	if env.V != EnvelopeVersion || env.ID == "" || env.Kind == "" {
		return nil, ErrMalformed
	}
	if env.From.Instance != InstanceID(senderPub) {
		return nil, ErrWrongSender
	}
	if env.To.Instance != self.ID() {
		return nil, ErrWrongTarget
	}
	if !env.ExpiresAt.IsZero() && now.After(env.ExpiresAt) {
		return nil, ErrExpired
	}
	// Plaintext payloads are not accepted: the hub must only ever route
	// ciphertext.
	if len(env.Payload) != 0 || env.Enc == nil {
		return nil, ErrMalformed
	}
	pt, err := decryptPayload(self, env.ID, headerAAD(&env), env.Enc)
	if err != nil {
		return nil, err
	}
	env.Payload, env.Enc = pt, nil
	return &env, nil
}

// DecodePayload unmarshals env.Payload into v.
func (e *Envelope) DecodePayload(v any) error {
	if err := json.Unmarshal(e.Payload, v); err != nil {
		return fmt.Errorf("%w: payload: %v", ErrMalformed, err)
	}
	return nil
}

// SessionOpenPayload requests access to one stable agent's current pane.
// Session and Incarnation pin discovery to one launch; it cannot follow a restart.
//
// ShareSize says the viewer reports its size in Resize frames and accepts the
// window's shared size (Resize) and the other clients (Status) in return: the
// window takes, per axis, the smallest size across every attached client.
// TakeOver first disconnects the other clients, so the viewer is the only
// one; it needs the sessions.takeover grant. Receivers that predate both
// ignore them and pin the viewer.
//
// Shell, when set, asks for a tclaude shell instead of the agent's pane
// (CapSessionsShell): ShellGroup for the group's shell in its default
// directory (Agent empty), or ShellStart/ShellCurrent/ShellWorktree for that
// member agent's directory shell. The receiver creates it if it is not
// running, as a local click does. Session and Incarnation stay empty.
type SessionOpenPayload struct {
	Shell       string `json:"shell,omitempty"`
	FixedSize   bool   `json:"fixed_size,omitempty"`
	ShareSize   bool   `json:"share_size,omitempty"`
	TakeOver    bool   `json:"take_over,omitempty"`
	Agent       string `json:"agent"`
	Session     string `json:"session"`
	Incarnation string `json:"incarnation"`
	Group       string `json:"group"`
	Stream      string `json:"stream"`
	Key         []byte `json:"key"`
	ReadOnly    bool   `json:"read_only"`
	Cols        int    `json:"cols"`
	Rows        int    `json:"rows"`
}

// The shells a SessionOpenPayload may name.
const (
	ShellGroup    = "group"
	ShellStart    = "start"
	ShellCurrent  = "current"
	ShellWorktree = "worktree"
)

// ValidShell reports whether s names a shell (blank: the agent's own pane).
func ValidShell(s string) bool {
	switch s {
	case ShellGroup, ShellStart, ShellCurrent, ShellWorktree:
		return true
	}
	return false
}

// SessionAnswerPayload accepts or refuses a SessionOpenPayload. SharedSize
// says the receiver honours ShareSize. Others describes, generically, what
// else is attached at open (at most MaxSessionOthers entries); later changes
// arrive as Status frames.
type SessionAnswerPayload struct {
	Files      bool     `json:"files,omitempty"`
	SharedSize bool     `json:"shared_size,omitempty"`
	Others     []string `json:"others,omitempty"`
	Cols       int      `json:"cols,omitempty"`
	Rows       int      `json:"rows,omitempty"`
	Stream     string   `json:"stream"`
	OK         bool     `json:"ok"`
	Key        []byte   `json:"key,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// MaxSessionOthers bounds SessionAnswerPayload.Others and SessionStatus.Others.
const MaxSessionOthers = 4

// SessionStatus is the JSON body of a terminal Status frame: what else is
// attached to the session now, sent to a ShareSize viewer when it changes.
type SessionStatus struct {
	Others []string `json:"others"`
}

// ModelOpenPayload binds one model HTTP exchange to a named gateway.
// Version 1 mandates routebroker credits. Version 2 adds dialect negotiation
// and authenticated control-only probes. There is no raw TCP fallback.
type ModelOpenPayload struct {
	Probe      bool   `json:"probe,omitempty"`
	Dialect    string `json:"dialect,omitempty"`
	Lease      string `json:"lease,omitempty"`
	Generation string `json:"generation,omitempty"`
	Version    int    `json:"version"`
	Stream     string `json:"stream"`
	Key        []byte `json:"key"`
	Proxy      string `json:"proxy"`
	Session    string `json:"session"`
}
type ModelAnswerPayload struct {
	Stream string `json:"stream"`
	Key    []byte `json:"key,omitempty"`
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

// ModelLeasePayload is sealed daemon-to-daemon control, never a worker bearer.
type ModelLeasePayload struct {
	Lease      string `json:"lease"`
	Request    string `json:"request"`
	Kind       string `json:"kind"`
	Proxy      string `json:"proxy"`
	Worker     string `json:"worker"`
	Session    string `json:"session"`
	Generation string `json:"generation"`
	Revoke     bool   `json:"revoke,omitempty"`
}
type ModelLeaseAnswerPayload struct {
	OK bool `json:"ok"`
}
