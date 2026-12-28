package chat

import (
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Pull requests on threads (db/chat_thread_prs.go). A thread shows those that were linked to it,
// and those of its tasks. How each stands comes from the caches that the agents' rows read. One
// is never put on a thread because an agent's branch has it.

// chatThreadPRsShown is how many a post in a list says. The opened thread has all.
const chatThreadPRsShown = 3

type chatThreadPRJSON struct {
	URL    string `json:"url"`
	Number int    `json:"number,omitempty"`
	// Title is for the operator alone: it was read with their login, and an agent could link any
	// pull request to read it.
	Title string `json:"title,omitempty"`
	// Summary is what whoever linked it says of it.
	Summary string                `json:"summary,omitempty"`
	State   string                `json:"state,omitempty"`
	Checks  *core.PrChecksSummary `json:"checks,omitempty"`
	Reviews *core.PrReviewSummary `json:"reviews,omitempty"`
	// By presented it, or linked it. Without them it is there by a task alone.
	By *chatParticipant `json:"by,omitempty"`
	// Task is the thread's task that names it.
	Task string `json:"task,omitempty"`
}

func (pr chatThreadPRJSON) over() bool { return core.IsTerminalPresentedPRState(pr.State) }

// chatThreadPRViews shows the pull requests of the threads that begin at the posts, by post.
// tasks are the threads' tasks as the caller sees them. Nobody on another machine sees any.
func chatThreadPRViews(by chatseam.Caller, roots []string, tasks map[string][]any) (map[string][]chatThreadPRJSON, error) {
	if !by.Here() {
		return nil, nil
	}
	linked, err := db.ChatThreadPRs(roots)
	if err != nil {
		return nil, err
	}
	out := map[string][]chatThreadPRJSON{}
	var urls []string
	for _, root := range roots {
		at := map[string]int{}
		var prs []chatThreadPRJSON
		for _, pr := range linked[root] {
			at[pr.Key] = len(prs)
			prs = append(prs, chatThreadPRJSON{URL: pr.URL, Number: need.PRs.Number(pr.URL), Summary: pr.Summary, By: &chatParticipant{ID: pr.By, Name: core.ChatParticipantName(pr.By)}})
		}
		for _, one := range tasks[root] {
			task, ok := one.(chatTaskJSON)
			if !ok {
				continue
			}
			for _, url := range task.prs {
				key := need.PRs.Key(url)
				if i, has := at[key]; has {
					if prs[i].Task == "" {
						prs[i].Task = task.ID
					}
					continue
				}
				at[key] = len(prs)
				prs = append(prs, chatThreadPRJSON{URL: url, Number: need.PRs.Number(url), Task: task.ID})
			}
		}
		for _, pr := range prs {
			urls = append(urls, pr.URL)
		}
		if len(prs) > 0 {
			out[root] = prs
		}
	}
	if len(urls) == 0 {
		return out, nil
	}
	states, titles := need.PRs.Known(urls)
	checks, reviews := need.PRs.Checks(urls), need.PRs.Reviews(urls)
	for _, prs := range out {
		for i := range prs {
			key := need.PRs.Key(prs[i].URL)
			prs[i].State, prs[i].Checks = states[key], checks[key]
			if by.Operator() {
				prs[i].Title, prs[i].Reviews = titles[key], reviews[key]
			} else {
				// Who reviewed it is no more for an agent than the title is.
				prs[i].Reviews = reviews[key].Counts()
			}
		}
	}
	return out, nil
}

// chatFirstPRs are those that a list says, the ones still open first, and how many more there are.
func chatFirstPRs(prs []chatThreadPRJSON) ([]chatThreadPRJSON, int) {
	prs = slices.Clone(prs)
	slices.SortStableFunc(prs, func(a, b chatThreadPRJSON) int {
		switch {
		case a.over() == b.over():
			return 0
		case a.over():
			return 1
		}
		return -1
	})
	n := min(len(prs), chatThreadPRsShown)
	return prs[:n:n], len(prs) - n
}

// chatAllThreadPRs gives an opened thread all of its pull requests, and has those that are open
// asked for again when what is known of them is old.
func chatAllThreadPRs(by chatseam.Caller, root string, state *chatThreadJSON) error {
	if state == nil {
		return nil
	}
	all, err := chatThreadPRViews(by, []string{root}, map[string][]any{root: state.Tasks})
	if err != nil {
		return err
	}
	state.PRs, state.MorePRs = all[root], 0
	if !state.Done {
		_, err = askForThreadPRs(state.PRs)
	}
	return err
}

// askForThreadPRs has those of an open thread that are open themselves asked for again when what
// is known of them is old, and says whether any is being asked for.
func askForThreadPRs(prs []chatThreadPRJSON) (asked bool, err error) {
	if len(prs) == 0 {
		return false, nil
	}
	proxied, err := need.PRs.Proxied()
	if err != nil {
		return false, err
	}
	for _, pr := range prs {
		if proxied && pr.By == nil {
			// Whoever put it on the task was not asked for its repository.
			continue
		}
		if _, busy := core.PresentedPRInflight.Load(need.PRs.CacheKey(pr.URL)); busy {
			asked = true
			continue
		}
		if now := time.Now(); need.PRs.OnForge(pr.URL) && !pr.over() && !need.PRs.Fresh(pr.URL, now) && chatPRsAsked.may(need.PRs.Key(pr.URL), now) {
			need.PRs.Refresh("", pr.URL)
			asked = true
		}
	}
	return asked, nil
}

// chatThreadPRsAtOnce is how many threads the page can ask for in one request.
const chatThreadPRsAtOnce = 100

// handleChatThreadPRs says how the pull requests of the threads that the operator has in view
// stand now (?prs= the ids of their first posts). Those change without a change in the chat.
// asked: more is known in a moment.
func handleChatThreadPRs(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	ids := strings.Split(r.URL.Query().Get("prs"), ",")
	if !by.Operator() {
		core.WriteError(w, http.StatusForbidden, "auth", "that is for the operator's page: read the thread")
		return
	} else if len(ids) > chatThreadPRsAtOnce {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", fmt.Sprintf("at most %d threads", chatThreadPRsAtOnce))
		return
	}
	found, err := db.FindChatPosts(ids)
	if err != nil {
		writeChatError(w, err)
		return
	}
	posts := slices.DeleteFunc(found, func(p *db.ChatPost) bool { return p.RootID != "" })
	tasks, err := chatThreadTaskViews(by, posts)
	if err != nil {
		writeChatError(w, err)
		return
	}
	states, err := db.ChatThreadsOf(posts)
	if err != nil {
		writeChatError(w, err)
		return
	}
	var roots []string
	for _, p := range posts {
		roots = append(roots, p.ID)
	}
	threads, err := chatThreadPRViews(by, roots, tasks)
	if err != nil {
		writeChatError(w, err)
		return
	}
	asked := false
	for root, prs := range threads {
		if states[root].Done {
			continue
		}
		now, err := askForThreadPRs(prs)
		if err != nil {
			writeChatError(w, err)
			return
		}
		asked = asked || now
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"threads": threads, "asked": asked})
}

// chatPRAsks says when each pull request was last asked for here: for one that can't be read the
// cache stays old.
type chatPRAsks struct {
	sync.Mutex
	at map[string]time.Time
}

var chatPRsAsked chatPRAsks

// may says whether one is to be asked for now, and notes that it is.
func (a *chatPRAsks) may(key string, now time.Time) bool {
	a.Lock()
	defer a.Unlock()
	maps.DeleteFunc(a.at, func(_ string, at time.Time) bool { return now.Sub(at) >= core.BranchLinkTTL })
	if _, lately := a.at[key]; lately {
		return false
	}
	if a.at == nil {
		a.at = map[string]time.Time{}
	}
	a.at[key] = now
	return true
}

// chatPRChange is a pull request to link to a thread, or to take off.
type chatPRChange struct {
	Link    string `json:"link_pr"`
	Unlink  string `json:"unlink_pr"`
	Summary string `json:"pr_summary"`
	// Of is the conversation of the agent that presented it, when somebody else links it.
	Of      string `json:"pr_of"`
	RepoDir string `json:"repo_dir"`
}

// changeChatThreadPR links a pull request to the thread of p, or takes it off. The caller can
// post in the channel. An agent needs no self.pr for it: that right is for its row.
func changeChatThreadPR(w http.ResponseWriter, r *http.Request, by chatseam.Caller, p *db.ChatPost, change chatPRChange) {
	refuse := func(code, message string) { core.WriteError(w, http.StatusBadRequest, code, message) }
	if !by.Here() {
		refuse("invalid_arg", "pull requests can't be linked from another machine")
		return
	}
	root := p.Thread()
	if url := strings.TrimSpace(change.Unlink); url != "" {
		changed, err := db.UnlinkChatThreadPR(p.ID, need.PRs.Key(url), by.ID)
		if err != nil {
			writeChatError(w, err)
			return
		}
		view, err := chatThreadState(by, root)
		if err != nil {
			writeChatError(w, err)
			return
		}
		at := slices.IndexFunc(view.PRs, func(pr chatThreadPRJSON) bool { return need.PRs.Same(pr.URL, url) })
		if !changed && at < 0 {
			core.WriteError(w, http.StatusNotFound, "not_found", "that pull request is not on the thread "+root)
			return
		} else if !changed {
			refuse("invalid_arg", "it is there by the task "+view.PRs[at].Task+": take the task off the thread, or the pull request off the task")
			return
		}
		need.Audit.Detail(r, "unlinked "+url)
		core.WriteJSON(w, http.StatusOK, view)
		return
	}
	url, summary := strings.TrimSpace(change.Link), strings.TrimSpace(change.Summary)
	proxied, err := need.PRs.Proxied()
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "config", "could not determine Git proxy mode: "+err.Error())
		return
	}
	if err := need.PRs.Valid(url, proxied); err != nil {
		refuse("invalid_pr_url", err.Error())
		return
	}
	if err := core.ValidateAgentPRSummary(summary); err != nil {
		refuse("invalid_pr_summary", err.Error())
		return
	}
	if summary == "" && need.PRs.Number(url) == 0 {
		refuse("invalid_pr_url", core.UnrecognisedPRURLMessage)
		return
	}
	if proxied {
		if by.Agent() {
			_, err = need.PRs.MayLink(r.Context(), by.Conv, change.RepoDir, url)
		} else {
			err = need.PRs.Policy(url)
		}
		if err != nil {
			core.WriteError(w, http.StatusForbidden, "pr_repo_refused", err.Error())
			return
		}
	}
	whose := by.ID
	if change.Of != "" {
		if _, ok := need.Rights.RequireOver(w, r, core.PermAgentPR, change.Of); !ok {
			return
		}
		if agent, err := db.AgentIDForConv(change.Of); err == nil && agent != "" {
			if row, err := db.GetAgentPR(agent, url); err == nil && row.ID != 0 {
				whose = agent
			}
		}
	}
	need.Audit.Detail(r, "linked "+url)
	if _, err := db.LinkChatThreadPR(p.ID, db.ChatThreadPR{Key: need.PRs.Key(url), URL: url, Summary: summary, By: whose}); err != nil {
		writeChatError(w, err)
		return
	}
	writeChatThreadState(w, by, root)
}

// The reminders. Each is one line in the answer to a command that an agent ran anyway, and wakes
// nobody. It names a pull request or a thread, and the agent decides.

const presentPRCommand = "tclaude agent present-pr %s --thread %s"

// chatNewThreadHint goes with the first post of a thread.
func chatNewThreadHint(root string) string {
	return fmt.Sprintf("PR for this? "+presentPRCommand+" · Finished? tclaude agent chat done %s", "<url>", root, root)
}

// chatPRsOnThreads says which of the pull requests, by key, any thread shows.
func chatPRsOnThreads(keys []string) (map[string]bool, error) {
	on, err := db.ChatPRsOnThreads(keys)
	if err != nil {
		return nil, err
	}
	refs, err := db.ChatThreadTaskRefURLs()
	for _, url := range refs {
		on[need.PRs.Key(url)] = true
	}
	return on, err
}

// chatUnlinkedPRHint names a pull request that the agent presented since the thread began and
// that is on no thread. "" for none.
func chatUnlinkedPRHint(by chatseam.Caller, view *chatThreadJSON) string {
	if !by.Agent() {
		return ""
	}
	first, err := db.GetChatPost(view.Thread)
	if err != nil {
		return ""
	}
	urls, err := db.ListAgentPRURLsSince(by.ID, first.CreatedAt)
	if err != nil || len(urls) == 0 {
		return ""
	}
	var keys []string
	for _, url := range urls {
		keys = append(keys, need.PRs.Key(url))
	}
	on, err := chatPRsOnThreads(keys)
	if err != nil {
		return ""
	}
	urls = slices.DeleteFunc(urls, func(url string) bool { return on[need.PRs.Key(url)] })
	if len(urls) == 0 {
		return ""
	}
	more := ""
	if len(urls) > 1 {
		more = fmt.Sprintf(" (and %d more)", len(urls)-1)
	}
	return fmt.Sprintf("Your pull request %s%s is on no thread. If it belongs here: "+presentPRCommand, urls[0], more, core.ChatShellArg(urls[0]), view.Thread)
}

// chatLately is how long ago an agent can have written in a thread that a reminder names.
const chatLately = 12 * time.Hour

// chatThreadForPRHint names the open thread that the agent wrote in last, for a pull request that
// is on none.
func chatThreadForPRHint(r *http.Request, conv, url string) string {
	if !core.ChatEnabled() {
		return ""
	}
	by, err := need.Who.CallerOf(r)
	if err != nil || !by.Agent() || by.Conv != conv {
		return ""
	}
	key := need.PRs.Key(url)
	if on, err := chatPRsOnThreads([]string{key}); err != nil || on[key] {
		return ""
	}
	root, err := db.LastOpenChatThreadOf(by.ID, time.Now().Add(-chatLately))
	if err != nil || root == "" {
		return ""
	}
	p, c, err := resolveChatPost(r, by, root)
	if err != nil || c.ReadOnly() {
		return ""
	}
	if via, err := chatThreadChangeRefused(r, by, c, p); err != nil || via != "" {
		return ""
	}
	return fmt.Sprintf("You wrote in the thread %s%s lately. If it belongs there: "+presentPRCommand, root, chatThreadCalled(p), core.ChatShellArg(url), root)
}

// chatThreadCalled is the beginning of a thread's first line in quotes, "" for one from outside.
func chatThreadCalled(p *db.ChatPost) string {
	line, _, _ := strings.Cut(strings.TrimSpace(p.Body), "\n")
	line = strings.TrimSpace(line)
	if line == "" || core.ChatFromOutside(p) || !p.DeletedAt.IsZero() {
		return ""
	}
	if text := []rune(line); len(text) > 60 {
		line = string(text[:59]) + "…"
	}
	return " (“" + line + "”)"
}

// chatOverPRsMax is how many threads chat status names whose pull requests are all over.
const chatOverPRsMax = 3

// chatOverPRLines names the open threads on which the agent has a pull request and all are merged
// or closed.
func chatOverPRLines(r *http.Request, by chatseam.Caller) []string {
	roots, err := db.OpenChatThreadsWithPRsOf(by.ID, 50)
	if err != nil {
		slog.Warn("chat: the threads with pull requests could not be read", "error", err)
		return nil
	}
	var out []string
	for _, root := range roots {
		p, c, err := resolveChatPost(r, by, root)
		if err != nil || c.ReadOnly() {
			continue
		}
		state, err := chatThreadState(by, root)
		if err != nil || len(state.PRs) == 0 || slices.ContainsFunc(state.PRs, func(pr chatThreadPRJSON) bool { return !pr.over() }) {
			continue
		}
		how := " --propose \"…\""
		if p.Author == by.ID {
			how = "" // who began it marks it done
		}
		out = append(out, fmt.Sprintf("All pull requests of the thread %s%s are merged or closed. Is it done? tclaude agent chat done %s%s", root, chatThreadCalled(p), root, how))
		if len(out) == chatOverPRsMax {
			break
		}
	}
	return out
}
