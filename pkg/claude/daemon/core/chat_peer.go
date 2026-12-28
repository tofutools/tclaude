package core

import (
	"strings"
)

// ChatPeerPostBodyLimit holds a post of 64 KiB with JSON's escapes.
const ChatPeerPostBodyLimit = 400 << 10

// PeerChatPostPath reports whether path is a route that can post: also what becomes of a thread comes
// with words.
func PeerChatPostPath(path string) bool {
	group, ok := strings.CutPrefix(path, "/v1/groups/")
	if ok {
		posts, isPosts := strings.CutSuffix(group, "/chat/posts")
		threads, isThreads := strings.CutSuffix(group, "/chat/threads")
		group, ok = posts, isPosts || isThreads
		if isThreads {
			group = threads
		}
	}
	return ok && group != "" && !strings.Contains(group, "/")
}

// PeerChatPiecePath reports whether path is the route that takes a piece of a file.
func PeerChatPiecePath(path string) bool {
	group, ok := strings.CutPrefix(path, "/v1/groups/")
	if ok {
		group, ok = strings.CutSuffix(group, "/chat/files/piece")
	}
	return ok && group != "" && !strings.Contains(group, "/")
}
