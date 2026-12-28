package agent

import (
	"encoding/json"
	"fmt"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"io"
	"net/http"
	"slices"
	"strings"
)

// Agents that a post names and that are not in the channel: what the author may do about
// it, as commands, and --absent, which does it at once.

const chatAbsentDirect = "dm"

type chatAbsent struct {
	chatNamed
	May []string `json:"may"`
}

func checkChatAbsent(how string) error {
	if how != "" && !slices.Contains([]string{"add", "invite", chatAbsentDirect}, how) {
		return fmt.Errorf("--absent takes add, invite or dm, not %q", how)
	}
	return nil
}

func (p chatPosted) absentPlace() string {
	if p.Kind == "direct" {
		return "a direct message"
	}
	group, name, _ := strings.Cut(strings.TrimPrefix(p.Address, "ch:"), "/")
	if group == "" {
		return "#" + name
	}
	return "#" + name + " (" + group + ")"
}

// printAbsent says who is not in the channel. how is what --absent chose, "" for nothing: then
// it prints the commands, for a post that is there.
func (p chatPosted) printAbsent(stdout io.Writer, how string) {
	for _, a := range p.Absent {
		tells := "was not told"
		if p.ID == "" {
			tells = "would not be told"
		}
		fmt.Fprintf(stdout, "%s (%s) is not in %s and %s.\n", agentwire.ChatLine(a.Name), a.ID, p.where(), tells)
		if p.ID == "" {
			switch {
			case how == "":
				if len(a.May) > 0 {
					fmt.Fprintf(stdout, "  With the post you can choose: --absent %s\n", strings.Join(a.May, "|"))
				}
			case slices.Contains(a.May, how):
				fmt.Fprintf(stdout, "  --absent %s would: %s\n", how, map[string]string{"add": "add it to the channel, and it is told of the post",
					"invite": "invite it, and it is told of the post when it joins", chatAbsentDirect: "send it the post's text as a direct message"}[how])
			default:
				fmt.Fprintf(stdout, "  --absent %s is not possible for it\n", how)
			}
			continue
		}
		if slices.Contains(a.May, how) {
			continue
		}
		for _, may := range a.May {
			switch may {
			case "add", "invite":
				fmt.Fprintf(stdout, "  %-7s tclaude agent chat channels %s %s %s --post %s\n", may+":", may, chatArg(p.Address), a.ID, p.ID)
			case chatAbsentDirect:
				fmt.Fprintf(stdout, "  %-7s tclaude agent chat post dm:%s \"I named you in %s, post %s, where you are not a member: ...\"\n", "dm:", a.ID,
					strings.NewReplacer(`"`, "", "`", "", "$", "", `\`, "").Replace(agentwire.ChatLine(p.absentPlace())), p.ID)
			}
		}
	}
}

// tellAbsent does for each what --absent chose. The post is there whatever comes of it, so
// that a failure is told and does not fail the command: sent again it would be there twice.
// It returns what became of each, "" for done.
func (p chatPosted) tellAbsent(how, text string, stdout, stderr io.Writer) map[string]string {
	out := map[string]string{}
	did := map[string]string{"add": "is in the channel now and is told of the post", "invite": "is invited, and is told of the post when it joins",
		chatAbsentDirect: "got the post's text as a direct message"}[how]
	for _, a := range p.Absent {
		var err error
		switch {
		case !slices.Contains(a.May, how):
			err = fmt.Errorf("you cannot do that for it here")
		case how == chatAbsentDirect:
			// The key makes it one message, also with the dashboard's button.
			err = agentwire.DaemonRequest(http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "dm:" + a.ID, "key": "absent-" + p.ID + "-" + a.ID,
				"body": "I named you in " + p.absentPlace() + ", where you are not a member:\n\n> " + strings.ReplaceAll(text, "\n", "\n> ")}, nil, agentwire.DaemonOpts{})
		default:
			path := map[string]string{"add": "/v1/chat/members", "invite": "/v1/chat/invitations"}[how]
			err = agentwire.DaemonRequest(http.MethodPost, path, map[string]any{"channel": p.ChannelID, "agent": a.ID, "post": p.ID}, nil, agentwire.DaemonOpts{})
		}
		if err != nil {
			out[a.ID] = err.Error()
			fmt.Fprintf(stderr, "The post is there, but --absent %s failed for %s: %v\n", how, agentwire.ChatLine(a.Name), err)
			continue
		}
		out[a.ID] = ""
		fmt.Fprintf(stdout, "%s %s.\n", agentwire.ChatLine(a.Name), did)
	}
	return out
}

// withChatAbsent adds to the daemon's answer what became of each absent agent.
func withChatAbsent(raw json.RawMessage, how string, came map[string]string) (json.RawMessage, error) {
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	absent, _ := out["absent"].([]any)
	for _, a := range absent {
		one, _ := a.(map[string]any)
		id, _ := one["id"].(string)
		if failed := came[id]; failed != "" {
			one["error"] = failed
		} else {
			one["done"] = how
		}
	}
	return json.Marshal(out)
}
