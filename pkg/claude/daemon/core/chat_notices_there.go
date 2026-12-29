package core

import (
	"sync"
	"time"
)

// ChatThereText is what the machine said of a post when it was read, for the agent.
type ChatThereText struct {
	Author, Address, Body string
	// Seq is the post's number there.
	Seq int64
	// Ended: it asks, and needs no answer any more.
	Ended bool
	// Names: it names the agent, or everybody.
	Names bool
	// Begin is as much of the text as was given, and leftOut how much was not: body is whole or empty.
	Begin   string
	LeftOut int
	Deleted bool
	// InReplyTo says which post it answers, "" for none.
	InReplyTo string
	// Group is what the machine calls it.
	Group string
	// Silent: the machine did not answer. refused: it did, but not with the post. The rest is empty.
	Silent, Refused bool
	// Code and problem say why there is no post.
	Code, Problem string

	Agent string
	At    time.Time
}

// ChatTheresRead are the posts that were read for messages which are not delivered yet.
var ChatTheresRead = struct {
	sync.Mutex
	Texts   map[int64]*ChatThereText
	Reading map[int64]bool
}{Texts: map[int64]*ChatThereText{}, Reading: map[int64]bool{}}

// ForgetChatThereText drops the text once the agent has it.
func ForgetChatThereText(messageID int64) {
	ChatTheresRead.Lock()
	defer ChatTheresRead.Unlock()
	delete(ChatTheresRead.Texts, messageID)
}
