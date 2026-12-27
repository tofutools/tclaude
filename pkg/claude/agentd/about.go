package agentd

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/common/aboutpic"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// What agents and the operator say of themselves (docs/about.md, db/about.go): served to
// agents and the CLI on the daemon's socket, and to the operator's dashboard. An agent
// changes its own (self.about), an owner those in their group (groups.members.about), and
// nobody but the operator the operator's.

var aboutRoutes = []struct {
	pattern string
	handler func(http.ResponseWriter, *http.Request, aboutOf)
}{
	{"GET /v1/about/{who}", handleAbout},
	{"PATCH /v1/about/{who}", handleAboutChange},
	{"GET /v1/about/{who}/picture", handleAboutPicture},
	{"POST /v1/about/{who}/picture", handleAboutPictureChange},
}

func registerAboutRoutes(mux *http.ServeMux) {
	for _, route := range aboutRoutes {
		mux.HandleFunc(route.pattern, aboutRoute(route.handler))
	}
}

func registerDashboardAboutRoutes(mux *http.ServeMux) {
	for _, route := range aboutRoutes {
		mux.HandleFunc(route.pattern, dashboardProcessRoute(aboutRoute(route.handler)))
	}
}

// aboutOf is whom a request is about, and who asks.
type aboutOf struct {
	by chatCaller
	// participant is an agent id or db.ChatOperator, conv the agent's conversation.
	participant, conv string
}

// aboutRoute finds out whom {who} means: "me", "operator" or the operator's name, or an agent
// by its id or name. Who is not shown to the caller is not there for it.
func aboutRoute(fn func(http.ResponseWriter, *http.Request, aboutOf)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if requestFromPeerNode(r) {
			writeError(w, http.StatusForbidden, "about_local", "what agents say of themselves cannot be reached from another machine")
			return
		}
		of := aboutOf{by: chatCaller{ID: db.ChatOperator}}
		if !callerIsHuman(r) {
			of.by.Conv = confirmedAgentConv(r)
			if of.by.Conv == "" {
				// The shared gate has the right refusal.
				if _, ok := requirePermission(w, r, PermSelfAbout); ok {
					writeError(w, http.StatusForbidden, "auth", "could not tell who is calling")
				}
				return
			}
			id, err := db.AgentIDForConv(of.by.Conv)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "io", err.Error())
				return
			}
			if id == "" {
				writeError(w, http.StatusForbidden, "auth", "this needs an enrolled agent")
				return
			}
			of.by.ID = id
		}
		who := strings.TrimPrefix(strings.TrimSpace(r.PathValue("who")), "@")
		switch {
		case who == "me":
			of.participant, of.conv = of.by.ID, of.by.Conv
		case isOperatorsName(who):
			of.participant = db.ChatOperator
		default:
			found, matches, err := agent.ResolveSelectorCached(who)
			if err != nil {
				if len(matches) > 0 && of.by.operator() {
					writeError(w, http.StatusConflict, "ambiguous", err.Error())
					return
				}
				writeAboutNotFound(w, who)
				return
			}
			of.conv = found.ConvID
			if of.participant, err = db.AgentIDForConv(found.ConvID); err != nil {
				writeError(w, http.StatusInternalServerError, "io", err.Error())
				return
			}
			shown := of.participant != "" && (of.by.operator() || of.participant == of.by.ID)
			if of.participant != "" && !shown {
				shows, err := peersShownTo(r, of.by)
				if err != nil {
					writeError(w, http.StatusInternalServerError, "io", err.Error())
					return
				}
				shown = shows(found.ConvID)
			}
			if !shown {
				writeAboutNotFound(w, who)
				return
			}
		}
		// The log would look for an agent of that name, and find one where the operator is meant.
		if setAuditTargetLabel(r, of.participant); of.conv != "" {
			setAuditTargetConv(r, of.conv)
			setAuditTargetLabel(r, chatParticipantName(of.participant))
		}
		fn(w, r, of)
	}
}

func writeAboutNotFound(w http.ResponseWriter, who string) {
	writeError(w, http.StatusNotFound, "not_found", "no one agent that you see is called "+noticeField(who, 60)+"; an agent's id works too")
}

// mayChange gates a change, or answers with a refusal.
func (of aboutOf) mayChange(w http.ResponseWriter, r *http.Request) bool {
	ok := true
	switch {
	case of.by.operator():
	case of.participant == db.ChatOperator:
		// No permission reaches this, so that none has to be named here.
		writeError(w, http.StatusForbidden, "operator_only", "only the operator changes what is said of the operator")
		return false
	case of.participant == of.by.ID:
		_, ok = requirePermission(w, r, PermSelfAbout)
	default:
		_, ok = requireCrossAgentPermission(w, r, PermAgentAbout, of.conv)
	}
	return ok
}

type aboutJSON struct {
	ID string `json:"id"`
	// Name is what they are called now, the operator without "(operator)".
	Name  string `json:"name"`
	About string `json:"about,omitempty"`
	Emoji string `json:"emoji,omitempty"`
	Color string `json:"color,omitempty"`
	// Picture is the version of the image, for its address.
	Picture   string             `json:"picture,omitempty"`
	Status    *agent.AboutStatus `json:"status,omitempty"`
	UpdatedAt string             `json:"updated_at,omitempty"`
}

func aboutStatusOf(a *db.About) *agent.AboutStatus {
	if !a.HasStatus(time.Now()) {
		return nil
	}
	return &agent.AboutStatus{Emoji: a.StatusEmoji, Text: a.StatusText, Until: rfc3339(a.StatusUntil)}
}

// dashboardAbout is one entry of the snapshot. Name is only the operator's: an agent's title
// stands in the snapshot already.
type dashboardAbout struct {
	Name    string             `json:"name,omitempty"`
	About   string             `json:"about,omitempty"`
	Emoji   string             `json:"emoji,omitempty"`
	Color   string             `json:"color,omitempty"`
	Picture string             `json:"picture,omitempty"`
	Status  *agent.AboutStatus `json:"status,omitempty"`
}

func collectAboutSnapshot() map[string]dashboardAbout {
	all, err := db.ListAbout()
	if err != nil {
		slog.Warn("about: read for the dashboard", "error", err)
		return nil
	}
	out := make(map[string]dashboardAbout, len(all))
	for _, a := range all {
		one := dashboardAbout{Name: a.Name, About: a.Text, Emoji: a.Emoji, Color: a.Color, Picture: a.Picture, Status: aboutStatusOf(a)}
		if one != (dashboardAbout{}) {
			out[a.Participant] = one
		}
	}
	return out
}

func aboutView(a *db.About) aboutJSON {
	out := aboutJSON{ID: a.Participant, Name: a.Name, About: a.Text, Emoji: a.Emoji, Color: a.Color, Picture: a.Picture,
		Status: aboutStatusOf(a), UpdatedAt: rfc3339(a.UpdatedAt)}
	if out.Name == "" {
		out.Name = chatParticipantName(a.Participant)
	}
	return out
}

func writeAbout(w http.ResponseWriter, a *db.About, err error) {
	var invalid *db.AboutInvalidError
	switch {
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "io", err.Error())
	default:
		writeJSON(w, http.StatusOK, aboutView(a))
	}
}

func handleAbout(w http.ResponseWriter, _ *http.Request, of aboutOf) {
	a, err := db.GetAbout(of.participant)
	writeAbout(w, a, err)
}

// handleAboutChange changes what the body has; an empty text takes that away.
func handleAboutChange(w http.ResponseWriter, r *http.Request, of aboutOf) {
	if !of.mayChange(w, r) {
		return
	}
	var body struct {
		Name  *string `json:"name"`
		About *string `json:"about"`
		Emoji *string `json:"emoji"`
		Color *string `json:"color"`
		// Picture can only be "": an image comes with its own request.
		Picture *string `json:"picture"`
		// Status is changed as a whole.
		Status *agent.AboutStatus `json:"status"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	if body.Picture != nil && *body.Picture != "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "an image is sent to the picture's own address")
		return
	}
	var until time.Time
	if body.Status != nil && body.Status.Until != "" {
		var err error
		if until, err = time.Parse(time.RFC3339, body.Status.Until); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", "the status's end is no time: "+err.Error())
			return
		}
		if !until.After(time.Now()) {
			writeError(w, http.StatusBadRequest, "invalid_arg", "the status's end is in the past")
			return
		}
	}
	a, err := db.ChangeAbout(of.participant, nil, func(a *db.About) {
		for _, f := range []struct{ to, from *string }{{&a.Name, body.Name}, {&a.Text, body.About}, {&a.Picture, body.Picture}, {&a.Emoji, body.Emoji}} {
			if f.from != nil {
				*f.to = *f.from
			}
		}
		if strings.TrimSpace(a.Emoji) == "" {
			a.Color = ""
		}
		if body.Color != nil {
			a.Color = *body.Color
		}
		if body.Status != nil {
			a.StatusEmoji, a.StatusText, a.StatusUntil = body.Status.Emoji, body.Status.Text, until
		}
	})
	writeAbout(w, a, err)
}

func handleAboutPictureChange(w http.ResponseWriter, r *http.Request, of aboutOf) {
	if !of.mayChange(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, aboutpic.MaxBytes)
	stop, timedOut := limitUploadTime(w, body)
	data, err := io.ReadAll(body)
	stop()
	var large *http.MaxBytesError
	switch {
	case errors.As(err, &large):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "a picture has at most "+strconv.Itoa(aboutpic.MaxBytes>>20)+" MB")
		return
	case err != nil || timedOut.Load():
		writeError(w, http.StatusBadRequest, "invalid_arg", "the picture did not arrive whole")
		return
	}
	pictures, err := aboutpic.Cut(r.Context(), data)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_picture", err.Error())
		return
	}
	a, err := db.ChangeAbout(of.participant, &pictures, func(*db.About) {})
	writeAbout(w, a, err)
}

// handleAboutPicture serves the image that ?v= names, so that a browser may keep it for good.
// Without a version it is the one that is there now.
func handleAboutPicture(w http.ResponseWriter, r *http.Request, of aboutOf) {
	size := aboutpic.Small
	switch r.URL.Query().Get("size") {
	case "", "small":
	case "large":
		size = aboutpic.Large
	default:
		writeError(w, http.StatusBadRequest, "invalid_arg", "size is small or large")
		return
	}
	version, keep := r.URL.Query().Get("v"), "private, max-age=31536000, immutable"
	if version == "" {
		a, err := db.GetAbout(of.participant)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		version, keep = a.Picture, "private, no-cache"
	}
	png, err := db.AboutPicture(of.participant, version, size)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if png == nil {
		writeError(w, http.StatusNotFound, "not_found", "there is no such picture")
		return
	}
	h := w.Header()
	h.Set("Content-Type", aboutpic.ContentType)
	h.Set("Content-Length", strconv.Itoa(len(png)))
	h.Set("Cache-Control", keep)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = w.Write(png)
}

// operatorCalled is the operator for the eye of an agent: "Kari (operator)", or "operator"
// while they have not said a name.
func operatorCalled() string {
	if name := db.OperatorName(); name != "" {
		return name + " (" + db.ChatOperator + ")"
	}
	return db.ChatOperator
}

// isOperatorsName: the word means the operator, by the name that they gave themselves too,
// or as they are shown.
func isOperatorsName(word string) bool {
	return slices.Contains(chatOperatorNames(), chatFold(strings.TrimSpace(word)))
}

// operatorStatus is the operator's status for an agent that asks them something, nil for none.
func operatorStatus() *agent.AboutStatus {
	a, err := db.GetAbout(db.ChatOperator)
	if err != nil {
		return nil
	}
	return aboutStatusOf(a)
}
