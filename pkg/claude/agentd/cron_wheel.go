package agentd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// A cron job or a trigger's message action can send a message drawn from a
// wheel of context instead of fixed text (tk_decec661). Each recipient gets
// its own draw, so a group job deals every member from that member's own
// shuffle bag. The job's fixed body, if any, is sent before the drawn entry
// as a prefix. Every draw is recorded (wheel_draws) with the message it went
// out in, which the cron run logs and the trigger firing history show.

// cronStatusWheelUnavailable is the run status of a firing whose wheel is
// gone, disabled, empty, or no longer readable by the job's owner. Nothing is
// sent; the run's error says which.
const cronStatusWheelUnavailable = "wheel_unavailable"

// lookupWheel reads a wheel, nil when it does not exist.
func lookupWheel(id string) (*db.Wheel, error) {
	wh, err := db.GetWheel(id)
	if errors.Is(err, db.ErrWheelNotFound) {
		return nil, nil
	}
	return wh, err
}

// wheelRefusal says why a wheel cannot be drawn from right now, "" when it
// can. ownerConv is the agent the drawing job or trigger acts as, "" for one
// the operator owns (always allowed to read).
func wheelRefusal(w *db.Wheel, ownerConv string) string {
	if w == nil {
		return "wheel not found"
	}
	if !w.Enabled {
		return fmt.Sprintf("wheel %q is disabled", w.Name)
	}
	if ownerConv != "" && !CanAgentReadWheel(peerAgentID(ownerConv), w) {
		return fmt.Sprintf("the owner can no longer read wheel %q", w.Name)
	}
	for _, e := range w.Entries {
		if e.Weight > 0 {
			return ""
		}
	}
	return fmt.Sprintf("wheel %q has no entry to draw", w.Name)
}

// wheelDrawErrorText maps a draw error to the refusal text the run shows.
func wheelDrawErrorText(err error) string {
	switch {
	case errors.Is(err, db.ErrWheelNotFound):
		return "wheel not found"
	case errors.Is(err, db.ErrWheelDisabled):
		return "wheel is disabled"
	case errors.Is(err, db.ErrWheelEmpty):
		return "wheel has no entry to draw"
	}
	return "draw failed: " + err.Error()
}

// wheelMessageBody is what a drawn entry is sent as: the fixed prefix, a
// blank line, then the entry text.
func wheelMessageBody(prefix, entryText string) string {
	if strings.TrimSpace(prefix) == "" {
		return entryText
	}
	return strings.TrimRight(prefix, "\n") + "\n\n" + entryText
}

// plainWheelName is a wheel's name without what could end the line or the quotes that it stands
// in, or be filled in by a trigger's template: agents give names too.
func plainWheelName(name string) string {
	return oneLine(strings.Map(func(r rune) rune {
		if r == '"' || r == '{' || r == '}' {
			return -1
		}
		return r
	}, name))
}

func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// wheelLocked says whether the operator has locked the wheel. When that cannot be read it is
// not, so that a message rather has the line of asWheelWords than lacks it.
func wheelLocked(id string) bool {
	locked, err := db.GroupResourceLocks(resourceKindWheel)
	return err == nil && locked[id]
}

// asWheelWords is what of a drawn entry goes into a message of the operator's: with a line that
// says which wheel it is from. Agents can write on a wheel, so its words are not the operator's
// own. A wheel that the operator has locked holds only what they stand by, and has no such line.
// The entry comes last in the message, so all after the line is the wheel's.
func asWheelWords(wh *db.Wheel, entry db.WheelEntry) db.WheelEntry {
	name := `"` + clipRunes(plainWheelName(wh.Name), 80) + `"`
	entry.Text = "From the wheel " + name + ", which agents can edit:\n\n" + entry.Text
	if entry.Subject != "" {
		entry.Subject = "wheel " + name + ": " + oneLine(entry.Subject)
	}
	return entry
}

// cronDrawSourceID ties a cron draw to the run it was made in, so the run
// logs can show what each firing drew.
func cronDrawSourceID(jobID, runID int64) string {
	return strconv.FormatInt(jobID, 10) + "/" + strconv.FormatInt(runID, 10)
}

// cronSubject is the subject a job's message goes out under. base is the
// job's own subject, else a drawn entry's, else "cron"; it is then tagged
// with the job name so the recipient can tell a scheduled nudge from mail.
func cronSubject(j *db.AgentCronJob, entrySubject string) string {
	subject := j.Subject
	if subject == "" {
		subject = entrySubject
	}
	if subject == "" {
		subject = "cron"
	}
	if j.Name != "" {
		return "[cron:" + j.Name + "] " + subject
	}
	return "[cron] " + subject
}

// fireCronWheelJob delivers one firing of a message job whose body is drawn
// from a wheel. runID is the run row already opened for this firing. It
// returns the run status and its error detail.
func fireCronWheelJob(j *db.AgentCronJob, runID int64) (string, string) {
	wh, err := lookupWheel(j.BodyWheelID)
	if err != nil {
		return "send_failed", "wheel lookup: " + err.Error()
	}
	owner := j.OwnerConv
	if j.OperatorAuthored {
		owner = ""
	}
	if reason := wheelRefusal(wh, owner); reason != "" {
		slog.Info("cron: wheel unavailable", "job", j.ID, "wheel", j.BodyWheelID, "reason", reason)
		return cronStatusWheelUnavailable, reason
	}
	src := WheelDrawSource{Kind: "cron", ID: cronDrawSourceID(j.ID, runID)}
	// draws maps a recipient conv to the draw made for it, so the draw can be
	// tied to the message once that is queued. A draw whose message is never
	// queued (a full queue, a DB error) stays recorded without a message.
	draws := map[string]int64{}
	var refusal string
	content := func(conv string) (string, string, error) {
		marked := owner == "" && !wheelLocked(wh.ID)
		entry, drawID, err := DrawWheel(context.Background(), wh.ID, peerAgentID(conv), src)
		if err != nil {
			refusal = wheelDrawErrorText(err)
			return "", "", errors.New(refusal)
		}
		draws[conv] = drawID
		if marked {
			entry = asWheelWords(wh, entry)
		}
		return cronSubject(j, entry.Subject), wheelMessageBody(j.Body, entry.Text), nil
	}
	link := func(conv string, messageID int64) {
		if id, ok := draws[conv]; ok && messageID > 0 {
			if err := db.SetWheelDrawMessage(id, messageID); err != nil {
				slog.Warn("cron: record the draw's message", "job", j.ID, "draw", id, "error", err)
			}
		}
	}

	if j.IsGroupTarget() {
		var alive map[string]struct{}
		if !j.QueueWhenOffline {
			alive = cronLiveTmuxSessions(j.ID)
		}
		status, recipients := fireCronGroupJobWith(j, content, alive)
		for _, r := range recipients {
			link(r.ConvID, r.MessageID)
		}
		if status == "send_failed" && refusal != "" {
			return status, refusal
		}
		return status, ""
	}

	targetConv, originalTo := walkSuccession(j.TargetConv)
	if !j.QueueWhenOffline && !isConvOnlineIn(targetConv, cronLiveTmuxSessions(j.ID)) {
		return "skipped_offline", ""
	}
	subject, body, err := content(targetConv)
	if err != nil {
		return cronStatusWheelUnavailable, refusal
	}
	id, err := queueCronAgentMessage(&db.AgentMessage{
		GroupID:          j.GroupID,
		FromConv:         j.OwnerConv,
		ToConv:           targetConv,
		OriginalToConv:   originalTo,
		Subject:          subject,
		Body:             body,
		ToRecipients:     []string{targetConv},
		OperatorAuthored: j.OperatorAuthored,
	}, j.ID)
	if err != nil {
		slog.Warn("cron: queue message failed", "job", j.ID, "error", err)
		return "send_failed", err.Error()
	}
	link(targetConv, id)
	return "ok", ""
}

// fireCronWheelJobAndRecord is fireCronJobAndRecord for a wheel job: the run
// row is opened first so every draw names its run.
func fireCronWheelJobAndRecord(j *db.AgentCronJob, now time.Time) (string, error) {
	runID, err := db.InsertAgentCronRun(&db.AgentCronRun{JobID: j.ID, FiredAt: now, Status: "running"})
	if err != nil {
		return "history_failed", err
	}
	status, detail := fireCronWheelJob(j, runID)
	if err := db.FinishAgentCronRun(runID, status, detail, 0, ""); err != nil {
		slog.Warn("cron: finish run row failed", "job", j.ID, "run", runID, "error", err)
	}
	return status, db.UpdateAgentCronJobLastRun(j.ID, now, status)
}

// cronRunDraws returns the draws made in each of a job's runs, by run id. It
// reads them whatever the job draws from now, so runs from before a
// --no-wheel still show what they drew. When a page of runs drew more than
// one read returns (a large group), its runs are read one by one, so they
// do not crowd out each other.
func cronRunDraws(jobID int64, runs []*db.AgentCronRun) map[int64][]db.WheelDraw {
	const most = 500 // the most draws one read returns
	if len(runs) == 0 {
		return nil
	}
	byID := map[string]int64{}
	ids := make([]string, 0, len(runs))
	for _, r := range runs {
		s := cronDrawSourceID(jobID, r.ID)
		byID[s] = r.ID
		ids = append(ids, s)
	}
	read := func(ids []string) ([]db.WheelDraw, error) {
		return db.ListWheelDraws(db.WheelDrawFilter{Source: "cron", SourceIDs: ids, Limit: most})
	}
	draws, err := read(ids)
	if err == nil && len(draws) == most && len(ids) > 1 {
		draws = nil
		for _, id := range ids {
			one, rerr := read([]string{id})
			if rerr != nil {
				err = rerr
				break
			}
			draws = append(draws, one...)
		}
	}
	if err != nil {
		slog.Warn("cron: list the runs' draws", "job", jobID, "error", err)
		return nil
	}
	out := map[int64][]db.WheelDraw{}
	for _, d := range draws {
		out[byID[d.SourceID]] = append(out[byID[d.SourceID]], d)
	}
	return out
}

// resolveCronWheel checks a cron job's body_wheel_id on create or edit: the
// wheel exists and the caller (an agent; the operator always can) can read
// it. It writes the error response and returns false when not.
func resolveCronWheel(w http.ResponseWriter, r *http.Request, wheelID string) (*db.Wheel, bool) {
	caller, isHuman, ok := authedCaller(w, r)
	if !ok {
		return nil, false
	}
	wh, err := lookupWheel(wheelID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "wheel lookup: "+err.Error())
		return nil, false
	}
	if wh == nil || (!isHuman && !CanAgentReadWheel(peerAgentID(caller), wh)) {
		// The same answer for a wheel the caller may not read, so the id
		// is no oracle for wheels it cannot see.
		writeError(w, http.StatusNotFound, "not_found", "wheel "+wheelID+" not found")
		return nil, false
	}
	return wh, true
}

// cronWheelOwnerRefusal checks, on create and edit, that the agent a wheel
// job fires as can read its wheel, "" when it can. Each firing checks the
// owner again; without this, an operator could save a job owned by an agent
// that cannot read the wheel, which would then refuse every firing. An
// operator-authored job sends as the operator, who reads every wheel.
func cronWheelOwnerRefusal(j *db.AgentCronJob) (string, error) {
	if j.BodyWheelID == "" || j.OperatorAuthored || j.OwnerConv == "" {
		return "", nil
	}
	wh, err := lookupWheel(j.BodyWheelID)
	if err != nil || wh == nil {
		return "", err // a missing wheel was already answered as not found
	}
	if CanAgentReadWheel(peerAgentID(j.OwnerConv), wh) {
		return "", nil
	}
	return fmt.Sprintf("the job's owner (%s) cannot read wheel %q, so the job could never send; "+
		"grant it wheels.read, link the wheel to a group it is in, or own the job as the operator", agentTitleOrID(j.OwnerConv), wh.Name), nil
}

func agentTitleOrID(conv string) string {
	if id := peerAgentID(conv); id != "" {
		if t := agentTitle(id); t != "" {
			return t
		}
		return id
	}
	return conv
}

// wheelName returns a wheel's name for a read, "" when it is gone.
func wheelName(id string) string {
	if id == "" {
		return ""
	}
	wh, err := lookupWheel(id)
	if err != nil || wh == nil {
		return ""
	}
	return wh.Name
}

// wheelUsers lists the cron jobs and trigger rules that draw from a wheel, so
// core refuses to delete a wheel in use.
func wheelUsers(wheelID string) ([]db.WheelUser, error) {
	var out []db.WheelUser
	jobs, err := db.ListAgentCronJobs()
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		if j.BodyWheelID == wheelID {
			out = append(out, db.WheelUser{Kind: "cron", ID: strconv.FormatInt(j.ID, 10), Name: j.Name})
		}
	}
	rules, err := db.ListTriggerRules()
	if err != nil {
		return nil, err
	}
	for _, rule := range rules {
		for _, a := range rule.Actions {
			if a.Message != nil && a.Message.WheelID == wheelID {
				out = append(out, db.WheelUser{Kind: "trigger", ID: strconv.FormatInt(rule.ID, 10), Name: rule.Name})
				break
			}
		}
	}
	return out, nil
}

func init() { db.RegisterWheelUsers(wheelUsers) }

// drawTriggerWheel draws a trigger message action's entry for the target. It
// returns the refusal text instead when the wheel cannot be drawn from.
func drawTriggerWheel(rule *db.TriggerRule, ownerConv string, firingID int64, index int, wheelID, targetConv string) (db.WheelEntry, int64, string) {
	wh, err := lookupWheel(wheelID)
	if err != nil {
		return db.WheelEntry{}, 0, "wheel lookup: " + err.Error()
	}
	if reason := wheelRefusal(wh, ownerConv); reason != "" {
		slog.Info("triggers: wheel unavailable", "rule", rule.ID, "wheel", wheelID, "reason", reason)
		return db.WheelEntry{}, 0, reason
	}
	marked := (rule.OperatorAuthored || ownerConv == "") && !wheelLocked(wh.ID)
	entry, drawID, err := DrawWheel(context.Background(), wh.ID, peerAgentID(targetConv),
		WheelDrawSource{Kind: "trigger", ID: db.TriggerDrawSourceID(firingID, index)})
	if err != nil {
		return db.WheelEntry{}, 0, wheelDrawErrorText(err)
	}
	if marked {
		entry = asWheelWords(wh, entry)
	}
	return entry, drawID, ""
}

// checkTriggerWheels refuses a trigger rule whose message action names a
// wheel that does not exist. Rules are written by the operator, who can read
// every wheel; whether the rule's owner may use it is checked at fire time.
func checkTriggerWheels(rule *db.TriggerRule) error {
	for i, a := range rule.Actions {
		if a.Message == nil || a.Message.WheelID == "" {
			continue
		}
		wh, err := lookupWheel(a.Message.WheelID)
		if err != nil {
			return err
		}
		if wh == nil {
			return fmt.Errorf("action %d: wheel %s not found", i, a.Message.WheelID)
		}
	}
	return nil
}

// withTriggerWheelNames returns the rule with the name of each message action's wheel
// and agent filled in for a read. The stored rule is not touched.
func withTriggerWheelNames(rule *db.TriggerRule) *db.TriggerRule {
	if rule == nil {
		return nil
	}
	var out *db.TriggerRule
	for i, a := range rule.Actions {
		if a.Message == nil || (a.Message.WheelID == "" && a.Message.Agent == "") {
			continue
		}
		if out == nil {
			c := *rule
			c.Actions = append([]db.TriggerAction(nil), rule.Actions...)
			out = &c
		}
		m := *a.Message
		if m.WheelID != "" {
			m.WheelName = wheelName(m.WheelID)
		}
		if m.Agent != "" {
			if conv, _ := db.CurrentConvForAgent(m.Agent); conv != "" {
				m.AgentName = agentwire.TitleFor(conv)
			}
		}
		out.Actions[i].Message = &m
	}
	if out == nil {
		return rule
	}
	return out
}
