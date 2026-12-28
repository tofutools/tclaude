package agentd

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
)

// The operator's page for the hooks and filters that repositories name: what waits, what is allowed,
// allow and take back. Only this node's operator, in this node's dashboard: there is no /v1 route, no
// permission opens it, and a linked machine is refused whatever its trust.
func registerDashboardGitProgramRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/git-programs", dashboardGitProgramRoute("see the hooks of repositories", handleGitProgramList))
	mux.HandleFunc("GET /api/git-programs/worktree", dashboardGitProgramRoute("see the hooks of repositories", handleGitProgramsForWorktree))
	mux.HandleFunc("PUT /api/git-programs/without-asking", dashboardGitProgramRoute("run the hooks of repositories without asking", handleGitProgramsWithoutAsking))
	mux.HandleFunc("GET /api/git-programs/{id}", dashboardGitProgramRoute("see the hooks of repositories", handleGitProgramGet))
	mux.HandleFunc("POST /api/git-programs/{id}/allow", dashboardGitProgramRoute("allow a repository's hook", handleGitProgramAllow))
	mux.HandleFunc("DELETE /api/git-programs/{id}", dashboardGitProgramRoute("take back an allowed hook", handleGitProgramDisallow))
}

func dashboardGitProgramRoute(action string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !checkDashboardAuth(w, r) {
			return
		}
		if fromLinkedMachine(r) {
			writeError(w, http.StatusForbidden, "auth", "a repository's hooks are allowed on their own machine")
			return
		}
		r = asDashboardHumanPeer(r)
		if !requireHuman(w, r, action) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

// gitProgramsForWorktree finds what making a worktree of a repository would run:
// its post-checkout hook and its filters, not what only a pull runs.
var gitProgramsForWorktree = func(context.Context, string) ([]gitallow.Program, error) { return nil, nil }

// GET /api/git-programs/worktree?repo=<folder> says what a new worktree there would leave out.
func handleGitProgramsForWorktree(w http.ResponseWriter, r *http.Request) {
	repo := expandTilde(r.URL.Query().Get("repo"))
	if !filepath.IsAbs(repo) {
		writeError(w, http.StatusBadRequest, "invalid_arg", "repo needs the folder's whole path")
		return
	}
	on, err := gitallow.WithoutAsking()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if on {
		writeJSON(w, http.StatusOK, map[string]any{"git_left_out": []gitallow.Note{}})
		return
	}
	programs, err := gitProgramsForWorktree(r.Context(), repo)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "git", err.Error())
		return
	}
	_, leftOut, err := gitallow.Check(programs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if leftOut == nil {
		leftOut = []gitallow.Note{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"git_left_out": leftOut})
}

type gitProgramView struct {
	ID     string `json:"id"`
	Repo   string `json:"repo"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Origin string `json:"origin,omitempty"`
	File   string `json:"file,omitempty"`
	// Fingerprint tells two contents of one hook apart, and is what allowing names.
	Fingerprint string    `json:"fingerprint"`
	Refused     string    `json:"refused,omitempty"` // why it can't be allowed: too_long, binary
	SeenAt      time.Time `json:"seen_at"`
	AllowedAt   time.Time `json:"allowed_at,omitzero"`
	Changed     bool      `json:"changed,omitempty"` // waits, while other content of it is allowed
}

func gitProgramViewOf(p *db.GitProgram) gitProgramView {
	return gitProgramView{ID: strconv.FormatInt(p.ID, 10), Repo: p.Repo, Kind: p.Kind, Name: p.Name, Origin: p.Origin,
		File: p.File, Fingerprint: p.Fingerprint, Refused: p.Refused, SeenAt: p.SeenAt, AllowedAt: p.AllowedAt}
}

func gitProgramViews(list []*db.GitProgram) []gitProgramView {
	out := make([]gitProgramView, 0, len(list))
	for _, p := range list {
		out = append(out, gitProgramViewOf(p))
	}
	return out
}

func handleGitProgramList(w http.ResponseWriter, _ *http.Request) {
	waiting, err := db.ListGitPrograms(false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	allowed, err := db.ListGitPrograms(true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	type which struct{ repo, kind, name string }
	has := map[which]bool{}
	for _, p := range allowed {
		has[which{p.Repo, p.Kind, p.Name}] = true
	}
	waits := gitProgramViews(waiting)
	for i, p := range waits {
		waits[i].Changed = has[which{p.Repo, p.Kind, p.Name}]
	}
	on, err := gitallow.WithoutAsking()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"without_asking": on, "waiting": waits, "allowed": gitProgramViews(allowed)})
}

// PUT /api/git-programs/without-asking is the switch for running all of them without asking.
func handleGitProgramsWithoutAsking(w http.ResponseWriter, r *http.Request) {
	var body struct {
		On *bool `json:"on"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || body.On == nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "on needs true or false")
		return
	}
	if err := db.SetGitProgramsWithoutAsking(*body.On, time.Now()); err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	setAuditDetail(r, map[bool]string{true: "on", false: "off"}[*body.On])
	writeJSON(w, http.StatusOK, map[string]any{"without_asking": *body.On})
}

// gitProgramContent is what the operator reads before allowing. A binary's text is empty.
type gitProgramContent struct {
	Content     string `json:"content"`
	File        string `json:"file,omitempty"`
	FileContent string `json:"file_content,omitempty"`
}

func gitProgramContentOf(p *db.GitProgram) gitProgramContent {
	if p.Refused == db.GitProgramBinary {
		return gitProgramContent{}
	}
	return gitProgramContent{Content: string(p.Content), File: p.File, FileContent: string(p.FileContent)}
}

func gitProgramID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_arg", "no such entry")
		return 0, false
	}
	return id, true
}

func handleGitProgramGet(w http.ResponseWriter, r *http.Request) {
	id, ok := gitProgramID(w, r)
	if !ok {
		return
	}
	p, before, err := db.GetGitProgram(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if p == nil {
		writeError(w, http.StatusNotFound, "not_found", "this entry is gone; do again what left it out")
		return
	}
	out := struct {
		gitProgramView
		Now gitProgramContent `json:"now"`
		// Before is what was allowed last for the same repository, kind and name.
		Before *gitProgramContent `json:"before,omitempty"`
		// CallsMore names what it seems to start besides itself.
		CallsMore []string `json:"calls_more,omitempty"`
	}{gitProgramView: gitProgramViewOf(p), Now: gitProgramContentOf(p),
		CallsMore: gitallow.CallsMore(gitallow.Program{Content: p.Content, File: p.File, FileContent: p.FileContent})}
	if before != nil {
		c := gitProgramContentOf(before)
		out.Before = &c
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/git-programs/{id}/allow takes the fingerprint of what was shown, never content.
func handleGitProgramAllow(w http.ResponseWriter, r *http.Request) {
	id, ok := gitProgramID(w, r)
	if !ok {
		return
	}
	var body struct {
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || body.Fingerprint == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "the fingerprint of what was shown is missing")
		return
	}
	p, err := db.AllowGitProgram(id, body.Fingerprint, time.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if p == nil {
		writeError(w, http.StatusConflict, "changed", "this isn't what was shown any more, or it can't be allowed; look again")
		return
	}
	auditGitProgram(r, p)
	writeJSON(w, http.StatusOK, gitProgramViewOf(p))
}

func handleGitProgramDisallow(w http.ResponseWriter, r *http.Request) {
	id, ok := gitProgramID(w, r)
	if !ok {
		return
	}
	p, err := db.DisallowGitProgram(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if p == nil {
		writeError(w, http.StatusNotFound, "not_found", "it isn't allowed any more")
		return
	}
	auditGitProgram(r, p)
	writeJSON(w, http.StatusOK, gitProgramViewOf(p))
}

// auditGitProgram says which program it was, with the start of its fingerprint, not its content.
func auditGitProgram(r *http.Request, p *db.GitProgram) {
	setAuditTargetLabel(r, filepath.Base(filepath.Dir(p.Repo)))
	setAuditDetail(r, p.Kind+" "+strconv.Quote(p.Name)+" of "+strconv.Quote(p.Repo)+" ("+p.Fingerprint[:12]+")")
}
