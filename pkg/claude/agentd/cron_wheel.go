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
		entry, drawID, err := DrawWheel(context.Background(), wh.ID, peerAgentID(conv), src)
		if err != nil {
			refusal = wheelDrawErrorText(err)
			return "", "", errors.New(refusal)
		}
		draws[conv] = drawID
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

// cronRunDraws returns the draws made in each of a job's runs, by run id.
func cronRunDraws(jobID int64, runs []*db.AgentCronRun) map[int64][]db.WheelDraw {
	if len(runs) == 0 {
		return nil
	}
	ids := make([]string, 0, len(runs))
	byID := map[string]int64{}
	for _, r := range runs {
		s := cronDrawSourceID(jobID, r.ID)
		ids = append(ids, s)
		byID[s] = r.ID
	}
	draws, err := db.ListWheelDraws(db.WheelDrawFilter{Source: "cron", SourceIDs: ids, Limit: 500})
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
	entry, drawID, err := DrawWheel(context.Background(), wh.ID, peerAgentID(targetConv),
		WheelDrawSource{Kind: "trigger", ID: db.TriggerDrawSourceID(firingID, index)})
	if err != nil {
		return db.WheelEntry{}, 0, wheelDrawErrorText(err)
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

// withTriggerWheelNames returns the rule with each message action's wheel
// name filled in for a read. The stored rule is not touched.
func withTriggerWheelNames(rule *db.TriggerRule) *db.TriggerRule {
	if rule == nil {
		return nil
	}
	var out *db.TriggerRule
	for i, a := range rule.Actions {
		if a.Message == nil || a.Message.WheelID == "" {
			continue
		}
		if out == nil {
			c := *rule
			c.Actions = append([]db.TriggerAction(nil), rule.Actions...)
			out = &c
		}
		m := *a.Message
		m.WheelName = wheelName(m.WheelID)
		out.Actions[i].Message = &m
	}
	if out == nil {
		return rule
	}
	return out
}
