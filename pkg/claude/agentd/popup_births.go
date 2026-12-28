package agentd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/configbundle"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// What the popup of a gate says first when the request makes agents, or a role or profile that
// new agents get their rights by. The words are those of the handler's own popup (askToHandOut),
// which is then not needed: the operator is asked once.

// birth adds what new agents get. The handler compares it with what it gives in the end.
func (s *rightsSummary) birth(says string) error {
	for line := range strings.SplitSeq(says, "\n") {
		if len(line) > maxShownScope+200 {
			return errUnclearRequest{"the scope of a permission is too long to be shown"}
		}
		s.lines = append(s.lines, onOneLine(line))
	}
	s.shown.birth = says
	return nil
}

// unclear is a request that the handler would refuse after the popup.
func unclear(fail *spawnFailure) error { return errUnclearRequest{clipRunes(fail.Msg, 300)} }

// spawn works out the new agent by the steps of the handler (handleGroupSpawn), without
// anything that asks, writes or starts.
func (s *rightsSummary) spawn(r *http.Request, body *agentwire.SpawnRequest) error {
	g, err := db.GetAgentGroupByName(s.named)
	if err != nil || g == nil {
		return errUnclearRequest{"the group cannot be read"}
	}
	req := &spawnRequest{g: g, body: *body}
	if p := peerFromContext(r.Context()); p != nil {
		req.spawnerConvID = p.ConvID
	}
	for _, step := range []func() *spawnFailure{
		req.normalizeInitialMessage, req.normalizeName, req.normalizePermissionOverrides, req.resolveProfileTiers,
	} {
		if fail := step(); fail != nil {
			return unclear(fail)
		}
	}
	if req.h, err = resolveSpawnHarness(req.body.Harness); err != nil {
		return errUnclearRequest{clipRunes(err.Error(), 200)}
	}
	req.resolveName()
	identity, _, fail := req.resolveBirth(r, false, nil)
	if fail != nil {
		return unclear(fail)
	}
	if err := s.birth(req.sayNew(identity)); err != nil {
		return err
	}
	for _, tier := range req.profileTiers {
		if tier.profile != nil {
			s.add("Spawn profile: %s", quoted(tier.profile.Name))
			break
		}
	}
	chat, err := theChat.Starts.Say(r, req.forChat(r, identity))
	if err != nil {
		return errUnclearRequest{clipRunes(err.Error(), 200)}
	}
	if chat != "" {
		s.add("%s", chat)
	}
	return nil
}

// sayNew is what the agent of the spawn gets.
func (req *spawnRequest) sayNew(identity core.LaunchIdentity) string {
	who := "A new agent in the group " + req.g.Name
	if req.body.NonInteractive {
		who = "A one-shot run in the group " + req.g.Name
	}
	if req.body.Name != "" {
		who = fmt.Sprintf("%s, named %s", who, strconv.Quote(clipRunes(req.body.Name, 80)))
	}
	return sayBirth(who, identity.IsOwner, identity.Overrides)
}

func (s *rightsSummary) scribe(body *scribeSummonRequest) error {
	if body.Scope != nil && strings.TrimSpace(body.Scope.Kind) == stewardScopeKind {
		return errUnclearRequest{"only the operator summons a Steward"}
	}
	overrides, wrong := scribeOverrides(body, false)
	if wrong != "" {
		return errUnclearRequest{clipRunes(wrong, 300)}
	}
	return s.birth(sayScribe(body.Name, overrides))
}

func (s *rightsSummary) role(body *roleJSON) error {
	var before *db.Role
	if s.named != "" {
		var err error
		if before, err = db.GetRole(s.named); err != nil || before == nil {
			return errUnclearRequest{"there is no role " + quoted(s.named)}
		}
	}
	after, fail := buildRoleFromJSON(*body)
	if fail != nil {
		return unclear(fail)
	}
	return s.birth(sayRole(before, after))
}

// planned says what an import gives that the caller may not by itself, by a dry run of its plan.
// It adds nothing when there is no such thing.
func (s *rightsSummary) planned(r *http.Request, run func(caller string, plan *handOutPlan) *spawnFailure) error {
	caller := ""
	if p := peerFromContext(r.Context()); p != nil {
		caller = p.ConvID
	}
	plan := &handOutPlan{dry: true}
	if fail := run(caller, plan); fail != nil && fail != plan.refusal {
		return unclear(fail)
	}
	if !plan.open() {
		return nil
	}
	return s.birth(strings.Join(plan.says, "\n"))
}

// has names all that a file brings, as the rights before it are only those that the caller lacks.
func (s *rightsSummary) has(items []string) {
	const most = 40
	more := ""
	if len(items) > most {
		more = fmt.Sprintf(" and %d more", len(items)-most)
		items = items[:most]
	}
	named := make([]string, 0, len(items))
	for _, item := range items {
		named = append(named, quoted(item))
	}
	if len(named) > 0 {
		s.add("The file has %s%s", strings.Join(named, ", "), more)
	}
}

func (s *rightsSummary) template(r *http.Request, env templateExportEnvelope) error {
	name := env.Template.Name
	if as := strings.TrimSpace(r.URL.Query().Get("as")); as != "" {
		name = as
	}
	env.Profiles = normalizeLegacyProfileDisabledState(env.Profiles, env.FormatVersion, 3)
	names := []string{"templates/" + name}
	for _, rl := range env.Roles {
		names = append(names, "roles/"+rl.Name)
	}
	for _, p := range env.Profiles {
		names = append(names, "profiles/"+p.Name)
	}
	defer func() { s.has(names) }()
	return s.planned(r, func(caller string, plan *handOutPlan) *spawnFailure {
		return judgeEmbedded(caller, name, r.URL.Query().Get("update") == "true", env, plan)
	})
}

func (s *rightsSummary) bundle(r *http.Request, in configBundleRequest) error {
	if !in.Apply {
		return nil
	}
	var names []string
	defer func() { s.has(names) }()
	return s.planned(r, func(caller string, plan *handOutPlan) *spawnFailure {
		unresolved, kind, err := in.prepare()
		if err != nil {
			return &spawnFailure{Status: http.StatusBadRequest, Kind: kind, Msg: err.Error()}
		}
		for _, section := range configbundle.Sections {
			for _, item := range in.Bundle.Sections[section] {
				names = append(names, section+"/"+item.Name)
			}
		}
		answer := httptest.NewRecorder()
		if importConfigBundle(answer, r, caller, in, unresolved, plan) {
			// Only the reason: the rest of the answer shows what is stored here.
			var why struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(answer.Body.Bytes(), &why)
			return &spawnFailure{Status: answer.Code, Kind: "invalid_item", Msg: why.Error}
		}
		return nil
	})
}

func (s *rightsSummary) rename(body *libraryRenameReq) error {
	req := *body
	req.Name, req.To = strings.TrimSpace(req.Name), strings.TrimSpace(req.To)
	if fail := renameBlocked(req); fail != nil {
		return unclear(fail)
	}
	unknown := errUnclearRequest{"there is no such item " + quoted(req.Name)}
	switch req.Kind {
	case "roles":
		before, after, err := roleRenamed(req)
		if err != nil || before == nil {
			return unknown
		}
		return s.birth(sayRole(before, after))
	case "profiles":
		before, after, err := profileRenamed(req)
		if err != nil || before == nil {
			return unknown
		}
		says, err := sayProfile(before, after, libraryReach)
		if err != nil {
			return errUnclearRequest{"the rights of its roles cannot be read"}
		}
		return s.birth(says)
	}
	s.add("Renames %s to %s (%s)", quoted(req.Name), quoted(req.To), quoted(req.Kind))
	return nil
}

func (s *rightsSummary) profile(body *spawnProfileJSON) error {
	var before *db.SpawnProfile
	if s.named != "" {
		var err error
		if before, err = db.ResolveSpawnProfile(s.named); err != nil || before == nil {
			return errUnclearRequest{"there is no spawn profile " + quoted(s.named)}
		}
	}
	after, fail := buildProfileFromJSON(*body)
	if fail != nil {
		return unclear(fail)
	}
	says, err := sayProfile(before, after, libraryReach)
	if err != nil {
		return errUnclearRequest{"the rights of its roles cannot be read"}
	}
	return s.birth(says)
}
